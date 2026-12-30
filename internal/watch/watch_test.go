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
	"unicode/utf8"

	"github.com/trollsk1n/smoker/internal/engine"
	"github.com/trollsk1n/smoker/internal/lang"
)

func result(failed ...string) *engine.Report {
	r := &engine.Report{Project: "shop", Environment: "dev", Duration: 90 * time.Second, Cases: []*engine.CaseResult{{ID: "good", App: "iPhone", Status: engine.Passed}}}
	for _, id := range failed {
		r.Cases = append(r.Cases, broken(id, "iPhone", "GET /cart/"+id, 500))
	}
	return r
}

func broken(id, app, request string, status int) *engine.CaseResult {
	return &engine.CaseResult{ID: id, App: app, Scenario: "Cart", Title: "Title of " + id, Status: engine.Failed, Steps: []*engine.StepResult{
		{Name: "GET /fine"},
		{Name: request, Pos: request, Expected: []int{200}, Status: status, Problems: []string{"expected 200", "second"}, TraceID: "trace-1"},
	}}
}

// bench runs the watcher step by step with a clock of its own.
type bench struct {
	*Watcher
	t      *testing.T
	clock  time.Time
	report *engine.Report
	err    error
	sent   []string
	files  []string
	down   error
}

func newBench(t *testing.T) *bench {
	b := &bench{t: t, clock: time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)}
	b.Watcher = &Watcher{
		Name: "shop dev", Every: time.Hour, Log: io.Discard, State: filepath.Join(t.TempDir(), "state", "watch.json"),
		Now: func() time.Time { return b.clock },
		Run: func(context.Context) (*engine.Report, error) { return b.report, b.err },
		Send: func(_ context.Context, m Message) error {
			if b.down == nil {
				b.sent, b.files = append(b.sent, m.Text), append(b.files, m.FileName)
			}
			return b.down
		},
	}
	return b
}

// run does one run and returns the message, empty when nobody was told.
func (b *bench) run(r *engine.Report, err error) string {
	b.t.Helper()
	b.report, b.err, b.sent, b.files = r, err, nil, nil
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
	has(t, text, "🔴 <b>shop dev: 2 of 3 broken</b>\nPassed 1, skipped 0, 1 min 30 s", "<b>iPhone</b>\n✗ Cart: Title of a\n<code>GET /cart/a</code>: expected 200, got 500 (server error)", "in the file")
	if len(b.files) != 1 || !strings.HasPrefix(b.files[0], "shop-dev-") {
		t.Error("no report:", b.files)
	}
	if strings.Contains(text, "/fine") {
		t.Error("a good step is in the message")
	}
	if text := b.run(result("a", "b"), nil); text != "" {
		t.Errorf("nothing changed, but it was told: %s", text)
	}
	text = b.run(result("b", "c"), nil)
	has(t, text, "🔴", "✗ Cart: Title of c", "Still broken since the last message: 1", "<b>Works again: 1</b>\n✓ iPhone · Cart: Title of a")
	if strings.Contains(text, "Title of b") {
		t.Error("told again about b")
	}
	has(t, b.run(result(), nil), "🟢 <b>shop dev: all works again</b>", "Works again: 2")
	if b.files[0] != "" {
		t.Error("a report without news")
	}
}

func TestRemindsOnceADay(t *testing.T) {
	b := newBench(t)
	b.run(result("a"), nil)
	for hour := 1; hour <= 48; hour++ {
		text := b.run(result("a"), nil)
		if told := text != ""; told != (hour%24 == 0) {
			t.Errorf("hour %d: told = %v", hour, told)
		} else if told {
			has(t, text, "<b>Still broken</b>", "<code>GET /cart/a</code>: expected 200")
		}
	}
}

func TestRunThatCouldNotStart(t *testing.T) {
	b := newBench(t)
	b.run(result("a"), nil)
	// Nothing is known about the case "a" now: it is not repaired.
	text := b.run(nil, errors.New("no documentation"))
	has(t, text, "the run did not happen", "<b>The run could not start</b>\n<code>no documentation</code>")
	if strings.Contains(text, "Works again") {
		t.Error(text)
	}
	has(t, b.run(result(), nil), "🟢", "<b>Works again: 1</b>\n✓ the start of the run")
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
	has(t, b.run(result("a"), nil), "Title of a")
	// The text came, only the file did not: it is not told twice.
	b.down = ErrFile
	b.run(result("a", "b"), nil)
	b.down = nil
	if text := b.run(result("a", "b"), nil); text != "" {
		t.Error(text)
	}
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
	has(t, b.run(nil, nil), "The command before the run failed", "exit status 3")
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

// One reason of many cases is one line, and the cases that did not begin are only counted.
func TestSameReason(t *testing.T) {
	b := newBench(t)
	r := result()
	for _, id := range []string{"1", "2", "3", "0"} {
		r.Cases = append(r.Cases, broken(id, "Android", "POST /login", 429))
	}
	for _, id := range []string{"4", "5"} {
		c := broken(id, "iPhone", "POST /code", 429)
		c.Status = engine.Blocked
		r.Cases = append(r.Cases, c)
	}
	text := b.run(r, nil)
	has(t, text, "6 of 7 broken", "<b>Android</b>\n✗ Cart: Title of 1\n<code>POST /login</code>: expected 200, got 429 (too many requests)\nand 3 more with the same error",
		"<b>Could not begin: 2</b>", "✗ <code>POST /code</code>: expected 200, got 429 (too many requests) ×2")
	if strings.Contains(text, "Title of 2") || strings.Contains(text, "Title of 4") {
		t.Error(text)
	}
	many := result()
	has(t, b.run(result("6", "7"), nil), "Android 4, iPhone 2")
	for i := range 40 {
		many.Cases = append(many.Cases, broken(strings.Repeat("<", 150)+string(rune('a'+i)), string(rune('A'+i)), "GET /"+strings.Repeat("&", 300), 500))
	}
	text = b.run(many, nil)
	if n := utf8.RuneCountInString(text); n > 4096 || !strings.HasSuffix(text, "…") || strings.Count(text, "<b>") != strings.Count(text, "</b>") || strings.Count(text, "<code>") != strings.Count(text, "</code>") {
		t.Errorf("%d characters: %s", n, text)
	}
}

func TestRussian(t *testing.T) {
	b := newBench(t)
	var err error
	if b.Texts, err = lang.Load(t.TempDir(), "ru"); err != nil {
		t.Fatal(err)
	}
	has(t, b.run(result("a"), nil), "сломано 1 из 2", "Прошло 1, пропущено 0, 1 мин 30 с", "ждали 200, пришло 500 (ошибка сервера)", "Подробности в файле.")
	has(t, b.run(result(), nil), "всё снова работает", "Снова работает: 1")
}

// smoker 0.2 kept only the titles.
func TestOldState(t *testing.T) {
	b := newBench(t)
	if err := os.MkdirAll(filepath.Dir(b.State), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(b.State, []byte(`{"last_run":"2026-12-29T10:00:00Z","told":"2026-12-29T10:00:00Z","problems":{"ios/a":"Old title"}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	has(t, b.run(result(), nil), "🟢", "✓ Old title")
}

func TestTelegram(t *testing.T) {
	answers := []int{500, 429, 200, 200}
	var got []map[string]string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseMultipartForm(1 << 20); err != nil {
			t.Error(err)
		}
		fields := map[string]string{"path": r.URL.Path}
		for key := range r.MultipartForm.Value {
			fields[key] = r.FormValue(key)
		}
		if file, header, err := r.FormFile("document"); err == nil {
			data, _ := io.ReadAll(file)
			fields["file"] = header.Filename + "=" + string(data)
		}
		got = append(got, fields)
		w.WriteHeader(answers[len(got)-1])
	}))
	defer server.Close()
	bot := Telegram{Token: "1:abc", Chat: "-100", Thread: "7", API: server.URL, Wait: time.Millisecond}
	if err := bot.Send(t.Context(), Message{Text: "<b>текст</b>", FileName: "r.html", File: []byte("page")}); err != nil {
		t.Fatal(err)
	}
	if len(got) != 4 {
		t.Fatalf("%d requests", len(got))
	}
	if m := got[2]; m["path"] != "/bot1:abc/sendMessage" || m["chat_id"] != "-100" || m["message_thread_id"] != "7" || m["text"] != "<b>текст</b>" || m["parse_mode"] != "HTML" {
		t.Error(m)
	}
	if m := got[3]; m["path"] != "/bot1:abc/sendDocument" || m["chat_id"] != "-100" || m["message_thread_id"] != "7" || m["file"] != "r.html=page" {
		t.Error(m)
	}
}

func TestTelegramFileFails(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "sendDocument") {
			w.WriteHeader(400)
		}
	}))
	defer server.Close()
	bot := Telegram{Token: "1:abc", Chat: "x", API: server.URL, Wait: time.Millisecond}
	if err := bot.Send(t.Context(), Message{Text: "text", FileName: "r.html", File: []byte("page")}); !errors.Is(err, ErrFile) {
		t.Error(err)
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
	if err := bot.Send(t.Context(), Message{Text: "text"}); err == nil || !strings.Contains(err.Error(), "chat not found") || attempts != 1 {
		t.Error(err, attempts)
	}
	server.Close()
	if err := bot.Send(t.Context(), Message{Text: "text"}); err == nil || strings.Contains(err.Error(), "secret-token") {
		t.Error(err)
	}
}
