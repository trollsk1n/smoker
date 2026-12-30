package project

import (
	"bytes"
	"cmp"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"
)

// FileName is the root file of a connected project.
const FileName = "smoker.yaml"

type stepList []yaml.Node

type recipeFile struct {
	Given   []string `yaml:"given"`
	Steps   stepList `yaml:"steps"`
	Cleanup stepList `yaml:"cleanup"`
}

type projectFile struct {
	Name         string                  `yaml:"name"`
	Language     string                  `yaml:"language"`
	Timezone     string                  `yaml:"timezone"`
	OpenAPI      OpenAPI                 `yaml:"openapi"`
	Environments map[string]*Environment `yaml:"environments"`
	Limits       Limits                  `yaml:"limits"`
	Retry        *Retry                  `yaml:"retry"`
	Redact       []string                `yaml:"redact"`
	Vars         map[string]any          `yaml:"vars"`
	Groups       map[string]stepList     `yaml:"groups"`
	Given        map[string]recipeFile   `yaml:"given"`
}

type profileFile struct {
	Name    string                `yaml:"name"`
	Title   string                `yaml:"title"`
	BaseURL string                `yaml:"base_url"`
	OpenAPI string                `yaml:"openapi"`
	Vars    map[string]any        `yaml:"vars"`
	Headers map[string]string     `yaml:"headers"`
	Auth    []AuthRule            `yaml:"auth"`
	Groups  map[string]stepList   `yaml:"groups"`
	Given   map[string]recipeFile `yaml:"given"`
}

type caseFile struct {
	Title         string    `yaml:"title"`
	Source        string    `yaml:"source"`
	Run           string    `yaml:"run"`
	Given         []string  `yaml:"given"`
	RepeatFor     yaml.Node `yaml:"repeat_for"`
	Steps         stepList  `yaml:"steps"`
	Cleanup       stepList  `yaml:"cleanup"`
	KnownProblems []string  `yaml:"known_problems"`
}

type scenarioFile struct {
	Name        string    `yaml:"name"`
	Profile     string    `yaml:"profile"`
	Cases       yaml.Node `yaml:"cases"`
	NotRepeated []string  `yaml:"not_repeated"`
}

// Load reads the project in dir. All the mistakes of the files are returned together.
func Load(dir string) (*Project, error) {
	l := &loader{dir: dir}
	p := l.project()
	return p, errors.Join(l.errs...)
}

type loader struct {
	dir  string
	errs []error
}

func (l *loader) fail(pos, format string, args ...any) {
	l.errs = append(l.errs, fmt.Errorf("%s: %s", pos, fmt.Sprintf(format, args...)))
}

func (l *loader) read(name string, out any) bool {
	data, err := os.ReadFile(filepath.Join(l.dir, name))
	if err != nil {
		l.errs = append(l.errs, err)
		return false
	}
	decoder := yaml.NewDecoder(bytes.NewReader(data))
	decoder.KnownFields(true)
	if err := decoder.Decode(out); err != nil {
		l.fail(name, "%v", err)
		return false
	}
	return true
}

func (l *loader) project() *Project {
	var f projectFile
	if !l.read(FileName, &f) {
		return nil
	}
	p := &Project{
		Dir: l.dir, Name: f.Name, Language: f.Language, Timezone: time.UTC, OpenAPI: f.OpenAPI, Environments: f.Environments, Limits: f.Limits,
		Retry:  Retry{Times: 1, Delay: Duration(2 * time.Second), Status: []int{502, 503, 504}},
		Redact: append([]string{"token", "password", "secret", "authorization", "api_key"}, f.Redact...),
		Vars:   normalMap(f.Vars), Profiles: map[string]*Profile{},
	}
	if p.Name == "" {
		l.fail(FileName, "name is required")
	}
	if f.Timezone != "" {
		zone, err := time.LoadLocation(f.Timezone)
		if err != nil {
			l.fail(FileName, "timezone: %v", err)
		} else {
			p.Timezone = zone
		}
	}
	if p.Limits.Timeout == 0 {
		p.Limits.Timeout = Duration(30 * time.Second)
	}
	for _, rate := range p.Limits.Rate {
		if len(rate.Match) == 0 || rate.Times < 1 || rate.Per <= 0 {
			l.fail(FileName, "limits.rate needs match, times and per")
		}
	}
	if f.Retry != nil {
		p.Retry = *f.Retry
	}
	if len(p.Environments) == 0 {
		l.fail(FileName, "environments are required")
	}
	for name, env := range p.Environments {
		if env == nil || env.BaseURL == "" {
			l.fail(FileName, "environment %s: base_url is required", name)
			continue
		}
		env.Name, env.Vars = name, normalMap(env.Vars)
	}
	p.Groups = l.groups(FileName, f.Groups)
	p.Given = l.recipes(FileName, f.Given)

	for _, file := range l.files("profiles") {
		var pf profileFile
		if !l.read(file, &pf) {
			continue
		}
		if pf.Name == "" {
			pf.Name = strings.TrimSuffix(filepath.Base(file), filepath.Ext(file))
		}
		profile := &Profile{
			Name: pf.Name, Title: cmp.Or(pf.Title, pf.Name), File: file, BaseURL: pf.BaseURL, OpenAPI: pf.OpenAPI, Vars: normalMap(pf.Vars), Headers: pf.Headers, Auth: pf.Auth,
			Groups: maps.Clone(p.Groups), Given: maps.Clone(p.Given),
		}
		maps.Copy(profile.Groups, l.groups(file, pf.Groups))
		maps.Copy(profile.Given, l.recipes(file, pf.Given))
		if p.Profiles[pf.Name] != nil {
			l.fail(file, "profile %s is already defined in %s", pf.Name, p.Profiles[pf.Name].File)
		}
		p.Profiles[pf.Name] = profile
	}
	for _, file := range l.files("scenarios") {
		if s := l.scenario(file); s != nil {
			if p.Profiles[s.Profile] == nil {
				l.fail(file, "unknown profile %q", s.Profile)
				continue
			}
			p.Scenarios = append(p.Scenarios, s)
		}
	}
	return p
}

func (l *loader) files(folder string) []string {
	var list []string
	err := filepath.WalkDir(filepath.Join(l.dir, folder), func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if ext := filepath.Ext(path); !d.IsDir() && (ext == ".yaml" || ext == ".yml") {
			rel, _ := filepath.Rel(l.dir, path)
			list = append(list, rel)
		}
		return nil
	})
	if err != nil {
		l.errs = append(l.errs, err)
	}
	sort.Strings(list)
	return list
}

func (l *loader) scenario(file string) *Scenario {
	var f scenarioFile
	if !l.read(file, &f) {
		return nil
	}
	rel, _ := filepath.Rel("scenarios", file)
	s := &Scenario{
		ID:   filepath.ToSlash(strings.TrimSuffix(rel, filepath.Ext(rel))),
		Name: f.Name, Profile: f.Profile, NotRepeated: f.NotRepeated,
	}
	if f.Cases.Kind != yaml.MappingNode || len(f.Cases.Content) == 0 {
		l.fail(file, "cases are required")
		return nil
	}
	for i := 0; i < len(f.Cases.Content); i += 2 {
		key, node := f.Cases.Content[i], f.Cases.Content[i+1]
		pos := fmt.Sprintf("%s:%d", file, key.Line)
		var cf caseFile
		if err := strict(node, &cf); err != nil {
			l.fail(pos, "%v", err)
			continue
		}
		c := &Case{
			ID: key.Value, Pos: pos, Title: cf.Title, Source: cf.Source, Given: cf.Given,
			KnownProblems: cf.KnownProblems, Steps: l.steps(file, cf.Steps), Cleanup: l.steps(file, cf.Cleanup),
		}
		switch cf.Run {
		case "":
		case "manual":
			c.Manual = true
		case "on_request":
			c.OnRequest = true
		default:
			l.fail(pos, "run: %q, only manual and on_request are supported", cf.Run)
		}
		if cf.RepeatFor.Kind != 0 {
			c.Repeat = l.value(file, &cf.RepeatFor)
		}
		if len(c.Steps) == 0 {
			l.fail(pos, "steps are required")
		}
		s.Cases = append(s.Cases, c)
	}
	return s
}

func (l *loader) groups(file string, in map[string]stepList) map[string][]*Step {
	out := map[string][]*Step{}
	for name, list := range in {
		out[name] = l.steps(file, list)
	}
	return out
}

func (l *loader) recipes(file string, in map[string]recipeFile) map[string]*Recipe {
	out := map[string]*Recipe{}
	for name, r := range in {
		pos := file
		if len(r.Steps) > 0 {
			pos = fmt.Sprintf("%s:%d", file, r.Steps[0].Line)
		}
		out[name] = &Recipe{Name: name, Pos: pos, Given: r.Given, Steps: l.steps(file, r.Steps), Cleanup: l.steps(file, r.Cleanup)}
	}
	return out
}

func (l *loader) steps(file string, list []yaml.Node) []*Step {
	steps := make([]*Step, 0, len(list))
	for i := range list {
		if step := l.step(file, &list[i]); step != nil {
			steps = append(steps, step)
		}
	}
	return steps
}

var requestKey = regexp.MustCompile(`^(GET|POST|PUT|PATCH|DELETE|HEAD|OPTIONS) (/\S*)$`)

func (l *loader) step(file string, node *yaml.Node) *Step {
	if node.Kind == yaml.AliasNode {
		node = node.Alias
	}
	s := &Step{Kind: -1, Pos: fmt.Sprintf("%s:%d", file, node.Line)}
	if node.Kind != yaml.MappingNode {
		l.fail(s.Pos, `a step is a "key: value" record`)
		return nil
	}
	kind := func(k Kind) {
		if s.Kind != -1 {
			l.fail(s.Pos, "two actions in one step")
		}
		s.Kind = k
	}
	requestOnly, isolatedOnly := "", ""
	for i := 0; i < len(node.Content); i += 2 {
		key, value := node.Content[i].Value, node.Content[i+1]
		if m := requestKey.FindStringSubmatch(key); m != nil {
			kind(Request)
			s.Method, s.Path, s.Status = m[1], m[2], l.statuses(s.Pos, value)
			continue
		}
		var err error
		switch key {
		case "parallel", "isolated":
			kind(map[string]Kind{"parallel": Parallel, "isolated": Isolated}[key])
			if value.Kind != yaml.SequenceNode {
				l.fail(s.Pos, "%s needs a list of steps", key)
				continue
			}
			list := make([]yaml.Node, len(value.Content))
			for i, n := range value.Content {
				list[i] = *n
			}
			s.Steps = l.steps(file, list)
		case "use":
			kind(Use)
			err = value.Decode(&s.Group)
		case "pause":
			kind(Pause)
			s.Pause, err = duration(value)
		case "set":
			kind(Set)
			s.Set = l.mapping(file, value)
		case "with":
			isolatedOnly = key
			s.With = l.mapping(file, value)
		case "profile":
			isolatedOnly = key
			err = value.Decode(&s.Client)
		case "as":
			isolatedOnly = key
			err = value.Decode(&s.As)
		case "when":
			err = value.Decode(&s.When)
		case "seen", "note": // notes for people
		case "body":
			requestOnly = key
			s.Body, s.HasBody = l.value(file, value), true
		case "form":
			requestOnly = key
			s.Form = l.mapping(file, value)
		case "files":
			requestOnly = key
			err = value.Decode(&s.Files)
		case "query":
			requestOnly = key
			s.Query = l.mapping(file, value)
		case "headers":
			requestOnly = key
			s.Headers = l.mapping(file, value)
		case "expect":
			requestOnly = key
			s.Expect = l.mapping(file, value)
		case "save":
			requestOnly = key
			err = value.Decode(&s.Save)
		case "forget":
			requestOnly = key
			err = value.Decode(&s.Forget)
		case "auth":
			requestOnly = key
			if value.Value != "none" {
				l.fail(s.Pos, "auth: only none is supported, the rest is chosen by the rules of the profile")
			}
			s.NoAuth = true
		case "slow":
			requestOnly = key
			s.Slow, err = duration(value)
		case "within":
			requestOnly = key
			s.Within, err = duration(value)
		default:
			l.fail(s.Pos, "unknown key %q", key)
		}
		if err != nil {
			l.fail(s.Pos, "%s: %v", key, err)
		}
	}
	switch {
	case s.Kind == -1:
		l.fail(s.Pos, `no action: expected "GET /path", parallel, use, pause, set or isolated`)
		return nil
	case s.Kind != Request && requestOnly != "":
		l.fail(s.Pos, "%s belongs to a request", requestOnly)
	case s.Kind != Isolated && isolatedOnly != "":
		l.fail(s.Pos, "%s belongs to isolated", isolatedOnly)
	case s.Within > 0 && s.Method != "GET":
		l.fail(s.Pos, "within is only for GET: other requests change data")
	case s.HasBody && (s.Form != nil || s.Files != nil):
		l.fail(s.Pos, "body cannot be combined with form and files")
	}
	return s
}

func (l *loader) statuses(pos string, node *yaml.Node) []int {
	var list []int
	if node.Kind == yaml.ScalarNode {
		n, err := strconv.Atoi(node.Value)
		if err == nil {
			list = []int{n}
		}
	} else if err := node.Decode(&list); err != nil {
		list = nil
	}
	if len(list) == 0 || slices.ContainsFunc(list, func(n int) bool { return n < 100 || n > 599 }) {
		l.fail(pos, "expected the status of the answer: 200 or [200, 204]")
	}
	return list
}

func (l *loader) value(file string, node *yaml.Node) any {
	var v any
	if err := node.Decode(&v); err != nil {
		l.fail(fmt.Sprintf("%s:%d", file, node.Line), "%v", err)
	}
	return Normal(v)
}

func (l *loader) mapping(file string, node *yaml.Node) map[string]any {
	m, ok := l.value(file, node).(map[string]any)
	if !ok {
		l.fail(fmt.Sprintf("%s:%d", file, node.Line), `expected "key: value" records`)
	}
	return m
}

// duration reads 1.5 (seconds) or 300ms.
func duration(node *yaml.Node) (time.Duration, error) {
	if seconds, err := strconv.ParseFloat(node.Value, 64); err == nil {
		return time.Duration(seconds * float64(time.Second)), nil
	}
	return time.ParseDuration(node.Value)
}

// strict decodes a node and refuses unknown keys; yaml.Node.Decode itself has no such option.
func strict(node *yaml.Node, out *caseFile) error {
	known := []string{"title", "source", "run", "given", "repeat_for", "steps", "cleanup", "known_problems"}
	if node.Kind != yaml.MappingNode {
		return errors.New("a case is a record with steps")
	}
	for i := 0; i < len(node.Content); i += 2 {
		if key := node.Content[i].Value; !slices.Contains(known, key) {
			return fmt.Errorf("unknown key %q", key)
		}
	}
	return node.Decode(out)
}

// Normal converts decoded YAML to the types of decoded JSON: every key is a string.
func Normal(v any) any {
	switch v := v.(type) {
	case map[string]any:
		return normalMap(v)
	case map[any]any:
		m := make(map[string]any, len(v))
		for k, item := range v {
			m[fmt.Sprint(k)] = Normal(item)
		}
		return m
	case []any:
		for i := range v {
			v[i] = Normal(v[i])
		}
		return v
	case time.Time:
		return v.Format(time.DateOnly)
	}
	return v
}

func normalMap(m map[string]any) map[string]any {
	out := make(map[string]any, len(m))
	for k, v := range m {
		out[k] = Normal(v)
	}
	return out
}
