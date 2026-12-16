package agent

import (
	"crypto/subtle"
	"dst-admin-go/internal/config"
	"dst-admin-go/internal/pkg/response"
	"dst-admin-go/internal/pkg/validate"
	"dst-admin-go/internal/service/archive"
	"dst-admin-go/internal/service/backup"
	"dst-admin-go/internal/service/dstConfig"
	"dst-admin-go/internal/service/flpatch"
	"dst-admin-go/internal/service/game"
	"dst-admin-go/internal/service/level"
	"dst-admin-go/internal/service/levelConfig"
	"dst-admin-go/internal/service/moddownload"
	"dst-admin-go/internal/service/operation"
	"dst-admin-go/internal/service/savehealth"
	"dst-admin-go/internal/service/world"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

const AgentVersion = "2.0.0"

// AgentProtocolVersion identifies the agent protocol revision. Capabilities
// are advertised so controllers can refuse unsupported remote operations
// instead of silently falling back to another node.
const AgentProtocolVersion = "2.0"

// AgentCapabilities lists the capabilities implemented by this agent build.
var AgentCapabilities = []string{
	"runtime.game",
	"console",
	"backups",
	"save-health",
}

type Server struct {
	cfg     *config.Config
	Engine  *gin.Engine
	cluster string

	dstConfig dstConfig.Config
	game      game.Process
	level     *level.LevelService
	backup    *backup.BackupService
	health    *savehealth.Service
	world     *world.Service
	leases    *operation.LeaseManager
	jobs      *operation.JobService
}

type LevelStatus struct {
	Uuid     string `json:"uuid"`
	Name     string `json:"name"`
	IsMaster bool   `json:"isMaster"`
	Running  bool   `json:"running"`
	Error    string `json:"error,omitempty"`
}

type ClusterStatus struct {
	Version         string        `json:"version"`
	ProtocolVersion string        `json:"protocolVersion"`
	Capabilities    []string      `json:"capabilities"`
	ClusterName     string        `json:"clusterName"`
	Levels      []LevelStatus `json:"levels"`
	Time        time.Time     `json:"time"`
}

func agentAuth(token string) gin.HandlerFunc {
	return func(c *gin.Context) {
		if strings.TrimSpace(token) == "" {
			c.AbortWithStatusJSON(http.StatusServiceUnavailable, response.Response{
				Code: 503,
				Msg:  "agent token 未配置",
			})
			return
		}
		provided := c.GetHeader("X-Agent-Token")
		if subtle.ConstantTimeCompare([]byte(provided), []byte(token)) != 1 {
			c.AbortWithStatusJSON(http.StatusUnauthorized, response.Response{
				Code: 401,
				Msg:  "无效的 agent token",
			})
			return
		}
		c.Next()
	}
}

func NewServer(cfg *config.Config, db *gorm.DB) *Server {
	if cfg == nil {
		cfg = &config.Config{}
	}
	dstConfigService := dstConfig.NewDstConfig(cfg, db)
	modDownloadService := moddownload.NewService(dstConfigService, cfg.DataDir)
	resolver, _ := archive.NewPathResolver(cfg, dstConfigService)
	levelConfigUtils := levelConfig.NewLevelConfigUtils(resolver)
	patchService := flpatch.NewService(dstConfigService)
	gameProcess := game.NewGame(dstConfigService, levelConfigUtils, patchService, modDownloadService)
	levelService := level.NewLevelService(gameProcess, dstConfigService, resolver, levelConfigUtils)
	backupService := backup.NewBackupService(db, resolver, dstConfigService, gameProcess)
	healthService := savehealth.NewService(resolver, dstConfigService)
	worldService := world.NewService(db, levelService, gameProcess)
	leases := operation.NewLeaseManager()
	jobs := operation.NewJobService(db)
	backupService.SetLeaseManager(leases)
	backupService.SetJobService(jobs)

	engine := gin.New()
	engine.Use(gin.Recovery())
	s := &Server{
		cfg:       cfg,
		Engine:    engine,
		dstConfig: dstConfigService,
		game:      gameProcess,
		level:     levelService,
		backup:    backupService,
		health:    healthService,
		world:     worldService,
		leases:    leases,
		jobs:      jobs,
	}
	if clusterCfg, err := dstConfigService.GetDstConfig(""); err == nil {
		s.cluster = clusterCfg.Cluster
	}

	engine.GET("/health", func(c *gin.Context) {
		c.Header("X-Agent-Protocol", AgentProtocolVersion)
		c.JSON(http.StatusOK, gin.H{
			"status":          "ok",
			"version":         AgentVersion,
			"protocolVersion": AgentProtocolVersion,
			"capabilities":    AgentCapabilities,
			"time":            time.Now(),
		})
	})
	api := engine.Group("/api/agent")
	api.Use(agentAuth(cfg.AgentToken))
	api.GET("/status", s.status)
	api.GET("/capabilities", s.capabilities)
	api.GET("/save/health", s.saveHealth)
	api.POST("/game/:action", s.gameAction)
	api.POST("/console", s.console)
	api.GET("/backups", s.listBackups)
	api.POST("/backups", s.createBackup)
	api.POST("/backups/restore", s.restoreBackup)
	return s
}

func (s *Server) clusterName() string {
	if cfg, err := s.dstConfig.GetDstConfig(""); err == nil && cfg.Cluster != "" {
		return cfg.Cluster
	}
	return s.cluster
}

func (s *Server) capabilities(c *gin.Context) {
	response.OkWithData(gin.H{
		"version":         AgentVersion,
		"protocolVersion": AgentProtocolVersion,
		"capabilities":    AgentCapabilities,
	}, c)
}

func (s *Server) status(c *gin.Context) {
	clusterName := s.clusterName()
	levels := s.level.GetLevelList(clusterName)
	result := ClusterStatus{
		Version:         AgentVersion,
		ProtocolVersion: AgentProtocolVersion,
		Capabilities:    AgentCapabilities,
		ClusterName:     clusterName,
		Levels:      make([]LevelStatus, 0, len(levels)),
		Time:        time.Now(),
	}
	for _, lv := range levels {
		item := LevelStatus{Uuid: lv.Uuid, Name: lv.LevelName, IsMaster: lv.IsMaster}
		running, err := s.game.Status(clusterName, lv.Uuid)
		if err != nil {
			item.Error = err.Error()
		} else {
			item.Running = running
		}
		result.Levels = append(result.Levels, item)
	}
	response.OkWithData(result, c)
}

func (s *Server) saveHealth(c *gin.Context) {
	report, err := s.health.Check(s.clusterName())
	if err != nil {
		response.FailWithMessage("存档健康检查失败: "+err.Error(), c)
		return
	}
	response.OkWithData(report, c)
}

func (s *Server) gameAction(c *gin.Context) {
	action := c.Param("action")
	switch action {
	case "start", "stop", "restart", "startAll", "stopAll":
	default:
		response.FailWithCode(http.StatusBadRequest, "不支持的操作: "+action, c)
		return
	}
	var body struct {
		LevelName string `json:"levelName"`
	}
	if err := c.ShouldBindJSON(&body); err != nil && !errors.Is(err, http.ErrBodyNotAllowed) {
		// startAll/stopAll may be called with an empty body; ignore EOF only.
		if c.Request.ContentLength > 0 {
			response.FailWithCode(http.StatusBadRequest, "参数解析失败: "+err.Error(), c)
			return
		}
	}
	clusterName := s.clusterName()
	levelName := strings.TrimSpace(body.LevelName)
	if action != "startAll" && action != "stopAll" {
		if !validate.SafeName(levelName) {
			response.FailWithCode(http.StatusBadRequest, "无效的 levelName", c)
			return
		}
	}
	target := levelName
	if target == "" {
		target = "all"
	}
	exec := func() (interface{}, error) {
		switch action {
		case "start":
			return nil, s.game.Start(clusterName, levelName)
		case "stop":
			return nil, s.game.Stop(clusterName, levelName)
		case "restart":
			if err := s.game.Stop(clusterName, levelName); err != nil {
				return nil, err
			}
			return nil, s.game.Start(clusterName, levelName)
		case "startAll":
			return nil, s.game.StartAll(clusterName)
		case "stopAll":
			return nil, s.game.StopAll(clusterName)
		}
		return nil, fmt.Errorf("不支持的操作")
	}
	var result interface{}
	err := s.leases.WithLease("agent:game:"+clusterName+":"+target, "agent", func() error {
		if s.jobs != nil {
			_, err := s.jobs.RunSync("agent.game."+action, clusterName, target, func(update func(int, string)) (interface{}, error) {
				update(10, "执行中")
				res, err := exec()
				if err != nil {
					return nil, err
				}
				update(100, "完成")
				result = res
				return nil, nil
			})
			return err
		}
		var err error
		result, err = exec()
		return err
	})
	if err != nil {
		response.FailWithMessage("执行操作失败: "+err.Error(), c)
		return
	}
	response.OkWithData(result, c)
}

func (s *Server) console(c *gin.Context) {
	var body struct {
		LevelName string `json:"levelName"`
		Command   string `json:"command"`
		Operator  string `json:"operator"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		response.FailWithCode(http.StatusBadRequest, "参数解析失败: "+err.Error(), c)
		return
	}
	if !validate.SafeName(body.LevelName) {
		response.FailWithCode(http.StatusBadRequest, "无效的 levelName", c)
		return
	}
	if strings.TrimSpace(body.Command) == "" || len(body.Command) > 10000 {
		response.FailWithCode(http.StatusBadRequest, "command 不能为空且不能超过 10000 字节", c)
		return
	}
	clusterName := s.clusterName()
	status, err := s.game.Status(clusterName, body.LevelName)
	if err != nil {
		response.FailWithMessage("读取世界状态失败: "+err.Error(), c)
		return
	}
	if !status {
		response.FailWithCode(http.StatusConflict, "世界未运行", c)
		return
	}
	runErr := s.game.Command(clusterName, body.LevelName, body.Command)
	message := ""
	if runErr != nil {
		message = runErr.Error()
	}
	operator := strings.TrimSpace(body.Operator)
	if operator == "" {
		operator = "remote"
	}
	_ = s.world.RecordConsole(clusterName, body.LevelName, body.Command, operator, runErr == nil, message)
	if runErr != nil {
		response.FailWithMessage("执行命令失败: "+runErr.Error(), c)
		return
	}
	response.OkWithData(map[string]interface{}{"success": true}, c)
}

func (s *Server) listBackups(c *gin.Context) {
	list, err := s.backup.GetBackupList(s.clusterName())
	if err != nil {
		response.FailWithMessage("获取备份列表失败: "+err.Error(), c)
		return
	}
	response.OkWithData(list, c)
}

func (s *Server) createBackup(c *gin.Context) {
	var body struct {
		BackupName string `json:"backupName"`
	}
	if c.Request.ContentLength > 0 {
		if err := c.ShouldBindJSON(&body); err != nil {
			response.FailWithCode(http.StatusBadRequest, "参数解析失败: "+err.Error(), c)
			return
		}
	}
	if err := s.backup.CreateBackup(s.clusterName(), body.BackupName); err != nil {
		response.FailWithMessage("创建备份失败: "+err.Error(), c)
		return
	}
	response.OkWithMessage("success", c)
}

func (s *Server) restoreBackup(c *gin.Context) {
	var body struct {
		BackupName string `json:"backupName"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		response.FailWithCode(http.StatusBadRequest, "参数解析失败: "+err.Error(), c)
		return
	}
	if err := s.backup.RestoreBackup(s.clusterName(), body.BackupName); err != nil {
		response.FailWithMessage("恢复备份失败: "+err.Error(), c)
		return
	}
	response.OkWithMessage("success", c)
}
