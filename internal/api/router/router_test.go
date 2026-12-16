package router

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"dst-admin-go/internal/model"
	"dst-admin-go/internal/platform/config"
	"dst-admin-go/internal/platform/jobs"
	"dst-admin-go/internal/platform/locks"
	"dst-admin-go/internal/platform/sse"
	"dst-admin-go/internal/service/login"
	"dst-admin-go/internal/worker"

	"github.com/gin-contrib/sessions"
	"github.com/gin-contrib/sessions/memstore"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

type testEnv struct {
	engine *gin.Engine
	jobs   *jobs.Service
	login  *login.LoginService
	leases *locks.LeaseManager
}

func newTestEnv(t *testing.T) *testEnv {
	t.Helper()
	dir, err := os.MkdirTemp("", "dst-router-test-*")
	if err != nil {
		t.Fatalf("temp dir: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })

	cfg := &config.Config{
		DataDir:      dir,
		Db:           "test.db",
		Port:         "8082",
		GitHubAccess: "auto",
	}
	db, err := gorm.Open(sqlite.Open(filepath.Join(dir, "test.db")), &gorm.Config{
		Logger: logger.Default.LogMode(logger.Silent),
	})
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	if err := db.AutoMigrate(&model.OperationJob{}, &model.KV{}, &model.IdempotencyRecord{}); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatalf("db handle: %v", err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })

	loginSvc := login.NewLoginService(cfg, db)
	jobsSvc := jobs.NewService(db, nil)
	runner := worker.NewRunner(jobsSvc, 2)
	runner.Start(context.Background())
	t.Cleanup(runner.Stop)
	hub := sse.NewHub(16, nil)
	t.Cleanup(hub.Close)
	leases := locks.NewLeaseManager()

	engine := gin.New()
	engine.Use(gin.Recovery())
	engine.Use(sessions.Sessions("token", memstore.NewStore([]byte("router-test-secret"))))
	Register(engine, Deps{
		Cfg:       cfg,
		DB:        db,
		Jobs:      jobsSvc,
		Runner:    runner,
		Hub:       hub,
		Login:     loginSvc,
		Leases:    leases,
		StartedAt: time.Now(),
		Ready:     func() (bool, string) { return true, "" },
	})
	return &testEnv{engine: engine, jobs: jobsSvc, login: loginSvc, leases: leases}
}

func doRequest(t *testing.T, engine *gin.Engine, method, path string, body any, cookie *http.Cookie, headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	var reader *bytes.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal body: %v", err)
		}
		reader = bytes.NewReader(raw)
	}
	var req *http.Request
	if reader != nil {
		req = httptest.NewRequest(method, "http://panel.example"+path, reader)
		req.Header.Set("Content-Type", "application/json")
	} else {
		req = httptest.NewRequest(method, "http://panel.example"+path, nil)
	}
	if cookie != nil {
		req.AddCookie(cookie)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	engine.ServeHTTP(w, req)
	return w
}

func decodeEnvelope(t *testing.T, w *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var body map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode response %d %q: %v", w.Code, w.Body.String(), err)
	}
	return body
}

func expectCookie(t *testing.T, w *httptest.ResponseRecorder) *http.Cookie {
	t.Helper()
	cookies := w.Result().Cookies()
	if len(cookies) == 0 {
		t.Fatalf("expected Set-Cookie, headers=%v", w.Header())
	}
	return cookies[0]
}

func loginCookie(t *testing.T, env *testEnv, username, password string) *http.Cookie {
	t.Helper()
	if err := env.login.InitFirst(login.UserInfo{Username: username, Password: password}); err != nil {
		t.Fatalf("init first: %v", err)
	}
	w := doRequest(t, env.engine, http.MethodPost, "/api/v2/auth/login", map[string]any{
		"username": username,
		"password": password,
	}, nil, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("login status = %d body=%s", w.Code, w.Body.String())
	}
	return expectCookie(t, w)
}

func TestPublicProbesAndVersion(t *testing.T) {
	env := newTestEnv(t)
	for _, path := range []string{"/healthz", "/readyz", "/api/v2/system/version"} {
		w := doRequest(t, env.engine, http.MethodGet, path, nil, nil, nil)
		if w.Code != http.StatusOK {
			t.Fatalf("%s = %d body=%s", path, w.Code, w.Body.String())
		}
	}
	w := doRequest(t, env.engine, http.MethodGet, "/api/v2/system/version", nil, nil, nil)
	envBody := decodeEnvelope(t, w)
	data, _ := envBody["data"].(map[string]any)
	if data["version"] == "" {
		t.Fatalf("version data = %+v", envBody)
	}
}

func TestAuthInitializationLoginAndUser(t *testing.T) {
	env := newTestEnv(t)

	w := doRequest(t, env.engine, http.MethodGet, "/api/v2/user", nil, nil, nil)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("unauth user status = %d body=%s", w.Code, w.Body.String())
	}
	envBody := decodeEnvelope(t, w)
	if envBody["code"] != float64(401) || envBody["errorCode"] != "ERR_UNAUTHORIZED" {
		t.Fatalf("unauth envelope = %+v", envBody)
	}

	w = doRequest(t, env.engine, http.MethodGet, "/api/v2/init", nil, nil, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("init status = %d body=%s", w.Code, w.Body.String())
	}
	envBody = decodeEnvelope(t, w)
	if data, _ := envBody["data"].(map[string]any); data["initialized"] != false {
		t.Fatalf("init data = %+v", envBody)
	}

	initBody := map[string]any{
		"username":    "admin",
		"password":    "secret",
		"displayName": "Admin",
	}
	w = doRequest(t, env.engine, http.MethodPost, "/api/v2/init", initBody, nil, nil)
	if w.Code != http.StatusCreated {
		t.Fatalf("init post status = %d body=%s", w.Code, w.Body.String())
	}
	envBody = decodeEnvelope(t, w)
	if data, _ := envBody["data"].(map[string]any); data["initialized"] != true {
		t.Fatalf("init post data = %+v", envBody)
	}

	w = doRequest(t, env.engine, http.MethodPost, "/api/v2/init", initBody, nil, nil)
	if w.Code != http.StatusConflict {
		t.Fatalf("repeat init status = %d body=%s", w.Code, w.Body.String())
	}
	envBody = decodeEnvelope(t, w)
	if envBody["errorCode"] != "ERR_ALREADY_INITIALIZED" {
		t.Fatalf("repeat init envelope = %+v", envBody)
	}

	w = doRequest(t, env.engine, http.MethodPost, "/api/v2/auth/login", map[string]any{
		"username": "admin",
		"password": "wrong",
	}, nil, nil)
	if w.Code == http.StatusOK {
		t.Fatalf("wrong login returned 200: %s", w.Body.String())
	}
	envBody = decodeEnvelope(t, w)
	if envBody["code"] == float64(200) || envBody["errorCode"] != "ERR_INVALID_CREDENTIALS" {
		t.Fatalf("wrong login envelope = %+v", envBody)
	}

	w = doRequest(t, env.engine, http.MethodPost, "/api/v2/auth/login", map[string]any{
		"username": "admin",
		"password": "secret",
	}, nil, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("login status = %d body=%s", w.Code, w.Body.String())
	}
	cookie := expectCookie(t, w)
	if strings.Contains(strings.ToLower(w.Body.String()), "password") {
		t.Fatalf("login response exposes password: %s", w.Body.String())
	}

	w = doRequest(t, env.engine, http.MethodGet, "/api/v2/user", nil, cookie, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("user status = %d body=%s", w.Code, w.Body.String())
	}
	if strings.Contains(strings.ToLower(w.Body.String()), "password") {
		t.Fatalf("user response exposes password: %s", w.Body.String())
	}
	envBody = decodeEnvelope(t, w)
	if data, _ := envBody["data"].(map[string]any); data["username"] != "admin" {
		t.Fatalf("user data = %+v", envBody)
	}

	w = doRequest(t, env.engine, http.MethodPut, "/api/v2/user", map[string]any{
		"username":    "admin",
		"displayName": "New Admin",
	}, cookie, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("update user status = %d body=%s", w.Code, w.Body.String())
	}
	envBody = decodeEnvelope(t, w)
	if data, _ := envBody["data"].(map[string]any); data["displayName"] != "New Admin" {
		t.Fatalf("updated user data = %+v", envBody)
	}

	w = doRequest(t, env.engine, http.MethodPost, "/api/v2/auth/change-password", map[string]any{
		"newPassword": "newpass",
	}, cookie, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("change password status = %d body=%s", w.Code, w.Body.String())
	}

	w = doRequest(t, env.engine, http.MethodPost, "/api/v2/auth/logout", nil, cookie, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("logout status = %d body=%s", w.Code, w.Body.String())
	}

	w = doRequest(t, env.engine, http.MethodPost, "/api/v2/auth/login", map[string]any{
		"username": "admin",
		"password": "secret",
	}, nil, nil)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("old password login status = %d body=%s", w.Code, w.Body.String())
	}

	w = doRequest(t, env.engine, http.MethodPost, "/api/v2/auth/login", map[string]any{
		"username": "admin",
		"password": "newpass",
	}, nil, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("new password login status = %d body=%s", w.Code, w.Body.String())
	}
	expectCookie(t, w)
}

func TestJobsDiagnosticsAndOpenAPI(t *testing.T) {
	env := newTestEnv(t)
	cookie := loginCookie(t, env, "admin", "secret")

	job, err := env.jobs.Create(context.Background(), jobs.CreateRequest{
		Kind:        "backup",
		ClusterName: "Cluster_1",
		Target:      "master",
		Operator:    "admin",
	})
	if err != nil {
		t.Fatalf("create job: %v", err)
	}

	w := doRequest(t, env.engine, http.MethodGet, "/api/v2/jobs?page=1&pageSize=10&status=pending", nil, cookie, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("jobs list status = %d body=%s", w.Code, w.Body.String())
	}
	envBody := decodeEnvelope(t, w)
	data, _ := envBody["data"].(map[string]any)
	items, _ := data["items"].([]any)
	if len(items) != 1 || data["page"] != float64(1) || data["pageSize"] != float64(10) {
		t.Fatalf("jobs page = %+v", envBody)
	}
	item, _ := items[0].(map[string]any)
	if item["id"] != float64(job.ID) || item["status"] != "pending" {
		t.Fatalf("job item = %+v", item)
	}

	w = doRequest(t, env.engine, http.MethodGet, "/api/v2/jobs/"+itoa(job.ID), nil, cookie, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("job get status = %d body=%s", w.Code, w.Body.String())
	}

	w = doRequest(t, env.engine, http.MethodPost, "/api/v2/jobs/"+itoa(job.ID)+"/cancel", nil, cookie, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("job cancel status = %d body=%s", w.Code, w.Body.String())
	}
	envBody = decodeEnvelope(t, w)
	if data, _ := envBody["data"].(map[string]any); data["status"] != "cancelled" {
		t.Fatalf("cancel response = %+v", envBody)
	}

	w = doRequest(t, env.engine, http.MethodPost, "/api/v2/jobs/"+itoa(job.ID)+"/cancel", nil, cookie, nil)
	if w.Code != http.StatusConflict {
		t.Fatalf("repeat cancel status = %d body=%s", w.Code, w.Body.String())
	}
	envBody = decodeEnvelope(t, w)
	if envBody["errorCode"] != "ERR_JOB_NOT_CANCELABLE" {
		t.Fatalf("repeat cancel envelope = %+v", envBody)
	}

	w = doRequest(t, env.engine, http.MethodGet, "/api/v2/jobs/999999", nil, cookie, nil)
	if w.Code != http.StatusNotFound {
		t.Fatalf("missing job status = %d body=%s", w.Code, w.Body.String())
	}
	envBody = decodeEnvelope(t, w)
	if envBody["errorCode"] != "ERR_NOT_FOUND" {
		t.Fatalf("missing job envelope = %+v", envBody)
	}

	if !env.leases.Acquire("cluster:1", "owner", time.Minute) {
		t.Fatal("acquire lease failed")
	}
	w = doRequest(t, env.engine, http.MethodGet, "/api/v2/system/diagnostics", nil, cookie, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("diagnostics status = %d body=%s", w.Code, w.Body.String())
	}
	envBody = decodeEnvelope(t, w)
	diag, _ := envBody["data"].(map[string]any)
	for _, key := range []string{
		"version", "goVersion", "goroutines", "checkedAt", "dataDir",
		"bindAddress", "port", "configValid", "ready", "db",
		"activeLeases", "hubEpoch", "hubDropped", "jobs",
	} {
		if _, ok := diag[key]; !ok {
			t.Fatalf("diagnostics missing %q: %+v", key, diag)
		}
	}
	if diag["configValid"] != true || diag["ready"] != true {
		t.Fatalf("diagnostics config/ready = %+v", diag)
	}
	if diag["activeLeases"] != float64(1) {
		t.Fatalf("diagnostics activeLeases = %v", diag["activeLeases"])
	}
	jobCounts, _ := diag["jobs"].(map[string]any)
	if jobCounts["cancelled"] != float64(1) {
		t.Fatalf("diagnostics jobs = %+v", jobCounts)
	}

	w = doRequest(t, env.engine, http.MethodGet, "/api/v2/openapi.json", nil, cookie, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("openapi status = %d body=%s", w.Code, w.Body.String())
	}
	if w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("openapi Cache-Control = %q", w.Header().Get("Cache-Control"))
	}
	var spec map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &spec); err != nil {
		t.Fatalf("decode openapi: %v", err)
	}
	if spec["swagger"] != "2.0" || spec["basePath"] != "/api/v2" {
		t.Fatalf("openapi header = swagger %v basePath %v", spec["swagger"], spec["basePath"])
	}
	defs, _ := spec["definitions"].(map[string]any)
	for _, name := range []string{"Envelope", "ErrorEnvelope", "User", "Job", "JobPage", "InitStatus"} {
		if _, ok := defs[name]; !ok {
			t.Fatalf("openapi missing definition %s", name)
		}
	}
	paths, _ := spec["paths"].(map[string]any)
	for _, p := range []string{
		"/init", "/auth/login", "/auth/logout", "/auth/change-password",
		"/user", "/jobs", "/jobs/{id}", "/jobs/{id}/cancel",
		"/system/version", "/system/diagnostics",
	} {
		if _, ok := paths[p]; !ok {
			t.Fatalf("openapi missing path %s", p)
		}
	}
	loginPath, _ := paths["/auth/login"].(map[string]any)
	loginPost, _ := loginPath["post"].(map[string]any)
	responses, _ := loginPost["responses"].(map[string]any)
	okResp, _ := responses["200"].(map[string]any)
	if _, ok := okResp["examples"].(map[string]any); !ok {
		t.Fatalf("login 200 missing examples: %+v", okResp)
	}
	errResp, _ := responses["401"].(map[string]any)
	if _, ok := errResp["examples"].(map[string]any); !ok {
		t.Fatalf("login 401 missing examples: %+v", errResp)
	}
	if !strings.Contains(w.Body.String(), `"examples"`) {
		t.Fatal("openapi body missing examples")
	}
}

func TestOpenAPISpecCoversRegisteredV2Routes(t *testing.T) {
	env := newTestEnv(t)
	cookie := loginCookie(t, env, "admin", "secret")

	w := doRequest(t, env.engine, http.MethodGet, "/api/v2/openapi.json", nil, cookie, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("openapi status = %d body=%s", w.Code, w.Body.String())
	}
	var spec map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &spec); err != nil {
		t.Fatalf("decode openapi: %v", err)
	}
	if spec["swagger"] != "2.0" || spec["basePath"] != "/api/v2" {
		t.Fatalf("openapi header = swagger %v basePath %v", spec["swagger"], spec["basePath"])
	}
	paths, _ := spec["paths"].(map[string]any)
	if paths == nil {
		t.Fatal("openapi missing paths")
	}

	methodKeys := map[string]string{
		http.MethodGet: "get", http.MethodPost: "post", http.MethodPut: "put",
		http.MethodPatch: "patch", http.MethodDelete: "delete",
		http.MethodHead: "head", http.MethodOptions: "options",
	}
	for _, route := range env.engine.Routes() {
		if !strings.HasPrefix(route.Path, "/api/v2/") || route.Path == "/api/v2/openapi.json" {
			continue
		}
		swaggerPath := ginPathToSwagger(strings.TrimPrefix(route.Path, "/api/v2"))
		pathItem, ok := paths[swaggerPath].(map[string]any)
		if !ok {
			t.Fatalf("openapi missing registered path %s (%s %s)", swaggerPath, route.Method, route.Path)
		}
		method, ok := methodKeys[route.Method]
		if !ok {
			t.Fatalf("unexpected route method %s", route.Method)
		}
		op, ok := pathItem[method].(map[string]any)
		if !ok {
			t.Fatalf("openapi path %s missing method %s (%s %s)", swaggerPath, method, route.Method, route.Path)
		}
		assertOpenAPIOperation(t, swaggerPath+" "+method, op)
	}

	defs, _ := spec["definitions"].(map[string]any)
	for _, name := range []string{
		"Envelope", "ErrorEnvelope", "Page", "User", "Job", "JobPage", "InitStatus",
		"SystemDiagnostics", "RoomOverview", "RoomConfig", "World", "RuntimeStatus",
		"LuaJitCatalog", "PlayersOnline", "PlayerOperationResponse", "MonitorSnapshot",
		"ModInfo", "BackupInfo", "SaveHealth", "ScheduledTask", "FleetAgent",
		"ContainerStatus", "WebLink", "KVItem", "MCPResponse", "LobbyServersRequest",
	} {
		if _, ok := defs[name]; !ok {
			t.Fatalf("openapi missing definition %s", name)
		}
	}

	// All documented operations must declare tags, summary, responses and at
	// least one example.
	for path, rawItem := range paths {
		item, _ := rawItem.(map[string]any)
		for method, rawOp := range item {
			op, ok := rawOp.(map[string]any)
			if !ok {
				continue
			}
			assertOpenAPIOperation(t, path+" "+method, op)
		}
	}

	// A sample of paths with path/query/body parameters and error responses.
	for _, p := range []string{
		"/auth/login", "/jobs/{id}", "/room/config", "/worlds/{uuid}/config",
		"/worlds/{uuid}/logs/stream", "/worlds/{uuid}/logs/download",
		"/luajit/relay/{releaseId}", "/monitor/stream", "/backups/download",
		"/fleet/agents/{id}/game/{action}", "/ai/call", "/mcp",
	} {
		item, ok := paths[p].(map[string]any)
		if !ok {
			t.Fatalf("openapi missing path %s", p)
		}
		if len(item) == 0 {
			t.Fatalf("openapi path %s has no methods", p)
		}
	}

	for p, wantProduces := range map[string]string{
		"/monitor/stream":              "text/event-stream",
		"/worlds/{uuid}/logs/stream":   "text/event-stream",
		"/worlds/{uuid}/logs/download": "application/octet-stream",
		"/worlds/{uuid}/map/image":     "image/png",
		"/backups/download":            "application/octet-stream",
		"/luajit/relay/{releaseId}":    "application/zip",
	} {
		item, _ := paths[p].(map[string]any)
		op, _ := item["get"].(map[string]any)
		produces, _ := op["produces"].([]any)
		if len(produces) != 1 || produces[0] != wantProduces {
			t.Fatalf("openapi %s produces = %v, want %s only", p, produces, wantProduces)
		}
		responses, _ := op["responses"].(map[string]any)
		okResp, _ := responses["200"].(map[string]any)
		schema, _ := okResp["schema"].(map[string]any)
		if _, isEnvelope := schema["$ref"]; isEnvelope {
			t.Fatalf("openapi %s 200 should not use JSON envelope ref: %+v", p, schema)
		}
		if _, examples := okResp["examples"].(map[string]any); !examples {
			t.Fatalf("openapi %s 200 missing examples", p)
		}
	}

	loginOp, _ := paths["/auth/login"].(map[string]any)["post"].(map[string]any)
	params, _ := loginOp["parameters"].([]any)
	if len(params) == 0 {
		t.Fatal("openapi /auth/login post missing body parameter")
	}
	bodyParam, _ := params[0].(map[string]any)
	schema, _ := bodyParam["schema"].(map[string]any)
	if schema["type"] != "object" {
		t.Fatalf("openapi /auth/login body schema = %+v", schema)
	}
	jobGet, _ := paths["/jobs/{id}"].(map[string]any)["get"].(map[string]any)
	jobParams, _ := jobGet["parameters"].([]any)
	if len(jobParams) == 0 || jobParams[0].(map[string]any)["name"] != "id" {
		t.Fatalf("openapi /jobs/{id} parameters = %+v", jobParams)
	}
}

func ginPathToSwagger(path string) string {
	parts := strings.Split(path, "/")
	for i, part := range parts {
		if strings.HasPrefix(part, ":") {
			parts[i] = "{" + strings.TrimPrefix(part, ":") + "}"
		}
	}
	return strings.Join(parts, "/")
}

func assertOpenAPIOperation(t *testing.T, label string, op map[string]any) {
	t.Helper()
	if summary, _ := op["summary"].(string); strings.TrimSpace(summary) == "" {
		t.Fatalf("openapi %s missing summary", label)
	}
	if tags, _ := op["tags"].([]any); len(tags) == 0 {
		t.Fatalf("openapi %s missing tags", label)
	}
	responses, _ := op["responses"].(map[string]any)
	if len(responses) == 0 {
		t.Fatalf("openapi %s missing responses", label)
	}
	hasExample := false
	for status, rawResp := range responses {
		resp, _ := rawResp.(map[string]any)
		if resp == nil || resp["description"] == nil {
			t.Fatalf("openapi %s response %s missing description", label, status)
		}
		if _, ok := resp["examples"].(map[string]any); ok {
			hasExample = true
		}
	}
	if !hasExample {
		t.Fatalf("openapi %s has no response examples", label)
	}
}

func TestCSRFRejectsCrossOriginPost(t *testing.T) {
	env := newTestEnv(t)
	w := doRequest(t, env.engine, http.MethodPost, "/api/v2/auth/login", map[string]any{
		"username": "admin",
		"password": "secret",
	}, nil, map[string]string{"Origin": "http://evil.example"})
	if w.Code != http.StatusForbidden {
		t.Fatalf("cross-origin status = %d body=%s", w.Code, w.Body.String())
	}
	envBody := decodeEnvelope(t, w)
	if envBody["errorCode"] != "ERR_FORBIDDEN" {
		t.Fatalf("cross-origin envelope = %+v", envBody)
	}
}

func itoa(id uint) string {
	return strconv.FormatUint(uint64(id), 10)
}
