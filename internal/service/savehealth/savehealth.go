package savehealth

import (
	"dst-admin-go/internal/pkg/validate"
	"dst-admin-go/internal/service/archive"
	"dst-admin-go/internal/service/dstConfig"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"
)

type LevelReport struct {
	Uuid              string `json:"uuid"`
	Name              string `json:"name"`
	DirExists         bool   `json:"dirExists"`
	ServerIni         bool   `json:"serverIni"`
	Modoverrides      bool   `json:"modoverrides"`
	Leveldataoverride bool   `json:"leveldataoverride"`
	SessionDir        bool   `json:"sessionDir"`
}

type Report struct {
	ClusterName   string        `json:"clusterName"`
	ClusterDir    string        `json:"clusterDir"`
	Healthy       bool          `json:"healthy"`
	CheckedAt     time.Time     `json:"checkedAt"`
	HasClusterIni bool          `json:"hasClusterIni"`
	HasToken      bool          `json:"hasToken"`
	HasLevelJSON  bool          `json:"hasLevelJSON"`
	HasModSetup   bool          `json:"hasModSetup"`
	Levels        []LevelReport `json:"levels"`
	Issues        []string      `json:"issues"`
	Warnings      []string      `json:"warnings"`
}

type Service struct {
	archive   *archive.PathResolver
	dstConfig dstConfig.Config
}

func NewService(resolver *archive.PathResolver, config dstConfig.Config) *Service {
	return &Service{archive: resolver, dstConfig: config}
}

type levelConfigFile struct {
	LevelList []struct {
		Name string `json:"name"`
		File string `json:"file"`
	} `json:"levelList"`
}

func regularNonEmpty(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular() && info.Size() > 0
}

func dirExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

func (s *Service) Check(clusterName string) (Report, error) {
	report := Report{
		ClusterName: clusterName,
		CheckedAt:   time.Now(),
		Levels:      []LevelReport{},
		Issues:      []string{},
		Warnings:    []string{},
	}
	if !validate.SafeName(clusterName) {
		return report, errors.New("无效的集群名称")
	}
	if s.dstConfig == nil || s.archive == nil {
		return report, errors.New("服务未初始化")
	}
	if _, err := s.dstConfig.GetDstConfig(clusterName); err != nil {
		return report, err
	}
	clusterDir := s.archive.ClusterPath(clusterName)
	report.ClusterDir = clusterDir
	if !dirExists(clusterDir) {
		report.Issues = append(report.Issues, "集群目录不存在")
		return report, nil
	}
	report.HasClusterIni = regularNonEmpty(filepath.Join(clusterDir, "cluster.ini"))
	if !report.HasClusterIni {
		report.Issues = append(report.Issues, "cluster.ini 不存在或为空")
	}
	report.HasToken = regularNonEmpty(filepath.Join(clusterDir, "cluster_token.txt"))
	if !report.HasToken {
		report.Warnings = append(report.Warnings, "cluster_token.txt 不存在或为空")
	}
	report.HasModSetup = regularNonEmpty(s.archive.GetModSetup(clusterName))
	if !report.HasModSetup {
		report.Warnings = append(report.Warnings, "dedicated_server_mods_setup.lua 不存在或为空")
	}

	levelJSONPath := filepath.Join(clusterDir, "level.json")
	report.HasLevelJSON = regularNonEmpty(levelJSONPath)
	var levels []struct {
		Name string
		File string
	}
	if report.HasLevelJSON {
		data, err := os.ReadFile(levelJSONPath)
		if err != nil {
			report.Issues = append(report.Issues, "读取 level.json 失败: "+err.Error())
		} else {
			var cfg levelConfigFile
			if err := json.Unmarshal(data, &cfg); err != nil {
				report.Issues = append(report.Issues, "level.json 格式错误: "+err.Error())
			} else {
				for _, item := range cfg.LevelList {
					if !validate.SafeName(item.File) {
						report.Issues = append(report.Issues, "level.json 包含非法世界路径: "+item.File)
						continue
					}
					levels = append(levels, struct {
						Name string
						File string
					}{Name: item.Name, File: item.File})
				}
			}
		}
	} else {
		report.Warnings = append(report.Warnings, "level.json 不存在，使用目录探测")
	}
	if len(levels) == 0 {
		for _, name := range []string{"Master", "Caves"} {
			if dirExists(filepath.Join(clusterDir, name)) {
				levels = append(levels, struct {
					Name string
					File string
				}{Name: strings.ToLower(name), File: name})
			}
		}
	}
	if len(levels) == 0 {
		report.Issues = append(report.Issues, "未找到任何世界目录")
	}

	for _, lv := range levels {
		lvDir := filepath.Join(clusterDir, lv.File)
		item := LevelReport{
			Uuid:              lv.File,
			Name:              lv.Name,
			DirExists:         dirExists(lvDir),
			ServerIni:         regularNonEmpty(filepath.Join(lvDir, "server.ini")),
			Modoverrides:      regularNonEmpty(filepath.Join(lvDir, "modoverrides.lua")),
			Leveldataoverride: regularNonEmpty(filepath.Join(lvDir, "leveldataoverride.lua")),
			SessionDir:        dirExists(filepath.Join(lvDir, "save", "session")),
		}
		if !item.DirExists {
			report.Issues = append(report.Issues, "世界目录不存在: "+lv.File)
		} else {
			if !item.ServerIni {
				report.Issues = append(report.Issues, "世界缺少 server.ini: "+lv.File)
			}
			if !item.Modoverrides {
				report.Warnings = append(report.Warnings, "世界缺少 modoverrides.lua: "+lv.File)
			}
			if !item.Leveldataoverride {
				report.Warnings = append(report.Warnings, "世界缺少 leveldataoverride.lua: "+lv.File)
			}
			if !item.SessionDir {
				report.Warnings = append(report.Warnings, "世界尚未生成 save/session: "+lv.File)
			}
		}
		report.Levels = append(report.Levels, item)
	}
	report.Healthy = len(report.Issues) == 0
	return report, nil
}
