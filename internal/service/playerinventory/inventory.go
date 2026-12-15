package playerinventory

import (
	"bytes"
	"compress/flate"
	"dst-admin-go/internal/pkg/utils/luaUtils"
	"dst-admin-go/internal/pkg/validate"
	"dst-admin-go/internal/service/archive"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

const (
	maxInputSize   = int64(4 << 20)
	maxDecodedSize = int64(8 << 20)
	maxDepth       = 6
	maxItems       = 512
)

var (
	sessionPattern  = regexp.MustCompile(`^[A-Fa-f0-9]{16}$`)
	snapshotPattern = regexp.MustCompile(`^[0-9]{10}$`)
)

type Item struct {
	Slot     string                 `json:"slot"`
	Prefab   string                 `json:"prefab"`
	Name     string                 `json:"name,omitempty"`
	Count    float64                `json:"count,omitempty"`
	Metrics  map[string]interface{} `json:"metrics,omitempty"`
	Contents []Item                 `json:"contents,omitempty"`
}

type Result struct {
	PlayerID   string    `json:"playerId"`
	LevelName  string    `json:"levelName"`
	SessionID  string    `json:"sessionId"`
	FileName   string    `json:"fileName"`
	CapturedAt time.Time `json:"capturedAt"`
	Character  string    `json:"character,omitempty"`
	Equipment  []Item    `json:"equipment"`
	Inventory  []Item    `json:"inventory"`
	ActiveItem *Item     `json:"activeItem,omitempty"`
	Warnings   []string  `json:"warnings"`
	Partial    bool      `json:"partial"`
	Source     string    `json:"source"`
}

type Service struct {
	archive *archive.PathResolver
}

func NewService(resolver *archive.PathResolver) *Service {
	return &Service{archive: resolver}
}

func decodeSnapshot(data []byte) ([]byte, error) {
	if int64(len(data)) > maxInputSize {
		return nil, errors.New("玩家快照超过大小限制")
	}
	if len(data) > 0 && data[0] == 3 {
		return decodeV3(data)
	}
	trimmed := bytes.TrimSpace(bytes.TrimRight(data, "\x00"))
	if bytes.HasPrefix(trimmed, []byte("KLEI0001")) {
		if len(trimmed) < 12 {
			return nil, errors.New("存档格式无效")
		}
		compact := strings.Map(func(r rune) rune {
			if r == '\n' || r == '\r' || r == '\t' || r == ' ' {
				return -1
			}
			return r
		}, string(trimmed[11:]))
		payload, err := base64.StdEncoding.DecodeString(compact)
		if err != nil || len(payload) <= 16 {
			return nil, errors.New("存档格式无效")
		}
		reader := flate.NewReader(bytes.NewReader(payload[16:]))
		defer reader.Close()
		decoded, err := io.ReadAll(io.LimitReader(reader, maxDecodedSize+1))
		if err != nil {
			return nil, errors.New("存档解压失败")
		}
		if int64(len(decoded)) > maxDecodedSize {
			return nil, errors.New("存档解压后过大")
		}
		trimmed = bytes.TrimSpace(bytes.TrimRight(decoded, "\x00"))
	}
	if len(trimmed) > 0 && trimmed[0] == 3 {
		return decodeV3(trimmed)
	}
	return trimmed, nil
}

// decodeV3 extracts the bit-packed Lua string from a version-3 player snapshot.
func decodeV3(data []byte) ([]byte, error) {
	if len(data) < 4 || data[0] != 3 {
		return nil, errors.New("不支持的存档格式")
	}
	width := 2
	if data[1]&0x80 != 0 {
		width = 4
	}
	if len(data) < width+2 {
		return nil, errors.New("存档格式无效")
	}
	var length uint32
	for i := 0; i < width-1; i++ {
		value := uint32(data[1+i]&0x7f)<<1 | uint32(data[2+i]>>7)
		length |= value << (8 * i)
	}
	length |= uint32(data[width]&0x7f) << (8 * (width - 1))
	if length > uint32(maxDecodedSize) {
		return nil, errors.New("存档内容过大")
	}
	start := width + 1
	end := uint64(start) + uint64(length)
	if end >= uint64(len(data)) || data[end] > 1 {
		return nil, errors.New("存档格式无效")
	}
	return data[start:int(end)], nil
}

func latestSession(levelPath, requested string) (string, error) {
	sessionsRoot := filepath.Join(levelPath, "save", "session")
	if requested != "" {
		if !sessionPattern.MatchString(requested) {
			return "", errors.New("无效的 session ID")
		}
		if info, err := os.Stat(filepath.Join(sessionsRoot, requested)); err != nil || !info.IsDir() {
			return "", errors.New("指定的 session 不存在")
		}
		return requested, nil
	}
	entries, err := os.ReadDir(sessionsRoot)
	if err != nil {
		if os.IsNotExist(err) {
			return "", errors.New("没有可用的存档 session")
		}
		return "", err
	}
	type candidate struct {
		name string
		mod  time.Time
	}
	var candidates []candidate
	for _, entry := range entries {
		if !entry.IsDir() || !sessionPattern.MatchString(entry.Name()) {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			continue
		}
		candidates = append(candidates, candidate{name: entry.Name(), mod: info.ModTime()})
	}
	if len(candidates) == 0 {
		return "", errors.New("没有可用的存档 session")
	}
	sort.Slice(candidates, func(i, j int) bool { return candidates[i].mod.After(candidates[j].mod) })
	return candidates[0].name, nil
}

func latestPlayerFile(sessionPath, kuId string) (string, os.FileInfo, error) {
	for _, dirName := range []string{kuId + "_", kuId} {
		dir := filepath.Join(sessionPath, dirName)
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		var latestName string
		var latestInfo os.FileInfo
		for _, entry := range entries {
			if entry.IsDir() || !snapshotPattern.MatchString(entry.Name()) {
				continue
			}
			info, err := entry.Info()
			if err != nil {
				continue
			}
			if latestInfo == nil || info.ModTime().After(latestInfo.ModTime()) {
				latestInfo = info
				latestName = entry.Name()
			}
		}
		if latestInfo != nil {
			return filepath.Join(dir, latestName), latestInfo, nil
		}
	}
	return "", nil, errors.New("未找到玩家存档快照")
}

func mapOf(v interface{}) map[string]interface{} {
	if m, ok := v.(map[string]interface{}); ok {
		return m
	}
	return nil
}

func valueString(v interface{}) string {
	if s, ok := v.(string); ok {
		return s
	}
	return ""
}

func valueFloat(v interface{}) (float64, bool) {
	if f, ok := v.(float64); ok {
		return f, true
	}
	return 0, false
}

type parser struct {
	nodes   int
	partial bool
	warns   []string
}

func (p *parser) warn(msg string) {
	p.partial = true
	for _, existing := range p.warns {
		if existing == msg {
			return
		}
	}
	p.warns = append(p.warns, msg)
}

func (p *parser) parseSlots(table map[string]interface{}, depth int) []Item {
	items := []Item{}
	if table == nil {
		return items
	}
	if depth > maxDepth {
		p.warn("容器嵌套超过深度限制")
		return items
	}
	keys := make([]string, 0, len(table))
	for k := range table {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		if isDigits(keys[i]) && isDigits(keys[j]) {
			return len(keys[i]) < len(keys[j]) || (len(keys[i]) == len(keys[j]) && keys[i] < keys[j])
		}
		return keys[i] < keys[j]
	})
	for _, key := range keys {
		raw := mapOf(table[key])
		if raw == nil {
			continue
		}
		if item, ok := p.parseItem(raw, key, depth); ok {
			items = append(items, item)
		}
		if p.nodes >= maxItems {
			p.warn("物品数量达到上限")
			break
		}
	}
	return items
}

func isDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

func (p *parser) parseItem(raw map[string]interface{}, slot string, depth int) (Item, bool) {
	if p.nodes >= maxItems || depth > maxDepth {
		p.warn("物品数量或深度达到上限")
		return Item{}, false
	}
	prefab := valueString(raw["prefab"])
	if prefab == "" {
		return Item{}, false
	}
	p.nodes++
	item := Item{Slot: slot, Prefab: prefab, Name: prefab}
	data := mapOf(raw["data"])
	if data != nil {
		if named := mapOf(data["named"]); named != nil {
			if name := valueString(named["name"]); name != "" {
				item.Name = name
			}
		}
		if stack := mapOf(data["stackable"]); stack != nil {
			if count, ok := valueFloat(stack["stack"]); ok {
				item.Count = count
			}
		}
		if item.Count == 0 {
			item.Count = 1
		}
		item.Metrics = map[string]interface{}{}
		for metric, spec := range map[string]struct {
			table string
			key   string
		}{
			"perishable": {"perishable", "time"},
			"fuel":       {"fueled", "fuel"},
			"condition":  {"armor", "condition"},
			"uses":       {"finiteuses", "uses"},
		} {
			if tbl := mapOf(data[spec.table]); tbl != nil {
				if val, ok := valueFloat(tbl[spec.key]); ok {
					item.Metrics[metric] = val
				}
			}
		}
		if len(item.Metrics) == 0 {
			item.Metrics = nil
		}
		if container := mapOf(data["container"]); container != nil {
			contents := p.parseSlots(container, depth+1)
			if len(contents) > 0 {
				item.Contents = contents
			}
		}
	}
	return item, true
}

// ReadSave parses the latest player snapshot for kuId without executing Lua on
// the host: the decoded payload is evaluated in the sandboxed Lua state.
func (s *Service) ReadSave(levelPath, levelName, kuId, requestedSession string) (Result, error) {
	result := Result{
		PlayerID:  kuId,
		LevelName: levelName,
		Equipment: []Item{},
		Inventory: []Item{},
		Warnings:  []string{},
		Source:    "save",
	}
	if !validate.KuID(kuId) {
		return result, errors.New("无效的玩家 KU ID")
	}
	sessionID, err := latestSession(levelPath, requestedSession)
	if err != nil {
		return result, err
	}
	result.SessionID = sessionID
	sessionPath := filepath.Join(levelPath, "save", "session", sessionID)
	filePath, info, err := latestPlayerFile(sessionPath, kuId)
	if err != nil {
		return result, err
	}
	result.FileName = filepath.Base(filePath)
	result.CapturedAt = info.ModTime()
	data, err := os.ReadFile(filePath)
	if err != nil {
		return result, err
	}
	decoded, err := decodeSnapshot(data)
	if err != nil {
		return result, err
	}
	if len(decoded) == 0 {
		return result, errors.New("存档内容为空")
	}
	// LuaTable2Map is sandboxed and bounded; it evaluates only the serialized
	// Lua table payload, never sidecar binary sections.
	root, err := luaUtils.LuaTable2Map(string(decoded))
	if err != nil {
		return result, fmt.Errorf("解析玩家存档失败: %w", err)
	}
	result.Character = valueString(root["prefab"])
	inv := mapOf(mapOf(root["data"])["inventory"])
	if inv == nil {
		return result, errors.New("存档缺少 inventory 结构")
	}
	p := &parser{}
	result.Equipment = p.parseSlots(mapOf(inv["equip"]), 0)
	result.Inventory = p.parseSlots(mapOf(inv["items"]), 0)
	if active := mapOf(inv["activeitem"]); active != nil {
		if item, ok := p.parseItem(active, "active", 0); ok {
			result.ActiveItem = &item
		}
	}
	result.Partial = p.partial
	result.Warnings = p.warns
	return result, nil
}

// ResolveLevelPath returns the world directory for a validated level name.
func (s *Service) ResolveLevelPath(clusterName, levelName string) (string, error) {
	if s.archive == nil {
		return "", errors.New("服务未初始化")
	}
	if !validate.SafeName(clusterName) || !validate.SafeName(levelName) {
		return "", errors.New("无效的集群或世界名称")
	}
	return s.archive.LevelPath(clusterName, levelName), nil
}
