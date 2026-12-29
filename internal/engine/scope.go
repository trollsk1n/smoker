package engine

import (
	"fmt"
	"maps"
	"strings"
	"sync"

	"github.com/trollsk1n/smoker/internal/expr"
	"github.com/trollsk1n/smoker/internal/project"
)

// scope holds the variables of one case. Definitions of the project are evaluated on the first use and keep
// their value until the end of the case, so $device.device_id is the same in every request.
type scope struct {
	profile *project.Profile // who sends the requests
	mu      sync.Mutex
	defs    map[string]any // definitions with expressions
	values  map[string]any // evaluated definitions, saved and set values
	fixed   map[string]any // values of the run: secret, repeat_for
	pending map[string]bool
}

func newScope(profile *project.Profile, defs, fixed map[string]any) *scope {
	return &scope{profile: profile, defs: defs, fixed: fixed, values: maps.Clone(fixed), pending: map[string]bool{}}
}

// fresh returns a scope of another client with the same data of the run: a second device of the same person.
func (s *scope) fresh() *scope { return newScope(s.profile, s.defs, s.fixed) }

// with returns a copy with extra values.
func (s *scope) with(values map[string]any) *scope {
	s.mu.Lock()
	defer s.mu.Unlock()
	c := newScope(s.profile, s.defs, s.fixed)
	maps.Copy(c.values, s.values)
	maps.Copy(c.values, values)
	return c
}

// eval evaluates an expression or a whole structure with expressions.
func (s *scope) eval(v any) (any, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.value(v)
}

func (s *scope) text(v string) (string, error) {
	value, err := s.eval(v)
	return expr.Text(value), err
}

// holds evaluates a condition; a variable without a value is false.
func (s *scope) holds(condition string) (bool, error) {
	if condition == "" {
		return true, nil
	}
	value, err := s.eval(condition)
	if isUnset(err) {
		return false, nil
	}
	return expr.Truthy(value), err
}

func (s *scope) set(values map[string]any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	maps.Copy(s.values, values)
}

func (s *scope) forget(names []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, name := range names {
		delete(s.values, name)
	}
}

// Lookup implements expr.Resolver; the lock is held by eval.
func (s *scope) Lookup(name string) (any, error) {
	if value, ok := s.values[name]; ok {
		return value, nil
	}
	def, ok := s.defs[name]
	if !ok {
		return nil, expr.ErrUnset
	}
	if s.pending[name] {
		return nil, fmt.Errorf("the variable refers to itself")
	}
	s.pending[name] = true
	defer delete(s.pending, name)
	value, err := s.value(def)
	if err != nil {
		return nil, err
	}
	s.values[name] = value
	return value, nil
}

func (s *scope) value(v any) (any, error) {
	switch v := v.(type) {
	case string:
		if !strings.Contains(v, "$") {
			return v, nil
		}
		return expr.Eval(v, s)
	case []any:
		list := make([]any, len(v))
		for i, item := range v {
			value, err := s.value(item)
			if err != nil {
				return nil, err
			}
			list[i] = value
		}
		return list, nil
	case map[string]any:
		if each, ok := v["$for"]; ok {
			return s.loop(each, v["$do"])
		}
		m := make(map[string]any, len(v))
		for k, item := range v {
			key, err := s.value(k)
			if err != nil {
				return nil, err
			}
			value, err := s.value(item)
			if err != nil {
				return nil, err
			}
			m[expr.Text(key)] = value
		}
		return m, nil
	}
	return v, nil
}

// loop builds a list: { $for: $range(0, 6), $do: { day: $item } }.
func (s *scope) loop(each, body any) (any, error) {
	source, err := s.value(each)
	if err != nil {
		return nil, err
	}
	items, ok := source.([]any)
	if !ok {
		return nil, fmt.Errorf("$for needs a list, got %s", expr.Text(source))
	}
	previous, had := s.values["item"]
	defer func() {
		delete(s.values, "item")
		if had {
			s.values["item"] = previous
		}
	}()
	list := make([]any, 0, len(items))
	for _, item := range items {
		s.values["item"] = item
		value, err := s.value(body)
		if err != nil {
			return nil, err
		}
		list = append(list, value)
	}
	return list, nil
}
