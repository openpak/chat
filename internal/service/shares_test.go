package service

import (
	"fmt"
	"openpak/chat/internal/store"
	"os"
	"testing"
)

func TestPostShare(t *testing.T) {
	if referenceID("note\nopenpak://post/12") != 12 || referenceID("no openpak://post/12") != 0 {
		t.Fatal("invalid link parsing")
	}
	url := os.Getenv("CHAT_POLICY_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("no isolated policy DB")
	}
	ctx := t.Context()
	pool, e := store.DB(ctx, url)
	if e != nil {
		t.Fatal(e)
	}
	defer pool.Close()
	const id = "55555555-5555-5555-5555-555555555555"
	if _, e = pool.Exec(ctx, `INSERT INTO community_members(account) VALUES($1)`, id); e != nil {
		t.Fatal(e)
	}
	defer pool.Exec(ctx, `DELETE FROM community_members WHERE account=$1`, id)
	s := Service{Store: pool}
	v, e := s.Community(ctx, id, Command{Action: "send", Body: "Original", Channel: "english", Nonce: "share-source"})
	if e != nil {
		t.Fatal(e)
	}
	ref := v.Posts[len(v.Posts)-1].ID
	msg := Command{Action: "send", Body: fmt.Sprintf("See this\nopenpak://post/%d", ref), Channel: "minecraft", Nonce: "share-dest"}
	v, e = s.Community(ctx, id, msg)
	if e != nil || v.Previews[ref].Excerpt != "Original" {
		t.Fatal(e, v.Previews)
	}
	tx, e := pool.Begin(ctx)
	if e != nil {
		t.Fatal(e)
	}
	hidden, e := s.previews(ctx, tx, id, nil, nil, []int64{ref})
	tx.Rollback(ctx)
	if e != nil || len(hidden) > 0 {
		t.Fatal("hidden preview")
	}
	_, e = s.Community(ctx, id, Command{Action: "remove", Channel: "english", Post: ref})
	if e != nil {
		t.Fatal(e)
	}
	v, e = s.Community(ctx, id, Command{Action: "list", Channel: "minecraft"})
	if e != nil || len(v.Previews) > 0 {
		t.Fatal("removed preview")
	}
	if _, e = s.Community(ctx, id, msg); e != ErrCommunity {
		t.Fatal("reshare removed", e)
	}
}
