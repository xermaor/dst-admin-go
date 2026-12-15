package mod

import (
	"dst-admin-go/internal/model"
	"dst-admin-go/internal/pkg/validate"
	"dst-admin-go/internal/service/archive"
	"dst-admin-go/internal/service/dstConfig"
	"dst-admin-go/internal/service/operation"
	"errors"
	"net/http"
	"strings"
	"sync"
	"time"

	"gorm.io/gorm"
)

const (
	defaultSteamAPIKey = "73DF9F781D195DFD3D19DED1CB72EEE6"
	appID              = 322330
	language           = 6
	maxModArchiveSize  = int64(256 << 20) // 256 MiB
	maxSteamJSONSize   = int64(8 << 20)   // 8 MiB
)

var steamHTTPClient = &http.Client{Timeout: 15 * time.Second}

func (s *ModService) steamKey() string {
	if s != nil && strings.TrimSpace(s.steamAPIKey) != "" {
		return strings.TrimSpace(s.steamAPIKey)
	}
	return defaultSteamAPIKey
}

func validateModID(modId string) error {
	if !validate.WorkshopID(modId) && !validate.SafeName(modId) {
		return errors.New("无效的模组 ID")
	}
	return nil
}

type ModService struct {
	db           *gorm.DB
	dstConfig    dstConfig.Config
	pathResolver *archive.PathResolver
	steamAPIKey  string
	leases       *operation.LeaseManager
	jobs         *operation.JobService

	catalogMu      sync.Mutex
	catalogURL     string
	catalogClient  *http.Client
	catalogCache   []CatalogEntry
	catalogFetched time.Time
}

// SetOperation injects the shared lease and job services.
func (s *ModService) SetOperation(leases *operation.LeaseManager, jobs *operation.JobService) {
	s.leases = leases
	s.jobs = jobs
}

func (s *ModService) runModOperation(kind, clusterName, modId string, fn func() (*model.ModInfo, error)) (*model.ModInfo, error) {
	var result *model.ModInfo
	exec := func() error {
		if s.jobs == nil {
			var err error
			result, err = fn()
			return err
		}
		_, err := s.jobs.RunSync(kind, clusterName, modId, func(update func(int, string)) (interface{}, error) {
			update(10, "处理模组")
			var err error
			result, err = fn()
			if err != nil {
				return nil, err
			}
			update(100, "完成")
			return nil, nil
		})
		return err
	}
	if s.leases == nil {
		if err := exec(); err != nil {
			return nil, err
		}
		return result, nil
	}
	if err := s.leases.WithLease("mod:"+clusterName+":"+modId, "mod-service", exec); err != nil {
		return nil, err
	}
	return result, nil
}

func NewModService(db *gorm.DB, config dstConfig.Config, pathResolver *archive.PathResolver, steamAPIKey ...string) *ModService {
	key := ""
	if len(steamAPIKey) > 0 {
		key = steamAPIKey[0]
	}
	return &ModService{
		db:            db,
		dstConfig:     config,
		pathResolver:  pathResolver,
		steamAPIKey:   key,
		catalogClient: &http.Client{Timeout: 15 * time.Second},
	}
}

// SearchResult 搜索结果
type SearchResult struct {
	Page      int       `json:"page"`
	Size      int       `json:"size"`
	Total     int       `json:"total"`
	TotalPage int       `json:"totalPage"`
	Data      []ModInfo `json:"data"`
}

// ModInfo 搜索返回的mod信息
type ModInfo struct {
	ID            string  `json:"id"`
	Name          string  `json:"name"`
	Author        string  `json:"author"`
	Desc          string  `json:"desc"`
	Time          int     `json:"time"`
	Sub           int     `json:"sub"`
	Img           string  `json:"img"`
	FileUrl       string  `json:"file_url"`
	V             string  `json:"v"`
	LastTime      float64 `json:"last_time"`
	ConsumerAppid float64 `json:"consumer_appid"`
	CreatorAppid  float64 `json:"creator_appid"`
	Vote          struct {
		Star int `json:"star"`
		Num  int `json:"num"`
	} `json:"vote"`
	Child []string `json:"child,omitempty"`
}

// Publishedfiledetail Steam API 返回的模组详情
type Publishedfiledetail struct {
	Publishedfileid       string  `json:"publishedfileid"`
	Result                int     `json:"result"`
	Creator               string  `json:"creator"`
	CreatorAppID          int     `json:"creator_app_id"`
	ConsumerAppID         int     `json:"consumer_app_id"`
	Filename              string  `json:"filename"`
	FileURL               string  `json:"file_url"`
	HcontentFile          string  `json:"hcontent_file"`
	PreviewURL            string  `json:"preview_url"`
	HcontentPreview       string  `json:"hcontent_preview"`
	Title                 string  `json:"title"`
	Description           string  `json:"description"`
	TimeCreated           float64 `json:"time_created"`
	TimeUpdated           float64 `json:"time_updated"`
	Visibility            int     `json:"visibility"`
	BanReason             string  `json:"ban_reason"`
	Subscriptions         int     `json:"subscriptions"`
	Favorited             int     `json:"favorited"`
	LifetimeSubscriptions int     `json:"lifetime_subscriptions"`
	LifetimeFavorited     int     `json:"lifetime_favorited"`
	Views                 int     `json:"views"`
	Tags                  []struct {
		Tag string `json:"tag"`
	} `json:"tags"`
}

// WorkshopItemDetail UGC mod详情
type WorkshopItemDetail struct {
	WorkShopId  string  `json:"workshopId"`
	Name        string  `json:"name"`
	Timeupdated int64   `json:"timeupdated"`
	Timelast    float64 `json:"timelast"`
	Img         string  `json:"img"`
}

// WorkshopItem ACF文件中的Workshop项
type WorkshopItem struct {
	TimeUpdated int64
	Manifest    string
	Ugchandle   string
}
