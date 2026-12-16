package api_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestStaffRoles(t *testing.T) {
	s, _, key := setup(t)
	mux := http.NewServeMux()
	s.Register(mux)
	call := func(k string, code int, want string) {
		t.Helper()
		r := httptest.NewRequest("GET", "/internal/community/staff-roles", nil)
		r.Header.Set("X-Internal-Key", k)
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		if w.Code != code || code == 200 && strings.TrimSpace(w.Body.String()) != want {
			t.Fatalf("%d: %s", w.Code, w.Body.String())
		}
	}
	call("", 401, "")
	call(key, 404, "")
	s.CommunityEnabled = true
	exec := func(q string) {
		t.Helper()
		if _, err := s.Svc.Store.Exec(t.Context(), q); err != nil {
			t.Fatal(err)
		}
	}
	exec(`TRUNCATE community_members CASCADE;
 INSERT INTO community_members(account,roles,restricted_until) VALUES
 ('11111111-1111-1111-1111-111111111111','{admin}',NULL),
 ('22222222-2222-2222-2222-222222222222','{moderator,developer,custom}',NULL),
 ('33333333-3333-3333-3333-333333333333','{developer}',now()+interval '1 day'),
 ('44444444-4444-4444-4444-444444444444','{tester}',NULL)`)
	call(key, 200, `{"11111111-1111-1111-1111-111111111111":["admin"],"22222222-2222-2222-2222-222222222222":["moderator","developer"]}`)
	exec(`INSERT INTO community_rules(scope,location,member,capability,allowed)
 VALUES ('channel','development','22222222-2222-2222-2222-222222222222','history',false);
 UPDATE community_members SET roles='{}' WHERE 'admin'=ANY(roles)`)
	call(key, 200, `{"22222222-2222-2222-2222-222222222222":["moderator"]}`)
	s.Svc.CommunityPaused = true
	call(key, 200, "{}")
}

func TestCommunityEnroll(t *testing.T) {
	s, _, key := setup(t)
	mux := http.NewServeMux()
	s.Register(mux)
	call := func(k string, body []byte) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(http.MethodPost, "/internal/community/enroll", bytes.NewReader(body))
		if k != "" {
			r.Header.Set("X-Internal-Key", k)
		}
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		return w
	}

	if w := call("", []byte(`{}`)); w.Code != http.StatusUnauthorized {
		t.Fatalf("missing key status = %d", w.Code)
	}
	if w := call(key, []byte(`{}`)); w.Code != http.StatusNotFound {
		t.Fatalf("disabled status = %d", w.Code)
	}
	s.CommunityEnabled = true
	if w := call(key, []byte(`not-json`)); w.Code != http.StatusBadRequest {
		t.Fatalf("bad json status = %d", w.Code)
	}
	oversized, _ := json.Marshal(map[string]any{"accounts": make([]string, 1001)})
	if w := call(key, oversized); w.Code != http.StatusBadRequest {
		t.Fatalf("oversized status = %d", w.Code)
	}

	if _, err := s.Svc.Store.Exec(t.Context(), `TRUNCATE community_members CASCADE;
 INSERT INTO community_members(account,roles,welcome_pending) VALUES
 ('11111111-1111-1111-1111-111111111111','{admin}',false)`); err != nil {
		t.Fatal(err)
	}

	payload := []byte(`{"accounts":["11111111-1111-1111-1111-111111111111","22222222-2222-2222-2222-222222222222","33333333-3333-3333-3333-333333333333","22222222-2222-2222-2222-222222222222","not-a-uuid"]}`)
	w := call(key, payload)
	if w.Code != http.StatusOK || strings.TrimSpace(w.Body.String()) != `{"enrolled":2}` {
		t.Fatalf("first enroll = %d: %s", w.Code, w.Body.String())
	}

	// Idempotent re-run reports 0 new rows and preserves existing admin role and welcome flag.
	if w2 := call(key, payload); w2.Code != http.StatusOK || strings.TrimSpace(w2.Body.String()) != `{"enrolled":0}` {
		t.Fatalf("second enroll = %d: %s", w2.Code, w2.Body.String())
	}
	var roles []string
	var welcome bool
	if err := s.Svc.Store.QueryRow(t.Context(), `SELECT roles, welcome_pending FROM community_members WHERE account='11111111-1111-1111-1111-111111111111'`).Scan(&roles, &welcome); err != nil {
		t.Fatal(err)
	}
	if len(roles) != 1 || roles[0] != "admin" || welcome {
		t.Fatalf("existing member overwritten: roles=%v welcome=%v", roles, welcome)
	}

	s.Svc.CommunityPaused = true
	if w3 := call(key, []byte(`{"accounts":["44444444-4444-4444-4444-444444444444"]}`)); w3.Code != http.StatusOK || strings.TrimSpace(w3.Body.String()) != `{"enrolled":0}` {
		t.Fatalf("paused enroll = %d: %s", w3.Code, w3.Body.String())
	}
}
