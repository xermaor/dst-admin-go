package handler

import (
	"runtime"
	"time"

	"dst-admin-go/internal/model"
	"dst-admin-go/internal/platform/config"
	"dst-admin-go/internal/platform/jobs"
	"dst-admin-go/internal/platform/locks"
	"dst-admin-go/internal/platform/response"
	"dst-admin-go/internal/platform/sse"
	"dst-admin-go/internal/platform/version"
	"dst-admin-go/internal/service/login"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// V2SystemDeps carries the platform components reported by diagnostics.
type V2SystemDeps struct {
	Cfg       *config.Config
	DB        *gorm.DB
	Jobs      *jobs.Service
	Hub       *sse.Hub
	Leases    *locks.LeaseManager
	Login     *login.LoginService
	Ready     func() (bool, string)
	StartedAt time.Time
}

// V2SystemHandler exposes system diagnostics.
type V2SystemHandler struct {
	deps V2SystemDeps
}

// NewV2SystemHandler constructs a V2SystemHandler.
func NewV2SystemHandler(deps V2SystemDeps) *V2SystemHandler {
	return &V2SystemHandler{deps: deps}
}

// RegisterProtected mounts authenticated system routes.
func (h *V2SystemHandler) RegisterProtected(p *gin.RouterGroup) {
	p.GET("/system/diagnostics", h.Diagnostics)
}

func (h *V2SystemHandler) Diagnostics(c *gin.Context) {
	deps := h.deps
	now := time.Now().UTC()

	dataDir := ""
	bindAddress := ""
	port := ""
	configValid := false
	if deps.Cfg != nil {
		dataDir = deps.Cfg.DataDir
		bindAddress = deps.Cfg.BindAddress
		port = deps.Cfg.Port
		configValid = deps.Cfg.Validate() == nil
	}
	ready := configValid
	readyReason := ""
	if deps.Ready != nil {
		ready, readyReason = deps.Ready()
	}

	payload := gin.H{
		"version":     version.PanelVersion,
		"goVersion":   runtime.Version(),
		"goroutines":  runtime.NumGoroutine(),
		"checkedAt":   now.Format(time.RFC3339),
		"dataDir":     dataDir,
		"bindAddress": bindAddress,
		"port":        port,
		"configValid": configValid,
		"ready":       ready,
		"readyReason": readyReason,
	}
	if !deps.StartedAt.IsZero() {
		payload["startedAt"] = deps.StartedAt.UTC().Format(time.RFC3339)
		payload["uptimeSeconds"] = int64(now.Sub(deps.StartedAt).Seconds())
	}

	var dbStats map[string]any
	if deps.DB != nil {
		if sqlDB, err := deps.DB.DB(); err == nil && sqlDB != nil {
			stats := sqlDB.Stats()
			dbStats = map[string]any{
				"openConnections":    stats.OpenConnections,
				"inUse":              stats.InUse,
				"idle":               stats.Idle,
				"maxOpenConnections": stats.MaxOpenConnections,
				"waitCount":          stats.WaitCount,
				"waitDurationMs":     stats.WaitDuration.Milliseconds(),
				"maxIdleClosed":      stats.MaxIdleClosed,
				"maxIdleTimeClosed":  stats.MaxIdleTimeClosed,
				"maxLifetimeClosed":  stats.MaxLifetimeClosed,
			}
		}
	}
	payload["db"] = dbStats

	var leaseKeys []string
	if deps.Leases != nil {
		leaseKeys = deps.Leases.Active()
	}
	if leaseKeys == nil {
		leaseKeys = []string{}
	}
	payload["activeLeases"] = len(leaseKeys)
	payload["activeLeaseKeys"] = leaseKeys

	hubEpoch := ""
	var hubDropped uint64
	if deps.Hub != nil {
		hubEpoch = deps.Hub.Epoch()
		hubDropped = deps.Hub.Dropped()
	}
	payload["hubEpoch"] = hubEpoch
	payload["hubDropped"] = hubDropped

	jobCounts := map[string]int64{
		jobs.StatusPending:     0,
		jobs.StatusRunning:     0,
		jobs.StatusSucceeded:   0,
		jobs.StatusFailed:      0,
		jobs.StatusCancelled:   0,
		jobs.StatusInterrupted: 0,
	}
	if deps.DB != nil {
		var rows []struct {
			Status string
			Count  int64
		}
		if err := deps.DB.WithContext(c.Request.Context()).
			Model(&model.OperationJob{}).
			Select("status, COUNT(*) AS count").
			Group("status").
			Scan(&rows).Error; err == nil {
			for _, row := range rows {
				jobCounts[row.Status] = row.Count
			}
		}
	}
	payload["jobs"] = jobCounts

	if deps.Login != nil {
		if initialized, err := deps.Login.IsInitialized(); err == nil {
			payload["initialized"] = initialized
		}
	}

	response.OK(c, payload)
}
