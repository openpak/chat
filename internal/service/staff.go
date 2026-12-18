package service

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

var (
	ErrForbiddenMod = errors.New("forbidden")
	ErrInvalidMod   = errors.New("invalid moderation request")
)

type ModerationAction struct {
	At     time.Time `json:"at"`
	Action string    `json:"action"`
	Hours  int       `json:"hours,omitempty"`
	Reason string    `json:"reason,omitempty"`
	Actor  string    `json:"actor,omitempty"`
}

type MemberModerationInfo struct {
	AccountID       string             `json:"account_id"`
	Enrolled        bool               `json:"enrolled"`
	Roles           []string           `json:"roles"`
	Restricted      bool               `json:"restricted"`
	RestrictedUntil *time.Time         `json:"restricted_until,omitempty"`
	NoticesCount    int                `json:"notices_count"`
	WarningsCount   int                `json:"warnings_count"`
	RecentActions   []ModerationAction `json:"recent_actions"`
}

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

// CommunityRoster returns enrolled community members mapped to their highest
// public role ("admin", "developer", "moderator", or "member").
func (s *Service) CommunityRoster(ctx context.Context) (map[string]string, error) {
	out := make(map[string]string)
	if s.CommunityPaused {
		return out, nil
	}
	rows, err := s.Store.Query(ctx, `SELECT account::text, roles FROM community_members
 WHERE restricted_until IS NULL OR restricted_until<=now()
 ORDER BY (roles && ARRAY['admin','developer','moderator']) DESC, account
 LIMIT 5000`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var roles []string
		if err := rows.Scan(&id, &roles); err != nil {
			return nil, err
		}
		badge := "member"
		for _, candidate := range []string{"admin", "developer", "moderator"} {
			if slices.Contains(roles, candidate) {
				badge = candidate
				break
			}
		}
		out[id] = badge
	}
	return out, rows.Err()
}

// EnrollCommunityMembers inserts eligible accounts into community_members
// without overwriting existing roles, sanctions, or welcome state.
func (s *Service) EnrollCommunityMembers(ctx context.Context, accounts []string) (int, error) {
	if s.CommunityPaused {
		return 0, nil
	}
	seen := make(map[string]bool, len(accounts))
	ids := make([]string, 0, len(accounts))
	for _, raw := range accounts {
		id := strings.ToLower(strings.TrimSpace(raw))
		if !uuidRE.MatchString(id) || seen[id] {
			continue
		}
		seen[id] = true
		ids = append(ids, id)
	}
	if len(ids) == 0 {
		return 0, nil
	}
	if s.Store == nil {
		return 0, errors.New("community store unavailable")
	}
	tag, err := s.Store.Exec(ctx, `INSERT INTO community_members(account, roles, welcome_pending)
 SELECT unnest($1::uuid[]), '{}'::text[], true
 ON CONFLICT (account) DO NOTHING`, ids)
	if err != nil {
		return 0, err
	}
	return int(tag.RowsAffected()), nil
}

// MemberModeration returns community roles, mute status, and warning/restriction history for an account.
func (s *Service) MemberModeration(ctx context.Context, accountID string) (MemberModerationInfo, error) {
	id := strings.ToLower(strings.TrimSpace(accountID))
	if !uuidRE.MatchString(id) {
		return MemberModerationInfo{}, ErrBadAccount
	}
	info := MemberModerationInfo{
		AccountID:     id,
		Roles:         []string{},
		RecentActions: []ModerationAction{},
	}
	if s.Store == nil {
		return info, errors.New("community store unavailable")
	}
	var until *time.Time
	var restricted bool
	err := s.Store.QueryRow(ctx, `SELECT roles, restricted_until, coalesce(restricted_until>now(), false)
 FROM community_members WHERE account=$1`, id).Scan(&info.Roles, &until, &restricted)
	if err == nil {
		info.Enrolled = true
		if restricted && until != nil {
			u := until.UTC()
			info.Restricted = true
			info.RestrictedUntil = &u
		}
		if info.Roles == nil {
			info.Roles = []string{}
		}
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return info, err
	}

	if err := s.Store.QueryRow(ctx, `SELECT count(*) FROM community_notices WHERE account=$1 AND status<>'reversed'`, id).Scan(&info.NoticesCount); err != nil {
		return info, err
	}
	if err := s.Store.QueryRow(ctx, `SELECT count(*) FROM community_warnings WHERE account=$1 AND action='warn'`, id).Scan(&info.WarningsCount); err != nil {
		return info, err
	}
	rows, err := s.Store.Query(ctx, `SELECT created, action, hours, reason, coalesce(actor::text, '')
 FROM community_warnings WHERE account=$1 ORDER BY created DESC, id DESC LIMIT 10`, id)
	if err != nil {
		return info, err
	}
	defer rows.Close()
	for rows.Next() {
		var row ModerationAction
		if err := rows.Scan(&row.At, &row.Action, &row.Hours, &row.Reason, &row.Actor); err != nil {
			return info, err
		}
		row.At = row.At.UTC()
		info.RecentActions = append(info.RecentActions, row)
	}
	return info, rows.Err()
}

// ModerateMember records a warning, temporary restriction (mute), or lift against a community member.
func (s *Service) ModerateMember(ctx context.Context, actorID, targetID, action string, hours int, reason string) (MemberModerationInfo, error) {
	actor := strings.ToLower(strings.TrimSpace(actorID))
	target := strings.ToLower(strings.TrimSpace(targetID))
	if !uuidRE.MatchString(actor) || !uuidRE.MatchString(target) {
		return MemberModerationInfo{}, ErrBadAccount
	}
	if actor == target {
		return MemberModerationInfo{}, ErrForbiddenMod
	}

	action = strings.ToLower(strings.TrimSpace(action))
	cleanReason := strings.TrimSpace(reason)
	switch action {
	case "warn":
		if cleanReason == "" || len(cleanReason) > 500 {
			return MemberModerationInfo{}, ErrInvalidMod
		}
		hours = 0
	case "restrict":
		if cleanReason == "" || len(cleanReason) > 500 || hours < 1 || hours > 8760 {
			return MemberModerationInfo{}, ErrInvalidMod
		}
	case "restore":
		if cleanReason == "" {
			cleanReason = "Restriction lifted"
		} else if len(cleanReason) > 500 {
			return MemberModerationInfo{}, ErrInvalidMod
		}
		hours = 0
	default:
		return MemberModerationInfo{}, ErrInvalidMod
	}
	if s.Store == nil {
		return MemberModerationInfo{}, errors.New("community store unavailable")
	}

	tx, err := s.Store.Begin(ctx)
	if err != nil {
		return MemberModerationInfo{}, err
	}
	defer tx.Rollback(ctx)

	var actorRoles []string
	var actorRestricted bool
	if err := tx.QueryRow(ctx, `SELECT roles, coalesce(restricted_until>now(), false) FROM community_members WHERE account=$1`, actor).Scan(&actorRoles, &actorRestricted); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return MemberModerationInfo{}, ErrForbiddenMod
		}
		return MemberModerationInfo{}, err
	}
	isAdmin := slices.Contains(actorRoles, "admin")
	isMod := slices.Contains(actorRoles, "moderator")
	if actorRestricted || (!isAdmin && !isMod) {
		return MemberModerationInfo{}, ErrForbiddenMod
	}

	if _, err := tx.Exec(ctx, `INSERT INTO community_members(account, roles, welcome_pending) VALUES($1, '{}'::text[], true) ON CONFLICT (account) DO NOTHING`, target); err != nil {
		return MemberModerationInfo{}, err
	}
	var targetRoles []string
	if err := tx.QueryRow(ctx, `SELECT roles FROM community_members WHERE account=$1 FOR UPDATE`, target).Scan(&targetRoles); err != nil {
		return MemberModerationInfo{}, err
	}
	if slices.Contains(targetRoles, "admin") {
		return MemberModerationInfo{}, ErrForbiddenMod
	}
	if slices.Contains(targetRoles, "moderator") && !isAdmin {
		return MemberModerationInfo{}, ErrForbiddenMod
	}

	if action == "restrict" {
		if _, err := tx.Exec(ctx, `UPDATE community_members SET restricted_until=now() + ($2::int * interval '1 hour') WHERE account=$1`, target, hours); err != nil {
			return MemberModerationInfo{}, err
		}
	} else if action == "restore" {
		if _, err := tx.Exec(ctx, `UPDATE community_members SET restricted_until=NULL WHERE account=$1`, target); err != nil {
			return MemberModerationInfo{}, err
		}
	}

	if _, err := tx.Exec(ctx, `INSERT INTO community_warnings(account, actor, action, hours, reason) VALUES($1, $2, $3, $4, $5)`,
		target, actor, action, hours, cleanReason); err != nil {
		return MemberModerationInfo{}, err
	}
	auditAction := action
	if action == "restrict" {
		auditAction = fmt.Sprintf("restrict:%dh", hours)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO community_audit(actor, action, subject, channel) VALUES($1, $2, $3, 'profile')`,
		actor, auditAction, target); err != nil {
		return MemberModerationInfo{}, err
	}

	if err := tx.Commit(ctx); err != nil {
		return MemberModerationInfo{}, err
	}
	return s.MemberModeration(ctx, target)
}
