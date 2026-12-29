package watch

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/trollsk1n/smoker/internal/engine"
)

func result(failed ...string) *engine.Report {
	r := &engine.Report{Duration: 90 * time.Second, Cases: []*engine.CaseResult{{ID: "good", Status: engine.Passed}}}
	for _, id := range failed {
		r.Cases = append(r.Cases, &engine.CaseResult{ID: id, Title: "Title of " + id, Status: engine.Failed, Steps: []*engine.StepResult{
			{Name: "GET /fine"},
			{Name: "GET /cart", Problems: []string{"expected 200, got 500", "second"}, TraceID: "trace-1"},
		}})
	}
	return r
}

// bench runs the watcher step by step with a clock of its own.
type bench struct {
	*Watcher
	t      *testing.T
	clock  time.Time
	report *engine.Report
	err    error
	sent   []string
	down   error
}

func newBench(t *testing.T) *bench {
	b := &bench{t: t, clock: time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)}
	b.Watcher = &Watcher{
		Name: "shop dev", Every: time.Hour, Log: io.Discard, State: filepath.Join(t.TempDir(), "state", "watch.json"),
		Now: func() time.Time { return b.clock },
		Run: func(context.Context) (*engine.Report, error) { return b.report, b.err },
		Send: func(_ context.Context, text string) error {
			if b.down == nil {
				b.sent = append(b.sent, text)
			}
			return b.down
		},
	}
	return b
}

// run does one run and returns the message, empty when nobody was told.
func (b *bench) run(r *engine.Report, err error) string {
	b.t.Helper()
	b.report, b.err, b.sent = r, err, nil
	b.clock = b.clock.Add(time.Hour)
	if err := b.once(b.t.Context()); err != nil && b.down == nil {
		b.t.Fatal(err)
	}
	return strings.Join(b.sent, "\n---\n")
}

func has(t *testing.T, text string, parts ...string) {
	t.Helper()
	for _, part := range parts {
		if !strings.Contains(text, part) {
			t.Errorf("no %q in:\n%s", part, text)
		}
	}
}

func TestTellsOnlyAboutChanges(t *testing.T) {
	b := newBench(t)
	if text := b.run(result(), nil); text != "" {
		t.Errorf("all is well, but it was told: %s", text)
	}
	text := b.run(result("a", "b"), nil)
	has(t, text, "🔴 shop dev", "✓ 1  ✗ 2", "Broken: 2", "✗ a\n   Title of a\n   GET /cart: expected 200, got 500 (id trace-1)")
	if strings.Contains(text, "/fine") {
		t.Error("a good step is in the message")
	}
	if text := b.run(result("a", "b"), nil); text != "" {
		t.Errorf("nothing changed, but it was told: %s", text)
	}
	text = b.run(result("b", "c"), nil)
	has(t, text, "🔴", "Broken: 1\n✗ c", "Works again: 1\n✓ a", "Still broken: 1\n✗ b")
	has(t, b.run(result(), nil), "🟢", "Works again: 2")
}

func TestRemindsOnceADay(t *testing.T) {
	b := newBench(t)
	b.run(result("a"), nil)
	for hour := 1; hour <= 48; hour++ {
		text := b.run(result("a"), nil)
		if told := text != ""; told != (hour%24 == 0) {
			t.Errorf("hour %d: told = %v", hour, told)
		} else if told {
			has(t, text, "Still broken: 1", "GET /cart: expected 200")
		}
	}
}

func TestRunThatCouldNotStart(t *testing.T) {
	b := newBench(t)
	b.run(result("a"), nil)
	// Nothing is known about the case "a" now: it is not repaired.
	text := b.run(nil, errors.New("no documentation"))
	has(t, text, "Broken: 1\n✗ run", "no documentation")
	if strings.Contains(text, "Works again") {
		t.Error(text)
	}
	has(t, b.run(result(), nil), "🟢", "Works again: 1\n✓ run")
}

func TestStateSurvivesARestart(t *testing.T) {
	b := newBench(t)
	b.run(result("a"), nil)
	next := newBench(t)
	next.State, next.clock = b.State, b.clock
	if text := next.run(result("a"), nil); text != "" {
		t.Errorf("told twice: %s", text)
	}
	has(t, next.run(result(), nil), "Works again")
}

func TestLostMessageIsSentLater(t *testing.T) {
	b := newBench(t)
	b.down = errors.New("no network")
	b.run(result("a"), nil)
	b.down = nil
	has(t, b.run(result("a"), nil), "Broken: 1")
}

func TestCommands(t *testing.T) {
	b := newBench(t)
	mark := filepath.Join(t.TempDir(), "mark")
	b.Before, b.After = "echo before >> "+mark, "echo after >> "+mark
	if text := b.run(result(), nil); text != "" {
		t.Error(text)
	}
	if data, _ := os.ReadFile(mark); string(data) != "before\nafter\n" {
		t.Errorf("%q", data)
	}
	// The scenarios are not run without the preparation, the test data is still deleted.
	b.Before = "exit 3"
	b.Run = func(context.Context) (*engine.Report, error) { t.Error("the run started"); return nil, nil }
	has(t, b.run(nil, nil), "✗ before", "exit status 3")
	if data, _ := os.ReadFile(mark); string(data) != "before\nafter\nafter\n" {
		t.Errorf("%q", data)
	}
}

func TestStoppedRunIsForgotten(t *testing.T) {
	b := newBench(t)
	ctx, cancel := context.WithCancel(t.Context())
	b.Run = func(context.Context) (*engine.Report, error) { cancel(); return result("a"), nil }
	if err := b.Loop(ctx); err != nil || len(b.sent) > 0 {
		t.Error(err, b.sent)
	}
	if _, err := os.Stat(b.State); err == nil {
		t.Error("the state of a stopped run was saved")
	}
}

func TestLongList(t *testing.T) {
	b := newBench(t)
	has(t, b.run(result("1", "2", "3", "4", "5", "6", "7", "8", "9", "10"), nil), "Broken: 10", "✗ 8", "… and 2 more")
}

func TestTelegram(t *testing.T) {
	answers := []int{500, 429, 200}
	var bodies []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		bodies = append(bodies, r.URL.Path+" "+string(body))
		w.WriteHeader(answers[len(bodies)-1])
	}))
	defer server.Close()
	bot := Telegram{Token: "1:abc", Chat: "-100", Thread: "7", API: server.URL, Wait: time.Millisecond}
	if err := bot.Send(t.Context(), strings.Repeat("я", 5000)); err != nil {
		t.Fatal(err)
	}
	if len(bodies) != 3 {
		t.Fatalf("%d attempts", len(bodies))
	}
	has(t, bodies[2], "/bot1:abc/sendMessage", `"chat_id":"-100"`, `"message_thread_id":7`)
	if n := strings.Count(bodies[2], "я"); n != 4095 {
		t.Errorf("%d characters", n)
	}
}

func TestTelegramErrors(t *testing.T) {
	attempts := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		attempts++
		w.WriteHeader(400)
		io.WriteString(w, `{"ok":false,"description":"Bad Request: chat not found"}`)
	}))
	bot := Telegram{Token: "1:secret-token", Chat: "x", API: server.URL, Wait: time.Millisecond}
	if err := bot.Send(t.Context(), "text"); err == nil || !strings.Contains(err.Error(), "chat not found") || attempts != 1 {
		t.Error(err, attempts)
	}
	server.Close()
	if err := bot.Send(t.Context(), "text"); err == nil || strings.Contains(err.Error(), "secret-token") {
		t.Error(err)
	}
}
