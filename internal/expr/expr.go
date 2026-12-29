// Package expr evaluates the $-expressions used in project files: variables ($token, $device.os),
// function calls ($base64(concat(login, ":", password))) and templates ("Bearer $token").
package expr

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// ErrUnset is returned when a variable has no value.
var ErrUnset = errors.New("variable is not set")

// Resolver returns the value of a top-level variable.
type Resolver interface {
	Lookup(name string) (any, error)
}

// Node is a parsed expression.
type Node interface{ eval(Resolver) (any, error) }

type literal struct{ value any }

type variable struct {
	name string
	path []string
}

type call struct {
	name string
	args []Node
}

type template struct{ parts []Node }

func (n literal) eval(Resolver) (any, error) { return n.value, nil }

func (n variable) eval(r Resolver) (any, error) {
	value, err := r.Lookup(n.name)
	if err != nil {
		return nil, fmt.Errorf("$%s: %w", n.name, err)
	}
	for i, key := range n.path {
		next, ok := child(value, key)
		if !ok {
			return nil, fmt.Errorf("$%s: %w", strings.Join(append([]string{n.name}, n.path[:i+1]...), "."), ErrUnset)
		}
		value = next
	}
	return value, nil
}

func (n call) eval(r Resolver) (any, error) {
	args := make([]any, len(n.args))
	for i, arg := range n.args {
		value, err := arg.eval(r)
		if err != nil {
			return nil, err
		}
		args[i] = value
	}
	value, err := functions[n.name].run(args)
	if err != nil {
		return nil, fmt.Errorf("$%s(): %w", n.name, err)
	}
	return value, nil
}

func (n template) eval(r Resolver) (any, error) {
	var b strings.Builder
	for _, part := range n.parts {
		value, err := part.eval(r)
		if err != nil {
			return nil, err
		}
		b.WriteString(Text(value))
	}
	return b.String(), nil
}

// Parse reads a string of a project file. A string that is one expression keeps the type of its value.
func Parse(s string) (Node, error) {
	p := &parser{src: s}
	var parts []Node
	var text strings.Builder
	flush := func() {
		if text.Len() > 0 {
			parts = append(parts, literal{text.String()})
			text.Reset()
		}
	}
	for p.pos < len(s) {
		c := s[p.pos]
		switch {
		case c != '$' || p.pos+1 == len(s):
			text.WriteByte(c)
			p.pos++
		case s[p.pos+1] == '$':
			text.WriteByte('$')
			p.pos += 2
		case s[p.pos+1] == '{':
			flush()
			p.pos += 2
			node, err := p.expression()
			if err != nil {
				return nil, err
			}
			if !p.accept('}') {
				return nil, p.fail("expected }")
			}
			parts = append(parts, node)
		case isNameStart(s[p.pos+1]):
			flush()
			p.pos++
			node, err := p.reference()
			if err != nil {
				return nil, err
			}
			parts = append(parts, node)
		default:
			text.WriteByte(c)
			p.pos++
		}
	}
	flush()
	switch len(parts) {
	case 0:
		return literal{""}, nil
	case 1:
		return parts[0], nil
	}
	return template{parts}, nil
}

// Eval parses and evaluates one string.
func Eval(s string, r Resolver) (any, error) {
	node, err := Parse(s)
	if err != nil {
		return nil, err
	}
	return node.eval(r)
}

// Names returns the variables the string refers to.
func Names(s string) ([]string, error) {
	node, err := Parse(s)
	if err != nil {
		return nil, err
	}
	var names []string
	var walk func(Node)
	walk = func(n Node) {
		switch n := n.(type) {
		case variable:
			names = append(names, n.name)
		case call:
			for _, arg := range n.args {
				walk(arg)
			}
		case template:
			for _, part := range n.parts {
				walk(part)
			}
		}
	}
	walk(node)
	return names, nil
}

type parser struct {
	src string
	pos int
}

func (p *parser) fail(message string) error {
	return fmt.Errorf("%q, position %d: %s", p.src, p.pos+1, message)
}

func (p *parser) spaces() {
	for p.pos < len(p.src) && p.src[p.pos] == ' ' {
		p.pos++
	}
}

func (p *parser) accept(c byte) bool {
	p.spaces()
	if p.pos < len(p.src) && p.src[p.pos] == c {
		p.pos++
		return true
	}
	return false
}

var number = regexp.MustCompile(`^-?\d+(\.\d+)?`)

// expression reads an argument: a number, a quoted string, true/false/null or a reference with or without $.
func (p *parser) expression() (Node, error) {
	p.spaces()
	if p.pos == len(p.src) {
		return nil, p.fail("unexpected end")
	}
	rest := p.src[p.pos:]
	if q := rest[0]; q == '"' || q == '\'' {
		end := strings.IndexByte(rest[1:], q)
		if end < 0 {
			return nil, p.fail("the string is not closed")
		}
		p.pos += end + 2
		return literal{rest[1 : end+1]}, nil
	}
	if m := number.FindString(rest); m != "" {
		p.pos += len(m)
		if i, err := strconv.Atoi(m); err == nil {
			return literal{i}, nil
		}
		f, err := strconv.ParseFloat(m, 64)
		return literal{f}, err
	}
	if rest[0] == '$' {
		p.pos++
	}
	if p.pos == len(p.src) || !isNameStart(p.src[p.pos]) {
		return nil, p.fail("expected a value")
	}
	return p.reference()
}

func (p *parser) reference() (Node, error) {
	name := p.name()
	if p.pos < len(p.src) && p.src[p.pos] == '(' {
		return p.call(name)
	}
	switch name {
	case "true":
		return literal{true}, nil
	case "false":
		return literal{false}, nil
	case "null":
		return literal{nil}, nil
	}
	v := variable{name: name}
	for p.pos+1 < len(p.src) && p.src[p.pos] == '.' && isNamePart(p.src[p.pos+1]) {
		p.pos++
		v.path = append(v.path, p.name())
	}
	return v, nil
}

func (p *parser) call(name string) (Node, error) {
	fn, ok := functions[name]
	if !ok {
		return nil, p.fail("unknown function " + name)
	}
	p.pos++
	c := call{name: name}
	if !p.accept(')') {
		for {
			arg, err := p.expression()
			if err != nil {
				return nil, err
			}
			c.args = append(c.args, arg)
			if p.accept(',') {
				continue
			}
			if p.accept(')') {
				break
			}
			return nil, p.fail("expected , or )")
		}
	}
	if len(c.args) < fn.min || (fn.max >= 0 && len(c.args) > fn.max) {
		return nil, p.fail(fmt.Sprintf("wrong number of arguments of %s: %d", name, len(c.args)))
	}
	return c, nil
}

func (p *parser) name() string {
	start := p.pos
	for p.pos < len(p.src) && isNamePart(p.src[p.pos]) {
		p.pos++
	}
	return p.src[start:p.pos]
}

func isNameStart(c byte) bool {
	return c == '_' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
}

func isNamePart(c byte) bool { return isNameStart(c) || c >= '0' && c <= '9' }

func child(value any, key string) (any, bool) {
	switch v := value.(type) {
	case map[string]any:
		next, ok := v[key]
		return next, ok
	case []any:
		i, err := strconv.Atoi(key)
		if err != nil || i < 0 || i >= len(v) {
			return nil, false
		}
		return v[i], true
	}
	return nil, false
}

// Path reads a value by a dotted path: data.items.0.id.
func Path(value any, path string) (any, bool) {
	for _, key := range strings.Split(path, ".") {
		next, ok := child(value, key)
		if !ok {
			return nil, false
		}
		value = next
	}
	return value, true
}
