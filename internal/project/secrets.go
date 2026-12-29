package project

import (
	"bufio"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// secretName finds $secret.NAME in the files of the project.
var secretName = regexp.MustCompile(`\bsecret\.([A-Za-z0-9_]+)`)

// Secrets reads the NAME=value file of the environment. A variable of the process with the same name wins. The file
// may be absent: a server passes the values the scenarios use as variables.
func (p *Project) Secrets(env *Environment) (map[string]any, error) {
	values := map[string]any{}
	if env.Secrets == "" {
		return values, nil
	}
	path := env.Secrets
	if !filepath.IsAbs(path) {
		path = filepath.Join(p.Dir, path)
	}
	file, err := os.Open(path)
	if errors.Is(err, fs.ErrNotExist) {
		return values, p.secretsOfProcess(values)
	}
	if err != nil {
		return nil, fmt.Errorf("secrets of %s: %w", env.Name, err)
	}
	defer file.Close()
	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		name, value, ok := strings.Cut(line, "=")
		if !ok {
			return nil, fmt.Errorf("%s: expected NAME=value", env.Secrets)
		}
		name, value = strings.TrimSpace(name), strings.TrimSpace(value)
		if len(value) > 1 && (value[0] == '"' || value[0] == '\'') && value[len(value)-1] == value[0] {
			value = value[1 : len(value)-1]
		}
		if fromProcess, ok := os.LookupEnv(name); ok {
			value = fromProcess
		}
		values[name] = value
	}
	return values, scanner.Err()
}

// secretsOfProcess takes the variables of the process with the names the project files mention. The other variables
// are not secrets of the project and stay unknown to it.
func (p *Project) secretsOfProcess(values map[string]any) error {
	l := &loader{dir: p.Dir}
	for _, name := range append([]string{FileName}, append(l.files("profiles"), l.files("scenarios")...)...) {
		data, err := os.ReadFile(filepath.Join(p.Dir, name))
		if err != nil {
			return err
		}
		for _, match := range secretName.FindAllSubmatch(data, -1) {
			if value, ok := os.LookupEnv(string(match[1])); ok {
				values[string(match[1])] = value
			}
		}
	}
	return errors.Join(l.errs...)
}
