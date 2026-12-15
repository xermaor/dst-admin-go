package autoCheck

import (
	"context"
	"dst-admin-go/internal/model"
	"dst-admin-go/internal/service/archive"
	"dst-admin-go/internal/service/dstConfig"
	"dst-admin-go/internal/service/game"
	"dst-admin-go/internal/service/level"
	"dst-admin-go/internal/service/update"
	"errors"
	"fmt"
	"log"
	"strings"
	"sync"
	"time"

	"gorm.io/gorm"
)

const (
	defaultInterval = 20
	defaultSleep    = 1
	defaultTimes    = 1
)

// ModUpdater updates all installed mods for a cluster.
type ModUpdater interface {
	UpdateAllModInfos(clusterName, lang string) error
}

// Service 管理自动维护配置（自动重启、自动更新、自动模组更新）并运行后台检查循环。
type Service struct {
	db           *gorm.DB
	levelService *level.LevelService

	mut           sync.Mutex
	dstConfig     dstConfig.Config
	gameProcess   game.Process
	updateService update.Update
	resolver      *archive.PathResolver
	modUpdater    ModUpdater

	mu      sync.Mutex
	runMu   sync.Mutex
	cancel  context.CancelFunc
	wg      sync.WaitGroup
	lastRun map[uint]time.Time
}

func NewService(db *gorm.DB, levelService *level.LevelService) *Service {
	return &Service{db: db, levelService: levelService, lastRun: make(map[uint]time.Time)}
}

// Configure injects runtime dependencies for the automatic maintenance loop.
func (s *Service) Configure(dstConfigService dstConfig.Config, gameProcess game.Process, updateService update.Update, resolver *archive.PathResolver, modUpdater ModUpdater) {
	s.mut.Lock()
	defer s.mut.Unlock()
	s.dstConfig = dstConfigService
	s.gameProcess = gameProcess
	s.updateService = updateService
	s.resolver = resolver
	s.modUpdater = modUpdater
}

// Start launches the background maintenance loop. Calling Start twice is a no-op.
func (s *Service) Start(parent context.Context) {
	if parent == nil {
		parent = context.Background()
	}
	s.mu.Lock()
	if s.cancel != nil {
		s.mu.Unlock()
		return
	}
	ctx, cancel := context.WithCancel(parent)
	s.cancel = cancel
	s.lastRun = make(map[uint]time.Time)
	s.mu.Unlock()

	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		ticker := time.NewTicker(30 * time.Second)
		defer ticker.Stop()
		s.RunOnce(ctx)
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				s.RunOnce(ctx)
			}
		}
	}()
}

// Stop cancels and waits for the background loop.
func (s *Service) Stop() {
	s.mu.Lock()
	cancel := s.cancel
	s.cancel = nil
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	s.wg.Wait()
}

func (s *Service) runDue(id uint, interval int) bool {
	if interval <= 0 {
		interval = defaultInterval
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	last := s.lastRun[id]
	now := time.Now()
	if !last.IsZero() && now.Sub(last) < time.Duration(interval)*time.Minute {
		return false
	}
	s.lastRun[id] = now
	return true
}

// RunOnce evaluates all enabled maintenance rules once. Exposed for tests and
// manual triggers.
func (s *Service) RunOnce(ctx context.Context) {
	s.runMu.Lock()
	defer s.runMu.Unlock()
	s.mut.Lock()
	dstConfigService := s.dstConfig
	gameProcess := s.gameProcess
	updateService := s.updateService
	resolver := s.resolver
	modUpdater := s.modUpdater
	s.mut.Unlock()
	if dstConfigService == nil || gameProcess == nil {
		return
	}
	config, err := dstConfigService.GetDstConfig("")
	if err != nil {
		log.Println("自动维护读取配置失败:", err)
		return
	}
	clusterName := strings.TrimSpace(config.Cluster)
	if clusterName == "" {
		return
	}
	var records []model.AutoCheck
	if err := s.db.Where("cluster_name = ? AND enable = ?", clusterName, 1).Find(&records).Error; err != nil {
		log.Println("自动维护读取规则失败:", err)
		return
	}
	for i := range records {
		rec := records[i]
		if !s.runDue(rec.ID, rec.Interval) {
			continue
		}
		s.runCheck(ctx, clusterName, rec, gameProcess, updateService, resolver, modUpdater)
	}
}

func (s *Service) runCheck(ctx context.Context, clusterName string, rec model.AutoCheck, gameProcess game.Process, updateService update.Update, resolver *archive.PathResolver, modUpdater ModUpdater) {
	switch rec.CheckType {
	case "LEVEL_DOWN":
		running, err := gameProcess.Status(clusterName, rec.Uuid)
		if err != nil {
			log.Printf("自动维护检查世界状态失败 %s: %v", rec.Uuid, err)
			return
		}
		if running {
			return
		}
		s.announce(ctx, clusterName, rec, gameProcess)
		if ctx.Err() != nil {
			return
		}
		if err := gameProcess.Start(clusterName, rec.Uuid); err != nil {
			log.Printf("自动启动世界失败 %s: %v", rec.Uuid, err)
		}
	case "UPDATE_GAME":
		if updateService == nil || resolver == nil {
			return
		}
		latest, err := resolver.GetLastDstVersion()
		if err != nil {
			return
		}
		var local int64
		for _, lv := range s.levelService.GetLevelList(clusterName) {
			if lv.RunVersion > local {
				local = lv.RunVersion
			}
		}
		if latest <= local {
			return
		}
		s.announce(ctx, clusterName, rec, gameProcess)
		if ctx.Err() != nil {
			return
		}
		if err := updateService.Update(clusterName); err != nil {
			log.Printf("自动更新游戏失败: %v", err)
		}
	case "LEVEL_MOD":
		if modUpdater == nil {
			return
		}
		s.announce(ctx, clusterName, rec, gameProcess)
		if ctx.Err() != nil {
			return
		}
		if err := modUpdater.UpdateAllModInfos(clusterName, "zh"); err != nil {
			log.Printf("自动更新模组失败: %v", err)
		}
	}
}

func (s *Service) announce(ctx context.Context, clusterName string, rec model.AutoCheck, gameProcess game.Process) {
	text := strings.TrimSpace(rec.Announcement)
	if text == "" {
		return
	}
	times := rec.Times
	if times <= 0 {
		times = defaultTimes
	}
	if times > 100 {
		times = 100
	}
	sleep := rec.Sleep
	if sleep < 0 {
		sleep = 0
	}
	lines := strings.Split(text, "\n")
	for i := 0; i < times; i++ {
		for _, line := range lines {
			command := `c_announce("` + luaQuote(line) + `")`
			if err := gameProcess.Command(clusterName, "Master", command); err != nil {
				log.Println("自动维护公告发送失败:", err)
			}
		}
		if i < times-1 && sleep > 0 {
			select {
			case <-ctx.Done():
				return
			case <-time.After(time.Duration(sleep) * time.Second):
			}
		}
	}
}

func luaQuote(value string) string {
	var b strings.Builder
	for _, r := range value {
		switch r {
		case '\\':
			b.WriteString(`\\`)
		case '"':
			b.WriteString(`\"`)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		default:
			if r < 0x20 {
				continue
			}
			b.WriteRune(r)
		}
	}
	return b.String()
}

// UpdateInput 自动维护配置保存参数。
type UpdateInput struct {
	CheckType    string
	LevelName    string
	Uuid         string
	Enable       int
	Interval     int
	Announcement string
	Sleep        int
	Times        int
}

// List 返回当前集群指定检查类型的所有世界配置；缺失的世界会自动补齐默认配置。
func (s *Service) List(clusterName, checkType string) ([]model.AutoCheck, error) {
	if strings.TrimSpace(checkType) == "" {
		return nil, errors.New("checkType 不能为空")
	}

	levels := s.levelService.GetLevelList(clusterName)
	var existing []model.AutoCheck
	if err := s.db.Where("cluster_name = ? AND check_type = ?", clusterName, checkType).Find(&existing).Error; err != nil {
		return nil, err
	}

	byUUID := make(map[string]model.AutoCheck, len(existing))
	for _, item := range existing {
		byUUID[item.Uuid] = item
	}

	result := make([]model.AutoCheck, 0, len(levels))
	activeUUIDs := make([]string, 0, len(levels))
	for _, lv := range levels {
		activeUUIDs = append(activeUUIDs, lv.Uuid)
		record, ok := byUUID[lv.Uuid]
		if !ok {
			record = model.AutoCheck{
				Name:         checkType + ":" + lv.Uuid,
				ClusterName:  clusterName,
				LevelName:    lv.LevelName,
				Uuid:         lv.Uuid,
				Enable:       0,
				Interval:     defaultInterval,
				Sleep:        defaultSleep,
				Times:        defaultTimes,
				CheckType:    checkType,
				Announcement: "",
			}
			if err := s.db.Create(&record).Error; err != nil {
				return nil, fmt.Errorf("创建自动维护配置失败: %w", err)
			}
		} else {
			changed := false
			if record.Interval <= 0 {
				record.Interval = defaultInterval
				changed = true
			}
			if record.Sleep <= 0 {
				record.Sleep = defaultSleep
				changed = true
			}
			if record.Times <= 0 {
				record.Times = defaultTimes
				changed = true
			}
			if record.LevelName != lv.LevelName {
				record.LevelName = lv.LevelName
				changed = true
			}
			if record.Name == "" {
				record.Name = checkType + ":" + lv.Uuid
				changed = true
			}
			if changed {
				_ = s.db.Save(&record).Error
			}
		}
		result = append(result, record)
	}

	if len(activeUUIDs) > 0 {
		if err := s.db.Where("cluster_name = ? AND check_type = ? AND uuid NOT IN ?", clusterName, checkType, activeUUIDs).
			Delete(&model.AutoCheck{}).Error; err != nil {
			return nil, err
		}
	}
	return result, nil
}

// Save 按 cluster/checkType/uuid 查找并更新配置；不存在时创建。
func (s *Service) Save(clusterName string, input UpdateInput) (*model.AutoCheck, error) {
	uuid := strings.TrimSpace(input.Uuid)
	if uuid == "" {
		return nil, errors.New("uuid 不能为空")
	}

	checkType := strings.TrimSpace(input.CheckType)
	if checkType == "" {
		var existing model.AutoCheck
		err := s.db.Where("cluster_name = ? AND uuid = ?", clusterName, uuid).First(&existing).Error
		if err != nil {
			return nil, errors.New("checkType 不能为空")
		}
		checkType = existing.CheckType
	}

	levelName := strings.TrimSpace(input.LevelName)
	if levelName == "" {
		for _, lv := range s.levelService.GetLevelList(clusterName) {
			if lv.Uuid == uuid {
				levelName = lv.LevelName
				break
			}
		}
	}

	var record model.AutoCheck
	err := s.db.Where("cluster_name = ? AND check_type = ? AND uuid = ?", clusterName, checkType, uuid).First(&record).Error
	if err != nil {
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, err
		}
		record = model.AutoCheck{
			Name:        checkType + ":" + uuid,
			ClusterName: clusterName,
			Uuid:        uuid,
			CheckType:   checkType,
		}
	}

	record.LevelName = levelName
	record.Enable = input.Enable
	record.Interval = input.Interval
	if record.Interval <= 0 {
		record.Interval = defaultInterval
	}
	record.Announcement = input.Announcement
	record.Sleep = input.Sleep
	if record.Sleep <= 0 {
		record.Sleep = defaultSleep
	}
	record.Times = input.Times
	if record.Times <= 0 {
		record.Times = defaultTimes
	}

	if record.ID == 0 {
		if err := s.db.Create(&record).Error; err != nil {
			return nil, err
		}
	} else if err := s.db.Save(&record).Error; err != nil {
		return nil, err
	}
	return &record, nil
}
