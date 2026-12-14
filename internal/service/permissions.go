package service

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

type rule struct {
	Scope, Location, Role, Member, Capability string
	Allowed                                   bool
}
type change struct {
	Actor   string    `json:"actor"`
	Subject string    `json:"subject,omitempty"`
	Action  string    `json:"action"`
	At      time.Time `json:"at"`
}

func permissions(ch Channel, audience, roles []string, id string, rules []rule, limited, paused bool) (Channel, bool) {
	admin := slices.Contains(roles, "admin")
	staff := admin || slices.Contains(roles, "moderator")
	view := len(audience) == 0 || admin
	for _, role := range roles {
		view = view || slices.Contains(audience, role)
	}
	rights := map[string]bool{"view": view, "history": true, "send": ch.Write, "react": ch.Write, "manage": staff}
	// Apply role exceptions before member exceptions at each level. A deny
	// beats any grant in the same tier regardless of SQL result ordering.
	for _, scope := range []string{"category", "channel"} {
		for _, individual := range []bool{false, true} {
			tier := map[string]bool{}
			for _, r := range rules {
				if r.Scope != scope || (scope == "channel" && r.Location != ch.Name) || (scope == "category" && r.Location != ch.Category) {
					continue
				}
				if individual {
					if id == "" || r.Member != id {
						continue
					}
				} else if r.Member != "" || (r.Role != "member" && !slices.Contains(roles, r.Role)) {
					continue
				}
				// An all-members grant must never open a restricted channel.
				if len(audience) > 0 && r.Member == "" && r.Role == "member" && r.Capability == "view" && r.Allowed {
					continue
				}
				if prev, seen := tier[r.Capability]; !seen || prev {
					tier[r.Capability] = r.Allowed
				}
			}
			for key, val := range tier {
				rights[key] = val
			}
		}
	}
	// The public landing page and the administrative recovery path must remain reachable.
	view = admin || rights["view"] || ch.Name == "updates"
	ch.History = view && (admin || rights["history"])
	ch.Manage = ch.History && staff && !limited && (admin || rights["manage"])
	ch.Write = ch.History && rights["send"] && !limited && !paused
	ch.React = ch.History && rights["react"] && !limited && !paused
	return ch, view
}

func updateSettings(ctx context.Context, tx pgx.Tx, id string, c Command) error {
	var kind string
	var subject any
	var err error
	switch c.Action {
	case "category":
		if !customRole.MatchString(c.Category) {
			return ErrCommunity
		}
		kind = "category:" + c.Category
		_, err = tx.Exec(ctx, `UPDATE community_channels SET category=$2 WHERE slug=$1`, c.Channel, c.Category)
	case "override":
		if !slices.Contains([]string{"view", "history", "send", "react", "manage"}, c.Capability) ||
			!slices.Contains([]string{"allow", "deny", "inherit"}, c.Effect) ||
			!slices.Contains([]string{"category", "channel"}, c.Scope) {
			return ErrCommunity
		}
		location := c.Channel
		if c.Scope == "category" {
			if err = tx.QueryRow(ctx, `SELECT category FROM community_channels WHERE slug=$1`, c.Channel).Scan(&location); err != nil {
				return ErrCommunity
			}
		}
		if c.Target != "" {
			if !uuidRE.MatchString(c.Target) || c.Role != "" {
				return ErrCommunity
			}
			subject = strings.ToLower(c.Target)
			var exists bool
			if err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM community_members WHERE account=$1)`, subject).Scan(&exists); err != nil {
				return err
			}
			if !exists {
				return ErrCommunity
			}
		} else if !validRole(c.Role) && c.Role != "member" {
			return ErrCommunity
		}
		kind = strings.Join([]string{c.Scope, location, c.Role, c.Capability, c.Effect}, ":")
		if c.Effect == "inherit" {
			_, err = tx.Exec(ctx, `DELETE FROM community_rules WHERE scope=$1 AND location=$2 AND role=$3 AND member IS NOT DISTINCT FROM $4::uuid AND capability=$5`, c.Scope, location, c.Role, subject, c.Capability)
		} else {
			_, err = tx.Exec(ctx, `INSERT INTO community_rules(scope,location,role,member,capability,allowed)
    VALUES($1,$2,$3,$4,$5,$6) ON CONFLICT(scope,location,role,member,capability)
    DO UPDATE SET allowed=excluded.allowed`, c.Scope, location, c.Role, subject, c.Capability, c.Effect == "allow")
		}
	default:
		return ErrCommunity
	}
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `INSERT INTO community_audit(actor,action,subject,channel) VALUES($1,$2,$3,$4)`, id, kind, subject, c.Channel)
	return err
}

// A preview returns only effective capabilities, never another person's
// posts, activity, read position, moderation evidence or private notices.
func previewAccess(ctx context.Context, tx pgx.Tx, c Command, rules []rule, paused bool) (*Channel, error) {
	roles := []string{c.Role}
	limited := false
	if c.Target != "" {
		if !uuidRE.MatchString(c.Target) || c.Role != "" {
			return nil, ErrCommunity
		}
		if err := tx.QueryRow(ctx, `SELECT roles,coalesce(restricted_until>now(),false) FROM community_members WHERE account=$1`, c.Target).Scan(&roles, &limited); err != nil {
			return nil, ErrCommunity
		}
	} else if c.Role != "member" && !validRole(c.Role) {
		return nil, ErrCommunity
	}
	var audience []string
	var ch Channel
	ch.Name = c.Channel
	if err := tx.QueryRow(ctx, `SELECT category,audience,NOT readonly OR $2 FROM community_channels WHERE slug=$1`, c.Channel, slices.Contains(roles, "publisher")).Scan(&ch.Category, &audience, &ch.Write); err != nil {
		return nil, ErrCommunity
	}
	ch.Private = len(audience) > 0
	ch, visible := permissions(ch, audience, roles, strings.ToLower(c.Target), rules, limited, paused)
	if !visible {
		return &Channel{}, nil
	}
	return &ch, nil
}

// A developer may read service summaries, never the private channel's posts.
// Moderation results are restricted again for each source channel.
func activityAccess(channels []Channel, roles []string, restricted bool) (scopes, managed []string) {
	if restricted {
		return nil, nil
	}
	for _, ch := range channels {
		if !ch.History || !ch.Private {
			continue
		}
		if ch.Name == "logs" && ch.Manage {
			if slices.Contains(roles, "admin") {
				scopes = append(scopes, "admin")
			}
			if slices.Contains(roles, "moderator") || slices.Contains(roles, "admin") {
				scopes = append(scopes, "moderation")
				for _, source := range channels {
					if source.Manage && source.History {
						managed = append(managed, source.Name)
					}
				}
			}
		}
		if ch.Name == "development" && slices.Contains(roles, "developer") {
			scopes = append(scopes, "services")
		}
	}
	return
}
