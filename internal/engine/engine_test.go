package engine

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/trollsk1n/smoker/internal/project"
)

// shop is the API the test project talks to: one session per account.
type shop struct {
	mu       sync.Mutex
	sessions map[string]string // login -> token
	requests []string
	total    string
	homeDown atomic.Int32 // how many times /home answers 503
	loginBad bool
	notReady int // how many times /orders is still empty
	onHome   func()
}

func (s *shop) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	body, _ := io.ReadAll(r.Body)
	auth, _, _ := strings.Cut(r.Header.Get("Authorization"), " ")
	s.requests = append(s.requests, fmt.Sprintf("%s %s %s %s", r.Method, strings.TrimPrefix(r.URL.Path, "/v1"), auth, body))
	w.Header().Set("X-Request-Id", "trace-1")
	answer := func(status int, text string) {
		w.WriteHeader(status)
		io.WriteString(w, text)
	}
	token := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	signedIn := false
	for _, t := range s.sessions {
		signedIn = signedIn || t == token
	}
	switch r.Method + " " + r.URL.Path {
	case "POST /v1/login":
		var in struct{ Login, Password string }
		json.Unmarshal(body, &in)
		if s.loginBad || in.Password != "qwerty-123" || auth != "Basic" {
			answer(422, fmt.Sprintf(`{"error":"bad login %s","session_token":"leaked-token"}`, in.Login))
			return
		}
		s.sessions[in.Login] = fmt.Sprintf("token-%d", len(s.requests))
		answer(200, fmt.Sprintf(`{"data":{"token":%q}}`, s.sessions[in.Login]))
	case "GET /v1/home":
		if s.onHome != nil {
			s.onHome()
		}
		if s.homeDown.Add(-1) >= 0 {
			answer(503, "")
		} else if !signedIn {
			answer(401, `{}`)
		} else {
			answer(200, `{}`)
		}
	case "GET /tv/screen":
		answer(200, `{"rows":5}`)
	case "GET /v1/cart/5":
		answer(200, fmt.Sprintf(`{"data":{"id":5,"total":%s}}`, s.total))
	case "POST /v1/photo":
		request := &http.Request{Method: "POST", Header: r.Header, Body: io.NopCloser(bytes.NewReader(body))}
		if file, header, err := request.FormFile("image"); err != nil {
			answer(422, "{}")
		} else {
			data, _ := io.ReadAll(file)
			answer(201, fmt.Sprintf(`{"data":"%s %s %s %d"}`, request.FormValue("type"), header.Filename, header.Header.Get("Content-Type"), len(data)))
		}
	case "GET /v1/orders":
		if s.notReady--; s.notReady >= 0 {
			answer(200, `{"data":[]}`)
		} else {
			answer(200, `{"data":[{"id":1,"sum":3},{"id":2,"sum":7.5,"paid":true}]}`)
		}
	case "POST /v1/week":
		answer(204, "")
	case "POST /v1/logout":
		for login, t := range s.sessions {
			if t == token {
				delete(s.sessions, login)
			}
		}
		answer(204, "")
	default:
		answer(404, "<html>")
	}
}

func start(t *testing.T, options Options) (*shop, *Engine) {
	t.Helper()
	api := &shop{sessions: map[string]string{}, total: "10.5"}
	server := httptest.NewServer(api)
	t.Cleanup(server.Close)
	p, err := project.Load("testdata/shop")
	if err != nil {
		t.Fatal(err)
	}
	p.Vars["server"] = server.URL
	e, err := New(p, "test", options)
	if err != nil {
		t.Fatal(err)
	}
	if mistakes, _ := e.Check(); len(mistakes) > 0 {
		t.Fatal(mistakes)
	}
	return api, e
}

func runAll(t *testing.T, e *Engine) *Report {
	t.Helper()
	report, err := e.Run(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return report
}

func problems(r *Report) string {
	var list []string
	for _, c := range r.Cases {
		for _, s := range c.Steps {
			for _, p := range s.Problems {
				list = append(list, c.ID+" "+s.Name+": "+p)
			}
		}
	}
	return strings.Join(list, "\n")
}

func TestScenarioPasses(t *testing.T) {
	api, e := start(t, Options{})
	report := runAll(t, e)
	if !report.OK() || report.Count(Passed) != 3 || report.Count(Skipped) != 5 {
		t.Fatal(problems(report))
	}
	if id := report.Cases[0].ID; id != "buy/by_login[phone]" {
		t.Errorf("ID %s", id)
	}
	// Only the second phone may leave a session: nothing in its recipe closes it.
	if len(api.sessions) > 1 {
		t.Errorf("sessions are left: %d", len(api.sessions))
	}
	all := strings.Join(api.requests, "\n")
	for _, want := range []string{
		`POST /login Basic {"login":"+998000000001","password":"qwerty-123"}`,
		"GET /cart/5 Bearer",
		`POST /week Bearer {"days":[{"day":0},{"day":1},{"day":2},{"day":3},{"day":4},{"day":5},{"day":6}]}`,
	} {
		if !strings.Contains(all, want) {
			t.Errorf("no %q in\n%s", want, all)
		}
	}
	for _, c := range report.Cases {
		for _, s := range c.Steps {
			if len(s.Warnings) > 0 {
				t.Errorf("%s: %v", s.Name, s.Warnings)
			}
		}
	}
}

func TestDifferencesAreFound(t *testing.T) {
	api, e := start(t, Options{Only: []string{"buy/*[phone]"}})
	api.total = `"0"`
	report := runAll(t, e)
	if len(report.Cases) != 1 || report.OK() {
		t.Fatalf("%d cases, ok %v", len(report.Cases), report.OK())
	}
	if got := problems(report); !strings.Contains(got, `data.total: expected type "number", got "0"`) {
		t.Error(got)
	}
	var warnings []string
	for _, s := range report.Cases[0].Steps {
		warnings = append(warnings, s.Warnings...)
	}
	if !slices.ContainsFunc(warnings, func(w string) bool { return strings.HasPrefix(w, "documentation: data.total") }) {
		t.Errorf("the schema of OpenAPI is not checked: %v", warnings)
	}
	// The failed step saves a value for the next ones, so the case stops; the cleanup still runs.
	last := report.Cases[0].Steps[len(report.Cases[0].Steps)-1]
	if last.Name != "POST /logout" || last.Status != 204 {
		t.Errorf("the last step is %+v", last)
	}
	if strings.Contains(strings.Join(api.requests, "\n"), "/week") {
		t.Error("the case had to stop")
	}
}

func TestSecretsAreHidden(t *testing.T) {
	api, e := start(t, Options{Only: []string{"by_login"}})
	api.loginBad = true
	report := runAll(t, e)
	data, _ := json.Marshal(report)
	for _, secret := range []string{"+998000000001", "robot@shop.example", "qwerty-123", "leaked-token"} {
		if strings.Contains(string(data), secret) {
			t.Errorf("%s is in the report", secret)
		}
	}
	if !strings.Contains(string(data), "bad login ***") {
		t.Errorf("the answer is not shown: %s", data)
	}
}

func TestPreparationIsNotAFailureOfTheScenario(t *testing.T) {
	api, e := start(t, Options{Only: []string{"second_phone"}})
	api.loginBad = true
	report := runAll(t, e)
	if c := report.Cases[0]; c.Status != Blocked || !strings.Contains(c.Reason, "signed_in") {
		t.Errorf("%s %s", c.Status, c.Reason)
	}
}

func TestRetry(t *testing.T) {
	api, e := start(t, Options{Only: []string{"[phone]"}})
	api.homeDown.Store(1)
	report := runAll(t, e)
	if !report.OK() {
		t.Fatal(problems(report))
	}
	api.homeDown.Store(5)
	report = runAll(t, e)
	if got := problems(report); !strings.Contains(got, "GET /home: expected 200, got 503") {
		t.Error(got)
	}
	// A failed screen block does not hide the rest of the scenario.
	if !strings.Contains(strings.Join(api.requests, "\n"), "/week") {
		t.Error("the case stopped after a failed GET")
	}
}

func TestStoppedRunCleansUp(t *testing.T) {
	api, e := start(t, Options{Only: []string{"second_phone"}})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	report, err := e.Run(ctx)
	if err != nil || report.Cases[0].Status != Skipped || len(api.requests) != 0 {
		t.Errorf("%v %v %v", err, report.Cases[0].Status, api.requests)
	}
}

func TestInterruptedCaseCleansUp(t *testing.T) {
	api, e := start(t, Options{Only: []string{"[phone]"}})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	api.onHome = cancel
	report, err := e.Run(ctx)
	if err != nil || report.OK() {
		t.Fatalf("%v, ok %v", err, report.OK())
	}
	if last := api.requests[len(api.requests)-1]; !strings.HasPrefix(last, "POST /logout Bearer") || len(api.sessions) != 0 {
		t.Errorf("the session is not closed, the last request is %q", last)
	}
}

func TestMistakesInFiles(t *testing.T) {
	dir := t.TempDir()
	files := map[string]string{
		"smoker.yaml": "name: x\nenvironments: { test: { base_url: http://localhost } }\n" +
			"groups:\n  loop:\n    - use: loop\n",
		"profiles/p.yaml": "name: p\n",
		"scenarios/s.yaml": "name: s\nprofile: p\ncases:\n  c:\n    given: [ nothing ]\n    steps:\n" +
			"      - GET /a/$id: 200\n      - use: loop\n      - use: none\n      - GET /b: 200\n        body: { x: $secret.KEY, y: $md5() }\n",
	}
	for name, text := range files {
		os.MkdirAll(filepath.Dir(filepath.Join(dir, name)), 0o755)
		os.WriteFile(filepath.Join(dir, name), []byte(text), 0o644)
	}
	p, err := project.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	e, err := New(p, "test", Options{})
	if err != nil {
		t.Fatal(err)
	}
	mistakes, _ := e.Check()
	all := strings.Join(mistakes, "\n")
	for _, want := range []string{
		`unknown given "nothing"`, "s.yaml:7: unknown variable $id", `group "loop" uses itself`, `unknown group "none"`,
		"no KEY in the secrets", "wrong number of arguments of md5",
	} {
		if !strings.Contains(all, want) {
			t.Errorf("no %q in\n%s", want, all)
		}
	}
	os.WriteFile(filepath.Join(dir, "scenarios/s.yaml"), []byte("name: s\nprofile: p\ncases:\n  c:\n    steps:\n      - GET /a: ok\n        bodi: 1\n      - GET /b: 200\n        as: friend\n"), 0o644)
	if _, err := project.Load(dir); err == nil || !strings.Contains(err.Error(), `unknown key "bodi"`) || !strings.Contains(err.Error(), "status of the answer") || !strings.Contains(err.Error(), "as belongs to isolated") {
		t.Error(err)
	}
}

func TestPacer(t *testing.T) {
	p := pacer{sent: map[string][]time.Time{}}
	rules := []project.Rate{{Times: 2, Per: project.Duration(time.Minute)}}
	now := time.Date(2026, 12, 29, 0, 0, 0, 0, time.UTC)
	for i, want := range []time.Duration{0, 0, time.Minute, time.Minute, 2 * time.Minute} {
		if got := p.reserve(now, []string{"a"}, rules); got != want {
			t.Errorf("request %d waits %s, want %s", i+1, got, want)
		}
	}
	if got := p.reserve(now, []string{"b"}, rules); got != 0 {
		t.Errorf("another key waits %s", got)
	}
}

func TestRunKeepsTheRate(t *testing.T) {
	api, e := start(t, Options{Only: []string{"by_login"}})
	e.project.Limits.Rate = []project.Rate{{Match: []string{"POST /login"}, Times: 1, Per: project.Duration(200 * time.Millisecond)}}
	report := runAll(t, e)
	if !report.OK() || report.Waited == 0 || len(api.requests) == 0 {
		t.Errorf("waited %s\n%s", report.Waited, problems(report))
	}
	e.project.Limits.Rate[0].By = "$login"
	if report = runAll(t, e); report.Waited != 0 {
		t.Errorf("different logins waited %s", report.Waited)
	}
}

func TestOnRequestAndUpload(t *testing.T) {
	api, e := start(t, Options{Only: []string{"photo"}})
	if report := runAll(t, e); report.Cases[0].Status != Skipped || len(api.requests) != 0 {
		t.Errorf("%s, %d requests", report.Cases[0].Status, len(api.requests))
	}
	_, e = start(t, Options{Only: []string{"photo"}, OnRequest: true})
	if report := runAll(t, e); !report.OK() {
		t.Error(problems(report))
	}
}

func TestWithin(t *testing.T) {
	api, e := start(t, Options{Only: []string{"background"}, OnRequest: true})
	api.notReady = 1
	report := runAll(t, e)
	if step := report.Cases[0].Steps[0]; !report.OK() || step.Attempts != 2 || len(report.Cases[0].Steps) != 1 {
		t.Errorf("%d attempts, %s", step.Attempts, problems(report))
	}
	api, e = start(t, Options{Only: []string{"background"}, OnRequest: true})
	api.notReady = 100
	if report := runAll(t, e); report.OK() || !strings.Contains(problems(report), "waited 2s") {
		t.Error(problems(report))
	}
}

func TestContainsPartOfAnItem(t *testing.T) {
	list := []any{map[string]any{"id": 1, "sum": 3}, map[string]any{"id": 2, "sum": 7.5}}
	for want, ok := range map[*map[string]any]bool{
		{"id": 2}: true, {"id": 2, "sum": map[string]any{"min": 7}}: true, {"id": 1, "sum": 7.5}: false, {"no": 1}: false,
	} {
		if got := satisfies("contains", list, *want); got != ok {
			t.Errorf("%v: %t", *want, got)
		}
	}
}

func TestNamedClient(t *testing.T) {
	api, e := start(t, Options{Only: []string{"friend"}, OnRequest: true})
	if report := runAll(t, e); !report.OK() {
		t.Fatal(problems(report))
	}
	all := strings.Join(api.requests, "\n")
	if strings.Count(all, "POST /login") != 2 || strings.Count(all, "GET /cart/5 Bearer") != 2 || len(api.sessions) != 0 {
		t.Errorf("%d sessions left\n%s", len(api.sessions), all)
	}
}

func TestClientOfAnotherProfile(t *testing.T) {
	api, e := start(t, Options{Only: []string{"watch"}, OnRequest: true})
	report := runAll(t, e)
	if !report.OK() {
		t.Fatal(problems(report))
	}
	all := strings.Join(api.requests, "\n")
	if !strings.Contains(all, "GET /cart/5 Bearer") || strings.Count(all, "GET /tv/screen") != 2 || len(api.sessions) != 0 {
		t.Error(all)
	}
	for _, s := range report.Cases[0].Steps {
		if len(s.Warnings) > 0 { // both documents are used, each for its own client
			t.Errorf("%s: %v", s.Name, s.Warnings)
		}
	}
}
