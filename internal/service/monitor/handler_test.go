package monitor_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"dst-admin-go/internal/api/handler"
	"dst-admin-go/internal/collect"
	"dst-admin-go/internal/service/monitor"

	"github.com/gin-gonic/gin"
)

type syncRecorder struct {
	mu     sync.Mutex
	header http.Header
	body   bytes.Buffer
	status int
}

func newSyncRecorder() *syncRecorder {
	return &syncRecorder{header: make(http.Header)}
}

func (r *syncRecorder) Header() http.Header { return r.header }

func (r *syncRecorder) WriteHeader(code int) {
	r.mu.Lock()
	if r.status == 0 {
		r.status = code
	}
	r.mu.Unlock()
}

func (r *syncRecorder) Write(p []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.body.Write(p)
}

func (r *syncRecorder) Flush() {}

func (r *syncRecorder) String() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.body.String()
}

func waitForSubstring(t *testing.T, rec *syncRecorder, substr string) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if strings.Contains(rec.String(), substr) {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %q in stream body:\n%s", substr, rec.String())
}

func newMonitorRouter(svc *monitor.Service) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	handler.NewV2MonitorHandler(svc).RegisterProtected(r.Group("/api/v2"))
	return r
}

func TestMonitorSnapshotAndAlertsEndpoints(t *testing.T) {
	svc := monitor.NewService(nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	defer svc.Hub().Close()
	r := newMonitorRouter(svc)

	req := httptest.NewRequest(http.MethodGet, "/api/v2/monitor/snapshot", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("snapshot status = %d body=%s", w.Code, w.Body.String())
	}
	if got := w.Header().Get("Cache-Control"); got != "no-store" {
		t.Fatalf("Cache-Control = %q", got)
	}
	var env struct {
		Code int `json:"code"`
		Data struct {
			Epoch   string           `json:"epoch"`
			Seq     uint64           `json:"seq"`
			Worlds  []map[string]any `json:"worlds"`
			Players []map[string]any `json:"players"`
			Events  []map[string]any `json:"events"`
			Alerts  []map[string]any `json:"alerts"`
			Jobs    []map[string]any `json:"jobs"`
		} `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &env); err != nil {
		t.Fatal(err)
	}
	if env.Code != 200 || env.Data.Epoch != svc.Hub().Epoch() {
		t.Fatalf("snapshot response = %+v", env)
	}
	if env.Data.Worlds == nil || env.Data.Players == nil || env.Data.Events == nil || env.Data.Alerts == nil || env.Data.Jobs == nil {
		t.Fatalf("snapshot arrays should be non-nil: %+v", env.Data)
	}

	svc.PublishAlert(monitor.Alert{Rule: "low_health", Severity: "warning", Target: monitor.AlertTarget{KuID: "KU_a", WorldUUID: "Master"}, Message: "low"})
	req = httptest.NewRequest(http.MethodGet, "/api/v2/monitor/alerts", nil)
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("alerts status = %d body=%s", w.Code, w.Body.String())
	}
	var alertsEnv struct {
		Data struct {
			Items []monitor.Alert `json:"items"`
		} `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &alertsEnv); err != nil {
		t.Fatal(err)
	}
	if len(alertsEnv.Data.Items) != 1 || alertsEnv.Data.Items[0].Rule != "low_health" {
		t.Fatalf("alerts items = %+v", alertsEnv.Data.Items)
	}
}

func TestMonitorSSEStreamInitialSnapshotResetAndLiveEvent(t *testing.T) {
	svc := monitor.NewService(nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	defer svc.Hub().Close()
	r := newMonitorRouter(svc)

	rec := newSyncRecorder()
	ctx, cancel := context.WithCancel(context.Background())
	req := httptest.NewRequest(http.MethodGet, "/api/v2/monitor/stream?topics=event", nil).WithContext(ctx)
	done := make(chan struct{})
	go func() {
		r.ServeHTTP(rec, req)
		close(done)
	}()
	defer func() {
		cancel()
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			t.Error("stream handler did not exit after context cancel")
		}
	}()

	waitForSubstring(t, rec, "event: snapshot")
	body := rec.String()
	if !strings.Contains(body, "event: reset") {
		t.Fatalf("initial stream missing reset event:\n%s", body)
	}
	if !strings.Contains(body, "retry: 3000") {
		t.Fatalf("initial stream missing retry hint:\n%s", body)
	}
	idxReset := strings.Index(body, "event: reset")
	idxSnapshot := strings.Index(body, "event: snapshot")
	if idxReset < 0 || idxSnapshot < 0 || idxReset > idxSnapshot {
		t.Fatalf("reset must precede snapshot:\n%s", body)
	}

	svc.PublishCollectEvent(collect.Event{
		Type: "chat", Time: "2026-12-16 10:00:00", WorldUUID: "Master",
		Name: "Alice", KuID: "KU_alice", Detail: "hello monitor",
	})
	waitForSubstring(t, rec, "event: event")
	waitForSubstring(t, rec, "hello monitor")
	finalBody := rec.String()
	wantID := fmt.Sprintf("id: %s:", svc.Hub().Epoch())
	if !strings.Contains(finalBody, wantID) {
		t.Fatalf("stream missing epoch cursor id %q:\n%s", wantID, finalBody)
	}
	if !strings.Contains(finalBody, `"payload":{"type":"chat"`) {
		t.Fatalf("stream event payload missing event dto:\n%s", finalBody)
	}
	if !strings.HasSuffix(finalBody, "\n\n") {
		t.Fatalf("SSE frame not terminated with blank line:\n%s", finalBody)
	}
}

func TestMonitorSSEValidCursorDoesNotReplayPreSnapshotEvents(t *testing.T) {
	svc := monitor.NewService(nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	defer svc.Hub().Close()
	svc.PublishCollectEvent(collect.Event{
		Type: "join", Time: "2026-12-16 10:00:00", WorldUUID: "Master", Name: "Alice",
	})
	cursor := fmt.Sprintf("%s:0", svc.Hub().Epoch())
	r := newMonitorRouter(svc)

	rec := newSyncRecorder()
	ctx, cancel := context.WithCancel(context.Background())
	req := httptest.NewRequest(http.MethodGet, "/api/v2/monitor/stream?topics=event&cursor="+cursor, nil).WithContext(ctx)
	done := make(chan struct{})
	go func() {
		r.ServeHTTP(rec, req)
		close(done)
	}()
	defer func() {
		cancel()
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			t.Error("stream handler did not exit after context cancel")
		}
	}()

	waitForSubstring(t, rec, "event: snapshot")
	// The join event is already part of the baseline snapshot at seq 1 and must
	// not be replayed after it with the same/older sequence.
	waitForSubstring(t, rec, `"type":"join"`)
	body := rec.String()
	if strings.Contains(body, "event: reset") {
		t.Fatalf("valid cursor should not send reset:\n%s", body)
	}
	if strings.Contains(body, "event: event") {
		t.Fatalf("pre-snapshot replay regressed the stream:\n%s", body)
	}
	wantID := fmt.Sprintf("id: %s:1", svc.Hub().Epoch())
	if !strings.Contains(body, wantID) {
		t.Fatalf("snapshot baseline missing id %q:\n%s", wantID, body)
	}

	svc.PublishCollectEvent(collect.Event{
		Type: "chat", Time: "2026-12-16 10:00:01", WorldUUID: "Master", Name: "Alice", Detail: "after snapshot",
	})
	waitForSubstring(t, rec, "event: event")
	waitForSubstring(t, rec, "after snapshot")
	finalBody := rec.String()
	liveID := fmt.Sprintf("id: %s:2", svc.Hub().Epoch())
	if !strings.Contains(finalBody, liveID) {
		t.Fatalf("live event missing monotonic id %q:\n%s", liveID, finalBody)
	}
}

func TestMonitorSSEInvalidCursorResets(t *testing.T) {
	svc := monitor.NewService(nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	defer svc.Hub().Close()
	r := newMonitorRouter(svc)

	rec := newSyncRecorder()
	ctx, cancel := context.WithCancel(context.Background())
	req := httptest.NewRequest(http.MethodGet, "/api/v2/monitor/stream?topics=world", nil).WithContext(ctx)
	req.Header.Set("Last-Event-ID", "wrongepoch:5")
	done := make(chan struct{})
	go func() {
		r.ServeHTTP(rec, req)
		close(done)
	}()
	waitForSubstring(t, rec, "event: reset")
	waitForSubstring(t, rec, "event: snapshot")
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("stream handler did not exit")
	}
}
