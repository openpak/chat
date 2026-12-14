package service

import (
	"context"
	"errors"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

type Command struct {
	Target   string `json:"target"`
	Role     string `json:"role"`
	Action   string `json:"action"`
	Channel  string `json:"channel"`
	Body     string `json:"body"`
	Nonce    string `json:"nonce"`
	Post     int64  `json:"post"`
	Capacity int    `json:"capacity"`
}
type Channel struct {
	Reports int    `json:"reports,omitempty"`
	Name    string `json:"name"`
	Private bool   `json:"private"`
	Write   bool   `json:"write"`
	Unread  bool   `json:"unread"`
	Muted   bool   `json:"muted"`
}
type Post struct {
	Own      bool      `json:"own,omitempty"`
	Pinned   bool      `json:"pinned,omitempty"`
	Likes    int       `json:"likes,omitempty"`
	Liked    bool      `json:"liked,omitempty"`
	Review   string    `json:"review,omitempty"`
	ID       int64     `json:"id"`
	Author   string    `json:"author"`
	Body     string    `json:"body"`
	Created  time.Time `json:"created"`
	Reply    int64     `json:"reply,omitempty"`
	Capacity int       `json:"capacity,omitempty"`
	Players  int       `json:"players,omitempty"`
	Joined   bool      `json:"joined,omitempty"`
	Reported bool      `json:"reported,omitempty"`
}
type Snapshot struct {
	Notices  []Notice  `json:"notices,omitempty"`
	Appeals  []Notice  `json:"appeals,omitempty"`
	Channels []Channel `json:"channels"`
	Posts    []Post    `json:"posts"`
	Roles    []string  `json:"roles"`
	Channel  string    `json:"channel"`
}

var customRole = regexp.MustCompile("^[a-z][a-z0-9-]{1,28}$")

func validRole(role string) bool {
	return customRole.MatchString(role) && !slices.Contains([]string{"admin", "pakka", "member", "everyone", "owner"}, role)
}

var ErrCommunity = errors.New("community action unavailable")

// Membership is provisioned out of band for the pilot. Serialise changes per
// member and lock the parent post when competing for the last room slot.
func (s *Service) Community(ctx context.Context, id string, c Command) (Snapshot, error) {
	var v Snapshot
	if !uuidRE.MatchString(id) {
		return v, ErrCommunity
	}
	if c.Channel == "" {
		c.Channel = "updates"
	}
	v.Channel = c.Channel
	tx, err := s.Store.Begin(ctx)
	if err != nil {
		return v, err
	}
	defer tx.Rollback(ctx)
	var restricted bool
	err = tx.QueryRow(ctx, `SELECT roles,coalesce(restricted_until>now(),false) FROM community_members WHERE account=$1 FOR UPDATE`, id).Scan(&v.Roles, &restricted)
	if errors.Is(err, pgx.ErrNoRows) {
		return v, ErrCommunity
	}
	if err != nil {
		return v, err
	}
	admin := slices.Contains(v.Roles, "admin")
	mod := !restricted && (admin || slices.Contains(v.Roles, "moderator"))
	if c.Action == "create_private" || c.Action == "allow_role" || c.Action == "deny_role" {
		if !admin || restricted || !validRole(c.Role) || !customRole.MatchString(c.Channel) {
			return v, ErrCommunity
		}
		sql := map[string]string{
			"create_private": `INSERT INTO community_channels(slug,audience) VALUES($1,ARRAY[$2::text]) ON CONFLICT DO NOTHING`,
			"allow_role":     `UPDATE community_channels SET audience=array_append(audience,$2) WHERE slug=$1 AND cardinality(audience)>0 AND NOT ($2=ANY(audience))`,
			"deny_role":      `UPDATE community_channels SET audience=array_remove(audience,$2) WHERE slug=$1 AND cardinality(audience)>1 AND $2=ANY(audience)`,
		}[c.Action]
		tag, e := tx.Exec(ctx, sql, c.Channel, c.Role)
		if e != nil {
			return v, e
		}
		if tag.RowsAffected() != 1 {
			return v, ErrCommunity
		}
		if _, err = tx.Exec(ctx, `INSERT INTO community_audit(actor,action,channel) VALUES($1,$2,$3)`, id, c.Action+":"+c.Role, c.Channel); err != nil {
			return v, err
		}
		c.Action = "list"
	}
	rows, err := tx.Query(ctx, `SELECT CASE WHEN $5 THEN
 (SELECT count(*) FROM community_posts p WHERE p.channel=slug AND NOT removed AND (expires IS NULL OR expires>now())
 AND (review<>'' OR EXISTS(SELECT 1 FROM community_reports WHERE post=p.id))) ELSE 0 END,
 slug,cardinality(audience)>0,NOT readonly OR $4,
 ARRAY(SELECT DISTINCT author::text FROM community_posts p WHERE p.channel=slug AND NOT removed AND author<>$1 AND p.id>coalesce(r.cursor,0) AND (expires IS NULL OR expires>now())),
 coalesce(r.muted,false)
 FROM community_channels LEFT JOIN community_reads r ON channel=slug AND account=$1
 WHERE cardinality(audience)=0 OR audience && $2::text[] OR $3 ORDER BY slug='updates' DESC,slug`, id, v.Roles, admin, slices.Contains(v.Roles, "publisher"), mod)
	if err != nil {
		return v, err
	}
	var pending [][]string
	v.Channels, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (Channel, error) {
		var ch Channel
		var authors []string
		e := row.Scan(&ch.Reports, &ch.Name, &ch.Private, &ch.Write, &authors, &ch.Muted)
		pending = append(pending, authors)
		return ch, e
	})
	if err != nil {
		return v, err
	}
	blocked := map[string]bool{id: false}
	for i, authors := range pending {
		for _, author := range authors {
			if _, known := blocked[author]; !known {
				b, e := s.Core.Blocked(ctx, id, author)
				if e != nil {
					return v, e
				}
				blocked[author] = b
			}
			if !blocked[author] {
				v.Channels[i].Unread = true
				break
			}
		}
	}
	idx := slices.IndexFunc(v.Channels, func(ch Channel) bool { return ch.Name == c.Channel })
	if idx < 0 {
		return v, ErrCommunity
	}
	ch := &v.Channels[idx]
	if restricted || s.CommunityPaused {
		for i := range v.Channels {
			v.Channels[i].Write = false
		}
	}
	if c.Action == "read_all" {
		for i, channel := range v.Channels {
			if !channel.Unread {
				continue
			}
			_, e := tx.Exec(ctx, `INSERT INTO community_reads(account,channel,cursor)
 SELECT $1,$2,max(id) FROM community_posts WHERE channel=$2 HAVING max(id) IS NOT NULL
 ON CONFLICT(account,channel) DO UPDATE SET cursor=greatest(community_reads.cursor,excluded.cursor)`, id, channel.Name)
			if e != nil {
				return v, e
			}
			v.Channels[i].Unread = false
		}
		c.Action = "list"
	}
	if c.Action == "grant" || c.Action == "revoke" {
		if restricted || !admin || !uuidRE.MatchString(c.Target) || strings.EqualFold(id, c.Target) || !validRole(c.Role) {
			return v, ErrCommunity
		}
		tag, e := tx.Exec(ctx, `UPDATE community_members SET roles=CASE WHEN $3 THEN array_append(array_remove(roles,$2),$2) ELSE array_remove(roles,$2) END WHERE account=$1 AND NOT ('admin'=ANY(roles))`, c.Target, c.Role, c.Action == "grant")
		if e != nil {
			return v, e
		}
		if tag.RowsAffected() != 1 {
			return v, ErrCommunity
		}
		if _, err = tx.Exec(ctx, `INSERT INTO community_audit(actor,action,subject) VALUES($1,$2,$3)`, id, c.Action+":"+c.Role, c.Target); err != nil {
			return v, err
		}
		c.Action = "list"
	}
	if c.Action == "join" || c.Action == "like" || (c.Action == "send" && c.Post != 0) {
		var host string
		if err = tx.QueryRow(ctx, `SELECT author::text FROM community_posts WHERE channel=$1 AND id=$2 AND NOT removed`, c.Channel, c.Post).Scan(&host); err != nil {
			return v, ErrCommunity
		}
		if host != id {
			b, e := s.Core.Blocked(ctx, id, host)
			if e != nil || b {
				return v, ErrCommunity
			}
		}
	}
	if err = cases(ctx, tx, id, c, mod && !restricted, &v); err != nil {
		return v, err
	}
	if slices.Contains([]string{"appeal", "reverse", "uphold"}, c.Action) {
		c.Action = "list"
	}
	queue := c.Action == "queue"
	if queue {
		if !mod {
			return v, ErrCommunity
		}
		c.Action = "list"
	}
	if err = apply(ctx, tx, id, c, ch, mod); err != nil {
		return v, err
	}
	rows, err = tx.Query(ctx, `SELECT author=$2,pinned,(SELECT count(*) FROM community_reactions WHERE post=id),
 EXISTS(SELECT 1 FROM community_reactions WHERE post=id AND account=$2),
 CASE WHEN $3 THEN review ELSE '' END,id,author::text,body,created,coalesce(reply,0),capacity,
 (SELECT count(*) FROM community_attendees WHERE post=id),
 EXISTS(SELECT 1 FROM community_attendees WHERE post=id AND account=$2),
 $3 AND (review<>'' OR EXISTS(SELECT 1 FROM community_reports WHERE post=id))
 FROM community_posts WHERE channel=$1 AND NOT removed AND (expires IS NULL OR expires>now())
 AND (NOT $4 OR review<>'' OR EXISTS(SELECT 1 FROM community_reports WHERE post=id))
 ORDER BY CASE WHEN $4 AND review='urgent' THEN 0 ELSE 1 END,pinned DESC,id DESC LIMIT 50`, c.Channel, id, mod, queue)
	if err != nil {
		return v, err
	}
	posts, err := pgx.CollectRows(rows, pgx.RowToStructByPos[Post])
	if err != nil {
		return v, err
	}
	v.Posts = []Post{}

	for _, p := range posts {
		if _, ok := blocked[p.Author]; !ok && p.Author != id {
			b, e := s.Core.Blocked(ctx, id, p.Author)
			if e != nil {
				return v, e
			}
			blocked[p.Author] = b
		}
		if !blocked[p.Author] {
			v.Posts = append(v.Posts, p)
		}
	}
	if !queue {
		slices.Reverse(v.Posts)
	}
	return v, tx.Commit(ctx)
}

func apply(ctx context.Context, tx pgx.Tx, id string, c Command, ch *Channel, mod bool) error {
	switch c.Action {
	case "", "list":
		return nil
	case "mute", "unmute", "read":
		if c.Action == "read" {
			tag, err := tx.Exec(ctx, `INSERT INTO community_reads(account,channel,cursor)
    SELECT $1,$2,id FROM community_posts WHERE id=$3 AND channel=$2
    ON CONFLICT(account,channel) DO UPDATE SET cursor=greatest(community_reads.cursor,excluded.cursor)`, id, c.Channel, c.Post)
			if err != nil {
				return err
			}
			if tag.RowsAffected() == 0 {
				return ErrCommunity
			}
			ch.Unread = false
			return nil
		}
		ch.Muted = c.Action == "mute"
		_, err := tx.Exec(ctx, `INSERT INTO community_reads(account,channel,cursor,muted) VALUES($1,$2,0,$3)
    ON CONFLICT(account,channel) DO UPDATE SET muted=excluded.muted`, id, c.Channel, ch.Muted)
		return err
	case "send":
		c.Body = strings.TrimSpace(c.Body)
		if !ch.Write || len(c.Body) == 0 || len(c.Body) > 4000 || len(c.Nonce) < 8 || len(c.Nonce) > 100 || c.Capacity < 0 || c.Capacity == 1 || c.Capacity > 64 {
			return ErrCommunity
		}
		var post int64
		err := tx.QueryRow(ctx, `INSERT INTO community_posts(channel,author,body,nonce,capacity,expires,reply)
    SELECT $1,$2,$3,$4,$5,CASE WHEN $5::integer>0 THEN now()+interval '2 hours' END,nullif($6::bigint,0)
    WHERE ($6=0 OR EXISTS(SELECT 1 FROM community_posts WHERE channel=$1 AND id=$6 AND NOT removed))
    AND (SELECT count(*) FROM community_posts WHERE author=$2 AND created>now()-interval '1 minute')<20
    ON CONFLICT(author,nonce) DO NOTHING RETURNING id`, c.Channel, id, c.Body, c.Nonce, c.Capacity, c.Post).Scan(&post)
		if errors.Is(err, pgx.ErrNoRows) {
			var same bool
			err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM community_posts WHERE author=$1 AND nonce=$2 AND channel=$3 AND body=$4 AND capacity=$5 AND coalesce(reply,0)=$6)`, id, c.Nonce, c.Channel, c.Body, c.Capacity, c.Post).Scan(&same)
			if err == nil && !same {
				return ErrCommunity
			}
			return err
		}
		if err != nil || c.Capacity == 0 {
			return err
		}
		_, err = tx.Exec(ctx, `INSERT INTO community_attendees VALUES($1,$2)`, post, id)
		return err
	case "report", "remove", "join", "leave", "dismiss", "like", "unlike", "pin", "unpin":
	default:
		return ErrCommunity
	}
	var capacity int
	var author string
	err := tx.QueryRow(ctx, `SELECT capacity,author::text FROM community_posts WHERE id=$1 AND channel=$2 AND NOT removed AND (expires IS NULL OR expires>now()) FOR UPDATE`, c.Post, c.Channel).Scan(&capacity, &author)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrCommunity
	}
	if err != nil {
		return err
	}
	switch c.Action {
	case "like", "unlike":
		if !ch.Write {
			return ErrCommunity
		}
		if c.Action == "like" {
			_, err = tx.Exec(ctx, `INSERT INTO community_reactions VALUES($1,$2) ON CONFLICT DO NOTHING`, c.Post, id)
		} else {
			_, err = tx.Exec(ctx, `DELETE FROM community_reactions WHERE post=$1 AND account=$2`, c.Post, id)
		}
	case "pin", "unpin":
		if !mod {
			return ErrCommunity
		}
		_, err = tx.Exec(ctx, `UPDATE community_posts SET pinned=$2 WHERE id=$1`, c.Post, c.Action == "pin")
		if err == nil {
			_, err = tx.Exec(ctx, `INSERT INTO community_audit(actor,action,subject,post,channel) VALUES($1,$2,$3,$4,$5)`, id, c.Action, author, c.Post, c.Channel)
		}
	case "report":
		_, err = tx.Exec(ctx, `INSERT INTO community_reports VALUES($1,$2) ON CONFLICT DO NOTHING`, c.Post, id)
	case "remove", "dismiss":
		if !mod && !(c.Action == "remove" && author == id) {
			return ErrCommunity
		}
		if c.Action == "remove" {
			_, err = tx.Exec(ctx, `UPDATE community_posts SET removed=true WHERE id=$1`, c.Post)
		} else {
			_, err = tx.Exec(ctx, `DELETE FROM community_reports WHERE post=$1`, c.Post)
			if err == nil {
				_, err = tx.Exec(ctx, `UPDATE community_posts SET review='' WHERE id=$1`, c.Post)
			}
		}
		if err == nil {
			_, err = tx.Exec(ctx, `INSERT INTO community_audit(actor,action,subject,post,channel) VALUES($1,$2,$3,$4,$5)`, id, c.Action, author, c.Post, c.Channel)
		}
	case "leave":
		if capacity == 0 {
			return ErrCommunity
		}
		if id == author {
			_, err = tx.Exec(ctx, `UPDATE community_posts SET expires=now() WHERE id=$1`, c.Post)
			return err
		}
		_, err = tx.Exec(ctx, `DELETE FROM community_attendees WHERE post=$1 AND account=$2`, c.Post, id)
	case "join":
		if !ch.Write || capacity == 0 {
			return ErrCommunity
		}
		var tagCount int
		err = tx.QueryRow(ctx, `SELECT count(*) FROM community_attendees WHERE post=$1 AND account<>$2`, c.Post, id).Scan(&tagCount)
		if err != nil {
			return err
		}
		if tagCount >= capacity {
			return ErrCommunity
		}
		_, err = tx.Exec(ctx, `INSERT INTO community_attendees VALUES($1,$2) ON CONFLICT DO NOTHING`, c.Post, id)
	}
	return err
}
