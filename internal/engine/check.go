package engine

import (
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/trollsk1n/smoker/internal/expr"
	"github.com/trollsk1n/smoker/internal/project"
)

// Check looks for mistakes in the files without sending requests: errors stop a run, warnings do not.
func (e *Engine) Check() (errs, warnings []string) {
	c := &checker{engine: e, seen: map[string]bool{}}
	c.common = map[string]bool{"secret": true, "env": true, "profile": true, "response": true, "item": true}
	for _, vars := range []map[string]any{e.project.Vars, e.env.Vars} {
		c.know(vars)
	}
	// The rules of a profile are shared: $token there is right when at least one case saves it.
	shared := map[string]map[string]bool{}
	for _, s := range e.project.Scenarios {
		profile := e.project.Profiles[s.Profile]
		for _, item := range s.Cases {
			c.scenarioCase(profile, item)
			if shared[s.Profile] == nil {
				shared[s.Profile] = map[string]bool{}
			}
			maps.Copy(shared[s.Profile], c.names)
		}
	}
	for name, names := range shared {
		profile := e.project.Profiles[name]
		c.names = names
		// A group or a recipe that no case uses yet may be the one that saves it.
		for _, steps := range profile.Groups {
			c.saved(profile, steps, nil)
		}
		for _, recipe := range profile.Given {
			c.saved(profile, recipe.Steps, nil)
		}
		c.profile(profile)
	}
	if _, err := e.plan(); err != nil {
		c.fail("%v", err)
	}
	sort.Strings(c.errs)
	sort.Strings(c.warnings)
	return c.errs, c.warnings
}

type checker struct {
	engine         *Engine
	common         map[string]bool
	names          map[string]bool // variables known to the current case
	seen           map[string]bool
	errs, warnings []string
}

func (c *checker) know(vars map[string]any) {
	for name := range vars {
		c.common[name] = true
	}
}

func (c *checker) once(list *[]string, format string, args ...any) {
	line := fmt.Sprintf(format, args...)
	if !c.seen[line] {
		c.seen[line] = true
		*list = append(*list, line)
	}
}

func (c *checker) fail(format string, args ...any) { c.once(&c.errs, format, args...) }

func (c *checker) scenarioCase(profile *project.Profile, item *project.Case) {
	c.names = maps.Clone(c.common)
	for name := range profile.Vars {
		c.names[name] = true
	}
	if sets, err := c.engine.repeat(profile, item); err == nil {
		for _, set := range sets {
			for name := range set {
				c.names[name] = true
			}
		}
	}
	lists := [][]*project.Step{}
	var recipes func(names []string, path []string)
	recipes = func(names, path []string) {
		for _, name := range names {
			recipe := profile.Given[name]
			switch {
			case recipe == nil && item.Manual: // a manual case may name a state that only a person can prepare
			case recipe == nil:
				c.fail("%s: unknown given %q", item.Pos, name)
			case slices.Contains(path, name):
				c.fail("%s: given %q needs itself", recipe.Pos, name)
			default:
				recipes(recipe.Given, append(slices.Clone(path), name))
				lists = append(lists, recipe.Steps, recipe.Cleanup)
			}
		}
	}
	recipes(item.Given, nil)
	lists = append(lists, item.Steps, item.Cleanup)
	for _, list := range lists {
		c.saved(profile, list, nil)
	}
	if item.Manual {
		return
	}
	for _, list := range lists {
		c.steps(profile, list, nil)
	}
}

func (c *checker) profile(profile *project.Profile) {
	c.value(profile.File, profile.BaseURL)
	for _, vars := range []map[string]any{c.engine.project.Vars, c.engine.env.Vars, profile.Vars} {
		c.value(profile.File, vars)
	}
	for _, rule := range c.engine.project.Limits.Rate {
		c.value(project.FileName, rule.By)
	}
	for _, rule := range profile.Auth {
		c.value(profile.File, rule.Value)
		c.value(profile.File, rule.When)
	}
	for _, value := range profile.Headers {
		c.value(profile.File, value)
	}
}

// saved collects the names the case creates while it runs.
func (c *checker) saved(profile *project.Profile, steps []*project.Step, path []string) {
	for _, step := range steps {
		for name := range step.Save {
			c.names[name] = true
		}
		for name := range step.Set {
			c.names[name] = true
		}
		for name := range step.With {
			c.names[name] = true
		}
		if other := c.engine.project.Profiles[step.Client]; other != nil {
			for name := range other.Vars {
				c.names[name] = true
			}
			c.saved(other, step.Steps, nil)
		} else {
			c.saved(profile, step.Steps, path)
		}
		if step.Kind == project.Use && !slices.Contains(path, step.Group) {
			c.saved(profile, profile.Groups[step.Group], append(slices.Clone(path), step.Group))
		}
	}
}

func (c *checker) steps(profile *project.Profile, steps []*project.Step, path []string) {
	for _, step := range steps {
		c.value(step.Pos, step.When)
		c.value(step.Pos, step.Set)
		c.value(step.Pos, step.With)
		if other := c.engine.project.Profiles[step.Client]; other != nil {
			c.steps(other, step.Steps, nil)
		} else {
			if step.Client != "" {
				c.fail("%s: unknown profile %q", step.Pos, step.Client)
			}
			c.steps(profile, step.Steps, path)
		}
		if step.Kind == project.Use {
			switch group, ok := profile.Groups[step.Group]; {
			case !ok:
				c.fail("%s: unknown group %q", step.Pos, step.Group)
			case slices.Contains(path, step.Group):
				c.fail("%s: group %q uses itself", step.Pos, step.Group)
			default:
				c.steps(profile, group, append(slices.Clone(path), step.Group))
			}
		}
		if step.Kind != project.Request {
			continue
		}
		c.value(step.Pos, step.Path)
		c.value(step.Pos, step.Body)
		for _, m := range []map[string]any{step.Form, step.Query, step.Headers, step.Expect} {
			c.value(step.Pos, m)
		}
		for _, source := range step.Save {
			c.value(step.Pos, source)
		}
		for _, file := range step.Files {
			if _, err := os.Stat(filepath.Join(c.engine.project.Dir, file.Path)); err != nil {
				c.fail("%s: no file %s", step.Pos, file.Path)
			}
		}
		c.document(profile, step)
	}
}

func (c *checker) document(profile *project.Profile, step *project.Step) {
	document := c.engine.spec(profile)
	if document == nil {
		return
	}
	op, err := document.Find(step.Method, step.Path)
	if err != nil {
		c.fail("documentation: %v", err) // the place is in the document, not in the scenario
		return
	}
	if op == nil {
		c.once(&c.warnings, "%s: %s %s is not documented", step.Pos, step.Method, step.Path)
		return
	}
	for _, status := range step.Status {
		if ok, err := op.Documented(status); err != nil {
			c.fail("documentation: %v", err)
		} else if !ok {
			c.once(&c.warnings, "%s: %s %s: status %d is not documented", step.Pos, step.Method, step.Path, status)
		}
	}
}

// value checks the expressions inside a string or a structure.
func (c *checker) value(pos string, v any) {
	switch v := v.(type) {
	case string:
		if !strings.Contains(v, "$") || v == "$for" || v == "$do" {
			return
		}
		names, err := expr.Names(v)
		if err != nil {
			c.fail("%s: %v", pos, err)
		}
		for _, name := range names {
			if !c.names[name] {
				c.fail("%s: unknown variable $%s", pos, name)
			}
		}
		for _, name := range secretNames(v) {
			if _, ok := c.engine.secrets[name]; !ok {
				c.fail("%s: no %s in the secrets of %s", pos, name, c.engine.env.Name)
			}
		}
	case []any:
		for _, item := range v {
			c.value(pos, item)
		}
	case map[string]any:
		for key, item := range v {
			c.value(pos, key)
			c.value(pos, item)
		}
	}
}

// secretNames finds $secret.NAME in an expression.
func secretNames(s string) []string {
	var names []string
	for {
		_, rest, ok := strings.Cut(s, "secret.")
		if !ok {
			return names
		}
		end := strings.IndexFunc(rest, func(c rune) bool {
			return c != '_' && (c < '0' || c > '9') && (c < 'a' || c > 'z') && (c < 'A' || c > 'Z')
		})
		if end < 0 {
			end = len(rest)
		}
		names = append(names, rest[:end])
		s = rest[end:]
	}
}
