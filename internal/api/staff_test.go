package api_test

import (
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
