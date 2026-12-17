// Package app is the composition root for platform infrastructure, v2 routes
// and background lifecycle. During the incremental migration internal/api
// keeps its entry contract and delegates platform wiring here.
package app

import (
	"context"
	"log"
	"sync"
	"sync/atomic"
	"time"

	"dst-admin-go/internal/aicontrol"
	apiRouter "dst-admin-go/internal/api/router"
	luajitcore "dst-admin-go/internal/luajit"
	"dst-admin-go/internal/platform/audit"
	"dst-admin-go/internal/platform/config"
	"dst-admin-go/internal/platform/events"
	"dst-admin-go/internal/platform/jobs"
	"dst-admin-go/internal/platform/locks"
	"dst-admin-go/internal/platform/sse"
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

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// App owns platform services and their lifecycle.
type App struct {
	Cfg *config.Config
	DB  *gorm.DB

	Bus    *events.Bus
	Jobs   *jobs.Service
	Hub    *sse.Hub
	Leases *locks.LeaseManager
	Login  *login.LoginService
	Audit  *audit.Service
	Runner *worker.Runner
	Maps   *dstMap.Service

	// Domain services reconstructed by the legacy wiring during the migration.
	Room       *room.Service
	Worlds     *world.DomainService
	Runtime    *runtime.Service
	LuaJIT     *luajitcore.Service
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
	DstConfig  dstConfig.Config
	Mods       *mod.ModService
	ModDL      *moddownload.Service
	BackupSvc  *backup.BackupService
	SaveHealth *savehealth.Service
	Schedule   *schedule.ScheduleService
	AutoCheck  *autoCheck.Service
	FlPatch    *flpatch.Service
	Workbench  *workbench.Service

	initErr   error
	ready     atomic.Bool
	startOnce sync.Once
	stopOnce  sync.Once
}

// New constructs platform services without starting background work.
func New(cfg *config.Config, db *gorm.DB) *App {
	a := &App{
		Cfg:    cfg,
		DB:     db,
		Bus:    events.NewBus(events.Options{BufferSize: 128}),
		Hub:    sse.NewHub(500, nil),
		Leases: locks.NewLeaseManager(),
	}
	a.Login = login.NewLoginService(cfg, db)
	a.Jobs = jobs.NewService(db, a.Bus)
	a.Audit = audit.NewService(db)
	a.Runner = worker.NewRunner(a.Jobs, 4)
	if cfg != nil {
		if err := cfg.Validate(); err != nil {
			a.initErr = err
			log.Printf("配置校验失败: %v", err)
		}
	}
	return a
}

// InitErr returns the configuration validation error, if any.
func (a *App) InitErr() error { return a.initErr }

// Register mounts probes and v2 routes on the supplied engine.
func (a *App) Register(engine *gin.Engine) {
	apiRouter.Register(engine, apiRouter.Deps{
		Cfg:        a.Cfg,
		DB:         a.DB,
		Jobs:       a.Jobs,
		Runner:     a.Runner,
		Maps:       a.Maps,
		Hub:        a.Hub,
		Bus:        a.Bus,
		Login:      a.Login,
		Leases:     a.Leases,
		Room:       a.Room,
		Worlds:     a.Worlds,
		Runtime:    a.Runtime,
		LuaJIT:     a.LuaJIT,
		Players:    a.Players,
		PlayerOps:  a.PlayerOps,
		Monitor:    a.Monitor,
		PlayerLog:  a.PlayerLog,
		Stats:      a.Stats,
		Fleet:      a.Fleet,
		Container:  a.Container,
		WebLink:    a.WebLink,
		KV:         a.KV,
		AI:         a.AI,
		Audit:      a.Audit,
		DstConfig:  a.DstConfig,
		Mods:       a.Mods,
		ModDL:      a.ModDL,
		BackupSvc:  a.BackupSvc,
		SaveHealth: a.SaveHealth,
		Schedule:   a.Schedule,
		AutoCheck:  a.AutoCheck,
		FlPatch:    a.FlPatch,
		Workbench:  a.Workbench,
		Ready: func() (bool, string) {
			if a.initErr != nil {
				return false, "configuration invalid: " + a.initErr.Error()
			}
			if !a.ready.Load() {
				return false, "starting"
			}
			if a.DB != nil {
				sqlDB, err := a.DB.DB()
				if err != nil {
					return false, "database handle unavailable"
				}
				ctx, cancel := context.WithTimeout(context.Background(), time.Second)
				defer cancel()
				if err := sqlDB.PingContext(ctx); err != nil {
					return false, "database unreachable"
				}
			}
			return true, ""
		},
	})
}

// Start reconciles interrupted jobs and enables readiness. It does not start
// legacy background services; those are started by internal/api during the
// migration period.
func (a *App) Start(ctx context.Context) {
	a.startOnce.Do(func() {
		if a.Jobs != nil {
			if n, err := a.Jobs.ReconcileInterrupted(ctx); err != nil {
				log.Printf("任务对账失败: %v", err)
			} else if n > 0 {
				log.Printf("已隔离 %d 个中断任务", n)
			}
		}
		if a.Runner != nil {
			a.Runner.Start(ctx)
		}
		if a.Monitor != nil {
			a.Monitor.Start(ctx)
		}
		a.ready.Store(true)
	})
}

// Stop closes platform buses and marks the app not ready.
func (a *App) Stop() {
	a.stopOnce.Do(func() {
		a.ready.Store(false)
		if a.Monitor != nil {
			a.Monitor.Stop()
		}
		if a.Runner != nil {
			a.Runner.Stop()
		}
		if a.Hub != nil {
			a.Hub.Close()
		}
		if a.Bus != nil {
			a.Bus.Close()
		}
	})
}
