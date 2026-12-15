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
