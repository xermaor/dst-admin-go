package autoCheck

import (
	"errors"
	"fmt"
	"strings"

	"dst-admin-go/internal/model"
	"dst-admin-go/internal/service/level"

	"gorm.io/gorm"
)

const (
	defaultInterval = 20
	defaultSleep    = 1
	defaultTimes    = 1
)

// Service 管理自动维护配置（自动重启、自动更新、自动模组更新）。
type Service struct {
	db           *gorm.DB
	levelService *level.LevelService
}

func NewService(db *gorm.DB, levelService *level.LevelService) *Service {
	return &Service{db: db, levelService: levelService}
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
