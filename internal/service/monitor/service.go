package monitor

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"dst-admin-go/internal/collect"
	"dst-admin-go/internal/luajit"
	"dst-admin-go/internal/platform/audit"
	"dst-admin-go/internal/platform/config"
	"dst-admin-go/internal/platform/events"
	"dst-admin-go/internal/platform/jobs"
	"dst-admin-go/internal/platform/sse"
	"dst-admin-go/internal/service/dstConfig"
	"dst-admin-go/internal/service/game"
	"dst-admin-go/internal/service/level"
	"dst-admin-go/internal/service/levelConfig"
	"dst-admin-go/internal/service/playerstate"
	"dst-admin-go/internal/service/world"
)

const (
	defaultClusterName = "Cluster_1"

	defaultWorldInterval   = 3 * time.Second
	defaultSystemInterval  = 2 * time.Second
	defaultPlayersInterval = 5 * time.Second
	defaultPlayerTimeout   = 3 * time.Second
	defaultAlertCooldown   = 60 * time.Second
	defaultOfflineCooldown = 120 * time.Second
	defaultOfflineGrace    = 30 * time.Second
	snapshotPollFreshness  = 15 * time.Second
)

// CollectEvent aliases the collector event type accepted by monitor.Service.
type CollectEvent = collect.Event

// Service owns the monitor event hub, samplers, alert evaluation and snapshot
// assembly for one cluster.
type Service struct {
	cfg           *config.Config
	dstCfg        dstConfig.Config
	clusterName   string
	manualCluster bool
	hub           *sse.Hub
	ownsHub       bool
	bus           *events.Bus
	levelSvc      *level.LevelService
	gameProc      game.Process
	playerState   *playerstate.Service
	jobsSvc       *jobs.Service
	worldSvc      *world.DomainService
	luajitSvc     *luajit.Service
	audits        *audit.Service

	mu                  sync.RWMutex
	worlds              map[string]WorldState
	worldHistory        map[string][]WorldHistoryPoint
	players             map[string]PlayersSnapshot
	recentEvents        []EventDTO
	alerts              []Alert
	cooldowns           map[string]time.Time
	runningSince        map[string]time.Time
	expectedRunning     map[string]bool
	stoppedAt           map[string]time.Time
	playerPrev          map[string]map[string]struct{}
	playerMissing       map[string]map[string]int
	system              SystemMetrics
	lastSnapshotRequest time.Time
	startedAt           time.Time

	alertCooldown   time.Duration
	offlineCooldown time.Duration
	offlineGrace    time.Duration
	worldInterval   time.Duration
	systemInterval  time.Duration
	playersInterval time.Duration
	playerTimeout   time.Duration

	worldsProvider  func() []levelConfig.LevelInfo
	now             func() time.Time
	playersInFlight bool

	lifeMu  sync.Mutex
	started bool
	cancel  context.CancelFunc
	wg      sync.WaitGroup
	busSub  *events.Subscription
}

// NewService constructs a monitor service. Dependencies are nil-safe where
// possible so the service can be partially wired in tests.
func NewService(
	cfg *config.Config,
	dstCfg dstConfig.Config,
	levelSvc *level.LevelService,
	gameProc game.Process,
	state *playerstate.Service,
	jobsSvc *jobs.Service,
	bus *events.Bus,
	hub *sse.Hub,
	worldSvc *world.DomainService,
	luajitSvc *luajit.Service,
	audits *audit.Service,
) *Service {
	clusterName := defaultClusterName
	if dstCfg != nil {
		if c, err := dstCfg.GetDstConfig(""); err == nil {
			if name := strings.TrimSpace(c.Cluster); name != "" {
				clusterName = name
			}
		}
	}
	ownsHub := false
	if hub == nil {
		hub = sse.NewHub(500, nil)
		ownsHub = true
	}
	return &Service{
		cfg:             cfg,
		dstCfg:          dstCfg,
		clusterName:     clusterName,
		hub:             hub,
		ownsHub:         ownsHub,
		bus:             bus,
		levelSvc:        levelSvc,
		gameProc:        gameProc,
		playerState:     state,
		jobsSvc:         jobsSvc,
		worldSvc:        worldSvc,
		luajitSvc:       luajitSvc,
		audits:          audits,
		worlds:          make(map[string]WorldState),
		worldHistory:    make(map[string][]WorldHistoryPoint),
		players:         make(map[string]PlayersSnapshot),
		cooldowns:       make(map[string]time.Time),
		runningSince:    make(map[string]time.Time),
		expectedRunning: make(map[string]bool),
		stoppedAt:       make(map[string]time.Time),
		playerPrev:      make(map[string]map[string]struct{}),
		playerMissing:   make(map[string]map[string]int),
		alertCooldown:   defaultAlertCooldown,
		offlineCooldown: defaultOfflineCooldown,
		offlineGrace:    defaultOfflineGrace,
		worldInterval:   defaultWorldInterval,
		systemInterval:  defaultSystemInterval,
		playersInterval: defaultPlayersInterval,
		playerTimeout:   defaultPlayerTimeout,
	}
}

// Hub returns the SSE hub backing monitor streams.
func (s *Service) Hub() *sse.Hub {
	if s == nil {
		return nil
	}
	return s.hub
}

// Scope returns the SSE scope (cluster name) used by this service. When no
// explicit override is set it follows the persisted DST configuration so
// runtime cluster changes take effect immediately.
func (s *Service) Scope() string {
	if s == nil {
		return defaultClusterName
	}
	s.mu.RLock()
	name := s.clusterName
	manual := s.manualCluster
	s.mu.RUnlock()
	if !manual && s.dstCfg != nil {
		if cfg, err := s.dstCfg.GetDstConfig(""); err == nil {
			if resolved := strings.TrimSpace(cfg.Cluster); resolved != "" && resolved != strings.TrimSpace(name) {
				s.SwitchCluster(resolved)
				name = resolved
			}
		}
	}
	if strings.TrimSpace(name) == "" {
		return defaultClusterName
	}
	return strings.TrimSpace(name)
}

// ClusterName returns the cluster monitored by this service.
func (s *Service) ClusterName() string { return s.Scope() }

// SetClusterName overrides the monitored cluster name (primarily tests).
func (s *Service) SetClusterName(name string) {
	if s == nil {
		return
	}
	name = strings.TrimSpace(name)
	if name == "" {
		return
	}
	s.switchCluster(name, true)
}

// SwitchCluster adopts the persisted configured cluster, resets cached
// cluster-bound state and disconnects stale SSE scopes.
func (s *Service) SwitchCluster(name string) {
	if s == nil {
		return
	}
	name = strings.TrimSpace(name)
	if name == "" {
		return
	}
	s.switchCluster(name, false)
}

func (s *Service) resetClusterStateLocked() {
	s.worlds = make(map[string]WorldState)
	s.worldHistory = make(map[string][]WorldHistoryPoint)
	s.players = make(map[string]PlayersSnapshot)
	s.recentEvents = nil
	s.alerts = nil
	s.cooldowns = make(map[string]time.Time)
	s.runningSince = make(map[string]time.Time)
	s.expectedRunning = make(map[string]bool)
	s.stoppedAt = make(map[string]time.Time)
	s.playerPrev = make(map[string]map[string]struct{})
	s.playerMissing = make(map[string]map[string]int)
}

func (s *Service) switchCluster(name string, manual bool) {
	s.mu.Lock()
	old := strings.TrimSpace(s.clusterName)
	if old == "" {
		old = defaultClusterName
	}
	s.manualCluster = manual
	if old == name {
		s.clusterName = name
		s.mu.Unlock()
		return
	}
	s.clusterName = name
	s.resetClusterStateLocked()
	hub := s.hub
	s.mu.Unlock()

	if hub != nil {
		// Existing streams are scoped to the old cluster; closing them makes
		// clients reconnect and receive a fresh snapshot of the new cluster.
		hub.CloseScope(old)
		hub.CloseScope(name)
	}
}

// SetAlertCooldown overrides the default alert dedupe window.
func (s *Service) SetAlertCooldown(d time.Duration) {
	if s == nil || d < 0 {
		return
	}
	s.mu.Lock()
	s.alertCooldown = d
	s.mu.Unlock()
}

// SetIntervals overrides sampler intervals (primarily tests).
func (s *Service) SetIntervals(worldInterval, systemInterval, playersInterval time.Duration) {
	if s == nil {
		return
	}
	s.mu.Lock()
	if worldInterval > 0 {
		s.worldInterval = worldInterval
	}
	if systemInterval > 0 {
		s.systemInterval = systemInterval
	}
	if playersInterval > 0 {
		s.playersInterval = playersInterval
	}
	s.mu.Unlock()
}

func (s *Service) nowTime() time.Time {
	if s != nil && s.now != nil {
		return s.now().UTC()
	}
	return time.Now().UTC()
}

func (s *Service) publish(topic string, payload any) {
	if s == nil || s.hub == nil {
		return
	}
	s.hub.Publish(s.Scope(), topic, payload)
}

func (s *Service) intervals() (world, system, players, timeout time.Duration) {
	s.mu.RLock()
	world, system, players, timeout = s.worldInterval, s.systemInterval, s.playersInterval, s.playerTimeout
	s.mu.RUnlock()
	if world <= 0 {
		world = defaultWorldInterval
	}
	if system <= 0 {
		system = defaultSystemInterval
	}
	if players <= 0 {
		players = defaultPlayersInterval
	}
	if timeout <= 0 {
		timeout = defaultPlayerTimeout
	}
	return
}

// Start launches the monitor samplers and event-bus bridge. Calling Start while
// already running is a no-op.
func (s *Service) Start(ctx context.Context) {
	if s == nil {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	s.lifeMu.Lock()
	if s.started {
		s.lifeMu.Unlock()
		return
	}
	cctx, cancel := context.WithCancel(ctx)
	s.cancel = cancel
	s.started = true
	s.mu.Lock()
	if s.startedAt.IsZero() {
		s.startedAt = s.nowTime()
	}
	s.mu.Unlock()
	s.lifeMu.Unlock()

	if s.bus != nil {
		sub := s.bus.Subscribe("job", "luajit")
		s.lifeMu.Lock()
		s.busSub = sub
		s.lifeMu.Unlock()
		s.wg.Add(1)
		go s.consumeBus(cctx, sub)
	}
	worldInterval, systemInterval, playersInterval, _ := s.intervals()
	s.wg.Add(3)
	go s.loop(cctx, worldInterval, s.tickWorld)
	go s.loop(cctx, systemInterval, s.tickSystem)
	go s.loop(cctx, playersInterval, s.tickPlayers)
}

// Stop cancels background loops and waits for them to exit.
func (s *Service) Stop() {
	if s == nil {
		return
	}
	s.lifeMu.Lock()
	if !s.started {
		s.lifeMu.Unlock()
		return
	}
	cancel := s.cancel
	s.cancel = nil
	s.started = false
	sub := s.busSub
	s.busSub = nil
	s.lifeMu.Unlock()

	if cancel != nil {
		cancel()
	}
	if sub != nil {
		sub.Cancel()
	}
	s.wg.Wait()
}

func (s *Service) loop(ctx context.Context, interval time.Duration, fn func(context.Context)) {
	defer s.wg.Done()
	if interval <= 0 {
		interval = time.Second
	}
	fn(ctx)
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			fn(ctx)
		}
	}
}

func (s *Service) consumeBus(ctx context.Context, sub *events.Subscription) {
	defer s.wg.Done()
	defer sub.Cancel()
	for {
		select {
		case <-ctx.Done():
			return
		case ev, ok := <-sub.C:
			if !ok {
				return
			}
			s.handleBusEvent(ev)
		}
	}
}

func mapString(m map[string]any, key string) string {
	v, ok := m[key]
	if !ok || v == nil {
		return ""
	}
	switch typed := v.(type) {
	case string:
		return typed
	case fmt.Stringer:
		return typed.String()
	default:
		return fmt.Sprint(typed)
	}
}

func (s *Service) handleBusEvent(ev events.Event) {
	switch ev.Topic {
	case "luajit":
		if ev.Payload != nil {
			s.publish("luajit", ev.Payload)
			return
		}
		if s.luajitSvc != nil {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			st, err := s.luajitSvc.Status(ctx, false)
			cancel()
			if err == nil {
				s.publish("luajit", st)
			}
		}
	case "job":
		if ev.Payload == nil {
			return
		}
		m, ok := ev.Payload.(map[string]any)
		if ok {
			if jobCluster := strings.TrimSpace(mapString(m, "clusterName")); jobCluster != "" && jobCluster != s.Scope() {
				return
			}
		}
		s.publish("job", ev.Payload)
		if !ok {
			return
		}
		if mapString(m, "status") != jobs.StatusFailed {
			return
		}
		kind := mapString(m, "kind")
		if !strings.HasPrefix(kind, "world.") && !strings.HasPrefix(kind, "room.") {
			return
		}
		targetWorld := mapString(m, "targetId")
		if targetWorld == "" {
			targetWorld = mapString(m, "target")
		}
		message := mapString(m, "error")
		if message == "" {
			message = mapString(m, "message")
		}
		if message == "" {
			message = kind + " 任务失败"
		}
		s.PublishAlert(Alert{
			Rule:     "world_start_error",
			Severity: "error",
			Target:   AlertTarget{WorldUUID: targetWorld},
			Message:  message,
			Ts:       s.nowTime(),
		})
	}
}

// PublishCollectEvent converts a collector event into a monitor event,
// stores it and publishes it on the "event" topic.
func (s *Service) PublishCollectEvent(ev CollectEvent) {
	if s == nil {
		return
	}
	_ = s.Scope()
	dto := EventDTO{
		Type:      ev.Type,
		Time:      ev.Time,
		WorldUUID: ev.WorldUUID,
		Name:      ev.Name,
		KuID:      ev.KuID,
		Role:      ev.Role,
		Detail:    ev.Detail,
	}
	if dto.Time == "" {
		dto.Time = s.nowTime().Format(time.RFC3339)
	}
	s.mu.Lock()
	s.recentEvents = appendRing(s.recentEvents, dto, maxRecentEvents)
	s.mu.Unlock()
	s.publish("event", dto)

	if dto.Type == "death" {
		name := dto.Name
		if name == "" {
			name = "玩家"
		}
		message := name + " 死亡"
		if detail := strings.TrimSpace(dto.Detail); detail != "" {
			message += ": " + detail
		}
		s.PublishAlert(Alert{
			Rule:     "player_death",
			Severity: "warning",
			Target:   AlertTarget{KuID: dto.KuID, WorldUUID: dto.WorldUUID},
			Message:  message,
			Ts:       s.nowTime(),
		})
	}
}

// PublishAlert stores and publishes an alert, deduped by rule+target within
// the configured cooldown.
func (s *Service) PublishAlert(a Alert) {
	if s == nil {
		return
	}
	_ = s.Scope()
	s.mu.RLock()
	cooldown := s.alertCooldown
	s.mu.RUnlock()
	s.publishAlertWithCooldown(a, cooldown)
}

func (s *Service) publishAlertWithCooldown(a Alert, cooldown time.Duration) {
	if s == nil || strings.TrimSpace(a.Rule) == "" {
		return
	}
	now := s.nowTime()
	if a.Ts.IsZero() {
		a.Ts = now
	}
	if a.Severity == "" {
		a.Severity = "info"
	}
	key := a.Rule + "|" + a.Target.KuID + "|" + a.Target.WorldUUID

	s.mu.Lock()
	if cooldown > 0 {
		if last, ok := s.cooldowns[key]; ok && now.Sub(last) < cooldown {
			s.mu.Unlock()
			return
		}
	}
	if len(s.cooldowns) > 2000 {
		for k, t := range s.cooldowns {
			if now.Sub(t) > 2*time.Hour {
				delete(s.cooldowns, k)
			}
		}
	}
	s.cooldowns[key] = now
	if a.ID == "" {
		a.ID = fmt.Sprintf("%s@%d", key, now.UnixNano())
	}
	s.alerts = appendRing(s.alerts, a, maxAlerts)
	s.mu.Unlock()
	s.publish("alerts", a)
}

// Alerts returns stored alerts in chronological order.
func (s *Service) Alerts(ctx context.Context) []Alert {
	if s == nil {
		return []Alert{}
	}
	s.mu.RLock()
	out := make([]Alert, len(s.alerts))
	copy(out, s.alerts)
	s.mu.RUnlock()
	return out
}

// WorldHistory returns the buffered metric history for one world.
func (s *Service) WorldHistory(uuid string) []WorldHistoryPoint {
	if s == nil {
		return []WorldHistoryPoint{}
	}
	s.mu.RLock()
	points := s.worldHistory[uuid]
	out := make([]WorldHistoryPoint, len(points))
	copy(out, points)
	s.mu.RUnlock()
	return out
}

// Snapshot returns a consistent baseline of current monitor state.
func (s *Service) Snapshot(ctx context.Context) Snapshot {
	if s == nil {
		return Snapshot{Ts: time.Now().UTC(), Worlds: []WorldState{}, Players: []PlayersSnapshot{}, Events: []EventDTO{}, Alerts: []Alert{}, Jobs: []map[string]any{}}
	}
	if ctx == nil {
		ctx = context.Background()
	}
	now := s.nowTime()
	scope := s.Scope()
	epoch := ""
	var seq uint64
	if s.hub != nil {
		epoch = s.hub.Epoch()
		seq = s.hub.Watermark(scope)
	}

	s.mu.Lock()
	s.lastSnapshotRequest = now
	worlds := make([]WorldState, 0, len(s.worlds))
	for _, ws := range s.worlds {
		worlds = append(worlds, ws)
	}
	sort.Slice(worlds, func(i, j int) bool {
		if worlds[i].IsMaster != worlds[j].IsMaster {
			return worlds[i].IsMaster
		}
		return worlds[i].UUID < worlds[j].UUID
	})
	players := make([]PlayersSnapshot, 0, len(s.players))
	for _, ps := range s.players {
		copied := ps
		copied.Players = append([]playerstate.PlayerSnapshot(nil), ps.Players...)
		players = append(players, copied)
	}
	sort.Slice(players, func(i, j int) bool { return players[i].WorldUUID < players[j].WorldUUID })
	events := make([]EventDTO, 0, snapshotEventLimit)
	if len(s.recentEvents) > 0 {
		start := 0
		if len(s.recentEvents) > snapshotEventLimit {
			start = len(s.recentEvents) - snapshotEventLimit
		}
		events = append(events, s.recentEvents[start:]...)
	}
	alerts := make([]Alert, len(s.alerts))
	copy(alerts, s.alerts)
	system := s.system
	history := make(map[string][]WorldHistoryPoint, len(s.worldHistory))
	for uuid, points := range s.worldHistory {
		if len(points) == 0 {
			continue
		}
		copied := make([]WorldHistoryPoint, len(points))
		copy(copied, points)
		history[uuid] = copied
	}
	cluster := strings.TrimSpace(scope)
	if cluster == "" {
		cluster = strings.TrimSpace(s.clusterName)
	}
	if cluster == "" {
		cluster = defaultClusterName
	}
	s.mu.Unlock()

	jobList := []map[string]any{}
	if s.jobsSvc != nil {
		jctx, cancel := context.WithTimeout(ctx, 2*time.Second)
		rows, _, err := s.jobsSvc.List(jctx, "", "", cluster, 1, 20)
		cancel()
		if err == nil {
			for i := range rows {
				if dto := jobs.JobDTO(&rows[i]); dto != nil {
					jobList = append(jobList, dto)
				}
			}
		}
	}
	var luajitSummary any
	if s.luajitSvc != nil {
		lctx, cancel := context.WithTimeout(ctx, 2*time.Second)
		if st, err := s.luajitSvc.Status(lctx, false); err == nil {
			luajitSummary = st
		}
		cancel()
	}

	return Snapshot{
		Epoch:         epoch,
		Seq:           seq,
		Ts:            now,
		ClusterName:   cluster,
		Worlds:        worlds,
		Players:       players,
		Events:        events,
		Alerts:        alerts,
		Jobs:          jobList,
		Luajit:        luajitSummary,
		System:        system,
		WorldsHistory: history,
	}
}

func appendRing[T any](ring []T, value T, limit int) []T {
	if limit <= 0 {
		return ring
	}
	if len(ring) < limit {
		return append(ring, value)
	}
	copy(ring, ring[1:])
	ring[limit-1] = value
	return ring
}
