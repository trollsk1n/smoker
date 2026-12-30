package engine

import (
	"encoding/json"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"sync"

	"github.com/trollsk1n/smoker/internal/expr"
)

const mask = "***"

// personal finds emails and phones with the country code: the answers may have the ones of other people.
var personal = regexp.MustCompile(`[A-Za-z0-9._%+-]+@[A-Za-z0-9-]+(\.[A-Za-z0-9-]+)*\.[A-Za-z]{2,}|\+[0-9]{9,15}\b`)

// redactor removes secrets from everything that leaves the engine: values from the secrets file, saved values and
// JSON fields with secret names. Bodies also lose the emails and phones of anybody.
type redactor struct {
	mu     sync.Mutex
	names  []string
	values []string
}

// add remembers a value that must never be printed. Short values are skipped: they would mask half of the text.
func (r *redactor) add(v any) {
	switch v := v.(type) {
	case map[string]any:
		for _, item := range v {
			r.add(item)
		}
		return
	case []any:
		for _, item := range v {
			r.add(item)
		}
		return
	case nil, bool:
		return
	}
	text := expr.Text(v)
	if len(text) < 4 {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, form := range []string{text, url.QueryEscape(text), url.PathEscape(text)} {
		if !contains(r.values, form) {
			r.values = append(r.values, form)
		}
	}
	sort.Slice(r.values, func(i, j int) bool { return len(r.values[i]) > len(r.values[j]) })
}

func contains(list []string, s string) bool {
	for _, item := range list {
		if item == s {
			return true
		}
	}
	return false
}

func (r *redactor) secret(name string) bool {
	name = strings.ToLower(name)
	for _, part := range r.names {
		if strings.Contains(name, strings.ToLower(part)) {
			return true
		}
	}
	return false
}

func (r *redactor) text(s string) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, value := range r.values {
		s = strings.ReplaceAll(s, value, mask)
	}
	return s
}

// json hides the fields with secret names and then the known values.
func (r *redactor) json(v any) string {
	b, err := json.Marshal(r.fields(v, false))
	if err != nil {
		return ""
	}
	return r.text(string(b))
}

func (r *redactor) fields(v any, hide bool) any {
	switch v := v.(type) {
	case map[string]any:
		m := make(map[string]any, len(v))
		for k, item := range v {
			m[k] = r.fields(item, hide || r.secret(k))
		}
		return m
	case []any:
		list := make([]any, len(v))
		for i, item := range v {
			list[i] = r.fields(item, hide)
		}
		return list
	case nil, bool:
		return v
	}
	if hide {
		return mask
	}
	return v
}
