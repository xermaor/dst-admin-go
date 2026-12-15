package mod

import (
	"dst-admin-go/internal/model"
	"dst-admin-go/internal/pkg/validate"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

type DiagnosticIssue struct {
	Severity string `json:"severity"` // error / warning / info
	Code     string `json:"code"`
	ModID    string `json:"modId,omitempty"`
	Message  string `json:"message"`
}

type DiagnosticReport struct {
	ClusterName string            `json:"clusterName"`
	LevelName   string            `json:"levelName"`
	CheckedAt   time.Time         `json:"checkedAt"`
	EnabledMods []string          `json:"enabledMods"`
	Issues      []DiagnosticIssue `json:"issues"`
	Healthy     bool              `json:"healthy"`
}

var workshopKeyRe = regexp.MustCompile(`workshop-\d+`)

// AnalyzeModConfig analyzes modoverrides.lua content against installed DB mods.
// installedCheck reports whether a workshop mod directory exists on disk.
func AnalyzeModConfig(content string, mods []model.ModInfo, installedCheck func(string) bool) ([]string, []DiagnosticIssue, error) {
	issues := []DiagnosticIssue{}
	enabled := []string{}
	root, err := parseModConfigTable(content)
	if err != nil {
		issues = append(issues, DiagnosticIssue{
			Severity: "error",
			Code:     "MODOVERRIDES_INVALID",
			Message:  "modoverrides.lua 解析失败: " + err.Error(),
		})
		return enabled, issues, nil
	}

	counts := map[string]int{}
	for _, match := range workshopKeyRe.FindAllString(content, -1) {
		counts[match]++
	}
	for key, count := range counts {
		if count > 1 {
			issues = append(issues, DiagnosticIssue{
				Severity: "warning",
				Code:     "DUPLICATE_ENTRY",
				ModID:    strings.TrimPrefix(key, "workshop-"),
				Message:  "modoverrides.lua 中存在重复配置项",
			})
		}
	}

	byID := make(map[string]model.ModInfo, len(mods))
	for _, m := range mods {
		byID[m.Modid] = m
	}
	for key, value := range root {
		if !strings.HasPrefix(key, "workshop-") {
			continue
		}
		modID := strings.TrimPrefix(key, "workshop-")
		if !validate.WorkshopID(modID) {
			issues = append(issues, DiagnosticIssue{
				Severity: "error",
				Code:     "INVALID_WORKSHOP_ID",
				ModID:    modID,
				Message:  "配置项不是有效的 Workshop ID",
			})
			continue
		}
		entry, _ := value.(map[string]interface{})
		if entry != nil {
			if enabledValue, ok := entry["enabled"]; ok {
				if b, ok := enabledValue.(bool); ok && !b {
					continue
				}
			}
		}
		enabled = append(enabled, modID)
		record, ok := byID[modID]
		if !ok {
			issues = append(issues, DiagnosticIssue{
				Severity: "warning",
				Code:     "NOT_IN_DATABASE",
				ModID:    modID,
				Message:  "模组已启用但本地模组库中没有记录",
			})
			continue
		}
		if record.Update {
			issues = append(issues, DiagnosticIssue{
				Severity: "warning",
				Code:     "UPDATE_AVAILABLE",
				ModID:    modID,
				Message:  "模组有可用更新",
			})
		}
		if installedCheck != nil && !installedCheck(modID) {
			issues = append(issues, DiagnosticIssue{
				Severity: "warning",
				Code:     "FILES_MISSING",
				ModID:    modID,
				Message:  "未在模组下载目录找到对应文件",
			})
		}
	}
	return enabled, issues, nil
}

// parseModConfigTable is overridden in tests; production uses the sandboxed Lua parser.
func parseModConfigTable(content string) (map[string]interface{}, error) {
	if strings.TrimSpace(content) == "" {
		return map[string]interface{}{}, nil
	}
	return luaTableToMapSafe(content)
}

// Diagnose checks modoverrides.lua for one world against the mod database.
func (s *ModService) Diagnose(clusterName, levelName string) (*DiagnosticReport, error) {
	if !validate.SafeName(levelName) {
		return nil, &invalidNameError{"无效的世界名称"}
	}
	report := &DiagnosticReport{
		ClusterName: clusterName,
		LevelName:   levelName,
		CheckedAt:   time.Now(),
		EnabledMods: []string{},
		Issues:      []DiagnosticIssue{},
	}
	config, err := s.dstConfig.GetDstConfig(clusterName)
	if err != nil {
		return nil, err
	}
	path := s.pathResolver.ModoverridesPath(clusterName, levelName)
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			report.Issues = append(report.Issues, DiagnosticIssue{
				Severity: "warning",
				Code:     "MODOVERRIDES_MISSING",
				Message:  "modoverrides.lua 不存在",
			})
			report.Healthy = false
			return report, nil
		}
		return nil, err
	}

	var mods []model.ModInfo
	if err := s.db.Find(&mods).Error; err != nil {
		return nil, err
	}
	var installedCheck func(string) bool
	if config.Mod_download_path != "" {
		installedCheck = func(id string) bool {
			info, err := os.Stat(filepath.Join(config.Mod_download_path, "steamapps", "workshop", "content", "322330", id))
			return err == nil && info.IsDir()
		}
	}
	enabled, issues, err := AnalyzeModConfig(string(data), mods, installedCheck)
	if err != nil {
		return nil, err
	}
	report.EnabledMods = enabled
	report.Issues = issues
	report.Healthy = len(issues) == 0
	return report, nil
}

type invalidNameError struct{ msg string }

func (e *invalidNameError) Error() string { return e.msg }
