package statistics

import (
	"dst-admin-go/internal/model"
	"dst-admin-go/internal/pkg/utils"
	"errors"
	"strings"
	"time"

	"gorm.io/gorm"
)

const (
	defaultLimit = 10
	maxLimit     = 100
)

var ErrInvalidUnit = errors.New("unit 必须为 DAY 或 MONTH")

type UserStatistics struct {
	Count int       `json:"y"`
	Date  time.Time `json:"x"`
}

type TopStatistics struct {
	Id         int    `json:"id"`
	Count      int    `json:"count"`
	Name       string `json:"name"`
	KuId       string `json:"kuId"`
	SteamId    string `json:"steamId"`
	Role       string `json:"role"`
	ActionDesc string `json:"actionDesc"`
	CreatedAt  string `json:"createdAt"`
}

type RoleRateStatistics struct {
	Role  string `json:"role"`
	Count int    `json:"count"`
}

type ActiveUserAxis struct {
	X  []int64 `json:"x"`
	Y1 []int   `json:"y1"`
	Y2 []int   `json:"y2"`
}

type Service struct {
	db *gorm.DB
}

func NewService(db *gorm.DB) *Service {
	return &Service{db: db}
}

func normalizeLimit(limit int) int {
	if limit <= 0 {
		return defaultLimit
	}
	if limit > maxLimit {
		return maxLimit
	}
	return limit
}

var cst = time.FixedZone("CST", 8*3600)

func findStamp(stamp int64, data []UserStatistics, monthly bool) *UserStatistics {
	layout := "2006-01-02"
	if monthly {
		layout = "2006-01"
	}
	bucket := time.UnixMilli(stamp + 8*60*60*1000).In(cst).Format(layout)
	for i := range data {
		if data[i].Date.In(cst).Format(layout) == bucket {
			return &data[i]
		}
	}
	return nil
}

// CountActiveUser returns daily or monthly distinct-player counts and
// JoinAnnouncement counts aligned to bucket timestamps.
func (s *Service) CountActiveUser(unit string, start, end time.Time) (*ActiveUserAxis, error) {
	if s.db == nil {
		return nil, errors.New("数据库未初始化")
	}
	unit = strings.ToUpper(strings.TrimSpace(unit))
	var data1, data2 []UserStatistics
	var stamps []int64
	monthly := unit == "MONTH"
	switch unit {
	case "MONTH":
		if err := s.db.Raw("select count(distinct name) as count,created_at as date from player_logs where created_at between ? and ? group by strftime('%Y',created_at),strftime('%m',created_at)", start, end).Scan(&data1).Error; err != nil {
			return nil, err
		}
		if err := s.db.Raw("select count(name) as count,created_at as date from player_logs where created_at between ? and ? and action like '[JoinAnnouncement]' group by strftime('%Y',created_at),strftime('%m',created_at)", start, end).Scan(&data2).Error; err != nil {
			return nil, err
		}
		stamps = utils.Get_stamp_month(start, end)
	case "DAY":
		if err := s.db.Raw("select count(distinct name) as count,created_at as date from player_logs where created_at between ? and ? group by strftime('%m',created_at),strftime('%d',created_at)", start, end).Scan(&data1).Error; err != nil {
			return nil, err
		}
		if err := s.db.Raw("select count(name) as count,created_at as date from player_logs where created_at between ? and ? and action like '[JoinAnnouncement]' group by strftime('%m',created_at),strftime('%d',created_at)", start, end).Scan(&data2).Error; err != nil {
			return nil, err
		}
		stamps = utils.Get_stamp_day(start, end)
	default:
		return nil, ErrInvalidUnit
	}

	axis := &ActiveUserAxis{X: []int64{}, Y1: []int{}, Y2: []int{}}
	for _, stamp := range stamps {
		axis.X = append(axis.X, stamp)
		if d := findStamp(stamp, data1, monthly); d != nil {
			axis.Y1 = append(axis.Y1, d.Count)
		} else {
			axis.Y1 = append(axis.Y1, 0)
		}
		if d := findStamp(stamp, data2, monthly); d != nil {
			axis.Y2 = append(axis.Y2, d.Count)
		} else {
			axis.Y2 = append(axis.Y2, 0)
		}
	}
	return axis, nil
}

func (s *Service) TopUserActiveTimes(start, end time.Time, limit int) ([]TopStatistics, error) {
	if s.db == nil {
		return nil, errors.New("数据库未初始化")
	}
	data := make([]TopStatistics, 0)
	err := s.db.Raw(`
	select
		max(id) as id,count(name) as count, name, ku_id, steam_id, role, action_desc, created_at
	from player_logs
	where created_at between ? and ? and action like '[JoinAnnouncement]'
	group by name order by count(id) DESC limit ?
	`, start, end, normalizeLimit(limit)).Scan(&data).Error
	return data, err
}

func (s *Service) TopUserLoginTimes(start, end time.Time, limit int) ([]TopStatistics, error) {
	if s.db == nil {
		return nil, errors.New("数据库未初始化")
	}
	data := make([]TopStatistics, 0)
	err := s.db.Raw(`
	select
		max(p.id) as id,count(p.name) as count, p.name, c.ku_id, c.steam_id, role, action_desc, p.created_at
	from player_logs p
	left join connects c on p.name = c.name
	where p.created_at between ? and ? and p.action like '[JoinAnnouncement]'
	group by p.name order by count(p.id) DESC limit ?
	`, start, end, normalizeLimit(limit)).Scan(&data).Error
	return data, err
}

func (s *Service) TopDeaths(start, end time.Time, limit int) ([]TopStatistics, error) {
	if s.db == nil {
		return nil, errors.New("数据库未初始化")
	}
	data := make([]TopStatistics, 0)
	err := s.db.Raw(`
	select
		max(id) as id, count(id) as count, name, ku_id, steam_id, role, action_desc, created_at
	from player_logs
	where created_at between ? and ? and action like '[DeathAnnouncement]'
	group by name order by count(id) DESC limit ?
	`, start, end, normalizeLimit(limit)).Scan(&data).Error
	return data, err
}

func (s *Service) CountRoleRate(start, end time.Time) ([]RoleRateStatistics, error) {
	if s.db == nil {
		return nil, errors.New("数据库未初始化")
	}
	data := make([]RoleRateStatistics, 0)
	err := s.db.Raw(`
	select
		role as role, count(distinct name) as count
	from player_logs
	where role != '' and created_at between ? and ?
	group by role
	`, start, end).Scan(&data).Error
	return data, err
}

func (s *Service) LastRegenerate(limit int) ([]model.Regenerate, error) {
	if s.db == nil {
		return nil, errors.New("数据库未初始化")
	}
	data := make([]model.Regenerate, 0)
	err := s.db.Raw("select * from regenerates order by created_at DESC limit ?", normalizeLimit(limit)).Scan(&data).Error
	return data, err
}
