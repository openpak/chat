package api_test

import (
	"context"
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
	cmd(a, "leave", true)
	cmd(b, "history", false)
	if len(cmd(b, "list", true).Groups) != 0 {
		t.Fatal("orphaned group")
	}
}
