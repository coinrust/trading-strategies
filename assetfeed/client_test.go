package assetfeed

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

var now = time.Date(2026, 3, 12, 10, 0, 0, 0, time.UTC)

// body builds a get_chart_data reply: seven days that end two days before now.
func body(values ...string) string {
	points := make([]string, len(values))
	for i, v := range values {
		day := now.AddDate(0, 0, i-len(values)-1).Format("2006-01-02")
		points[i] = fmt.Sprintf(`{"date":%q,"value":%s}`, day, v)
	}
	return `{"success":true,"data":{"series":[` + strings.Join(points, ",") + `]}}`
}

func server(t *testing.T, mentions, index string, calls *int) (*Client, func()) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls != nil {
			*calls++
		}
		if r.URL.Path != "/get_chart_data" {
			t.Errorf("unexpected path %q", r.URL.Path)
		}
		if got := r.Header.Get("Authorization"); got != "Bearer test-key" {
			t.Errorf("unexpected Authorization %q", got)
		}
		q := r.URL.Query()
		if q.Get("class") != "crypto" || q.Get("identifier") != "bitcoin" || q.Get("days") != "7" {
			t.Errorf("unexpected query %q", r.URL.RawQuery)
		}
		switch q.Get("kind") {
		case "mentions":
			fmt.Fprint(w, mentions)
		case "index":
			fmt.Fprint(w, index)
		default:
			t.Errorf("unexpected kind %q", q.Get("kind"))
		}
	}))
	client := NewClient("test-key")
	client.BaseURL = srv.URL
	return client, srv.Close
}

func TestMood(t *testing.T) {
	quiet := body("100", "100", "100", "100", "100", "100", "110")
	loud := body("100", "100", "100", "100", "100", "100", "150")
	sour := body("55", "55", "55", "55", "55", "55", "30")
	calm := body("55", "55", "55", "55", "55", "55", "55")

	for _, tc := range []struct {
		name, mentions, index string
		ok, bad               bool
		date                  string
	}{
		{"loud and grumpy", loud, sour, true, true, "2026-03-10"},
		{"loud but not grumpy", loud, calm, true, false, "2026-03-10"},
		{"grumpy but not loud", quiet, sour, true, false, "2026-03-10"},
		{"score of 40 counts", loud, body("55", "55", "55", "55", "55", "55", "40"), true, true, "2026-03-10"},
		{"null latest score is skipped, not read as 0", loud, body("55", "55", "55", "55", "55", "55", "null"), true, false, "2026-03-09"},
		{"null days are left out of the average", body("null", "100", "null", "100", "100", "null", "130"), sour, true, true, "2026-03-10"},
		{"too few earlier days", body("null", "null", "null", "null", "100", "100", "500"), sour, false, false, ""},
		{"no scores", loud, body("null", "null", "null", "null", "null", "null", "null"), false, false, ""},
		{"empty", body(), body(), false, false, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client, stop := server(t, tc.mentions, tc.index, nil)
			defer stop()
			mood, ok, err := client.Mood(context.Background(), "bitcoin")
			if err != nil {
				t.Fatal(err)
			}
			if ok != tc.ok || mood.Date != tc.date || mood.LoudAndGrumpy() != tc.bad {
				t.Fatalf("got ok=%v mood=%+v", ok, mood)
			}
		})
	}
}

func TestMoodErrors(t *testing.T) {
	for _, reply := range []string{
		`{"success":false,"error":{"code":"credits_exhausted"}}`,
		`not json`,
	} {
		client, stop := server(t, reply, reply, nil)
		if _, _, err := client.Mood(context.Background(), "bitcoin"); err == nil {
			t.Errorf("no error for %q", reply)
		}
		stop()
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer srv.Close()
	client := NewClient("test-key")
	client.BaseURL = srv.URL
	if _, _, err := client.Mood(context.Background(), "bitcoin"); err == nil || !strings.Contains(err.Error(), "429") {
		t.Fatalf("got %v", err)
	}
}

func TestGateAsksOnceADay(t *testing.T) {
	calls := 0
	client, stop := server(t, body("100", "100", "100", "100", "100", "100", "150"), body("30", "30", "30", "30", "30", "30", "30"), &calls)
	defer stop()
	clock := now
	gate := NewGate(client, "bitcoin")
	gate.now = func() time.Time { return clock }

	for i := 0; i < 3; i++ {
		if !gate.Paused() {
			t.Fatal("expected a pause")
		}
	}
	if calls != 2 {
		t.Fatalf("got %d calls", calls)
	}
	clock = clock.Add(24 * time.Hour)
	gate.Paused()
	if calls != 4 {
		t.Fatalf("got %d calls after a day", calls)
	}
}

func TestGateTradesWhenDataCannotBeRead(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()
	client := NewClient("test-key")
	client.BaseURL = srv.URL
	clock := now
	gate := NewGate(client, "bitcoin")
	gate.now = func() time.Time { return clock }

	if gate.Paused() || gate.Paused() || calls != 1 {
		t.Fatalf("calls=%d", calls)
	}
	clock = clock.Add(time.Hour)
	if gate.Paused() || calls != 2 {
		t.Fatalf("calls=%d after an hour", calls)
	}
}
