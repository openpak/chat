package api_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"openpak/chat/internal/service"
	"testing"
	"time"
)

func TestCommunity(t *testing.T) {
	s, core, _ := setup(t)
	ctx := context.Background()
	a := "11111111-1111-1111-1111-111111111111"
	b := "22222222-2222-2222-2222-222222222222"
	c := "33333333-3333-3333-3333-333333333333"
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := s.Svc.Store.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec("TRUNCATE community_members CASCADE")
	exec("INSERT INTO community_members(account,roles) VALUES($1,'{developer}'),($2,'{}'),($3,'{moderator}')", a, b, c)
	call := func(id string, cmd service.Command, denied bool) service.Snapshot {
		t.Helper()
		v, e := s.Svc.Community(ctx, id, cmd)
		if denied && !errors.Is(e, service.ErrCommunity) || !denied && e != nil {
			t.Fatalf("%+v: %v", cmd, e)
		}
		return v
	}
	call(a, service.Command{Channel: "development"}, false)
	call(b, service.Command{Channel: "development"}, true)
	call(a, service.Command{Channel: "staff"}, true)
	call(c, service.Command{Channel: "staff"}, false)
	cmd := service.Command{Action: "send", Nonce: "abcdef12", Body: "Race", Capacity: 2}
	call(a, cmd, true)
	cmd.Channel = "mario-kart"
	s.Svc.CommunityPaused = true
	call(a, cmd, true)
	call(b, service.Command{Channel: cmd.Channel}, false)
	s.Svc.CommunityPaused = false
	call(a, cmd, false)
	v := call(a, cmd, false)
	if len(v.Posts) != 1 || v.Posts[0].Players != 1 {
		t.Fatal(v)
	}
	id := v.Posts[0].ID
	join := service.Command{Action: "join", Channel: cmd.Channel, Post: id}
	results := make(chan error, 2)
	for _, player := range []string{b, c} {
		go func() { _, e := s.Svc.Community(ctx, player, join); results <- e }()
	}
	x, y := <-results, <-results
	if (x == nil) == (y == nil) || x != nil && !errors.Is(x, service.ErrCommunity) || y != nil && !errors.Is(y, service.ErrCommunity) {
		t.Fatal(x, y)
	}
	core.blocked = [][2]string{{b, a}}
	if len(call(b, service.Command{Channel: cmd.Channel}, false).Posts) != 0 {
		t.Fatal("blocked post")
	}
	for _, ch := range call(b, service.Command{}, false).Channels {
		if ch.Unread {
			t.Fatal("blocked author triggered an unread badge")
		}
	}
	call(b, join, true)
	core.blocked = nil
	readAll := call(b, service.Command{Action: "read_all"}, false)
	for _, ch := range readAll.Channels {
		if ch.Unread {
			t.Fatal("cursor did not advance")
		}
	}
	exec("UPDATE community_members SET roles='{admin}' WHERE account=$1", a)
	grant := service.Command{Action: "grant", Target: b, Role: "tester"}
	call(c, grant, true)
	call(a, grant, false)
	call(b, service.Command{Channel: "development"}, false)
	create := service.Command{Action: "create_private", Channel: "beta-test", Role: "tester"}
	exec("DELETE FROM community_channels WHERE slug='beta-test'")
	call(b, create, true)
	call(a, create, false)
	call(b, service.Command{Channel: create.Channel}, false)
	create.Action = "deny_role"
	call(a, create, true)
	create.Action = "allow_role"
	create.Role = "event-host"
	call(a, create, false)
	create.Action = "deny_role"
	create.Role = "tester"
	call(a, create, false)
	call(b, service.Command{Channel: create.Channel}, true)
	react := service.Command{Action: "like", Channel: cmd.Channel, Post: id}
	call(b, react, false)
	if call(b, react, false).Posts[0].Likes != 1 {
		t.Fatal("reaction duplicated")
	}
	react.Action = "pin"
	call(b, react, true)
	if !call(c, react, false).Posts[0].Pinned {
		t.Fatal("not pinned")
	}
	grant.Action = "revoke"
	call(a, grant, false)
	call(b, service.Command{Channel: "development"}, true)
	monitor := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/moderation/community" || r.Header.Get("X-Internal-Key") != "test-key" {
			t.Error("wrong moderation destination")
		}
		w.Write([]byte(`{"decision":"urgent"}`))
	}))
	defer monitor.Close()
	worker, stop := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() { defer close(done); s.Svc.Monitor(worker, monitor.URL, "test-key") }()
	defer func() { stop(); <-done }()
	until := time.Now().Add(10 * time.Second)
	for {
		snapshot := call(c, service.Command{Channel: cmd.Channel}, false)
		if snapshot.Posts[0].Review == "urgent" {
			break
		}
		if time.Now().After(until) {
			t.Fatal("no Pakka review")
		}
		time.Sleep(100 * time.Millisecond)
	}
	if call(b, service.Command{Channel: cmd.Channel}, false).Posts[0].Review != "" {
		t.Fatal("private moderation detail")
	}

	join.Action = "report"
	call(b, join, false)
	queue := service.Command{Action: "queue", Channel: cmd.Channel}
	call(b, queue, true)
	result := call(c, queue, false)
	if len(result.Posts) != 1 || !result.Posts[0].Reported {
		t.Fatal("missing review")
	}
	exec("UPDATE community_members SET restricted_until=now()+interval '1 hour' WHERE account=$1", c)
	call(c, react, true)
	call(c, queue, true)
	exec("UPDATE community_members SET restricted_until=NULL WHERE account=$1", c)
	join.Action = "remove"
	for _, ch := range call(b, service.Command{}, false).Channels {
		if ch.Unread {
			t.Fatal("blocked author triggered an unread badge")
		}
	}
	call(b, join, true)
	call(c, join, false)
	cmd.Nonce = "closing-room"
	room := call(a, cmd, false).Posts[0]
	if !room.Own {
		t.Fatal("host not identified")
	}
	join.Post = room.ID
	join.Action = "leave"
	if len(call(a, join, false).Posts) != 0 {
		t.Fatal("host left room open")
	}
	join.Action = "join"
	call(b, join, true)
	exec("UPDATE community_members SET roles='{}' WHERE account=$1", a)
	call(a, service.Command{Channel: "development"}, true)
}
