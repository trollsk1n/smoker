package project

import (
	"os"
	"path/filepath"
	"testing"
)

func TestSecretsWithoutAFile(t *testing.T) {
	dir := t.TempDir()
	for name, text := range map[string]string{
		FileName:           "name: x\nenvironments: { test: { base_url: http://localhost, secrets: .env.test } }\nvars: { login: $secret.TEST_LOGIN }\n",
		"profiles/p.yaml":  "name: p\n",
		"scenarios/s.yaml": "name: s\nprofile: p\ncases: { c: { steps: [ { GET /a: 200, headers: { K: $secret.TEST_KEY, N: $secret.TEST_NONE } } ] } }\n",
	} {
		os.MkdirAll(filepath.Dir(filepath.Join(dir, name)), 0o755)
		os.WriteFile(filepath.Join(dir, name), []byte(text), 0o644)
	}
	t.Setenv("TEST_LOGIN", "robot")
	t.Setenv("TEST_KEY", "key-1")
	t.Setenv("TEST_OTHER", "not a secret of the project")
	p, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	values, err := p.Secrets(p.Environments["test"])
	if err != nil {
		t.Fatal(err)
	}
	if len(values) != 2 || values["TEST_LOGIN"] != "robot" || values["TEST_KEY"] != "key-1" {
		t.Errorf("got %v", values)
	}
	os.WriteFile(filepath.Join(dir, ".env.test"), []byte("TEST_LOGIN=file\nTEST_NONE=file\n"), 0o600)
	if values, err = p.Secrets(p.Environments["test"]); err != nil || values["TEST_LOGIN"] != "robot" || values["TEST_NONE"] != "file" {
		t.Errorf("with a file: %v %v", values, err)
	}
}
