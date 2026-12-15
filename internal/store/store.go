// Package store holds the chat messages. One Postgres database (`chat`), one
// table: the neutral message is the whole model. Nothing console-shaped
// (PIDs, friend codes, Miiverse ids, NEX frames) is stored here; adapters map
// through the account core, never through this schema.
package store

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

type Message struct {
	Filename                          string
	ReplyTo                           int64
	Pinned                            bool
	Unread                            bool
	ID                                int64
	FromAccount                       string
	ToAccount                         string
	Kind                              string
	Body                              string
	SentAt                            time.Time
	Revision                          int64
	Edited, Deleted                   bool
	SenderReaction, RecipientReaction string
}

var (
	ErrNotFound    = errors.New("chat: not found")
	ErrUnknownKind = errors.New("chat: unknown kind")
)

// DB opens the pool and migrates. Chat's schema is one table; the migration
// runs here so a deployment never needs a second tool.
func DB(ctx context.Context, url string) (*pgxpool.Pool, error) {
	return Open(ctx, url, true)
}

func Open(ctx context.Context, url string, community bool) (*pgxpool.Pool, error) {
	pool, err := pgxpool.New(ctx, url)
	if err != nil {
		return nil, err
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, err
	}
	schemas := []string{schema, titleSchema, groupSchema}
	if community {
		schemas = append(schemas, communitySchema)
	}
	for _, ddl := range schemas {
		if _, err := pool.Exec(ctx, ddl); err != nil {
			pool.Close()
			return nil, err
		}
	}
	return pool, nil
}

const schema = `
CREATE SEQUENCE IF NOT EXISTS messages_id_seq;

CREATE TABLE IF NOT EXISTS messages (
    id           BIGINT PRIMARY KEY DEFAULT nextval('messages_id_seq'),
    from_account UUID NOT NULL,
    to_account   UUID NOT NULL,
    kind         TEXT NOT NULL DEFAULT 'text'
                 CHECK (kind IN ('text','painting','screenshot','app_data')),
    body         TEXT NOT NULL,
    dedup_key    TEXT,
    sent_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (from_account, dedup_key)
);
ALTER TABLE messages ADD COLUMN IF NOT EXISTS revision BIGINT,
 ADD COLUMN IF NOT EXISTS reply_to BIGINT NOT NULL DEFAULT 0,
 ADD COLUMN IF NOT EXISTS pinned BOOLEAN NOT NULL DEFAULT false,
 ADD COLUMN IF NOT EXISTS unread BOOLEAN NOT NULL DEFAULT false,
 ADD COLUMN IF NOT EXISTS edited BOOLEAN NOT NULL DEFAULT false,
 ADD COLUMN IF NOT EXISTS filename TEXT NOT NULL DEFAULT '',
 ADD COLUMN IF NOT EXISTS attachment BYTEA,
 ADD COLUMN IF NOT EXISTS deleted BOOLEAN NOT NULL DEFAULT false,
 ADD COLUMN IF NOT EXISTS sender_reaction TEXT NOT NULL DEFAULT '',
 ADD COLUMN IF NOT EXISTS recipient_reaction TEXT NOT NULL DEFAULT '';
CREATE INDEX IF NOT EXISTS idx_messages_pair ON messages
    (LEAST(from_account, to_account), GREATEST(from_account, to_account), id);
CREATE INDEX IF NOT EXISTS idx_messages_to ON messages (to_account, id);
`

// ValidKind says whether kind is one the neutral store carries. Empty means
// text everywhere; nothing console-specific is ever stored in kind or body.
func ValidKind(kind string) bool {
	switch kind {
	case "", "text", "painting", "screenshot", "app_data":
		return true
	}
	return false
}

// Insert stores one message and returns it. With a non-empty dedup key the
// first write wins; a later attempt with the same key returns the stored
// original and duplicate=true, and the caller does not re-announce it.
func Insert(ctx context.Context, pool *pgxpool.Pool, from, to, kind, body, dedupKey string, replyTo int64, filename string, attachment []byte) (Message, bool, error) {
	if !ValidKind(kind) {
		return Message{}, false, ErrUnknownKind
	}
	if kind == "" {
		kind = "text"
	}
	m := Message{Filename: filename, FromAccount: from, ToAccount: to, Kind: kind, Body: body}
	q, err := lockPair(ctx, pool, from, to)
	if err != nil {
		return Message{}, false, err
	}
	defer q.Rollback(ctx)
	if replyTo != 0 {
		var valid bool
		// A retry can recover a previously stored reply after its parent disappeared.
		err = q.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM messages WHERE id=$1 AND NOT deleted AND kind='text' AND
 ((from_account=$2 AND to_account=$3) OR (from_account=$3 AND to_account=$2)))
 OR EXISTS(SELECT 1 FROM messages WHERE from_account=$2 AND to_account=$3 AND dedup_key=NULLIF($4,'') AND reply_to=$1)`, replyTo, from, to, dedupKey).Scan(&valid)
		if err != nil {
			return Message{}, false, err
		}
		if !valid {
			return Message{}, false, ErrNotFound
		}
		m.ReplyTo = replyTo
	}
	err = q.QueryRow(ctx, `INSERT INTO messages (from_account, to_account, kind, body, dedup_key, unread,reply_to,filename,attachment)
		VALUES ($1, $2, $3, $4, NULLIF($5,''), true,$6,$7,$8)
		ON CONFLICT (from_account, dedup_key) DO NOTHING
		RETURNING id, sent_at`, from, to, kind, body, dedupKey, replyTo, filename, attachment).Scan(&m.ID, &m.SentAt)
	if err == nil {
		return m, false, q.Commit(ctx)
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return Message{}, false, err
	}
	// Conflict: only reachable with a dedup key (NULL keys never collide).
	if dedupKey == "" {
		return Message{}, false, errors.New("chat: insert failed without a conflict target")
	}
	if err := q.QueryRow(ctx, `SELECT id, kind, body, sent_at, edited, deleted, COALESCE(revision,id), sender_reaction, recipient_reaction,reply_to,pinned,filename FROM messages
		WHERE from_account = $1 AND dedup_key = $2`, from, dedupKey).
		Scan(&m.ID, &m.Kind, &m.Body, &m.SentAt, &m.Edited, &m.Deleted, &m.Revision, &m.SenderReaction, &m.RecipientReaction, &m.ReplyTo, &m.Pinned, &m.Filename); err != nil {
		return Message{}, false, err
	}
	return m, true, nil
}

// ByID fetches one message.
func ByID(ctx context.Context, q pgxQuerier, id int64) (Message, error) {
	var m Message
	err := q.QueryRow(ctx, `SELECT id, from_account, to_account, kind, body, sent_at, COALESCE(revision,id),edited,deleted,sender_reaction,recipient_reaction,reply_to,pinned,filename
		FROM messages WHERE id = $1`, id).
		Scan(&m.ID, &m.FromAccount, &m.ToAccount, &m.Kind, &m.Body, &m.SentAt, &m.Revision, &m.Edited, &m.Deleted, &m.SenderReaction, &m.RecipientReaction, &m.ReplyTo, &m.Pinned, &m.Filename)
	if errors.Is(err, pgx.ErrNoRows) {
		return Message{}, ErrNotFound
	}
	return m, err
}

// Conversation lists the exchange between account and peer, oldest first,
// strictly after afterID, capped at limit (server cap 200). The caller has
// already checked that account may read this conversation.
func Conversation(ctx context.Context, q pgxQuerier, account, peer string, afterID int64, limit int32) ([]Message, error) {
	return History(ctx, q, account, peer, afterID, limit, false)
}
func History(ctx context.Context, q pgxQuerier, account, peer string, afterID int64, limit int32, sync bool) ([]Message, error) {
	order := "id"
	if sync {
		order = "COALESCE(revision,id)"
	}
	if limit <= 0 || limit > 200 {
		limit = 200
	}
	rows, err := q.Query(ctx, `SELECT id, from_account, to_account, kind, body, sent_at, COALESCE(revision,id), edited, deleted, sender_reaction, recipient_reaction,reply_to,pinned,filename, (unread AND to_account=$1 AND NOT deleted) FROM messages
		WHERE ((from_account = $1 AND to_account = $2) OR (from_account = $2 AND to_account = $1))
		AND `+order+` > $3 ORDER BY `+order+` LIMIT $4`, account, peer, afterID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Message{}
	for rows.Next() {
		var m Message
		if err := rows.Scan(&m.ID, &m.FromAccount, &m.ToAccount, &m.Kind, &m.Body, &m.SentAt, &m.Revision, &m.Edited, &m.Deleted, &m.SenderReaction, &m.RecipientReaction, &m.ReplyTo, &m.Pinned, &m.Filename, &m.Unread); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

type ConversationHead struct {
	Unread int
	Peer   string
	Newest Message
}

// Conversations returns one row per peer with the newest message in that
// exchange, newest message first.
func Conversations(ctx context.Context, q pgxQuerier, account string) ([]ConversationHead, error) {
	rows, err := q.Query(ctx, `SELECT DISTINCT ON (peer) peer, id, from_account, to_account, kind, body, sent_at, COALESCE(revision,id), edited, deleted, sender_reaction, recipient_reaction,reply_to,pinned, count(*) FILTER(WHERE unread AND NOT deleted AND to_account=$1) OVER(PARTITION BY peer)
		FROM (
			SELECT CASE WHEN from_account = $1 THEN to_account ELSE from_account END AS peer,
			       id, from_account, to_account, kind, body, sent_at, revision, edited, deleted, sender_reaction, recipient_reaction,reply_to,pinned, unread
			FROM messages WHERE from_account = $1 OR to_account = $1
		) t ORDER BY peer, id DESC`, account)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ConversationHead{}
	for rows.Next() {
		var h ConversationHead
		m := &h.Newest
		if err := rows.Scan(&h.Peer, &m.ID, &m.FromAccount, &m.ToAccount, &m.Kind, &m.Body, &m.SentAt, &m.Revision, &m.Edited, &m.Deleted, &m.SenderReaction, &m.RecipientReaction, &m.ReplyTo, &m.Pinned, &h.Unread); err != nil {
			return nil, err
		}
		out = append(out, h)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	// Newest message first, deterministically.
	for i := 1; i < len(out); i++ {
		for j := i; j > 0 && out[j].Newest.ID > out[j-1].Newest.ID; j-- {
			out[j], out[j-1] = out[j-1], out[j]
		}
	}
	return out, nil
}

// DeleteForAccount erases every message the account sent or received (account
// erasure): a conversation with an erased account goes from both sides. Title
// messages sent by or addressed to the account go in the same transaction;
// the two counts come back separately.
func DeleteForAccount(ctx context.Context, pool *pgxpool.Pool, account string) (messages, titleMessages int64, err error) {
	tx, err := pool.Begin(ctx)
	if err != nil {
		return 0, 0, err
	}
	defer tx.Rollback(ctx)
	tag, err := tx.Exec(ctx, `DELETE FROM messages WHERE from_account = $1 OR to_account = $1`, account)
	if err != nil {
		return 0, 0, err
	}
	ttag, err := tx.Exec(ctx, `DELETE FROM title_messages WHERE from_account = $1 OR to_account = $1`, account)
	if err != nil {
		return 0, 0, err
	}
	// Serialize account removal with ownership transfers before deciding
	// which groups must be closed. Lock groups in the same order for concurrent erasures.
	if _, err := tx.Exec(ctx, `SELECT id FROM dm_groups WHERE id IN (SELECT room FROM dm_participants WHERE account=$1) ORDER BY id FOR UPDATE`, account); err != nil {
		return 0, 0, err
	}
	if _, err := tx.Exec(ctx, `DELETE FROM dm_groups WHERE owner=$1`, account); err != nil {
		return 0, 0, err
	}
	if _, err := tx.Exec(ctx, `DELETE FROM dm_participants WHERE account=$1`, account); err != nil {
		return 0, 0, err
	}
	var community bool
	if err := tx.QueryRow(ctx, `SELECT to_regclass('community_members') IS NOT NULL`).Scan(&community); err != nil {
		return 0, 0, err
	}
	if community {
		if _, err := tx.Exec(ctx, `DELETE FROM community_members WHERE account=$1`, account); err != nil {
			return 0, 0, err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, 0, err
	}
	return tag.RowsAffected(), ttag.RowsAffected(), nil
}

// pgxQuerier is what pgxpool.Pool and pgx.Tx both satisfy.

type pgxQuerier interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}

type pgxExecer interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}

// Serialise sequence allocation through commit for this pair only. A reader
// advancing its revision cursor cannot miss a slower concurrent write.
func lockPair(ctx context.Context, p *pgxpool.Pool, a, b string) (pgx.Tx, error) {
	tx, err := p.Begin(ctx)
	if err != nil {
		return nil, err
	}
	_, err = tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended(least($1::uuid,$2::uuid)::text || greatest($1::uuid,$2::uuid)::text,0))`, a, b)
	if err != nil {
		tx.Rollback(ctx)
		return nil, err
	}
	return tx, nil
}

const ReactionLimit = 20

// One space-delimited set in each existing reaction column. The approved
// Unicode sequences never contain spaces. Only mutate under lockPair.
func reactionSet(mine, other, action, value string) (string, error) {
	values := strings.Fields(mine)
	switch action {
	case "react_add":
		if !slices.Contains(values, value) {
			values = append(values, value)
		}
	case "react_remove":
		values = slices.DeleteFunc(values, func(item string) bool { return item == value })
	default: // Original replace/clear command.
		values = strings.Fields(value)
	}
	seen := map[string]bool{}
	for _, item := range append(strings.Fields(other), values...) {
		seen[item] = true
	}
	if len(seen) > ReactionLimit {
		return "", ErrUnknownKind
	}
	return strings.Join(values, " "), nil
}

// Preserve the dedup key on deletion so a late retry can't recreate a DM.
func Change(ctx context.Context, p *pgxpool.Pool, a, b string, id int64, action, value string) (Message, error) {
	tx, err := lockPair(ctx, p, a, b)
	if err != nil {
		return Message{}, err
	}
	defer tx.Rollback(ctx)
	var m Message
	if action == "react" || action == "react_add" || action == "react_remove" {
		var mine, other string
		err = tx.QueryRow(ctx, `SELECT CASE WHEN from_account=$1 THEN sender_reaction ELSE recipient_reaction END,
 CASE WHEN from_account=$1 THEN recipient_reaction ELSE sender_reaction END FROM messages
 WHERE id=$3 AND kind='text' AND NOT deleted AND ((from_account=$1 AND to_account=$2) OR (from_account=$2 AND to_account=$1))`, a, b, id).Scan(&mine, &other)
		if errors.Is(err, pgx.ErrNoRows) {
			return m, ErrNotFound
		}
		if err != nil {
			return m, err
		}
		value, err = reactionSet(mine, other, action, value)
		if err != nil {
			return m, err
		}
		action = "react"
	}
	err = tx.QueryRow(ctx, `UPDATE messages SET revision=nextval('messages_id_seq'),
 pinned=CASE WHEN $4='pin' THEN true WHEN $4 IN ('delete','unpin') THEN false ELSE pinned END,
 reply_to=CASE WHEN $4='delete' THEN 0 ELSE reply_to END,
 filename=CASE WHEN $4='delete' THEN '' ELSE filename END, attachment=CASE WHEN $4='delete' THEN NULL ELSE attachment END,
 body=CASE $4 WHEN 'delete' THEN '' WHEN 'edit' THEN $5 ELSE body END,
 edited=($4='edit' OR edited) AND $4!='delete',deleted=$4='delete',
 sender_reaction=CASE WHEN $4='delete' THEN '' WHEN $4='react' AND from_account=$1 THEN $5 ELSE sender_reaction END,
 recipient_reaction=CASE WHEN $4='delete' THEN '' WHEN $4='react' AND to_account=$1 THEN $5 ELSE recipient_reaction END
 WHERE id=$3 AND kind='text' AND NOT deleted AND
 ((from_account=$1 AND to_account=$2 AND $4 IN ('edit','delete','react','pin','unpin')) OR
 (from_account=$2 AND to_account=$1 AND $4 IN ('react','pin','unpin')))
 RETURNING id,from_account,to_account,kind,body,sent_at,revision,edited,deleted,sender_reaction,recipient_reaction,reply_to,pinned,filename`, a, b, id, action, value).Scan(&m.ID, &m.FromAccount, &m.ToAccount, &m.Kind, &m.Body, &m.SentAt, &m.Revision, &m.Edited, &m.Deleted, &m.SenderReaction, &m.RecipientReaction, &m.ReplyTo, &m.Pinned, &m.Filename)
	if errors.Is(err, pgx.ErrNoRows) {
		return Message{}, ErrNotFound
	}
	if err != nil {
		return Message{}, err
	}
	return m, tx.Commit(ctx)
}

func Read(ctx context.Context, q pgxExecer, account, peer string, through int64) error {
	_, err := q.Exec(ctx, `UPDATE messages SET unread=false WHERE to_account=$1 AND from_account=$2 AND unread AND id<=$3`, account, peer, through)
	return err
}
