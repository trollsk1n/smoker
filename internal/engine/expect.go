package engine

import (
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/trollsk1n/smoker/internal/expr"
	"github.com/trollsk1n/smoker/internal/lang"
)

// operators of a check: { data.items: { min_length: 1 } }.
var operators = []string{"exists", "type", "min", "max", "matches", "contains", "one_of", "not", "length", "min_length"}

// check compares the answer with the expect block and returns the differences.
func check(texts *lang.Texts, body any, expected map[string]any) []string {
	paths := make([]string, 0, len(expected))
	for path := range expected {
		paths = append(paths, path)
	}
	sort.Strings(paths)
	var failed []string
	for _, path := range paths {
		actual, found := expr.Path(body, path)
		if problem := compare(texts, path, actual, found, expected[path]); problem != "" {
			failed = append(failed, problem)
		}
	}
	return failed
}

func compare(texts *lang.Texts, field string, actual any, found bool, want any) string {
	rules, ok := want.(map[string]any)
	if !ok || len(rules) == 0 || !isRules(rules) {
		switch {
		case !found:
			return texts.T("field_missing_expected", "field", field, "want", short(want))
		case !expr.Equal(actual, want):
			return texts.T("expected_value", "field", field, "want", short(want), "got", short(actual))
		}
		return ""
	}
	if want, ok := rules["exists"]; ok {
		if expr.Truthy(want) != found {
			return texts.T(map[bool]string{true: "field_not_absent", false: "field_missing"}[found], "field", field)
		}
		if !found {
			return ""
		}
	}
	if !found {
		return texts.T("field_missing", "field", field)
	}
	for _, name := range operators {
		arg, ok := rules[name]
		if ok && !satisfies(name, actual, arg) {
			return texts.T("expected_rule", "field", field, "rule", name, "want", short(arg), "got", short(actual))
		}
	}
	return ""
}

func isRules(m map[string]any) bool {
	for key := range m {
		if !slices.Contains(operators, key) {
			return false
		}
	}
	return true
}

func satisfies(name string, actual, arg any) bool {
	switch name {
	case "type":
		return typeOf(actual) == arg || arg == "integer" && typeOf(actual) == "number" && !strings.Contains(expr.Text(actual), ".")
	case "min", "max":
		a, ok1 := expr.Number(actual)
		b, ok2 := expr.Number(arg)
		if !ok1 || !ok2 {
			return false
		}
		return name == "min" && a.Cmp(b) >= 0 || name == "max" && a.Cmp(b) <= 0
	case "matches":
		re, err := regexp.Compile(expr.Text(arg))
		return err == nil && re.MatchString(expr.Text(actual))
	case "contains":
		if list, ok := actual.([]any); ok {
			return slices.ContainsFunc(list, func(item any) bool { return expr.Equal(item, arg) || partly(item, arg) })
		}
		s, ok := actual.(string)
		return ok && strings.Contains(s, expr.Text(arg))
	case "one_of":
		list, _ := arg.([]any)
		return slices.ContainsFunc(list, func(item any) bool { return expr.Equal(actual, item) })
	case "not":
		return !expr.Equal(actual, arg)
	case "length", "min_length":
		want, err := expr.Int(arg)
		size := sizeOf(actual)
		return err == nil && size >= 0 && (size == want || name == "min_length" && size > want)
	}
	return true
}

// partly reports whether the item has the fields of want; its other fields do not matter.
func partly(item, want any) bool {
	object, ok1 := item.(map[string]any)
	fields, ok2 := want.(map[string]any)
	return ok1 && ok2 && len(check(nil, object, fields)) == 0
}

func sizeOf(v any) int {
	switch v := v.(type) {
	case []any:
		return len(v)
	case map[string]any:
		return len(v)
	case string:
		return utf8.RuneCountInString(v)
	}
	return -1
}

func typeOf(v any) string {
	switch v.(type) {
	case nil:
		return "null"
	case bool:
		return "boolean"
	case string:
		return "string"
	case []any:
		return "array"
	case map[string]any:
		return "object"
	}
	return "number"
}

func short(v any) string {
	text := expr.Text(v)
	if _, ok := v.(string); ok {
		text = fmt.Sprintf("%q", text)
	} else if v == nil {
		text = "null"
	}
	if r := []rune(text); len(r) > 200 {
		return string(r[:200]) + "…"
	}
	return text
}
