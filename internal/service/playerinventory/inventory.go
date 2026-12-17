package playerinventory

import (
	"bytes"
	"compress/flate"
	"crypto/sha256"
	"dst-admin-go/internal/pkg/utils/luaUtils"
	"dst-admin-go/internal/pkg/validate"
	"dst-admin-go/internal/service/archive"
	"encoding/base64"
	"encoding/hex"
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
	maxOutputBytes = 160 << 10
)

var (
	sessionPattern  = regexp.MustCompile(`^[A-Fa-f0-9]{16}$`)
	snapshotPattern = regexp.MustCompile(`^[0-9]{10}$`)
)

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

// EncodedUserDirectory reproduces the native KU ID directory encoding used by
// newer DST player snapshots.
func EncodedUserDirectory(id string) (string, error) {
	if !validate.KuID(id) || len(id) != 11 {
		return "", errors.New("无效的玩家存档目录")
	}
	const alphabet = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz-_"
	const output = "0123456789ABCDEFGHIJKLMNOPQRSTUV"
	var bits uint64
	for _, c := range id[:2] + id[3:] {
		index := strings.IndexRune(alphabet, c)
		if index < 0 {
			return "", errors.New("无效的玩家存档目录")
		}
		bits = bits<<6 | uint64(index)
	}
	var result [12]byte
	for i := 11; i >= 0; i-- {
		result[i] = output[bits&31]
		bits >>= 5
	}
	return string(result[:]), nil
}

func userDirectoryNames(kuID string) []string {
	names := []string{kuID + "_", kuID}
	if encoded, err := EncodedUserDirectory(kuID); err == nil && encoded != kuID {
		names = append(names, encoded)
	}
	return names
}

func latestSnapshotFile(dir string) (string, os.FileInfo, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return "", nil, nil
		}
		return "", nil, err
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
	return latestName, latestInfo, nil
}

type saveCandidate struct {
	dirName    string
	fileName   string
	info       os.FileInfo
	sourceID   string
	sessionID  string
	modifiedAt time.Time
}

func findSaveCandidates(sessionRoot, levelName, sessionID, kuID string) ([]saveCandidate, error) {
	var out []saveCandidate
	for _, dirName := range userDirectoryNames(kuID) {
		dirPath := filepath.Join(sessionRoot, dirName)
		name, info, err := latestSnapshotFile(dirPath)
		if err != nil {
			return nil, err
		}
		if name == "" || info == nil {
			continue
		}
		sum := sha256.Sum256([]byte(levelName + "/" + sessionID + "/" + dirName))
		out = append(out, saveCandidate{
			dirName: dirName, fileName: name, info: info,
			sourceID: hex.EncodeToString(sum[:]), sessionID: sessionID, modifiedAt: info.ModTime().UTC(),
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].modifiedAt.Equal(out[j].modifiedAt) {
			return out[i].dirName < out[j].dirName
		}
		return out[i].modifiedAt.After(out[j].modifiedAt)
	})
	return out, nil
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

func valueInt(v interface{}) (int, bool) {
	f, ok := valueFloat(v)
	if !ok || f < 0 || f > 4096 || f != float64(int(f)) {
		return 0, false
	}
	return int(f), true
}

type parser struct {
	nodes   int
	bytes   int
	partial bool
	warns   []string
	limits  []string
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

func (p *parser) limit(code string) {
	p.warn(limitCode(code))
	p.partial = true
	for _, existing := range p.limits {
		if existing == code {
			return
		}
	}
	p.limits = append(p.limits, code)
}

func (p *parser) parseSlots(table map[string]interface{}, path string, depth int) []Item {
	items := []Item{}
	if table == nil {
		return items
	}
	if depth > maxDepth {
		p.limit("DEPTH_LIMIT")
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
		if item, ok := p.parseItem(raw, key, path+"/"+key, depth); ok {
			items = append(items, item)
		}
		if p.nodes >= maxItems {
			p.limit("ITEM_LIMIT")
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

func (p *parser) parseItem(raw map[string]interface{}, slot, nodePath string, depth int) (Item, bool) {
	if p.nodes >= maxItems {
		p.limit("ITEM_LIMIT")
		return Item{}, false
	}
	if depth > maxDepth {
		p.limit("DEPTH_LIMIT")
		return Item{}, false
	}
	prefab := valueString(raw["prefab"])
	if prefab == "" {
		return Item{}, false
	}
	p.nodes++
	p.bytes += len(prefab) + len(nodePath) + 64
	if p.bytes > maxOutputBytes {
		p.limit("BYTE_LIMIT")
		return Item{}, false
	}
	item := Item{
		NodeID:       nodePath,
		Slot:         slot,
		Prefab:       prefab,
		Name:         prefab,
		NameSource:   "prefab",
		Count:        new(float64(1)),
		RecordSource: RecordSourceSerialized,
	}
	data := mapOf(raw["data"])
	if data != nil {
		named := mapOf(data["named"])
		if named != nil {
			if name := valueString(named["name"]); name != "" {
				item.Name = name
				item.NameSource = "saved_name"
			}
		}
		if stack := mapOf(data["stackable"]); stack != nil {
			if count, ok := valueFloat(stack["stack"]); ok && count >= 1 {
				item.Count = new(count)
			} else {
				item.Count = nil
				item.Warnings = append(item.Warnings, "INVALID_COUNT")
				p.limit("INVALID_COUNT")
			}
		}
		for _, spec := range []struct {
			name  string
			table string
			key   string
			unit  string
		}{
			{"perishable", "perishable", "time", "seconds"},
			{"fuel", "fueled", "fuel", "fuel"},
			{"condition", "armor", "condition", "condition"},
			{"uses", "finiteuses", "uses", "uses"},
		} {
			tbl := mapOf(data[spec.table])
			if tbl == nil {
				continue
			}
			if val, ok := valueFloat(tbl[spec.key]); ok {
				if item.Metrics == nil {
					item.Metrics = map[string]Metric{}
				}
				item.Metrics[spec.name] = Metric{
					Value: new(val), Unit: spec.unit,
					Availability: AvailabilityValueOnly, Reason: "MAXIMUM_NOT_SAVED",
				}
			}
		}
		if container := mapOf(data["container"]); container != nil {
			item.ContainerKind = "container"
			if count, ok := valueInt(container["maxslots"]); ok {
				item.SlotCount = &count
			} else if count, ok := valueInt(container["numslots"]); ok {
				item.SlotCount = &count
			}
			slots := mapOf(container["items"])
			if slots == nil {
				slots = container
			}
			contents := p.parseSlots(slots, nodePath+"/container", depth+1)
			if len(contents) > 0 {
				item.Contents = append(item.Contents, contents...)
			}
		}
		if bundle := mapOf(data["unwrappable"]); bundle != nil {
			item.ContainerKind = "bundle"
			slots := mapOf(bundle["items"])
			if slots == nil {
				slots = bundle
			}
			contents := p.parseSlots(slots, nodePath+"/bundle", depth+1)
			if len(contents) > 0 {
				item.Contents = append(item.Contents, contents...)
			}
		}
		if holder := mapOf(data["inventoryitemholder"]); holder != nil {
			item.ContainerKind = "holder"
			if held := mapOf(holder["item"]); held != nil {
				if child, ok := p.parseItem(held, "holder", nodePath+"/holder", depth+1); ok {
					item.Contents = append(item.Contents, child)
				}
			}
		}
	}
	return item, true
}

// ReadSave parses the latest player snapshot for kuId without modifying it.
func (s *Service) ReadSave(levelPath, levelName, kuId, requestedSession string) (Result, error) {
	return s.ReadSaveWithOptions(levelPath, levelName, kuId, SaveOptions{SessionID: requestedSession})
}

// ReadSaveWithOptions resolves a saved player snapshot source and parses its
// inventory payload without executing game code.
func (s *Service) ReadSaveWithOptions(levelPath, levelName, kuId string, opts SaveOptions) (Result, error) {
	result := Result{
		PlayerID:      kuId,
		LevelName:     levelName,
		Equipment:     []Item{},
		Inventory:     []Item{},
		Warnings:      []string{},
		LimitsReached: []string{},
		Status:        StatusComplete,
		Coverage:      CoverageStandardComponents,
		Source:        "save",
		TimeSource:    "file_modified",
	}
	if !validate.KuID(kuId) {
		return result, errors.New("无效的玩家 KU ID")
	}
	sessionID, err := latestSession(levelPath, opts.SessionID)
	if err != nil {
		return result, err
	}
	result.SessionID = sessionID
	sessionPath := filepath.Join(levelPath, "save", "session", sessionID)
	candidates, err := findSaveCandidates(sessionPath, levelName, sessionID, kuId)
	if err != nil {
		return result, err
	}
	if len(candidates) == 0 {
		return result, errors.New("未找到玩家存档快照")
	}
	for _, c := range candidates {
		modified := c.modifiedAt
		result.Candidates = append(result.Candidates, Candidate{
			SourceID: c.sourceID, WorldID: levelName, WorldName: levelName,
			SessionID: c.sessionID, FileModifiedAt: &modified,
		})
	}
	var selected *saveCandidate
	if opts.SourceID != "" {
		for i := range candidates {
			if candidates[i].sourceID == opts.SourceID {
				selected = &candidates[i]
				break
			}
		}
		if selected == nil {
			return result, ErrSourceNotFound
		}
	} else if len(candidates) == 1 {
		selected = &candidates[0]
	} else {
		return result, &AmbiguousSourceError{Candidates: result.Candidates}
	}
	filePath := filepath.Join(sessionPath, selected.dirName, selected.fileName)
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
	result.FileName = selected.fileName
	result.SourceID = selected.sourceID
	result.CapturedAt = selected.modifiedAt
	result.FileModifiedAt = &selected.modifiedAt
	result.Character = valueString(root["prefab"])
	inv := mapOf(mapOf(root["data"])["inventory"])
	if inv == nil {
		return result, errors.New("存档缺少 inventory 结构")
	}
	p := &parser{}
	result.Equipment = p.parseSlots(mapOf(inv["equip"]), "equipment", 0)
	result.Inventory = p.parseSlots(mapOf(inv["items"]), "inventory", 0)
	if active := mapOf(inv["activeitem"]); active != nil {
		if item, ok := p.parseItem(active, "active", "active", 0); ok {
			result.ActiveItem = &item
		}
	}
	result.Partial = p.partial
	if p.partial {
		result.Status = StatusPartial
	}
	result.Warnings = p.warns
	if result.Warnings == nil {
		result.Warnings = []string{}
	}
	result.LimitsReached = p.limits
	if result.LimitsReached == nil {
		result.LimitsReached = []string{}
	}
	result.Empty = !result.Partial && len(result.Equipment) == 0 && len(result.Inventory) == 0 && result.ActiveItem == nil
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
