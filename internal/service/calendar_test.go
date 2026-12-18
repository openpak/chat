package service

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"openpak/chat/internal/store"
	"os"
	"testing"
	"time"
)

func TestGameCalendar(t *testing.T) {
	now := time.Now().UTC()
	start, end := now.Add(-time.Hour), now.Add(time.Hour)
	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" || r.Header.Get("X-Internal-Key") != "" {
			t.Error("unexpected credentials")
		}
		switch r.URL.Path {
		case "/api/v1/tournaments":
			if r.URL.Query().Get("official") != "true" {
				t.Error("unfiltered cups")
			}
			json.NewEncoder(w).Encode(map[string]any{"items": []any{
				map[string]any{"id": 42, "official": true, "start": start, "end": end, "name": "Cup", "community_code": "1234"},
				map[string]any{"id": 12, "official": false, "start": start, "end": end, "community_code": "private"},
			}})
		case "/api/v1/schedule.json":
			json.NewEncoder(w).Encode(map[string]any{"game": "s3", "vs": []any{map[string]any{"start": start, "end": end, "modes": []any{map[string]any{"kind": "regular", "rule_name": "turf_war", "stages": []int{1, 2}}}}}})
		default:
			w.WriteHeader(503)
		}
	}))
	defer source.Close()
	sources := []gameSource{{"Wii U", source.URL}, {"Switch", source.URL}, {"Splatoon 3", source.URL}, {"Down", source.URL + "/down"}}
	c := collectGames(t.Context(), sources, now)
	if len(c.Events) != 3 || len(c.Offline) != 1 || c.Events[0].ID == c.Events[1].ID || c.Events[0].Code != "1234" || c.Events[2].Channel != "splatoon" {
		t.Fatal(c)
	}
	c = collectGames(t.Context(), sources, now.Add(2*time.Hour))
	if len(c.Events) != 2 || c.Events[0].Code != "" {
		t.Fatal("expired codes or rotation")
	}
}

func TestGameCalendarTeamScores(t *testing.T) {
	now := time.Now().UTC()
	start, end := now.Add(-time.Hour), now.Add(time.Hour)
	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{"items": []any{
			map[string]any{"id": 1, "official": true, "start": start, "end": end, "name": "Four", "team_scores": []int{420, 380, 7, 6}},
			map[string]any{"id": 2, "official": true, "start": start, "end": end, "name": "Zero", "team_scores": []int{0, 0, 0, 0}},
			map[string]any{"id": 3, "official": true, "start": start, "end": end, "name": "Two", "team_scores": []int{10, 20}},
			map[string]any{"id": 4, "official": true, "start": start, "end": end, "name": "One", "team_scores": []int{10}},
			map[string]any{"id": 5, "official": true, "start": start, "end": end, "name": "None"},
		}})
	}))
	defer source.Close()
	c := collectGames(t.Context(), []gameSource{{"Switch", source.URL}}, now)
	want := []string{"Team scores · 420 – 380", "Team scores · 0 – 0", "Team scores · 10 – 20", "", ""}
	if len(c.Events) != len(want) {
		t.Fatalf("got %d events, want %d: %+v", len(c.Events), len(want), c.Events)
	}
	for i, w := range want {
		if c.Events[i].Detail != w {
			t.Errorf("event %d (%s): got detail %q, want %q", i, c.Events[i].Title, c.Events[i].Detail, w)
		}
	}
}

func TestEventRoomAndReminder(t *testing.T) {
	url := os.Getenv("CHAT_POLICY_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("no isolated policy DB")
	}
	ctx := t.Context()
	pool, err := store.DB(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	const id = "44444444-4444-4444-4444-444444444444"
	if _, err = pool.Exec(ctx, `INSERT INTO community_members(account) VALUES($1) ON CONFLICT DO NOTHING`, id); err != nil {
		t.Fatal(err)
	}
	defer pool.Exec(ctx, `DELETE FROM community_members WHERE account=$1`, id)
	s := Service{Store: pool}
	now := time.Now().UTC()
	event := Event{ID: "event-one", Channel: "splatoon", Start: now.Add(-time.Hour), End: now.Add(time.Minute)}
	s.Schedule.latest.Store(&Calendar{Checked: now, Events: []Event{event}})
	for i := 0; i < 2; i++ {
		v, e := s.Community(ctx, id, Command{Action: "remind", Event: event.ID})
		if e != nil || len(v.Events) != 1 || !v.Events[0].Remind {
			t.Fatal(v, e)
		}
	}
	send := Command{Action: "send", Body: "Group", Nonce: "group-test", Capacity: 4, Channel: "english", Event: event.ID}
	if _, err = s.Community(ctx, id, send); err != ErrCommunity {
		t.Fatal("wrong channel")
	}
	send.Channel = "splatoon"
	v, err := s.Community(ctx, id, send)
	if err != nil || len(v.Posts) != 1 || v.Posts[0].Expires == nil || v.Posts[0].Expires.Sub(event.End).Abs() > time.Millisecond {
		t.Fatal(v, err)
	}
	directory, e := s.Community(ctx, id, Command{Action: "lobbies"})
	if e != nil || len(directory.Lobbies) != 1 || directory.Lobbies[0].Members[0] != id || !directory.Lobbies[0].Joined {
		t.Fatal("public roster", e)
	}
	s.Schedule.latest.Store(&Calendar{Checked: now})
	if _, err = s.Community(ctx, id, Command{Action: "join", Channel: "splatoon", Post: v.Posts[0].ID}); err != ErrCommunity {
		t.Fatal("cancelled room")
	}
}

func TestSpecialCalendar(t *testing.T) {
	now := time.Now().UTC()
	cal := Calendar{Checked: now}
	valid := Event{ID: "special/abc", Game: "Splatoon 3", Title: "Splatfest", Start: now, End: now.Add(time.Hour), Code: "ignore", Channel: "staff", Remind: true}
	arms := valid
	arms.Game, arms.ID = "ARMS", "special/party"
	invalid := valid
	invalid.End = now
	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Internal-Key") != "test" || r.URL.Path != "/v1/community/calendar" {
			t.Error("wrong calendar request")
		}
		json.NewEncoder(w).Encode(map[string]any{"events": []Event{valid, arms, invalid}})
	}))
	cal.addSpecials(t.Context(), source.URL, "test")
	source.Close()
	if len(cal.Events) != 2 || cal.Events[0].Channel != "splatoon" || cal.Events[0].Code != "" || cal.Events[0].Remind || cal.Events[1].Channel != "switch" {
		t.Fatal(cal)
	}
	cal.addSpecials(t.Context(), source.URL, "test")
	if len(cal.Offline) != 1 || len(cal.Events) != 2 {
		t.Fatal(cal)
	}
}

func TestPublicCalendar(t *testing.T) {
	now := time.Now()
	var s Schedule
	if s.PublicCalendar(now) != nil {
		t.Fatal("missing snapshot")
	}
	input := &Calendar{Checked: now, Events: []Event{
		{ID: "special/abc", Code: "secret", Remind: true, Channel: "staff", End: now.Add(time.Hour)},
		{ID: "Mario Kart 8 · Wii U/21", Code: "1234", End: now.Add(time.Hour)},
		{ID: "expired", End: now},
	}}
	s.latest.Store(input)
	cal := s.PublicCalendar(now)
	if len(cal.Events) != 2 || cal.Events[0].Remind || cal.Events[0].Code != "" || cal.Events[0].Channel != "" || cal.Events[1].Code != "1234" || !input.Events[0].Remind {
		t.Fatal(cal)
	}
	if s.PublicCalendar(now.Add(2*time.Minute)) != nil {
		t.Fatal("stale")
	}
}
