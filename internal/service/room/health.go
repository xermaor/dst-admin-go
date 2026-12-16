package room

import (
	"context"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	checkStatusOK    = "ok"
	checkStatusWarn  = "warn"
	checkStatusError = "error"
)

// Health checks room configuration, writability, save health, world
// directories and world port availability.
func (s *Service) Health(ctx context.Context) (HealthDTO, error) {
	checks := make([]HealthCheck, 0, 8)
	clusterName := s.cluster()

	add := func(id, name, status, message string, fixable bool) {
		checks = append(checks, HealthCheck{
			ID:      id,
			Name:    name,
			Status:  status,
			Message: message,
			Fixable: fixable,
		})
	}

	// 1. cluster.ini presence and readability.
	if s.resolver == nil {
		add("config", "房间配置", checkStatusError, "路径解析服务未初始化", false)
	} else {
		path := s.resolver.ClusterIniPath(clusterName)
		data, err := os.ReadFile(path)
		switch {
		case os.IsNotExist(err):
			add("config", "房间配置", checkStatusError, "cluster.ini 不存在", false)
		case err != nil:
			add("config", "房间配置", checkStatusError, "无法读取 cluster.ini: "+err.Error(), false)
		default:
			if len(strings.TrimSpace(string(data))) == 0 {
				add("config", "房间配置", checkStatusWarn, "cluster.ini 为空", true)
			} else if s.gameCfg != nil {
				if _, perr := s.gameCfg.GetClusterIni(clusterName); perr != nil {
					add("config", "房间配置", checkStatusError, "cluster.ini 解析失败: "+perr.Error(), false)
				} else {
					add("config", "房间配置", checkStatusOK, "cluster.ini 可读", true)
				}
			} else {
				add("config", "房间配置", checkStatusOK, "cluster.ini 可读", true)
			}
		}
	}

	// 2. Cluster directory writability via a temporary probe file.
	if s.resolver == nil {
		add("writable", "集群目录权限", checkStatusError, "路径解析服务未初始化", false)
	} else {
		dir := s.resolver.ClusterPath(clusterName)
		info, err := os.Stat(dir)
		if err != nil || !info.IsDir() {
			add("writable", "集群目录权限", checkStatusError, "集群目录不存在: "+dir, false)
		} else if probe, perr := os.CreateTemp(dir, ".room-health-*"); perr != nil {
			add("writable", "集群目录权限", checkStatusError, "集群目录不可写: "+perr.Error(), false)
		} else {
			name := probe.Name()
			_ = probe.Close()
			_ = os.Remove(name)
			add("writable", "集群目录权限", checkStatusOK, "集群目录可写", false)
		}
	}

	// 3. Save health report.
	if s.saveHealth == nil {
		add("save-health", "存档健康", checkStatusWarn, "存档健康服务未初始化", false)
	} else if report, err := s.saveHealth.Check(clusterName); err != nil {
		add("save-health", "存档健康", checkStatusError, err.Error(), false)
	} else if !report.Healthy {
		msg := strings.Join(report.Issues, "; ")
		if msg == "" {
			msg = "存档健康检查未通过"
		}
		add("save-health", "存档健康", checkStatusError, msg, true)
	} else if len(report.Warnings) > 0 {
		add("save-health", "存档健康", checkStatusWarn, strings.Join(report.Warnings, "; "), true)
	} else {
		add("save-health", "存档健康", checkStatusOK, "存档健康", true)
	}

	// 4/5. World directories and port conflicts.
	worlds := s.worldsFor(clusterName)
	if len(worlds) == 0 {
		add("world-dirs", "世界目录", checkStatusWarn, "未发现世界", false)
	}
	for _, lv := range worlds {
		label := worldLabel(lv)
		dirID := "world-dir:" + lv.Uuid
		if s.resolver == nil {
			add(dirID, "世界目录 "+label, checkStatusError, "路径解析服务未初始化", false)
		} else {
			dir := filepath.Join(s.resolver.ClusterPath(clusterName), lv.Uuid)
			if info, err := os.Stat(dir); err != nil || !info.IsDir() {
				add(dirID, "世界目录 "+label, checkStatusError, "世界目录不存在: "+dir, false)
			} else {
				add(dirID, "世界目录 "+label, checkStatusOK, "目录存在", false)
			}
		}

		port := lv.ServerIni.ServerPort
		if port == 0 {
			continue
		}
		portID := "world-port:" + lv.Uuid
		if port > 65535 {
			add(portID, fmt.Sprintf("端口 %d (%s)", port, label), checkStatusError, "端口超出范围", true)
			continue
		}
		running := false
		if s.gameProc != nil {
			if ok, err := s.gameProc.Status(clusterName, lv.Uuid); err == nil {
				running = ok
			}
		}
		if running {
			add(portID, fmt.Sprintf("端口 %d (%s)", port, label), checkStatusOK, "世界运行中，端口正在使用", false)
			continue
		}
		ln, err := net.Listen("tcp", fmt.Sprintf(":%d", port))
		if err != nil {
			add(portID, fmt.Sprintf("端口 %d (%s)", port, label), checkStatusError,
				fmt.Sprintf("端口 %d 已被占用: %v", port, err), true)
			continue
		}
		_ = ln.Close()
		add(portID, fmt.Sprintf("端口 %d (%s)", port, label), checkStatusOK, fmt.Sprintf("端口 %d 可用", port), false)
	}

	status := checkStatusOK
	for _, c := range checks {
		if c.Status == checkStatusError {
			status = checkStatusError
			break
		}
		if c.Status == checkStatusWarn {
			status = checkStatusWarn
		}
	}
	_ = ctx
	return HealthDTO{
		Status:    status,
		Checks:    checks,
		CheckedAt: time.Now().UTC().Format(time.RFC3339),
	}, nil
}
