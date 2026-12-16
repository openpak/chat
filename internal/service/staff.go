package service

import (
	"context"
	"errors"
	"slices"

	"github.com/jackc/pgx/v5"
)

// StaffRoles is a private projection for the website. Never enroll a user
// or copy custom roles, messages, channel lists or moderation events.
func (s *Service) StaffRoles(ctx context.Context) (map[string][]string, error) {
	out := make(map[string][]string)
	if s.CommunityPaused {
		return out, nil
	}
	rows, err := s.Store.Query(ctx, `SELECT account::text FROM community_members
 WHERE roles && ARRAY['admin','moderator','developer'] AND (restricted_until IS NULL OR restricted_until<=now())`)
	if err != nil {
		return nil, err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, err
	}
	for _, id := range ids {
		v, err := s.Community(ctx, id, Command{Action: "activity", Channel: "logs", staffOnly: true})
		if errors.Is(err, ErrCommunity) {
			continue
		}
		if err != nil {
			return nil, err
		}
		for _, pair := range [][2]string{{"admin", "admin"}, {"moderator", "moderation"}, {"developer", "services"}} {
			if slices.Contains(v.Roles, pair[0]) && slices.Contains(v.Scopes, pair[1]) {
				out[id] = append(out[id], pair[0])
			}
		}
	}
	return out, nil
}
