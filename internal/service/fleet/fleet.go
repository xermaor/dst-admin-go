package fleet

import (
	"bytes"
	"context"
	"dst-admin-go/internal/model"
	"dst-admin-go/internal/pkg/validate"
	"dst-admin-go/internal/service/operation"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"strings"
	"time"

	"gorm.io/gorm"
)

type Input struct {
	Name    string `json:"name"`
	BaseURL string `json:"baseUrl"`
	Token   string `json:"token"`
	Enabled bool   `json:"enabled"`
}

type AgentView struct {
	ID         uint       `json:"id"`
	Name       string     `json:"name"`
	BaseURL    string     `json:"baseUrl"`
	Enabled    bool       `json:"enabled"`
	HasToken   bool       `json:"hasToken"`
	LastStatus string     `json:"lastStatus"`
	LastError  string     `json:"lastError"`
	LastSeen   *time.Time `json:"lastSeen"`
	CreatedAt  time.Time  `json:"createdAt"`
	UpdatedAt  time.Time  `json:"updatedAt"`
}

type Service struct {
	db     *gorm.DB
	leases *operation.LeaseManager
	jobs   *operation.JobService
	client *http.Client
}

func NewService(db *gorm.DB, leases *operation.LeaseManager, jobs *operation.JobService) *Service {
	if leases == nil {
		leases = operation.NewLeaseManager()
	}
	return &Service{
		db:     db,
		leases: leases,
		jobs:   jobs,
		client: &http.Client{Timeout: 30 * time.Second},
	}
}

func validateInput(input Input, requireToken bool) (Input, error) {
	input.Name = strings.TrimSpace(input.Name)
	if input.Name == "" || len(input.Name) > 64 || strings.ContainsAny(input.Name, "\x00\r\n") {
		return input, errors.New("name 不能为空且长度不能超过 64")
	}
	input.BaseURL = strings.TrimRight(strings.TrimSpace(input.BaseURL), "/")
	parsed, err := url.Parse(input.BaseURL)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" {
		return input, errors.New("baseUrl 必须是有效的 http/https 地址，且不能包含用户信息、查询参数或片段")
	}
	input.Token = strings.TrimSpace(input.Token)
	if requireToken && input.Token == "" {
		return input, errors.New("token 不能为空")
	}
	if len(input.Token) > 512 || strings.ContainsAny(input.Token, "\x00\r\n") {
		return input, errors.New("token 非法")
	}
	return input, nil
}

func toView(a model.FleetAgent) AgentView {
	return AgentView{
		ID: a.ID, Name: a.Name, BaseURL: a.BaseURL, Enabled: a.Enabled,
		HasToken: a.Token != "", LastStatus: a.LastStatus, LastError: a.LastError,
		LastSeen: a.LastSeen, CreatedAt: a.CreatedAt, UpdatedAt: a.UpdatedAt,
	}
}

func (s *Service) Create(input Input) (*AgentView, error) {
	clean, err := validateInput(input, true)
	if err != nil {
		return nil, err
	}
	agent := model.FleetAgent{Name: clean.Name, BaseURL: clean.BaseURL, Token: clean.Token, Enabled: clean.Enabled}
	if err := s.db.Create(&agent).Error; err != nil {
		return nil, err
	}
	view := toView(agent)
	return &view, nil
}

func (s *Service) Update(id uint, input Input) (*AgentView, error) {
	agent, err := s.load(id)
	if err != nil {
		return nil, err
	}
	clean, err := validateInput(input, false)
	if err != nil {
		return nil, err
	}
	agent.Name = clean.Name
	agent.BaseURL = clean.BaseURL
	agent.Enabled = clean.Enabled
	if clean.Token != "" {
		agent.Token = clean.Token
	}
	if err := s.db.Save(agent).Error; err != nil {
		return nil, err
	}
	view := toView(*agent)
	return &view, nil
}

func (s *Service) Delete(id uint) error {
	if _, err := s.load(id); err != nil {
		return err
	}
	return s.db.Delete(&model.FleetAgent{}, id).Error
}

func (s *Service) List() ([]AgentView, error) {
	var agents []model.FleetAgent
	if err := s.db.Order("name asc").Find(&agents).Error; err != nil {
		return nil, err
	}
	result := make([]AgentView, 0, len(agents))
	for _, a := range agents {
		result = append(result, toView(a))
	}
	return result, nil
}

func (s *Service) load(id uint) (*model.FleetAgent, error) {
	var agent model.FleetAgent
	if err := s.db.First(&agent, id).Error; err != nil {
		return nil, err
	}
	return &agent, nil
}

type envelope struct {
	Code int             `json:"code"`
	Msg  string          `json:"msg"`
	Data json.RawMessage `json:"data"`
}

func (s *Service) call(ctx context.Context, agent *model.FleetAgent, method, path string, body interface{}) (json.RawMessage, error) {
	var reader io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		reader = bytes.NewReader(data)
	}
	target := strings.TrimRight(agent.BaseURL, "/") + path
	req, err := http.NewRequestWithContext(ctx, method, target, reader)
	if err != nil {
		return nil, err
	}
	req.Header.Set("X-Agent-Token", agent.Token)
	req.Header.Set("X-Agent-Protocol", "2.0")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("连接 Agent 失败: %w", err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, err
	}
	var env envelope
	if err := json.Unmarshal(raw, &env); err != nil {
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return nil, fmt.Errorf("Agent 返回状态码 %d", resp.StatusCode)
		}
		return nil, fmt.Errorf("Agent 响应格式错误")
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 || env.Code != 200 {
		msg := strings.TrimSpace(env.Msg)
		if msg == "" {
			msg = fmt.Sprintf("Agent 返回状态码 %d", resp.StatusCode)
		}
		return nil, errors.New(msg)
	}
	return env.Data, nil
}

func (s *Service) recordStatus(agent *model.FleetAgent, callErr error) {
	if callErr != nil {
		agent.LastStatus = "offline"
		agent.LastError = truncate(callErr.Error(), 512)
	} else {
		now := time.Now()
		agent.LastStatus = "online"
		agent.LastError = ""
		agent.LastSeen = &now
	}
	_ = s.db.Model(&model.FleetAgent{}).Where("id = ?", agent.ID).Updates(map[string]interface{}{
		"last_status": agent.LastStatus,
		"last_error":  agent.LastError,
		"last_seen":   agent.LastSeen,
	}).Error
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}

// Check calls the remote agent status endpoint and updates stored health.
func (s *Service) Check(ctx context.Context, id uint) (json.RawMessage, error) {
	agent, err := s.load(id)
	if err != nil {
		return nil, err
	}
	data, callErr := s.call(ctx, agent, http.MethodGet, "/api/agent/status", nil)
	s.recordStatus(agent, callErr)
	return data, callErr
}

func (s *Service) Status(ctx context.Context, id uint) (json.RawMessage, error) {
	return s.Check(ctx, id)
}

func (s *Service) runWrapped(ctx context.Context, agent *model.FleetAgent, kind, target string, fn func() (json.RawMessage, error)) (json.RawMessage, error) {
	var result json.RawMessage
	exec := func() error {
		if s.jobs == nil {
			var err error
			result, err = fn()
			return err
		}
		_, err := s.jobs.RunSync(kind, agent.Name, target, func(update func(int, string)) (interface{}, error) {
			update(10, "转发至 Agent")
			data, err := fn()
			if err != nil {
				return nil, err
			}
			result = data
			update(100, "完成")
			return nil, nil
		})
		return err
	}
	leaseKey := fmt.Sprintf("fleet:%d", agent.ID)
	if s.leases != nil {
		if err := s.leases.WithLease(leaseKey, "fleet-service", exec); err != nil {
			return nil, err
		}
	} else if err := exec(); err != nil {
		return nil, err
	}
	return result, nil
}

func (s *Service) GameAction(ctx context.Context, id uint, action, levelName, operator string) (json.RawMessage, error) {
	switch action {
	case "start", "stop", "restart", "startAll", "stopAll":
	default:
		return nil, errors.New("不支持的 Agent 游戏操作: " + action)
	}
	levelName = strings.TrimSpace(levelName)
	if action != "startAll" && action != "stopAll" && !validate.SafeName(levelName) {
		return nil, errors.New("无效的 levelName")
	}
	agent, err := s.load(id)
	if err != nil {
		return nil, err
	}
	target := levelName
	if target == "" {
		target = "all"
	}
	return s.runWrapped(ctx, agent, "fleet.game."+action, target, func() (json.RawMessage, error) {
		return s.call(ctx, agent, http.MethodPost, "/api/agent/game/"+action, map[string]string{"levelName": levelName})
	})
}

func (s *Service) Console(ctx context.Context, id uint, levelName, command, operator string) (json.RawMessage, error) {
	levelName = strings.TrimSpace(levelName)
	if !validate.SafeName(levelName) {
		return nil, errors.New("无效的 levelName")
	}
	if strings.TrimSpace(command) == "" || len(command) > 10000 {
		return nil, errors.New("command 不能为空且不能超过 10000 字节")
	}
	agent, err := s.load(id)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(operator) == "" {
		operator = "remote"
	}
	data, callErr := s.runWrapped(ctx, agent, "fleet.console", levelName, func() (json.RawMessage, error) {
		return s.call(ctx, agent, http.MethodPost, "/api/agent/console", map[string]string{
			"levelName": levelName, "command": command, "operator": operator,
		})
	})
	message := ""
	if callErr != nil {
		message = callErr.Error()
	}
	if err := s.db.Create(&model.ConsoleRecord{
		ClusterName: agent.Name,
		LevelName:   levelName,
		Command:     command,
		Operator:    operator,
		Success:     callErr == nil,
		Message:     message,
	}).Error; err != nil {
		log.Println("记录远程控制台审计失败:", err)
	}
	return data, callErr
}

func (s *Service) ListBackups(ctx context.Context, id uint) (json.RawMessage, error) {
	agent, err := s.load(id)
	if err != nil {
		return nil, err
	}
	return s.call(ctx, agent, http.MethodGet, "/api/agent/backups", nil)
}

func validateRemoteBackupName(name string) error {
	name = strings.TrimSpace(name)
	if len(name) > 255 || strings.ContainsAny(name, `/\:`+"\x00\r\n") || strings.Contains(name, "..") {
		return errors.New("非法备份文件名")
	}
	return nil
}

func (s *Service) CreateBackup(ctx context.Context, id uint, backupName string) (json.RawMessage, error) {
	if strings.TrimSpace(backupName) != "" {
		if err := validateRemoteBackupName(backupName); err != nil {
			return nil, err
		}
	}
	agent, err := s.load(id)
	if err != nil {
		return nil, err
	}
	return s.runWrapped(ctx, agent, "fleet.backup.create", backupName, func() (json.RawMessage, error) {
		return s.call(ctx, agent, http.MethodPost, "/api/agent/backups", map[string]string{"backupName": backupName})
	})
}

func (s *Service) RestoreBackup(ctx context.Context, id uint, backupName string) (json.RawMessage, error) {
	if !validate.BackupZipName(strings.TrimSpace(backupName)) {
		return nil, errors.New("只允许恢复 .zip 备份文件")
	}
	agent, err := s.load(id)
	if err != nil {
		return nil, err
	}
	return s.runWrapped(ctx, agent, "fleet.backup.restore", backupName, func() (json.RawMessage, error) {
		return s.call(ctx, agent, http.MethodPost, "/api/agent/backups/restore", map[string]string{"backupName": backupName})
	})
}
