package room

import (
	"context"
	"crypto/sha256"
	"dst-admin-go/internal/platform/audit"
	"dst-admin-go/internal/platform/config"
	apperrors "dst-admin-go/internal/platform/errors"
	"dst-admin-go/internal/platform/fsutil"
	"dst-admin-go/internal/platform/jobs"
	"dst-admin-go/internal/service/archive"
	"dst-admin-go/internal/service/dstConfig"
	"dst-admin-go/internal/service/game"
	"dst-admin-go/internal/service/gameConfig"
	"dst-admin-go/internal/service/level"
	"dst-admin-go/internal/service/levelConfig"
	"dst-admin-go/internal/service/savehealth"
	"dst-admin-go/internal/worker"
	"encoding/hex"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	defaultClusterName = "Cluster_1"
	maskedToken        = "********"
	defaultDataDir     = "./"
)

// Service implements the room domain: overview, cluster configuration, access
// lists, room-wide process actions and health checks.
type Service struct {
	cfg        *config.Config
	dstCfg     dstConfig.Config
	gameCfg    *gameConfig.GameConfig
	resolver   *archive.PathResolver
	gameProc   game.Process
	levelSvc   *level.LevelService
	saveHealth *savehealth.Service
	audits     *audit.Service
	jobs       *jobs.Service
	runner     *worker.Runner

	mu sync.Mutex
}

// NewService constructs the room domain service. Optional dependencies may be
// nil; methods degrade gracefully where possible.
func NewService(
	cfg *config.Config,
	dstCfg dstConfig.Config,
	gameCfg *gameConfig.GameConfig,
	resolver *archive.PathResolver,
	gameProc game.Process,
	levelSvc *level.LevelService,
	saveHealth *savehealth.Service,
	audits *audit.Service,
	jobsSvc *jobs.Service,
	runner *worker.Runner,
) *Service {
	return &Service{
		cfg:        cfg,
		dstCfg:     dstCfg,
		gameCfg:    gameCfg,
		resolver:   resolver,
		gameProc:   gameProc,
		levelSvc:   levelSvc,
		saveHealth: saveHealth,
		audits:     audits,
		jobs:       jobsSvc,
		runner:     runner,
	}
}

// ClusterName returns the currently configured room cluster name.
func (s *Service) ClusterName() string {
	return s.cluster()
}

func (s *Service) cluster() string {
	if s != nil && s.dstCfg != nil {
		if c, err := s.dstCfg.GetDstConfig(""); err == nil {
			if name := strings.TrimSpace(c.Cluster); name != "" {
				return name
			}
		}
	}
	return defaultClusterName
}

func (s *Service) dataDir() string {
	if s.cfg != nil && strings.TrimSpace(s.cfg.DataDir) != "" {
		return s.cfg.DataDir
	}
	return defaultDataDir
}

func appError(status int, code, message string, details any) *apperrors.AppError {
	e := apperrors.New(status, code, message)
	if details != nil {
		apperrors.WithDetails(e, details)
	}
	return e
}

func hashBytes(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func normalizeETag(v string) string {
	v = strings.TrimSpace(v)
	v = strings.TrimPrefix(v, "W/")
	v = strings.TrimSpace(v)
	v = strings.Trim(v, `"`)
	return strings.TrimSpace(v)
}

// backupFile copies src to <DataDir>/backups/room/<utc timestamp>-<name>.
// Missing sources are skipped.
func (s *Service) backupFile(src, name string) error {
	info, err := os.Stat(src)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	if !info.Mode().IsRegular() {
		return nil
	}
	dir := filepath.Join(s.dataDir(), "backups", "room")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	ts := time.Now().UTC().Format("20060102T150405.000000000Z")
	dst := filepath.Join(dir, ts+"-"+name)
	return fsutil.CopyFile(src, dst, 0)
}

func (s *Service) recordAudit(ctx context.Context, clusterName, actor, action, target, detail, requestID string) {
	if s.audits == nil {
		return
	}
	if strings.TrimSpace(actor) == "" {
		actor = "system"
	}
	if err := s.audits.Record(ctx, audit.Entry{
		ClusterName: clusterName,
		Actor:       actor,
		Action:      action,
		Target:      target,
		Detail:      detail,
		Result:      "success",
		RequestID:   requestID,
	}); err != nil {
		log.Printf("记录审计日志失败: %v", err)
	}
}

// Overview aggregates room, world, process and save-health state.
func (s *Service) Overview(ctx context.Context) (Overview, error) {
	now := time.Now().UTC()
	clusterName := s.cluster()
	out := Overview{
		ClusterName: clusterName,
		Worlds:      []WorldSummary{},
		LuaJit:      LuaJitSummary{Installed: false, Version: ""},
		GeneratedAt: now.Format(time.RFC3339),
	}

	if s.levelSvc != nil {
		for _, lv := range s.levelSvc.GetLevelList(clusterName) {
			item := WorldSummary{
				Uuid:     lv.Uuid,
				Name:     lv.LevelName,
				IsMaster: lv.IsMaster,
				Status:   "stopped",
				Port:     lv.ServerIni.ServerPort,
			}
			if s.gameProc != nil {
				if running, err := s.gameProc.Status(clusterName, lv.Uuid); err == nil {
					item.Running = running
				}
				if item.Running {
					item.Status = "running"
					ps := s.gameProc.PsAuxSpecified(clusterName, lv.Uuid)
					if cpu, err := strconv.ParseFloat(strings.TrimSpace(ps.CpuUage), 64); err == nil && cpu >= 0 {
						item.CpuPercent = new(cpu)
					}
					if rssKB, err := strconv.ParseInt(strings.TrimSpace(ps.RSS), 10, 64); err == nil && rssKB >= 0 {
						item.RssBytes = new(rssKB * 1024)
					}
				}
			}
			if item.Running {
				out.RunningWorlds++
			}
			out.Worlds = append(out.Worlds, item)
		}
	}
	out.TotalWorlds = len(out.Worlds)

	if s.saveHealth != nil {
		summary := &SaveHealthSummary{Status: "ok"}
		report, err := s.saveHealth.Check(clusterName)
		if err != nil {
			summary.Status = "error"
			summary.IssueCount = 1
			summary.Issues = []string{err.Error()}
		} else {
			issues := make([]string, 0, len(report.Issues)+len(report.Warnings))
			issues = append(issues, report.Issues...)
			issues = append(issues, report.Warnings...)
			summary.IssueCount = len(issues)
			if len(issues) > 0 {
				summary.Issues = issues
			}
			switch {
			case !report.Healthy:
				summary.Status = "error"
			case len(report.Warnings) > 0:
				summary.Status = "warn"
			}
		}
		out.SaveHealth = summary
	}

	return out, nil
}

// worlds returns the current level list or an empty slice when unavailable.
func (s *Service) worlds() []levelConfig.LevelInfo {
	return s.worldsFor(s.cluster())
}

// worldsFor returns the level list for cluster or nil when unavailable.
func (s *Service) worldsFor(clusterName string) []levelConfig.LevelInfo {
	if s.levelSvc == nil {
		return nil
	}
	return s.levelSvc.GetLevelList(clusterName)
}
