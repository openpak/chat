package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
)

type recentPost struct {
	AuthorID    string    `json:"author_id"`
	Content     string    `json:"content"`
	Attachments []string  `json:"attachments,omitempty"`
	Timestamp   time.Time `json:"timestamp"`
}

type communityAck struct {
	Decision string `json:"decision"`
	Category string `json:"category"`
	Remove   bool   `json:"remove"`
	Ban      bool   `json:"ban"`
}

func buildCommunityAssessPayload(id, room, author, body, filename string, at time.Time, recent []recentPost) ([]byte, error) {
	payload := map[string]any{
		"source":     "openpak-chat",
		"message_id": id,
		"room_id":    room,
		"author_id":  author,
		"content":    body,
		"timestamp":  at,
	}
	if filename != "" {
		payload["attachments"] = []string{filename}
	}
	if len(recent) > 0 {
		payload["recent"] = recent
	}
	return json.Marshal(payload)
}

func parseCommunityAck(r io.Reader) (communityAck, error) {
	var ack communityAck
	if err := json.NewDecoder(r).Decode(&ack); err != nil {
		return communityAck{}, errors.New("Pakka assessment unavailable")
	}
	switch ack.Decision {
	case "clear":
		ack.Decision = ""
	case "review", "urgent", "warning_review":
	default:
		return communityAck{}, errors.New("unknown Pakka decision")
	}
	return ack, nil
}

// Monitor sends only Community posts. A restart retries unacknowledged
// submissions under the original message ID. DMs never enter this queue.
func (s *Service) Monitor(ctx context.Context, url, key string) {
	delay := time.Second
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(delay):
		}
		ok, err := s.screenNext(ctx, url, key)
		switch {
		case err != nil:
			delay = min(30*time.Second, max(time.Second, delay*2))
		case !ok:
			delay = time.Second
		default:
			delay = 25 * time.Millisecond
		}
	}
}

func (s *Service) screenNext(ctx context.Context, url, key string) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, 115*time.Second)
	defer cancel()
	var id, room, author, body, filename string
	var at time.Time
	// A short claim instead of holding a transaction while Pakka evaluates.
	err := s.Store.QueryRow(ctx, `UPDATE community_posts SET assess_after=now()+interval '2 minutes'
 WHERE id=(SELECT id FROM community_posts WHERE NOT screened AND NOT removed
 AND (assess_after IS NULL OR assess_after<now()) ORDER BY id LIMIT 1 FOR UPDATE SKIP LOCKED)
 RETURNING id::text,channel,author::text,body,created,filename`).Scan(&id, &room, &author, &body, &at, &filename)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	rows, err := s.Store.Query(ctx, `SELECT author::text,body,filename,created FROM community_posts
 WHERE channel=$1 AND id<$2::text::bigint AND NOT removed ORDER BY id DESC LIMIT 8`, room, id)
	if err != nil {
		return false, err
	}
	var recent []recentPost
	for rows.Next() {
		var r recentPost
		var rFile string
		if scanErr := rows.Scan(&r.AuthorID, &r.Content, &rFile, &r.Timestamp); scanErr != nil {
			rows.Close()
			return false, scanErr
		}
		if rFile != "" {
			r.Attachments = []string{rFile}
		}
		recent = append(recent, r)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return false, err
	}
	slices.Reverse(recent)
	data, err := buildCommunityAssessPayload(id, room, author, body, filename, at, recent)
	if err != nil {
		return false, err
	}
	req, err := http.NewRequestWithContext(ctx, "POST", url+"/v1/moderation/community", bytes.NewReader(data))
	if err != nil {
		return false, err
	}
	req.Header.Set("X-Internal-Key", key)
	req.Header.Set("Content-Type", "application/json")
	client := http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := client.Do(req)
	if err != nil {
		return false, err
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return false, errors.New("Pakka assessment unavailable")
	}
	ack, err := parseCommunityAck(res.Body)
	if err != nil {
		return false, err
	}
	return true, s.recordAssessment(ctx, id, room, author, ack.Decision, ack.Category, ack.Remove, ack.Ban, at)
}
