package expr

import (
	"cmp"
	"crypto/hmac"
	"crypto/md5"
	"crypto/rand"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math/big"
	"strconv"
	"strings"
	"time"
)

type function struct {
	min, max int // max -1: any number
	run      func([]any) (any, error)
}

// Now is the clock of the time functions; tests replace it.
var Now = time.Now

const day = 86400

// functions is the whole library a project can use without writing code.
var functions map[string]function

func init() {
	functions = map[string]function{
		"uuid":        {0, 0, func([]any) (any, error) { return uuid() }},
		"random_hex":  {1, 1, func(a []any) (any, error) { return random(a[0], "0123456789abcdef") }},
		"digits":      {1, 1, func(a []any) (any, error) { return random(a[0], "0123456789") }},
		"now":         {0, 1, func(a []any) (any, error) { return shifted(a, func(t int) int { return t }) }},
		"now_ms":      {0, 0, func([]any) (any, error) { return int(Now().UnixMilli()), nil }},
		"iso_now":     {0, 0, func([]any) (any, error) { return Now().UTC().Format(time.RFC3339), nil }},
		"day_start":   {0, 1, func(a []any) (any, error) { return dayStart(a, 0) }},
		"day_end":     {0, 1, func(a []any) (any, error) { return dayStart(a, day-1) }},
		"week_start":  {0, 1, weekStart},
		"date":        {0, 2, date},
		"range":       {2, 2, span},
		"md5":         {1, 1, text(func(s string) string { h := md5.Sum([]byte(s)); return hex.EncodeToString(h[:]) })},
		"sha1":        {1, 1, text(func(s string) string { h := sha1.Sum([]byte(s)); return hex.EncodeToString(h[:]) })},
		"sha256":      {1, 1, text(func(s string) string { h := sha256.Sum256([]byte(s)); return hex.EncodeToString(h[:]) })},
		"hmac_sha256": {2, 2, func(a []any) (any, error) { return sign(Text(a[0]), Text(a[1])), nil }},
		"base64":      {1, 1, text(func(s string) string { return base64.StdEncoding.EncodeToString([]byte(s)) })},
		"lower":       {1, 1, text(strings.ToLower)},
		"upper":       {1, 1, text(strings.ToUpper)},
		"string":      {1, 1, text(func(s string) string { return s })},
		"int":         {1, 1, func(a []any) (any, error) { return Int(a[0]) }},
		"add": {2, 2, func(a []any) (any, error) {
			return arithmetic(a, func(x, y int) int { return x + y }, (*big.Float).Add)
		}},
		"mul": {2, 2, func(a []any) (any, error) {
			return arithmetic(a, func(x, y int) int { return x * y }, (*big.Float).Mul)
		}},
		"not": {1, 1, func(a []any) (any, error) { return !Truthy(a[0]), nil }},
		"eq":  {2, 2, func(a []any) (any, error) { return Equal(a[0], a[1]), nil }},
		"lt": {2, 2, func(a []any) (any, error) {
			x, err := Int(a[0])
			if err != nil {
				return nil, err
			}
			y, err := Int(a[1])
			return x < y, err
		}},
		"if": {3, 3, func(a []any) (any, error) {
			if yes, ok := a[0].(bool); !ok {
				return nil, fmt.Errorf("the condition must be true or false, got %v", a[0])
			} else if yes {
				return a[1], nil
			}
			return a[2], nil
		}},
		"concat": {1, -1, func(a []any) (any, error) {
			var b strings.Builder
			for _, v := range a {
				b.WriteString(Text(v))
			}
			return b.String(), nil
		}},
	}
}

func text(f func(string) string) func([]any) (any, error) {
	return func(a []any) (any, error) { return f(Text(a[0])), nil }
}

func sign(key, message string) string {
	h := hmac.New(sha256.New, []byte(key))
	h.Write([]byte(message))
	return hex.EncodeToString(h.Sum(nil))
}

func arithmetic(a []any, whole func(x, y int) int, decimal func(z, x, y *big.Float) *big.Float) (any, error) {
	p, okP := Number(a[0])
	q, okQ := Number(a[1])
	if !okP || !okQ || p.IsInt() && q.IsInt() {
		x, errX := Int(a[0])
		y, errY := Int(a[1])
		return whole(x, y), cmp.Or(errX, errY)
	}
	// 15 digits: the result is as exact as the numbers people write, 1.1 * 3 is 3.3.
	result, _ := strconv.ParseFloat(decimal(new(big.Float), p, q).Text('g', 15), 64)
	return result, nil
}

// shifted returns the current unix time; the optional argument moves it by seconds.
func shifted(a []any, f func(int) int) (any, error) {
	offset := 0
	if len(a) > 0 {
		var err error
		if offset, err = Int(a[0]); err != nil {
			return nil, err
		}
	}
	return f(int(Now().Unix()) + offset), nil
}

// dayStart returns the unix time of the start of the current day plus add seconds. The argument is the
// offset of the time zone in seconds.
func dayStart(a []any, add int) (any, error) {
	offset := 0
	if len(a) > 0 {
		var err error
		if offset, err = Int(a[0]); err != nil {
			return nil, err
		}
	}
	local := int(Now().Unix()) + offset
	return local - local%day - offset + add, nil
}

// weekStart is the midnight of Monday in the zone with the given offset in seconds.
func weekStart(a []any) (any, error) {
	start, err := dayStart(a, 0)
	if err != nil {
		return nil, err
	}
	offset := 0
	if len(a) > 0 {
		offset, _ = Int(a[0]) // dayStart has checked it
	}
	days := (start.(int) + offset) / day
	return start.(int) - (days+3)%7*day, nil // 01.01.1970 was a Thursday
}

// date formats a unix time (now by default) as 2006-01-02 in the zone with the given offset in seconds.
func date(a []any) (any, error) {
	unix, offset := int(Now().Unix()), 0
	var err error
	if len(a) > 0 {
		if unix, err = Int(a[0]); err != nil {
			return nil, err
		}
	}
	if len(a) > 1 {
		if offset, err = Int(a[1]); err != nil {
			return nil, err
		}
	}
	return time.Unix(int64(unix+offset), 0).UTC().Format(time.DateOnly), nil
}

func span(a []any) (any, error) {
	from, err := Int(a[0])
	if err != nil {
		return nil, err
	}
	to, err := Int(a[1])
	if err != nil {
		return nil, err
	}
	if to-from > 10000 {
		return nil, fmt.Errorf("%d items are too many", to-from)
	}
	list := []any{}
	for i := from; i <= to; i++ {
		list = append(list, i)
	}
	return list, nil
}

func uuid() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[:4], b[4:6], b[6:8], b[8:10], b[10:]), nil
}

func random(length any, alphabet string) (any, error) {
	n, err := Int(length)
	if err != nil {
		return nil, err
	}
	if n < 0 || n > 10000 {
		return nil, fmt.Errorf("wrong length %d", n)
	}
	b := make([]byte, n)
	for i := range b {
		k, err := rand.Int(rand.Reader, big.NewInt(int64(len(alphabet))))
		if err != nil {
			return nil, err
		}
		b[i] = alphabet[k.Int64()]
	}
	return string(b), nil
}

// Text writes a value the way it appears inside a string.
func Text(v any) string {
	switch v := v.(type) {
	case nil:
		return ""
	case string:
		return v
	case map[string]any, []any:
		b, _ := json.Marshal(v)
		return string(b)
	}
	return fmt.Sprint(v)
}

// Int converts a number or a string with a number.
func Int(v any) (int, error) {
	if f, ok := v.(float64); ok {
		return int(f), nil
	}
	i, err := strconv.Atoi(strings.TrimSpace(Text(v)))
	if err != nil {
		return 0, fmt.Errorf("%q is not an integer", Text(v))
	}
	return i, nil
}

// Truthy tells whether a condition holds.
func Truthy(v any) bool {
	switch v := v.(type) {
	case nil:
		return false
	case bool:
		return v
	case string:
		return v != ""
	case []any:
		return len(v) > 0
	case map[string]any:
		return len(v) > 0
	}
	n, ok := Number(v)
	return !ok || n.Sign() != 0
}

// Number returns the value as a number; strings are not numbers.
func Number(v any) (*big.Float, bool) {
	switch v.(type) {
	case int, int64, uint64, float64, json.Number:
		f, ok := new(big.Float).SetPrec(128).SetString(fmt.Sprint(v))
		return f, ok
	}
	return nil, false
}

// Equal compares two decoded JSON or YAML values; 1 and 1.0 are the same number.
func Equal(a, b any) bool {
	if x, ok := Number(a); ok {
		y, ok := Number(b)
		return ok && x.Cmp(y) == 0
	}
	switch a := a.(type) {
	case map[string]any:
		m, ok := b.(map[string]any)
		if !ok || len(a) != len(m) {
			return false
		}
		for k, v := range a {
			w, ok := m[k]
			if !ok || !Equal(v, w) {
				return false
			}
		}
		return true
	case []any:
		l, ok := b.([]any)
		if !ok || len(a) != len(l) {
			return false
		}
		for i := range a {
			if !Equal(a[i], l[i]) {
				return false
			}
		}
		return true
	}
	switch b.(type) {
	case map[string]any, []any:
		return false
	}
	return a == b
}
