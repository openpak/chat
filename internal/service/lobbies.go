package service

import (
	"context"
	"github.com/jackc/pgx/v5"
	"slices"
	"time"
)

type Lobby struct {
	ID       int64     `json:"id"`
	Channel  string    `json:"channel"`
	Body     string    `json:"body"`
	Host     string    `json:"host"`
	Capacity int       `json:"capacity"`
	Expires  time.Time `json:"expires"`
	Event    string    `json:"event,omitempty"`
	Members  []string  `json:"members"`
	Own      bool      `json:"own"`
	Joined   bool      `json:"joined"`
	Count    int       `json:"count"`
}

func (s *Service) loadLobbies(ctx context.Context, tx pgx.Tx, id string, v *Snapshot, blocked map[string]bool) error {
	var rooms []string
	for _, ch := range v.Channels {
		if ch.History && !ch.Private {
			rooms = append(rooms, ch.Name)
		}
	}
	rows, err := tx.Query(ctx, `SELECT id,channel,body,author::text,capacity,expires,event,
 ARRAY(SELECT account::text FROM community_attendees WHERE post=p.id ORDER BY account=p.author DESC,account),
 author=$2,EXISTS(SELECT 1 FROM community_attendees WHERE post=p.id AND account=$2),
 (SELECT count(*) FROM community_attendees WHERE post=p.id)
 FROM community_posts p WHERE channel=ANY($1) AND capacity>0 AND NOT removed AND expires>now() ORDER BY id DESC LIMIT 100`, rooms, id)
	if err != nil {
		return err
	}
	all, err := pgx.CollectRows(rows, pgx.RowToStructByPos[Lobby])
	if err != nil {
		return err
	}
	hidden := func(peer string) bool {
		if _, ok := blocked[peer]; !ok {
			b, e := s.Core.Blocked(ctx, id, peer)
			blocked[peer] = b || e != nil
		}
		return blocked[peer]
	}
	for _, room := range all {
		if room.Event != "" && !slices.ContainsFunc(v.Events, func(ev Event) bool { return ev.ID == room.Event && ev.End.After(time.Now()) }) {
			continue
		}
		if hidden(room.Host) {
			continue
		}
		room.Members = slices.DeleteFunc(room.Members, hidden)
		v.Lobbies = append(v.Lobbies, room)
	}
	return nil
}
