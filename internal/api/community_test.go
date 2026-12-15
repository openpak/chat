package api_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"openpak/chat/internal/service"
	"strings"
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
	newcomer := "44444444-4444-4444-4444-444444444444"
	call(newcomer, service.Command{}, true)
	call(newcomer, service.Command{Enroll: true, Action: "send"}, true)
	initial := call(newcomer, service.Command{Enroll: true, Action: "list", Role: "admin"}, false)
	if !initial.Welcome || call(a, service.Command{}, false).Welcome {
		t.Fatal("only new members should be welcomed")
	}
	if call(newcomer, service.Command{Channel: "english"}, false).Welcome {
		t.Fatal("welcome escaped Updates")
	}
	call(newcomer, service.Command{Channel: "english", Action: "dismiss_welcome"}, true)
	if !call(newcomer, service.Command{Enroll: true}, false).Welcome {
		t.Fatal("welcome lost on refresh")
	}
	for range 2 {
		if call(newcomer, service.Command{Action: "dismiss_welcome"}, false).Welcome {
			t.Fatal("welcome still visible")
		}
	}
	if call(newcomer, service.Command{Enroll: true}, false).Welcome {
		t.Fatal("repeated greeting")
	}
	if len(initial.Roles) != 0 {
		t.Fatal("role escalation")
	}
	for _, channel := range initial.Channels {
		if channel.Private {
			t.Fatal("private channel disclosed")
		}
	}
	call(newcomer, service.Command{Channel: "logs"}, true)
	if len(call(a, service.Command{Enroll: true}, false).Roles) != 1 {
		t.Fatal("existing roles reset")
	}
	call(a, service.Command{Channel: "development"}, false)
	call(b, service.Command{Action: "activity", Channel: "logs"}, true)
	dev := call(a, service.Command{Action: "activity", Channel: "logs"}, false)
	if len(dev.Scopes) != 1 || dev.Scopes[0] != "services" {
		t.Fatal(dev.Scopes)
	}
	call(a, service.Command{Action: "send", Channel: "logs", Body: "private"}, true)
	call(b, service.Command{Action: "mute", Channel: "english"}, false)
	call(b, service.Command{Action: "mute", Scope: "category", Channel: "english"}, false)
	call(b, service.Command{Action: "mute", Scope: "app", Channel: "english"}, false)
	vMute := call(b, service.Command{Action: "unmute", Scope: "app", Channel: "english"}, false)
	for _, ch := range vMute.Channels {
		if ch.Name == "deutsch" && (!ch.CategoryMuted || !ch.Muted || ch.ChannelMuted) {
			t.Fatal(ch)
		}
		if (ch.Name == "help" || ch.Name == "updates") && ch.Muted {
			t.Fatal(ch)
		}
	}
	vMute = call(b, service.Command{Action: "unmute", Scope: "category", Channel: "english"}, false)
	for _, ch := range vMute.Channels {
		if ch.Muted != (ch.Name == "english") {
			t.Fatal(ch)
		}
	}
	call(b, service.Command{Action: "unmute", Channel: "english"}, false)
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

func TestChannelRulesAndHistory(t *testing.T) {
	s, _, _ := setup(t)
	ctx := context.Background()
	admin := "11111111-1111-1111-1111-111111111111"
	member := "22222222-2222-2222-2222-222222222222"
	exec := func(query string, args ...any) {
		t.Helper()
		if _, e := s.Svc.Store.Exec(ctx, query, args...); e != nil {
			t.Fatal(e)
		}
	}
	exec("TRUNCATE community_members,community_rules CASCADE")
	exec("INSERT INTO community_members(account,roles) VALUES($1,'{admin}'),($2,'{tester,developer}')", admin, member)
	exec("INSERT INTO community_channels(slug,audience,category) VALUES('qa-room','{reviewers}','qa') ON CONFLICT DO NOTHING")
	defer exec("DELETE FROM community_rules WHERE location IN ('qa-room','qa')")
	defer exec("DELETE FROM community_channels WHERE slug='qa-room'")
	defer exec("DELETE FROM community_posts WHERE channel='qa-room'")
	call := func(who string, c service.Command, denied bool) service.Snapshot {
		t.Helper()
		c.Channel = "qa-room"
		v, e := s.Svc.Community(ctx, who, c)
		if denied && !errors.Is(e, service.ErrCommunity) || !denied && e != nil {
			t.Fatalf("%+v => %v", c, e)
		}
		return v
	}
	rule := service.Command{Action: "override", Scope: "category", Role: "tester", Capability: "view", Effect: "allow"}
	call(member, rule, true)
	call(admin, rule, false)
	call(member, service.Command{}, false)
	rule.Role = "developer"
	rule.Effect = "deny"
	call(admin, rule, false)
	call(member, service.Command{}, true)
	rule.Role = ""
	rule.Target = member
	rule.Scope = "channel"
	rule.Effect = "allow"
	call(admin, rule, false)
	call(member, service.Command{Action: "follow"}, false)
	preview := service.Command{Action: "preview", Target: member}
	v := call(admin, preview, false)
	if v.Preview == nil || !v.Preview.Write || v.Preview.Manage || v.Preview.Following || len(v.Posts) != 0 || len(v.Channels) != 0 {
		t.Fatal(v)
	}
	call(member, preview, true)
	call(member, service.Command{Action: "slow", Seconds: 30}, true)
	call(admin, service.Command{Action: "slow", Seconds: 30}, false)
	send := service.Command{Action: "send", Nonce: "first-send", Body: "Test result"}
	call(member, send, false)
	call(member, send, false)
	send.Nonce = "next-send"
	call(member, send, true)
	exec("INSERT INTO community_posts(channel,author,body,nonce) SELECT 'qa-room',$1,'old '||i,'load-'||i FROM generate_series(1,55)i", admin)
	v = call(member, service.Command{}, false)
	if len(v.Posts) != 50 || v.Older == 0 {
		t.Fatal("missing cursor")
	}
	if older := call(member, service.Command{Before: v.Older}, false); len(older.Posts) != 6 || older.Posts[5].ID >= v.Older {
		t.Fatal("overlapping history")
	}
	if len(call(member, service.Command{Search: "RESULT"}, false).Posts) != 1 {
		t.Fatal("search")
	}
	rule.Capability = "history"
	rule.Effect = "deny"
	call(admin, rule, false)
	v = call(member, service.Command{Search: "result"}, false)
	if len(v.Posts) != 0 {
		t.Fatal("history leaked")
	}
	for _, ch := range v.Channels {
		if ch.Name == "qa-room" && (ch.Unread || ch.Write || ch.React || ch.Manage) {
			t.Fatal(ch)
		}
	}
	rule.Capability = "view"
	rule.Effect = "inherit"
	call(admin, rule, false)
	call(member, service.Command{Search: "old"}, true)
	call(member, service.Command{Action: "audit"}, true)
	if len(call(admin, service.Command{Action: "audit"}, false).Audit) < 5 {
		t.Fatal("missing audit")
	}
}

func TestAnnouncementRevisions(t *testing.T) {
	s, _, key := setup(t)
	s.PublishKey = "publisher"
	s.CommunityEnabled = true
	mux := http.NewServeMux()
	s.Register(mux)
	ctx := context.Background()
	if _, err := s.Svc.Store.Exec(ctx, "DELETE FROM community_announcements WHERE key='weekend'"); err != nil {
		t.Fatal(err)
	}
	defer s.Svc.Store.Exec(ctx, "DELETE FROM community_announcements WHERE key='weekend'")
	send := func(auth string, n int, text string, status int) {
		t.Helper()
		r := httptest.NewRequest("POST", "/internal/community/announcements", strings.NewReader(fmt.Sprintf(`{"key":"weekend","title":"Cup","revision":%d,"body":%q}`, n, text)))
		r.Header.Set("X-Publish-Key", auth)
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		if w.Code != status {
			t.Fatalf("revision %d: %d %s", n, w.Code, w.Body.String())
		}
	}
	send(key, 1, "First", 404)
	send("publisher", 2, "Missing", 409)
	send("publisher", 1, "First", 200)
	send("publisher", 1, "First", 200)
	send("publisher", 1, "Conflict", 409)
	send("publisher", 2, "Cancelled", 200)
	send("publisher", 1, "First", 409)
}

func TestPlatformLobbyDirectory(t *testing.T) {
	s, _, _ := setup(t)
	ctx := context.Background()
	account := "11111111-1111-1111-1111-111111111111"
	if _, err := s.Svc.Store.Exec(ctx, "TRUNCATE community_members CASCADE"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Svc.Store.Exec(ctx, "INSERT INTO community_members(account,roles) VALUES($1,'{}')", account); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []service.Command{
		{Action: "host_lobby", Channel: "english", Capacity: 4},
		{Action: "host_lobby", Channel: "switch"},
		{Action: "host_lobby", Channel: "switch", Post: 2, Capacity: 4},
	} {
		bad.Body = "not a group"
		bad.Nonce = "reject-001"
		if _, err := s.Svc.Community(ctx, account, bad); !errors.Is(err, service.ErrCommunity) {
			t.Fatal("unexpected permission", err)
		}
	}
	platforms := []string{"switch", "wii-u", "wii", "ds", "3ds", "xbox", "xbox-360", "ps2", "ps3", "ps4", "psp", "vita"}
	for _, ch := range platforms {
		_, err := s.Svc.Community(ctx, account, service.Command{Action: "host_lobby", Nonce: "group-test-" + ch, Body: "Game title · Racing", Channel: ch, Capacity: 4})
		if err != nil {
			t.Fatalf("%s: %v", ch, err)
		}
	}
	snap, err := s.Svc.Community(ctx, account, service.Command{Action: "lobbies"})
	if err != nil || len(snap.Lobbies) != len(platforms) {
		t.Fatalf("expected %d groups, got %d: %v", len(platforms), len(snap.Lobbies), err)
	}
}
