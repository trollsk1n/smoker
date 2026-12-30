package report

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"fmt"
	"html/template"
	"io"
	"strings"
	"time"

	"github.com/trollsk1n/smoker/internal/engine"
	"github.com/trollsk1n/smoker/internal/lang"
)

//go:embed report.html
var page string

// HTML writes a page a person opens on a phone or a computer. It is one file without anything from the network.
func HTML(out io.Writer, r *engine.Report, texts *lang.Texts, zone *time.Location) error {
	if zone == nil {
		zone = time.UTC
	}
	t, err := template.New("report").Funcs(template.FuncMap{
		"t":        texts.T,
		"duration": texts.Duration,
		"status":   func(s engine.Status) string { return texts.T(string(s)) },
		"mark":     func(s engine.Status) string { return marks[s] },
		"answer":   texts.Status,
		"phase":    func(name string) string { return texts.T(phase(name)) },
		"problem":  func(s *engine.StepResult) string { return Problem(s, texts) },
		"cause":    func(c *Cause) string { return c.Problem(texts) },
		"body":     indent,
		"variant":  variant,
	}).Parse(page)
	if err != nil {
		return err
	}
	type app struct {
		Name      string
		Total     int
		Broken    int
		Scenarios []*App // the cases of one scenario under its name
	}
	var apps []*app
	for _, a := range Apps(r.Cases) {
		item := &app{Name: a.Name, Total: len(a.Cases)}
		for _, c := range a.Cases {
			if c.Status == engine.Failed || c.Status == engine.Blocked {
				item.Broken++
			}
			last := len(item.Scenarios) - 1
			if last < 0 || item.Scenarios[last].Name != c.Scenario {
				item.Scenarios = append(item.Scenarios, &App{Name: c.Scenario})
				last++
			}
			item.Scenarios[last].Cases = append(item.Scenarios[last].Cases, c)
		}
		apps = append(apps, item)
	}
	started := r.Started.In(zone).Format("02.01.2006 15:04")
	if zone == time.UTC {
		started += " UTC"
	}
	return t.Execute(out, map[string]any{
		"Lang": texts.Lang(), "Report": r, "Started": started,
		"Counts": []engine.Status{engine.Passed, engine.Failed, engine.Blocked, engine.Skipped}, "Requests": requestsOf(r),
		"Causes": Causes(r.Broken()), "Apps": apps, "Warnings": warningsOf(r, texts),
	})
}

// HTMLFile writes the page to a file.
func HTMLFile(path string, r *engine.Report, texts *lang.Texts, zone *time.Location) error {
	var b bytes.Buffer
	if err := HTML(&b, r, texts, zone); err != nil {
		return err
	}
	return write(path, b.Bytes())
}

// indent makes JSON readable; a text that was cut or is not JSON stays as it is.
func indent(text string) string {
	var b bytes.Buffer
	if text == "null" || json.Indent(&b, []byte(text), "", "  ") != nil {
		return text
	}
	return b.String()
}

// variant is the values of repeat_for in the ID of the case: ios/03-login/code[email] -> email.
func variant(id string) string {
	_, label, ok := strings.Cut(id, "[")
	if !ok {
		return ""
	}
	return strings.TrimSuffix(label, "]")
}

// FileName is the name of the page for a message: shop-dev-2026-12-30-1409.html.
func FileName(r *engine.Report, zone *time.Location) string {
	if zone == nil {
		zone = time.UTC
	}
	name := strings.Map(func(c rune) rune {
		if c == '-' || c == '_' || c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c > 127 {
			return c
		}
		return '-'
	}, strings.ToLower(r.Project+"-"+r.Environment))
	return fmt.Sprintf("%s-%s.html", name, r.Started.In(zone).Format("2006-01-02-1504"))
}
