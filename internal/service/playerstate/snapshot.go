package playerstate

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"strings"
	"sync"
	"time"

	"dst-admin-go/internal/platform/config"
	apperrors "dst-admin-go/internal/platform/errors"
	"dst-admin-go/internal/platform/validate"
	"dst-admin-go/internal/service/archive"
	"dst-admin-go/internal/service/dstConfig"
	"dst-admin-go/internal/service/game"
	"dst-admin-go/internal/service/gameConfig"
	"dst-admin-go/internal/service/level"
	"dst-admin-go/internal/service/levelConfig"
	"dst-admin-go/internal/service/playerinventory"

	"gorm.io/gorm"
)

const (
	defaultClusterName    = "Cluster_1"
	defaultCommandTimeout = 2 * time.Second
	defaultCacheTTL       = 2 * time.Second
	defaultPollInterval   = 25 * time.Millisecond
	maxSnapshotPayload    = 4 << 20
	maxReadPerPoll        = 1 << 20
	statusCheckEvery      = 6
	errSnapshotParseCode  = "ERR_SNAPSHOT_PARSE"
)

type cacheEntry struct {
	snapshot WorldSnapshot
	expires  time.Time
}

type snapshotFlight struct {
	done chan struct{}
	snap WorldSnapshot
	err  error
}

// Service gathers live player snapshots, aggregates known-player identities
// and merges player event history.
type Service struct {
	cfg         *config.Config
	db          *gorm.DB
	dstCfg      dstConfig.Config
	levelSvc    *level.LevelService
	gameProc    game.Process
	resolver    *archive.PathResolver
	gameCfg     *gameConfig.GameConfig
	invSvc      *playerinventory.Service
	clusterName string

	mu       sync.Mutex
	cache    map[string]cacheEntry
	inflight map[string]*snapshotFlight

	commandTimeout time.Duration
	cacheTTL       time.Duration
	pollInterval   time.Duration
}

// NewService constructs a playerstate service. Optional dependencies may be nil.
func NewService(
	cfg *config.Config,
	db *gorm.DB,
	dstCfg dstConfig.Config,
	levelSvc *level.LevelService,
	gameProc game.Process,
	resolver *archive.PathResolver,
	gameCfg *gameConfig.GameConfig,
	invSvc *playerinventory.Service,
) *Service {
	return &Service{
		cfg:            cfg,
		db:             db,
		dstCfg:         dstCfg,
		levelSvc:       levelSvc,
		gameProc:       gameProc,
		resolver:       resolver,
		gameCfg:        gameCfg,
		invSvc:         invSvc,
		cache:          make(map[string]cacheEntry),
		inflight:       make(map[string]*snapshotFlight),
		commandTimeout: defaultCommandTimeout,
		cacheTTL:       defaultCacheTTL,
		pollInterval:   defaultPollInterval,
	}
}

// SetCommandTimeout overrides the snapshot wait timeout.
func (s *Service) SetCommandTimeout(d time.Duration) {
	if s != nil && d > 0 {
		s.commandTimeout = d
	}
}

// SetCacheTTL overrides the snapshot cache lifetime. A non-positive value
// disables caching.
func (s *Service) SetCacheTTL(d time.Duration) {
	if s != nil {
		s.cacheTTL = d
	}
}

// SetClusterName overrides the cluster used by the service (primarily tests).
func (s *Service) SetClusterName(name string) {
	if s != nil {
		s.clusterName = strings.TrimSpace(name)
	}
}

func (s *Service) cluster() string {
	if s == nil {
		return defaultClusterName
	}
	if name := strings.TrimSpace(s.clusterName); name != "" {
		return name
	}
	if s.dstCfg != nil {
		if cfg, err := s.dstCfg.GetDstConfig(""); err == nil {
			if name := strings.TrimSpace(cfg.Cluster); name != "" {
				return name
			}
		}
	}
	return defaultClusterName
}

func (s *Service) resolveWorld(cluster, world string) (levelConfig.LevelInfo, error) {
	if s.levelSvc == nil {
		return levelConfig.LevelInfo{}, apperrors.Internal("世界服务未初始化", nil)
	}
	id := strings.TrimSpace(world)
	if id == "" {
		return levelConfig.LevelInfo{}, apperrors.NotFound(apperrors.ERR_NOT_FOUND, "世界不存在")
	}
	for _, lv := range s.levelSvc.GetLevelList(cluster) {
		if lv.Uuid == id || (lv.LevelName != "" && lv.LevelName == id) {
			return lv, nil
		}
	}
	return levelConfig.LevelInfo{}, apperrors.NotFound(apperrors.ERR_NOT_FOUND, "世界不存在: "+id)
}

func (s *Service) worldRunning(cluster, levelName string) (bool, error) {
	if s.gameProc == nil {
		return false, apperrors.Internal("游戏进程服务未初始化", nil)
	}
	running, err := s.gameProc.Status(cluster, levelName)
	if err != nil {
		return false, apperrors.Internal("读取世界运行状态失败", err)
	}
	return running, nil
}

// SnapshotWorld gathers a live player snapshot for one world. Concurrent
// callers for the same world share a single command; successful results are
// cached briefly.
func (s *Service) SnapshotWorld(ctx context.Context, world string) (WorldSnapshot, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	cluster := dstConfig.ClusterFor(ctx, s.cluster)
	lv, err := s.resolveWorld(cluster, world)
	if err != nil {
		return WorldSnapshot{}, err
	}
	running, err := s.worldRunning(cluster, lv.Uuid)
	if err != nil {
		return WorldSnapshot{}, err
	}
	if !running {
		return WorldSnapshot{}, apperrors.Conflict(apperrors.ERR_WORLD_NOT_RUNNING, "世界未运行，无法获取玩家快照")
	}

	key := cluster + "\x00" + lv.Uuid
	s.mu.Lock()
	if s.cache != nil && s.cacheTTL > 0 {
		if entry, ok := s.cache[key]; ok && time.Now().Before(entry.expires) {
			s.mu.Unlock()
			return entry.snapshot, nil
		}
	}
	if flight, ok := s.inflight[key]; ok {
		s.mu.Unlock()
		select {
		case <-flight.done:
			return flight.snap, flight.err
		case <-ctx.Done():
			return WorldSnapshot{}, apperrors.New(504, apperrors.ERR_SNAPSHOT_TIMEOUT, "玩家快照超时")
		}
	}
	flight := &snapshotFlight{done: make(chan struct{})}
	if s.inflight == nil {
		s.inflight = make(map[string]*snapshotFlight)
	}
	s.inflight[key] = flight
	s.mu.Unlock()

	snap, snapErr := s.collectSnapshot(ctx, cluster, lv)

	s.mu.Lock()
	flight.snap = snap
	flight.err = snapErr
	if snapErr == nil && s.cacheTTL > 0 {
		if s.cache == nil {
			s.cache = make(map[string]cacheEntry)
		}
		s.cache[key] = cacheEntry{snapshot: snap, expires: time.Now().Add(s.cacheTTL)}
	}
	delete(s.inflight, key)
	close(flight.done)
	s.mu.Unlock()

	return snap, snapErr
}

func (s *Service) collectSnapshot(ctx context.Context, cluster string, lv levelConfig.LevelInfo) (WorldSnapshot, error) {
	if s.resolver == nil {
		return WorldSnapshot{}, apperrors.Internal("路径解析服务未初始化", nil)
	}
	if !validate.SafeName(lv.Uuid) {
		return WorldSnapshot{}, apperrors.BadRequest(apperrors.ERR_INVALID_PARAMS, "非法的世界 uuid")
	}
	if s.gameProc == nil {
		return WorldSnapshot{}, apperrors.Internal("游戏进程服务未初始化", nil)
	}
	logPath := s.resolver.ServerLogPath(cluster, lv.Uuid)
	offset := int64(0)
	if info, err := os.Stat(logPath); err == nil {
		offset = info.Size()
	}
	requestID, err := newRequestID()
	if err != nil {
		return WorldSnapshot{}, apperrors.Internal("生成请求标识失败", err)
	}
	if err := s.gameProc.Command(cluster, lv.Uuid, buildSnapshotCommand(requestID)); err != nil {
		return WorldSnapshot{}, apperrors.Internal("发送快照命令失败: "+err.Error(), err)
	}

	timeout := s.commandTimeout
	if timeout <= 0 {
		timeout = defaultCommandTimeout
	}
	poll := s.pollInterval
	if poll <= 0 {
		poll = defaultPollInterval
	}
	var running func() bool
	if s.gameProc != nil {
		running = func() bool {
			ok, statusErr := s.gameProc.Status(cluster, lv.Uuid)
			if statusErr != nil {
				return true
			}
			return ok
		}
	}

	raw, err := readMarker(ctx, logPath, requestID, offset, timeout, poll, running)
	if err != nil {
		return WorldSnapshot{}, err
	}
	payload, err := parseSnapshotPayload(raw)
	if err != nil {
		message := "玩家快照解析失败"
		if payload.Error != "" {
			message = "玩家快照脚本错误: " + payload.Error
		}
		return WorldSnapshot{}, apperrors.New(502, errSnapshotParseCode, message)
	}
	roles := s.loadAccessRoles(cluster)
	players := make([]PlayerSnapshot, 0, len(payload.Players))
	for _, p := range payload.Players {
		p.WorldUUID = lv.Uuid
		p.Roles = roles.rolesFor(p.KuID, p.SteamID)
		if p.Roles == nil {
			p.Roles = []string{}
		}
		players = append(players, p)
	}
	return WorldSnapshot{
		WorldUUID:   lv.Uuid,
		RequestedAt: time.Now().UTC(),
		World:       payload.World,
		Players:     players,
	}, nil
}

func newRequestID() (string, error) {
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}

// readMarker waits for the request marker to be appended to the world log. It
// handles partial lines, chunked writes, and truncation/rotation.
func readMarker(
	ctx context.Context,
	logPath string,
	requestID string,
	offset int64,
	timeout time.Duration,
	poll time.Duration,
	running func() bool,
) ([]byte, error) {
	startMarker := []byte(snapshotMarkerPrefix + requestID + "@@")
	endMarker := []byte(snapshotMarkerSuffix)
	deadline := time.Now().Add(timeout)
	var buf []byte
	checks := 0

	for {
		if ctx.Err() != nil {
			return nil, apperrors.New(504, apperrors.ERR_SNAPSHOT_TIMEOUT, "玩家快照超时")
		}
		if running != nil {
			if checks == 0 || checks%statusCheckEvery == 0 {
				if !running() {
					return nil, apperrors.Conflict(apperrors.ERR_WORLD_NOT_RUNNING, "世界已停止，无法完成玩家快照")
				}
			}
		}
		checks++

		data, newOffset, rotated, err := readLogFromOffset(logPath, offset)
		if err == nil {
			offset = newOffset
			if rotated {
				buf = nil
			}
			if len(data) > 0 {
				buf = append(buf, data...)
				if len(buf) > maxSnapshotPayload {
					buf = buf[len(buf)-maxSnapshotPayload:]
				}
			}
			if idx := bytes.Index(buf, startMarker); idx >= 0 {
				rest := buf[idx+len(startMarker):]
				if endIdx := bytes.Index(rest, endMarker); endIdx >= 0 {
					payload := make([]byte, endIdx)
					copy(payload, rest[:endIdx])
					return payload, nil
				}
			}
		}

		if time.Now().After(deadline) {
			return nil, apperrors.New(504, apperrors.ERR_SNAPSHOT_TIMEOUT, "等待玩家快照超时")
		}
		if poll <= 0 {
			poll = defaultPollInterval
		}
		select {
		case <-ctx.Done():
			return nil, apperrors.New(504, apperrors.ERR_SNAPSHOT_TIMEOUT, "玩家快照超时")
		case <-time.After(poll):
		}
	}
}

func readLogFromOffset(logPath string, offset int64) ([]byte, int64, bool, error) {
	info, err := os.Stat(logPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, 0, offset > 0, nil
		}
		return nil, offset, false, err
	}
	rotated := false
	if info.Size() < offset {
		offset = 0
		rotated = true
	}
	if info.Size() == offset {
		return nil, offset, rotated, nil
	}
	f, err := os.Open(logPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, 0, true, nil
		}
		return nil, offset, rotated, err
	}
	defer f.Close()
	if _, err := f.Seek(offset, io.SeekStart); err != nil {
		return nil, offset, rotated, err
	}
	data, err := io.ReadAll(io.LimitReader(f, maxReadPerPoll))
	if err != nil {
		return nil, offset, rotated, err
	}
	return data, offset + int64(len(data)), rotated, nil
}

// Online returns snapshots for one explicit world or aggregates every running
// world when world is empty or "all". Per-world failures are reported without
// discarding successful worlds.
func (s *Service) Online(ctx context.Context, world string) (OnlineResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	cluster := dstConfig.ClusterFor(ctx, s.cluster)
	ctx = dstConfig.WithCluster(ctx, cluster)
	target := strings.TrimSpace(world)
	if target != "" && !strings.EqualFold(target, "all") {
		snap, err := s.SnapshotWorld(ctx, target)
		if err != nil {
			return OnlineResult{}, err
		}
		return OnlineResult{
			Worlds:      []WorldSnapshot{snap},
			Errors:      []WorldError{},
			RequestedAt: snap.RequestedAt,
		}, nil
	}
	if s.levelSvc == nil {
		return OnlineResult{}, apperrors.Internal("世界服务未初始化", nil)
	}
	levels := s.levelSvc.GetLevelList(cluster)
	type worldResult struct {
		uuid string
		snap WorldSnapshot
		err  error
	}
	runningLevels := make([]levelConfig.LevelInfo, 0, len(levels))
	for _, lv := range levels {
		running, err := s.worldRunning(cluster, lv.Uuid)
		if err != nil || !running {
			continue
		}
		runningLevels = append(runningLevels, lv)
	}
	results := make([]worldResult, len(runningLevels))
	var wg sync.WaitGroup
	for i := range runningLevels {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			lv := runningLevels[idx]
			snap, err := s.SnapshotWorld(ctx, lv.Uuid)
			results[idx] = worldResult{uuid: lv.Uuid, snap: snap, err: err}
		}(i)
	}
	wg.Wait()

	out := OnlineResult{
		Worlds:      make([]WorldSnapshot, 0, len(results)),
		Errors:      []WorldError{},
		RequestedAt: time.Now().UTC(),
	}
	for _, r := range results {
		if r.err != nil {
			code := apperrors.ERR_INTERNAL
			message := r.err.Error()
			if appErr, ok := apperrors.As(r.err); ok {
				if appErr.ErrorCode != "" {
					code = appErr.ErrorCode
				}
				if appErr.Message != "" {
					message = appErr.Message
				}
			}
			out.Errors = append(out.Errors, WorldError{WorldUUID: r.uuid, ErrorCode: code, Message: message})
			continue
		}
		out.Worlds = append(out.Worlds, r.snap)
	}
	return out, nil
}

type accessRoles struct {
	admin     map[string]bool
	whitelist map[string]bool
	blacklist map[string]bool
}

func (a accessRoles) rolesFor(kuID, steamID string) []string {
	roles := []string{}
	ku := strings.ToUpper(strings.TrimSpace(kuID))
	steam := strings.TrimSpace(steamID)
	matches := func(set map[string]bool) bool {
		if set == nil {
			return false
		}
		if ku != "" && set[ku] {
			return true
		}
		return steam != "" && set[steam]
	}
	if matches(a.admin) {
		roles = append(roles, "admin")
	}
	if matches(a.whitelist) {
		roles = append(roles, "whitelisted")
	}
	if matches(a.blacklist) {
		roles = append(roles, "banned")
	}
	return roles
}

func listKeySet(items []string) map[string]bool {
	set := make(map[string]bool, len(items))
	for _, item := range items {
		key := strings.ToUpper(strings.TrimSpace(item))
		if key == "" || key == "-" {
			continue
		}
		set[key] = true
	}
	return set
}

func (s *Service) loadAccessRoles(cluster string) accessRoles {
	result := accessRoles{}
	if s.gameCfg == nil {
		return result
	}
	if list, err := s.gameCfg.GetAdminList(cluster); err == nil {
		result.admin = listKeySet(list)
	}
	if list, err := s.gameCfg.GetWhithList(cluster); err == nil {
		result.whitelist = listKeySet(list)
	}
	if list, err := s.gameCfg.GetBlackList(cluster); err == nil {
		result.blacklist = listKeySet(list)
	}
	return result
}
