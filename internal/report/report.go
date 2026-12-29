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
)

// Console prints the cases while the run goes on.
type Console struct {
	Out     io.Writer
	Verbose bool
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
			fmt.Fprintf(c.Out, "    %s %-8s %s", mark, phase(s.Phase), s.Name)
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
			for _, line := range [][2]string{{"request", s.Request}, {"response", s.Response}, {"id", s.TraceID}} {
				if line[1] != "" && line[1] != "null" {
					fmt.Fprintf(c.Out, "        %s: %s\n", line[0], line[1])
				}
			}
		}
	}
}

// Summary prints the totals and the warnings, one line for the same warning of many requests.
func (c Console) Summary(r *engine.Report) {
	type warning struct {
		text  string
		count int
	}
	var warnings []*warning
	index := map[string]*warning{}
	requests := 0
	for _, item := range r.Cases {
		for _, s := range item.Steps {
			if s.Status != 0 {
				requests++
			}
			for _, w := range s.Warnings {
				if strings.HasPrefix(w, "slow: ") {
					w = "slow answer"
				}
				text := s.Name + ": " + w
				if index[text] == nil {
					index[text] = &warning{text: text}
					warnings = append(warnings, index[text])
				}
				index[text].count++
			}
		}
	}
	if len(warnings) > 0 {
		fmt.Fprintf(c.Out, "\nWarnings:\n")
		for _, w := range warnings {
			fmt.Fprintf(c.Out, "  ~ %s", w.text)
			if w.count > 1 {
				fmt.Fprintf(c.Out, "  ×%d", w.count)
			}
			fmt.Fprintln(c.Out)
		}
	}
	waited := ""
	if r.Waited > 0 {
		waited = fmt.Sprintf(", %s of them waiting for limits.rate", round(r.Waited))
	}
	fmt.Fprintf(c.Out, "\n%s, %s: %d passed, %d failed, %d blocked, %d skipped; %d requests in %s%s\n",
		r.Project, r.Environment, r.Count(engine.Passed), r.Count(engine.Failed), r.Count(engine.Blocked),
		r.Count(engine.Skipped), requests, round(r.Duration), waited)
}

func phase(name string) string {
	if strings.HasPrefix(name, "given") {
		return "given"
	}
	return name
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
