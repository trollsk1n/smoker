package engine

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"mime/multipart"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/trollsk1n/smoker/internal/expr"
	"github.com/trollsk1n/smoker/internal/project"
	"github.com/trollsk1n/smoker/internal/spec"
)

const (
	maxAnswer = 20 << 20
	maxShown  = 2000
)

// client sends requests of one case: a phone keeps its own connections.
type client struct {
	http  *http.Client
	retry project.Retry
}

func newClient(p *project.Project) *client {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.MaxIdleConnsPerHost = 16
	return &client{retry: p.Retry, http: &http.Client{
		Transport: transport, Timeout: time.Duration(p.Limits.Timeout),
		// A redirect is an answer like any other: the scenario says which one is expected.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
}

// message is a request ready to be sent, so it can be sent again.
type message struct {
	method, url string
	headers     map[string]string
	body        []byte
	shown       string // the body without secrets
}

type answer struct {
	status  int
	headers map[string]any
	body    any
}

func (r *caseRun) request(ctx context.Context, vars *scope, phase string, step *project.Step) bool {
	deadline := time.Now().Add(step.Within)
	for attempts := 1; ; attempts++ {
		result, ok := r.try(ctx, vars, phase, step)
		if len(result.Problems) == 0 || step.Within == 0 || time.Now().After(deadline) || ctx.Err() != nil {
			if step.Within > 0 {
				result.Attempts = attempts
			}
			if len(result.Problems) > 0 && step.Within > 0 {
				result.Problems = append(result.Problems, r.engine.options.Texts.T("waited", "time", step.Within, "count", attempts))
			}
			r.record(result)
			return ok
		}
		select {
		case <-time.After(pollEvery):
		case <-ctx.Done():
		}
	}
}

// pollEvery is the pause between the requests of a step with within.
const pollEvery = time.Second

// try sends the request once. The second value tells whether the case may go on.
func (r *caseRun) try(ctx context.Context, vars *scope, phase string, step *project.Step) (*StepResult, bool) {
	result := &StepResult{Phase: phase, Pos: step.Pos, Name: step.Method + " " + step.Path, Expected: step.Status, Started: time.Now()}
	texts := r.engine.options.Texts
	fail := func(problem string) { result.Problems = append(result.Problems, problem) }

	m, route, err := r.build(vars, step)
	if err != nil {
		fail(texts.T("cannot_build", "error", err))
		return result, false
	}
	result.Name = step.Method + " " + route
	if result.Waited, err = r.pace(ctx, vars, step.Method, route); err != nil {
		fail(err.Error())
		return result, false
	}
	result.Started = time.Now()
	a, attempts, err := r.client.send(ctx, m, result)
	result.Duration, result.Attempts = time.Since(result.Started), attempts
	if err != nil {
		fail(texts.T("no_answer", "error", err))
		result.Request = r.shown(m.shown)
		return result, false
	}
	result.Status = a.status
	for _, name := range []string{"x_request_id", "x_amzn_trace_id", "traceparent"} {
		if id, ok := a.headers[name]; ok && result.TraceID == "" {
			result.TraceID = expr.Text(id)
		}
	}
	r.collect(a.body)
	if limit := cmp.Or(step.Slow, time.Duration(r.engine.project.Limits.Slow)); limit > 0 && result.Duration > limit {
		result.Slow = true
		result.Warnings = append(result.Warnings, texts.T("slow", "time", result.Duration.Round(time.Millisecond), "limit", limit))
	}

	if !slices.Contains(step.Status, a.status) {
		fail(texts.T("expected_status", "want", statuses(step.Status, texts.T("or")), "got", a.status))
	} else {
		expected, err := vars.eval(step.Expect)
		if err != nil {
			fail("expect: " + err.Error())
		} else if step.Expect != nil {
			result.Problems = append(result.Problems, check(texts, a.body, expected.(map[string]any))...)
		}
		r.document(vars.profile, step, route, a, result)
		if err := r.save(vars, step, a); err != nil {
			fail("save: " + err.Error())
		}
		vars.forget(step.Forget)
	}
	if len(result.Problems) == 0 {
		return result, true
	}
	result.Request, result.Response = r.shown(m.shown), r.shown(r.engine.redact.json(a.body))
	return result, step.Method == http.MethodGet && len(step.Save) == 0
}

func statuses(list []int, or string) string {
	parts := make([]string, len(list))
	for i, status := range list {
		parts[i] = fmt.Sprint(status)
	}
	return strings.Join(parts, or)
}

func (r *caseRun) shown(s string) string {
	s = personal.ReplaceAllString(r.engine.redact.text(s), mask)
	if runes := []rune(s); len(runes) > maxShown {
		return string(runes[:maxShown]) + "…"
	}
	return s
}

// document compares the answer with OpenAPI.
func (r *caseRun) document(profile *project.Profile, step *project.Step, route string, a *answer, result *StepResult) {
	document := r.engine.spec(profile)
	if document == nil {
		return
	}
	texts := r.engine.options.Texts
	var differences []string
	op, err := document.Find(step.Method, route)
	switch {
	case err != nil:
		differences = []string{err.Error()}
	case op == nil:
		differences = []string{texts.T("not_documented")}
	default:
		if differences, err = op.Check(a.status, a.body); errors.Is(err, spec.ErrStatus) {
			differences = []string{texts.T("status_not_documented", "status", a.status)}
		} else if err != nil {
			differences = []string{err.Error()}
		}
	}
	for _, d := range differences {
		if d = texts.T("documentation", "text", d); r.engine.project.OpenAPI.Strict {
			result.Problems = append(result.Problems, d)
		} else {
			result.Warnings = append(result.Warnings, d)
		}
	}
}

// save evaluates all the values before it stores the first one, so a new and an old token do not mix.
func (r *caseRun) save(vars *scope, step *project.Step, a *answer) error {
	saved := map[string]any{}
	for name, source := range step.Save {
		var value any
		if strings.HasPrefix(source, "$") {
			local := vars.with(map[string]any{"response": map[string]any{
				"status": a.status, "headers": a.headers, "body": a.body,
			}})
			var err error
			if value, err = local.eval(source); err != nil {
				return err
			}
		} else {
			var ok bool
			if value, ok = expr.Path(a.body, source); !ok {
				return fmt.Errorf("%s: no field %s in the answer", name, source)
			}
		}
		if r.engine.redact.secret(name) {
			r.engine.redact.add(value)
		}
		saved[name] = value
	}
	vars.set(saved)
	return nil
}

// collect remembers the values of the fields with secret names, so they are hidden wherever they appear.
func (r *caseRun) collect(v any) {
	switch v := v.(type) {
	case map[string]any:
		for key, item := range v {
			if r.engine.redact.secret(key) {
				r.engine.redact.add(item)
			} else {
				r.collect(item)
			}
		}
	case []any:
		for _, item := range v {
			r.collect(item)
		}
	}
}

func (r *caseRun) build(vars *scope, step *project.Step) (*message, string, error) {
	route, err := vars.text(step.Path)
	if err != nil {
		return nil, "", err
	}
	base, err := vars.text(cmp.Or(vars.profile.BaseURL, r.engine.env.BaseURL))
	if err != nil {
		return nil, "", err
	}
	m := &message{method: step.Method, url: strings.TrimRight(base, "/") + route, headers: map[string]string{"Accept": "application/json"}}
	if len(step.Query) > 0 {
		query, err := vars.eval(step.Query)
		if err != nil {
			return nil, "", err
		}
		m.url += "?" + encode(query.(map[string]any))
	}
	switch {
	case step.HasBody:
		body, err := vars.eval(step.Body)
		if err != nil {
			return nil, "", err
		}
		var b bytes.Buffer
		encoder := json.NewEncoder(&b)
		encoder.SetEscapeHTML(false)
		if err := encoder.Encode(body); err != nil {
			return nil, "", err
		}
		m.body, m.shown = bytes.TrimRight(b.Bytes(), "\n"), r.engine.redact.json(body)
		m.headers["Content-Type"] = "application/json"
	case step.Form != nil || step.Files != nil:
		form := any(map[string]any{})
		if step.Form != nil {
			if form, err = vars.eval(step.Form); err != nil {
				return nil, "", err
			}
		}
		m.shown = r.engine.redact.json(form)
		if step.Files == nil {
			m.body, m.headers["Content-Type"] = []byte(encode(form.(map[string]any))), "application/x-www-form-urlencoded"
		} else if err := r.upload(m, form.(map[string]any), step.Files); err != nil {
			return nil, "", err
		}
	}
	for name, value := range vars.profile.Headers {
		if m.headers[name], err = vars.text(value); err != nil {
			return nil, "", fmt.Errorf("header %s: %w", name, err)
		}
	}
	if !step.NoAuth {
		if err := r.authorize(vars, m, step.Method, route); err != nil {
			return nil, "", err
		}
	}
	for name, value := range step.Headers {
		v, err := vars.eval(value)
		if err != nil {
			return nil, "", fmt.Errorf("header %s: %w", name, err)
		}
		m.headers[name] = expr.Text(v)
	}
	return m, route, nil
}

func (r *caseRun) authorize(vars *scope, m *message, method, route string) error {
	for _, rule := range vars.profile.Auth {
		if len(rule.Match) > 0 && !slices.ContainsFunc(rule.Match, func(p string) bool { return matches(p, method, route) }) {
			continue
		}
		if ok, err := vars.holds(rule.When); err != nil {
			return fmt.Errorf("auth: %w", err)
		} else if !ok {
			continue
		}
		value, err := vars.text(rule.Value)
		if err != nil {
			return fmt.Errorf("auth: %w", err)
		}
		name := rule.Header
		if name == "" {
			name = "Authorization"
		}
		m.headers[name] = value
		return nil
	}
	return nil
}

// matches compares "/device/*" or "POST /token" with a request.
func matches(pattern, method, route string) bool {
	if verb, rest, ok := strings.Cut(pattern, " "); ok {
		if verb != method {
			return false
		}
		pattern = rest
	}
	return glob(pattern, route)
}

// glob compares a text with a pattern where * is any text.
func glob(pattern, text string) bool {
	ok, _ := regexp.MatchString("^"+strings.ReplaceAll(regexp.QuoteMeta(pattern), `\*`, ".*")+"$", text)
	return ok
}

// encode writes a query or a form; lists become name[]=a&name[]=b.
func encode(values map[string]any) string {
	q := url.Values{}
	for name, value := range values {
		if list, ok := value.([]any); ok {
			for _, item := range list {
				q.Add(name+"[]", expr.Text(item))
			}
			continue
		}
		q.Set(name, expr.Text(value))
	}
	return q.Encode()
}

func (r *caseRun) upload(m *message, form map[string]any, files map[string]project.File) error {
	var b bytes.Buffer
	w := multipart.NewWriter(&b)
	for _, name := range slices.Sorted(maps.Keys(form)) {
		if err := w.WriteField(name, expr.Text(form[name])); err != nil {
			return err
		}
	}
	for _, name := range slices.Sorted(maps.Keys(files)) {
		file := files[name]
		data, err := os.ReadFile(filepath.Join(r.engine.project.Dir, file.Path))
		if err != nil {
			return err
		}
		part, err := w.CreatePart(map[string][]string{
			"Content-Disposition": {fmt.Sprintf(`form-data; name=%q; filename=%q`, name, cmp.Or(file.Name, filepath.Base(file.Path)))},
			"Content-Type":        {cmp.Or(file.Type, http.DetectContentType(data))},
		})
		if err != nil {
			return err
		}
		if _, err := part.Write(data); err != nil {
			return err
		}
	}
	if err := w.Close(); err != nil {
		return err
	}
	m.body, m.headers["Content-Type"] = b.Bytes(), w.FormDataContentType()
	return nil
}

// send sends the message and repeats it after a failure of the network or of a proxy. Methods that may create
// something twice are sent once.
func (c *client) send(ctx context.Context, m *message, result *StepResult) (*answer, int, error) {
	repeatable := m.method != http.MethodPost && m.method != http.MethodPatch
	for attempt := 1; ; attempt++ {
		a, err := c.once(ctx, m)
		again := err != nil || slices.Contains(c.retry.Status, a.status)
		if !again || !repeatable || attempt > c.retry.Times || ctx.Err() != nil {
			return a, attempt, err
		}
		reason := fmt.Sprint(err)
		if err == nil {
			reason = fmt.Sprint(a.status)
		}
		result.Warnings = append(result.Warnings, fmt.Sprintf("attempt %d failed: %s", attempt, reason))
		select {
		case <-time.After(time.Duration(c.retry.Delay)):
		case <-ctx.Done():
		}
	}
}

// headerKey makes a header readable in expressions: $response.headers.x_request_id.
func headerKey(name string) string { return strings.ReplaceAll(strings.ToLower(name), "-", "_") }

func (c *client) once(ctx context.Context, m *message) (*answer, error) {
	request, err := http.NewRequestWithContext(ctx, m.method, m.url, bytes.NewReader(m.body))
	if err != nil {
		return nil, err
	}
	for name, value := range m.headers {
		request.Header.Set(name, value)
	}
	response, err := c.http.Do(request)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	data, err := io.ReadAll(io.LimitReader(response.Body, maxAnswer))
	if err != nil {
		return nil, err
	}
	a := &answer{status: response.StatusCode, headers: map[string]any{}}
	for name := range response.Header {
		a.headers[headerKey(name)] = response.Header.Get(name)
	}
	if len(bytes.TrimSpace(data)) == 0 {
		return a, nil
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	if err := decoder.Decode(&a.body); err != nil {
		a.body = string(data)
	}
	return a, nil
}
