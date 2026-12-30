// Package report writes the result of a run for people and for other programs.
package report

import (
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/trollsk1n/smoker/internal/engine"
	"github.com/trollsk1n/smoker/internal/lang"
)

// Console prints the cases while the run goes on.
type Console struct {
	Out     io.Writer
	Verbose bool
	Texts   *lang.Texts
}

var marks = map[engine.Status]string{engine.Passed: "✓", engine.Failed: "✗", engine.Blocked: "!", engine.Skipped: "–"}

// Case prints one finished case; the steps are shown when it failed or in the verbose mode.
func (c Console) Case(r *engine.CaseResult) {
	fmt.Fprintf(c.Out, "%s %s", marks[r.Status], r.ID)
	if r.Title != "" {
		fmt.Fprintf(c.Out, "  %s", r.Title)
	}
	if r.Status != engine.Skipped {
		fmt.Fprintf(c.Out, "  (%s)", round(r.Duration))
	}
	if r.Reason != "" {
		fmt.Fprintf(c.Out, "  [%s]", r.Reason)
	}
	fmt.Fprintln(c.Out)
	bad := r.Status == engine.Failed || r.Status == engine.Blocked
	for _, s := range r.Steps {
		if c.Verbose || len(s.Problems) > 0 {
			mark := "✓"
			if len(s.Problems) > 0 {
				mark = "✗"
			}
			fmt.Fprintf(c.Out, "    %s %-8s %s", mark, c.Texts.T(phase(s.Phase)), s.Name)
			if s.Status != 0 {
				fmt.Fprintf(c.Out, " → %d, %s", s.Status, round(s.Duration))
			}
			fmt.Fprintf(c.Out, "  %s\n", s.Pos)
		}
		for _, p := range s.Problems {
			fmt.Fprintf(c.Out, "        %s\n", p)
		}
		if c.Verbose {
			for _, w := range s.Warnings {
				fmt.Fprintf(c.Out, "        ~ %s\n", w)
			}
		}
		if bad && len(s.Problems) > 0 {
			for _, line := range [][2]string{{c.Texts.T("request"), s.Request}, {c.Texts.T("response"), s.Response}, {c.Texts.T("request_id"), s.TraceID}} {
				if line[1] != "" && line[1] != "null" {
					fmt.Fprintf(c.Out, "        %s: %s\n", line[0], line[1])
				}
			}
		}
	}
}

// Summary prints the totals and the warnings, one line for the same warning of many requests.
func (c Console) Summary(r *engine.Report) {
	if warnings := warningsOf(r, c.Texts); len(warnings) > 0 {
		fmt.Fprintf(c.Out, "\n%s:\n", c.Texts.T("warnings"))
		for _, w := range warnings {
			fmt.Fprintf(c.Out, "  ~ %s: %s", w.Step, w.Text)
			if w.Count > 1 {
				fmt.Fprintf(c.Out, "  ×%d", w.Count)
			}
			fmt.Fprintln(c.Out)
		}
	}
	waited := ""
	if r.Waited > 0 {
		waited = ", " + c.Texts.T("duration_waited", "time", c.Texts.Duration(r.Waited))
	}
	fmt.Fprintf(c.Out, "\n%s, %s: ", r.Project, r.Environment)
	for _, status := range []engine.Status{engine.Passed, engine.Failed, engine.Blocked, engine.Skipped} {
		fmt.Fprintf(c.Out, "%s %d, ", c.Texts.T(string(status)), r.Count(status))
	}
	fmt.Fprintf(c.Out, "%s %d; %s%s\n", c.Texts.T("requests"), requestsOf(r), c.Texts.Duration(r.Duration), waited)
}

func phase(name string) string {
	if strings.HasPrefix(name, "given") {
		return "phase_given"
	}
	return "phase_" + name
}

func requestsOf(r *engine.Report) int {
	n := 0
	for _, c := range r.Cases {
		for _, s := range c.Steps {
			if s.Status != 0 {
				n++
			}
		}
	}
	return n
}

// warning is the same warning of one or many requests.
type warning struct {
	Step, Text string
	Count      int
}

func warningsOf(r *engine.Report, texts *lang.Texts) []*warning {
	var list []*warning
	index := map[warning]*warning{}
	for _, item := range r.Cases {
		for _, s := range item.Steps {
			for i, text := range s.Warnings {
				if s.Slow && i == 0 {
					text = texts.T("slow_answer")
				}
				key := warning{Step: s.Name, Text: text}
				if index[key] == nil {
					index[key] = &key
					list = append(list, index[key])
				}
				index[key].Count++
			}
		}
	}
	return list
}

func round(d time.Duration) time.Duration {
	if d < time.Second {
		return d.Round(time.Millisecond)
	}
	return d.Round(100 * time.Millisecond)
}

// JSON writes the whole report.
func JSON(path string, r *engine.Report) error {
	data, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return err
	}
	return write(path, data)
}

type junitSuites struct {
	XMLName xml.Name     `xml:"testsuites"`
	Suites  []junitSuite `xml:"testsuite"`
}

type junitSuite struct {
	Name     string      `xml:"name,attr"`
	Tests    int         `xml:"tests,attr"`
	Failures int         `xml:"failures,attr"`
	Errors   int         `xml:"errors,attr"`
	Skipped  int         `xml:"skipped,attr"`
	Time     float64     `xml:"time,attr"`
	Cases    []junitCase `xml:"testcase"`
}

type junitCase struct {
	Class   string        `xml:"classname,attr"`
	Name    string        `xml:"name,attr"`
	Time    float64       `xml:"time,attr"`
	Failure *junitProblem `xml:"failure"`
	Error   *junitProblem `xml:"error"`
	Skipped *junitProblem `xml:"skipped"`
}

type junitProblem struct {
	Message string `xml:"message,attr"`
	Text    string `xml:",chardata"`
}

// JUnit writes the format CI systems show as test results.
func JUnit(path string, r *engine.Report) error {
	suite := junitSuite{
		Name: r.Project + " " + r.Environment, Tests: len(r.Cases), Failures: r.Count(engine.Failed),
		Errors: r.Count(engine.Blocked), Skipped: r.Count(engine.Skipped), Time: r.Duration.Seconds(),
	}
	for _, c := range r.Cases {
		item := junitCase{Class: c.Profile, Name: c.ID, Time: c.Duration.Seconds()}
		problem := &junitProblem{Message: c.Reason}
		var lines []string
		for _, s := range c.Steps {
			for _, p := range s.Problems {
				lines = append(lines, fmt.Sprintf("%s (%s): %s", s.Name, s.Pos, p))
			}
		}
		if problem.Text = strings.Join(lines, "\n"); problem.Message == "" && len(lines) > 0 {
			problem.Message = lines[0]
		}
		switch c.Status {
		case engine.Failed:
			item.Failure = problem
		case engine.Blocked:
			item.Error = problem
		case engine.Skipped:
			item.Skipped = problem
		}
		suite.Cases = append(suite.Cases, item)
	}
	data, err := xml.MarshalIndent(junitSuites{Suites: []junitSuite{suite}}, "", "  ")
	if err != nil {
		return err
	}
	return write(path, append([]byte(xml.Header), data...))
}

func write(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, append(data, '\n'), 0o644)
}
