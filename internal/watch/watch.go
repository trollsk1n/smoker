// Package watch repeats the run on a schedule and tells people when something breaks and when it works again.
package watch

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/trollsk1n/smoker/internal/engine"
)

const (
	// remindAfter: what is still broken is repeated this long after the last message.
	remindAfter = 24 * time.Hour
	// shown is how many cases one message describes; the rest is a number.
	shown = 8
	// longest line of a problem in a message.
	longest = 300
)

// Watcher runs the scenarios again and again.
type Watcher struct {
	Name   string        // of the project and the environment, the title of the messages
	Every  time.Duration // from the start of one run to the start of the next one
	Before string        // shell command before each run, for example to fetch the documentation
	After  string        // shell command after each run, for example to delete the test data
	State  string        // file that keeps what is broken between the runs and the restarts; empty = memory only
	Run    func(ctx context.Context) (*engine.Report, error)
	Send   func(ctx context.Context, text string) error // nil = nobody is told
	Log    io.Writer
	Now    func() time.Time

	memory state
}

// state is what the watcher remembers between the runs.
type state struct {
	LastRun  time.Time         `json:"last_run"`
	Told     time.Time         `json:"told,omitzero"`      // the last message
	Problems map[string]string `json:"problems,omitempty"` // ID -> title of what is broken and already told about
}

// problem is one broken thing: a case, or a run that could not be done.
type problem struct {
	id, title string
	lines     []string
}

// Loop runs until ctx is done. The first run starts at once.
func (w *Watcher) Loop(ctx context.Context) error {
	if w.Every <= 0 {
		return errors.New("the time between the runs must be positive")
	}
	for {
		started := w.now()
		if err := w.once(ctx); err != nil {
			fmt.Fprintln(w.Log, "watch:", err)
		}
		if ctx.Err() != nil {
			return nil
		}
		next := started.Add(w.Every)
		fmt.Fprintf(w.Log, "watch: the next run is at %s\n", next.UTC().Format("2006-01-02 15:04 UTC"))
		select {
		case <-time.After(next.Sub(w.now())):
		case <-ctx.Done():
			return nil
		}
	}
}

func (w *Watcher) now() time.Time {
	if w.Now != nil {
		return w.Now()
	}
	return time.Now()
}

// once does one run and tells about the changes. A run stopped by ctx says nothing about the API and is forgotten.
func (w *Watcher) once(ctx context.Context) error {
	var report *engine.Report
	var problems []problem
	err := w.command(ctx, w.Before)
	if err != nil {
		problems = append(problems, problem{id: "before", title: "The command before the run failed", lines: []string{err.Error()}})
	} else if report, err = w.Run(ctx); err != nil {
		problems = append(problems, problem{id: "run", title: "The run could not start", lines: []string{err.Error()}})
	} else {
		problems = append(problems, broken(report)...)
	}
	// The data of a stopped run is deleted by the next one.
	if ctx.Err() != nil {
		return nil
	}
	if err := w.command(ctx, w.After); err != nil && ctx.Err() == nil {
		problems = append(problems, problem{id: "after", title: "The command after the run failed", lines: []string{err.Error()}})
	}

	last, err := w.load()
	if err != nil {
		fmt.Fprintln(w.Log, "watch: the state is lost:", err)
	}
	next := state{LastRun: w.now(), Told: last.Told, Problems: last.Problems}
	var failed error
	if text := w.message(last, report, problems); text != "" {
		if w.Send != nil {
			failed = w.Send(ctx, text)
		}
		// What could not be told stays new for the next run.
		if failed == nil {
			next.Told, next.Problems = next.LastRun, map[string]string{}
			for _, p := range problems {
				next.Problems[p.id] = p.title
			}
		}
	}
	return errors.Join(failed, w.save(next))
}

// command runs a shell command; its output goes to the log only, as it may have secrets.
func (w *Watcher) command(ctx context.Context, line string) error {
	if line == "" {
		return nil
	}
	cmd := exec.CommandContext(ctx, "sh", "-c", line)
	cmd.Stdout, cmd.Stderr = w.Log, w.Log
	cmd.WaitDelay = 5 * time.Second
	return cmd.Run()
}

// broken lists the cases that did not pass.
func broken(r *engine.Report) []problem {
	var list []problem
	for _, c := range r.Cases {
		if c.Status != engine.Failed && c.Status != engine.Blocked {
			continue
		}
		p := problem{id: c.ID, title: c.Title}
		if c.Reason != "" {
			p.lines = append(p.lines, c.Reason)
		}
		for _, s := range c.Steps {
			if len(s.Problems) == 0 {
				continue
			}
			line := s.Name + ": " + s.Problems[0]
			if s.TraceID != "" {
				line += " (id " + s.TraceID + ")"
			}
			p.lines = append(p.lines, line)
		}
		list = append(list, p)
	}
	return list
}

// message describes what changed since the last message; empty when there is nothing to tell.
func (w *Watcher) message(last state, r *engine.Report, problems []problem) string {
	var fresh, still []problem
	now := map[string]bool{}
	for _, p := range problems {
		now[p.id] = true
		if _, known := last.Problems[p.id]; known {
			still = append(still, p)
		} else {
			fresh = append(fresh, p)
		}
	}
	var fixed []problem
	// Without a report nothing is known about the cases: they are neither fixed nor broken.
	for _, id := range slices.Sorted(maps.Keys(last.Problems)) {
		if !now[id] && (r != nil || id == "before" || id == "run" || id == "after") {
			fixed = append(fixed, problem{id: id, title: last.Problems[id]})
		}
	}
	remind := len(still) > 0 && w.now().Sub(last.Told) >= remindAfter
	if len(fresh)+len(fixed) == 0 && !remind {
		return ""
	}

	var b strings.Builder
	mark := "🔴"
	if len(problems) == 0 {
		mark = "🟢"
	}
	fmt.Fprintf(&b, "%s %s", mark, w.Name)
	if r != nil {
		fmt.Fprintf(&b, "\n✓ %d  ✗ %d  – %d  %s", r.Count(engine.Passed), r.Count(engine.Failed)+r.Count(engine.Blocked),
			r.Count(engine.Skipped), r.Duration.Round(time.Second))
	}
	section(&b, "Broken", "✗", fresh, true)
	section(&b, "Works again", "✓", fixed, false)
	section(&b, "Still broken", "✗", still, remind)
	return b.String()
}

func section(b *strings.Builder, title, mark string, list []problem, details bool) {
	if len(list) == 0 {
		return
	}
	fmt.Fprintf(b, "\n\n%s: %d", title, len(list))
	for i, p := range list {
		if i == shown {
			fmt.Fprintf(b, "\n… and %d more", len(list)-shown)
			return
		}
		fmt.Fprintf(b, "\n%s %s", mark, p.id)
		if p.title != "" {
			fmt.Fprintf(b, "\n   %s", p.title)
		}
		if details {
			// The first steps tell enough, the rest is in the report.
			for _, line := range p.lines[:min(len(p.lines), 2)] {
				fmt.Fprintf(b, "\n   %s", cut(line, longest))
			}
		}
	}
}

// cut shortens a text to n characters and one line.
func cut(text string, n int) string {
	text = strings.Join(strings.Fields(text), " ")
	if runes := []rune(text); len(runes) > n {
		return string(runes[:n]) + "…"
	}
	return text
}

func (w *Watcher) load() (state, error) {
	if w.State == "" {
		return w.memory, nil
	}
	var s state
	data, err := os.ReadFile(w.State)
	if errors.Is(err, fs.ErrNotExist) {
		return s, nil
	}
	return s, cmp.Or(err, json.Unmarshal(data, &s))
}

func (w *Watcher) save(s state) error {
	w.memory = s
	if w.State == "" {
		return nil
	}
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(w.State), 0o755); err != nil {
		return err
	}
	// A restart in the middle of the write must not lose the state.
	if err := os.WriteFile(w.State+".new", append(data, '\n'), 0o644); err != nil {
		return err
	}
	return os.Rename(w.State+".new", w.State)
}
