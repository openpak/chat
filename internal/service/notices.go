package service

import (
	"context"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
)

type Notice struct {
	Post     int64      `json:"post"`
	Category string     `json:"category"`
	Issued   time.Time  `json:"issued"`
	Count    int        `json:"count"`
	Until    *time.Time `json:"until,omitempty"`
	Status   string     `json:"status"`
	Author   string     `json:"author,omitempty"`
	PostBody string     `json:"post_body,omitempty"`
}

const piracyBanHours = 24 * 365 * 10

type ladder struct{ warnings, hours, days []time.Time }

func recent(events []time.Time, since time.Time) []time.Time {
	return slices.DeleteFunc(events, func(t time.Time) bool { return !t.After(since) })
}

// Replay can shorten a past restriction, never create a new one.
func (l *ladder) add(at time.Time, capHours int) (count, hours int, urgent bool) {
	l.warnings = append(recent(l.warnings, at.AddDate(0, 0, -14)), at)
	count = len(l.warnings)
	if count < 3 || capHours == 0 {
		return
	}
	l.warnings = nil
	l.hours = append(recent(l.hours, at.AddDate(0, 0, -30)), at)
	hours = 1
	if len(l.hours) >= 3 && capHours >= 24 {
		hours = 24
		l.hours = nil
		l.days = append(recent(l.days, at.AddDate(0, 0, -90)), at)
		if len(l.days) >= 3 {
			urgent = true
			l.days = nil
		}
	}
	return
}

func replayNotices(rows []struct {
	At    time.Time
	Hours int
}) (ladder, time.Time) {
	var l ladder
	var until time.Time
	for _, row := range rows {
		at := row.At.UTC()
		if row.Hours >= piracyBanHours {
			if banUntil := at.Add(time.Duration(row.Hours) * time.Hour); banUntil.After(until) {
				until = banUntil
			}
			continue
		}
		_, hours, _ := l.add(at, row.Hours)
		if hours > 0 {
			if t := at.Add(time.Duration(hours) * time.Hour); t.After(until) {
				until = t
			}
		}
	}
	return l, until
}

func replay(ctx context.Context, tx pgx.Tx, author string) (ladder, time.Time, error) {
	rows, err := tx.Query(ctx, `SELECT issued,hours FROM community_notices WHERE account=$1 AND status<>'reversed' ORDER BY issued,post`, author)
	if err != nil {
		return ladder{}, time.Time{}, err
	}
	defer rows.Close()
	var entries []struct {
		At    time.Time
		Hours int
	}
	for rows.Next() {
		var e struct {
			At    time.Time
			Hours int
		}
		if err := rows.Scan(&e.At, &e.Hours); err != nil {
			return ladder{}, time.Time{}, err
		}
		entries = append(entries, e)
	}
	if err := rows.Err(); err != nil {
		return ladder{}, time.Time{}, err
	}
	l, until := replayNotices(entries)
	return l, until, nil
}

func applyPiracyBan(ctx context.Context, tx pgx.Tx, id, room, author string, now time.Time) error {
	if _, err := tx.Exec(ctx, `INSERT INTO community_notices(post,account,category,issued,strikes,hours) VALUES($1::text::bigint,$2,'piracy',$3,3,$4)`, id, author, now, piracyBanHours); err != nil {
		return err
	}
	banUntil := now.UTC().Add(time.Duration(piracyBanHours) * time.Hour)
	if _, err := tx.Exec(ctx, `UPDATE community_members SET restricted_until=greatest(coalesce(restricted_until,now()),$2) WHERE account=$1`, author, banUntil); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, `INSERT INTO community_audit(actor,action,subject,post,channel) VALUES(NULL,'pakka_ban:piracy',$1,$2::text::bigint,$3)`, author, id, room)
	return err
}

// Commit the private inbox row, policy state and assessment together.
// Lock the same membership row as posting and account-role changes.
func (s *Service) recordAssessment(ctx context.Context, id, room, author, decision, category string, remove, ban bool, sent time.Time) error {
	tx, err := s.Store.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var restricted bool
	var last *time.Time
	var roles []string
	if err = tx.QueryRow(ctx, `SELECT coalesce(restricted_until>now(),false),last_incident,roles FROM community_members WHERE account=$1 FOR UPDATE`, author).Scan(&restricted, &last, &roles); err != nil {
		return err
	}
	var eligible bool
	if err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM community_posts WHERE id=$1::text::bigint AND NOT screened AND NOT removed AND author=$2)`, id, author).Scan(&eligible); err != nil || !eligible {
		return err
	}
	staff := slices.Contains(roles, "admin") || slices.Contains(roles, "moderator")
	live := !s.WarningStart.IsZero() && !sent.Before(s.WarningStart) && !staff
	if live && remove {
		if _, err = tx.Exec(ctx, `UPDATE community_posts SET removed=true,filename='',attachment=NULL WHERE id=$1::text::bigint`, id); err != nil {
			return err
		}
		action := "pakka_remove"
		if category != "" {
			action += ":" + category
		}
		if _, err = tx.Exec(ctx, `INSERT INTO community_audit(actor,action,subject,post,channel) VALUES(NULL,$1,$2,$3::text::bigint,$4)`, action, author, id, room); err != nil {
			return err
		}
	}
	switch {
	case live && ban && category == "piracy":
		var now time.Time
		if err = tx.QueryRow(ctx, `UPDATE community_members SET last_incident=greatest(last_incident,$2::timestamptz) WHERE account=$1 RETURNING now()`, author, sent).Scan(&now); err != nil {
			return err
		}
		if err = applyPiracyBan(ctx, tx, id, room, author, now); err != nil {
			return err
		}
		decision = "urgent"
	case live && decision == "warning_review" && slices.Contains([]string{"spam", "harassment", "nsfw", "cheating", "piracy", "other"}, category):
		var now time.Time
		if err = tx.QueryRow(ctx, `UPDATE community_members SET last_incident=greatest(last_incident,$2::timestamptz) WHERE account=$1 RETURNING now()`, author, sent).Scan(&now); err != nil {
			return err
		}
		var pending bool
		if err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM community_notices WHERE account=$1 AND issued>=$2)`, author, sent).Scan(&pending); err != nil {
			return err
		}
		if !restricted && !pending && (last == nil || !sent.Before(last.Add(5*time.Minute))) {
			var repeatPiracy bool
			if category == "piracy" {
				if err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM community_notices WHERE account=$1 AND category='piracy' AND status<>'reversed' AND issued>$2)`, author, now.UTC().Add(-90*24*time.Hour)).Scan(&repeatPiracy); err != nil {
					return err
				}
			}
			if repeatPiracy {
				if err = applyPiracyBan(ctx, tx, id, room, author, now); err != nil {
					return err
				}
				decision = "urgent"
			} else {
				l, _, err := replay(ctx, tx, author)
				if err != nil {
					return err
				}
				count, hours, urgent := l.add(now.UTC(), 24)
				if _, err = tx.Exec(ctx, `INSERT INTO community_notices(post,account,category,issued,strikes,hours) VALUES($1::text::bigint,$2,$3,$4,$5,$6)`, id, author, category, now, count, hours); err != nil {
					return err
				}
				if hours > 0 {
					if _, err = tx.Exec(ctx, `UPDATE community_members SET restricted_until=$2 WHERE account=$1`, author, now.Add(time.Duration(hours)*time.Hour)); err != nil {
						return err
					}
				}
				decision = ""
				if urgent {
					decision = "urgent"
				}
			}
		}
	}
	tag, err := tx.Exec(ctx, `UPDATE community_posts SET screened=true,review=$2 WHERE id=$1::text::bigint AND NOT screened`, id, decision)
	if err != nil || tag.RowsAffected() != 1 {
		return err
	}
	return tx.Commit(ctx)
}

func cases(ctx context.Context, tx pgx.Tx, id string, c Command, mod bool, v *Snapshot) error {
	if c.Action == "appeal" {
		tag, err := tx.Exec(ctx, `UPDATE community_notices SET status='appealed' WHERE post=$1 AND account=$2 AND status='issued'`, c.Post, id)
		if err != nil {
			return err
		}
		if tag.RowsAffected() != 1 {
			return ErrCommunity
		}
	}
	if c.Action == "reverse" || c.Action == "uphold" {
		if !mod {
			return ErrCommunity
		}
		var subject string
		err := tx.QueryRow(ctx, `SELECT n.account::text FROM community_notices n JOIN community_posts p ON p.id=n.post JOIN community_members m ON m.account=n.account
 WHERE n.post=$1 AND n.account<>$2 AND p.channel=$3 AND n.status='appealed' FOR UPDATE OF m,n`, c.Post, id, c.Channel).Scan(&subject)
		if err != nil {
			return ErrCommunity
		}
		status := "upheld"
		if c.Action == "reverse" {
			status = "reversed"
		}
		if _, err = tx.Exec(ctx, `UPDATE community_notices SET status=$2 WHERE post=$1`, c.Post, status); err != nil {
			return err
		}
		if c.Action == "reverse" {
			_, until, e := replay(ctx, tx, subject)
			if e != nil {
				return e
			}
			if _, err = tx.Exec(ctx, `UPDATE community_members SET restricted_until=least(restricted_until,$2) WHERE account=$1 AND restricted_until>now()`, subject, until); err != nil {
				return err
			}
		}
		if _, err = tx.Exec(ctx, `INSERT INTO community_audit(actor,action,subject,post,channel) VALUES($1,$2,$3,$4,$5)`, id, c.Action, subject, c.Post, c.Channel); err != nil {
			return err
		}
	}
	rows, err := tx.Query(ctx, `SELECT post,category,issued,strikes,CASE WHEN hours>0 AND status<>'reversed' THEN issued+hours*interval '1 hour' END,status,'','' FROM community_notices WHERE account=$1 ORDER BY issued DESC LIMIT 50`, id)
	if err != nil {
		return err
	}
	v.Notices, err = pgx.CollectRows(rows, pgx.RowToStructByPos[Notice])
	if err != nil {
		return err
	}
	if !mod {
		return nil
	}
	rows, err = tx.Query(ctx, `SELECT n.post,n.category,n.issued,n.strikes,NULL::timestamptz,n.status,n.account::text,p.body FROM community_notices n JOIN community_posts p ON p.id=n.post
 WHERE n.status='appealed' AND p.channel=$1 AND n.account<>$2 ORDER BY n.issued LIMIT 50`, c.Channel, id)
	if err != nil {
		return err
	}
	v.Appeals, err = pgx.CollectRows(rows, pgx.RowToStructByPos[Notice])
	return err
}
