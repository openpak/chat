package api

import (
	"crypto/subtle"
	"encoding/json"
	"io"
	"net/http"
	"openpak/chat/internal/service"
	"regexp"
	"strings"
	"time"
)

var announcementKey = regexp.MustCompile("^[a-z0-9][a-z0-9-]{2,63}$")

// This separate credential can only revise Pakka's public updates. It
// cannot read channels, access case evidence or impersonate members.
func (s *Server) publishAnnouncement(w http.ResponseWriter, r *http.Request) {
	if !s.CommunityEnabled || s.PublishKey == "" || s.PublishKey == s.Key || subtle.ConstantTimeCompare([]byte(s.PublishKey), []byte(r.Header.Get("X-Publish-Key"))) != 1 {
		http.NotFound(w, r)
		return
	}
	var a service.Announcement
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16384))
	d.DisallowUnknownFields()
	if d.Decode(&a) != nil || d.Decode(&struct{}{}) != io.EOF || !announcementKey.MatchString(a.Key) || a.Revision < 1 || a.Revision > 1000000 || len(a.Title) > 180 || len(a.Body) > 4000 || strings.TrimSpace(a.Title) == "" || strings.TrimSpace(a.Body) == "" {
		http.Error(w, "Invalid announcement", 400)
		return
	}
	tag, err := s.Svc.Store.Exec(r.Context(), `INSERT INTO community_announcements(key,revision,title,body)
 SELECT $1,$2,$3,$4 WHERE $2::integer=1 OR EXISTS(SELECT 1 FROM community_announcements WHERE key=$1)
 ON CONFLICT(key) DO UPDATE SET revision=excluded.revision,title=excluded.title,body=excluded.body,
 updated=CASE WHEN excluded.revision=community_announcements.revision THEN community_announcements.updated ELSE now() END
 WHERE excluded.revision=community_announcements.revision+1 OR
 (excluded.revision=community_announcements.revision AND excluded.title=community_announcements.title AND excluded.body=community_announcements.body)`, a.Key, a.Revision, a.Title, a.Body)
	if err != nil {
		http.Error(w, "Unavailable", 503)
		return
	}
	if tag.RowsAffected() != 1 {
		http.Error(w, "Conflicting revision", 409)
		return
	}
	jsonOut(w, 200, map[string]any{"key": a.Key, "revision": a.Revision})
}

func (s *Server) publicCalendar(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !s.CommunityEnabled || s.PublishKey == "" || s.PublishKey == s.Key || subtle.ConstantTimeCompare([]byte(s.PublishKey), []byte(r.Header.Get("X-Publish-Key"))) != 1 {
		http.NotFound(w, r)
		return
	}
	cal := s.Svc.Schedule.PublicCalendar(time.Now())
	if cal == nil || s.Svc.CommunityPaused {
		http.Error(w, "Calendar unavailable", 503)
		return
	}
	jsonOut(w, 200, cal)
}
