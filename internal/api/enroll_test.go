package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"openpak/chat/internal/service"
)

func TestCommunityEnrollValidation(t *testing.T) {
	s := &Server{Key: "internal-secret", Svc: &service.Service{}}
	mux := http.NewServeMux()
	s.Register(mux)

	call := func(key string, body []byte) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "/internal/community/enroll", bytes.NewReader(body))
		if key != "" {
			req.Header.Set("X-Internal-Key", key)
		}
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		return rec
	}

	if rec := call("", []byte(`{"accounts":[]}`)); rec.Code != http.StatusUnauthorized {
		t.Fatalf("missing key status = %d, want 401", rec.Code)
	}
	if rec := call("internal-secret", []byte(`{"accounts":[]}`)); rec.Code != http.StatusNotFound || rec.Header().Get("Cache-Control") != "private, no-store" {
		t.Fatalf("disabled status = %d cc=%q", rec.Code, rec.Header().Get("Cache-Control"))
	}

	s.CommunityEnabled = true
	if rec := call("internal-secret", []byte(`{bad`)); rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid json status = %d, want 400", rec.Code)
	}
	tooMany, _ := json.Marshal(map[string]any{"accounts": make([]string, 1001)})
	if rec := call("internal-secret", tooMany); rec.Code != http.StatusBadRequest {
		t.Fatalf("oversized status = %d, want 400", rec.Code)
	}
	if rec := call("internal-secret", []byte(`{"accounts":["not-a-uuid"]}`)); rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != `{"enrolled":0}` {
		t.Fatalf("no valid uuids status = %d body=%s", rec.Code, rec.Body.String())
	}
}
