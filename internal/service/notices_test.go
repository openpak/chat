package service

import (
	"context"
	"os"
	"strconv"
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
			if err = s.recordAssessment(ctx, strconv.FormatInt(post, 10), author, "warning_review", "spam", sent); err != nil {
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
}
