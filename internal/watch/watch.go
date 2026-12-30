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
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"github.com/trollsk1n/smoker/internal/engine"
	"github.com/trollsk1n/smoker/internal/lang"
)

// remindAfter: what is still broken is repeated this long after the last message.
const remindAfter = 24 * time.Hour

// Watcher runs the scenarios again and again.
type Watcher struct {
	Name   string        // of the project and the environment, the title of the messages
	Every  time.Duration // from the start of one run to the start of the next one
	Before string        // shell command before each run, for example to fetch the documentation
	After  string        // shell command after each run, for example to delete the test data
	State  string        // file that keeps what is broken between the runs and the restarts; empty = memory only
	Run    func(ctx context.Context) (*engine.Report, error)
	Send   func(ctx context.Context, m Message) error // nil = nobody is told
	Log    io.Writer
	Texts  *lang.Texts    // the language of the messages; Run may change it
	Zone   *time.Location // of the times in the report
	Now    func() time.Time

	memory state
}

// state is what the watcher remembers between the runs.
type state struct {
	LastRun  time.Time        `json:"last_run"`
	Told     time.Time        `json:"told,omitzero"`      // the last message
	Problems map[string]known `json:"problems,omitempty"` // ID -> what is broken and already told about
}

// known is enough to write later that the case works again, even when it is not in the project anymore.
type known struct {
	App      string `json:"app,omitempty"`
	Scenario string `json:"scenario,omitempty"`
	Title    string `json:"title"`
}

// UnmarshalJSON also reads the state of smoker 0.2, where a problem was only its title.
func (k *known) UnmarshalJSON(data []byte) error {
	if len(data) > 0 && data[0] == '"' {
		return json.Unmarshal(data, &k.Title)
	}
	type plain known
	return json.Unmarshal(data, (*plain)(k))
}

// problem is one broken thing: a case, or a run that could not be done.
type problem struct {
	id   string
	item *engine.CaseResult // nil for the run itself
	err  error              // why the run could not be done
}

func (p problem) known() known {
	if p.item == nil {
		return known{}
	}
	return known{App: p.item.App, Scenario: p.item.Scenario, Title: p.item.Title}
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
		problems = append(problems, problem{id: "before", err: err})
	} else if report, err = w.Run(ctx); err != nil {
		problems = append(problems, problem{id: "run", err: err})
	} else {
		for _, c := range report.Broken() {
			problems = append(problems, problem{id: c.ID, item: c})
		}
	}
	// The data of a stopped run is deleted by the next one.
	if ctx.Err() != nil {
		return nil
	}
	if err := w.command(ctx, w.After); err != nil && ctx.Err() == nil {
		problems = append(problems, problem{id: "after", err: err})
	}

	last, err := w.load()
	if err != nil {
		fmt.Fprintln(w.Log, "watch: the state is lost:", err)
	}
	next := state{LastRun: w.now(), Told: last.Told, Problems: last.Problems}
	var failed error
	if m := w.message(last, report, problems); m.Text != "" {
		if w.Send != nil {
			failed = w.Send(ctx, m)
		}
		// What could not be told stays new for the next run.
		if failed == nil || errors.Is(failed, ErrFile) {
			next.Told, next.Problems = next.LastRun, map[string]known{}
			for _, p := range problems {
				next.Problems[p.id] = p.known()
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
