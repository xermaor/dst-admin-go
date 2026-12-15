package world

import (
	"dst-admin-go/internal/model"
	"dst-admin-go/internal/service/game"
	"dst-admin-go/internal/service/level"
	"errors"

	"gorm.io/gorm"
)

type LevelOverview struct {
	Uuid     string        `json:"uuid"`
	Name     string        `json:"name"`
	IsMaster bool          `json:"isMaster"`
	Running  bool          `json:"running"`
	Ps       game.DstPsAux `json:"ps"`
	Error    string        `json:"error,omitempty"`
}

type Overview struct {
	ClusterName    string                `json:"clusterName"`
	Levels         []LevelOverview       `json:"levels"`
	RecentConsole  []model.ConsoleRecord `json:"recentConsole"`
	RecentSpawns   []model.Spawn         `json:"recentSpawns"`
	RecentConnects []model.Connect       `json:"recentConnects"`
}

type Service struct {
	db          *gorm.DB
	level       *level.LevelService
	gameProcess game.Process
}

func NewService(db *gorm.DB, levelService *level.LevelService, gameProcess game.Process) *Service {
	return &Service{db: db, level: levelService, gameProcess: gameProcess}
}

func (s *Service) RecordConsole(clusterName, levelName, command, operator string, success bool, message string) error {
	if s.db == nil {
		return errors.New("数据库未初始化")
	}
	record := model.ConsoleRecord{
		ClusterName: clusterName,
		LevelName:   levelName,
		Command:     command,
		Operator:    operator,
		Success:     success,
		Message:     message,
	}
	return s.db.Create(&record).Error
}

func normalizeLimit(limit int) int {
	if limit <= 0 {
		return 50
	}
	if limit > 200 {
		return 200
	}
	return limit
}

func (s *Service) ListConsole(clusterName, levelName string, limit int) ([]model.ConsoleRecord, error) {
	if s.db == nil {
		return nil, errors.New("数据库未初始化")
	}
	query := s.db.Where("cluster_name = ?", clusterName)
	if levelName != "" {
		query = query.Where("level_name = ?", levelName)
	}
	var records []model.ConsoleRecord
	err := query.Order("created_at desc").Limit(normalizeLimit(limit)).Find(&records).Error
	return records, err
}

func (s *Service) ListSpawns(clusterName string, limit int) ([]model.Spawn, error) {
	if s.db == nil {
		return nil, errors.New("数据库未初始化")
	}
	var records []model.Spawn
	err := s.db.Where("cluster_name = ?", clusterName).Order("created_at desc").Limit(normalizeLimit(limit)).Find(&records).Error
	return records, err
}

func (s *Service) ListConnects(clusterName string, limit int) ([]model.Connect, error) {
	if s.db == nil {
		return nil, errors.New("数据库未初始化")
	}
	var records []model.Connect
	err := s.db.Where("cluster_name = ?", clusterName).Order("created_at desc").Limit(normalizeLimit(limit)).Find(&records).Error
	return records, err
}

func (s *Service) GetOverview(clusterName string) Overview {
	overview := Overview{
		ClusterName:    clusterName,
		Levels:         []LevelOverview{},
		RecentConsole:  []model.ConsoleRecord{},
		RecentSpawns:   []model.Spawn{},
		RecentConnects: []model.Connect{},
	}
	if s.level != nil {
		processes := map[string]game.DstPsAux{}
		if ps, err := game.LinuxWorldProcesses(clusterName); err == nil {
			processes = ps
		}
		for _, lv := range s.level.GetLevelList(clusterName) {
			item := LevelOverview{Uuid: lv.Uuid, Name: lv.LevelName, IsMaster: lv.IsMaster, Ps: processes[lv.Uuid]}
			if s.gameProcess != nil {
				running, err := s.gameProcess.Status(clusterName, lv.Uuid)
				if err != nil {
					item.Error = err.Error()
				} else {
					item.Running = running
				}
			}
			overview.Levels = append(overview.Levels, item)
		}
	}
	if console, err := s.ListConsole(clusterName, "", 20); err == nil {
		overview.RecentConsole = console
	}
	if spawns, err := s.ListSpawns(clusterName, 20); err == nil {
		overview.RecentSpawns = spawns
	}
	if connects, err := s.ListConnects(clusterName, 20); err == nil {
		overview.RecentConnects = connects
	}
	return overview
}
