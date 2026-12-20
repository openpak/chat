package api

import (
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// DefaultPakkaAccountID is the canonical PakkaOfficial account UUID used when
// publishing official Help forum problem entries via X-Publish-Key.
const DefaultPakkaAccountID = "5904a05f-bd4e-4bb6-ac01-444247624e29"

var (
	helpEntryKeyRE = regexp.MustCompile("^[a-z0-9][a-z0-9-]{2,80}$")
	helpUUIDRE     = regexp.MustCompile("^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$")
)

type helpForumEntryRequest struct {
	Channel string `json:"channel"`
	Key     string `json:"key"`
	Body    string `json:"body"`
	Pin     bool   `json:"pin"`
}

type helpForumEntry struct {
	ID       int64     `json:"id"`
	Channel  string    `json:"channel"`
	Key      string    `json:"key,omitempty"`
	Body     string    `json:"body"`
	Pinned   bool      `json:"pinned"`
	Official bool      `json:"official"`
	Replies  int       `json:"replies"`
	Created  time.Time `json:"created"`
}

func (s *Server) validPublishKey(r *http.Request) bool {
	return s.CommunityEnabled &&
		s.PublishKey != "" &&
		s.PublishKey != s.Key &&
		subtle.ConstantTimeCompare([]byte(s.PublishKey), []byte(r.Header.Get("X-Publish-Key"))) == 1
}

func (s *Server) pakkaAccountID() string {
	id := strings.TrimSpace(s.PakkaAccountID)
	if helpUUIDRE.MatchString(id) {
		return id
	}
	return DefaultPakkaAccountID
}

// listHelpForumEntries returns public root topics from localized Help forum
// channels (category='support', public, writable, excluding bugs/suggestions).
// Strictly scoped to X-Publish-Key: never exposes private rooms, user IDs, or
// attachments.
func (s *Server) listHelpForumEntries(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !s.validPublishKey(r) {
		http.NotFound(w, r)
		return
	}
	ctx := r.Context()
	rows, err := s.Svc.Store.Query(ctx, `SELECT slug FROM community_channels
 WHERE category='support' AND cardinality(audience)=0 AND NOT readonly AND slug NOT IN ('bugs','suggestions')
 ORDER BY slug='help' DESC, slug`)
	if err != nil {
		http.Error(w, "Unavailable", 503)
		return
	}
	defer rows.Close()
	channels := []string{}
	allowed := map[string]bool{}
	for rows.Next() {
		var slug string
		if err := rows.Scan(&slug); err != nil {
			http.Error(w, "Unavailable", 503)
			return
		}
		channels = append(channels, slug)
		allowed[slug] = true
	}
	if err := rows.Err(); err != nil {
		http.Error(w, "Unavailable", 503)
		return
	}

	filterChannel := strings.TrimSpace(r.URL.Query().Get("channel"))
	if filterChannel != "" && !allowed[filterChannel] {
		http.Error(w, "Invalid help channel", 400)
		return
	}
	limit := 200
	if raw := strings.TrimSpace(r.URL.Query().Get("limit")); raw != "" {
		n, convErr := strconv.Atoi(raw)
		if convErr != nil || n < 1 || n > 500 {
			http.Error(w, "Invalid limit", 400)
			return
		}
		limit = n
	}

	targetChannels := channels
	if filterChannel != "" {
		targetChannels = []string{filterChannel}
	}
	if len(targetChannels) == 0 {
		jsonOut(w, 200, map[string]any{"channels": channels, "entries": []helpForumEntry{}})
		return
	}

	pakkaID := s.pakkaAccountID()
	postRows, err := s.Svc.Store.Query(ctx, `SELECT p.id, p.channel, p.author::text, p.nonce, p.body, p.pinned, p.created,
 (SELECT count(*) FROM community_posts r WHERE r.reply=p.id AND NOT r.removed AND (r.expires IS NULL OR r.expires>now()))
 FROM community_posts p
 WHERE p.channel=ANY($1) AND p.reply IS NULL AND NOT p.removed AND (p.expires IS NULL OR p.expires>now())
 ORDER BY p.pinned DESC, p.id DESC LIMIT $2`, targetChannels, limit)
	if err != nil {
		http.Error(w, "Unavailable", 503)
		return
	}
	defer postRows.Close()

	entries := []helpForumEntry{}
	for postRows.Next() {
		var e helpForumEntry
		var author, nonce string
		if err := postRows.Scan(&e.ID, &e.Channel, &author, &nonce, &e.Body, &e.Pinned, &e.Created, &e.Replies); err != nil {
			http.Error(w, "Unavailable", 503)
			return
		}
		e.Official = strings.EqualFold(author, pakkaID)
		if e.Official {
			prefix := "help:" + e.Channel + ":"
			if key, ok := strings.CutPrefix(nonce, prefix); ok {
				e.Key = key
			}
		}
		entries = append(entries, e)
	}
	if err := postRows.Err(); err != nil {
		http.Error(w, "Unavailable", 503)
		return
	}
	jsonOut(w, 200, map[string]any{"channels": channels, "entries": entries})
}

// upsertHelpForumEntry idempotently creates or updates an official Pakka
// troubleshooting topic in one public Help forum language channel.
func (s *Server) upsertHelpForumEntry(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !s.validPublishKey(r) {
		http.NotFound(w, r)
		return
	}
	var req helpForumEntryRequest
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16384))
	dec.DisallowUnknownFields()
	if dec.Decode(&req) != nil || dec.Decode(&struct{}{}) != io.EOF {
		http.Error(w, "Invalid help entry", 400)
		return
	}
	req.Channel = strings.TrimSpace(req.Channel)
	req.Key = strings.TrimSpace(req.Key)
	req.Body = strings.TrimSpace(req.Body)
	if req.Channel == "" || !helpEntryKeyRE.MatchString(req.Key) || req.Body == "" || len(req.Body) > 4000 {
		http.Error(w, "Invalid help entry", 400)
		return
	}

	ctx := r.Context()
	tx, err := s.Svc.Store.Begin(ctx)
	if err != nil {
		http.Error(w, "Unavailable", 503)
		return
	}
	defer tx.Rollback(ctx)

	var validChannel bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS(
 SELECT 1 FROM community_channels
 WHERE slug=$1 AND category='support' AND cardinality(audience)=0 AND NOT readonly AND slug NOT IN ('bugs','suggestions')
)`, req.Channel).Scan(&validChannel); err != nil {
		http.Error(w, "Unavailable", 503)
		return
	}
	if !validChannel {
		http.Error(w, "Invalid help channel", 400)
		return
	}

	pakkaID := s.pakkaAccountID()
	if _, err := tx.Exec(ctx, `INSERT INTO community_members(account,roles,welcome_pending) VALUES($1,'{}',false) ON CONFLICT (account) DO NOTHING`, pakkaID); err != nil {
		http.Error(w, "Unavailable", 503)
		return
	}

	nonce := "help:" + req.Channel + ":" + req.Key
	var id int64
	var existingBody string
	var existingPinned, existingRemoved bool
	err = tx.QueryRow(ctx, `SELECT id, body, pinned, removed FROM community_posts WHERE author=$1 AND nonce=$2 AND channel=$3 FOR UPDATE`,
		pakkaID, nonce, req.Channel).Scan(&id, &existingBody, &existingPinned, &existingRemoved)
	created := false
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		if err := tx.QueryRow(ctx, `INSERT INTO community_posts(channel,author,body,nonce,screened,pinned)
 VALUES($1,$2,$3,$4,true,$5) RETURNING id`, req.Channel, pakkaID, req.Body, nonce, req.Pin).Scan(&id); err != nil {
			http.Error(w, "Unavailable", 503)
			return
		}
		created = true
	case err != nil:
		http.Error(w, "Unavailable", 503)
		return
	default:
		if existingBody != req.Body || existingPinned != req.Pin || existingRemoved {
			if _, err := tx.Exec(ctx, `UPDATE community_posts SET body=$2, pinned=$3, removed=false, screened=true WHERE id=$1`,
				id, req.Body, req.Pin); err != nil {
				http.Error(w, "Unavailable", 503)
				return
			}
		}
	}

	if err := tx.Commit(ctx); err != nil {
		http.Error(w, "Unavailable", 503)
		return
	}
	jsonOut(w, 200, map[string]any{
		"id":      id,
		"channel": req.Channel,
		"key":     req.Key,
		"created": created,
	})
}
