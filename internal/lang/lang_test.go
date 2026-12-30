package lang

import (
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// A built-in translation has every text and every word in braces of the English one.
func TestBuiltinLanguagesAreComplete(t *testing.T) {
	for _, name := range Builtin() {
		texts, err := builtinTexts(name)
		if err != nil {
			t.Fatal(name, err)
		}
		if a, b := slices.Sorted(maps.Keys(base)), slices.Sorted(maps.Keys(texts)); !slices.Equal(a, b) {
			t.Errorf("%s: the keys are different", name)
		}
		for key, text := range base {
			want, got := braces.FindAllString(text, -1), braces.FindAllString(texts[key], -1)
			slices.Sort(want)
			slices.Sort(got)
			if !slices.Equal(want, got) {
				t.Errorf("%s: %s: %v, expected %v", name, key, got, want)
			}
		}
	}
}

func TestOwnLanguage(t *testing.T) {
	dir := t.TempDir()
	write := func(name, text string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Join(dir, Folder), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, Folder, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := Load(dir, "uz"); err == nil || !strings.Contains(err.Error(), "lang/uz.yaml") {
		t.Error(err)
	}
	write("uz.yaml", "more: \"… yana {count}\"\n")
	uz, err := Load(dir, "uz")
	if err != nil {
		t.Fatal(err)
	}
	if got := uz.T("more", "count", 3); got != "… yana 3" {
		t.Error(got)
	}
	if got := uz.T("works_again", "count", 2); got != "Works again: 2" || len(uz.Missing) != len(base)-1 {
		t.Error(got, len(uz.Missing))
	}
	write("ru.yaml", "passed: \"успешно\"\n")
	ru, err := Load(dir, "ru")
	if err != nil || ru.T("passed") != "успешно" || ru.T("failed") != "сломано" || len(ru.Missing) > 0 {
		t.Error(err, ru)
	}
	write("uz.yaml", "mor: x\nmore: \"{number}\"\n")
	if _, err := Load(dir, "uz"); err == nil || !strings.Contains(err.Error(), `"mor"`) || !strings.Contains(err.Error(), "{number}") {
		t.Error(err)
	}
	for _, name := range []string{"../ru", "RU", "russian"} {
		if _, err := Load(dir, name); err == nil {
			t.Error(name)
		}
	}
}

func TestTexts(t *testing.T) {
	var en *Texts
	ru, err := Load(t.TempDir(), "ru")
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range [][2]string{
		{en.Duration(13*time.Minute + 15*time.Second), "13 min 15 s"},
		{ru.Duration(time.Hour + 3*time.Second), "1 ч 3 с"},
		{ru.Duration(120 * time.Millisecond), "120 мс"},
		{ru.Status(429), "429 (слишком много запросов)"},
		{en.Status(418), "418"},
		{en.T("expected_status", "want", "{got}", "got", 5), "expected {got}, got 5"},
	} {
		if c[0] != c[1] {
			t.Errorf("%q, expected %q", c[0], c[1])
		}
	}
}
