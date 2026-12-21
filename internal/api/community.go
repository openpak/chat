package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"openpak/chat/internal/service"
)

func (s *Server) community(w http.ResponseWriter, r *http.Request) {
	if !s.CommunityEnabled {
		http.NotFound(w, r)
		return
	}
	var c service.Command
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 6<<20))
	dec.DisallowUnknownFields()
	if dec.Decode(&c) != nil {
		jsonOut(w, 400, map[string]string{"error": "invalid command"})
		return
	}
	c.Enroll = r.Header.Get("X-Community-Enroll") == "member"
	v, err := s.Svc.Community(r.Context(), r.PathValue("account"), c)
	if errors.Is(err, service.ErrCommunity) {
		jsonOut(w, 403, map[string]string{"error": "action unavailable"})
		return
	}
	if err != nil {
		jsonOut(w, 503, map[string]string{"error": "community unavailable"})
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	// Attribute moderation, blocks, limits and retries to the human actor.
	// Project the public identity only after those checks have run.
	for i, p := range v.Posts {
		if p.AsPakka {
			v.Posts[i].Author = s.pakkaAccountID()
		}
	}
	jsonOut(w, 200, v)
}

func (s *Server) staffRoles(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	if !s.CommunityEnabled {
		http.NotFound(w, r)
		return
	}
	roles, err := s.Svc.StaffRoles(r.Context())
	if err != nil {
		jsonOut(w, 503, map[string]string{"error": "staff directory unavailable"})
		return
	}
	jsonOut(w, 200, roles)
}

func (s *Server) communityRoster(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	if !s.CommunityEnabled {
		http.NotFound(w, r)
		return
	}
	roster, err := s.Svc.CommunityRoster(r.Context())
	if err != nil {
		jsonOut(w, 503, map[string]string{"error": "member directory unavailable"})
		return
	}
	jsonOut(w, 200, roster)
}

func (s *Server) enrollCommunity(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	if !s.CommunityEnabled {
		http.NotFound(w, r)
		return
	}
	var in struct {
		Accounts []string `json:"accounts"`
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&in) != nil || len(in.Accounts) > 1000 {
		jsonOut(w, 400, map[string]string{"error": "invalid enroll request"})
		return
	}
	n, err := s.Svc.EnrollCommunityMembers(r.Context(), in.Accounts)
	if err != nil {
		jsonOut(w, 503, map[string]string{"error": "enroll unavailable"})
		return
	}
	jsonOut(w, 200, map[string]any{"enrolled": n})
}

func (s *Server) memberModeration(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	if !s.CommunityEnabled {
		http.NotFound(w, r)
		return
	}
	info, err := s.Svc.MemberModeration(r.Context(), r.PathValue("account"))
	if err != nil {
		failWith(w, err)
		return
	}
	jsonOut(w, 200, info)
}

func (s *Server) moderateMember(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	if !s.CommunityEnabled {
		http.NotFound(w, r)
		return
	}
	var in struct {
		Actor  string `json:"actor"`
		Action string `json:"action"`
		Hours  int    `json:"hours"`
		Reason string `json:"reason"`
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&in) != nil {
		jsonOut(w, 400, map[string]string{"error": "invalid moderation payload"})
		return
	}
	info, err := s.Svc.ModerateMember(r.Context(), in.Actor, r.PathValue("account"), in.Action, in.Hours, in.Reason)
	switch {
	case errors.Is(err, service.ErrForbiddenMod):
		jsonOut(w, 403, map[string]string{"error": "moderation forbidden"})
	case errors.Is(err, service.ErrInvalidMod):
		jsonOut(w, 400, map[string]string{"error": "invalid moderation action or reason"})
	case err != nil:
		failWith(w, err)
	default:
		jsonOut(w, 200, info)
	}
}
