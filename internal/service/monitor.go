package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5"
)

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
	var id, room, author, body string
	var at time.Time
	// A short claim instead of holding a transaction while Pakka evaluates.
	err := s.Store.QueryRow(ctx, `UPDATE community_posts SET assess_after=now()+interval '2 minutes'
 WHERE id=(SELECT id FROM community_posts WHERE NOT screened AND NOT removed
 AND (assess_after IS NULL OR assess_after<now()) ORDER BY id LIMIT 1 FOR UPDATE SKIP LOCKED)
 RETURNING id::text,channel,author::text,body,created`).Scan(&id, &room, &author, &body, &at)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	data, err := json.Marshal(map[string]any{"source": "openpak-chat", "message_id": id, "room_id": room, "author_id": author, "content": body, "timestamp": at})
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
	var ack struct{ Decision, Category string }
	if res.StatusCode != 200 || json.NewDecoder(res.Body).Decode(&ack) != nil {
		return false, errors.New("Pakka assessment unavailable")
	}
	switch ack.Decision {
	case "clear":
		ack.Decision = ""
	case "review", "urgent", "warning_review":
	default:
		return false, errors.New("unknown Pakka decision")
	}
	return true, s.recordAssessment(ctx, id, author, ack.Decision, ack.Category, at)
}
