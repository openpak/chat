package api_test

import (
	"context"
	"fmt"
	accountv1 "github.com/openpak/account-api/openpak/account/v1"
	"openpak/chat/internal/service"
	"strings"
	"testing"
)

func (f *fakeCore) CheckInteraction(_ context.Context, r *accountv1.CheckInteractionRequest) (*accountv1.CheckInteractionResponse, error) {
	return &accountv1.CheckInteractionResponse{Allowed: f.isFriends(r.ActorId, r.TargetId)}, nil
}
func TestPrivateGroups(t *testing.T) {
	server, core, _ := setup(t)
	a, b, c, d := "11111111-1111-1111-1111-111111111111", "22222222-2222-2222-2222-222222222222", "33333333-3333-3333-3333-333333333333", "44444444-4444-4444-4444-444444444444"
	core.friends = append(core.friends, [2]string{a, c}, [2]string{b, c})
	ctx := context.Background()
	var room string
	cmd := func(actor, op string, allow bool) service.GroupResult {
		t.Helper()
		res, err := server.Svc.Group(ctx, actor, service.GroupCommand{Action: op, Room: room, Title: "Race", Invite: []string{b, c}, Body: "Go", Nonce: strings.Repeat("a", 32)})
		if allow && err != nil || !allow && err != service.ErrGroup {
			t.Fatalf("%s allow=%v: %v", op, allow, err)
		}
		return res
	}
	cmd(d, "create", false)
	room = cmd(a, "create", true).Room
	cmd(d, "history", false)
	cmd(d, "join", false)
	cmd(b, "history", false)
	cmd(b, "send", false)
	cmd(a, "send", false)
	cmd(b, "join", true)
	cmd(a, "send", true)
	if len(cmd(a, "send", true).Notify) != 0 {
		t.Fatal("duplicate announcement")
	}
	if len(cmd(b, "history", true).Messages) != 1 || cmd(b, "list", true).Groups[0].Unread != 1 {
		t.Fatal("missing message")
	}
	cmd(c, "join", true)
	if len(cmd(c, "history", true).Messages) != 0 {
		t.Fatal("pre-join history leaked")
	}
	cmd(c, "send", true)
	core.blocked = [][2]string{{b, c}}
	cmd(b, "history", false)
	if g := cmd(b, "list", true).Groups[0]; !g.Unavailable || g.Unread != 0 || g.Title != "" {
		t.Fatal(g)
	}
	cmd(c, "send", false)
	cmd(c, "leave", true)
	cmd(c, "history", false)
	if len(cmd(b, "history", true).Messages) != 1 {
		t.Fatal("left member retained")
	}
	cmd(a, "close", true)
	cmd(b, "history", false)
	if len(cmd(b, "list", true).Groups) != 0 {
		t.Fatal("orphaned group")
	}
}

func TestGroupAdministration(t *testing.T) {
	server, core, _ := setup(t)
	a, b, c, d := "11111111-1111-1111-1111-111111111111", "22222222-2222-2222-2222-222222222222", "33333333-3333-3333-3333-333333333333", "44444444-4444-4444-4444-444444444444"
	core.friends = append(core.friends, [2]string{a, c}, [2]string{b, c}, [2]string{a, d}, [2]string{b, d})
	var room string
	cmd := func(actor, op, target string, allow bool) service.GroupResult {
		t.Helper()
		res, err := server.Svc.Group(context.Background(), actor, service.GroupCommand{Action: op, Room: room, Title: " Friends ", Target: target, Invite: []string{b, c}, Body: "Go", Nonce: strings.Repeat("b", 32)})
		if allow && err != nil || !allow && err != service.ErrGroup {
			t.Fatalf("%s allow=%v: %v", op, allow, err)
		}
		return res
	}
	room = cmd(a, "create", "", true).Room
	cmd(b, "join", "", true)
	cmd(b, "send", "", true)
	for _, op := range []string{"invite", "rename", "revoke", "remove", "transfer", "close"} {
		cmd(b, op, c, false)
	}
	if len(cmd(b, "history", "", true).Pending) != 0 {
		t.Fatal("pending list exposed")
	}
	if got := cmd(a, "history", "", true); len(got.Pending) != 1 || got.Pending[0] != c || got.Owner != a {
		t.Fatal(got)
	}
	cmd(a, "transfer", b, false)
	cmd(b, "decline", "", false)
	cmd(c, "leave", "", false)
	cmd(a, "remove", c, false)
	cmd(a, "revoke", c, true)
	cmd(c, "join", "", false)
	cmd(a, "invite", d, true)
	cmd(a, "invite", d, false)
	cmd(d, "history", "", false)
	cmd(d, "decline", "", true)
	cmd(d, "join", "", false)
	cmd(a, "invite", d, true)
	cmd(d, "join", "", true)
	cmd(a, "revoke", d, false)
	if len(cmd(d, "history", "", true).Messages) != 0 {
		t.Fatal("late invitee saw old history")
	}
	cmd(d, "send", "", true)
	cmd(a, "remove", d, true)
	cmd(d, "history", "", false)
	if len(cmd(a, "history", "", true).Messages) != 1 {
		t.Fatal("removed author's messages retained")
	}
	cmd(a, "remove", a, false)
	cmd(a, "transfer", d, false)
	cmd(a, "transfer", b, true)
	cmd(a, "close", "", false)
	cmd(b, "leave", "", false)
	cmd(a, "rename", "", false)
	cmd(b, "rename", "", true)
	if h := cmd(a, "history", "", true); h.Owner != b || h.Title != "Friends" || len(h.Messages) != 1 {
		t.Fatal(h)
	}
	cmd(b, "close", "", true)
	cmd(a, "history", "", false)
}

func TestGroupLastPlace(t *testing.T) {
	server, core, _ := setup(t)
	a := "11111111-1111-1111-1111-111111111111"
	var friends []string
	for i := 1; i <= 10; i++ {
		id := fmt.Sprintf("55555555-5555-5555-5555-%012d", i)
		friends = append(friends, id)
		core.friends = append(core.friends, [2]string{a, id})
	}
	ctx := context.Background()
	created, err := server.Svc.Group(ctx, a, service.GroupCommand{Action: "create", Title: "Capacity", Invite: friends[:8]})
	if err != nil {
		t.Fatal(err)
	}
	defer server.Svc.Group(ctx, a, service.GroupCommand{Action: "close", Room: created.Room})
	results := make(chan error, 2)
	for _, peer := range friends[8:] {
		go func(target string) {
			_, e := server.Svc.Group(ctx, a, service.GroupCommand{Action: "invite", Room: created.Room, Target: target})
			results <- e
		}(peer)
	}
	wins := 0
	for range 2 {
		if e := <-results; e == nil {
			wins++
		} else if e != service.ErrGroup {
			t.Fatal(e)
		}
	}
	h, err := server.Svc.Group(ctx, a, service.GroupCommand{Action: "history", Room: created.Room})
	if wins != 1 || err != nil || len(h.Pending) != 9 {
		t.Fatalf("last place wins=%d invitations=%d err=%v", wins, len(h.Pending), err)
	}
}

func TestGroupMessageActions(t *testing.T) {
	server, core, _ := setup(t)
	a, b, c := "11111111-1111-1111-1111-111111111111", "22222222-2222-2222-2222-222222222222", "33333333-3333-3333-3333-333333333333"
	core.friends = append(core.friends, [2]string{a, c}, [2]string{b, c})
	var room string
	cmd := func(actor, op string, id int64, body string, ok bool) service.GroupResult {
		t.Helper()
		req := service.GroupCommand{Action: op, Room: room, Title: "Race", Invite: []string{b, c}, Body: body, Nonce: strings.Repeat("b", 32), Message: id, Emoji: body}
		if op == "send" {
			req.ReplyTo = id
		}
		if op == "history" {
			req.Pins = id != 0
			req.Query = body
		}
		res, err := server.Svc.Group(context.Background(), actor, req)
		if ok && err != nil || !ok && err != service.ErrGroup {
			t.Fatalf("%s allow=%v: %v", op, ok, err)
		}
		return res
	}
	room = cmd(a, "create", 0, "", true).Room
	defer func() { cmd(a, "close", 0, "", true) }()
	cmd(b, "join", 0, "", true)
	first := cmd(a, "send", 0, "First", true)
	id := cmd(b, "history", 0, "", true).Messages[0].ID
	if first.Stored != id || id == 0 || len(first.Notify) != 2 {
		t.Fatal("missing receipt or wrong audience", first)
	}
	if retry := cmd(a, "send", 0, "Altered @handle", true); retry.Stored != 0 || len(retry.Notify) != 0 {
		t.Fatal("duplicate send delivered again", retry)
	}
	cmd(c, "join", 0, "", true)
	firstRoom := room
	room = cmd(a, "create", 0, "", true).Room
	cmd(b, "join", 0, "", true)
	cmd(a, "edit", id, "cross room", false)
	cmd(a, "send", id, "cross room", false)
	cmd(b, "react", id, "👍", false)
	cmd(a, "close", 0, "", true)
	room = firstRoom
	if len(cmd(c, "history", 0, "First", true).Messages) > 0 {
		t.Fatal("pre-join search leak")
	}
	cmd(c, "send", id, "hidden", false)
	cmd(c, "pin", id, "", false)
	cmd(c, "react", id, "👍", false)
	cmd(b, "edit", id, "no", false)
	cmd(b, "delete", id, "", false)
	cmd(b, "react", id, "bad", false)
	cmd(b, "react", id, "😀😀", false)
	for _, r := range []rune("😀😁😂😃😄😅😆😇😈😉😊😋😌😍😎😏😐😑😒") {
		cmd(b, "react", id, string(r), true)
	}
	cmd(b, "react", id, "👩🏽‍💻", true)
	cmd(b, "react", id, "🎮", false)
	cmd(a, "react", id, "👩🏽‍💻", true)
	if cmd(a, "history", 0, "", true).Messages[0].Reactions["👩🏽‍💻"] != 2 {
		t.Fatal("missing shared reaction")
	}
	cmd(a, "unreact", id, "👩🏽‍💻", true)
	cmd(b, "unreact", id, "👩🏽‍💻", true)
	for _, r := range []rune("😀😁😂😃😄😅😆😇😈😉😊😋😌😍😎😏😐😑😒") {
		cmd(b, "unreact", id, string(r), true)
	}
	cmd(b, "react", id, "👍", true)
	cmd(b, "react", id, "👍", true)
	cmd(a, "react", id, "👍", true)
	cmd(b, "react", id, "🎉", true)
	cmd(b, "pin", id, "", true)
	if len(cmd(c, "history", 1, "", true).Messages) != 0 {
		t.Fatal("pre-join pin leaked")
	}
	pin := cmd(b, "history", 1, "", true).Messages[0]
	if !pin.Pinned || pin.Reactions["👍"] != 2 || len(pin.Mine) != 2 {
		t.Fatal(pin)
	}
	cmd(b, "unreact", id, "👍", true)
	cmd(b, "send", id, "reply", true)
	cmd(a, "edit", id, "Updated", true)
	if got := cmd(c, "history", 0, "", true).Messages; len(got) != 1 || got[0].ReplyTo != 0 || got[0].Preview != "" {
		t.Fatal("hidden parent", got)
	}
	got := cmd(b, "history", 0, "", true).Messages
	if got[0].Preview != "Updated" || got[0].ReplyTo != id || !got[1].Edited || got[1].Reactions["👍"] != 1 {
		t.Fatal(got)
	}
	if len(cmd(b, "history", 0, "UPDAT", true).Messages) != 1 {
		t.Fatal("search")
	}
	core.blocked = [][2]string{{a, b}}
	cmd(b, "react", id, "🎉", false)
	cmd(b, "history", 1, "", false)
	core.blocked = nil
	cmd(a, "delete", id, "", true)
	cmd(a, "edit", id, "restore", false)
	cmd(a, "send", 0, "First", true)
	got = cmd(b, "history", 0, "", true).Messages
	if len(got) != 2 || got[0].Preview != "" || !got[1].Deleted || got[1].Body != "" || len(got[1].Reactions) != 0 || len(cmd(b, "history", 1, "", true).Messages) != 0 {
		t.Fatal(got)
	}
	if cmd(b, "list", 0, "", true).Groups[0].Unread != 0 {
		t.Fatal("deleted unread retained")
	}
}

func TestPrivateAttachment(t *testing.T) {
	server, core, _ := setup(t)
	a, b, c := "11111111-1111-1111-1111-111111111111", "22222222-2222-2222-2222-222222222222", "33333333-3333-3333-3333-333333333333"
	core.friends = append(core.friends, [2]string{a, c}, [2]string{b, c})
	s := server.Svc
	ctx := context.Background()
	send := func(name string) (int64, error) {
		m, _, err := s.SendFile(ctx, a, b, "text", "", "file1", 0, name, []byte("private"))
		return m.ID, err
	}
	if _, err := send("../bad.txt"); err == nil {
		t.Fatal("unsafe name")
	}
	id, err := send("notes.txt")
	if err != nil {
		t.Fatal(err)
	}
	if again, e := send("other.txt"); e != nil || again != id {
		t.Fatal("retry")
	}
	load := func(actor, op, target, room string, id int64, want bool) {
		t.Helper()
		r, e := s.Group(ctx, actor, service.GroupCommand{Action: op, Room: room, Target: target, Message: id})
		if want && (e != nil || r.Filename != "notes.txt" || string(r.Attachment) != "private") || !want && (e != service.ErrGroup || len(r.Attachment) != 0) {
			t.Fatalf("download %v: %v", want, e)
		}
	}
	load(b, "download_dm", a, "", id, true)
	load(c, "download_dm", a, "", id, false)
	core.blocked = [][2]string{{a, b}}
	load(b, "download_dm", a, "", id, false)
	core.blocked = nil
	if _, e := s.Change(ctx, a, b, id, "delete", ""); e != nil {
		t.Fatal(e)
	}
	load(a, "download_dm", b, "", id, false)
	var room string
	cmd := func(actor, op string) service.GroupResult {
		t.Helper()
		in := service.GroupCommand{Action: op, Room: room, Title: "Files", Invite: []string{b, c}, Message: id}
		if op == "send" {
			in.Filename = "notes.txt"
			in.Attachment = []byte("private")
			in.Nonce = strings.Repeat("a", 32)
		}
		r, e := s.Group(ctx, actor, in)
		if e != nil {
			t.Fatal(op, e)
		}
		return r
	}
	room = cmd(a, "create").Room
	cmd(b, "join")
	cmd(a, "send")
	page := cmd(b, "history")
	if len(page.Attachment) != 0 || len(page.Messages) != 1 || page.Messages[0].Filename != "notes.txt" {
		t.Fatal("metadata")
	}
	id = page.Messages[0].ID
	load(b, "download", "", room, id, true)
	cmd(c, "join")
	load(c, "download", "", room, id, false)
	cmd(b, "leave")
	load(b, "download", "", room, id, false)
	cmd(a, "delete")
	load(a, "download", "", room, id, false)
}
