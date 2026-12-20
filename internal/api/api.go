// Package api is chat's internal HTTP surface for the website (and through it
// the phone app). Same rules as the gRPC surface; JSON over it. The caller
// (the website) has already decided who the account is.
//
//	GET  /internal/accounts/{account}/conversations            one row per peer, newest first
//	GET  /internal/accounts/{account}/messages/{peer}?after=&limit=   history, oldest first
//	POST /internal/accounts/{account}/messages/{peer}          {"body","kind","dedup_key"} -> 201
//	GET  /internal/messages/{id}                               one message
//	DELETE /internal/accounts/{account}/messages               account erasure: every message to or from it -> 200 {"deleted":n,"title_messages_deleted":m}
//	POST/GET /internal/titles/{title}/messages[...]            title messages (title.go)
//	GET  /healthz
package api

import (
	"crypto/subtle"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"openpak/chat/internal/service"
	"openpak/chat/internal/store"
)

type Server struct {
	PublishKey       string
	PakkaAccountID   string
	CommunityEnabled bool
	Svc              *service.Service
	Key              string
}

func (s *Server) Register(mux *http.ServeMux) {
	a := func(pattern string, h http.HandlerFunc) { mux.HandleFunc(pattern, s.auth(h)) }
	a("GET /internal/accounts/{account}/conversations", s.conversations)
	a("GET /internal/accounts/{account}/messages/{peer}", s.history)
	a("POST /internal/accounts/{account}/messages/{peer}", s.send)
	a("POST /internal/accounts/{account}/messages/{peer}/{id}", s.change)
	a("POST /internal/accounts/{account}/read/{peer}", s.read)
	a("GET /internal/messages/{id}", s.message)
	a("DELETE /internal/accounts/{account}/messages", s.eraseAccount)
	a("POST /internal/accounts/{account}/groups", s.groups)
	a("POST /internal/accounts/{account}/community", s.community)
	a("GET /internal/community/staff-roles", s.staffRoles)
	a("GET /internal/community/roster", s.communityRoster)
	a("POST /internal/community/enroll", s.enrollCommunity)
	a("GET /internal/community/members/{account}", s.memberModeration)
	a("POST /internal/community/members/{account}/moderate", s.moderateMember)
	mux.HandleFunc("POST /internal/community/announcements", s.publishAnnouncement)
	mux.HandleFunc("GET /internal/community/calendar", s.publicCalendar)
	mux.HandleFunc("GET /internal/community/help-entries", s.listHelpForumEntries)
	mux.HandleFunc("POST /internal/community/help-entries", s.upsertHelpForumEntry)
	s.registerTitle(a)
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(200) })
}

func (s *Server) auth(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if s.Key == "" || subtle.ConstantTimeCompare([]byte(r.Header.Get("X-Internal-Key")), []byte(s.Key)) != 1 {
			jsonOut(w, http.StatusUnauthorized, map[string]any{"error": "internal key"})
			return
		}
		h(w, r)
	}
}

func jsonOut(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

type messageJSON struct {
	Filename           string   `json:"filename,omitempty"`
	ReplyTo            int64    `json:"reply_to,omitempty"`
	Pinned             bool     `json:"pinned,omitempty"`
	Unread             bool     `json:"unread,omitempty"`
	Revision           int64    `json:"revision,omitempty"`
	Edited             bool     `json:"edited,omitempty"`
	Deleted            bool     `json:"deleted,omitempty"`
	SenderReactions    []string `json:"sender_reactions,omitempty"`
	RecipientReactions []string `json:"recipient_reactions,omitempty"`
	SenderReaction     string   `json:"sender_reaction,omitempty"`
	RecipientReaction  string   `json:"recipient_reaction,omitempty"`
	ID                 int64    `json:"id"`
	From               string   `json:"from_account"`
	To                 string   `json:"to_account"`
	Kind               string   `json:"kind"`
	Body               string   `json:"body"`
	SentAtUnix         int64    `json:"sent_at_unix"`
}

func messageOf(m store.Message) messageJSON {
	sender, _, _ := strings.Cut(m.SenderReaction, " ")
	recipient, _, _ := strings.Cut(m.RecipientReaction, " ")
	return messageJSON{SenderReactions: strings.Fields(m.SenderReaction), RecipientReactions: strings.Fields(m.RecipientReaction), Filename: m.Filename, ReplyTo: m.ReplyTo, Pinned: m.Pinned, Unread: m.Unread, Revision: max(m.ID, m.Revision), Edited: m.Edited, Deleted: m.Deleted, SenderReaction: sender, RecipientReaction: recipient, ID: m.ID, From: m.FromAccount, To: m.ToAccount, Kind: m.Kind, Body: m.Body, SentAtUnix: m.SentAt.Unix()}
}

func failWith(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, service.ErrNotAllowed):
		jsonOut(w, http.StatusForbidden, map[string]any{"error": "only friends can talk"})
	case errors.Is(err, service.ErrEmptyBody):
		jsonOut(w, http.StatusBadRequest, map[string]any{"error": "empty message"})
	case errors.Is(err, service.ErrTooLarge):
		jsonOut(w, http.StatusRequestEntityTooLarge, map[string]any{"error": "message too large"})
	case errors.Is(err, service.ErrBadAccount):
		jsonOut(w, http.StatusBadRequest, map[string]any{"error": "account ids are UUIDs"})
	case errors.Is(err, service.ErrSameTalker):
		jsonOut(w, http.StatusBadRequest, map[string]any{"error": "a message needs two accounts"})
	case errors.Is(err, store.ErrNotFound):
		jsonOut(w, http.StatusNotFound, map[string]any{"error": "not found"})
	case errors.Is(err, store.ErrUnknownKind):
		jsonOut(w, http.StatusBadRequest, map[string]any{"error": "unknown kind"})
	default:
		jsonOut(w, http.StatusBadGateway, map[string]any{"error": "chat service error"})
	}
}

func (s *Server) conversations(w http.ResponseWriter, r *http.Request) {
	cs, err := s.Svc.Conversations(r.Context(), r.PathValue("account"))
	if err != nil {
		failWith(w, err)
		return
	}
	out := []map[string]any{}
	for _, c := range cs {
		out = append(out, map[string]any{"peer": c.Peer, "unread": c.Unread, "newest": messageOf(c.Newest)})
	}
	jsonOut(w, 200, map[string]any{"conversations": out})
}

func (s *Server) history(w http.ResponseWriter, r *http.Request) {
	after, _ := strconv.ParseInt(r.URL.Query().Get("after"), 10, 64)
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	ms, err := s.Svc.History(r.Context(), r.PathValue("account"), r.PathValue("peer"), after, int32(limit), r.URL.Query().Get("sync") == "1")
	if err != nil {
		failWith(w, err)
		return
	}
	out := []messageJSON{}
	for _, m := range ms {
		out = append(out, messageOf(m))
	}
	jsonOut(w, 200, map[string]any{"messages": out})
}

func (s *Server) send(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Filename   string `json:"filename,omitempty"`
		Attachment []byte `json:"attachment,omitempty"`
		Body       string `json:"body"`
		Kind       string `json:"kind"`
		DedupKey   string `json:"dedup_key"`
		ReplyTo    int64  `json:"reply_to"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 6<<20)).Decode(&in); err != nil {
		jsonOut(w, http.StatusBadRequest, map[string]any{"error": "invalid JSON"})
		return
	}
	m, dup, err := s.Svc.SendFile(r.Context(), r.PathValue("account"), r.PathValue("peer"), in.Kind, in.Body, in.DedupKey, in.ReplyTo, in.Filename, in.Attachment)
	if err != nil {
		failWith(w, err)
		return
	}
	code := http.StatusCreated
	if dup {
		code = 200
	}
	jsonOut(w, code, map[string]any{"message": messageOf(m), "duplicate": dup})
}

func (s *Server) message(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	m, err := s.Svc.Message(r.Context(), id)
	if err != nil {
		failWith(w, err)
		return
	}
	jsonOut(w, 200, messageOf(m))
}

// eraseAccount is the account-erasure finaliser's call once the deletion
// grace period is over; nothing user-facing reaches it. A repeat is a 200.
func (s *Server) eraseAccount(w http.ResponseWriter, r *http.Request) {
	n, tn, err := s.Svc.EraseAccount(r.Context(), r.PathValue("account"))
	if err != nil {
		failWith(w, err)
		return
	}
	// "deleted" keeps its meaning (social messages); title messages count apart.
	jsonOut(w, 200, map[string]any{"deleted": n, "title_messages_deleted": tn})
}

func (s *Server) change(w http.ResponseWriter, r *http.Request) {
	var in struct{ Action, Value string }
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || json.NewDecoder(http.MaxBytesReader(w, r.Body, 6<<20)).Decode(&in) != nil {
		jsonOut(w, 400, map[string]string{"error": "invalid change"})
		return
	}
	m, err := s.Svc.Change(r.Context(), r.PathValue("account"), r.PathValue("peer"), id, in.Action, in.Value)
	if err != nil {
		failWith(w, err)
		return
	}
	jsonOut(w, 200, messageOf(m))
}

func (s *Server) read(w http.ResponseWriter, r *http.Request) {
	var in struct{ Through int64 }
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 128)).Decode(&in) != nil || in.Through < 1 {
		jsonOut(w, 400, map[string]string{"error": "invalid cursor"})
		return
	}
	if err := s.Svc.Read(r.Context(), r.PathValue("account"), r.PathValue("peer"), in.Through); err != nil {
		failWith(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) groups(w http.ResponseWriter, r *http.Request) {
	var c service.GroupCommand
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 6<<20)).Decode(&c) != nil {
		jsonOut(w, 400, map[string]string{"error": "invalid command"})
		return
	}
	result, err := s.Svc.Group(r.Context(), r.PathValue("account"), c)
	if errors.Is(err, service.ErrGroup) {
		jsonOut(w, 403, map[string]string{"error": "group unavailable"})
		return
	}
	if err != nil {
		failWith(w, err)
		return
	}
	jsonOut(w, 200, result)
}
