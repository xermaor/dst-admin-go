package collect

import (
	"bufio"
	"bytes"
	"context"
	"dst-admin-go/internal/model"
	"dst-admin-go/internal/pkg/utils/fileUtils"
	"io"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"gorm.io/gorm"
)

const (
	defaultPollInterval    = 200 * time.Millisecond
	defaultRefreshInterval = 500 * time.Millisecond
)

var (
	spawnRequestRe = regexp.MustCompile(`^\[([^\]]+)\]:\s*(.*?):\s*(\w+)\s*from\s*(.+)$`)
	sayRe          = regexp.MustCompile(`\[(.*?)\]: (\[.*?\]) \((.*?)\) (.*?): (.*)`)
	announcementRe = regexp.MustCompile(`^\[([^\]]+)\]:\s*(\[[^\]]+\])\s*(.+)$`)
	declareRe      = regexp.MustCompile(`\[(.*?)\]: (\[Announcement\]) (.*)`)
	logTimeRe      = regexp.MustCompile(`^\[([^\]]+)\]`)
)

// WorldLogTarget identifies one world's log directory to watch.
type WorldLogTarget struct {
	WorldUUID string
	Name      string
	DirPath   string
	IsMaster  bool
}

// Event is a structured monitor event emitted by the log collector.
type Event struct {
	Type      string
	Time      string
	WorldUUID string
	Name      string
	KuID      string
	Role      string
	Detail    string
}

// MonitorPublisher receives structured collector events.
type MonitorPublisher interface {
	PublishCollectEvent(Event)
}

// Collect tails DST server/chat logs for one cluster and persists player events.
// It is safe to Start/Stop/ReCollect concurrently and has no global state.
type Collect struct {
	db          *gorm.DB
	mu          sync.Mutex
	parent      context.Context
	cancel      context.CancelFunc
	wg          sync.WaitGroup
	running     bool
	baseLogPath string
	clusterName string

	worldProvider    func() []WorldLogTarget
	eventPublisher   func(Event)
	pollInterval     time.Duration
	refreshInterval  time.Duration
	initialBaselines map[string]fileBaseline
}

type fileBaseline struct {
	info os.FileInfo
	size int64
}

type watchKind int

const (
	watchServe watchKind = iota
	watchChat
)

type watchSpec struct {
	key         string
	kind        watchKind
	worldUUID   string
	worldName   string
	clusterName string
	dirPath     string
	filePath    string
	isMaster    bool
}

type serveLogState struct {
	which        int
	isNewConnect bool
	incoming     []string

	initialized bool
	fileInfo    os.FileInfo
	tail        []byte
}

const logTailWindow = 64

func readTailBefore(f *os.File, offset int64) []byte {
	n := int64(logTailWindow)
	if offset < n {
		n = offset
	}
	if n <= 0 {
		return nil
	}
	buf := make([]byte, n)
	read, err := f.ReadAt(buf, offset-n)
	if read == 0 || (err != nil && err != io.EOF) {
		return nil
	}
	return buf[:read]
}

func appendTail(tail, chunk []byte) []byte {
	if len(chunk) >= logTailWindow {
		return append([]byte(nil), chunk[len(chunk)-logTailWindow:]...)
	}
	combined := make([]byte, 0, len(tail)+len(chunk))
	combined = append(combined, tail...)
	combined = append(combined, chunk...)
	if len(combined) > logTailWindow {
		combined = combined[len(combined)-logTailWindow:]
	}
	return combined
}

func NewCollect(db *gorm.DB, baseLogPath, clusterName string) *Collect {
	return &Collect{
		db:          db,
		baseLogPath: baseLogPath,
		clusterName: clusterName,
	}
}

// SetWorldProvider configures dynamic discovery of worlds to watch. The
// provider is called periodically while tailing and may return a new list as
// worlds are added or removed.
func (c *Collect) SetWorldProvider(fn func() []WorldLogTarget) {
	c.mu.Lock()
	c.worldProvider = fn
	c.mu.Unlock()
}

// SetWorlds configures a fixed list of worlds to watch.
func (c *Collect) SetWorlds(worlds []WorldLogTarget) {
	targets := append([]WorldLogTarget(nil), worlds...)
	c.SetWorldProvider(func() []WorldLogTarget {
		return append([]WorldLogTarget(nil), targets...)
	})
}

// SetEventPublisher configures the callback for structured parsed events.
func (c *Collect) SetEventPublisher(fn func(Event)) {
	c.mu.Lock()
	c.eventPublisher = fn
	c.mu.Unlock()
}

// SetMonitor attaches a MonitorPublisher such as monitor.Service.
func (c *Collect) SetMonitor(p MonitorPublisher) {
	if p == nil {
		c.SetEventPublisher(nil)
		return
	}
	c.SetEventPublisher(p.PublishCollectEvent)
}

func (c *Collect) publish(ev Event) {
	c.mu.Lock()
	fn := c.eventPublisher
	c.mu.Unlock()
	if fn != nil {
		fn(ev)
	}
}

func (c *Collect) currentCluster() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.clusterName
}

func (c *Collect) currentBase() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.baseLogPath
}

func fileExists(path string) bool {
	st, err := os.Stat(path)
	return err == nil && !st.IsDir()
}

func discoverWorldTargets(base string) []WorldLogTarget {
	if strings.TrimSpace(base) == "" {
		return nil
	}
	entries, err := os.ReadDir(base)
	if err != nil {
		return nil
	}
	var out []WorldLogTarget
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		dir := filepath.Join(base, entry.Name())
		if !fileExists(filepath.Join(dir, "server_log.txt")) && !fileExists(filepath.Join(dir, "server_chat_log.txt")) {
			continue
		}
		out = append(out, WorldLogTarget{
			WorldUUID: entry.Name(),
			Name:      entry.Name(),
			DirPath:   dir,
			IsMaster:  entry.Name() == "Master",
		})
	}
	return out
}

func (c *Collect) worldTargets() []WorldLogTarget {
	c.mu.Lock()
	provider := c.worldProvider
	base := c.baseLogPath
	c.mu.Unlock()

	var raw []WorldLogTarget
	if provider != nil {
		raw = provider()
	}
	out := make([]WorldLogTarget, 0, len(raw))
	seen := make(map[string]bool, len(raw))
	for _, t := range raw {
		dir := strings.TrimSpace(t.DirPath)
		uuid := strings.TrimSpace(t.WorldUUID)
		name := strings.TrimSpace(t.Name)
		if dir == "" {
			if base == "" {
				continue
			}
			folder := uuid
			if folder == "" {
				folder = name
			}
			if folder == "" {
				continue
			}
			dir = filepath.Join(base, folder)
		}
		if uuid == "" {
			uuid = name
		}
		if uuid == "" {
			uuid = filepath.Base(filepath.Clean(dir))
		}
		if name == "" {
			name = uuid
		}
		if seen[uuid] {
			continue
		}
		seen[uuid] = true
		out = append(out, WorldLogTarget{
			WorldUUID: uuid,
			Name:      name,
			DirPath:   dir,
			IsMaster:  t.IsMaster || uuid == "Master",
		})
	}
	if len(out) == 0 {
		out = discoverWorldTargets(base)
	}
	if len(out) == 0 {
		out = []WorldLogTarget{{
			WorldUUID: "Master",
			Name:      "Master",
			DirPath:   filepath.Join(base, "Master"),
			IsMaster:  true,
		}}
	}
	return out
}

func (c *Collect) watchSpecs() []watchSpec {
	cluster := c.currentCluster()
	targets := c.worldTargets()
	specs := make([]watchSpec, 0, len(targets)*2)
	for _, t := range targets {
		servePath := filepath.Join(t.DirPath, "server_log.txt")
		chatPath := filepath.Join(t.DirPath, "server_chat_log.txt")
		specs = append(specs,
			watchSpec{
				key:         "serve|" + t.WorldUUID + "|" + servePath,
				kind:        watchServe,
				worldUUID:   t.WorldUUID,
				worldName:   t.Name,
				clusterName: cluster,
				dirPath:     t.DirPath,
				filePath:    servePath,
				isMaster:    t.IsMaster,
			},
			watchSpec{
				key:         "chat|" + t.WorldUUID + "|" + chatPath,
				kind:        watchChat,
				worldUUID:   t.WorldUUID,
				worldName:   t.Name,
				clusterName: cluster,
				dirPath:     t.DirPath,
				filePath:    chatPath,
				isMaster:    t.IsMaster,
			},
		)
	}
	return specs
}

func (c *Collect) logTargets() (serveLogs, chatLogs []string) {
	for _, t := range c.worldTargets() {
		serveLogs = append(serveLogs, filepath.Join(t.DirPath, "server_log.txt"))
		chatLogs = append(chatLogs, filepath.Join(t.DirPath, "server_chat_log.txt"))
	}
	return serveLogs, chatLogs
}

// Start begins log tailing under parent's lifetime. Calling Start while already
// running is a no-op.
func (c *Collect) Start(parent context.Context) {
	if parent == nil {
		parent = context.Background()
	}
	c.mu.Lock()
	if c.running {
		c.mu.Unlock()
		return
	}
	ctx, cancel := context.WithCancel(parent)
	c.parent = parent
	c.cancel = cancel
	c.running = true
	c.mu.Unlock()

	// Snapshot existing file positions before returning so lines appended right
	// after Start are collected while historical content is skipped.
	baselines := c.captureBaselines()
	c.mu.Lock()
	c.initialBaselines = baselines
	c.mu.Unlock()

	c.wg.Add(1)
	go c.run(ctx)
}

func (c *Collect) captureBaselines() map[string]fileBaseline {
	specs := c.watchSpecs()
	out := make(map[string]fileBaseline, len(specs))
	for _, spec := range specs {
		st, err := os.Stat(spec.filePath)
		if err == nil && !st.IsDir() {
			out[spec.key] = fileBaseline{info: st, size: st.Size()}
		} else {
			out[spec.key] = fileBaseline{}
		}
	}
	return out
}

func (c *Collect) run(ctx context.Context) {
	defer c.wg.Done()

	var wg sync.WaitGroup
	active := make(map[string]context.CancelFunc)
	defer func() {
		for _, cancel := range active {
			cancel()
		}
		wg.Wait()
	}()

	c.mu.Lock()
	refreshInterval := c.refreshInterval
	c.mu.Unlock()
	if refreshInterval <= 0 {
		refreshInterval = defaultRefreshInterval
	}

	refresh := func() {
		specs := c.watchSpecs()
		desired := make(map[string]watchSpec, len(specs))
		for _, spec := range specs {
			desired[spec.key] = spec
		}
		for key, cancel := range active {
			if _, ok := desired[key]; !ok {
				cancel()
				delete(active, key)
			}
		}
		for key, spec := range desired {
			if _, ok := active[key]; ok {
				continue
			}
			wctx, wcancel := context.WithCancel(ctx)
			active[key] = wcancel
			watch := spec
			c.mu.Lock()
			baseline, hasBaseline := c.initialBaselines[key]
			if hasBaseline {
				delete(c.initialBaselines, key)
			}
			c.mu.Unlock()
			wg.Add(1)
			go func() {
				defer wg.Done()
				if hasBaseline {
					c.tailWatchWithBaseline(wctx, watch, &baseline)
					return
				}
				c.tailWatch(wctx, watch)
			}()
		}
	}

	refresh()
	ticker := time.NewTicker(refreshInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			refresh()
		}
	}
}

// IsRunning reports whether log tailing is active.
func (c *Collect) IsRunning() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.running
}

// Stop cancels active tailers and waits for them to exit. It is idempotent.
func (c *Collect) Stop() {
	c.mu.Lock()
	cancel := c.cancel
	c.cancel = nil
	c.running = false
	c.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	c.wg.Wait()
}

// ReCollect switches the collector to a new archive path/cluster and restarts
// tailing if it was previously started.
func (c *Collect) ReCollect(baseLogPath, clusterName string) {
	c.mu.Lock()
	wasRunning := c.running
	parent := c.parent
	c.mu.Unlock()

	c.Stop()

	c.mu.Lock()
	c.baseLogPath = baseLogPath
	c.clusterName = clusterName
	c.mu.Unlock()

	if wasRunning {
		c.Start(parent)
	}
}

func (c *Collect) pollIntervalValue() time.Duration {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.pollInterval > 0 {
		return c.pollInterval
	}
	return defaultPollInterval
}

func (c *Collect) tailWatch(ctx context.Context, spec watchSpec) {
	c.tailWatchWithBaseline(ctx, spec, nil)
}

func (c *Collect) tailWatchWithBaseline(ctx context.Context, spec watchSpec, baseline *fileBaseline) {
	log.Println("开始采集 path:", spec.filePath)
	ticker := time.NewTicker(c.pollIntervalValue())
	defer ticker.Stop()

	var (
		offset  int64
		pending []byte
		state   serveLogState
	)
	// Existing files are tailed from EOF; files that appear later are read from
	// the beginning. Initial watchers use the baseline captured at Start so
	// lines written immediately after Start are not skipped.
	state.initialized = true
	if baseline != nil {
		if baseline.info != nil {
			state.fileInfo = baseline.info
			offset = baseline.size
		}
	} else if st, err := os.Stat(spec.filePath); err == nil && !st.IsDir() {
		state.fileInfo = st
		offset = st.Size()
	}
	for {
		c.pollLogFile(&offset, &pending, spec, &state)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (c *Collect) pollLogFile(offset *int64, pending *[]byte, spec watchSpec, state *serveLogState) {
	f, err := fileUtils.OpenSharedRead(spec.filePath)
	if err != nil {
		if os.IsNotExist(err) {
			state.initialized = true
			state.fileInfo = nil
			state.tail = nil
			*offset = 0
			*pending = nil
		}
		return
	}
	defer f.Close()

	st, err := f.Stat()
	if err != nil || st.IsDir() {
		return
	}
	size := st.Size()
	if !state.initialized {
		state.initialized = true
		state.fileInfo = st
		state.tail = readTailBefore(f, size)
		*offset = size
		*pending = nil
		return
	}
	if state.fileInfo == nil || !os.SameFile(state.fileInfo, st) {
		// The file appeared after being absent or was rotated/replaced. Read the
		// new file from its beginning.
		state.fileInfo = st
		state.tail = nil
		*offset = 0
		*pending = nil
	} else {
		state.fileInfo = st
		if size < *offset {
			// Same file was truncated in place.
			state.tail = nil
			*offset = 0
			*pending = nil
		}
	}
	if size == 0 {
		return
	}
	if *offset > 0 {
		if len(state.tail) == 0 {
			state.tail = readTailBefore(f, *offset)
		}
		if len(state.tail) > 0 {
			n := int64(len(state.tail))
			if n > *offset {
				state.tail = nil
				*offset = 0
				*pending = nil
			} else {
				buf := make([]byte, n)
				read, readErr := f.ReadAt(buf, *offset-n)
				if read != len(buf) || (readErr != nil && readErr != io.EOF) || !bytes.Equal(buf, state.tail) {
					// Content before the previous offset changed: the file was
					// rewritten/truncated between polls.
					state.tail = nil
					*offset = 0
					*pending = nil
				}
			}
		}
	}
	if size <= *offset {
		if *offset == size && *offset > 0 && len(state.tail) == 0 {
			state.tail = readTailBefore(f, *offset)
		}
		return
	}
	if _, err := f.Seek(*offset, io.SeekStart); err != nil {
		state.tail = nil
		*offset = 0
		*pending = nil
		return
	}
	reader := bufio.NewReaderSize(f, 64*1024)
	for {
		chunk, readErr := reader.ReadString('\n')
		if len(chunk) > 0 {
			*offset += int64(len(chunk))
			state.tail = appendTail(state.tail, []byte(chunk))
			if strings.HasSuffix(chunk, "\n") {
				line := chunk
				if len(*pending) > 0 {
					line = string(*pending) + chunk
					*pending = nil
				}
				line = strings.TrimSuffix(line, "\n")
				line = strings.TrimSuffix(line, "\r")
				c.handleLine(spec, state, line)
			} else {
				*pending = append(*pending, chunk...)
			}
		}
		if readErr != nil {
			break
		}
	}
}

func (c *Collect) handleLine(spec watchSpec, state *serveLogState, text string) {
	if spec.kind == watchChat {
		c.parseChatLog(text, spec.clusterName, spec.worldUUID)
		return
	}
	if strings.Contains(text, "Spawn request") {
		c.parseSpawnRequestLog(text, spec.clusterName, spec.worldUUID)
	} else if strings.Contains(text, "# Generating") {
		c.parseRegenerateLog(text, spec.clusterName, spec.worldUUID)
	} else if strings.Contains(text, "New incoming connection") {
		state.isNewConnect = true
	}
	if state.isNewConnect {
		state.incoming = append(state.incoming, text)
		state.which++
		if state.which > 10 {
			state.isNewConnect = false
			state.which = 0
			c.parseNewIncomingLog(state.incoming, spec.clusterName, spec.worldUUID)
			state.incoming = nil
		}
	}
}

func extractLogTime(text string) string {
	if m := logTimeRe.FindStringSubmatch(text); len(m) == 2 {
		return m[1]
	}
	return time.Now().UTC().Format(time.RFC3339)
}

func (c *Collect) parseSpawnRequestLog(text, clusterName, worldUUID string) {
	defer func() {
		if r := recover(); r != nil {
			log.Printf("玩家角色日志解析异常: %v", r)
		}
	}()
	matches := spawnRequestRe.FindStringSubmatch(text)
	if len(matches) != 5 {
		log.Printf("Spawn request 日志格式不匹配: %s", text)
		return
	}
	spawn := model.Spawn{Name: strings.TrimSpace(matches[4]), Role: matches[3], Time: matches[1], ClusterName: clusterName}
	if c.db != nil {
		if err := c.db.Create(&spawn).Error; err != nil {
			log.Printf("插入玩家 Spawn 日志失败: %v", err)
		}
	}
	c.publish(Event{
		Type:      "spawn",
		Time:      matches[1],
		WorldUUID: worldUUID,
		Name:      spawn.Name,
		Role:      spawn.Role,
		Detail:    text,
	})
}

func (c *Collect) parseRegenerateLog(text, clusterName, worldUUID string) {
	if c.db != nil {
		if err := c.db.Create(&model.Regenerate{ClusterName: clusterName}).Error; err != nil {
			log.Println("插入重生成日志失败:", err)
		}
	}
	c.publish(Event{
		Type:      "regenerate",
		Time:      extractLogTime(text),
		WorldUUID: worldUUID,
		Detail:    text,
	})
}

func (c *Collect) parseNewIncomingLog(lines []string, clusterName, worldUUID string) {
	defer func() {
		if err := recover(); err != nil {
			log.Println("new incoming 日志解析异常:", err)
		}
	}()
	connect := model.Connect{ClusterName: clusterName}
	for i, line := range lines {
		if i == 1 {
			str := strings.Split(line, " ")
			if len(str) < 5 {
				connect.Ip = ""
			} else if strings.Contains(line, "[LAN]") && len(str) > 5 {
				connect.Ip = str[5]
			} else {
				connect.Ip = str[4]
			}
		}
		if i == 3 {
			str := strings.Split(line, " ")
			if len(str) > 4 {
				ku := strings.Trim(str[3], "\"")
				connect.Name = str[4]
				connect.KuId = ku
			}
		}
		if i == 4 {
			str := strings.Split(line, " ")
			if len(str) > 4 {
				connect.SteamId = strings.Trim(str[4], "\"")
			}
		}
		if strings.Contains(line, "Resuming user:") || strings.Contains(line, "Serializing user:") {
			str := strings.Split(line, " ")
			if len(str) >= 4 {
				connect.SessionFile = strings.Replace(str[3], "session/", "", -1)
			}
		}
	}
	if c.db != nil {
		if err := c.db.Create(&connect).Error; err != nil {
			log.Println("插入连接日志失败:", err)
		}
	}
	c.publish(Event{
		Type:      "connect",
		Time:      time.Now().UTC().Format(time.RFC3339),
		WorldUUID: worldUUID,
		Name:      connect.Name,
		KuID:      connect.KuId,
		Detail:    connect.Ip,
	})
}

func (c *Collect) parseChatLog(text, clusterName, worldUUID string) {
	defer func() {
		if err := recover(); err != nil {
			log.Println("玩家行为日志解析异常:", err)
		}
	}()
	switch {
	case strings.Contains(text, "[Join Announcement]"):
		c.parseJoin(text, clusterName, worldUUID, "join")
	case strings.Contains(text, "[Leave Announcement]"):
		c.parseJoin(text, clusterName, worldUUID, "leave")
	case strings.Contains(text, "[Death Announcement]"):
		c.parseDeath(text, clusterName, worldUUID, "death")
	case strings.Contains(text, "[Resurrect Announcement]"):
		c.parseDeath(text, clusterName, worldUUID, "respawn")
	case strings.Contains(text, "[Say]"):
		c.parseSay(text, clusterName, worldUUID)
	case strings.Contains(text, "[Announcement]"):
		c.parseAnnouncement(text, clusterName, worldUUID)
	}
}

func (c *Collect) parseSay(text, clusterName, worldUUID string) {
	matches := sayRe.FindStringSubmatch(text)
	if len(matches) != 6 {
		return
	}
	t, action, kuId, name, actionDesc := matches[1], matches[2], matches[3], matches[4], matches[5]
	spawn := c.getSpawnRole(name, clusterName)
	connect := c.getConnectInfo(name, clusterName)
	playerLog := model.PlayerLog{
		Name: name, Role: spawn.Role, Action: action, ActionDesc: actionDesc, Time: t,
		Ip: connect.Ip, KuId: kuId, SteamId: connect.SteamId, ClusterName: clusterName,
	}
	if c.db != nil {
		if err := c.db.Create(&playerLog).Error; err != nil {
			log.Println("插入玩家日志失败:", err)
		}
	}
	c.publish(Event{
		Type:      "chat",
		Time:      t,
		WorldUUID: worldUUID,
		Name:      name,
		KuID:      kuId,
		Role:      spawn.Role,
		Detail:    actionDesc,
	})
}

func (c *Collect) parseDeath(text, clusterName, worldUUID, eventType string) {
	matches := announcementRe.FindStringSubmatch(text)
	if len(matches) != 4 {
		return
	}
	t := matches[1]
	action := strings.ReplaceAll(matches[2], " ", "")
	rest := strings.TrimSpace(matches[3])

	var name, actionDesc string
	announcementWords := []string{
		"死于：", "died from", "was killed by", "starved", "suicide",
		"复活自：", "resurrected from", "revived by",
	}
	splitIndex := -1
	for _, word := range announcementWords {
		if idx := strings.Index(rest, word); idx > -1 && (splitIndex == -1 || idx < splitIndex) {
			splitIndex = idx
		}
	}
	if splitIndex != -1 {
		name = strings.TrimSpace(rest[:splitIndex])
		actionDesc = strings.TrimSpace(rest[splitIndex:])
	} else {
		name = rest
	}
	spawn := c.getSpawnRole(name, clusterName)
	connect := c.getConnectInfo(name, clusterName)
	playerLog := model.PlayerLog{
		Name: name, Role: spawn.Role, Action: action, ActionDesc: actionDesc, Time: t,
		Ip: connect.Ip, KuId: connect.KuId, SteamId: connect.SteamId, ClusterName: clusterName,
	}
	if c.db != nil {
		if err := c.db.Create(&playerLog).Error; err != nil {
			log.Println("插入玩家日志失败:", err)
		}
	}
	c.publish(Event{
		Type:      eventType,
		Time:      t,
		WorldUUID: worldUUID,
		Name:      name,
		KuID:      connect.KuId,
		Role:      spawn.Role,
		Detail:    actionDesc,
	})
}

func (c *Collect) parseJoin(text, clusterName, worldUUID, eventType string) {
	matches := announcementRe.FindStringSubmatch(text)
	if len(matches) != 4 {
		return
	}
	t, action, name := matches[1], strings.ReplaceAll(matches[2], " ", ""), strings.TrimSpace(matches[3])
	spawn := c.getSpawnRole(name, clusterName)
	connect := c.getConnectInfo(name, clusterName)
	playerLog := model.PlayerLog{
		Name: name, Role: spawn.Role, Action: action, Time: t,
		Ip: connect.Ip, KuId: connect.KuId, SteamId: connect.SteamId, ClusterName: clusterName,
	}
	if c.db != nil {
		if err := c.db.Create(&playerLog).Error; err != nil {
			log.Println("插入玩家日志失败:", err)
		}
	}
	c.publish(Event{
		Type:      eventType,
		Time:      t,
		WorldUUID: worldUUID,
		Name:      name,
		KuID:      connect.KuId,
		Role:      spawn.Role,
		Detail:    action,
	})
}

func (c *Collect) parseAnnouncement(text, clusterName, worldUUID string) {
	matches := declareRe.FindStringSubmatch(text)
	if len(matches) != 4 {
		return
	}
	playerLog := model.PlayerLog{
		Name: "-", Role: "-", Action: matches[2], ActionDesc: matches[3], Time: matches[1],
		Ip: "-", KuId: "-", SteamId: "-", ClusterName: clusterName,
	}
	if c.db != nil {
		if err := c.db.Create(&playerLog).Error; err != nil {
			log.Println("插入玩家日志失败:", err)
		}
	}
	c.publish(Event{
		Type:      "announce",
		Time:      matches[1],
		WorldUUID: worldUUID,
		Detail:    matches[3],
	})
}

func (c *Collect) getSpawnRole(name, clusterName string) *model.Spawn {
	spawn := new(model.Spawn)
	if c.db == nil {
		return spawn
	}
	if err := c.db.Where("name = ? and cluster_name = ?", name, clusterName).Last(spawn).Error; err != nil {
		// no prior spawn record is normal for new players
		return spawn
	}
	return spawn
}

func (c *Collect) getConnectInfo(name, clusterName string) *model.Connect {
	connect := new(model.Connect)
	if c.db == nil {
		return connect
	}
	if err := c.db.Where("name = ? and cluster_name = ?", name, clusterName).Last(connect).Error; err != nil {
		return connect
	}
	return connect
}
