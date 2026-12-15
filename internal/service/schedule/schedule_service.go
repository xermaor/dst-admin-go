package schedule

import (
	"dst-admin-go/internal/model"
	"dst-admin-go/internal/service/backup"
	"dst-admin-go/internal/service/dstConfig"
	"dst-admin-go/internal/service/game"
	"dst-admin-go/internal/service/operation"
	"dst-admin-go/internal/service/update"
	"errors"
	"log"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/robfig/cron/v3"
	"gorm.io/gorm"
)

type ScheduleService struct {
	db          *gorm.DB
	cron        *cron.Cron
	cache       sync.Map
	strategyMap map[string]Strategy
	gameProcess game.Process
	leases      *operation.LeaseManager

	mu      sync.Mutex
	started bool
}

// TaskCron keeps the wall-clock fields of older TZ-prefixed schedules.
// All panel tasks use the scheduler's fixed UTC+8 offset.
func TaskCron(expression string) string {
	fields := strings.Fields(expression)
	if len(fields) > 0 && (strings.HasPrefix(fields[0], "TZ=") || strings.HasPrefix(fields[0], "CRON_TZ=")) {
		fields = fields[1:]
	}
	return strings.Join(fields, " ")
}

func NewScheduleService(
	db *gorm.DB,
	gameProcess game.Process,
	backupService *backup.BackupService,
	updateService update.Update,
	dstConfigService dstConfig.Config,
	leases ...*operation.LeaseManager,
) *ScheduleService {
	leaseManager := operation.NewLeaseManager()
	if len(leases) > 0 && leases[0] != nil {
		leaseManager = leases[0]
	}
	strategyContext := &StrategyContext{
		GameProcess:   gameProcess,
		BackupService: backupService,
		UpdateService: updateService,
		DstConfig:     dstConfigService,
	}
	service := &ScheduleService{
		db:          db,
		gameProcess: gameProcess,
		strategyMap: make(map[string]Strategy),
		leases:      leaseManager,
	}
	service.strategyMap["backup"] = &BackupStrategy{context: strategyContext}
	service.strategyMap["update"] = &UpdateStrategy{context: strategyContext}
	service.strategyMap["start"] = &StartStrategy{context: strategyContext}
	service.strategyMap["stop"] = &StopStrategy{context: strategyContext}
	service.strategyMap["restart"] = &RestartStrategy{context: strategyContext}
	service.strategyMap["regenerate"] = &RegenerateStrategy{context: strategyContext}
	service.strategyMap["startGame"] = &StartGameStrategy{context: strategyContext}
	service.strategyMap["stopGame"] = &StopGameStrategy{context: strategyContext}
	service.strategyMap["none"] = &NoneStrategy{context: strategyContext}
	return service
}

// Start builds a fresh cron instance, loads DB tasks and starts scheduling.
func (s *ScheduleService) Start() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.started {
		return nil
	}
	s.cron = cron.New(cron.WithLocation(time.FixedZone("UTC+8", 8*60*60)))
	s.cache = sync.Map{}
	if err := s.initDBTasksLocked(); err != nil {
		return err
	}
	s.cron.Start()
	s.started = true
	return nil
}

// Stop stops the scheduler and releases cron resources.
func (s *ScheduleService) Stop() {
	s.mu.Lock()
	if !s.started || s.cron == nil {
		s.mu.Unlock()
		return
	}
	c := s.cron
	s.cron = nil
	s.started = false
	s.mu.Unlock()
	ctx := c.Stop()
	<-ctx.Done()
}

func (s *ScheduleService) cronInstance() (*cron.Cron, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.started || s.cron == nil {
		return nil, errors.New("调度服务未启动")
	}
	return s.cron, nil
}

// AddJob 添加定时任务
func (s *ScheduleService) AddJob(task *model.JobTask) error {
	c, err := s.cronInstance()
	if err != nil {
		return err
	}
	taskID := task.ID
	entryID, err := c.AddFunc(TaskCron(task.Cron), func() {
		owner := "schedule-" + strconv.FormatUint(uint64(taskID), 10)
		err := s.leases.WithLease(owner, owner, func() error {
			s.sendAnnouncement(task.ClusterName, task.Announcement, task.Sleep, task.Times)
			strategy, exists := s.strategyMap[task.Category]
			if !exists {
				log.Printf("未找到策略: %s", task.Category)
				return nil
			}
			strategy.Execute(task.ClusterName, task.Uuid)
			return nil
		})
		if err != nil && !errors.Is(err, operation.ErrLeaseBusy) {
			log.Printf("执行定时任务 %d 失败: %v", taskID, err)
		}
	})
	if err != nil {
		return err
	}
	s.cache.Store(entryID, taskID)
	return nil
}

// DeleteJob 删除定时任务
func (s *ScheduleService) DeleteJob(jobID int) error {
	c, err := s.cronInstance()
	if err != nil {
		return err
	}
	entryID := cron.EntryID(jobID)
	taskID, loaded := s.cache.LoadAndDelete(entryID)
	if !loaded {
		log.Printf("未找到任务: %d", jobID)
		return nil
	}
	c.Remove(entryID)
	id, ok := taskID.(uint)
	if !ok {
		return errors.New("无效的任务 ID")
	}
	return s.db.Delete(&model.JobTask{}, id).Error
}

// GetJobs 获取所有任务列表
func (s *ScheduleService) GetJobs() []map[string]interface{} {
	results := make([]map[string]interface{}, 0)
	s.mu.Lock()
	c := s.cron
	s.mu.Unlock()
	if c == nil {
		return results
	}
	entries := c.Entries()
	for _, entry := range entries {
		taskID, exists := s.cache.Load(entry.ID)
		if !exists {
			continue
		}
		id, ok := taskID.(uint)
		if !ok {
			continue
		}
		task := s.findDB(id)
		if task == nil {
			continue
		}
		results = append(results, map[string]interface{}{
			"clusterName":  task.ClusterName,
			"levelName":    task.LevelName,
			"uuid":         task.Uuid,
			"jobId":        entry.ID,
			"next":         entry.Next,
			"prev":         entry.Prev,
			"valid":        entry.Valid(),
			"cron":         TaskCron(task.Cron),
			"comment":      task.Comment,
			"category":     task.Category,
			"announcement": task.Announcement,
		})
	}
	return results
}

// GetInstructList 获取指令列表
func (s *ScheduleService) GetInstructList() []map[string]string {
	labels := map[string]string{
		"backup":     "备份",
		"update":     "更新",
		"start":      "启动世界",
		"stop":       "停止世界",
		"restart":    "重启世界",
		"regenerate": "重新生成世界",
		"startGame":  "启动全部世界",
		"stopGame":   "停止全部世界",
		"none":       "无操作",
	}
	keys := make([]string, 0, len(s.strategyMap))
	for key := range s.strategyMap {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	result := make([]map[string]string, 0, len(keys))
	for _, key := range keys {
		result = append(result, map[string]string{key: labels[key]})
	}
	return result
}

// CreateJobTask 创建定时任务
func (s *ScheduleService) CreateJobTask(task *model.JobTask) error {
	if err := s.db.Create(task).Error; err != nil {
		return err
	}
	if err := s.AddJob(task); err != nil {
		_ = s.db.Delete(&model.JobTask{}, task.ID).Error
		return err
	}
	return nil
}

func (s *ScheduleService) initDBTasksLocked() error {
	var jobTaskList []model.JobTask
	if err := s.db.Find(&jobTaskList).Error; err != nil {
		return err
	}
	for i := range jobTaskList {
		task := &jobTaskList[i]
		if err := s.addJobLocked(task); err != nil {
			log.Println("初始化任务失败", err)
		}
	}
	return nil
}

func (s *ScheduleService) addJobLocked(task *model.JobTask) error {
	taskID := task.ID
	entryID, err := s.cron.AddFunc(TaskCron(task.Cron), func() {
		owner := "schedule-" + strconv.FormatUint(uint64(taskID), 10)
		err := s.leases.WithLease(owner, owner, func() error {
			s.sendAnnouncement(task.ClusterName, task.Announcement, task.Sleep, task.Times)
			strategy, exists := s.strategyMap[task.Category]
			if !exists {
				log.Printf("未找到策略: %s", task.Category)
				return nil
			}
			strategy.Execute(task.ClusterName, task.Uuid)
			return nil
		})
		if err != nil && !errors.Is(err, operation.ErrLeaseBusy) {
			log.Printf("执行定时任务 %d 失败: %v", taskID, err)
		}
	})
	if err != nil {
		return err
	}
	s.cache.Store(entryID, taskID)
	return nil
}

// findDB 从数据库查找任务
func (s *ScheduleService) findDB(taskID uint) *model.JobTask {
	task := &model.JobTask{}
	if err := s.db.Where("ID = ?", taskID).First(task).Error; err != nil {
		return nil
	}
	return task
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

// sendAnnouncement 发送游戏内公告
func (s *ScheduleService) sendAnnouncement(clusterName string, announcement string, sleep int, times int) {
	if strings.TrimSpace(announcement) == "" {
		return
	}
	if times <= 0 {
		times = 1
	}
	if times > 100 {
		times = 100
	}
	if sleep < 0 {
		sleep = 0
	}
	lines := strings.Split(announcement, "\n")
	for i := 0; i < times; i++ {
		for j := range lines {
			command := `c_announce("` + luaQuote(lines[j]) + `")`
			if err := s.gameProcess.Command(clusterName, "Master", command); err != nil {
				log.Println("发送公告到 Master 失败:", err)
			}
			if err := s.gameProcess.Command(clusterName, "Caves", command); err != nil {
				log.Println("发送公告到 Caves 失败:", err)
			}
		}
		if i < times-1 && sleep > 0 {
			time.Sleep(time.Duration(sleep) * time.Second)
		}
	}
}

func (s *ScheduleService) IsRunning() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.started
}
