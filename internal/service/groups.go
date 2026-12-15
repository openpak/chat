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
	"openpak/chat/internal/store"
)

var ErrGroup = errors.New("group unavailable")

type GroupCommand struct {
	Filename   string `json:"filename,omitempty"`
	Attachment []byte `json:"attachment,omitempty"`

	Message int64    `json:"message,omitempty"`
	ReplyTo int64    `json:"reply_to,omitempty"`
	Emoji   string   `json:"emoji,omitempty"`
	Pins    bool     `json:"pins,omitempty"`
	Query   string   `json:"query,omitempty"`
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
	Filename  string         `json:"filename,omitempty"`
	Edited    bool           `json:"edited,omitempty"`
	Deleted   bool           `json:"deleted,omitempty"`
	Pinned    bool           `json:"pinned,omitempty"`
	ReplyTo   int64          `json:"reply_to,omitempty"`
	Preview   string         `json:"preview,omitempty"`
	Reactions map[string]int `json:"reactions,omitempty"`
	Mine      []string       `json:"mine,omitempty"`
	ID        int64          `json:"id"`
	Author    string         `json:"author"`
	Body      string         `json:"body"`
	At        time.Time      `json:"at"`
}

// Only the authenticated internal caller may see Notify. The gateway strips
// it before responding. Never return other invitees to a pending participant.
type GroupResult struct {
	// Internal receipt for a newly committed send. No receipt on nonce replay.
	Stored     int64  `json:"stored,omitempty"`
	Filename   string `json:"filename,omitempty"`
	Attachment []byte `json:"attachment,omitempty"`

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
	if c.Filename != "" || c.Attachment != nil {
		file := Command{Action: c.Action, Filename: c.Filename, Attachment: c.Attachment}
		if !s.limiter.allow("private-upload:"+account, 12, time.Now()) || file.validateAttachment() != nil {
			return out, ErrGroup
		}
		c.Attachment = file.Attachment
		if strings.TrimSpace(c.Body) == "" {
			c.Body = c.Filename
		}
	}
	if c.Action == "download_dm" {
		if !uuidRE.MatchString(c.Target) || c.Target == account || c.Message <= 0 {
			return out, ErrGroup
		}
		allowed, err := s.Core.MayTalk(ctx, account, c.Target)
		if err != nil {
			return out, err
		}
		if !allowed {
			return out, ErrGroup
		}
		err = s.Store.QueryRow(ctx, `SELECT filename,attachment FROM messages WHERE id=$1 AND NOT deleted AND attachment IS NOT NULL AND ((from_account=$2 AND to_account=$3) OR (from_account=$3 AND to_account=$2))`, c.Message, account, c.Target).Scan(&out.Filename, &out.Attachment)
		if errors.Is(err, pgx.ErrNoRows) {
			return out, ErrGroup
		}
		return out, err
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
 (SELECT count(*) FROM dm_group_messages m WHERE m.room=g.id AND m.author<>$1 AND NOT m.deleted AND m.id>p.seen AND p.joined),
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
	case "download":
		err = tx.QueryRow(ctx, `SELECT filename,attachment FROM dm_group_messages WHERE id=$1 AND room=$2 AND id>$3 AND NOT deleted AND attachment IS NOT NULL`, c.Message, c.Room, since).Scan(&out.Filename, &out.Attachment)
		if errors.Is(err, pgx.ErrNoRows) {
			return out, ErrGroup
		}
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
		if c.ReplyTo != 0 {
			var visible bool
			if err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM dm_group_messages WHERE room=$1 AND id=$2 AND id>$3 AND NOT deleted)`, c.Room, c.ReplyTo, since).Scan(&visible); err != nil {
				return out, err
			}
			if !visible {
				return out, ErrGroup
			}
		}
		e := tx.QueryRow(ctx, `INSERT INTO dm_group_messages(room,author,body,nonce,reply_to,filename,attachment) VALUES($1,$2,$3,$4,NULLIF($5::bigint,0),$6,$7) ON CONFLICT(room,author,nonce) DO NOTHING RETURNING id`, c.Room, a, body, c.Nonce, c.ReplyTo, c.Filename, c.Attachment).Scan(&out.Stored)
		if errors.Is(e, pgx.ErrNoRows) {
			return out, nil
		}
		if e != nil {
			return out, e
		}
		out.Notify = ids
	case "edit", "delete", "pin", "unpin", "react", "unreact":
		if err = s.changeGroupLine(ctx, tx, a, c, since); err != nil {
			return out, err
		}
		out.Notify = ids
	case "history":
		if c.Before < 0 || utf8.RuneCountInString(c.Query) > 120 || strings.ContainsRune(c.Query, 0) {
			return out, ErrGroup
		}
		out.Owner = owner
		out.Title = title
		if a == owner {
			out.Pending = pending
		}
		out.Members = ids
		// Reply previews obey the same join boundary as the outer message.
		// Never snapshot another member's text or return pre-join message IDs.
		page, e := tx.Query(ctx, `SELECT m.filename,m.edited,m.deleted,m.pinned,coalesce(parent.id,0),
    coalesce(left(parent.body,120),''),
    (SELECT jsonb_object_agg(t.emoji,t.n) FROM (SELECT emoji,count(*) n FROM dm_group_reactions WHERE message=m.id GROUP BY emoji) t),
    ARRAY(SELECT emoji FROM dm_group_reactions WHERE message=m.id AND account=$4 ORDER BY emoji),
    m.id,m.author,m.body,m.sent_at
   FROM dm_group_messages m LEFT JOIN dm_group_messages parent
     ON parent.id=m.reply_to AND parent.room=m.room AND parent.id>$2
   WHERE m.room=$1 AND m.id>$2 AND ($3::bigint=0 OR m.id<$3)
     AND (NOT $5::boolean OR m.pinned)
     AND ($6::text='' OR (NOT m.deleted AND strpos(lower(m.body),lower($6))>0))
   ORDER BY m.id DESC LIMIT 100`, c.Room, since, c.Before, a, c.Pins, strings.TrimSpace(c.Query))
		if e != nil {
			return out, e
		}
		out.Messages, err = pgx.CollectRows(page, pgx.RowToStructByPos[groupLine])
	case "read":
		if c.Through < 1 {
			return out, ErrGroup
		}
		_, err = tx.Exec(ctx, `UPDATE dm_participants SET seen=greatest(seen,$3) WHERE room=$1 AND account=$2 AND EXISTS(SELECT 1 FROM dm_group_messages WHERE room=$1 AND id=$3 AND id>joined_after)`, c.Room, a, c.Through)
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

// groupAction already holds the room lock and has checked messaging permissions.
func (s *Service) changeGroupLine(ctx context.Context, tx pgx.Tx, actor string, c GroupCommand, since int64) error {
	if c.Message <= since || !s.limiter.allow("group-action:"+actor, 120, time.Now()) {
		return ErrGroup
	}
	var author string
	err := tx.QueryRow(ctx, `SELECT author FROM dm_group_messages WHERE id=$1 AND room=$2 AND NOT deleted`, c.Message, c.Room).Scan(&author)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrGroup
	}
	if err != nil {
		return err
	}
	switch c.Action {
	case "edit", "delete":
		if author != actor {
			return ErrGroup
		}
		if c.Action == "edit" {
			body := strings.TrimSpace(c.Body)
			if body == "" || len(body) > 8192 || strings.ContainsRune(body, 0) {
				return ErrGroup
			}
			_, err = tx.Exec(ctx, `UPDATE dm_group_messages SET body=$2, edited=true WHERE id=$1`, c.Message, body)
		} else {
			// Keep the nonce so a retry never resurrects a removed message.
			if _, err = tx.Exec(ctx, `DELETE FROM dm_group_reactions WHERE message=$1`, c.Message); err != nil {
				return err
			}
			_, err = tx.Exec(ctx, `UPDATE dm_group_messages SET body='',filename='',attachment=NULL, deleted=true, edited=false, pinned=false, reply_to=NULL WHERE id=$1`, c.Message)
		}
	case "pin", "unpin":
		_, err = tx.Exec(ctx, `UPDATE dm_group_messages SET pinned=$2 WHERE id=$1`, c.Message, c.Action == "pin")
	case "react", "unreact":
		if !allowedReactions[c.Emoji] {
			return ErrGroup
		}
		if c.Action == "react" {
			// The room lock serializes the count and insertion. At capacity,
			// others can still join any existing reaction.
			var allowed bool
			if err = tx.QueryRow(ctx, `SELECT count(DISTINCT emoji)<$3 OR count(*) FILTER(WHERE emoji=$2)>0 FROM dm_group_reactions WHERE message=$1`, c.Message, c.Emoji, store.ReactionLimit).Scan(&allowed); err != nil {
				return err
			}
			if !allowed {
				return ErrGroup
			}
			_, err = tx.Exec(ctx, `INSERT INTO dm_group_reactions(message,room,account,emoji) VALUES($1,$2,$3,$4) ON CONFLICT DO NOTHING`, c.Message, c.Room, actor, c.Emoji)
		} else {
			_, err = tx.Exec(ctx, `DELETE FROM dm_group_reactions WHERE message=$1 AND account=$2 AND emoji=$3`, c.Message, actor, c.Emoji)
		}
	default:
		return ErrGroup
	}
	return err
}
