package api

import (
	"net/http"
	"net/http/httptest"
	"openpak/chat/internal/service"
	"testing"
)

func TestCalendarPublisherAccess(t *testing.T) {
	s := &Server{Key: "internal", PublishKey: "publish", Svc: &service.Service{}}
	mux := http.NewServeMux()
	s.Register(mux)
	check := func(k string, code int) {
		t.Helper()
		r := httptest.NewRequest("GET", "/internal/community/calendar", nil)
		r.Header.Set("X-Publish-Key", k)
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		if w.Code != code || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatal(w.Code)
		}
	}
	check("publish", 404)
	s.CommunityEnabled = true
	check("internal", 404)
	check("", 404)
	check("publish", 503)
	s.PublishKey = s.Key
	check("internal", 404)
}
