package service

import "testing"

func TestPrivateViewNeedsNamedGrant(t *testing.T) {
	ch := Channel{Name: "internal", Category: "staff", Private: true}
	audience := []string{"developer"}
	rules := []rule{{Scope: "category", Location: "staff", Role: "member", Capability: "view", Allowed: true}}
	if got, view := permissions(ch, audience, nil, "test", rules, false, false); view || got.History {
		t.Fatal("general grant opened private history")
	}
	rules = append(rules, rule{Scope: "channel", Location: "internal", Member: "test", Capability: "view", Allowed: true})
	if got, view := permissions(ch, audience, nil, "test", rules, false, false); !view || !got.History {
		t.Fatal("explicit exception ignored")
	}
}
