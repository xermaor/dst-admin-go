package router

import (
	"dst-admin-go/internal/aicontrol"
	"dst-admin-go/internal/api/middleware"
	"dst-admin-go/internal/luajit"
	rootmiddleware "dst-admin-go/internal/middleware"
	"dst-admin-go/internal/platform/audit"
	"dst-admin-go/internal/platform/config"
	"dst-admin-go/internal/platform/events"
	"dst-admin-go/internal/platform/jobs"
	"dst-admin-go/internal/platform/locks"
	"dst-admin-go/internal/platform/response"
	"dst-admin-go/internal/platform/sse"
	"dst-admin-go/internal/platform/version"
	"dst-admin-go/internal/service/autoCheck"
	"dst-admin-go/internal/service/backup"
	"dst-admin-go/internal/service/container"
	"dst-admin-go/internal/service/dstConfig"
	"dst-admin-go/internal/service/dstMap"
	"dst-admin-go/internal/service/fleet"
	"dst-admin-go/internal/service/flpatch"
	"dst-admin-go/internal/service/kv"
	"dst-admin-go/internal/service/login"
	"dst-admin-go/internal/service/mod"
	"dst-admin-go/internal/service/moddownload"
	"dst-admin-go/internal/service/monitor"
	"dst-admin-go/internal/service/playerlog"
	"dst-admin-go/internal/service/playerops"
	"dst-admin-go/internal/service/playerstate"
	"dst-admin-go/internal/service/room"
	"dst-admin-go/internal/service/runtime"
	"dst-admin-go/internal/service/savehealth"
	"dst-admin-go/internal/service/schedule"
	"dst-admin-go/internal/service/statistics"
	"dst-admin-go/internal/service/webLink"
	"dst-admin-go/internal/service/workbench"
	"dst-admin-go/internal/service/world"
	"dst-admin-go/internal/worker"
	"time"

	"dst-admin-go/internal/api/handler"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// Deps carries platform dependencies required by v2 route registration.
type Deps struct {
	Cfg        *config.Config
	DB         *gorm.DB
	Jobs       *jobs.Service
	Runner     *worker.Runner
	Maps       *dstMap.Service
	Hub        *sse.Hub
	Bus        *events.Bus
	Login      *login.LoginService
	Leases     *locks.LeaseManager
	Room       *room.Service
	Worlds     *world.DomainService
	Runtime    *runtime.Service
	LuaJIT     *luajit.Service
	Players    *playerstate.Service
	PlayerOps  *playerops.Service
	Monitor    *monitor.Service
	PlayerLog  *playerlog.Service
	Stats      *statistics.Service
	Fleet      *fleet.Service
	Container  *container.Runtime
	WebLink    *webLink.Service
	KV         *kv.Service
	AI         *aicontrol.Service
	Audit      *audit.Service
	DstConfig  dstConfig.Config
	Mods       *mod.ModService
	ModDL      *moddownload.Service
	BackupSvc  *backup.BackupService
	SaveHealth *savehealth.Service
	Schedule   *schedule.ScheduleService
	AutoCheck  *autoCheck.Service
	FlPatch    *flpatch.Service
	Workbench  *workbench.Service
	StartedAt  time.Time
	Ready      func() (bool, string)
}

// Register installs health probes and the v2 API surface on engine.
func Register(engine *gin.Engine, deps Deps) {
	engine.GET("/healthz", func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		c.JSON(200, gin.H{"status": "ok"})
	})
	engine.GET("/readyz", func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		ready := true
		reason := ""
		if deps.Ready != nil {
			ready, reason = deps.Ready()
		}
		if !ready {
			c.JSON(503, gin.H{"status": "not_ready", "reason": reason})
			return
		}
		c.JSON(200, gin.H{"status": "ready"})
	})

	v2 := engine.Group("/api/v2")
	v2.Use(middleware.SecurityHeaders())
	v2.Use(middleware.CSRFProtect())

	v2.GET("/system/version", func(c *gin.Context) {
		response.OK(c, gin.H{"version": version.PanelVersion})
	})

	authHandler := handler.NewV2AuthHandler(deps.Login)
	authHandler.RegisterPublic(v2)

	protected := v2.Group("")
	protected.Use(middleware.V2Authentication(deps.Login))
	if deps.DstConfig != nil {
		protected.Use(rootmiddleware.ClusterMiddleware(deps.DstConfig))
	}
	authHandler.RegisterProtected(protected)
	protected.Use(rootmiddleware.V2Idempotency(deps.DB))

	jobsHandler := handler.NewV2JobsHandler(deps.Jobs, deps.Runner)
	jobsHandler.RegisterProtected(protected)

	startedAt := deps.StartedAt
	if startedAt.IsZero() {
		startedAt = time.Now()
	}
	systemHandler := handler.NewV2SystemHandler(handler.V2SystemDeps{
		Cfg:       deps.Cfg,
		DB:        deps.DB,
		Jobs:      deps.Jobs,
		Hub:       deps.Hub,
		Leases:    deps.Leases,
		Login:     deps.Login,
		Ready:     deps.Ready,
		StartedAt: startedAt,
	})
	systemHandler.RegisterProtected(protected)

	if deps.Room != nil {
		handler.NewV2RoomHandler(deps.Room).RegisterProtected(protected)
	}
	if deps.Worlds != nil {
		handler.NewV2WorldHandler(deps.Worlds).RegisterProtected(protected)
	}
	if deps.Maps != nil {
		handler.NewV2MapHandler(deps.Maps).RegisterProtected(protected)
	}
	if deps.Runtime != nil {
		handler.NewV2RuntimeHandler(deps.Runtime).RegisterProtected(protected)
	}
	if deps.LuaJIT != nil {
		handler.NewV2LuaJitHandler(deps.LuaJIT).RegisterProtected(protected)
	}
	if deps.Players != nil {
		handler.NewV2PlayersHandler(deps.Players).RegisterProtected(protected)
	}
	if deps.PlayerOps != nil {
		handler.NewV2PlayerOpsHandler(deps.PlayerOps).RegisterProtected(protected)
	}
	workbenchService := deps.Workbench
	if workbenchService == nil {
		workbenchService = workbench.New("")
	}
	handler.NewV2WorkbenchHandler(workbenchService).RegisterProtected(protected)
	if deps.Monitor != nil {
		handler.NewV2MonitorHandler(deps.Monitor).RegisterProtected(protected)
	}
	if deps.PlayerLog != nil && deps.Stats != nil {
		handler.NewV2PlayerLogHandler(deps.PlayerLog, deps.Stats).RegisterProtected(protected)
	}
	if deps.Fleet != nil {
		handler.NewV2FleetHandler(deps.Fleet).RegisterProtected(protected)
	}
	if deps.Container != nil {
		handler.NewV2ContainerHandler(deps.Container).RegisterProtected(protected)
	}
	if deps.WebLink != nil && deps.KV != nil && deps.AI != nil {
		handler.NewV2IntegrationsHandler(deps.WebLink, deps.KV, deps.AI, deps.Audit).RegisterProtected(protected)
	}
	if deps.DstConfig != nil {
		handler.NewV2DstConfigHandler(deps.DstConfig, deps.Audit).RegisterProtected(protected)
	}
	if deps.Mods != nil && deps.DstConfig != nil {
		handler.NewV2ModsHandler(deps.Mods, deps.ModDL, deps.DstConfig).RegisterProtected(protected)
	}
	if deps.BackupSvc != nil && deps.SaveHealth != nil {
		handler.NewV2BackupHandler(deps.BackupSvc, deps.SaveHealth, deps.DstConfig, deps.Audit).RegisterProtected(protected)
	}
	if deps.Schedule != nil && deps.AutoCheck != nil && deps.FlPatch != nil {
		handler.NewV2AutomationHandler(deps.Schedule, deps.AutoCheck, deps.FlPatch, deps.Jobs, deps.DstConfig, deps.Audit).RegisterProtected(protected)
	}

	registerOpenAPI(protected)
}
