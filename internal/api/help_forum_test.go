package api_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	api "openpak/chat/internal/api"
)

func TestHelpForumAuthAndValidation(t *testing.T) {
	srv := &api.Server{
		PublishKey:       "publish-secret",
		Key:              "internal-secret",
		CommunityEnabled: true,
	}
	mux := http.NewServeMux()
	srv.Register(mux)

	for _, tc := range []struct {
		name   string
		method string
		path   string
		key    string
		body   string
		want   int
	}{
		{"missing key GET", http.MethodGet, "/internal/community/help-entries", "", "", 404},
		{"wrong key GET", http.MethodGet, "/internal/community/help-entries", "wrong", "", 404},
		{"internal key rejected GET", http.MethodGet, "/internal/community/help-entries", "internal-secret", "", 404},
		{"missing key POST", http.MethodPost, "/internal/community/help-entries", "", `{"channel":"help","key":"guide-01","body":"hi"}`, 404},
		{"bad json POST", http.MethodPost, "/internal/community/help-entries", "publish-secret", `{bad`, 400},
		{"unknown field POST", http.MethodPost, "/internal/community/help-entries", "publish-secret", `{"channel":"help","key":"guide-01","body":"hi","extra":1}`, 400},
		{"bad key POST", http.MethodPost, "/internal/community/help-entries", "publish-secret", `{"channel":"help","key":"../bad","body":"hi"}`, 400},
		{"empty body POST", http.MethodPost, "/internal/community/help-entries", "publish-secret", `{"channel":"help","key":"guide-01","body":"   "}`, 400},
		{"body too long POST", http.MethodPost, "/internal/community/help-entries", "publish-secret", `{"channel":"help","key":"guide-01","body":"` + strings.Repeat("a", 4001) + `"}`, 400},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body))
			if tc.key != "" {
				req.Header.Set("X-Publish-Key", tc.key)
			}
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, req)
			if rec.Code != tc.want {
				t.Fatalf("status=%d want=%d body=%s", rec.Code, tc.want, rec.Body.String())
			}
		})
	}
}

func TestHelpForumPostgresRoundTrip(t *testing.T) {
	s, _, _ := setup(t)
	s.PublishKey = "publish-help-key"
	s.CommunityEnabled = true
	mux := http.NewServeMux()
	s.Register(mux)

	postEntry := func(payload map[string]any) *httptest.ResponseRecorder {
		raw, _ := json.Marshal(payload)
		req := httptest.NewRequest(http.MethodPost, "/internal/community/help-entries", bytes.NewReader(raw))
		req.Header.Set("X-Publish-Key", s.PublishKey)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		return rec
	}

	// Non-help channels (staff, community, bugs, suggestions) must be rejected.
	for _, badChan := range []string{"staff", "english", "updates", "bugs", "suggestions", "nonexistent"} {
		rec := postEntry(map[string]any{
			"channel": badChan,
			"key":     "guide-04-fix-2123-0011",
			"body":    "**[Switch] Fix Error 2123-0011**\n\nSteps here.",
			"pin":     true,
		})
		if rec.Code != 400 {
			t.Fatalf("channel %q: got %d want 400", badChan, rec.Code)
		}
	}

	// Publish the same problem key into multiple localized help channels.
	var enID, ptID, ruID int64
	for _, tc := range []struct {
		channel string
		body    string
		dst     *int64
	}{
		{"help", "**[Switch] Fix Error 2123-0011**\n\nWatch openpak://guides/04-fix-2123-0011", &enID},
		{"ajuda", "**[Switch] Corrigir erro 2123-0011**\n\nAssista openpak://guides/04-fix-2123-0011", &ptID},
		{"помощь", "**[Switch] Ошибка 2123-0011**\n\nСмотрите openpak://guides/04-fix-2123-0011", &ruID},
	} {
		rec := postEntry(map[string]any{
			"channel": tc.channel,
			"key":     "guide-04-fix-2123-0011",
			"body":    tc.body,
			"pin":     true,
		})
		if rec.Code != 200 {
			t.Fatalf("channel %q: status=%d body=%s", tc.channel, rec.Code, rec.Body.String())
		}
		var out struct {
			ID      int64  `json:"id"`
			Channel string `json:"channel"`
			Key     string `json:"key"`
			Created bool   `json:"created"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		if out.ID <= 0 || !out.Created || out.Channel != tc.channel || out.Key != "guide-04-fix-2123-0011" {
			t.Fatalf("unexpected create response: %+v", out)
		}
		*tc.dst = out.ID
	}

	// Re-posting updates in place and keeps the exact same post ID.
	rec := postEntry(map[string]any{
		"channel": "help",
		"key":     "guide-04-fix-2123-0011",
		"body":    "**[Switch] Fix Error 2123-0011 (Updated)**\n\nWatch openpak://guides/04-fix-2123-0011",
		"pin":     true,
	})
	if rec.Code != 200 {
		t.Fatalf("update status=%d body=%s", rec.Code, rec.Body.String())
	}
	var updated struct {
		ID      int64 `json:"id"`
		Created bool  `json:"created"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &updated); err != nil {
		t.Fatal(err)
	}
	if updated.ID != enID || updated.Created {
		t.Fatalf("expected idempotent update with id=%d, got %+v", enID, updated)
	}

	// List all help entries.
	listReq := httptest.NewRequest(http.MethodGet, "/internal/community/help-entries", nil)
	listReq.Header.Set("X-Publish-Key", s.PublishKey)
	listRec := httptest.NewRecorder()
	mux.ServeHTTP(listRec, listReq)
	if listRec.Code != 200 {
		t.Fatalf("list status=%d body=%s", listRec.Code, listRec.Body.String())
	}
	var listed struct {
		Channels []string `json:"channels"`
		Entries  []struct {
			ID       int64  `json:"id"`
			Channel  string `json:"channel"`
			Key      string `json:"key"`
			Body     string `json:"body"`
			Pinned   bool   `json:"pinned"`
			Official bool   `json:"official"`
		} `json:"entries"`
	}
	if err := json.Unmarshal(listRec.Body.Bytes(), &listed); err != nil {
		t.Fatal(err)
	}
	if len(listed.Channels) < 11 {
		t.Fatalf("expected >= 11 help channels, got %v", listed.Channels)
	}
	found := map[int64]bool{}
	for _, e := range listed.Entries {
		found[e.ID] = true
		if e.ID == enID && (!e.Official || !e.Pinned || e.Key != "guide-04-fix-2123-0011" || !strings.Contains(e.Body, "(Updated)")) {
			t.Fatalf("unexpected updated entry: %+v", e)
		}
	}
	for _, id := range []int64{enID, ptID, ruID} {
		if !found[id] {
			t.Fatalf("missing entry id %d in list", id)
		}
	}
}
