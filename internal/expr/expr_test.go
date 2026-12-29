package expr

import (
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"
)

type vars map[string]any

func (v vars) Lookup(name string) (any, error) {
	if value, ok := v[name]; ok {
		return value, nil
	}
	return nil, ErrUnset
}

func TestEval(t *testing.T) {
	Now = func() time.Time { return time.Date(2026, 12, 28, 20, 30, 0, 0, time.UTC) }
	defer func() { Now = time.Now }()
	scope := vars{"token": "abc", "n": 5, "list": []any{map[string]any{"id": 7}}, "device": map[string]any{"os": 2}}
	for in, want := range map[string]any{
		"plain":                       "plain",
		"":                            "",
		"$n":                          5, // the type is kept
		"n=$n":                        "n=5",
		"Bearer $token.":              "Bearer abc.",
		"$device.os":                  2,
		"$list.0.id":                  7,
		"/user/${n}/x":                "/user/5/x",
		"$$5 and 5$":                  "$5 and 5$",
		"a $ b":                       "a $ b",
		`$concat(token, ":", $n)`:     "abc:5",
		`$md5("a")`:                   "0cc175b9c0f1b6a831c399e269772661",
		"$base64(concat(token, 'z'))": "YWJjeg==",
		`$hmac_sha256("key", "a")`:    "780c3db4ce3de5b9e55816fba98f590631d96c075271b26976238d5f4444219b",
		"$mul(1.1, 3)":                3.3,
		"$add(n, 0.5)":                5.5,
		"$add(n, -7)":                 -2,
		"$range(0, 2)":                []any{0, 1, 2},
		"$day_end()":                  1798502399,
		"$day_start(18000)":           1798484400, // 29.12 in Tashkent
		"$week_start()":               1798416000, // Monday 28.12
		"$week_start(18000)":          1798398000,
		"$date(now(), 18000)":         "2026-12-29",
		"$eq(n, 5)":                   true,
		"$if(lt(n, 6), 10, 0)":        10,
		"$if(lt(n, 5), 10, 0)":        0,
		"$not(true)":                  false,
		"$sha1(token)":                "a9993e364706816aba3e25717850c26c9cd0d89d",
		`$concat("скобка ) и запятая")`: "скобка ) и запятая",
	} {
		got, err := Eval(in, scope)
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("%s = %#v, %v; want %#v", in, got, err, want)
		}
	}
}

func TestErrors(t *testing.T) {
	for in, want := range map[string]string{
		"$missing":       "$missing: variable is not set",
		"$device.os.x":   "$device.os.x: variable is not set",
		"$nothing()":     "unknown function",
		"$md5()":         "wrong number of arguments",
		"$md5(1":         "expected , or )",
		"${n":            "expected }",
		"$int(\"abc\")":  "not an integer",
		"$concat(\"abc)": "not closed",
	} {
		_, err := Eval(in, vars{"n": 1, "device": map[string]any{"os": 2}})
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v; want %q", in, err, want)
		}
	}
	if _, err := Eval("$missing", vars{}); !errors.Is(err, ErrUnset) {
		t.Error("an unset variable must be recognizable")
	}
}

func TestEqualNumbers(t *testing.T) {
	if !Equal(json.Number("1.0"), 1) || Equal(json.Number("1"), "1") || Equal(nil, false) {
		t.Error("numbers are compared by value, types are not mixed")
	}
	if !Equal([]any{map[string]any{"a": json.Number("9007199254740993")}}, []any{map[string]any{"a": 9007199254740993}}) {
		t.Error("large numbers must keep their digits")
	}
}
