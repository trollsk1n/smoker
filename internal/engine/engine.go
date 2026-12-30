// Package engine runs the cases of a project.
package engine

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/trollsk1n/smoker/internal/expr"
	"github.com/trollsk1n/smoker/internal/lang"
	"github.com/trollsk1n/smoker/internal/project"
	"github.com/trollsk1n/smoker/internal/spec"
)

func isUnset(err error) bool { return errors.Is(err, expr.ErrUnset) }

// Options of a run.
type Options struct {
	Only      []string // ID or its part, * is allowed
	RealPace  bool     // keep the pauses of a person
	OnRequest bool     // also the cases marked as run: on_request
	OnCase    func(*CaseResult)
	Texts     *lang.Texts // the language of the report, English by default
}

// Engine runs a project in one environment.
type Engine struct {
	project *project.Project
	env     *project.Environment
	specs   map[string]*spec.Spec // by the file
	secrets map[string]any
	redact  *redactor
	options Options
	pacer   pacer
}

// New prepares the engine: reads the secrets and the documentation.
func New(p *project.Project, environment string, options Options) (*Engine, error) {
	env := p.Environments[environment]
	if env == nil {
		names := slices.Sorted(maps.Keys(p.Environments))
		return nil, fmt.Errorf("unknown environment %q, there are: %s", environment, strings.Join(names, ", "))
	}
	secrets, err := p.Secrets(env)
	if err != nil {
		return nil, err
	}
	e := &Engine{project: p, env: env, secrets: secrets, options: options, specs: map[string]*spec.Spec{}, pacer: pacer{sent: map[string][]time.Time{}}, redact: &redactor{names: p.Redact}}
	e.redact.add(secrets)
	files := []string{p.OpenAPI.File}
	for _, profile := range p.Profiles {
		files = append(files, profile.OpenAPI)
	}
	for _, file := range files {
		if file == "" || e.specs[file] != nil {
			continue
		}
		if e.specs[file], err = openSpec(p, file); err != nil {
			return nil, err
		}
	}
	return e, nil
}

// spec returns the documentation of the client, nil when there is none.
func (e *Engine) spec(profile *project.Profile) *spec.Spec {
	return e.specs[cmp.Or(profile.OpenAPI, e.project.OpenAPI.File)]
}

func openSpec(p *project.Project, file string) (*spec.Spec, error) {
	inside := func(name string) string {
		if filepath.IsAbs(name) {
			return name
		}
		return filepath.Join(p.Dir, name)
	}
	refs := map[string]string{}
	for prefix, folder := range p.OpenAPI.Refs {
		refs[prefix] = inside(folder)
	}
	var shared []string
	for _, file := range p.OpenAPI.Components {
		shared = append(shared, inside(file))
	}
	return spec.Open(inside(file), refs, shared)
}

// planned is a case with one set of repeat_for values.
type planned struct {
	id       string
	scenario *project.Scenario
	item     *project.Case
	values   map[string]any
}

func (e *Engine) scope(profile *project.Profile, values map[string]any) *scope {
	defs := map[string]any{}
	maps.Copy(defs, e.project.Vars)
	maps.Copy(defs, profile.Vars)
	maps.Copy(defs, e.env.Vars)
	fixed := map[string]any{"secret": e.secrets, "env": e.env.Name, "profile": profile.Name}
	maps.Copy(fixed, values)
	return newScope(profile, defs, fixed)
}

func (e *Engine) plan() ([]planned, error) {
	var list []planned
	for _, s := range e.project.Scenarios {
		for _, c := range s.Cases {
			id := s.ID + "/" + c.ID
			sets, err := e.repeat(e.project.Profiles[s.Profile], c)
			if err != nil {
				return nil, fmt.Errorf("%s: repeat_for: %w", c.Pos, err)
			}
			for _, values := range sets {
				name := id
				if label := e.label(values); label != "" {
					name += "[" + label + "]"
				}
				if e.selected(name) {
					list = append(list, planned{name, s, c, values})
				}
			}
		}
	}
	return list, nil
}

func (e *Engine) selected(id string) bool {
	if len(e.options.Only) == 0 {
		return true
	}
	for _, pattern := range e.options.Only {
		if strings.Contains(id, pattern) || strings.Contains(pattern, "*") && glob(pattern, id) {
			return true
		}
	}
	return false
}

// repeat returns the sets of values: a list of maps as is, a map of lists as all the combinations.
func (e *Engine) repeat(profile *project.Profile, c *project.Case) ([]map[string]any, error) {
	if c.Repeat == nil || c.Manual {
		return []map[string]any{nil}, nil
	}
	value, err := e.scope(profile, nil).eval(c.Repeat)
	if err != nil {
		return nil, err
	}
	switch v := value.(type) {
	case []any:
		var sets []map[string]any
		for _, item := range v {
			m, ok := item.(map[string]any)
			if !ok {
				return nil, fmt.Errorf("expected a list of records")
			}
			sets = append(sets, m)
		}
		if len(sets) == 0 {
			return nil, fmt.Errorf("the list is empty, the case would never run")
		}
		return sets, nil
	case map[string]any:
		sets := []map[string]any{{}}
		for _, key := range slices.Sorted(maps.Keys(v)) {
			items, ok := v[key].([]any)
			if !ok || len(items) == 0 {
				return nil, fmt.Errorf("%s: expected a list", key)
			}
			var next []map[string]any
			for _, set := range sets {
				for _, item := range items {
					m := maps.Clone(set)
					m[key] = item
					next = append(next, m)
				}
			}
			sets = next
		}
		return sets, nil
	}
	return nil, fmt.Errorf("expected a list of records or lists of values")
}

// label names a set of values in the ID of the case, without secrets.
func (e *Engine) label(values map[string]any) string {
	if label, ok := values["label"]; ok {
		return expr.Text(label)
	}
	var parts []string
	for _, key := range slices.Sorted(maps.Keys(values)) {
		text := expr.Text(values[key])
		if !e.redact.secret(key) && e.redact.text(text) == text && len(text) <= 20 {
			parts = append(parts, text)
		}
	}
	return strings.Join(parts, ",")
}

// IDs lists the cases the options select.
func (e *Engine) IDs() ([]string, error) {
	plan, err := e.plan()
	ids := make([]string, len(plan))
	for i, p := range plan {
		ids[i] = p.id
		if p.item.Manual {
			ids[i] += "  (manual)"
		} else if p.item.OnRequest {
			ids[i] += "  (on request)"
		}
	}
	return ids, err
}

// Run runs the selected cases one by one: they share the test accounts.
func (e *Engine) Run(ctx context.Context) (*Report, error) {
	plan, err := e.plan()
	if err != nil {
		return nil, err
	}
	if len(plan) == 0 {
		return nil, fmt.Errorf("no cases match %s", strings.Join(e.options.Only, ", "))
	}
	report := &Report{Project: e.project.Name, Environment: e.env.Name, Started: time.Now()}
	for _, p := range plan {
		result := e.runCase(ctx, p)
		report.Cases = append(report.Cases, result)
		if e.options.OnCase != nil {
			e.options.OnCase(result)
		}
	}
	report.Duration = time.Since(report.Started)
	for _, c := range report.Cases {
		for _, s := range c.Steps {
			report.Waited += s.Waited
		}
	}
	return report, nil
}

// caseRun is the state of one running case.
type caseRun struct {
	engine *Engine
	client *client
	values map[string]any // of repeat_for
	mu     sync.Mutex
	others map[string]*scope // clients of isolated steps with a name
	result *CaseResult
}

func (e *Engine) runCase(ctx context.Context, p planned) *CaseResult {
	result := &CaseResult{
		ID: p.id, Scenario: p.scenario.Name, Title: p.item.Title, Profile: p.scenario.Profile, App: e.project.Profiles[p.scenario.Profile].Title, Pos: p.item.Pos,
		Status: Passed, Started: time.Now(), Steps: []*StepResult{}, KnownProblems: p.item.KnownProblems,
	}
	switch {
	case p.item.Manual:
		result.Status, result.Reason = Skipped, e.options.Texts.T("manual")
		return result
	case p.item.OnRequest && !e.options.OnRequest:
		result.Status, result.Reason = Skipped, e.options.Texts.T("on_request")
		return result
	case ctx.Err() != nil:
		result.Status, result.Reason = Skipped, e.options.Texts.T("stopped")
		return result
	}
	r := &caseRun{engine: e, values: p.values, result: result, client: newClient(e.project)}
	defer r.client.http.CloseIdleConnections()
	vars := e.scope(e.project.Profiles[p.scenario.Profile], p.values)

	var ready []*project.Recipe
	prepared := r.prepare(ctx, vars, p.item.Given, &ready)
	if !prepared {
		result.Status = Blocked
	} else if r.sequence(ctx, vars, "steps", p.item.Steps); r.failed("steps") {
		result.Status = Failed
	}

	// The cleanup also runs after a failure and after Ctrl+C.
	cleanup := context.WithoutCancel(ctx)
	if prepared {
		r.sequence(cleanup, vars, "cleanup", p.item.Cleanup)
	}
	for _, recipe := range slices.Backward(ready) {
		r.sequence(cleanup, vars, "cleanup", recipe.Cleanup)
	}
	if result.Status == Passed && r.failed("cleanup") {
		result.Status, result.Reason = Failed, e.options.Texts.T("cleanup_failed")
	}
	sort.SliceStable(result.Steps, func(i, j int) bool { return result.Steps[i].Started.Before(result.Steps[j].Started) })
	result.Duration = time.Since(result.Started)
	return result
}

// prepare runs the recipes of given, each one once.
func (r *caseRun) prepare(ctx context.Context, vars *scope, names []string, ready *[]*project.Recipe) bool {
	for _, name := range names {
		recipe := vars.profile.Given[name]
		if slices.Contains(*ready, recipe) {
			continue
		}
		if !r.prepare(ctx, vars, recipe.Given, ready) {
			return false
		}
		*ready = append(*ready, recipe)
		phase := "given " + name
		if r.sequence(ctx, vars, phase, recipe.Steps); r.failed(phase) {
			r.result.Reason = r.engine.options.Texts.T("could_not_prepare", "name", name)
			return false
		}
	}
	return true
}

func (r *caseRun) failed(phase string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.ContainsFunc(r.result.Steps, func(s *StepResult) bool { return s.Phase == phase && len(s.Problems) > 0 })
}

func (r *caseRun) record(s *StepResult) {
	for _, list := range [][]string{s.Problems, s.Warnings} {
		for i := range list {
			list[i] = personal.ReplaceAllString(r.engine.redact.text(list[i]), mask)
		}
	}
	s.Name = r.engine.redact.text(s.Name)
	r.mu.Lock()
	defer r.mu.Unlock()
	r.result.Steps = append(r.result.Steps, s)
}

// sequence runs the steps in order. It returns false when the next steps make no sense: the application would
// not get so far. A failed GET without save does not stop the case, the rest of the screen is still checked.
func (r *caseRun) sequence(ctx context.Context, vars *scope, phase string, steps []*project.Step) bool {
	for _, step := range steps {
		if ctx.Err() != nil {
			r.record(&StepResult{Phase: phase, Pos: step.Pos, Name: "stopped", Started: time.Now(), Problems: []string{r.engine.options.Texts.T("stopped")}})
			return false
		}
		if !r.step(ctx, vars, phase, step) {
			return false
		}
	}
	return true
}

// other returns the variables of another client. A named one keeps them until the end of the case, so the second
// person signs in once.
func (r *caseRun) other(vars *scope, step *project.Step) *scope {
	fresh := func() *scope {
		if profile := r.engine.project.Profiles[step.Client]; profile != nil {
			return r.engine.scope(profile, r.values)
		}
		return vars.fresh()
	}
	name := step.As
	if name == "" {
		return fresh()
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.others[name] == nil {
		if r.others == nil {
			r.others = map[string]*scope{}
		}
		r.others[name] = fresh()
	}
	return r.others[name]
}

func (r *caseRun) step(ctx context.Context, vars *scope, phase string, step *project.Step) bool {
	broken := func(name string, err error) bool {
		r.record(&StepResult{Phase: phase, Pos: step.Pos, Name: name, Started: time.Now(), Problems: []string{err.Error()}})
		return false
	}
	if ok, err := vars.holds(step.When); err != nil {
		return broken("when", err)
	} else if !ok {
		return true
	}
	switch step.Kind {
	case project.Parallel:
		var wg sync.WaitGroup
		ok := make([]bool, len(step.Steps))
		for i, branch := range step.Steps {
			wg.Go(func() { ok[i] = r.step(ctx, vars, phase, branch) })
		}
		wg.Wait()
		return !slices.Contains(ok, false)
	case project.Use:
		return r.sequence(ctx, vars, phase, vars.profile.Groups[step.Group])
	case project.Isolated:
		values, err := vars.eval(step.With)
		if err != nil {
			return broken("with", err)
		}
		other := r.other(vars, step)
		other.set(values.(map[string]any))
		return r.sequence(ctx, other, phase, step.Steps)
	case project.Pause:
		pause := step.Pause
		if !r.engine.options.RealPace {
			pause = min(pause, time.Duration(r.engine.project.Limits.MaxPause))
		}
		select {
		case <-time.After(pause):
		case <-ctx.Done():
		}
		return true
	case project.Set:
		value, err := vars.eval(step.Set)
		if err != nil {
			return broken("set", err)
		}
		vars.set(value.(map[string]any))
		return true
	}
	return r.request(ctx, vars, phase, step)
}
