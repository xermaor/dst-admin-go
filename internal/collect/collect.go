package collect

import (
	"context"
	"dst-admin-go/internal/model"
	"log"
	"path/filepath"
	"regexp"
	"strings"
	"sync"

	"github.com/hpcloud/tail"
	"gorm.io/gorm"
)

var (
	spawnRequestRe = regexp.MustCompile(`^\[([^\]]+)\]:\s*(.*?):\s*(\w+)\s*from\s*(.+)$`)
	sayRe          = regexp.MustCompile(`\[(.*?)\]: (\[.*?\]) \((.*?)\) (.*?): (.*)`)
	announcementRe = regexp.MustCompile(`^\[([^\]]+)\]:\s*(\[[^\]]+\])\s*(.+)$`)
	declareRe      = regexp.MustCompile(`\[(.*?)\]: (\[Announcement\]) (.*)`)
)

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
}

func NewCollect(db *gorm.DB, baseLogPath, clusterName string) *Collect {
	return &Collect{
		db:          db,
		baseLogPath: baseLogPath,
		clusterName: clusterName,
	}
}

func (c *Collect) logTargets() (serveLogs, chatLogs []string) {
	c.mu.Lock()
	baseLogPath := c.baseLogPath
	c.mu.Unlock()
	return []string{filepath.Join(baseLogPath, "Master", "server_log.txt")},
		[]string{filepath.Join(baseLogPath, "Master", "server_chat_log.txt")}
}

func (c *Collect) currentCluster() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.clusterName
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
	serveLogs, chatLogs := c.logTargetsLocked()
	clusterName := c.clusterName
	c.mu.Unlock()

	for _, path := range serveLogs {
		c.wg.Add(1)
		go c.tailServeLog(ctx, path, clusterName)
	}
	for _, path := range chatLogs {
		c.wg.Add(1)
		go c.tailServerChatLog(ctx, path, clusterName)
	}
}

func (c *Collect) logTargetsLocked() (serveLogs, chatLogs []string) {
	baseLogPath := c.baseLogPath
	return []string{filepath.Join(baseLogPath, "Master", "server_log.txt")},
		[]string{filepath.Join(baseLogPath, "Master", "server_chat_log.txt")}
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

func (c *Collect) parseSpawnRequestLog(text, clusterName string) {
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
	if err := c.db.Create(&spawn).Error; err != nil {
		log.Printf("插入玩家 Spawn 日志失败: %v", err)
	}
}

func (c *Collect) parseRegenerateLog(clusterName string) {
	if err := c.db.Create(&model.Regenerate{ClusterName: clusterName}).Error; err != nil {
		log.Println("插入重生成日志失败:", err)
	}
}

func (c *Collect) parseNewIncomingLog(lines []string, clusterName string) {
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
	if err := c.db.Create(&connect).Error; err != nil {
		log.Println("插入连接日志失败:", err)
	}
}

func (c *Collect) tailServeLog(ctx context.Context, fileName, clusterName string) {
	defer c.wg.Done()
	log.Println("开始采集 path:", fileName)
	tails, err := tail.TailFile(fileName, tail.Config{
		ReOpen:    true,
		Follow:    true,
		Location:  &tail.SeekInfo{Offset: 0, Whence: 2},
		MustExist: false,
		Poll:      true,
	})
	if err != nil {
		log.Println("文件监听失败", err)
		return
	}
	defer tails.Stop()

	var (
		which        = 0
		isNewConnect = false
		incoming     []string
	)
	for {
		select {
		case <-ctx.Done():
			return
		case line, ok := <-tails.Lines:
			if !ok {
				return
			}
			if line == nil {
				continue
			}
			text := line.Text
			if strings.Contains(text, "Spawn request") {
				c.parseSpawnRequestLog(text, clusterName)
			} else if strings.Contains(text, "# Generating") {
				c.parseRegenerateLog(clusterName)
			} else if strings.Contains(text, "New incoming connection") {
				isNewConnect = true
			}
			if isNewConnect {
				incoming = append(incoming, text)
				which++
				if which > 10 {
					isNewConnect = false
					which = 0
					c.parseNewIncomingLog(incoming, clusterName)
					incoming = nil
				}
			}
		}
	}
}

func (c *Collect) parseChatLog(text, clusterName string) {
	defer func() {
		if err := recover(); err != nil {
			log.Println("玩家行为日志解析异常:", err)
		}
	}()
	switch {
	case strings.Contains(text, "[Join Announcement]"):
		c.parseJoin(text, clusterName)
	case strings.Contains(text, "[Leave Announcement]"):
		c.parseJoin(text, clusterName)
	case strings.Contains(text, "[Death Announcement]"):
		c.parseDeath(text, clusterName)
	case strings.Contains(text, "[Resurrect Announcement]"):
		c.parseDeath(text, clusterName)
	case strings.Contains(text, "[Say]"):
		c.parseSay(text, clusterName)
	case strings.Contains(text, "[Announcement]"):
		c.parseAnnouncement(text, clusterName)
	}
}

func (c *Collect) parseSay(text, clusterName string) {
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
	if err := c.db.Create(&playerLog).Error; err != nil {
		log.Println("插入玩家日志失败:", err)
	}
}

func (c *Collect) parseDeath(text, clusterName string) {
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
	if err := c.db.Create(&playerLog).Error; err != nil {
		log.Println("插入玩家日志失败:", err)
	}
}

func (c *Collect) parseJoin(text, clusterName string) {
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
	if err := c.db.Create(&playerLog).Error; err != nil {
		log.Println("插入玩家日志失败:", err)
	}
}

func (c *Collect) parseAnnouncement(text, clusterName string) {
	matches := declareRe.FindStringSubmatch(text)
	if len(matches) != 4 {
		return
	}
	playerLog := model.PlayerLog{
		Name: "-", Role: "-", Action: matches[2], ActionDesc: matches[3], Time: matches[1],
		Ip: "-", KuId: "-", SteamId: "-", ClusterName: clusterName,
	}
	if err := c.db.Create(&playerLog).Error; err != nil {
		log.Println("插入玩家日志失败:", err)
	}
}

func (c *Collect) tailServerChatLog(ctx context.Context, fileName, clusterName string) {
	defer c.wg.Done()
	log.Println("开始采集 path:", fileName)
	tails, err := tail.TailFile(fileName, tail.Config{
		ReOpen:    true,
		Follow:    true,
		Location:  &tail.SeekInfo{Offset: 0, Whence: 2},
		MustExist: false,
		Poll:      true,
	})
	if err != nil {
		log.Println("文件监听失败", err)
		return
	}
	defer tails.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case line, ok := <-tails.Lines:
			if !ok {
				return
			}
			if line != nil {
				c.parseChatLog(line.Text, clusterName)
			}
		}
	}
}

func (c *Collect) getSpawnRole(name, clusterName string) *model.Spawn {
	spawn := new(model.Spawn)
	if err := c.db.Where("name LIKE ? and cluster_name = ?", "%"+name+"%", clusterName).Last(spawn).Error; err != nil {
		// no prior spawn record is normal for new players
		return spawn
	}
	return spawn
}

func (c *Collect) getConnectInfo(name, clusterName string) *model.Connect {
	connect := new(model.Connect)
	if err := c.db.Where("name LIKE ? and cluster_name = ?", "%"+name+"%", clusterName).Last(connect).Error; err != nil {
		return connect
	}
	return connect
}
