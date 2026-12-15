package service

import (
	"context"
	"encoding/hex"
	"errors"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
)

var ErrGroup = errors.New("group unavailable")

type GroupCommand struct {
	Target  string   `json:"target,omitempty"`
	Action  string   `json:"action"`
	Room    string   `json:"room"`
	Title   string   `json:"title"`
	Invite  []string `json:"invite"`
	Body    string   `json:"body"`
	Nonce   string   `json:"nonce"`
	Before  int64    `json:"before"`
	Through int64    `json:"through"`
	Muted   bool     `json:"muted"`
}
type groupSummary struct {
	ID          string `json:"id"`
	Owner       string `json:"owner,omitempty"`
	Title       string `json:"title,omitempty"`
	Joined      bool   `json:"joined"`
	Mine        bool   `json:"mine"`
	Muted       bool   `json:"muted"`
	Unread      int    `json:"unread"`
	Latest      int64  `json:"latest,omitempty"`
	Unavailable bool   `json:"unavailable,omitempty"`
}
type groupLine struct {
	ID     int64     `json:"id"`
	Author string    `json:"author"`
	Body   string    `json:"body"`
	At     time.Time `json:"at"`
}

// Only the authenticated internal caller may see Notify. The gateway strips
// it before responding. Never return other invitees to a pending participant.
type GroupResult struct {
	Owner    string         `json:"owner,omitempty"`
	Title    string         `json:"title,omitempty"`
	Pending  []string       `json:"pending,omitempty"`
	Room     string         `json:"room,omitempty"`
	Groups   []groupSummary `json:"groups,omitempty"`
	Members  []string       `json:"members,omitempty"`
	Messages []groupLine    `json:"messages,omitempty"`
	Notify   []string       `json:"notify,omitempty"`
}

func (s *Service) Group(ctx context.Context, account string, c GroupCommand) (GroupResult, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	var out GroupResult
	account = strings.ToLower(account)
	if !uuidRE.MatchString(account) {
		return out, ErrGroup
	}
	if c.Action == "list" {
		return s.groupList(ctx, account)
	}
	tx, err := s.Store.Begin(ctx)
	if err != nil {
		return out, err
	}
	defer tx.Rollback(ctx)
	if c.Action == "create" {
		if !s.limiter.allow("group-create:"+account, 5, time.Now()) {
			return out, ErrGroup
		}
		out, err = s.createGroup(ctx, tx, account, c)
	} else if uuidRE.MatchString(c.Room) {
		out, err = s.groupAction(ctx, tx, account, c)
	} else {
		err = ErrGroup
	}
	if err != nil {
		return GroupResult{}, err
	}
	return out, tx.Commit(ctx)
}

func (s *Service) groupList(ctx context.Context, a string) (GroupResult, error) {
	var out GroupResult
	var participants [][]string
	rows, err := s.Store.Query(ctx, `SELECT g.id,g.owner,g.title,p.joined,p.muted,
 (SELECT COALESCE(max(m.id),0) FROM dm_group_messages m WHERE m.room=g.id AND m.id>p.joined_after AND p.joined),
 (SELECT count(*) FROM dm_group_messages m WHERE m.room=g.id AND m.author<>$1 AND m.id>p.seen AND p.joined),
 ARRAY(SELECT q.account::text FROM dm_participants q WHERE q.room=p.room AND q.joined AND q.account<>$1 AND (p.joined OR q.account=g.owner))
 FROM dm_participants p JOIN dm_groups g ON g.id=p.room WHERE p.account=$1 ORDER BY g.created_at DESC`, a)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var g groupSummary
		var ids []string
		if err := rows.Scan(&g.ID, &g.Owner, &g.Title, &g.Joined, &g.Muted, &g.Latest, &g.Unread, &ids); err != nil {
			return out, err
		}
		participants = append(participants, ids)
		g.Mine = g.Owner == a
		out.Groups = append(out.Groups, g)
	}
	if err := rows.Err(); err != nil {
		return GroupResult{}, err
	}
	// A revoked invitation can still be dismissed without revealing its title.
	checked := map[string]bool{}
	for i, g := range out.Groups {
		for _, peer := range participants[i] {
			allowed, ok := checked[peer]
			if !ok {
				allowed, err = s.Core.MayTalk(ctx, a, peer)
				if err != nil {
					return GroupResult{}, err
				}
				checked[peer] = allowed
			}
			if !allowed {
				out.Groups[i] = groupSummary{ID: g.ID, Unavailable: true, Joined: g.Joined, Mine: g.Mine}
				break
			}
		}
	}
	return out, nil
}

func (s *Service) createGroup(ctx context.Context, tx pgx.Tx, a string, c GroupCommand) (GroupResult, error) {
	var out GroupResult
	title := strings.TrimSpace(c.Title)
	if len(c.Invite) < 2 || len(c.Invite) > 9 || !validGroupTitle(title) {
		return out, ErrGroup
	}
	ids := []string{a}
	for _, raw := range c.Invite {
		id := strings.ToLower(raw)
		if !uuidRE.MatchString(id) {
			return out, ErrGroup
		}
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for i, id := range ids {
		if i > 0 && id == ids[i-1] {
			return out, ErrGroup
		}
		if id != a {
			ok, err := s.Core.MayTalk(ctx, a, id)
			if err != nil {
				return out, err
			}
			if !ok {
				return out, ErrGroup
			}
		}
	}
	// Lock in canonical order so simultaneous invites cannot exceed inbox bounds.
	for _, id := range ids {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1,468))`, id); err != nil {
			return out, err
		}
		var count int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM dm_participants WHERE account=$1`, id).Scan(&count); err != nil {
			return out, err
		}
		if count >= 32 {
			return out, ErrGroup
		}
	}
	if err := tx.QueryRow(ctx, `INSERT INTO dm_groups(owner,title) VALUES($1,$2) RETURNING id`, a, title).Scan(&out.Room); err != nil {
		return out, err
	}
	for _, id := range ids {
		_, err := tx.Exec(ctx, `INSERT INTO dm_participants(room,account,joined) VALUES($1,$2,$3)`, out.Room, id, id == a)
		if err != nil {
			return out, err
		}
	}
	out.Notify = ids
	return out, nil
}

func (s *Service) groupAction(ctx context.Context, tx pgx.Tx, a string, c GroupCommand) (GroupResult, error) {
	var out GroupResult
	var owner, title string
	var joined bool
	var since int64
	err := tx.QueryRow(ctx, `SELECT g.owner,g.title,p.joined,p.joined_after FROM dm_groups g JOIN dm_participants p ON g.id=p.room WHERE p.account=$1 AND g.id=$2 FOR UPDATE OF g,p`, a, c.Room).Scan(&owner, &title, &joined, &since)
	if errors.Is(err, pgx.ErrNoRows) {
		return out, ErrGroup
	}
	if err != nil {
		return out, err
	}
	out.Room = c.Room
	// The group lock serializes changes to capacity, ownership and join boundaries.
	var ids, pending []string
	err = tx.QueryRow(ctx, `SELECT
 ARRAY(SELECT account::text FROM dm_participants WHERE room=$1 AND joined ORDER BY account),
 ARRAY(SELECT account::text FROM dm_participants WHERE room=$1 AND NOT joined ORDER BY account)`, c.Room).Scan(&ids, &pending)
	if err != nil {
		return out, err
	}
	// A stale Leave button must never close a recently transferred group.
	switch c.Action {
	case "close":
		if a != owner {
			return out, ErrGroup
		}
		_, err = tx.Exec(ctx, `DELETE FROM dm_groups WHERE id=$1`, c.Room)
		out.Notify = append(ids, pending...)
		return out, err
	case "leave", "decline":
		if a == owner || joined != (c.Action == "leave") {
			return out, ErrGroup
		}
		_, err = tx.Exec(ctx, `DELETE FROM dm_participants WHERE room=$1 AND account=$2`, c.Room, a)
		out.Notify = ids
		if !joined {
			out.Notify = []string{a, owner}
		}
		return out, err
	}
	if !joined && c.Action != "join" {
		return out, ErrGroup
	}
	target := strings.ToLower(c.Target)
	switch c.Action {
	case "invite", "remove", "revoke", "transfer":
		if a != owner || target == a || !uuidRE.MatchString(target) {
			return out, ErrGroup
		}
	case "rename":
		if a != owner {
			return out, ErrGroup
		}
	}
	for _, id := range ids {
		if id == a {
			continue
		}
		allowed, err := s.Core.MayTalk(ctx, a, id)
		if err != nil {
			return out, err
		}
		if !allowed {
			return out, ErrGroup
		}
	}
	switch c.Action {
	case "invite":
		if len(ids)+len(pending) >= 10 || slices.Contains(ids, target) || slices.Contains(pending, target) || !s.limiter.allow("group-invite:"+a, 20, time.Now()) {
			return out, ErrGroup
		}
		ok, e := s.Core.MayTalk(ctx, a, target)
		if e != nil {
			return out, e
		}
		if !ok {
			return out, ErrGroup
		}
		if _, err = tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1,468))`, target); err != nil {
			return out, err
		}
		tag, e := tx.Exec(ctx, `INSERT INTO dm_participants(room,account)
     SELECT $1,$2 WHERE (SELECT count(*) FROM dm_participants WHERE account=$2)<32`, c.Room, target)
		if e != nil {
			return out, e
		}
		if tag.RowsAffected() != 1 {
			return out, ErrGroup
		}
		out.Notify = []string{a, target}
	case "remove", "revoke":
		// Keep cancellation distinct from removal if the invite was just accepted.
		tag, e := tx.Exec(ctx, `DELETE FROM dm_participants WHERE room=$1 AND account=$2 AND joined=$3`, c.Room, target, c.Action == "remove")
		if e != nil {
			return out, e
		}
		if tag.RowsAffected() != 1 {
			return out, ErrGroup
		}
		out.Notify = ids
		if c.Action == "revoke" {
			out.Notify = []string{a, target}
		}
	case "transfer":
		if len(pending) > 0 || !slices.Contains(ids, target) {
			return out, ErrGroup
		}
		_, err = tx.Exec(ctx, `UPDATE dm_groups SET owner=$2 WHERE id=$1`, c.Room, target)
		out.Notify = ids
	case "rename":
		name := strings.TrimSpace(c.Title)
		if !validGroupTitle(name) {
			return out, ErrGroup
		}
		_, err = tx.Exec(ctx, `UPDATE dm_groups SET title=$2 WHERE id=$1`, c.Room, name)
		out.Notify = append(ids, pending...)
	case "join":
		if joined {
			return out, nil
		}
		_, err = tx.Exec(ctx, `UPDATE dm_participants SET joined=true,joined_after=last.n,seen=last.n FROM (SELECT COALESCE(max(id),0) n FROM dm_group_messages WHERE room=$1) last WHERE room=$1 AND account=$2`, c.Room, a)
		out.Notify = ids
	case "send":
		if !s.limiter.allow("group-send:"+a, 60, time.Now()) {
			return out, ErrGroup
		}
		body := strings.TrimSpace(c.Body)
		if len(ids) < 2 || body == "" || len(body) > 8192 || len(c.Nonce) != 32 {
			return out, ErrGroup
		}
		if _, e := hex.DecodeString(c.Nonce); e != nil {
			return out, ErrGroup
		}
		tag, e := tx.Exec(ctx, `INSERT INTO dm_group_messages(room,author,body,nonce) VALUES($1,$2,$3,$4) ON CONFLICT(room,author,nonce) DO NOTHING`, c.Room, a, body, c.Nonce)
		if e != nil {
			return out, e
		}
		if tag.RowsAffected() > 0 {
			out.Notify = ids
		}
	case "history":
		if c.Before < 0 {
			return out, ErrGroup
		}
		out.Owner = owner
		out.Title = title
		if a == owner {
			out.Pending = pending
		}
		out.Members = ids
		page, e := tx.Query(ctx, `SELECT id,author,body,sent_at FROM dm_group_messages WHERE room=$1 AND id>$2 AND ($3::bigint=0 OR id<$3) ORDER BY id DESC LIMIT 100`, c.Room, since, c.Before)
		if e != nil {
			return out, e
		}
		out.Messages, err = pgx.CollectRows(page, pgx.RowToStructByPos[groupLine])
	case "read":
		if c.Through < 1 {
			return out, ErrGroup
		}
		_, err = tx.Exec(ctx, `UPDATE dm_participants SET seen=greatest(seen,$3) WHERE room=$1 AND account=$2 AND EXISTS(SELECT 1 FROM dm_group_messages WHERE room=$1 AND id=$3)`, c.Room, a, c.Through)
	case "mute":
		_, err = tx.Exec(ctx, `UPDATE dm_participants SET muted=$3 WHERE room=$1 AND account=$2`, c.Room, a, c.Muted)
	default:
		return out, ErrGroup
	}
	return out, err
}

func validGroupTitle(title string) bool {
	return title != "" && utf8.RuneCountInString(title) <= 60 && !strings.ContainsAny(title, "\x00\r\n")
}
