package service

import (
	"context"
	"github.com/jackc/pgx/v5"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

type PostPreview struct {
	ID      int64  `json:"id"`
	Channel string `json:"channel"`
	Excerpt string `json:"excerpt"`
}

var reference = regexp.MustCompile(`(^|\n)openpak://post/([1-9][0-9]{0,18})$`)

func referenceID(body string) int64 {
	m := reference.FindStringSubmatch(strings.TrimSpace(body))
	if m == nil {
		return 0
	}
	id, err := strconv.ParseInt(m[2], 10, 64)
	if err != nil {
		return -1
	}
	return id
}

// Resolve for the current reader every time. Never persist a copy in the destination.
func (s *Service) previews(ctx context.Context, tx pgx.Tx, viewer string, channels []Channel, blocked map[string]bool, ids []int64) (map[int64]PostPreview, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	type source struct {
		ID                    int64
		Channel, Body, Author string
	}
	rows, err := tx.Query(ctx, `SELECT id,channel,body,author::text FROM community_posts WHERE id=ANY($1) AND NOT removed AND capacity=0 AND event='' AND (expires IS NULL OR expires>now())`, ids)
	if err != nil {
		return nil, err
	}
	posts, err := pgx.CollectRows(rows, pgx.RowToStructByPos[source])
	if err != nil {
		return nil, err
	}
	out := map[int64]PostPreview{}
	for _, p := range posts {
		if !slices.ContainsFunc(channels, func(c Channel) bool { return c.Name == p.Channel && c.History }) || referenceID(p.Body) != 0 {
			continue
		}
		if _, ok := blocked[p.Author]; !ok {
			b, e := s.Core.Blocked(ctx, viewer, p.Author)
			if e != nil {
				continue
			}
			blocked[p.Author] = b
		}
		if blocked[p.Author] {
			continue
		}
		excerpt := []rune(strings.Join(strings.Fields(p.Body), " "))
		if len(excerpt) > 140 {
			excerpt = append(excerpt[:139], '…')
		}
		out[p.ID] = PostPreview{p.ID, p.Channel, string(excerpt)}
	}
	return out, nil
}
