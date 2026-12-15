package handler

import (
	"dst-admin-go/internal/collect"
	"dst-admin-go/internal/config"
	"dst-admin-go/internal/pkg/response"
	"dst-admin-go/internal/service/operation"
	"dst-admin-go/internal/service/schedule"
	"runtime"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

type SystemHandler struct {
	cfg       *config.Config
	db        *gorm.DB
	collector *collect.Collect
	schedule  *schedule.ScheduleService
	leases    *operation.LeaseManager
	version   string
}

func NewSystemHandler(cfg *config.Config, db *gorm.DB, collector *collect.Collect, scheduleService *schedule.ScheduleService, leases *operation.LeaseManager, version string) *SystemHandler {
	return &SystemHandler{
		cfg:       cfg,
		db:        db,
		collector: collector,
		schedule:  scheduleService,
		leases:    leases,
		version:   version,
	}
}

func (h *SystemHandler) RegisterRoute(router *gin.RouterGroup) {
	router.GET("/api/system/diagnostics", h.Diagnostics)
}

// Diagnostics 返回运行时诊断信息
// @Summary 系统诊断
// @Description 返回版本、数据库连接池、后台服务与租约状态
// @Tags system
// @Produce json
// @Success 200 {object} response.Response
// @Router /api/system/diagnostics [get]
func (h *SystemHandler) Diagnostics(ctx *gin.Context) {
	info := map[string]interface{}{
		"version":    h.version,
		"goVersion":  runtime.Version(),
		"goroutines": runtime.NumGoroutine(),
		"checkedAt":  time.Now(),
	}
	if h.cfg != nil {
		info["dataDir"] = h.cfg.DataDir
		info["bindAddress"] = h.cfg.BindAddress
		info["port"] = h.cfg.Port
	}
	if h.db != nil {
		if sqlDB, err := h.db.DB(); err == nil {
			stats := sqlDB.Stats()
			info["db"] = map[string]interface{}{
				"open":      stats.OpenConnections,
				"inUse":     stats.InUse,
				"idle":      stats.Idle,
				"waitCount": stats.WaitCount,
				"maxOpen":   stats.MaxOpenConnections,
			}
		}
	}
	info["collectorRunning"] = h.collector != nil && h.collector.IsRunning()
	info["scheduleRunning"] = h.schedule != nil && h.schedule.IsRunning()
	if h.leases != nil {
		info["activeLeases"] = h.leases.Active()
	}
	response.OkWithData(info, ctx)
}
