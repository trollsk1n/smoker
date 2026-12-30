// Package lang has the texts of the reports and the messages in several languages.
//
// A language is one YAML file: key -> text. English and Russian are built in; a project adds its own language, or
// changes some texts of a built-in one, with the file lang/<code>.yaml next to smoker.yaml.
package lang

import (
	"bytes"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"
)

// Default is the language of a project that does not choose one, and of the texts a translation does not have.
const Default = "en"

// Folder of the project with its own languages.
const Folder = "lang"

//go:embed *.yaml
var builtin embed.FS

var (
	code   = regexp.MustCompile(`^[a-z]{2,3}(-[A-Za-z0-9]{2,8})?$`)
	braces = regexp.MustCompile(`\{[a-z]+\}`)
	base   = must(builtinTexts(Default))
)

// Texts are the texts of one language. The nil value speaks English.
type Texts struct {
	Code    string
	Missing []string // keys without a translation, they are shown in English
	texts   map[string]string
}

// Load reads the language for the project in dir. All the mistakes of its file are returned together.
func Load(dir, name string) (*Texts, error) {
	if name == "" {
		name = Default
	}
	if !code.MatchString(name) {
		return nil, fmt.Errorf("language %q: a code like en, ru or pt-BR is expected", name)
	}
	t := &Texts{Code: name, texts: map[string]string{}}
	known, err := builtinTexts(name)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	maps.Copy(t.texts, known)

	file := path.Join(Folder, name+".yaml")
	data, err := os.ReadFile(filepath.Join(dir, Folder, name+".yaml"))
	switch {
	case errors.Is(err, fs.ErrNotExist) && known == nil:
		return nil, fmt.Errorf("no language %q: built in are %s, another one needs the file %s", name, strings.Join(Builtin(), ", "), file)
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		return nil, err
	default:
		own, err := parse(data)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", file, err)
		}
		var mistakes []error
		for _, key := range slices.Sorted(maps.Keys(own)) {
			if _, ok := base[key]; !ok {
				mistakes = append(mistakes, fmt.Errorf("%s: unknown text %q", file, key))
				continue
			}
			for _, word := range braces.FindAllString(own[key], -1) {
				if !strings.Contains(base[key], word) {
					mistakes = append(mistakes, fmt.Errorf("%s: %s: nothing is known about %s", file, key, word))
				}
			}
		}
		if err := errors.Join(mistakes...); err != nil {
			return nil, err
		}
		maps.Copy(t.texts, own)
	}
	for _, key := range slices.Sorted(maps.Keys(base)) {
		if t.texts[key] == "" {
			t.Missing = append(t.Missing, key)
		}
	}
	return t, nil
}

// Builtin lists the languages that need no file.
func Builtin() []string {
	files, _ := builtin.ReadDir(".")
	var list []string
	for _, file := range files {
		list = append(list, strings.TrimSuffix(file.Name(), ".yaml"))
	}
	return list
}

func builtinTexts(name string) (map[string]string, error) {
	data, err := builtin.ReadFile(name + ".yaml")
	if err != nil {
		return nil, err
	}
	return parse(data)
}

func parse(data []byte) (map[string]string, error) {
	var texts map[string]string
	err := yaml.NewDecoder(bytes.NewReader(data)).Decode(&texts)
	return texts, err
}

func must(texts map[string]string, err error) map[string]string {
	if err != nil {
		panic(err)
	}
	return texts
}

// T returns the text of the key. The pairs fill the words in braces: T("more", "count", 3).
func (t *Texts) T(key string, pairs ...any) string {
	text := ""
	if t != nil {
		text = t.texts[key]
	}
	if text == "" {
		text = base[key]
	}
	if text == "" {
		return key
	}
	list := make([]string, len(pairs))
	for i, item := range pairs {
		if list[i] = fmt.Sprint(item); i%2 == 0 {
			list[i] = "{" + list[i] + "}"
		}
	}
	return strings.NewReplacer(list...).Replace(text)
}

// Lang is the code for the lang attribute of a page.
func (t *Texts) Lang() string {
	if t == nil {
		return Default
	}
	return t.Code
}

// Status is the number of an HTTP status with its meaning when it is known: 429 (too many requests).
func (t *Texts) Status(status int) string {
	key := fmt.Sprintf("status_%d", status)
	if base[key] == "" {
		return fmt.Sprint(status)
	}
	return fmt.Sprintf("%d (%s)", status, t.T(key))
}

// Duration writes the time for a person: 13 min 15 s.
func (t *Texts) Duration(d time.Duration) string {
	if d < time.Second {
		return t.T("milliseconds", "n", d.Milliseconds())
	}
	d = d.Round(time.Second)
	var parts []string
	for _, unit := range []struct {
		key  string
		size time.Duration
	}{{"hours", time.Hour}, {"minutes", time.Minute}, {"seconds", time.Second}} {
		if n := d / unit.size; n > 0 {
			parts = append(parts, t.T(unit.key, "n", int(n)))
			d %= unit.size
		}
	}
	return strings.Join(parts, " ")
}
