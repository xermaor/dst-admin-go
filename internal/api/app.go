package api

import (
	"context"
	"crypto/rand"
	"dst-admin-go/internal/aicontrol"
	"dst-admin-go/internal/api/handler"
	apppkg "dst-admin-go/internal/app"
	"dst-admin-go/internal/collect"
	"dst-admin-go/internal/config"
	luajitcore "dst-admin-go/internal/luajit"
	"dst-admin-go/internal/middleware"
	"dst-admin-go/internal/service/archive"
	"dst-admin-go/internal/service/autoCheck"
	"dst-admin-go/internal/service/backup"
	"dst-admin-go/internal/service/container"
	"dst-admin-go/internal/service/dstConfig"
	"dst-admin-go/internal/service/dstMap"
	"dst-admin-go/internal/service/fleet"
	"dst-admin-go/internal/service/flpatch"
	"dst-admin-go/internal/service/game"
	"dst-admin-go/internal/service/gameArchive"
	"dst-admin-go/internal/service/gameConfig"
	"dst-admin-go/internal/service/kv"
	"dst-admin-go/internal/service/level"
	"dst-admin-go/internal/service/levelConfig"
	"dst-admin-go/internal/service/luajit"
	"dst-admin-go/internal/service/mod"
	"dst-admin-go/internal/service/moddownload"
	"dst-admin-go/internal/service/monitor"
	"dst-admin-go/internal/service/operation"
	"dst-admin-go/internal/service/player"
	"dst-admin-go/internal/service/playerinventory"
	"dst-admin-go/internal/service/playerlog"
	"dst-admin-go/internal/service/playerops"
	"dst-admin-go/internal/service/playerstate"
	"dst-admin-go/internal/service/room"
	"dst-admin-go/internal/service/runtime"
	"dst-admin-go/internal/service/savehealth"
	"dst-admin-go/internal/service/schedule"
	"dst-admin-go/internal/service/statistics"
	"dst-admin-go/internal/service/update"
	"dst-admin-go/internal/service/webLink"
	"dst-admin-go/internal/service/workbench"
	"dst-admin-go/internal/service/world"
	"encoding/hex"
	"errors"
	"log"
	"net/http"
	"path/filepath"
	"strings"
	"time"

	"github.com/gin-contrib/sessions"
	"github.com/gin-contrib/sessions/memstore"
	"github.com/gin-gonic/gin"
	swaggerFiles "github.com/swaggo/files"
	"github.com/swaggo/gin-swagger"
	"gorm.io/gorm"
)

// App owns the HTTP engine and background services. Background services are
// started via Start(ctx) and stopped gracefully via Stop().
type App struct {
	*apppkg.App
	Engine *gin.Engine

	Collector *collect.Collect
	Schedule  *schedule.ScheduleService
	Backup    *backup.BackupService
	AutoCheck *autoCheck.Service
	Leases    *operation.LeaseManager
	Jobs      *operation.JobService
}

func NewApp(cfg *config.Config, db *gorm.DB) *App {
	core := apppkg.New(cfg, db)
	app := &App{App: core}

	engine := buildEngine(cfg, db)
	app.Engine = engine

	// core services
	dstConfigService := dstConfig.NewDstConfig(cfg, db)
	workbenchService := workbench.New(cfg.DataDir)
	workbenchService.SetInstallDirResolver(func(cluster string) (string, error) {
		dstCfg, err := dstConfigService.GetDstConfig(cluster)
		if err != nil {
			return "", err
		}
		dir := strings.TrimSpace(dstCfg.Force_install_dir)
		if dir == "" {
			return "", errors.New("未配置 DST 安装目录")
		}
		if dstCfg.Beta == 1 {
			dir += "-beta"
		}
		return dir, nil
	})
	modDownloadService := moddownload.NewService(dstConfigService, cfg.DataDir)
	updateService := update.NewUpdateService(dstConfigService, modDownloadService)
	updateService = update.WithAfterUpdate(updateService, func(cluster string) error {
		_, err := workbenchService.Sync(context.Background(), cluster, false)
		return err
	})
	resolverService, err := archive.NewPathResolver(cfg, dstConfigService)
	if err != nil {
		log.Println("初始化路径解析服务失败:", err)
	}
	loginService := app.Login
	levelConfigUtils := levelConfig.NewLevelConfigUtils(resolverService)
	patchService := flpatch.NewService(dstConfigService)
	gameProcess := game.NewGame(dstConfigService, levelConfigUtils, patchService, modDownloadService)
	leases := operation.NewLeaseManager()
	jobs := operation.NewJobService(db)

	gameConfigService := gameConfig.NewGameConfig(resolverService, levelConfigUtils)
	backupService := backup.NewBackupService(db, resolverService, dstConfigService, gameProcess)
	backupService.SetLeaseManager(leases)
	backupService.SetJobService(jobs)
	levelService := level.NewLevelService(gameProcess, dstConfigService, resolverService, levelConfigUtils)
	playerService := player.NewPlayerService(resolverService)
	gameArchiveService := gameArchive.NewGameArchive(cfg, gameConfigService, levelService, resolverService, patchService)
	modService := mod.NewModService(db, dstConfigService, resolverService, cfg.SteamAPIKey)
	modService.SetOperation(leases, jobs)
	modService.SetCatalogURL(cfg.ModCatalogURL)
	scheduleService := schedule.NewScheduleService(db, gameProcess, backupService, updateService, dstConfigService, leases)
	autoCheckService := autoCheck.NewService(db, levelService)
	autoCheckService.Configure(dstConfigService, gameProcess, updateService, resolverService, modService)
	webLinkService := webLink.NewService(db)
	saveHealthService := savehealth.NewService(resolverService, dstConfigService)
	inventoryService := playerinventory.NewService(resolverService)
	luajitService := luajit.NewService(dstConfigService)
	luajitService.SetLeaseManager(leases)
	luajitService.SetLevelService(levelService)
	luajitService.SetCatalogURL(cfg.LuaJitCatalogURL)
	luajitService.SetCacheDir(filepath.Join(cfg.DataDir, "luajit-releases"))
	worldService := world.NewService(db, levelService, gameProcess)
	fleetService := fleet.NewService(db, leases, jobs)
	containerRuntime := container.NewRuntime()
	kvService := kv.NewService(db)
	playerLogService := playerlog.NewService(db)
	statisticsService := statistics.NewService(db)

	dstMapGenerator := dstMap.NewDSTMapGenerator()

	// collector (single-cluster model)
	clusterCfg, cfgErr := dstConfigService.GetDstConfig("")
	clusterName := "Cluster_1"
	if cfgErr == nil && clusterCfg.Cluster != "" {
		clusterName = clusterCfg.Cluster
	}
	if cfgErr == nil && clusterCfg.LegacyConfig {
		migrated := true
		if clusterCfg.LegacyDefaultRuntimeMode != "" {
			if _, err := levelConfigUtils.MigrateLegacyRuntimeModes(clusterName, clusterCfg.LegacyDefaultRuntimeMode); err != nil {
				log.Println("迁移旧版世界运行模式失败，保留旧配置:", err)
				migrated = false
			}
		}
		if migrated {
			if err := dstConfigService.SaveDstConfig("", clusterCfg); err != nil {
				log.Println("迁移旧版服务端启动配置失败:", err)
			}
		}
	}
	var collector *collect.Collect
	if resolverService != nil {
		collector = collect.NewCollect(db, resolverService.ClusterPath(clusterName), clusterName)
	}

	// handlers
	updateHandler := handler.NewUpdateHandler(updateService)
	gameHandler := handler.NewGameHandler(gameProcess, levelService, gameArchiveService, levelConfigUtils, resolverService)
	gameHandler.SetOperation(leases, jobs)
	gameHandler.SetAudit(worldService)
	updateHandler.SetOperation(leases, jobs)
	operationHandler := handler.NewOperationHandler(jobs)
	gameConfigHandler := handler.NewGameConfigHandler(gameConfigService)
	dstConfigHandler := handler.NewDstConfigHandler(dstConfigService, resolverService, collector)
	loginHandler := handler.NewLoginHandler(loginService)
	backupHandler := handler.NewBackupHandler(backupService)
	preinstallHandler := handler.NewPreinstallHandler(resolverService, backupService, gameProcess)
	levelHandler := handler.NewLevelHandler(levelService)
	playerHandler := handler.NewPlayerHandler(playerService, gameProcess)
	levelLogHandler := handler.NewLevelLogHandler(resolverService, cfg)
	kvHandler := handler.NewKvHandler(kvService)
	dstApiHandler := handler.NewDstApiHandler()
	dstMapHandler := handler.NewDstMapHandler(resolverService, dstMapGenerator)
	dstMapHandler.SetJobService(jobs)
	playerLogHandler := handler.NewPlayerLogHandler(playerLogService)
	statisticsHandler := handler.NewStatisticsHandler(statisticsService)
	modHandler := handler.NewModHandler(modService, dstConfigService)
	scheduleHandler := handler.NewScheduleHandler(scheduleService)
	saveHealthHandler := handler.NewSaveHealthHandler(saveHealthService)
	playerInventoryHandler := handler.NewPlayerInventoryHandler(inventoryService)
	luajitHandler := handler.NewLuaJitHandler(luajitService)
	worldHandler := handler.NewWorldHandler(worldService)
	aiService := aicontrol.NewService(dstConfigService, resolverService, backupService, levelService, gameProcess, saveHealthService, inventoryService)
	aiHandler := handler.NewAIHandler(aiService)
	fleetHandler := handler.NewFleetHandler(fleetService)
	containerHandler := handler.NewContainerHandler(containerRuntime)
	systemHandler := handler.NewSystemHandler(cfg, db, collector, scheduleService, leases, panelVersion)

	router := engine.Group("")
	router.Use(middleware.Authentication(loginService))
	router.Use(middleware.ClusterMiddleware(dstConfigService))
	router.Use(middleware.Idempotency(db))

	updateHandler.RegisterRoute(router)
	handler.NewModDownloadHandler(modDownloadService).RegisterRoute(router)
	gameHandler.RegisterRoute(router)
	gameConfigHandler.RegisterRoute(router)
	dstConfigHandler.RegisterRoute(router)
	loginHandler.RegisterRoute(router)
	backupHandler.RegisterRoute(router)
	preinstallHandler.RegisterRoute(router)
	levelHandler.RegisterRoute(router)
	playerHandler.RegisterRoute(router)
	levelLogHandler.RegisterRoute(router)
	kvHandler.RegisterRoute(router)
	dstApiHandler.RegisterRoute(router)
	dstMapHandler.RegisterRoute(router)
	playerLogHandler.RegisterRoute(router)
	statisticsHandler.RegisterRoute(router)
	modHandler.RegisterRoute(router)
	scheduleHandler.RegisterRoute(router)
	operationHandler.RegisterRoute(router)
	saveHealthHandler.RegisterRoute(router)
	playerInventoryHandler.RegisterRoute(router)
	luajitHandler.RegisterRoute(router)
	worldHandler.RegisterRoute(router)
	aiHandler.RegisterRoute(router)
	fleetHandler.RegisterRoute(router)
	containerHandler.RegisterRoute(router)
	systemHandler.RegisterRoute(router)
	handler.NewFlPatchHandler(patchService).RegisterRoute(router)
	handler.NewAutoCheckHandler(autoCheckService).RegisterRoute(router)
	handler.NewWebLinkHandler(webLinkService).RegisterRoute(router)
	handler.NewOpenAPIHandler(engine).RegisterRoute(router)

	// New v2 domain services built on the legacy primitives during migration.
	core.Room = room.NewService(cfg, dstConfigService, gameConfigService, resolverService, gameProcess, levelService, saveHealthService, core.Audit, core.Jobs, core.Runner)
	core.Worlds = world.NewDomainService(cfg, dstConfigService, levelService, gameProcess, resolverService, core.Audit, core.Jobs, core.Runner)
	core.Runtime = runtime.NewService(cfg, dstConfigService, gameProcess, levelService, resolverService, worldService, core.Audit, nil)
	core.Runtime.SetGameUpdate(updateService, core.Jobs, core.Runner)
	core.Players = playerstate.NewService(cfg, db, dstConfigService, levelService, gameProcess, resolverService, gameConfigService, inventoryService)
	core.PlayerOps = playerops.NewService(cfg, db, dstConfigService, core.Players, core.Runtime, core.Room, core.Jobs, core.Runner, core.Audit)
	ljStore, ljErr := luajitcore.NewStore(cfg.GetLuaJitReleaseDir())
	if ljErr != nil {
		log.Println("初始化 LuaJIT 缓存失败:", ljErr)
	} else {
		core.LuaJIT = luajitcore.NewService(cfg, dstConfigService, levelService, ljStore, core.Jobs, core.Runner, core.Audit, core.Leases)
	}
	core.Monitor = monitor.NewService(cfg, dstConfigService, levelService, gameProcess, core.Players, core.Jobs, core.Bus, core.Hub, core.Worlds, core.LuaJIT, core.Audit)
	if collector != nil {
		collector.SetMonitor(core.Monitor)
		collector.SetWorldProvider(func() []collect.WorldLogTarget {
			current := clusterName
			if cfg, err := dstConfigService.GetDstConfig(""); err == nil {
				if name := strings.TrimSpace(cfg.Cluster); name != "" {
					current = name
				}
			}
			levels := levelService.GetLevelList(current)
			targets := make([]collect.WorldLogTarget, 0, len(levels))
			for _, lvl := range levels {
				targets = append(targets, collect.WorldLogTarget{
					WorldUUID: lvl.Uuid,
					Name:      lvl.LevelName,
					DirPath:   resolverService.LevelPath(current, lvl.Uuid),
					IsMaster:  lvl.IsMaster,
				})
			}
			return targets
		})
	}
	if notifier, ok := dstConfigService.(dstConfig.SaveNotifier); ok {
		notifier.OnSave(func(change dstConfig.ConfigChange) {
			oldCluster := strings.TrimSpace(change.Old.Cluster)
			newCluster := strings.TrimSpace(change.New.Cluster)
			clusterChanged := oldCluster != newCluster
			pathChanged := clusterChanged ||
				change.Old.Persistent_storage_root != change.New.Persistent_storage_root ||
				change.Old.Conf_dir != change.New.Conf_dir
			if pathChanged && newCluster != "" && collector != nil && resolverService != nil {
				collector.SwitchCluster(resolverService.ClusterPath(newCluster), newCluster)
			}
			if clusterChanged && core.Monitor != nil {
				core.Monitor.SwitchCluster(newCluster)
			}
			if pathChanged && core.Players != nil {
				core.Players.InvalidateClusterCache()
			}
		})
	}
	core.Maps = dstMap.NewService(resolverService, dstConfigService, levelService, dstMapGenerator, core.Jobs, core.Runner, core.Audit)
	core.PlayerLog = playerLogService
	core.Stats = statisticsService
	core.Fleet = fleetService
	core.Container = containerRuntime
	core.WebLink = webLinkService
	core.KV = kvService
	core.AI = aiService
	core.DstConfig = dstConfigService
	core.Mods = modService
	core.ModDL = modDownloadService
	core.BackupSvc = backupService
	core.SaveHealth = saveHealthService
	core.Schedule = scheduleService
	core.AutoCheck = autoCheckService
	core.FlPatch = patchService
	core.Workbench = workbenchService
	core.Register(engine)

	app.Collector = collector
	app.Schedule = scheduleService
	app.Backup = backupService
	app.AutoCheck = autoCheckService
	app.Leases = leases
	app.Jobs = jobs
	return app
}

// Start launches background services under the given parent context.
func (a *App) Start(ctx context.Context) {
	a.App.Start(ctx)
	if a.Workbench != nil {
		go func() {
			if _, err := a.Workbench.Sync(ctx, "", false); err != nil {
				log.Println("初始化工作台资源包失败:", err)
			}
		}()
	}
	if a.Collector != nil {
		a.Collector.Start(ctx)
	}
	if a.Schedule != nil {
		if err := a.Schedule.Start(); err != nil {
			log.Println("启动定时任务失败:", err)
		}
	}
	if a.AutoCheck != nil {
		a.AutoCheck.Start(ctx)
	}
	if a.Backup != nil {
		a.Backup.StartSnapshotSchedule(ctx)
	}
}

// Stop stops background services and waits for them to finish.
func (a *App) Stop() {
	if a.Schedule != nil {
		a.Schedule.Stop()
	}
	if a.Collector != nil {
		a.Collector.Stop()
	}
	if a.AutoCheck != nil {
		a.AutoCheck.Stop()
	}
	if a.Backup != nil {
		a.Backup.StopSnapshotSchedule()
	}
	a.App.Stop()
}

func buildEngine(cfg *config.Config, db *gorm.DB) *gin.Engine {
	_ = cfg
	_ = db

	app := gin.New()
	app.Use(gin.LoggerWithConfig(gin.LoggerConfig{SkipPaths: []string{versionPath}}), gin.Recovery())
	app.Use(middleware.RequestID())
	app.Use(middleware.RequestTiming())
	app.Use(func(ctx *gin.Context) {
		if ctx.FullPath() == "/assets/*filepath" {
			return
		}
		if ctx.Request.Method == http.MethodGet || ctx.Request.Method == http.MethodHead {
			ctx.Writer = noStoreWriter{ctx.Writer}
			ctx.Header("Cache-Control", "no-store")
		}
	})
	secret := make([]byte, 32)
	if _, err := rand.Read(secret); err != nil {
		panic("failed to generate session secret: " + err.Error())
	}
	store := memstore.NewStore([]byte(hex.EncodeToString(secret)))
	store.Options(sessions.Options{
		Path:     "/",
		MaxAge:   int((7 * 24 * time.Hour).Seconds()),
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
	})
	app.Use(sessions.Sessions("token", store))
	app.Use(middleware.Recover)

	app.GET(versionPath, func(ctx *gin.Context) {
		ctx.Header("Cache-Control", "no-store")
		ctx.JSON(200, gin.H{"version": panelVersion})
	})
	app.GET("/hello", func(ctx *gin.Context) {
		ctx.String(200, "Hello! Dont starve together")
	})
	app.GET("/swagger/*any", ginSwagger.WrapHandler(swaggerFiles.Handler))
	RegisterStaticFile(app)
	return app
}
