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
	AsPakka    bool `json:"as_pakka,omitempty"`
	staffOnly  bool
	Enroll     bool   `json:"-"` // Set only by the authenticated website proxy.
	Filename   string `json:"filename"`
	Attachment []byte `json:"attachment"`
	Event      string `json:"event"`
	ends       *time.Time
	Category   string `json:"category"`
	Scope      string `json:"scope"`
	Capability string `json:"capability"`
	Effect     string `json:"effect"`
	Seconds    int    `json:"seconds"`
	Before     int64  `json:"before"`
	Search     string `json:"search"`
	Target     string `json:"target"`
	Role       string `json:"role"`
	Action     string `json:"action"`
	Channel    string `json:"channel"`
	Body       string `json:"body"`
	Nonce      string `json:"nonce"`
	Post       int64  `json:"post"`
	Capacity   int    `json:"capacity"`
}
type Channel struct {
	GroupWrite        bool   `json:"group_write,omitempty"`
	NotificationGroup string `json:"notification_group"`
	ChannelMuted      bool   `json:"channel_muted"`
	CategoryMuted     bool   `json:"category_muted"`
	AppMuted          bool   `json:"app_muted"`
	Activity          bool   `json:"activity,omitempty"`
	Category          string `json:"category"`
	History           bool   `json:"history"`
	Manage            bool   `json:"manage"`
	React             bool   `json:"react"`
	Following         bool   `json:"following"`
	Slow              int    `json:"slow"`
	Pending           int    `json:"pending,omitempty"`
	Reports           int    `json:"reports,omitempty"`
	Appeals           int    `json:"appeals,omitempty"`
	Name              string `json:"name"`
	Private           bool   `json:"private"`
	Write             bool   `json:"write"`
	Unread            bool   `json:"unread"`
	UnreadCount       int    `json:"unread_count,omitempty"`
	Muted             bool   `json:"muted"`
}
type Post struct {
	AsPakka     bool       `json:"-"`
	Filename    string     `json:"filename,omitempty"`
	Size        int        `json:"size,omitempty"`
	Event       string     `json:"event,omitempty"`
	Expires     *time.Time `json:"expires,omitempty"`
	Own         bool       `json:"own,omitempty"`
	Pinned      bool       `json:"pinned,omitempty"`
	Likes       int        `json:"likes,omitempty"`
	Liked       bool       `json:"liked,omitempty"`
	Review      string     `json:"review,omitempty"`
	ID          int64      `json:"id"`
	Author      string     `json:"author"`
	Body        string     `json:"body"`
	Created     time.Time  `json:"created"`
	Reply       int64      `json:"reply,omitempty"`
	Capacity    int        `json:"capacity,omitempty"`
	Players     int        `json:"players,omitempty"`
	Joined      bool       `json:"joined,omitempty"`
	Reported    bool       `json:"reported,omitempty"`
	Pending     bool       `json:"pending,omitempty"`
	ReportCount int        `json:"report_count,omitempty"`
}
type Announcement struct {
	Key      string `json:"key"`
	Revision int    `json:"revision"`
	Title    string `json:"title"`
	Body     string `json:"body"`
}
type ActivityEntry struct {
	At      time.Time `json:"at"`
	Channel string    `json:"channel"`
	Action  string    `json:"action"`
	Actor   string    `json:"actor,omitempty"`
	Subject string    `json:"subject,omitempty"`
	Post    int64     `json:"post,omitempty"`
	Detail  string    `json:"detail,omitempty"`
}
type Snapshot struct {
	Welcome       bool                  `json:"welcome,omitempty"`
	Activity      []ActivityEntry       `json:"activity,omitempty"`
	Scopes        []string              `json:"activity_scopes,omitempty"`
	Lobbies       []Lobby               `json:"lobbies,omitempty"`
	Previews      map[int64]PostPreview `json:"previews,omitempty"`
	Filename      string                `json:"filename,omitempty"`
	Attachment    []byte                `json:"attachment,omitempty"`
	Announcements []Announcement        `json:"announcements,omitempty"`
	Events        []Event               `json:"events,omitempty"`
	Offline       []string              `json:"offline,omitempty"`
	Preview       *Channel              `json:"preview,omitempty"`
	Audit         []change              `json:"audit,omitempty"`
	Older         int64                 `json:"older,omitempty"`
	Notices       []Notice              `json:"notices,omitempty"`
	Appeals       []Notice              `json:"appeals,omitempty"`
	Channels      []Channel             `json:"channels"`
	Posts         []Post                `json:"posts"`
	Roles         []string              `json:"roles"`
	Channel       string                `json:"channel"`
}

var customRole = regexp.MustCompile("^[a-z][a-z0-9-]{1,28}$")

func validRole(role string) bool {
	return customRole.MatchString(role) && !slices.Contains([]string{"admin", "pakka", "member", "everyone", "owner"}, role)
}

var ErrCommunity = errors.New("community action unavailable")

// Serialise changes per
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
	if c.Enroll && (c.Action == "" || c.Action == "list") {
		// No roles from the request. Never reset sanctions, grants or preferences.
		if _, err = tx.Exec(ctx, `INSERT INTO community_members(account,roles,welcome_pending) VALUES($1,'{}',true) ON CONFLICT (account) DO NOTHING`, id); err != nil {
			return v, err
		}
	}
	var restricted bool
	var mutes []string
	err = tx.QueryRow(ctx, `SELECT welcome_pending,roles,muted_scopes,coalesce(restricted_until>now(),false) FROM community_members WHERE account=$1 FOR UPDATE`, id).Scan(&v.Welcome, &v.Roles, &mutes, &restricted)
	if errors.Is(err, pgx.ErrNoRows) {
		return v, ErrCommunity
	}
	if err != nil {
		return v, err
	}
	admin := slices.Contains(v.Roles, "admin")
	mod := !restricted && (admin || slices.Contains(v.Roles, "moderator"))
	if c.AsPakka && (c.Action != "send" || c.Capacity != 0 || restricted || !(mod || slices.Contains(v.Roles, "developer"))) {
		return v, ErrCommunity
	}
	if err = c.validateAttachment(); err != nil {
		return v, err
	}
	if c.Action == "download" {
		if c.Post <= 0 {
			return v, ErrCommunity
		}
	}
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
	if c.Action == "category" || c.Action == "override" {
		if !admin || restricted {
			return v, ErrCommunity
		}
		if err = updateSettings(ctx, tx, id, c); err != nil {
			return v, err
		}
		c.Action = "list"
	}
	rr, err := tx.Query(ctx, `SELECT scope,location,role,coalesce(member::text,''),capability,allowed FROM community_rules WHERE member IS NULL OR member=$1 OR $2`, id, admin)
	if err != nil {
		return v, err
	}
	rules, err := pgx.CollectRows(rr, pgx.RowToStructByPos[rule])
	if err != nil {
		return v, err
	}
	if c.Action == "preview" || c.Action == "audit" {
		if !admin || restricted {
			return v, ErrCommunity
		}
		v.Posts = []Post{}
		v.Channels = []Channel{}
		if c.Action == "preview" {
			v.Preview, err = previewAccess(ctx, tx, c, rules, s.CommunityPaused)
		} else {
			var records pgx.Rows
			records, err = tx.Query(ctx, `SELECT coalesce(actor::text,''),coalesce(subject::text,''),action,created FROM community_audit WHERE channel=$1 ORDER BY id DESC LIMIT 50`, c.Channel)
			if err == nil {
				v.Audit, err = pgx.CollectRows(records, pgx.RowToStructByPos[change])
			}
		}
		return v, err
	}
	rows, err := tx.Query(ctx, `SELECT slug,category,audience,NOT readonly OR $2,slow_seconds,coalesce(r.muted,false),
 EXISTS(SELECT 1 FROM community_follows WHERE account=$1 AND channel=slug)
 FROM community_channels LEFT JOIN community_reads r ON channel=slug AND account=$1
 ORDER BY slug='updates' DESC,7 DESC,category,slug`, id, slices.Contains(v.Roles, "publisher"))
	if err != nil {
		return v, err
	}
	type entry struct {
		Name, Category   string
		Audience         []string
		Write            bool
		Slow             int
		Muted, Following bool
	}
	entries, err := pgx.CollectRows(rows, pgx.RowToStructByPos[entry])
	if err != nil {
		return v, err
	}
	visible := []string{}
	index := map[string]int{}
	for _, e := range entries {
		ch, ok := permissions(Channel{Name: e.Name, Category: e.Category, Private: len(e.Audience) > 0, Write: e.Write, Slow: e.Slow, Muted: e.Muted, Following: e.Following}, e.Audience, v.Roles, id, rules, restricted, s.CommunityPaused)
		if !ok {
			continue
		}
		ch.GroupWrite = ch.Category == "platforms" && !ch.Private && ch.History && ch.Write
		index[ch.Name] = len(v.Channels)
		v.Channels = append(v.Channels, ch)
		if ch.History {
			visible = append(visible, ch.Name)
		}
	}
	// The developer shortcut grants no history, posting or management rights.
	scopes, managed := activityAccess(v.Channels, v.Roles, restricted)
	if c.Action == "activity" {
		if len(scopes) == 0 || c.Channel != "logs" {
			return Snapshot{}, ErrCommunity
		}
		out := Snapshot{Scopes: scopes}
		if c.staffOnly {
			return Snapshot{Scopes: scopes, Roles: v.Roles}, nil
		}
		if len(managed) > 0 {
			records, e := tx.Query(ctx, `SELECT created,channel,split_part(action,':',1),coalesce(actor::text,''),coalesce(subject::text,''),coalesce(post,0),CASE WHEN position(':' in action) > 0 THEN substr(action,position(':' in action)+1) ELSE '' END FROM community_audit
    WHERE channel=ANY($1) AND split_part(action,':',1) IN ('remove','dismiss','pin','unpin','warn','restrict','restore','uphold','reverse','slow','channel','category','allow_role','deny_role','pakka_ban')
    ORDER BY id DESC LIMIT 100`, managed)
			if e != nil {
				return Snapshot{}, e
			}
			out.Activity, e = pgx.CollectRows(records, pgx.RowToStructByPos[ActivityEntry])
			if e != nil {
				return Snapshot{}, e
			}
		}
		return out, nil
	}
	if len(scopes) > 0 {
		if i, ok := index["logs"]; ok {
			v.Channels[i].Activity = true
		} else {
			v.Channels = append(v.Channels, Channel{Name: "logs", Category: "staff", Private: true, Activity: true})
			if c.Channel == "logs" && !slices.Contains([]string{"", "list", "mute", "unmute", "read_all"}, c.Action) {
				return Snapshot{}, ErrCommunity
			}
		}
	}
	if (c.Action == "mute" || c.Action == "unmute") && c.Scope != "" && c.Scope != "channel" {
		target := c.Channel
		if c.Target != "" {
			target = c.Target
		}
		i := slices.IndexFunc(v.Channels, func(ch Channel) bool { return ch.Name == target })
		if i < 0 || !slices.Contains([]string{"category", "app"}, c.Scope) {
			return Snapshot{}, ErrCommunity
		}
		key := "app"
		if c.Scope == "category" {
			key = "group:" + notificationGroup(v.Channels[i])
		}
		mutes = slices.DeleteFunc(mutes, func(s string) bool { return s == key })
		if c.Action == "mute" {
			mutes = append(mutes, key)
		}
		if _, err = tx.Exec(ctx, `UPDATE community_members SET muted_scopes=$2 WHERE account=$1`, id, mutes); err != nil {
			return Snapshot{}, err
		}
		c.Action = "list"
	}
	for i := range v.Channels {
		setMutes(&v.Channels[i], mutes)
	}
	if mod {
		modRows, err := tx.Query(ctx, `SELECT p.channel,
 count(*) FILTER(WHERE review<>'' OR EXISTS(SELECT 1 FROM community_reports WHERE post=p.id)),
 count(*) FILTER(WHERE NOT screened)
 FROM community_posts p
 WHERE p.channel=ANY($1) AND NOT removed AND (expires IS NULL OR expires>now()) GROUP BY p.channel`, visible)
		if err != nil {
			return v, err
		}
		for modRows.Next() {
			var name string
			var reports, waiting int
			if err = modRows.Scan(&name, &reports, &waiting); err != nil {
				modRows.Close()
				return v, err
			}
			n := index[name]
			if v.Channels[n].Manage {
				v.Channels[n].Reports = reports
				v.Channels[n].Pending = waiting
			}
		}
		if err = modRows.Err(); err != nil {
			return v, err
		}
		modRows.Close()
		appealRows, err := tx.Query(ctx, `SELECT p.channel, count(*)
 FROM community_notices n
 JOIN community_posts p ON p.id = n.post
 WHERE n.status = 'appealed' AND n.account <> $1 AND p.channel = ANY($2)
 GROUP BY p.channel`, id, visible)
		if err != nil {
			return v, err
		}
		for appealRows.Next() {
			var name string
			var cnt int
			if err = appealRows.Scan(&name, &cnt); err != nil {
				appealRows.Close()
				return v, err
			}
			n := index[name]
			if v.Channels[n].Manage {
				v.Channels[n].Appeals = cnt
			}
		}
		if err = appealRows.Err(); err != nil {
			return v, err
		}
		appealRows.Close()
	}
	unreadRows, err := tx.Query(ctx, `SELECT p.channel, p.author::text, count(*)
 FROM community_posts p LEFT JOIN community_reads r ON r.channel=p.channel AND r.account=$1
 WHERE p.channel=ANY($2) AND NOT p.removed AND (p.expires IS NULL OR p.expires>now())
 AND p.author<>$1 AND p.id>coalesce(r.cursor,0)
 GROUP BY p.channel, p.author`, id, visible)
	if err != nil {
		return v, err
	}
	type unreadBucket struct {
		channel int
		author  string
		count   int
	}
	var buckets []unreadBucket
	for unreadRows.Next() {
		var name, author string
		var cnt int
		if err = unreadRows.Scan(&name, &author, &cnt); err != nil {
			unreadRows.Close()
			return v, err
		}
		buckets = append(buckets, unreadBucket{channel: index[name], author: author, count: cnt})
	}
	if err = unreadRows.Err(); err != nil {
		return v, err
	}
	blocked := map[string]bool{id: false}
	for _, bkt := range buckets {
		if bkt.count <= 0 {
			continue
		}
		if _, known := blocked[bkt.author]; !known {
			b, e := s.Core.Blocked(ctx, id, bkt.author)
			if e != nil {
				return v, e
			}
			blocked[bkt.author] = b
		}
		if !blocked[bkt.author] {
			v.Channels[bkt.channel].UnreadCount += bkt.count
			v.Channels[bkt.channel].Unread = true
		}
	}
	idx := slices.IndexFunc(v.Channels, func(ch Channel) bool { return ch.Name == c.Channel })
	if idx < 0 {
		return v, ErrCommunity
	}
	ch := &v.Channels[idx]
	// Platform discussions can be routed to OpenVerse. Hosting remains a
	// separate expiring Community action with the same write restrictions.
	if c.Action == "host_lobby" {
		if !ch.GroupWrite || c.Capacity < 2 || c.Post != 0 || c.Event != "" || c.Filename != "" || len(c.Attachment) != 0 || referenceID(c.Body) != 0 {
			return v, ErrCommunity
		}
		c.Action = "send"
	}
	if ch.Name == "updates" && ch.History {
		items, e := tx.Query(ctx, `SELECT key,revision,title,body FROM community_announcements ORDER BY updated DESC,key LIMIT 20`)
		if e != nil {
			return v, e
		}
		v.Announcements, e = pgx.CollectRows(items, pgx.RowToStructByPos[Announcement])
		if e != nil {
			return v, e
		}
	}
	mod = ch.Manage
	if err = s.calendar(ctx, tx, id, &c, &v); err != nil {
		return v, err
	}
	if c.Action == "lobbies" {
		if err = s.loadLobbies(ctx, tx, id, &v, blocked); err != nil {
			return Snapshot{}, err
		}
		return v, tx.Commit(ctx)
	}
	if !ch.History && !slices.Contains([]string{"", "list", "read_all", "mute", "unmute", "follow", "unfollow", "appeal"}, c.Action) {
		return v, ErrCommunity
	}
	if c.Channel != "updates" || !ch.History {
		v.Welcome = false
	}
	if c.Action == "dismiss_welcome" {
		if c.Channel != "updates" {
			return v, ErrCommunity
		}
		if _, err = tx.Exec(ctx, `UPDATE community_members SET welcome_pending=false WHERE account=$1 AND welcome_pending`, id); err != nil {
			return v, err
		}
		v.Welcome = false
		c.Action = "list"
	}
	if c.Action == "slow" {
		if !mod || c.Seconds < 0 || c.Seconds > 3600 {
			return v, ErrCommunity
		}
		if _, err = tx.Exec(ctx, `UPDATE community_channels SET slow_seconds=$2 WHERE slug=$1`, c.Channel, c.Seconds); err != nil {
			return v, err
		}
		if _, err = tx.Exec(ctx, `INSERT INTO community_audit(actor,action,channel) VALUES($1,'slow:'||$2::int::text,$3)`, id, c.Seconds, c.Channel); err != nil {
			return v, err
		}
		ch.Slow = c.Seconds
		c.Action = "list"
	}
	if c.Action == "follow" || c.Action == "unfollow" {
		ch.Following = c.Action == "follow"
		query := `DELETE FROM community_follows WHERE account=$1 AND channel=$2`
		if ch.Following {
			query = `INSERT INTO community_follows VALUES($1,$2) ON CONFLICT DO NOTHING`
		}
		if _, err = tx.Exec(ctx, query, id, c.Channel); err != nil {
			return v, err
		}
		c.Action = "list"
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
			v.Channels[i].UnreadCount = 0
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
	if c.Action == "join" {
		var event string
		if e := tx.QueryRow(ctx, `SELECT event FROM community_posts WHERE id=$1 AND channel=$2`, c.Post, c.Channel).Scan(&event); e != nil {
			return v, ErrCommunity
		}
		if event != "" && !slices.ContainsFunc(v.Events, func(e Event) bool {
			return e.ID == event && e.Channel == c.Channel && e.End.After(time.Now()) && !time.Now().Before(e.Start)
		}) {
			return v, ErrCommunity
		}
	}
	if c.Action == "download" {
		var author, event string
		if !ch.History {
			return v, ErrCommunity
		}
		err = tx.QueryRow(ctx, `SELECT author::text,event,filename,attachment FROM community_posts WHERE id=$1 AND channel=$2 AND NOT removed AND attachment IS NOT NULL AND (expires IS NULL OR expires>now())`, c.Post, c.Channel).Scan(&author, &event, &v.Filename, &v.Attachment)
		if err != nil || event != "" {
			return Snapshot{}, ErrCommunity
		}
		if author != id {
			if b, e := s.Core.Blocked(ctx, id, author); e != nil || b {
				return Snapshot{}, ErrCommunity
			}
		}
		return Snapshot{Attachment: v.Attachment, Filename: v.Filename}, tx.Commit(ctx)
	}
	if ref := referenceID(c.Body); c.Action == "send" && ref != 0 {
		sources, e := s.previews(ctx, tx, id, v.Channels, blocked, []int64{ref})
		if e != nil || sources[ref].ID == 0 {
			return Snapshot{}, ErrCommunity
		}
	}
	if err = apply(ctx, tx, id, c, ch, mod); err != nil {
		return v, err
	}
	if !ch.History {
		v.Posts = []Post{}
		return v, tx.Commit(ctx)
	}
	if c.Before < 0 || len(c.Search) > 120 {
		return v, ErrCommunity
	}
	rows, err = tx.Query(ctx, `SELECT as_pakka,filename,coalesce(octet_length(attachment),0),event,expires,author=$2,pinned,(SELECT count(*) FROM community_reactions WHERE post=id),
 EXISTS(SELECT 1 FROM community_reactions WHERE post=id AND account=$2),
 CASE WHEN $3 THEN review ELSE '' END,id,author::text,body,created,coalesce(reply,0),capacity,
 (SELECT count(*) FROM community_attendees WHERE post=id),
 EXISTS(SELECT 1 FROM community_attendees WHERE post=id AND account=$2),
 $3 AND (review<>'' OR EXISTS(SELECT 1 FROM community_reports WHERE post=id)),
 $3 AND NOT screened,
 CASE WHEN $3 THEN (SELECT count(*) FROM community_reports WHERE post=id) ELSE 0 END
 FROM community_posts WHERE channel=$1 AND NOT removed AND (expires IS NULL OR expires>now())
 AND (NOT $4 OR review<>'' OR NOT screened OR EXISTS(SELECT 1 FROM community_reports WHERE post=id))
 AND ($5::bigint=0 OR id<$5) AND ($6::text='' OR strpos(lower(body),lower($6))>0)
 ORDER BY CASE
   WHEN $4 AND review='urgent' THEN 0
   WHEN $4 AND (review<>'' OR EXISTS(SELECT 1 FROM community_reports WHERE post=id)) THEN 1
   ELSE 2
 END,id DESC LIMIT 51`, c.Channel, id, mod, queue, c.Before, strings.TrimSpace(c.Search))
	if err != nil {
		return v, err
	}
	posts, err := pgx.CollectRows(rows, pgx.RowToStructByPos[Post])
	if err != nil {
		return v, err
	}
	v.Posts = []Post{}

	if len(posts) > 50 {
		posts = posts[:50]
		if !queue {
			v.Older = posts[49].ID
		}
	}
	for _, p := range posts {
		if _, ok := blocked[p.Author]; !ok && p.Author != id {
			b, e := s.Core.Blocked(ctx, id, p.Author)
			if e != nil {
				return v, e
			}
			blocked[p.Author] = b
		}
		if p.Event != "" && !slices.ContainsFunc(v.Events, func(e Event) bool { return e.ID == p.Event && e.End.After(time.Now()) }) && !queue {
			continue
		}
		if !blocked[p.Author] {
			v.Posts = append(v.Posts, p)
		}
	}
	if !queue {
		slices.Reverse(v.Posts)
		var ids []int64
		for _, p := range v.Posts {
			if ref := referenceID(p.Body); ref > 0 {
				ids = append(ids, ref)
			}
		}
		v.Previews, err = s.previews(ctx, tx, id, v.Channels, blocked, ids)
		if err != nil {
			return Snapshot{}, err
		}
	}
	return v, tx.Commit(ctx)
}

func apply(ctx context.Context, tx pgx.Tx, id string, c Command, ch *Channel, mod bool) error {
	switch c.Action {
	case "", "list":
		return nil
	case "mute", "unmute", "read":
		if c.Action == "read" {
			if c.Post == 0 {
				if _, err := tx.Exec(ctx, `INSERT INTO community_reads(account,channel,cursor)
    SELECT $1,$2,max(id) FROM community_posts WHERE channel=$2 HAVING max(id) IS NOT NULL
    ON CONFLICT(account,channel) DO UPDATE SET cursor=greatest(community_reads.cursor,excluded.cursor)`, id, c.Channel); err != nil {
					return err
				}
				ch.Unread = false
				ch.UnreadCount = 0
				return nil
			}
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
			ch.UnreadCount = 0
			return nil
		}
		ch.ChannelMuted = c.Action == "mute"
		ch.Muted = ch.ChannelMuted || ch.CategoryMuted || ch.AppMuted
		_, err := tx.Exec(ctx, `INSERT INTO community_reads(account,channel,cursor,muted) VALUES($1,$2,0,$3)
    ON CONFLICT(account,channel) DO UPDATE SET muted=excluded.muted`, id, c.Channel, ch.ChannelMuted)
		return err
	case "send":
		c.Body = strings.TrimSpace(c.Body)
		if !ch.Write || len(c.Body) == 0 || len(c.Body) > 4000 || len(c.Nonce) < 8 || len(c.Nonce) > 100 || c.Capacity < 0 || c.Capacity == 1 || c.Capacity > 64 {
			return ErrCommunity
		}
		var post int64
		err := tx.QueryRow(ctx, `INSERT INTO community_posts(channel,author,body,nonce,capacity,expires,reply,event,filename,attachment,as_pakka)
    SELECT $1,$2,$3,$4,$5,CASE WHEN $5::integer>0 THEN least(now()+interval '2 hours',$8::timestamptz) END,nullif($6::bigint,0),$9,$10,$11,$12
    WHERE ($6=0 OR EXISTS(SELECT 1 FROM community_posts WHERE channel=$1 AND id=$6 AND NOT removed AND (expires IS NULL OR expires>now())))
    AND NOT EXISTS(SELECT 1 FROM community_posts WHERE channel=$1 AND author=$2 AND created>now()-$7::int*interval '1 second')
    AND ($10::text='' OR (SELECT count(*) FROM community_posts WHERE author=$2 AND filename<>'' AND created>now()-interval '1 day')<25)
    AND (SELECT count(*) FROM community_posts WHERE author=$2 AND created>now()-interval '1 minute')<20
    ON CONFLICT(author,nonce) DO NOTHING RETURNING id`, c.Channel, id, c.Body, c.Nonce, c.Capacity, c.Post, ch.Slow, c.ends, c.Event, c.Filename, c.Attachment, c.AsPakka).Scan(&post)
		if errors.Is(err, pgx.ErrNoRows) {
			var same bool
			err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM community_posts WHERE author=$1 AND nonce=$2 AND as_pakka=$10 AND channel=$3 AND body=$4 AND capacity=$5 AND coalesce(reply,0)=$6 AND event=$7 AND filename=$8 AND attachment IS NOT DISTINCT FROM $9::bytea)`, id, c.Nonce, c.Channel, c.Body, c.Capacity, c.Post, c.Event, c.Filename, c.Attachment, c.AsPakka).Scan(&same)
			if err == nil && !same {
				return ErrCommunity
			}
			return err
		}
		if err == nil && c.AsPakka {
			_, err = tx.Exec(ctx, `INSERT INTO community_audit(actor,action,post,channel) VALUES($1,'send_as_pakka',$2,$3)`, id, post, c.Channel)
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
		if !ch.React {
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
			_, err = tx.Exec(ctx, `UPDATE community_posts SET removed=true,filename='',attachment=NULL WHERE id=$1`, c.Post)
		} else {
			_, err = tx.Exec(ctx, `DELETE FROM community_reports WHERE post=$1`, c.Post)
			if err == nil {
				_, err = tx.Exec(ctx, `UPDATE community_posts SET review='', screened=true WHERE id=$1`, c.Post)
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

func notificationGroup(ch Channel) string {
	if ch.Name == "updates" {
		return "Shortcuts"
	}
	switch ch.Category {
	case "start":
		return "Shortcuts"
	case "platforms":
		return "Platforms"
	case "staff":
		return "Staff"
	case "support", "community":
		switch ch.Name {
		case "development", "bugs", "suggestions":
			return "Development"
		case "mario-kart", "splatoon", "openmaker", "minecraft":
			return "Games"
		case "help", "ayuda", "ajuda", "aide", "hilfe", "aiuto", "ヘルプ", "도움말", "pomoc", "hulp", "помощь":
			return "Troubleshooting"
		case "staff":
			return "Staff"
		}
		if ch.Category == "support" {
			return "Troubleshooting"
		}
		return "Community"
	}
	return ch.Category
}
func setMutes(ch *Channel, mutes []string) {
	ch.NotificationGroup = notificationGroup(*ch)
	ch.ChannelMuted = ch.Muted
	ch.CategoryMuted = slices.Contains(mutes, "group:"+ch.NotificationGroup)
	ch.AppMuted = slices.Contains(mutes, "app")
	ch.Muted = ch.ChannelMuted || ch.CategoryMuted || ch.AppMuted
}
