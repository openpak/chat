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
	t.Run("public development", func(t *testing.T) {
		exec("UPDATE community_channels SET audience='{}' WHERE slug='development'")
		defer exec("UPDATE community_channels SET audience='{developer,tester}' WHERE slug='development'")
		check := func(id string, want bool) {
			t.Helper()
			view := call(id, service.Command{Channel: "development"}, false)
			found := false
			for _, ch := range view.Channels {
				if ch.Name == "logs" {
					if !ch.Activity || !ch.Private || ch.History || ch.Write || ch.Manage {
						t.Fatal(ch)
					}
					found = true
				}
			}
			if found != want {
				t.Fatalf("shortcut visible=%v, want %v", found, want)
			}
			activity := call(id, service.Command{Action: "activity", Channel: "logs"}, !want)
			if want && (len(activity.Scopes) != 1 || activity.Scopes[0] != "services" || len(activity.Activity) > 0) {
				t.Fatal(activity)
			}
		}
		check(a, true)
		check(b, false)
		exec("UPDATE community_members SET roles='{}' WHERE account=$1", a)
		defer exec("UPDATE community_members SET roles='{developer}' WHERE account=$1", a)
		check(a, false)
	})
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
		if ch.Unread || ch.UnreadCount != 0 {
			t.Fatalf("blocked author triggered an unread badge: %+v", ch)
		}
	}
	call(b, join, true)
	core.blocked = nil
	readAll := call(b, service.Command{Action: "read_all"}, false)
	for _, ch := range readAll.Channels {
		if ch.Unread || ch.UnreadCount != 0 {
			t.Fatalf("cursor did not advance: %+v", ch)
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
	preQueue := call(c, service.Command{Action: "queue", Channel: cmd.Channel}, false)
	if len(preQueue.Posts) != 1 || !preQueue.Posts[0].Pending {
		t.Fatalf("expected unscreened post in queue with pending=true, got %+v", preQueue.Posts)
	}
	if nonModPosts := call(b, service.Command{Channel: cmd.Channel}, false).Posts; len(nonModPosts) == 0 || nonModPosts[0].Pending {
		t.Fatalf("pending flag leaked to non-moderator: %+v", nonModPosts)
	}
	unscreenedCmd := service.Command{Action: "send", Channel: cmd.Channel, Body: "pending check", Nonce: "pending-check-nonce"}
	unscreenedSnap := call(a, unscreenedCmd, false)
	var unscreenedID int64
	for _, p := range unscreenedSnap.Posts {
		if p.Body == "pending check" {
			unscreenedID = p.ID
		}
	}
	if unscreenedID == 0 {
		t.Fatal("failed to find unscreened post")
	}
	if q := call(c, service.Command{Action: "queue", Channel: cmd.Channel}, false); len(q.Posts) != 2 || !q.Posts[0].Pending || !q.Posts[1].Pending {
		t.Fatalf("expected both unscreened posts in queue: %+v", q.Posts)
	}
	call(c, service.Command{Action: "dismiss", Channel: cmd.Channel, Post: unscreenedID}, false)
	if q := call(c, service.Command{Action: "queue", Channel: cmd.Channel}, false); len(q.Posts) != 1 || q.Posts[0].ID != id {
		t.Fatalf("dismiss did not clear pending post: %+v", q.Posts)
	}
	exec("INSERT INTO community_notices(post,account,category,issued,strikes,hours,status) VALUES($1,$2,'spam',now(),1,0,'appealed')", unscreenedID, a)
	if q := call(c, service.Command{Action: "queue", Channel: cmd.Channel}, false); len(q.Appeals) != 1 || q.Appeals[0].Author != a || q.Appeals[0].PostBody != "pending check" {
		t.Fatalf("expected appeal context in queue: %+v", q.Appeals)
	} else {
		var appealsCount int
		for _, ch := range q.Channels {
			if ch.Name == cmd.Channel {
				appealsCount = ch.Appeals
			}
		}
		if appealsCount != 1 {
			t.Fatalf("expected channel appeals=1, got %d", appealsCount)
		}
	}
	exec("DELETE FROM community_notices WHERE post=$1", unscreenedID)
	call(c, service.Command{Action: "remove", Channel: cmd.Channel, Post: unscreenedID}, false)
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
	if len(result.Posts) != 1 || !result.Posts[0].Reported || result.Posts[0].ReportCount != 1 || result.Posts[0].Pending {
		t.Fatalf("missing review/report_count: %+v", result.Posts)
	}
	if nonModPosts := call(b, service.Command{Channel: cmd.Channel}, false).Posts; len(nonModPosts) == 0 || nonModPosts[0].ReportCount != 0 {
		t.Fatalf("report_count leaked to non-moderator: %+v", nonModPosts)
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

func TestChannelUnreadCountsAndReadCursor(t *testing.T) {
	s, core, _ := setup(t)
	ctx := context.Background()
	a := "11111111-1111-1111-1111-111111111111"
	b := "22222222-2222-2222-2222-222222222222"
	c := "33333333-3333-3333-3333-333333333333"
	d := "44444444-4444-4444-4444-444444444444"
	if _, err := s.Svc.Store.Exec(ctx, "TRUNCATE community_members, community_posts, community_reads CASCADE"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Svc.Store.Exec(ctx, "INSERT INTO community_members(account,roles) VALUES($1,'{}'),($2,'{}'),($3,'{}'),($4,'{}')", a, b, c, d); err != nil {
		t.Fatal(err)
	}
	findCh := func(snap service.Snapshot, name string) service.Channel {
		for _, ch := range snap.Channels {
			if ch.Name == name {
				return ch
			}
		}
		t.Fatalf("channel %q missing", name)
		return service.Channel{}
	}

	if _, err := s.Svc.Community(ctx, a, service.Command{Action: "send", Channel: "english", Nonce: "unread-a-01", Body: "One"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Svc.Community(ctx, c, service.Command{Action: "send", Channel: "english", Nonce: "unread-c-01", Body: "Two"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Svc.Community(ctx, d, service.Command{Action: "send", Channel: "english", Nonce: "unread-d-01", Body: "Three"}); err != nil {
		t.Fatal(err)
	}

	// Blocked author 'a' excluded -> viewer 'b' sees 2 unread messages from 'c' and 'd'.
	core.blocked = [][2]string{{b, a}}
	snapB, err := s.Svc.Community(ctx, b, service.Command{Action: "list"})
	if err != nil {
		t.Fatal(err)
	}
	chB := findCh(snapB, "english")
	if !chB.Unread || chB.UnreadCount != 2 {
		t.Fatalf("blocked-filtered unread = (%v, %d), want (true, 2)", chB.Unread, chB.UnreadCount)
	}

	// Unblocked -> viewer 'b' sees all 3 unread messages.
	core.blocked = nil
	snapB2, err := s.Svc.Community(ctx, b, service.Command{Action: "list"})
	if err != nil {
		t.Fatal(err)
	}
	chB2 := findCh(snapB2, "english")
	if !chB2.Unread || chB2.UnreadCount != 3 {
		t.Fatalf("unblocked unread = (%v, %d), want (true, 3)", chB2.Unread, chB2.UnreadCount)
	}

	// Authors do not count their own posts as unread (`c` only sees 2 from `a` and `d`).
	snapC, err := s.Svc.Community(ctx, c, service.Command{Action: "list"})
	if err != nil {
		t.Fatal(err)
	}
	if chC := findCh(snapC, "english"); chC.UnreadCount != 2 {
		t.Fatalf("author c unread = %d, want 2", chC.UnreadCount)
	}

	// read(post=0) clears english; read_all clears everything.
	readSnap, err := s.Svc.Community(ctx, b, service.Command{Action: "read", Channel: "english", Post: 0})
	if err != nil {
		t.Fatal(err)
	}
	if chAfter := findCh(readSnap, "english"); chAfter.Unread || chAfter.UnreadCount != 0 {
		t.Fatalf("after read(post=0): %+v", chAfter)
	}
	if _, err := s.Svc.Community(ctx, c, service.Command{Action: "send", Channel: "switch", Nonce: "unread-sw-01", Body: "Switch msg"}); err != nil {
		t.Fatal(err)
	}
	readAllSnap, err := s.Svc.Community(ctx, b, service.Command{Action: "read_all"})
	if err != nil {
		t.Fatal(err)
	}
	if chSw := findCh(readAllSnap, "switch"); chSw.Unread || chSw.UnreadCount != 0 {
		t.Fatalf("after read_all: %+v", chSw)
	}
}

func TestPakkaChannelIdentity(t *testing.T) {
	s, _, _ := setup(t)
	ctx := context.Background()
	id := "11111111-1111-1111-1111-111111111111"
	db := s.Svc.Store
	if _, err := db.Exec(ctx, "TRUNCATE community_members CASCADE"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, "INSERT INTO community_members(account) VALUES($1)", id); err != nil {
		t.Fatal(err)
	}
	cmd := service.Command{Action: "send", Channel: "english", Body: "Hello", Nonce: "identity-1", AsPakka: true}
	send := func(deny bool) {
		v, err := s.Svc.Community(ctx, id, cmd)
		if deny {
			if !errors.Is(err, service.ErrCommunity) {
				t.Fatalf("expected refusal, got %v", err)
			}
			return
		}
		if err != nil || len(v.Posts) == 0 || !v.Posts[len(v.Posts)-1].AsPakka {
			t.Fatal(v, err)
		}
	}
	send(true)
	for i, role := range []string{"developer", "moderator", "admin"} {
		if _, err := db.Exec(ctx, "UPDATE community_members SET roles=ARRAY[$1::text] WHERE account=$2", role, id); err != nil {
			t.Fatal(err)
		}
		cmd.Nonce = fmt.Sprintf("identity-%d", i)
		send(false)
		send(false)
		cmd.AsPakka = false
		send(true)
		cmd.AsPakka = true
	}
	var n int
	if err := db.QueryRow(ctx, "SELECT count(*) FROM community_audit WHERE action='send_as_pakka' AND actor=$1", id).Scan(&n); err != nil || n != 3 {
		t.Fatal(n, err)
	}
	if _, err := db.Exec(ctx, "UPDATE community_members SET restricted_until=now()+interval '1 hour' WHERE account=$1", id); err != nil {
		t.Fatal(err)
	}
	send(true)
}
