package service

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5"
)

// Only allow-listed public fields from configured, read-only game feeds.
// No per-player upstream calls, administrator credentials or client URLs.
type Event struct {
	ID      string    `json:"id"`
	Channel string    `json:"channel"`
	Game    string    `json:"game"`
	Title   string    `json:"title"`
	Start   time.Time `json:"start"`
	End     time.Time `json:"end"`
	Code    string    `json:"code,omitempty"`
	Detail  string    `json:"detail,omitempty"`
	Remind  bool      `json:"remind,omitempty"`
}
type Calendar struct {
	Cancelled []string
	Checked   time.Time
	Events    []Event
	Offline   []string
}
type Schedule struct{ latest atomic.Pointer[Calendar] }
type gameSource struct{ label, origin string }

func fetchGame(ctx context.Context, url string, out any) bool {
	return fetchCalendar(ctx, url, "", out)
}

func fetchCalendar(ctx context.Context, url, key string, out any) bool {
	req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
	if err != nil {
		return false
	}
	if key != "" {
		req.Header.Set("X-Internal-Key", key)
	}
	hc := http.Client{Timeout: 4 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := hc.Do(req)
	if err != nil {
		return false
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return false
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, 2<<20))
	return err == nil && json.Unmarshal(data, out) == nil
}
func collectGames(ctx context.Context, sources []gameSource, now time.Time) *Calendar {
	cal := &Calendar{Checked: now}
	for _, src := range sources {
		if src.origin == "" {
			continue
		}
		base := strings.TrimRight(src.origin, "/")
		if src.label == "Splatoon 3" {
			var schedule struct {
				Game string
				Vs   []struct {
					Start, End time.Time
					Modes      []struct {
						Kind   string
						Rule   string `json:"rule_name"`
						Stages []int
					}
				}
			}
			if !fetchGame(ctx, base+"/api/v1/schedule.json", &schedule) || schedule.Game != "s3" || schedule.Vs == nil {
				cal.Offline = append(cal.Offline, src.label)
				continue
			}
			for _, slot := range schedule.Vs {
				if slot.Start.IsZero() || !slot.Start.Before(slot.End) || !slot.End.After(now) || slot.Start.After(now.Add(6*time.Hour)) {
					continue
				}
				var details []string
				for _, m := range slot.Modes {
					if len(m.Stages) != 2 || len(m.Kind) > 40 || len(m.Rule) > 40 {
						continue
					}
					details = append(details, strings.ReplaceAll(fmt.Sprintf("%s · %s · stages %d / %d", m.Kind, m.Rule, m.Stages[0], m.Stages[1]), "_", " "))
				}
				if len(details) > 0 {
					cal.Events = append(cal.Events, Event{ID: fmt.Sprintf("s3/%d", slot.Start.Unix()), Channel: "splatoon", Game: src.label, Title: "Stage rotation", Start: slot.Start, End: slot.End, Detail: strings.Join(details, "\n")})
				}
			}
			continue
		}
		var cups struct {
			Items []struct {
				ID         uint32
				Official   bool
				Name       string
				Start, End time.Time
				Code       string  `json:"community_code"`
				Scores     []int64 `json:"team_scores"`
			}
		}
		if !fetchGame(ctx, base+"/api/v1/tournaments?official=true&limit=20", &cups) || cups.Items == nil {
			cal.Offline = append(cal.Offline, src.label)
			continue
		}
		for _, cup := range cups.Items {
			if !cup.Official || cup.ID == 0 || cup.Start.IsZero() || !cup.End.After(cup.Start) || cup.End.Before(now.Add(-24*time.Hour)) || len(cup.Name) > 180 || len(cup.Code) > 32 {
				continue
			}
			e := Event{ID: fmt.Sprintf("%s/%d", src.label, cup.ID), Channel: "mario-kart", Game: src.label, Title: cup.Name, Start: cup.Start, End: cup.End}
			if cup.End.After(now) {
				e.Code = cup.Code
			}
			if len(cup.Scores) == 2 {
				e.Detail = fmt.Sprintf("Team scores · %d – %d", cup.Scores[0], cup.Scores[1])
			}
			cal.Events = append(cal.Events, e)
		}
	}
	slices.SortStableFunc(cal.Events, func(a, b Event) int { return a.Start.Compare(b.Start) })
	return cal
}

// Keep routing local. Pakka can supply times and labels, never a channel,
// room code, reminder or permission.
func (cal *Calendar) addSpecials(ctx context.Context, origin, key string) {
	var feed struct {
		Cancelled []string
		Events    []Event
		Offline   []string
	}
	if key == "" || !fetchCalendar(ctx, strings.TrimRight(origin, "/")+"/v1/community/calendar", key, &feed) || feed.Events == nil {
		cal.Offline = append(cal.Offline, "Special events")
		return
	}
	cal.Offline = append(cal.Offline, feed.Offline...)
	for _, id := range feed.Cancelled {
		if strings.HasPrefix(id, "special/") && len(id) <= 64 {
			cal.Cancelled = append(cal.Cancelled, id)
		}
	}
	for _, e := range feed.Events {
		if !strings.HasPrefix(e.ID, "special/") || len(e.ID) > 64 || e.Title == "" || len(e.Title) > 240 || len(e.Detail) > 512 || e.Start.IsZero() || !e.End.After(e.Start) || !e.End.After(cal.Checked) {
			continue
		}
		switch e.Game {
		case "Splatoon", "Splatoon 2", "Splatoon 3":
			e.Channel = "splatoon"
		case "ARMS", "Tetris 99", "Pokémon Scarlet & Violet":
			e.Channel = "switch"
		default:
			continue
		}
		e.Code, e.Remind = "", false
		cal.Events = append(cal.Events, e)
	}
	slices.SortStableFunc(cal.Events, func(a, b Event) int { return a.Start.Compare(b.Start) })
}
func (s *Schedule) Refresh(ctx context.Context, wiiu, sw, splat, pakkaURL, pakkaKey string) {
	sources := []gameSource{{"Mario Kart 8 · Wii U", wiiu}, {"Mario Kart 8 Deluxe · Switch", sw}, {"Splatoon 3", splat}}
	for {
		cal := collectGames(ctx, sources, time.Now().UTC())
		cal.addSpecials(ctx, pakkaURL, pakkaKey)
		s.latest.Store(cal)
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Minute):
		}
	}
}

func (s *Service) calendar(ctx context.Context, tx pgx.Tx, id string, c *Command, v *Snapshot) error {
	cal := s.Schedule.latest.Load()
	if cal != nil && time.Since(cal.Checked) < 2*time.Minute {
		v.Offline = cal.Offline
		for _, ev := range cal.Events {
			if !slices.ContainsFunc(v.Channels, func(ch Channel) bool { return ch.Name == ev.Channel && ch.History }) {
				continue
			}
			if !ev.End.After(time.Now()) {
				ev.Code = ""
			}
			v.Events = append(v.Events, ev)
		}
	}
	if c.Action == "remind" || c.Action == "forget" || c.Action == "send" && c.Event != "" {
		i := slices.IndexFunc(v.Events, func(e Event) bool { return e.ID == c.Event })
		if i < 0 || !v.Events[i].End.After(time.Now()) {
			return ErrCommunity
		}
		e := v.Events[i]
		switch c.Action {
		case "send":
			if c.Channel != e.Channel || c.Capacity < 2 || time.Now().Before(e.Start) {
				return ErrCommunity
			}
			c.ends = &e.End
		case "remind", "forget":
			sql := `DELETE FROM community_reminders WHERE account=$1 AND event=$2`
			if c.Action == "remind" {
				sql = `INSERT INTO community_reminders(account,event,expires) VALUES($1,$2,$3) ON CONFLICT(account,event) DO UPDATE SET expires=excluded.expires`
			}
			args := []any{id, c.Event}
			if c.Action == "remind" {
				args = append(args, e.End)
			}
			if _, err := tx.Exec(ctx, sql, args...); err != nil {
				return err
			}
			c.Action = "list"
		}
	}
	if len(v.Events) == 0 {
		return nil
	}
	rows, err := tx.Query(ctx, `SELECT event FROM community_reminders WHERE account=$1 AND expires>now()`, id)
	if err != nil {
		return err
	}
	saved, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return err
	}
	for i, e := range v.Events {
		v.Events[i].Remind = slices.Contains(saved, e.ID)
	}
	return nil
}

// PublicCalendar copies only the game feed, never member reminders or chat
// data. The publisher must distinguish a missing snapshot from an empty one.
func (s *Schedule) PublicCalendar(now time.Time) *Calendar {
	cal := s.latest.Load()
	if cal == nil || now.Before(cal.Checked) || now.Sub(cal.Checked) >= 2*time.Minute {
		return nil
	}
	out := &Calendar{Checked: cal.Checked, Events: []Event{}, Cancelled: slices.Clone(cal.Cancelled), Offline: slices.Clone(cal.Offline)}
	for _, e := range cal.Events {
		if !e.End.After(now) {
			continue
		}
		e.Remind = false
		e.Channel = ""
		if !strings.HasPrefix(e.ID, "Mario Kart 8") {
			e.Code = ""
		}
		out.Events = append(out.Events, e)
	}
	return out
}
