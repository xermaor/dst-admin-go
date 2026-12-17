package luajit

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"dst-admin-go/internal/model"
	"dst-admin-go/internal/pkg/validate"
	"dst-admin-go/internal/platform/audit"
	"dst-admin-go/internal/platform/config"
	apperrors "dst-admin-go/internal/platform/errors"
	"dst-admin-go/internal/platform/fsutil"
	"dst-admin-go/internal/platform/jobs"
	"dst-admin-go/internal/platform/locks"
	"dst-admin-go/internal/service/dstConfig"
	"dst-admin-go/internal/service/level"
	"dst-admin-go/internal/service/levelConfig"
	"dst-admin-go/internal/worker"
)

const (
	LocalTargetID           = "local"
	DefaultInstallationID   = "default"
	ModeGame                = "game"
	ModeLuaJIT              = "luajit"
	ModeArenaGC             = "arena-gc"
	operationLeaseKey       = "luajit:local:default"
	operationLeaseTTL       = 10 * time.Minute
	luajitJobTimeout        = 9 * time.Minute
	relayTokenTTL           = 15 * time.Minute
	maxRelayTokens          = 128
	historyFileName         = "history.json"
	downloadKind            = "luajit.download"
	installKind             = "luajit.install"
	uninstallKind           = "luajit.uninstall"
	rollbackKind            = "luajit.rollback"
	errCodeInstallFailed    = "LUAJIT_INSTALL_FAILED"
	errCodeDownloadFailed   = "LUAJIT_DOWNLOAD_FAILED"
	worldProcessArgsCluster = "-cluster"
	worldProcessArgsShard   = "-shard"
	worldProcessArgVMMode   = "-lua_vm_type"
)

// ErrRelayToken reports an invalid or expired relay token.
var ErrRelayToken = errors.New("invalid or expired luajit relay token")

// Installation describes one LuaJIT2 target installation exposed by Catalog.
type Installation struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Supported  bool   `json:"supported"`
	Reason     string `json:"reason,omitempty"`
	LayoutRoot string `json:"layoutRoot,omitempty"`
	CanInstall bool   `json:"canInstall"`
}

// CatalogDTO is the merged release catalog plus installation capability.
type CatalogDTO struct {
	Installations     []Installation `json:"installations"`
	Releases          []Release      `json:"releases"`
	RecommendedID     string         `json:"recommendedId"`
	Cached            bool           `json:"cached"`
	UpstreamCheckedAt *time.Time     `json:"upstreamCheckedAt,omitempty"`
	Warning           string         `json:"warning,omitempty"`
}

// StatusDTO combines installation state, update availability and runtime
// protection information.
type StatusDTO struct {
	Supported          bool      `json:"supported"`
	Reason             string    `json:"reason,omitempty"`
	Installed          bool      `json:"installed"`
	InstalledReleaseID string    `json:"installedReleaseId"`
	Version            string    `json:"version"`
	Revision           string    `json:"revision"`
	Channel            string    `json:"channel"`
	CanEnable          bool      `json:"canEnable"`
	PackageVersion     string    `json:"packageVersion"`
	NeedsRepair        bool      `json:"needsRepair"`
	Issues             []string  `json:"issues"`
	LatestVersion      string    `json:"latestVersion"`
	LatestReleaseID    string    `json:"latestReleaseId"`
	UpdateAvailable    bool      `json:"updateAvailable"`
	GameRunning        bool      `json:"gameRunning"`
	LastCheckedAt      time.Time `json:"lastCheckedAt"`
	Warning            string    `json:"warning,omitempty"`
}

// ModeResult is returned by Mode after saving a world's desired runtime mode.
type ModeResult struct {
	WorldUUID       string  `json:"worldUuid"`
	Mode            string  `json:"mode"`
	ActualMode      *string `json:"actualMode"`
	LastRuntimeMode string  `json:"lastRuntimeMode,omitempty"`
	RestartRequired bool    `json:"restartRequired"`
}

type historyEntry struct {
	ReleaseID   string    `json:"releaseId"`
	Version     string    `json:"version,omitempty"`
	InstalledAt time.Time `json:"installedAt"`
}

type historyFile struct {
	Entries                []historyEntry `json:"entries"`
	LastInstalledReleaseID string         `json:"lastInstalledReleaseId,omitempty"`
}

type relayGrant struct {
	ReleaseID string
	Expires   time.Time
}

// Service coordinates LuaJIT2 package catalog, installation jobs and per-world
// runtime mode selection.
type Service struct {
	cfg      *config.Config
	dstCfg   dstConfig.Config
	levelSvc *level.LevelService
	store    *Store
	jobs     *jobs.Service
	runner   *worker.Runner
	audits   *audit.Service
	leases   *locks.LeaseManager
	upstream *UpstreamClient

	layoutResolver  func() (*InstallLayout, error)
	platformCheck   func() error
	dependencyCheck func(extractedRoot string) ([]string, error)
	checkStopped    func(ctx context.Context, layout *InstallLayout) error
	worldRunning    func(cluster, uuid string) bool
	now             func() time.Time

	mu           sync.Mutex
	busy         map[string]time.Time
	lastChecked  *time.Time
	lastUpstream *time.Time

	relayMu     sync.Mutex
	relayTokens map[string]relayGrant
}

// NewService constructs a LuaJIT2 service. Dependencies are nil-safe where
// practical so the service can be partially wired in tests.
func NewService(cfg *config.Config, dstCfg dstConfig.Config, levelSvc *level.LevelService, store *Store, jobsSvc *jobs.Service, runner *worker.Runner, audits *audit.Service, leases *locks.LeaseManager) *Service {
	mode := ""
	if cfg != nil {
		mode = cfg.GitHubAccess
	}
	return &Service{
		cfg:         cfg,
		dstCfg:      dstCfg,
		levelSvc:    levelSvc,
		store:       store,
		jobs:        jobsSvc,
		runner:      runner,
		audits:      audits,
		leases:      leases,
		upstream:    NewUpstreamClient(mode),
		now:         time.Now,
		busy:        make(map[string]time.Time),
		relayTokens: make(map[string]relayGrant),
	}
}

// SetUpstreamClient overrides the upstream release client.
func (s *Service) SetUpstreamClient(c *UpstreamClient) {
	if s != nil && c != nil {
		s.upstream = c
	}
}

// SetLayoutResolver overrides DST installation layout resolution (tests).
func (s *Service) SetLayoutResolver(fn func() (*InstallLayout, error)) {
	if s != nil {
		s.layoutResolver = fn
	}
}

// SetPlatformCheck overrides the platform support check (tests).
func (s *Service) SetPlatformCheck(fn func() error) {
	if s != nil {
		s.platformCheck = fn
	}
}

// SetDependencyCheck overrides the package dependency check (tests).
func (s *Service) SetDependencyCheck(fn func(string) ([]string, error)) {
	if s != nil {
		s.dependencyCheck = fn
	}
}

// SetCheckStopped overrides the running-world check used by installers (tests).
func (s *Service) SetCheckStopped(fn func(ctx context.Context, layout *InstallLayout) error) {
	if s != nil {
		s.checkStopped = fn
	}
}

// SetWorldRunning overrides per-world running detection used by Mode (tests).
func (s *Service) SetWorldRunning(fn func(cluster, uuid string) bool) {
	if s != nil {
		s.worldRunning = fn
	}
}

func (s *Service) nowTime() time.Time {
	if s != nil && s.now != nil {
		return s.now()
	}
	return time.Now()
}

func unsupportedReason(err error) string {
	if err == nil {
		return ""
	}
	msg := strings.TrimSpace(err.Error())
	for {
		changed := false
		for _, prefix := range []string{ErrUnsupported.Error() + ": ", ErrNotFound.Error() + ": "} {
			if strings.HasPrefix(msg, prefix) {
				msg = strings.TrimSpace(strings.TrimPrefix(msg, prefix))
				changed = true
			}
		}
		if !changed {
			break
		}
	}
	return msg
}

func (s *Service) checkPlatform() error {
	if s != nil && s.platformCheck != nil {
		return s.platformCheck()
	}
	if ok, reason := Supported(); !ok {
		return fmt.Errorf("%w: %s", ErrUnsupported, reason)
	}
	return nil
}

func (s *Service) resolveLayout() (*InstallLayout, error) {
	if s != nil && s.layoutResolver != nil {
		return s.layoutResolver()
	}
	return ResolveLayout(s.cfg, s.dstCfg)
}

func (s *Service) resolveSupportedLayout() (*InstallLayout, error) {
	if err := s.checkPlatform(); err != nil {
		return nil, err
	}
	layout, err := s.resolveLayout()
	if err != nil {
		return nil, fmt.Errorf("%w: %s", ErrUnsupported, unsupportedReason(err))
	}
	if layout == nil {
		return nil, fmt.Errorf("%w: 无法解析 DST 安装目录", ErrUnsupported)
	}
	return layout, nil
}

func (s *Service) newInstaller(layout *InstallLayout) *Installer {
	inst := NewInstaller(layout)
	inst.SetPlatformCheck(s.checkPlatform)
	if s.dependencyCheck != nil {
		inst.SetDependencyCheck(s.dependencyCheck)
	}
	if s.checkStopped != nil {
		inst.SetCheckStopped(s.checkStopped)
	}
	return inst
}

func releaseCompatible(rel Release) bool {
	osName := strings.ToLower(strings.TrimSpace(rel.OS))
	if osName != "" && osName != "linux" {
		return false
	}
	arch := strings.ToLower(strings.TrimSpace(rel.Arch))
	if arch != "" && arch != "amd64" && arch != "x86_64" && arch != "x64" {
		return false
	}
	return true
}

func recommendedReleaseID(releases []Release) string {
	for _, rel := range releases {
		if !releaseCompatible(rel) || rel.Channel != ChannelCompatibility {
			continue
		}
		// Compatibility builds are only recommended when they are versioned.
		if _, ok := ParseSemver(rel.Version); ok {
			return rel.ID
		}
	}
	for _, rel := range releases {
		if releaseCompatible(rel) && rel.Channel == ChannelUpstream {
			return rel.ID
		}
	}
	for _, rel := range releases {
		if releaseCompatible(rel) {
			return rel.ID
		}
	}
	return ""
}

func latestCompatibleRelease(releases []Release) *Release {
	var best *Release
	for idx := range releases {
		rel := releases[idx]
		if !releaseCompatible(rel) {
			continue
		}
		if best == nil || compareSemver(rel.Version, best.Version) < 0 {
			copyRel := rel
			best = &copyRel
		}
	}
	return best
}

func (s *Service) upstreamCheckedAt() *time.Time {
	s.mu.Lock()
	last := s.lastUpstream
	s.mu.Unlock()
	if last != nil {
		copyLast := *last
		return &copyLast
	}
	if s.store == nil || s.store.cacheDir == "" {
		return nil
	}
	info, err := os.Stat(upstreamCachePath(s.store.cacheDir))
	if err != nil {
		return nil
	}
	modTime := info.ModTime().UTC()
	return &modTime
}

// Catalog returns installation capability and merged releases from cache,
// bundled metadata and the cached upstream catalog. Network access happens
// only when refreshUpstream is true.
func (s *Service) Catalog(ctx context.Context, refreshUpstream bool) (CatalogDTO, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	dto := CatalogDTO{
		Installations: []Installation{},
		Releases:      []Release{},
	}
	platformErr := s.checkPlatform()
	layout, layoutErr := s.resolveLayout()
	supported := platformErr == nil && layoutErr == nil
	reason := ""
	root := ""
	if platformErr != nil {
		reason = unsupportedReason(platformErr)
	} else if layoutErr != nil {
		reason = unsupportedReason(layoutErr)
	}
	if layout != nil {
		root = layout.Root
	}
	dto.Installations = append(dto.Installations, Installation{
		ID:         DefaultInstallationID,
		Name:       "默认安装",
		Supported:  supported,
		Reason:     reason,
		LayoutRoot: root,
		CanInstall: supported,
	})
	if s.store == nil {
		return dto, errors.New("luajit package store is not configured")
	}

	refreshed := false
	if refreshUpstream && s.upstream != nil {
		rel, err := s.upstream.FetchLatest(ctx)
		if err != nil {
			dto.Warning = "检查上游更新失败: " + err.Error()
		} else if saveErr := SaveUpstreamCache(s.store.cacheDir, rel); saveErr != nil {
			dto.Warning = "保存上游缓存失败: " + saveErr.Error()
		} else {
			refreshed = true
			now := s.nowTime().UTC()
			s.mu.Lock()
			s.lastUpstream = &now
			s.mu.Unlock()
		}
	}

	releases := s.store.AvailableWithBundled()
	if releases == nil {
		releases = []Release{}
	}
	dto.Releases = releases
	dto.RecommendedID = recommendedReleaseID(releases)
	dto.Cached = !refreshed
	dto.UpstreamCheckedAt = s.upstreamCheckedAt()
	return dto, nil
}

// Status returns the current installation state and update availability.
// Upstream refresh errors are reported as warnings instead of failing.
func (s *Service) Status(ctx context.Context, refreshUpstream bool) (StatusDTO, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	now := s.nowTime().UTC()
	dto := StatusDTO{Issues: []string{}, LastCheckedAt: now}
	s.mu.Lock()
	s.lastChecked = &now
	s.mu.Unlock()

	catalog, catErr := s.Catalog(ctx, refreshUpstream)
	if catErr != nil {
		dto.Warning = "读取 LuaJIT 目录失败: " + catErr.Error()
	} else if catalog.Warning != "" {
		dto.Warning = catalog.Warning
	}

	platformErr := s.checkPlatform()
	layout, layoutErr := s.resolveLayout()
	supported := platformErr == nil && layoutErr == nil
	dto.Supported = supported
	if platformErr != nil {
		dto.Reason = unsupportedReason(platformErr)
	} else if layoutErr != nil {
		dto.Reason = unsupportedReason(layoutErr)
	}

	if supported && layout != nil {
		inst := s.newInstaller(layout)
		state := inst.Inspect()
		dto.Installed = state.Installed
		dto.InstalledReleaseID = state.ReleaseID
		dto.Version = state.Version
		dto.Revision = state.Revision
		dto.Channel = state.Channel
		dto.CanEnable = state.CanEnable
		dto.PackageVersion = state.PackageVersion
		dto.NeedsRepair = state.NeedsRepair
		if state.Issues != nil {
			dto.Issues = state.Issues
		}
		if runErr := inst.CheckStopped(ctx); runErr != nil {
			if IsRunning(runErr) {
				dto.GameRunning = true
			} else {
				appendWarning(&dto.Warning, "检测运行状态失败: "+runErr.Error())
			}
		}
	}

	if latest := latestCompatibleRelease(catalog.Releases); latest != nil {
		dto.LatestVersion = latest.Version
		dto.LatestReleaseID = latest.ID
	}
	if dto.Installed && dto.Version != "" && dto.LatestVersion != "" && compareSemver(dto.LatestVersion, dto.Version) < 0 {
		dto.UpdateAvailable = true
	}
	return dto, nil
}

func appendWarning(existing *string, warning string) {
	if warning == "" {
		return
	}
	if *existing == "" {
		*existing = warning
		return
	}
	*existing += "; " + warning
}

// UploadPackage validates and stores an uploaded package archive in the cache.
func (s *Service) UploadPackage(ctx context.Context, r io.Reader, expectedSHA string) (Release, error) {
	if s == nil || s.store == nil {
		return Release{}, errors.New("luajit package store is not configured")
	}
	expectedSHA = strings.ToLower(strings.TrimSpace(expectedSHA))
	if expectedSHA != "" && !IsValidSHA256(expectedSHA) {
		return Release{}, fmt.Errorf("%w: expected sha256 must be 64 lowercase hex characters", ErrInvalidPackage)
	}
	return s.store.Save(ctx, r, expectedSHA)
}

func randomOperationOwner() string {
	var buf [16]byte
	if _, err := rand.Read(buf[:]); err == nil {
		return hex.EncodeToString(buf[:])
	}
	return fmt.Sprintf("luajit-%d", time.Now().UnixNano())
}

func (s *Service) beginOperation() (owner string, release func(), err error) {
	now := s.nowTime()
	s.mu.Lock()
	if s.busy == nil {
		s.busy = make(map[string]time.Time)
	}
	for key, expires := range s.busy {
		if !now.Before(expires) {
			delete(s.busy, key)
		}
	}
	if _, busy := s.busy[operationLeaseKey]; busy {
		s.mu.Unlock()
		return "", nil, fmt.Errorf("%w: LuaJIT 操作正在进行中", ErrLeaseBusy)
	}
	owner = randomOperationOwner()
	if s.leases != nil && !s.leases.Acquire(operationLeaseKey, owner, operationLeaseTTL) {
		s.mu.Unlock()
		return "", nil, fmt.Errorf("%w: LuaJIT 操作正在进行中", ErrLeaseBusy)
	}
	s.busy[operationLeaseKey] = now.Add(operationLeaseTTL)
	s.mu.Unlock()

	var once sync.Once
	release = func() {
		once.Do(func() {
			if s.leases != nil {
				s.leases.Release(operationLeaseKey, owner)
			}
			s.mu.Lock()
			delete(s.busy, operationLeaseKey)
			s.mu.Unlock()
		})
	}
	return owner, release, nil
}

func (s *Service) updateProgress(ctx context.Context, jobID uint, stage string, percent int, detail string, currentBytes, totalBytes int64) {
	if s == nil || s.jobs == nil {
		return
	}
	_ = s.jobs.UpdateProgress(ctx, jobID, jobs.ProgressUpdate{
		Stage:        stage,
		Progress:     percent,
		Message:      detail,
		Detail:       detail,
		CurrentBytes: currentBytes,
		TotalBytes:   totalBytes,
	})
}

func (s *Service) recordAudit(ctx context.Context, actor, action, target, detail, result, errorCode, requestID string) {
	if s == nil || s.audits == nil {
		return
	}
	auditCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_ = s.audits.Record(auditCtx, audit.Entry{
		ClusterName: s.clusterName(),
		Actor:       actor,
		Action:      action,
		Target:      target,
		Detail:      detail,
		Result:      result,
		ErrorCode:   errorCode,
		RequestID:   requestID,
	})
}

func luajitJobError(err error, defaultCode string) *apperrors.AppError {
	if err == nil {
		err = errors.New("luajit operation failed")
	}
	if appErr, ok := apperrors.As(err); ok {
		return appErr
	}
	code := defaultCode
	switch {
	case IsRunning(err):
		code = apperrors.ERR_GAME_RUNNING
	case IsLeaseBusy(err):
		code = apperrors.ERR_LEASE_BUSY
	case IsUnsupported(err):
		code = apperrors.ERR_LUAJIT_UNSUPPORTED
	}
	return apperrors.New(500, code, err.Error())
}

func (s *Service) submitJob(ctx context.Context, job *model.OperationJob, task worker.Task, release func(), errorCode string) error {
	if s == nil || s.runner == nil {
		if release != nil {
			release()
		}
		if s != nil && s.jobs != nil && job != nil {
			_ = s.jobs.Fail(context.Background(), job.ID, errorCode, "任务执行器未初始化", nil)
		}
		return errors.New("luajit worker runner is not configured")
	}
	if err := s.runner.SubmitWithCleanup(job.ID, task, release); err != nil {
		_ = s.jobs.Fail(context.Background(), job.ID, errorCode, "提交任务失败", nil)
		return fmt.Errorf("提交任务失败: %w", err)
	}
	return nil
}

// ImportURL downloads an HTTPS package into the local cache as an
// asynchronous job. The returned job is pending/scheduled with kind
// "luajit.download".
func (s *Service) ImportURL(ctx context.Context, rawURL, expectedSHA, actor, requestID string) (*model.OperationJob, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	rawURL = strings.TrimSpace(rawURL)
	expectedSHA = strings.ToLower(strings.TrimSpace(expectedSHA))
	if _, err := validateHTTPSURL(rawURL); err != nil {
		return nil, err
	}
	if !IsValidSHA256(expectedSHA) {
		return nil, fmt.Errorf("%w: expected sha256 must be 64 lowercase hex characters", ErrInvalidPackage)
	}
	if s == nil || s.store == nil || s.jobs == nil {
		return nil, apperrors.Internal("LuaJIT 服务未初始化", nil)
	}
	_, releaseLease, err := s.beginOperation()
	if err != nil {
		return nil, err
	}
	job, err := s.jobs.Create(ctx, jobs.CreateRequest{
		Kind:           downloadKind,
		ClusterName:    s.clusterName(),
		Target:         expectedSHA,
		InstallationID: DefaultInstallationID,
		Operator:       actor,
		Detail:         rawURL,
	})
	if err != nil {
		releaseLease()
		return nil, err
	}
	task := func(taskCtx context.Context) (any, error) {
		timeoutCtx, cancel := context.WithTimeout(taskCtx, luajitJobTimeout)
		defer cancel()
		s.updateProgress(timeoutCtx, job.ID, "prepare", 5, "准备下载安装包", -1, -1)
		progress := func(current, total int64) {
			percent := 5
			if total > 0 {
				percent = 5 + int(current*15/total)
				if percent > 20 {
					percent = 20
				}
			}
			s.updateProgress(timeoutCtx, job.ID, "download", percent, "下载安装包", current, total)
		}
		var rel Release
		var downloadErr error
		trustedUpstream := false
		if s.upstream != nil {
			for _, candidate := range s.store.Available() {
				if candidate.Channel == ChannelUpstream && candidate.SHA256 == expectedSHA && candidate.SourceURL == rawURL {
					rel, downloadErr = s.upstream.DownloadReleaseWithProgress(timeoutCtx, candidate, s.store, progress)
					trustedUpstream = true
					break
				}
			}
		}
		if !trustedUpstream {
			rel, downloadErr = s.store.ImportURLWithProgress(timeoutCtx, rawURL, expectedSHA, nil, progress)
		}
		if downloadErr != nil {
			appErr := luajitJobError(downloadErr, errCodeDownloadFailed)
			s.recordAudit(context.Background(), actor, downloadKind, expectedSHA, rawURL, "failed", appErr.ErrorCode, requestID)
			return nil, appErr
		}
		s.updateProgress(timeoutCtx, job.ID, "verify", 25, "校验安装包", -1, -1)
		s.updateProgress(timeoutCtx, job.ID, "done", 100, "下载完成", -1, -1)
		result := map[string]any{
			"releaseId": rel.ID,
			"sha256":    rel.SHA256,
			"version":   rel.Version,
			"size":      rel.Size,
			"channel":   rel.Channel,
			"release":   rel,
		}
		s.recordAudit(context.Background(), actor, downloadKind, rel.ID, rawURL, "success", "", requestID)
		return result, nil
	}
	if err := s.submitJob(ctx, job, task, releaseLease, errCodeDownloadFailed); err != nil {
		return nil, err
	}
	return job, nil
}

// Install submits an asynchronous job that installs releaseID from the cache
// or bundled packages.
func (s *Service) Install(ctx context.Context, releaseID, source, actor, requestID string) (*model.OperationJob, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	releaseID = strings.ToLower(strings.TrimSpace(releaseID))
	if !IsValidSHA256(releaseID) {
		return nil, fmt.Errorf("%w: 无效的发布 ID", ErrInvalidPackage)
	}
	source = strings.ToLower(strings.TrimSpace(source))
	if source == "" {
		source = "runtime"
	}
	if source != "runtime" && source != "controller" {
		return nil, apperrors.BadRequest(apperrors.ERR_INVALID_REQUEST, "source 仅支持 runtime 或 controller")
	}
	if s == nil || s.store == nil || s.jobs == nil {
		return nil, apperrors.Internal("LuaJIT 服务未初始化", nil)
	}
	layout, err := s.resolveSupportedLayout()
	if err != nil {
		return nil, err
	}
	inst := s.newInstaller(layout)
	if err := inst.CheckStopped(ctx); err != nil {
		return nil, err
	}
	_, releaseLease, err := s.beginOperation()
	if err != nil {
		return nil, err
	}
	job, err := s.jobs.Create(ctx, jobs.CreateRequest{
		Kind:           installKind,
		ClusterName:    s.clusterName(),
		Target:         releaseID,
		InstallationID: DefaultInstallationID,
		Operator:       actor,
		Detail:         source,
	})
	if err != nil {
		releaseLease()
		return nil, err
	}
	task := func(taskCtx context.Context) (any, error) {
		timeoutCtx, cancel := context.WithTimeout(taskCtx, luajitJobTimeout)
		defer cancel()
		s.updateProgress(timeoutCtx, job.ID, "prepare", 5, "准备安装 LuaJIT2", -1, -1)
		zipPath, ensureErr := s.store.EnsureAvailable(releaseID)
		if ensureErr != nil {
			appErr := luajitJobError(ensureErr, errCodeInstallFailed)
			s.recordAudit(context.Background(), actor, installKind, releaseID, source, "failed", appErr.ErrorCode, requestID)
			return nil, appErr
		}
		rel, ok := s.store.Get(releaseID)
		if !ok {
			appErr := apperrors.New(500, errCodeInstallFailed, "安装包元数据缺失")
			s.recordAudit(context.Background(), actor, installKind, releaseID, source, "failed", appErr.ErrorCode, requestID)
			return nil, appErr
		}
		layoutNow, resolveErr := s.resolveSupportedLayout()
		if resolveErr != nil {
			appErr := luajitJobError(resolveErr, errCodeInstallFailed)
			s.recordAudit(context.Background(), actor, installKind, releaseID, source, "failed", appErr.ErrorCode, requestID)
			return nil, appErr
		}
		taskInstaller := s.newInstaller(layoutNow)
		state, installErr := taskInstaller.Install(timeoutCtx, rel, zipPath, func(stage string, percent int, detail string) {
			s.updateProgress(timeoutCtx, job.ID, stage, percent, detail, -1, -1)
		})
		if installErr != nil {
			appErr := luajitJobError(installErr, errCodeInstallFailed)
			s.recordAudit(context.Background(), actor, installKind, releaseID, source, "failed", appErr.ErrorCode, requestID)
			return nil, appErr
		}
		if state.ReleaseID != releaseID || !state.CanEnable || state.PackageVersion != rel.Version {
			appErr := apperrors.New(500, errCodeInstallFailed, "安装结果校验失败")
			s.recordAudit(context.Background(), actor, installKind, releaseID, source, "failed", appErr.ErrorCode, requestID)
			return nil, appErr
		}
		s.appendHistory(releaseID, rel.Version)
		s.updateProgress(timeoutCtx, job.ID, "done", 100, "LuaJIT2 安装完成", -1, -1)
		s.recordAudit(context.Background(), actor, installKind, releaseID, source, "success", "", requestID)
		return map[string]any{
			"releaseId":          rel.ID,
			"sha256":             rel.SHA256,
			"version":            rel.Version,
			"installedReleaseId": state.ReleaseID,
			"canEnable":          state.CanEnable,
			"packageVersion":     state.PackageVersion,
			"state":              state,
		}, nil
	}
	if err := s.submitJob(ctx, job, task, releaseLease, errCodeInstallFailed); err != nil {
		return nil, err
	}
	return job, nil
}

// Uninstall submits an asynchronous job that removes LuaJIT2 and restores
// the original DST binary.
func (s *Service) Uninstall(ctx context.Context, actor, requestID string) (*model.OperationJob, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if s == nil || s.jobs == nil {
		return nil, apperrors.Internal("LuaJIT 服务未初始化", nil)
	}
	layout, err := s.resolveSupportedLayout()
	if err != nil {
		return nil, err
	}
	inst := s.newInstaller(layout)
	if err := inst.CheckStopped(ctx); err != nil {
		return nil, err
	}
	_, releaseLease, err := s.beginOperation()
	if err != nil {
		return nil, err
	}
	job, err := s.jobs.Create(ctx, jobs.CreateRequest{
		Kind:           uninstallKind,
		ClusterName:    s.clusterName(),
		Target:         DefaultInstallationID,
		InstallationID: DefaultInstallationID,
		Operator:       actor,
		Detail:         "uninstall",
	})
	if err != nil {
		releaseLease()
		return nil, err
	}
	task := func(taskCtx context.Context) (any, error) {
		timeoutCtx, cancel := context.WithTimeout(taskCtx, luajitJobTimeout)
		defer cancel()
		s.updateProgress(timeoutCtx, job.ID, "prepare", 5, "准备卸载 LuaJIT2", -1, -1)
		layoutNow, resolveErr := s.resolveSupportedLayout()
		if resolveErr != nil {
			appErr := luajitJobError(resolveErr, errCodeInstallFailed)
			s.recordAudit(context.Background(), actor, uninstallKind, DefaultInstallationID, "uninstall", "failed", appErr.ErrorCode, requestID)
			return nil, appErr
		}
		taskInstaller := s.newInstaller(layoutNow)
		uninstallErr := taskInstaller.Uninstall(timeoutCtx, func(stage string, percent int, detail string) {
			s.updateProgress(timeoutCtx, job.ID, stage, percent, detail, -1, -1)
		})
		if uninstallErr != nil {
			appErr := luajitJobError(uninstallErr, errCodeInstallFailed)
			s.recordAudit(context.Background(), actor, uninstallKind, DefaultInstallationID, "uninstall", "failed", appErr.ErrorCode, requestID)
			return nil, appErr
		}
		state := taskInstaller.Inspect()
		s.updateProgress(timeoutCtx, job.ID, "done", 100, "LuaJIT2 已卸载", -1, -1)
		s.recordAudit(context.Background(), actor, uninstallKind, DefaultInstallationID, "uninstall", "success", "", requestID)
		return map[string]any{"state": state, "installed": state.Installed}, nil
	}
	if err := s.submitJob(ctx, job, task, releaseLease, errCodeInstallFailed); err != nil {
		return nil, err
	}
	return job, nil
}

func (s *Service) historyPath() string {
	if s == nil || s.store == nil || s.store.cacheDir == "" {
		return ""
	}
	return filepath.Join(s.store.cacheDir, historyFileName)
}

func (s *Service) loadHistory() historyFile {
	var hist historyFile
	path := s.historyPath()
	if path == "" {
		return hist
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return hist
	}
	if err := json.Unmarshal(data, &hist); err != nil {
		return historyFile{}
	}
	return hist
}

func (s *Service) saveHistory(hist historyFile) error {
	path := s.historyPath()
	if path == "" {
		return nil
	}
	data, err := json.MarshalIndent(hist, "", "  ")
	if err != nil {
		return err
	}
	return fsutil.AtomicWriteFile(path, data, 0o600)
}

func (s *Service) appendHistory(releaseID, version string) {
	hist := s.loadHistory()
	if len(hist.Entries) == 0 || hist.Entries[len(hist.Entries)-1].ReleaseID != releaseID {
		hist.Entries = append(hist.Entries, historyEntry{
			ReleaseID:   releaseID,
			Version:     version,
			InstalledAt: s.nowTime().UTC(),
		})
	}
	hist.LastInstalledReleaseID = releaseID
	_ = s.saveHistory(hist)
}

func (s *Service) releaseAvailable(id string) bool {
	if s == nil || s.store == nil || !IsValidSHA256(id) {
		return false
	}
	if _, ok := s.store.Path(id); ok {
		return true
	}
	for _, pkg := range s.store.bundled {
		if pkg.Release.ID == id || pkg.Release.SHA256 == id {
			return true
		}
	}
	return false
}

// Rollback submits a job that reinstalls the previous cached release from
// installation history.
func (s *Service) Rollback(ctx context.Context, actor, requestID string) (*model.OperationJob, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if s == nil || s.store == nil || s.jobs == nil {
		return nil, apperrors.Internal("LuaJIT 服务未初始化", nil)
	}
	layout, err := s.resolveSupportedLayout()
	if err != nil {
		return nil, err
	}
	inst := s.newInstaller(layout)
	state := inst.Inspect()
	if !state.Installed && !state.NeedsRepair {
		return nil, fmt.Errorf("%w: 当前没有已安装的 LuaJIT2 版本", ErrNotCached)
	}
	if err := inst.CheckStopped(ctx); err != nil {
		return nil, err
	}
	hist := s.loadHistory()
	currentID := state.ReleaseID
	if currentID == "" {
		currentID = hist.LastInstalledReleaseID
	}
	previousID := ""
	previousVersion := ""
	for i := len(hist.Entries) - 1; i >= 0; i-- {
		entry := hist.Entries[i]
		if entry.ReleaseID == "" || entry.ReleaseID == currentID {
			continue
		}
		if s.releaseAvailable(entry.ReleaseID) {
			previousID = entry.ReleaseID
			previousVersion = entry.Version
			break
		}
	}
	if previousID == "" {
		return nil, fmt.Errorf("%w: 没有可回滚的历史缓存版本", ErrNotCached)
	}

	_, releaseLease, err := s.beginOperation()
	if err != nil {
		return nil, err
	}
	job, err := s.jobs.Create(ctx, jobs.CreateRequest{
		Kind:           rollbackKind,
		ClusterName:    s.clusterName(),
		Target:         previousID,
		InstallationID: DefaultInstallationID,
		Operator:       actor,
		Detail:         "rollback",
	})
	if err != nil {
		releaseLease()
		return nil, err
	}
	task := func(taskCtx context.Context) (any, error) {
		timeoutCtx, cancel := context.WithTimeout(taskCtx, luajitJobTimeout)
		defer cancel()
		s.updateProgress(timeoutCtx, job.ID, "prepare", 5, "准备回滚 LuaJIT2", -1, -1)
		zipPath, ensureErr := s.store.EnsureAvailable(previousID)
		if ensureErr != nil {
			appErr := luajitJobError(ensureErr, errCodeInstallFailed)
			s.recordAudit(context.Background(), actor, rollbackKind, previousID, "rollback", "failed", appErr.ErrorCode, requestID)
			return nil, appErr
		}
		rel, ok := s.store.Get(previousID)
		if !ok {
			appErr := apperrors.New(500, errCodeInstallFailed, "回滚版本元数据缺失")
			s.recordAudit(context.Background(), actor, rollbackKind, previousID, "rollback", "failed", appErr.ErrorCode, requestID)
			return nil, appErr
		}
		layoutNow, resolveErr := s.resolveSupportedLayout()
		if resolveErr != nil {
			appErr := luajitJobError(resolveErr, errCodeInstallFailed)
			s.recordAudit(context.Background(), actor, rollbackKind, previousID, "rollback", "failed", appErr.ErrorCode, requestID)
			return nil, appErr
		}
		taskInstaller := s.newInstaller(layoutNow)
		newState, installErr := taskInstaller.Install(timeoutCtx, rel, zipPath, func(stage string, percent int, detail string) {
			s.updateProgress(timeoutCtx, job.ID, stage, percent, detail, -1, -1)
		})
		if installErr != nil {
			appErr := luajitJobError(installErr, errCodeInstallFailed)
			s.recordAudit(context.Background(), actor, rollbackKind, previousID, "rollback", "failed", appErr.ErrorCode, requestID)
			return nil, appErr
		}
		if newState.ReleaseID != previousID || !newState.CanEnable || newState.PackageVersion != rel.Version {
			appErr := apperrors.New(500, errCodeInstallFailed, "回滚安装结果校验失败")
			s.recordAudit(context.Background(), actor, rollbackKind, previousID, "rollback", "failed", appErr.ErrorCode, requestID)
			return nil, appErr
		}
		s.appendHistory(previousID, rel.Version)
		s.updateProgress(timeoutCtx, job.ID, "done", 100, "LuaJIT2 回滚完成", -1, -1)
		s.recordAudit(context.Background(), actor, rollbackKind, previousID, "rollback", "success", "", requestID)
		return map[string]any{
			"releaseId":          rel.ID,
			"sha256":             rel.SHA256,
			"version":            rel.Version,
			"previousReleaseId":  currentID,
			"previousVersion":    previousVersion,
			"installedReleaseId": newState.ReleaseID,
			"canEnable":          newState.CanEnable,
			"packageVersion":     newState.PackageVersion,
			"state":              newState,
		}, nil
	}
	if err := s.submitJob(ctx, job, task, releaseLease, errCodeInstallFailed); err != nil {
		return nil, err
	}
	return job, nil
}

// LegacyModeFromBin maps legacy cluster-level Bin values to a per-world
// runtimeMode. Unknown values return "".
func LegacyModeFromBin(bin int) string {
	return levelConfig.LegacyRuntimeModeFromBin(bin)
}

func isValidMode(mode string) bool {
	switch mode {
	case ModeGame, ModeLuaJIT, ModeArenaGC:
		return true
	}
	return false
}

func vmTypeToMode(vmType string) string {
	return levelConfig.RuntimeModeFromVMType(vmType)
}

func (s *Service) clusterName() string {
	if s != nil && s.dstCfg != nil {
		if c, err := s.dstCfg.GetDstConfig(""); err == nil && strings.TrimSpace(c.Cluster) != "" {
			return strings.TrimSpace(c.Cluster)
		}
	}
	return "Cluster_1"
}

func (s *Service) clusterConfig(cluster string) dstConfig.DstConfig {
	if s == nil || s.dstCfg == nil {
		return dstConfig.DstConfig{}
	}
	cfg, err := s.dstCfg.GetDstConfig(cluster)
	if err != nil {
		return dstConfig.DstConfig{}
	}
	return cfg
}

func (s *Service) clusterPath(cluster string) string {
	dcfg := s.clusterConfig(cluster)
	if strings.TrimSpace(dcfg.Persistent_storage_root) != "" {
		confDir := strings.TrimSpace(dcfg.Conf_dir)
		if confDir == "" {
			confDir = "DoNotStarveTogether"
		}
		return filepath.Join(dcfg.Persistent_storage_root, confDir, cluster)
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		home = "/root"
	}
	if runtime.GOOS == "windows" {
		return filepath.Join(home, "Documents", "klei", "DoNotStarveTogether", cluster)
	}
	return filepath.Join(home, ".klei", "DoNotStarveTogether", cluster)
}

func parseWorldProcessArgs(args []string) (cluster, shard, vmType string) {
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == worldProcessArgsCluster && i+1 < len(args):
			cluster = args[i+1]
			i++
		case strings.HasPrefix(arg, worldProcessArgsCluster+"="):
			cluster = strings.TrimPrefix(arg, worldProcessArgsCluster+"=")
		case arg == worldProcessArgsShard && i+1 < len(args):
			shard = args[i+1]
			i++
		case strings.HasPrefix(arg, worldProcessArgsShard+"="):
			shard = strings.TrimPrefix(arg, worldProcessArgsShard+"=")
		case arg == worldProcessArgVMMode && i+1 < len(args):
			vmType = args[i+1]
			i++
		case strings.HasPrefix(arg, worldProcessArgVMMode+"="):
			vmType = strings.TrimPrefix(arg, worldProcessArgVMMode+"=")
		}
	}
	return cluster, shard, vmType
}

func (s *Service) detectWorldProcess(cluster, uuid string) (running bool, vmType string) {
	if s.worldRunning != nil {
		return s.worldRunning(cluster, uuid), ""
	}
	if runtime.GOOS != "linux" {
		return false, ""
	}
	layout, err := s.resolveLayout()
	if err != nil || layout == nil {
		return false, ""
	}
	snapshots, err := scanProcessSnapshots()
	if err != nil {
		return false, ""
	}
	for _, snap := range matchingProcesses(snapshots, layout, os.Getpid()) {
		procCluster, procShard, procVM := parseWorldProcessArgs(snap.Cmdline)
		if procShard == "" {
			continue
		}
		if procCluster != "" && procCluster != cluster {
			continue
		}
		if procShard != uuid {
			continue
		}
		return true, procVM
	}
	return false, ""
}

// Mode saves the desired per-world runtime mode (game|luajit|arena-gc) and
// reports the currently running mode when the world is running.
func (s *Service) Mode(ctx context.Context, worldUUID, mode string) (ModeResult, error) {
	mode = strings.ToLower(strings.TrimSpace(mode))
	if !isValidMode(mode) {
		return ModeResult{}, apperrors.BadRequest(apperrors.ERR_INVALID_REQUEST, "mode 仅支持 game、luajit 或 arena-gc")
	}
	worldUUID = strings.TrimSpace(worldUUID)
	if worldUUID == "" || !validate.SafeName(worldUUID) {
		return ModeResult{}, apperrors.BadRequest(apperrors.ERR_INVALID_REQUEST, "缺少或无效的 worldUuid")
	}
	if s == nil || s.levelSvc == nil {
		return ModeResult{}, apperrors.Internal("世界服务未初始化", nil)
	}
	cluster := s.clusterName()
	var found *levelConfig.LevelInfo
	for _, lv := range s.levelSvc.GetLevelList(cluster) {
		if lv.Uuid == worldUUID || (lv.LevelName != "" && lv.LevelName == worldUUID) {
			copyLv := lv
			found = &copyLv
			break
		}
	}
	if found == nil {
		return ModeResult{}, apperrors.NotFound(apperrors.ERR_NOT_FOUND, "世界不存在: "+worldUUID)
	}
	uuid := found.Uuid
	lv := *found
	lv.RuntimeMode = mode
	if err := s.levelSvc.UpdateLevel(cluster, &lv); err != nil {
		return ModeResult{}, apperrors.Internal("保存世界运行模式失败", err)
	}
	levelJSON := filepath.Join(s.clusterPath(cluster), "level.json")
	if err := levelConfig.UpdateLevelRuntimeMode(levelJSON, uuid, mode, ""); err != nil {
		return ModeResult{}, apperrors.Internal("保存世界运行模式失败", err)
	}
	_, storedLast := levelConfig.ReadLevelRuntimeMode(levelJSON, uuid)
	running, vmType := s.detectWorldProcess(cluster, uuid)
	result := ModeResult{
		WorldUUID:       uuid,
		Mode:            mode,
		LastRuntimeMode: storedLast,
	}
	if running {
		actual := vmTypeToMode(vmType)
		if actual == "" && isValidMode(storedLast) {
			actual = storedLast
		}
		if actual == "" && isValidMode(lv.RuntimeMode) {
			actual = lv.RuntimeMode
		}
		if actual == "" {
			actual = LegacyModeFromBin(s.clusterConfig(cluster).Bin)
		}
		if actual != "" {
			copyActual := actual
			result.ActualMode = &copyActual
			if actual != storedLast {
				if err := levelConfig.UpdateLevelRuntimeMode(levelJSON, uuid, "", actual); err == nil {
					result.LastRuntimeMode = actual
				}
			}
		}
		result.RestartRequired = actual == "" || actual != mode
	}
	return result, nil
}

// RelayGrant creates a short-lived single-package token for a cached release.
func (s *Service) RelayGrant(ctx context.Context, releaseID string) (string, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return "", err
		}
	}
	releaseID = strings.TrimSpace(releaseID)
	if !IsValidSHA256(releaseID) {
		return "", fmt.Errorf("%w: 无效的发布 ID", ErrInvalidPackage)
	}
	if s == nil || s.store == nil {
		return "", errors.New("luajit package store is not configured")
	}
	if _, ok := s.store.Path(releaseID); !ok {
		return "", fmt.Errorf("%w: %s", ErrNotCached, releaseID)
	}
	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", fmt.Errorf("生成传包凭据失败: %w", err)
	}
	token := hex.EncodeToString(raw[:])
	now := s.nowTime()
	s.relayMu.Lock()
	defer s.relayMu.Unlock()
	if s.relayTokens == nil {
		s.relayTokens = make(map[string]relayGrant)
	}
	for key, grant := range s.relayTokens {
		if !now.Before(grant.Expires) {
			delete(s.relayTokens, key)
		}
	}
	if len(s.relayTokens) >= maxRelayTokens {
		return "", fmt.Errorf("%w: 传包凭据数量已达上限", ErrLeaseBusy)
	}
	s.relayTokens[token] = relayGrant{ReleaseID: releaseID, Expires: now.Add(relayTokenTTL)}
	return token, nil
}

// OpenRelay validates a relay token and opens the cached package archive. The
// comparison is constant time across active tokens.
func (s *Service) OpenRelay(token, releaseID string) (io.ReadCloser, Release, error) {
	token = strings.TrimSpace(token)
	releaseID = strings.TrimSpace(releaseID)
	if token == "" || releaseID == "" || s == nil || s.store == nil {
		return nil, Release{}, ErrRelayToken
	}
	now := s.nowTime()
	s.relayMu.Lock()
	var grant *relayGrant
	for key, entry := range s.relayTokens {
		if subtle.ConstantTimeCompare([]byte(key), []byte(token)) == 1 {
			if !now.Before(entry.Expires) {
				delete(s.relayTokens, key)
				s.relayMu.Unlock()
				return nil, Release{}, ErrRelayToken
			}
			copyEntry := entry
			grant = &copyEntry
			break
		}
	}
	for key, entry := range s.relayTokens {
		if !now.Before(entry.Expires) {
			delete(s.relayTokens, key)
		}
	}
	s.relayMu.Unlock()
	if grant == nil || grant.ReleaseID != releaseID {
		return nil, Release{}, ErrRelayToken
	}
	zipPath, ok := s.store.Path(releaseID)
	if !ok {
		return nil, Release{}, fmt.Errorf("%w: %s", ErrNotCached, releaseID)
	}
	rel, ok := s.store.Get(releaseID)
	if !ok {
		return nil, Release{}, fmt.Errorf("%w: %s", ErrNotCached, releaseID)
	}
	f, err := os.Open(zipPath)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, Release{}, fmt.Errorf("%w: %s", ErrNotCached, releaseID)
		}
		return nil, Release{}, err
	}
	return f, rel, nil
}
