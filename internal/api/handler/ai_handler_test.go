package handler

import (
	"bytes"
	"dst-admin-go/internal/aicontrol"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
)

func TestMCPInitializeAndToolsList(t *testing.T) {
	gin.SetMode(gin.TestMode)
	svc := aicontrol.NewService(nil, nil, nil, nil, nil, nil, nil)
	h := NewAIHandler(svc)
	r := gin.New()
	h.RegisterRoute(r.Group(""))

	post := func(body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/mcp", bytes.NewBufferString(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w
	}

	w := post(`{"jsonrpc":"2.0","id":1,"method":"initialize"}`)
	if w.Code != http.StatusOK {
		t.Fatalf("initialize status = %d", w.Code)
	}
	var initResp map[string]interface{}
	if err := json.Unmarshal(w.Body.Bytes(), &initResp); err != nil {
		t.Fatal(err)
	}
	result, _ := initResp["result"].(map[string]interface{})
	if result["protocolVersion"] == nil {
		t.Fatalf("unexpected initialize response: %v", initResp)
	}

	w = post(`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`)
	if w.Code != http.StatusOK {
		t.Fatalf("tools/list status = %d", w.Code)
	}
	var listResp struct {
		Result struct {
			Tools []map[string]interface{} `json:"tools"`
		} `json:"result"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &listResp); err != nil {
		t.Fatal(err)
	}
	if len(listResp.Result.Tools) < 4 {
		t.Fatalf("tools = %+v", listResp.Result.Tools)
	}

	w = post(`{"jsonrpc":"2.0","id":3,"method":"missing"}`)
	var errResp struct {
		Error *struct {
			Code int `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &errResp); err != nil {
		t.Fatal(err)
	}
	if errResp.Error == nil || errResp.Error.Code != -32601 {
		t.Fatalf("error response = %+v", errResp)
	}
}
