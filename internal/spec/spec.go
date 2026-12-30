// Package spec compares answers with OpenAPI 3.0 and 3.1 documents, including documents split into files.
package spec

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"go.yaml.in/yaml/v3"
	"golang.org/x/text/language"
	"golang.org/x/text/message"

	"github.com/trollsk1n/smoker/internal/project"
)

// Spec is an opened document.
type Spec struct {
	mu       sync.Mutex
	docs     map[string]any
	refs     map[string]string
	shared   map[string]any // components that every file may refer to
	legacy   bool           // OpenAPI 3.0: nullable instead of the null type
	root     string
	paths    []path
	compiler *jsonschema.Compiler
}

type path struct {
	template string
	pattern  *regexp.Regexp
	params   int
	at       place
}

// place is a node of a document: the file and the JSON pointer.
type place struct{ file, pointer string }

func (p place) child(key string) place {
	key = strings.ReplaceAll(strings.ReplaceAll(key, "~", "~0"), "/", "~1")
	return place{p.file, p.pointer + "/" + key}
}

func (p place) url() string { return p.file + "#" + (&url.URL{Path: p.pointer}).EscapedPath() }

// Operation is one documented method of a path.
type Operation struct {
	spec *Spec
	at   place
}

// Open reads the root file; the other files are read when a reference needs them. refs maps the prefix of
// absolute references (/docs/) to a local folder. shared are the files whose components the other files use
// as their own (#/components/...), the way bundlers join a document.
func Open(file string, refs map[string]string, shared []string) (*Spec, error) {
	abs, err := filepath.Abs(file)
	if err != nil {
		return nil, err
	}
	s := &Spec{docs: map[string]any{}, refs: refs, root: (&url.URL{Scheme: "file", Path: filepath.ToSlash(abs)}).String()}
	doc, err := s.Load(s.root)
	if err != nil {
		return nil, err
	}
	s.shared = map[string]any{}
	for _, name := range shared {
		if abs, err = filepath.Abs(name); err != nil {
			return nil, err
		}
		part, err := s.Load((&url.URL{Scheme: "file", Path: filepath.ToSlash(abs)}).String())
		if err != nil {
			return nil, err
		}
		if part, _ := part.(map[string]any); part["components"] == nil {
			return nil, fmt.Errorf("%s: no components", name)
		} else {
			join(s.shared, part)
		}
	}
	root, _ := doc.(map[string]any)
	version, _ := root["openapi"].(string)
	if !strings.HasPrefix(version, "3.") {
		return nil, fmt.Errorf("%s: OpenAPI 3 is expected, found %q", file, version)
	}
	if strings.HasPrefix(version, "3.0") {
		s.legacy = true
		nullable(doc)
		nullable(s.shared)
	}
	join(root, s.shared)
	s.compiler = jsonschema.NewCompiler()
	s.compiler.DefaultDraft(jsonschema.Draft2020)
	s.compiler.UseLoader(s)
	paths, _ := root["paths"].(map[string]any)
	for template := range paths {
		names := regexp.MustCompile(`\\\{[^/]*?\\\}`)
		quoted := regexp.QuoteMeta(template)
		s.paths = append(s.paths, path{
			template: template,
			pattern:  regexp.MustCompile("^" + names.ReplaceAllString(quoted, `[^/]+`) + "$"),
			params:   strings.Count(template, "{"),
			at:       place{s.root, ""}.child("paths").child(template),
		})
	}
	sort.Slice(s.paths, func(i, j int) bool {
		if s.paths[i].params != s.paths[j].params {
			return s.paths[i].params < s.paths[j].params
		}
		return s.paths[i].template < s.paths[j].template
	})
	return s, nil
}

// Load reads a file of the document; it is also the loader of the schema compiler.
func (s *Spec) Load(location string) (any, error) {
	if doc, ok := s.docs[location]; ok {
		return doc, nil
	}
	u, err := url.Parse(location)
	if err != nil {
		return nil, err
	}
	if u.Scheme != "file" {
		return nil, fmt.Errorf("%s: only local files are supported", location)
	}
	name := u.Path
	for prefix, folder := range s.refs {
		if rest, ok := strings.CutPrefix(name, prefix); ok {
			name = filepath.Join(folder, rest)
			break
		}
	}
	data, err := os.ReadFile(filepath.FromSlash(name))
	if err != nil {
		return nil, err
	}
	var doc any
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return nil, fmt.Errorf("%s: %w", u.Path, err)
	}
	doc = project.Normal(doc)
	if s.legacy {
		nullable(doc)
	}
	if m, ok := doc.(map[string]any); ok && len(s.shared) > 0 {
		join(m, s.shared)
	}
	s.docs[location] = doc
	return doc, nil
}

// join adds the components the document does not have itself.
func join(doc, from map[string]any) {
	sections, _ := from["components"].(map[string]any)
	own, _ := doc["components"].(map[string]any)
	if own == nil {
		own = map[string]any{}
	}
	for section, items := range sections {
		items, _ := items.(map[string]any)
		target, _ := own[section].(map[string]any)
		if target == nil {
			target = map[string]any{}
		}
		for name, item := range items {
			if _, ok := target[name]; !ok {
				target[name] = item
			}
		}
		own[section] = target
	}
	if len(own) > 0 {
		doc["components"] = own
	}
}

// nullable rewrites "nullable: true" of OpenAPI 3.0 to the null type of JSON Schema.
func nullable(v any) {
	switch v := v.(type) {
	case map[string]any:
		if v["nullable"] == true {
			if name, ok := v["type"].(string); ok {
				v["type"] = []any{name, "null"}
			}
			if list, ok := v["enum"].([]any); ok {
				v["enum"] = append(list, nil)
			}
		}
		for _, item := range v {
			nullable(item)
		}
	case []any:
		for _, item := range v {
			nullable(item)
		}
	}
}

// resolve returns the node and its place after following the references.
func (s *Spec) resolve(at place) (map[string]any, place, error) {
	for range 20 {
		doc, err := s.Load(at.file)
		if err != nil {
			return nil, at, err
		}
		for _, key := range strings.Split(at.pointer, "/")[1:] {
			key = strings.ReplaceAll(strings.ReplaceAll(key, "~1", "/"), "~0", "~")
			switch node := doc.(type) {
			case map[string]any:
				doc = node[key]
			case []any:
				i, err := strconv.Atoi(key)
				if err != nil || i < 0 || i >= len(node) {
					return nil, at, nil
				}
				doc = node[i]
			default:
				return nil, at, nil
			}
		}
		node, _ := doc.(map[string]any)
		ref, ok := node["$ref"].(string)
		if !ok {
			return node, at, nil
		}
		base, err := url.Parse(at.file)
		if err != nil {
			return nil, at, err
		}
		target, err := base.Parse(ref)
		if err != nil {
			return nil, at, err
		}
		pointer := target.Fragment
		target.Fragment, target.RawFragment = "", ""
		at = place{target.String(), pointer}
	}
	return nil, at, errors.New("too many nested references")
}

// Find returns the operation of a real path (/user/5) or of a path from a scenario (/user/$id); nil if undocumented.
func (s *Spec) Find(method, requestPath string) (*Operation, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, p := range s.paths {
		if p.template != requestPath && !p.pattern.MatchString(requestPath) {
			continue
		}
		item, at, err := s.resolve(p.at)
		if err != nil {
			return nil, err
		}
		if _, ok := item[strings.ToLower(method)]; ok {
			return &Operation{s, at.child(strings.ToLower(method))}, nil
		}
	}
	return nil, nil
}

func (o *Operation) response(status int) (map[string]any, place, error) {
	op, at, err := o.spec.resolve(o.at)
	if err != nil {
		return nil, at, err
	}
	responses, _ := op["responses"].(map[string]any)
	code := strconv.Itoa(status)
	for _, key := range []string{code, code[:1] + "XX", "default"} {
		if _, ok := responses[key]; ok {
			return o.spec.resolve(at.child("responses").child(key))
		}
	}
	return nil, at, nil
}

// Documented tells whether the operation describes the status.
func (o *Operation) Documented(status int) (bool, error) {
	o.spec.mu.Lock()
	defer o.spec.mu.Unlock()
	node, _, err := o.response(status)
	return node != nil, err
}

// ErrStatus tells that the documentation has no answer with this status.
var ErrStatus = errors.New("the status is not documented")

// Check compares the answer with the document and returns the differences in plain words.
func (o *Operation) Check(status int, body any) ([]string, error) {
	o.spec.mu.Lock()
	defer o.spec.mu.Unlock()
	response, at, err := o.response(status)
	if err != nil {
		return nil, err
	}
	if response == nil {
		return nil, ErrStatus
	}
	content, _ := response["content"].(map[string]any)
	for mime, media := range content {
		if !strings.Contains(mime, "json") {
			continue
		}
		if m, _ := media.(map[string]any); m["schema"] == nil {
			continue
		}
		schema, err := o.spec.compiler.Compile(at.child("content").child(mime).child("schema").url())
		if err != nil {
			return nil, err
		}
		var invalid *jsonschema.ValidationError
		if err := schema.Validate(body); errors.As(err, &invalid) {
			return differences(invalid), nil
		} else if err != nil {
			return nil, err
		}
	}
	return nil, nil
}

func differences(err *jsonschema.ValidationError) []string {
	printer := message.NewPrinter(language.English)
	seen := map[string]bool{}
	var list []string
	var walk func(*jsonschema.ValidationError)
	walk = func(e *jsonschema.ValidationError) {
		if len(e.Causes) > 0 {
			for _, cause := range e.Causes {
				walk(cause)
			}
			return
		}
		// Items of a list usually differ in the same way: one line for all of them.
		at := make([]string, len(e.InstanceLocation))
		for i, key := range e.InstanceLocation {
			if _, err := strconv.Atoi(key); err == nil {
				key = "*"
			}
			at[i] = key
		}
		line := e.ErrorKind.LocalizedString(printer)
		if len(at) > 0 {
			line = strings.Join(at, ".") + ": " + line
		}
		if !seen[line] {
			seen[line] = true
			list = append(list, line)
		}
	}
	walk(err)
	return list
}
