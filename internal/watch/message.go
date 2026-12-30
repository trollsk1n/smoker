package watch

import (
	"bytes"
	"fmt"
	"html"
	"maps"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/trollsk1n/smoker/internal/engine"
	"github.com/trollsk1n/smoker/internal/report"
)

const (
	// longestText is a little less than what Telegram accepts, 4096 characters.
	longestText = 3900
	// shownCauses is how many reasons one application has in a message; the rest is in the file.
	shownCauses = 5
	// shownFixed is how many cases that work again are named; more of them are only counted.
	shownFixed = 5
	// longest title, request or problem.
	longest = 200
)

// Message is what people get: a text with the HTML tags of Telegram and a page with the details.
type Message struct {
	Text     string
	FileName string
	File     []byte // nil = nothing to add
}

// text is a message that grows by whole lines, so a tag is never cut.
type text struct {
	lines []string
	size  int
	full  bool
}

func (t *text) add(lines ...string) {
	for _, line := range lines {
		size := utf8.RuneCountInString(line) + 1
		if t.full = t.full || t.size+size > longestText; t.full {
			return
		}
		t.lines, t.size = append(t.lines, line), t.size+size
	}
}

func (t *text) String() string {
	lines := t.lines
	if t.full {
		lines = append(slices.Clone(lines), "…")
	}
	return strings.TrimSpace(strings.Join(lines, "\n"))
}

// message describes what changed since the last message; its text is empty when there is nothing to tell.
func (w *Watcher) message(last state, r *engine.Report, problems []problem) Message {
	var fresh, still []problem
	now := map[string]bool{}
	for _, p := range problems {
		now[p.id] = true
		if _, told := last.Problems[p.id]; told {
			still = append(still, p)
		} else {
			fresh = append(fresh, p)
		}
	}
	var fixed []string
	// Without a report nothing is known about the cases: they are neither fixed nor broken.
	for _, id := range slices.Sorted(maps.Keys(last.Problems)) {
		if !now[id] && (r != nil || ofRun(id)) {
			fixed = append(fixed, id)
		}
	}
	remind := len(still) > 0 && w.now().Sub(last.Told) >= remindAfter
	if len(fresh)+len(fixed) == 0 && !remind {
		return Message{}
	}

	var t text
	w.head(&t, r, problems)
	w.broken(&t, fresh)
	if remind {
		t.add("", "<b>"+esc(w.Texts.T("still_broken"))+"</b>")
		w.broken(&t, still)
	} else if len(still) > 0 {
		t.add("", esc(w.Texts.T("still_broken_count", "count", len(still))))
	}
	w.fixed(&t, last, fixed)

	var m Message
	if r != nil && len(r.Broken()) > 0 && (len(fresh) > 0 || remind) {
		var page bytes.Buffer
		if err := report.HTML(&page, r, w.Texts, w.Zone); err != nil {
			fmt.Fprintln(w.Log, "watch: the report:", err)
		} else {
			m.FileName, m.File = report.FileName(r, w.Zone), page.Bytes()
			t.add("", esc(w.Texts.T("in_file")))
		}
	}
	m.Text = t.String()
	return m
}

func ofRun(id string) bool { return id == "before" || id == "run" || id == "after" }

func (w *Watcher) head(t *text, r *engine.Report, problems []problem) {
	mark, title := "🔴", ""
	switch {
	case len(problems) == 0:
		mark, title = "🟢", w.Texts.T("head_well", "name", w.Name)
	case r == nil:
		title = w.Texts.T("head_not_run", "name", w.Name)
	case r.OK():
		title = w.Texts.T("head_trouble", "name", w.Name)
	default:
		title = w.Texts.T("head_broken", "name", w.Name, "broken", len(r.Broken()), "total", len(r.Cases)-r.Count(engine.Skipped))
	}
	t.add(mark + " <b>" + esc(title) + "</b>")
	if r != nil {
		t.add(esc(w.Texts.T("totals", "passed", r.Count(engine.Passed), "skipped", r.Count(engine.Skipped), "time", w.Texts.Duration(r.Duration))))
	}
}

// broken tells what does not work: first the run itself, then the applications, then the cases that did not begin.
func (w *Watcher) broken(t *text, list []problem) {
	var failed, blocked []*engine.CaseResult
	for _, p := range list {
		switch {
		case p.item == nil:
			t.add("", "<b>"+esc(w.Texts.T(p.id+"_failed"))+"</b>", "<code>"+esc(cut(p.err.Error(), 5*longest))+"</code>")
		case p.item.Status == engine.Blocked:
			blocked = append(blocked, p.item)
		default:
			failed = append(failed, p.item)
		}
	}
	for _, app := range report.Apps(failed) {
		t.add("", "<b>"+esc(app.Name)+"</b>")
		causes := report.Causes(app.Cases)
		for _, cause := range causes[:min(len(causes), shownCauses)] {
			t.add("✗ "+title(cause.Cases[0].Scenario, cause.Cases[0].Title, cause.Cases[0].ID), w.cause(cause))
			if more := len(cause.Cases) - 1; more > 0 {
				t.add(esc(w.Texts.T("more_same", "count", more)))
			}
		}
		if more := len(causes) - shownCauses; more > 0 {
			t.add(esc(w.Texts.T("more", "count", more)))
		}
	}
	if len(blocked) == 0 {
		return
	}
	t.add("", "<b>"+esc(w.Texts.T("not_started", "count", len(blocked)))+"</b>", esc(w.Texts.T("not_started_why")))
	causes := report.Causes(blocked)
	for _, cause := range causes[:min(len(causes), shownCauses)] {
		line := "✗ " + w.cause(cause)
		if n := len(cause.Cases); n > 1 {
			line += fmt.Sprintf(" ×%d", n)
		}
		t.add(line)
	}
	if more := len(causes) - shownCauses; more > 0 {
		t.add(esc(w.Texts.T("more", "count", more)))
	}
}

func (w *Watcher) cause(c *report.Cause) string {
	line := esc(cut(c.Problem(w.Texts), longest))
	if c.Request() != "" {
		line = "<code>" + esc(cut(c.Request(), longest)) + "</code>: " + line
	}
	return line
}

func (w *Watcher) fixed(t *text, last state, ids []string) {
	if len(ids) == 0 {
		return
	}
	t.add("", "<b>"+esc(w.Texts.T("works_again", "count", len(ids)))+"</b>")
	if len(ids) <= shownFixed {
		for _, id := range ids {
			k := last.Problems[id]
			switch {
			case ofRun(id):
				t.add("✓ " + esc(w.Texts.T(id)))
			case k.App != "":
				t.add("✓ " + esc(k.App) + " · " + title(k.Scenario, k.Title, id))
			default:
				t.add("✓ " + title("", k.Title, id))
			}
		}
		return
	}
	var apps []string
	count := map[string]int{}
	for _, id := range ids {
		app := last.Problems[id].App
		if app == "" {
			app, _, _ = strings.Cut(id, "/")
		}
		if count[app]++; count[app] == 1 {
			apps = append(apps, app)
		}
	}
	for i, app := range apps {
		apps[i] = fmt.Sprintf("%s %d", esc(app), count[app])
	}
	t.add(strings.Join(apps, ", "))
}

// title is what a person calls the case; the ID is only for a case without a title.
func title(scenario, name, id string) string {
	switch {
	case name == "":
		return esc(cut(id, longest))
	case scenario == "":
		return esc(cut(name, longest))
	}
	return esc(cut(scenario, longest)) + ": " + esc(cut(name, longest))
}

func esc(s string) string { return html.EscapeString(s) }

// cut shortens a text to n characters and one line.
func cut(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if runes := []rune(s); len(runes) > n {
		return string(runes[:n]) + "…"
	}
	return s
}
