package monitor

import (
	"context"
	"fmt"
	"math"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"dst-admin-go/internal/platform/validate"
	"dst-admin-go/internal/service/levelConfig"
	"dst-admin-go/internal/service/playerstate"

	"github.com/shirou/gopsutil/cpu"
	"github.com/shirou/gopsutil/mem"
)

type worldTarget struct {
	UUID     string
	Name     string
	IsMaster bool
}

func (s *Service) worldTargets() []worldTarget {
	if s == nil {
		return nil
	}
	s.mu.RLock()
	provider := s.worldsProvider
	s.mu.RUnlock()

	var levels []levelConfig.LevelInfo
	if provider != nil {
		levels = provider()
	} else if s.levelSvc != nil {
		levels = s.levelSvc.GetLevelList(s.Scope())
	}
	out := make([]worldTarget, 0, len(levels))
	seen := make(map[string]bool, len(levels))
	for _, lv := range levels {
		uuid := strings.TrimSpace(lv.Uuid)
		if uuid == "" || !validate.SafeName(uuid) || seen[uuid] {
			continue
		}
		name := strings.TrimSpace(lv.LevelName)
		if name == "" {
			name = uuid
		}
		isMaster := lv.IsMaster || uuid == "Master" || lv.ServerIni.IsMaster
		seen[uuid] = true
		out = append(out, worldTarget{UUID: uuid, Name: name, IsMaster: isMaster})
	}
	if len(out) == 0 && provider == nil && s.worldSvc != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		worlds, err := s.worldSvc.List(ctx)
		cancel()
		if err == nil {
			for _, w := range worlds {
				if strings.TrimSpace(w.Uuid) == "" || seen[w.Uuid] {
					continue
				}
				seen[w.Uuid] = true
				name := strings.TrimSpace(w.Name)
				if name == "" {
					name = w.Uuid
				}
				out = append(out, worldTarget{UUID: w.Uuid, Name: name, IsMaster: w.IsMaster})
			}
		}
	}
	return out
}

func (s *Service) tickWorld(ctx context.Context) {
	if s == nil {
		return
	}
	now := s.nowTime()
	targets := s.worldTargets()
	seen := make(map[string]bool, len(targets))
	for _, t := range targets {
		seen[t.UUID] = true
		state := WorldState{
			UUID:     t.UUID,
			Name:     t.Name,
			IsMaster: t.IsMaster,
			Ts:       now,
		}
		if s.gameProc != nil {
			running, err := s.gameProc.Status(s.Scope(), t.UUID)
			if err != nil {
				state.Error = err.Error()
			} else if running {
				state.Running = true
				ps := s.gameProc.PsAuxSpecified(s.Scope(), t.UUID)
				state.CPUPercent = parsePercent(ps.CpuUage)
				state.RSSBytes = parseMemory(ps.RSS)
				state.VSZBytes = parseMemory(ps.VSZ)
			}
		}
		stored, alert := s.recordWorldSample(state, now)
		if alert != nil {
			s.mu.RLock()
			cooldown := s.offlineCooldown
			s.mu.RUnlock()
			s.publishAlertWithCooldown(*alert, cooldown)
		}
		s.publish("world", stored)
		if !stored.Running {
			if empty, ok := s.clearWorldPlayers(t.UUID, now); ok {
				s.publish("players", empty)
			}
		}
	}
	if len(seen) > 0 {
		s.pruneWorlds(seen)
	}
}

// clearWorldPlayers removes stale player state for a world that is no longer
// running. It returns an empty players snapshot to publish when there was
// stored state to clear.
func (s *Service) clearWorldPlayers(worldUUID string, ts time.Time) (PlayersSnapshot, bool) {
	if s == nil || strings.TrimSpace(worldUUID) == "" {
		return PlayersSnapshot{}, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	_, hadSnapshot := s.players[worldUUID]
	hadTracking := len(s.playerPrev[worldUUID]) > 0 || len(s.playerMissing[worldUUID]) > 0
	delete(s.players, worldUUID)
	delete(s.playerPrev, worldUUID)
	delete(s.playerMissing, worldUUID)
	if state, ok := s.worlds[worldUUID]; ok && state.PlayersOnline != 0 {
		state.PlayersOnline = 0
		s.worlds[worldUUID] = state
	}
	if !hadSnapshot && !hadTracking {
		return PlayersSnapshot{}, false
	}
	return PlayersSnapshot{
		WorldUUID: worldUUID,
		Ts:        ts,
		Players:   []playerstate.PlayerSnapshot{},
	}, true
}

func (s *Service) pruneWorlds(seen map[string]bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for uuid := range s.worlds {
		if seen[uuid] {
			continue
		}
		delete(s.worlds, uuid)
		delete(s.worldHistory, uuid)
		delete(s.players, uuid)
		delete(s.runningSince, uuid)
		delete(s.stoppedAt, uuid)
		delete(s.expectedRunning, uuid)
		delete(s.playerPrev, uuid)
		delete(s.playerMissing, uuid)
	}
}

// recordWorldSample updates latest state, uptime and bounded history for a
// world. It returns the stored state and an optional world_offline alert that
// the caller must publish with the appropriate cooldown.
func (s *Service) recordWorldSample(ws WorldState, now time.Time) (WorldState, *Alert) {
	if s == nil || strings.TrimSpace(ws.UUID) == "" {
		return ws, nil
	}
	if now.IsZero() {
		now = s.nowTime()
	}
	ws.Ts = now
	var alert *Alert

	s.mu.Lock()
	defer s.mu.Unlock()

	ws.PlayersOnline = 0
	if ws.Running {
		if ps, ok := s.players[ws.UUID]; ok {
			ws.PlayersOnline = len(ps.Players)
		}
	}
	if ws.Running {
		since, ok := s.runningSince[ws.UUID]
		if !ok || since.IsZero() {
			since = now
			s.runningSince[ws.UUID] = since
		}
		uptime := int64(now.Sub(since).Seconds())
		if uptime < 0 {
			uptime = 0
		}
		ws.UptimeSec = uptime
		s.expectedRunning[ws.UUID] = true
		delete(s.stoppedAt, ws.UUID)
	} else {
		delete(s.runningSince, ws.UUID)
		ws.UptimeSec = 0
		if ws.Error == "" && s.expectedRunning[ws.UUID] {
			stopped, ok := s.stoppedAt[ws.UUID]
			if !ok {
				stopped = now
				s.stoppedAt[ws.UUID] = now
			}
			grace := s.offlineGrace
			if grace < 0 {
				grace = 0
			}
			if now.Sub(stopped) >= grace {
				name := ws.Name
				if name == "" {
					name = ws.UUID
				}
				alert = &Alert{
					Rule:     "world_offline",
					Severity: "error",
					Target:   AlertTarget{WorldUUID: ws.UUID},
					Message:  fmt.Sprintf("世界 %s 已离线", name),
					Ts:       now,
				}
			}
		} else if ws.Error != "" {
			delete(s.stoppedAt, ws.UUID)
		}
	}
	if ws.Running {
		if previous, exists := s.worlds[ws.UUID]; exists && previous.Running {
			copyWorldInfo(&ws, previous)
		}
	} else {
		clearWorldInfo(&ws)
	}
	s.worlds[ws.UUID] = ws

	point := WorldHistoryPoint{
		Ts:            now,
		CPUPercent:    ws.CPUPercent,
		RSSBytes:      ws.RSSBytes,
		PlayersOnline: ws.PlayersOnline,
	}
	s.worldHistory[ws.UUID] = appendRing(s.worldHistory[ws.UUID], point, worldHistoryLimit)
	return ws, alert
}

func (s *Service) tickSystem(ctx context.Context) {
	if s == nil {
		return
	}
	metrics := s.collectSystemMetrics()
	s.mu.Lock()
	s.system = metrics
	s.mu.Unlock()
	s.publish("system", metrics)
}

func (s *Service) collectSystemMetrics() SystemMetrics {
	now := s.nowTime()
	m := SystemMetrics{
		GoRoutines: runtime.NumGoroutine(),
		CheckedAt:  now,
	}
	if pct, err := cpu.Percent(0, false); err == nil && len(pct) > 0 {
		m.CPUPercent = pct[0]
	}
	if vm, err := mem.VirtualMemory(); err == nil && vm != nil {
		m.MemPercent = vm.UsedPercent
		m.MemUsed = vm.Used
		m.MemTotal = vm.Total
	}
	s.mu.RLock()
	startedAt := s.startedAt
	s.mu.RUnlock()
	if !startedAt.IsZero() {
		if uptime := int64(now.Sub(startedAt).Seconds()); uptime > 0 {
			m.UptimeSec = uptime
		}
	}
	return m
}

func (s *Service) shouldSamplePlayers() bool {
	s.mu.RLock()
	last := s.lastSnapshotRequest
	interval := s.playersInterval
	s.mu.RUnlock()
	if s.hub != nil && s.hub.SubscriberCount(s.Scope()) > 0 {
		return true
	}
	if last.IsZero() || s.nowTime().Sub(last) >= snapshotPollFreshness {
		return false
	}
	if interval <= 0 {
		interval = defaultPlayersInterval
	}
	return true
}

func (s *Service) tickPlayers(ctx context.Context) {
	if s == nil || s.playerState == nil {
		return
	}
	if !s.shouldSamplePlayers() {
		return
	}
	s.mu.Lock()
	if s.playersInFlight {
		s.mu.Unlock()
		return
	}
	s.playersInFlight = true
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.playersInFlight = false
		s.mu.Unlock()
	}()

	s.mu.RLock()
	uuids := make([]string, 0, len(s.worlds))
	for uuid, ws := range s.worlds {
		if ws.Running {
			uuids = append(uuids, uuid)
		}
	}
	s.mu.RUnlock()
	if len(uuids) == 0 {
		return
	}
	_, _, _, timeout := s.intervals()

	type snapResult struct {
		snap playerstate.WorldSnapshot
		err  error
	}
	results := make(chan snapResult, len(uuids))
	var wg sync.WaitGroup
	for _, uuid := range uuids {
		wg.Add(1)
		go func(worldUUID string) {
			defer wg.Done()
			wctx, cancel := context.WithTimeout(ctx, timeout)
			snap, err := s.playerState.SnapshotWorld(wctx, worldUUID)
			cancel()
			results <- snapResult{snap: snap, err: err}
		}(uuid)
	}
	wg.Wait()
	close(results)

	snaps := make([]playerstate.WorldSnapshot, 0, len(uuids))
	for res := range results {
		if res.err == nil {
			snaps = append(snaps, res.snap)
		}
	}
	if len(snaps) == 0 {
		return
	}
	// Drop snapshots for worlds that stopped while the sample was in flight.
	s.mu.RLock()
	running := make(map[string]bool, len(s.worlds))
	for uuid, ws := range s.worlds {
		running[uuid] = ws.Running
	}
	s.mu.RUnlock()
	fresh := snaps[:0]
	for _, snap := range snaps {
		uuid := strings.TrimSpace(snap.WorldUUID)
		if uuid == "" || !running[uuid] {
			continue
		}
		fresh = append(fresh, snap)
	}
	if len(fresh) == 0 {
		return
	}
	s.applyPlayerSnapshots(fresh, s.nowTime())
}

func playerKey(p playerstate.PlayerSnapshot) string {
	if ku := strings.TrimSpace(p.KuID); ku != "" {
		return "ku:" + ku
	}
	if steam := strings.TrimSpace(p.SteamID); steam != "" {
		return "steam:" + steam
	}
	if name := strings.TrimSpace(p.Name); name != "" {
		return "name:" + name
	}
	return ""
}

func playerKeyValue(key string) string {
	if idx := strings.IndexByte(key, ':'); idx >= 0 && idx+1 < len(key) {
		return key[idx+1:]
	}
	return key
}

// applyPlayerSnapshots updates per-world player state from successful complete
// snapshots, evaluates vitals/offline alerts and publishes player updates.
func (s *Service) applyPlayerSnapshots(results []playerstate.WorldSnapshot, ts time.Time) {
	if s == nil || len(results) == 0 {
		return
	}
	if ts.IsZero() {
		ts = s.nowTime()
	}
	playerPayloads := make([]PlayersSnapshot, 0, len(results))
	worldPayloads := make([]WorldState, 0, len(results))
	playerUpdates := make([]PlayerUpdate, 0)
	var alerts []Alert

	s.mu.Lock()
	currentSets := make(map[string]map[string]struct{}, len(results))
	for _, ws := range results {
		worldUUID := strings.TrimSpace(ws.WorldUUID)
		if worldUUID == "" {
			continue
		}
		if state, ok := s.worlds[worldUUID]; ok && !state.Running {
			// Ignore samples that raced with the world stopping.
			continue
		}
		players := make([]playerstate.PlayerSnapshot, len(ws.Players))
		copy(players, ws.Players)
		set := make(map[string]struct{}, len(players))
		for i := range players {
			if players[i].WorldUUID == "" {
				players[i].WorldUUID = worldUUID
			}
			if key := playerKey(players[i]); key != "" {
				set[key] = struct{}{}
			}
		}
		currentSets[worldUUID] = set
		snapshot := PlayersSnapshot{WorldUUID: worldUUID, Ts: ts, Players: players}
		s.players[worldUUID] = snapshot
		if state, ok := s.worlds[worldUUID]; ok {
			state.PlayersOnline = len(players)
			if ws.World.HasData() {
				applyWorldInfo(&state, ws.World, ts)
			}
			s.worlds[worldUUID] = state
			worldPayloads = append(worldPayloads, state)
		}
		playerPayloads = append(playerPayloads, snapshot)
		for _, p := range players {
			playerUpdates = append(playerUpdates, PlayerUpdate{WorldUUID: worldUUID, Ts: ts, Player: p})
		}
	}

	globalOnline := make(map[string]struct{})
	for uuid, ps := range s.players {
		if _, refreshed := currentSets[uuid]; refreshed {
			continue
		}
		for _, p := range ps.Players {
			if key := playerKey(p); key != "" {
				globalOnline[key] = struct{}{}
			}
		}
	}
	for _, set := range currentSets {
		for key := range set {
			globalOnline[key] = struct{}{}
		}
	}

	for worldUUID, set := range currentSets {
		prev := s.playerPrev[worldUUID]
		missing := s.playerMissing[worldUUID]
		if missing == nil {
			missing = make(map[string]int)
			s.playerMissing[worldUUID] = missing
		}
		for key := range set {
			delete(missing, key)
		}
		for key := range prev {
			if _, present := set[key]; !present {
				missing[key]++
			}
		}
		for key := range missing {
			if _, inPrev := prev[key]; inPrev {
				continue
			}
			missing[key]++
		}
		for key, count := range missing {
			if count < 2 {
				continue
			}
			if _, elsewhere := globalOnline[key]; elsewhere {
				continue
			}
			value := playerKeyValue(key)
			alerts = append(alerts, Alert{
				Rule:     "player_offline",
				Severity: "info",
				Target:   AlertTarget{KuID: value, WorldUUID: worldUUID},
				Message:  fmt.Sprintf("玩家 %s 已离线", value),
				Ts:       ts,
			})
		}
		s.playerPrev[worldUUID] = set
	}

	for _, ps := range playerPayloads {
		for _, p := range ps.Players {
			if p.IsGhost {
				continue
			}
			name := p.Name
			if name == "" {
				name = p.KuID
			}
			target := AlertTarget{KuID: p.KuID, WorldUUID: ps.WorldUUID}
			if p.Health.Max != nil && *p.Health.Max > 0 && p.Health.Percent != nil && *p.Health.Percent < 25 {
				alerts = append(alerts, Alert{
					Rule:     "low_health",
					Severity: "warning",
					Target:   target,
					Message:  fmt.Sprintf("%s 生命值过低 (%.0f%%)", name, *p.Health.Percent),
					Ts:       ts,
				})
			}
			if p.Hunger.Max != nil && *p.Hunger.Max > 0 && p.Hunger.Percent != nil && *p.Hunger.Percent < 15 {
				alerts = append(alerts, Alert{
					Rule:     "low_hunger",
					Severity: "warning",
					Target:   target,
					Message:  fmt.Sprintf("%s 饥饿值过低 (%.0f%%)", name, *p.Hunger.Percent),
					Ts:       ts,
				})
			}
			if p.Sanity.Max != nil && *p.Sanity.Max > 0 && p.Sanity.Percent != nil && *p.Sanity.Percent < 15 {
				alerts = append(alerts, Alert{
					Rule:     "low_sanity",
					Severity: "warning",
					Target:   target,
					Message:  fmt.Sprintf("%s 理智值过低 (%.0f%%)", name, *p.Sanity.Percent),
					Ts:       ts,
				})
			}
		}
	}
	s.mu.Unlock()

	for _, payload := range worldPayloads {
		s.publish("world", payload)
	}
	for _, payload := range playerPayloads {
		s.publish("players", payload)
	}
	for _, update := range playerUpdates {
		s.publish("player", update)
	}
	for _, alert := range alerts {
		s.PublishAlert(alert)
	}
}

func copyWorldInfo(dst *WorldState, src WorldState) {
	dst.Day = src.Day
	dst.DayProgress = src.DayProgress
	dst.Phase = src.Phase
	dst.PhaseProgress = src.PhaseProgress
	dst.IsCave = src.IsCave
	dst.Season = src.Season
	dst.ElapsedDaysInSeason = src.ElapsedDaysInSeason
	dst.RemainingDaysInSeason = src.RemainingDaysInSeason
	dst.SeasonProgress = src.SeasonProgress
	dst.MoonPhase = src.MoonPhase
	dst.IsWaxingMoon = src.IsWaxingMoon
	dst.IsFullMoon = src.IsFullMoon
	dst.IsNewMoon = src.IsNewMoon
	dst.Temperature = src.Temperature
	dst.Moisture = src.Moisture
	dst.Wetness = src.Wetness
	dst.Precipitation = src.Precipitation
	dst.IsRaining = src.IsRaining
	dst.IsSnowing = src.IsSnowing
	dst.IsLunarHailing = src.IsLunarHailing
	dst.IsAcidRaining = src.IsAcidRaining
	dst.SnowLevel = src.SnowLevel
	dst.IsSnowCovered = src.IsSnowCovered
	dst.IsAlterAwake = src.IsAlterAwake
	dst.NightmarePhase = src.NightmarePhase
	dst.WorldInfoTs = src.WorldInfoTs
}

func clearWorldInfo(ws *WorldState) {
	var empty WorldState
	copyWorldInfo(ws, empty)
}

func applyWorldInfo(ws *WorldState, info playerstate.WorldInfo, ts time.Time) {
	ws.Day = info.Day
	ws.DayProgress = info.Time
	ws.Phase = info.Phase
	ws.PhaseProgress = info.TimeInPhase
	ws.IsCave = info.IsCave
	ws.Season = info.Season
	ws.ElapsedDaysInSeason = info.ElapsedDaysInSeason
	ws.RemainingDaysInSeason = info.RemainingDaysInSeason
	ws.SeasonProgress = info.SeasonProgress
	ws.MoonPhase = info.MoonPhase
	ws.IsWaxingMoon = info.IsWaxingMoon
	ws.IsFullMoon = info.IsFullMoon
	ws.IsNewMoon = info.IsNewMoon
	ws.Temperature = info.Temperature
	ws.Moisture = info.Moisture
	ws.Wetness = info.Wetness
	ws.Precipitation = info.Precipitation
	ws.IsRaining = info.IsRaining
	ws.IsSnowing = info.IsSnowing
	ws.IsLunarHailing = info.IsLunarHailing
	ws.IsAcidRaining = info.IsAcidRaining
	ws.SnowLevel = info.SnowLevel
	ws.IsSnowCovered = info.IsSnowCovered
	ws.IsAlterAwake = info.IsAlterAwake
	ws.NightmarePhase = info.NightmarePhase
	ws.WorldInfoTs = ts
}

func parsePercent(raw string) float64 {
	s := strings.TrimSpace(raw)
	s = strings.TrimSpace(strings.TrimSuffix(s, "%"))
	if s == "" {
		return 0
	}
	value, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(value) || math.IsInf(value, 0) || value < 0 {
		return 0
	}
	return value
}

func parseMemory(raw string) int64 {
	s := strings.ToUpper(strings.TrimSpace(raw))
	if s == "" {
		return 0
	}
	s = strings.ReplaceAll(s, " ", "")
	multiplier := float64(1024) // ps reports bare VSZ/RSS values in KiB
	switch {
	case strings.HasSuffix(s, "KIB"):
		multiplier = 1024
		s = strings.TrimSuffix(s, "KIB")
	case strings.HasSuffix(s, "MIB"):
		multiplier = 1024 * 1024
		s = strings.TrimSuffix(s, "MIB")
	case strings.HasSuffix(s, "GIB"):
		multiplier = 1024 * 1024 * 1024
		s = strings.TrimSuffix(s, "GIB")
	case strings.HasSuffix(s, "TIB"):
		multiplier = 1024 * 1024 * 1024 * 1024
		s = strings.TrimSuffix(s, "TIB")
	case strings.HasSuffix(s, "KB"):
		multiplier = 1024
		s = strings.TrimSuffix(s, "KB")
	case strings.HasSuffix(s, "MB"):
		multiplier = 1024 * 1024
		s = strings.TrimSuffix(s, "MB")
	case strings.HasSuffix(s, "GB"):
		multiplier = 1024 * 1024 * 1024
		s = strings.TrimSuffix(s, "GB")
	case strings.HasSuffix(s, "TB"):
		multiplier = 1024 * 1024 * 1024 * 1024
		s = strings.TrimSuffix(s, "TB")
	case strings.HasSuffix(s, "K"):
		multiplier = 1024
		s = strings.TrimSuffix(s, "K")
	case strings.HasSuffix(s, "M"):
		multiplier = 1024 * 1024
		s = strings.TrimSuffix(s, "M")
	case strings.HasSuffix(s, "G"):
		multiplier = 1024 * 1024 * 1024
		s = strings.TrimSuffix(s, "G")
	case strings.HasSuffix(s, "T"):
		multiplier = 1024 * 1024 * 1024 * 1024
		s = strings.TrimSuffix(s, "T")
	case strings.HasSuffix(s, "B"):
		multiplier = 1
		s = strings.TrimSuffix(s, "B")
	}
	value, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
	if err != nil || math.IsNaN(value) || math.IsInf(value, 0) || value <= 0 {
		return 0
	}
	bytes := value * multiplier
	if bytes <= 0 {
		return 0
	}
	if bytes >= float64(math.MaxInt64) {
		return math.MaxInt64
	}
	return int64(bytes)
}
