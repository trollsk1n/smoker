package engine

import "testing"

func TestPersonalData(t *testing.T) {
	for text, want := range map[string]string{
		`{"email":"friend@mail.example","phone":"+998901234567"}`: `{"email":"***","phone":"***"}`,
		`{"id":1767089340,"weight":"+5","date":"2026-12-30"}`:     `{"id":1767089340,"weight":"+5","date":"2026-12-30"}`,
	} {
		if got := personal.ReplaceAllString(text, mask); got != want {
			t.Errorf("got %s, want %s", got, want)
		}
	}
}
