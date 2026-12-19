package service

import (
	"context"
	"encoding/json"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"openpak/chat/internal/store"
)

func TestLadder(t *testing.T) {
	var l ladder
	start := time.Now().UTC()
	for i := 1; i <= 27; i++ {
		count, h, urgent := l.add(start.Add(time.Duration(i)*8*time.Hour), 24)
		want := 0
		if i%3 == 0 {
			want = 1
		}
		if i%9 == 0 {
			want = 24
		}
		if count != (i-1)%3+1 || h != want || urgent != (i == 27) {
			t.Fatalf("step %d: %d %d %v", i, count, h, urgent)
		}
	}
	l = ladder{}
	l.add(start, 24)
	if n, _, _ := l.add(start.AddDate(0, 0, 14), 24); n != 1 {
		t.Fatal("expired warning counted")
	}
}

func TestReplayPiracyBanAndMonitorPayload(t *testing.T) {
	start := time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)
	l, until := replayNotices([]struct {
		At    time.Time
		Hours int
	}{
		{At: start, Hours: piracyBanHours},
		{At: start.Add(time.Hour), Hours: 1},
	})
	if len(l.warnings) != 1 || !until.Equal(start.Add(time.Duration(piracyBanHours)*time.Hour)) {
		t.Fatalf("piracy ban replay: warnings=%d until=%v", len(l.warnings), until)
	}
	_, lifted := replayNotices(nil)
	if !lifted.IsZero() {
		t.Fatalf("expected zero until after reversal, got %v", lifted)
	}

	raw, err := buildCommunityAssessPayload("10", "english", "u1", "msg", "game.nsp", start, []recentPost{
		{AuthorID: "u2", Content: "prior", Attachments: []string{"info.txt"}, Timestamp: start.Add(-time.Minute)},
	})
	if err != nil {
		t.Fatal(err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatal(err)
	}
	if _, ok := decoded["attachments"]; !ok {
		t.Fatalf("missing attachments in payload: %s", raw)
	}
	if _, ok := decoded["recent"]; !ok {
		t.Fatalf("missing recent context in payload: %s", raw)
	}

	ack, err := parseCommunityAck(strings.NewReader(`{"decision":"urgent","category":"piracy","remove":true,"ban":true}`))
	if err != nil || ack.Decision != "urgent" || ack.Category != "piracy" || !ack.Remove || !ack.Ban {
		t.Fatalf("ack = %+v err=%v", ack, err)
	}
}
func TestPrivateWarningAndAppeal(t *testing.T) {
	url := os.Getenv("CHAT_POLICY_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("no test database")
	}
	ctx := context.Background()
	pool, err := store.DB(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	const author = "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa"
	const reviewer = "bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb"
	cleanup := func() {
		_, _ = pool.Exec(ctx, "DELETE FROM community_members WHERE account=$1 OR account=$2", author, reviewer)
	}
	cleanup()
	defer cleanup()
	_, err = pool.Exec(ctx, "INSERT INTO community_members(account,roles) VALUES($1,'{}'),($2,'{moderator}')", author, reviewer)
	if err != nil {
		t.Fatal(err)
	}
	s := Service{Store: pool, WarningStart: time.Now().Add(-time.Hour)}
	var post int64
	for i := 0; i < 3; i++ {
		if i > 0 {
			if _, err = pool.Exec(ctx, "UPDATE community_members SET last_incident=now()-interval '10 minutes' WHERE account=$1", author); err != nil {
				t.Fatal(err)
			}
		}
		var sent time.Time
		err = pool.QueryRow(ctx, `INSERT INTO community_posts(author,channel,body,nonce) VALUES($1,'english','fixture',$2) RETURNING id,created`, author, strconv.Itoa(i)).Scan(&post, &sent)
		if err != nil {
			t.Fatal(err)
		}
		for j := 0; j < 2; j++ {
			if err = s.recordAssessment(ctx, strconv.FormatInt(post, 10), "english", author, "warning_review", "spam", false, false, sent); err != nil {
				t.Fatal(err)
			}
		}
	}
	v, err := s.Community(ctx, author, Command{Action: "appeal", Post: post})
	if err != nil || len(v.Notices) != 3 || v.Notices[0].Until == nil || v.Notices[0].Status != "appealed" {
		t.Fatal(v, err)
	}
	if _, err = s.Community(ctx, author, Command{Action: "reverse", Post: post}); err == nil {
		t.Fatal("self reversal")
	}
	var appealCheck Snapshot
	txCheck, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err = cases(ctx, txCheck, reviewer, Command{Action: "queue", Channel: "english"}, true, &appealCheck); err != nil {
		_ = txCheck.Rollback(ctx)
		t.Fatal(err)
	}
	_ = txCheck.Rollback(ctx)
	if len(appealCheck.Appeals) != 1 || appealCheck.Appeals[0].Author != author || appealCheck.Appeals[0].PostBody != "fixture" {
		t.Fatalf("unexpected moderator appeal queue: appeals=%+v", appealCheck.Appeals)
	}
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if err = cases(ctx, tx, reviewer, Command{Action: "reverse", Channel: "english", Post: post}, true, &v); err != nil {
		t.Fatal(err)
	}
	if err = tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	v, err = s.Community(ctx, author, Command{})
	if err != nil || v.Notices[0].Status != "reversed" {
		t.Fatal(v, err)
	}
	for _, ch := range v.Channels {
		if ch.Name == "english" && !ch.Write {
			t.Fatal("restriction not lifted")
		}
	}

	// Piracy request removes post + warns; repeat piracy removes + bans; reversal lifts restriction.
	if _, err = pool.Exec(ctx, "UPDATE community_members SET last_incident=now()-interval '10 minutes' WHERE account=$1", author); err != nil {
		t.Fatal(err)
	}
	var p1, p2 int64
	var t1, t2 time.Time
	if err = pool.QueryRow(ctx, `INSERT INTO community_posts(author,channel,body,nonce) VALUES($1,'english','piracy 1','p1') RETURNING id,created`, author).Scan(&p1, &t1); err != nil {
		t.Fatal(err)
	}
	if err = s.recordAssessment(ctx, strconv.FormatInt(p1, 10), "english", author, "warning_review", "piracy", true, false, t1); err != nil {
		t.Fatal(err)
	}
	var p1Removed bool
	if err = pool.QueryRow(ctx, `SELECT removed FROM community_posts WHERE id=$1`, p1).Scan(&p1Removed); err != nil || !p1Removed {
		t.Fatalf("expected p1 removed: removed=%v err=%v", p1Removed, err)
	}
	if _, err = pool.Exec(ctx, "UPDATE community_members SET last_incident=now()-interval '10 minutes' WHERE account=$1", author); err != nil {
		t.Fatal(err)
	}
	if err = pool.QueryRow(ctx, `INSERT INTO community_posts(author,channel,body,nonce) VALUES($1,'english','piracy 2','p2') RETURNING id,created`, author).Scan(&p2, &t2); err != nil {
		t.Fatal(err)
	}
	if err = s.recordAssessment(ctx, strconv.FormatInt(p2, 10), "english", author, "warning_review", "piracy", true, false, t2); err != nil {
		t.Fatal(err)
	}
	if _, err = s.Community(ctx, author, Command{Action: "appeal", Post: p2}); err != nil {
		t.Fatal(err)
	}
	tx2, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx2.Rollback(ctx)
	if err = cases(ctx, tx2, reviewer, Command{Action: "reverse", Channel: "english", Post: p2}, true, &v); err != nil {
		t.Fatal(err)
	}
	if err = tx2.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	v, err = s.Community(ctx, author, Command{})
	if err != nil {
		t.Fatal(err)
	}
	for _, ch := range v.Channels {
		if ch.Name == "english" && !ch.Write {
			t.Fatal("piracy restriction not lifted on reversal")
		}
	}
}
