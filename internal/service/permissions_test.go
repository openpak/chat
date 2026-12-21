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

func TestActivityScopes(t *testing.T) {
	ch := []Channel{{Name: "logs", Private: true, History: true, Manage: true}, {Name: "development", Private: true, History: true}, {Name: "help", Manage: true, History: true}, {Name: "hidden", Manage: true}}
	for _, c := range []struct {
		role          string
		limited       bool
		scopes, rooms int
	}{{"developer", false, 1, 0}, {"moderator", false, 1, 2}, {"admin", false, 2, 2}, {"admin", true, 0, 0}, {"tester", false, 0, 0}} {
		s, m := activityAccess(ch, []string{c.role}, c.limited)
		if len(s) != c.scopes || len(m) != c.rooms {
			t.Fatal(c, s, m)
		}
	}
}

func TestPublicDevelopmentAccess(t *testing.T) {
	for _, tc := range []struct {
		role                      string
		history, restricted, want bool
	}{
		{"developer", true, false, true}, {"developer", false, false, false}, {"developer", true, true, false},
		{"tester", true, false, false}, {"member", true, false, false}, {"moderator", true, false, false}, {"admin", true, false, false},
	} {
		scopes, managed := activityAccess([]Channel{{Name: "development", History: tc.history}, {Name: "logs", History: true, Manage: true}}, []string{tc.role}, tc.restricted)
		if len(managed) > 0 || tc.want && (len(scopes) != 1 || scopes[0] != "services") || !tc.want && len(scopes) > 0 {
			t.Errorf("%+v: %v %v", tc, scopes, managed)
		}
	}
}
