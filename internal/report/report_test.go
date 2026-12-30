package report

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/trollsk1n/smoker/internal/engine"
	"github.com/trollsk1n/smoker/internal/lang"
)

func sample() *engine.Report {
	step := &engine.StepResult{
		Phase: "steps", Pos: "scenarios/a.yaml:9", Name: "POST /cart", Expected: []int{200, 201}, Status: 500, Duration: 40 * time.Millisecond,
		Problems: []string{"expected 200 or 201, got 500"}, Request: `{"count":2}`, Response: `{"text":"<script>alert(1)</script>"}`, TraceID: "trace-1",
	}
	return &engine.Report{
		Project: "Shop", Environment: "dev", Started: time.Date(2026, 12, 30, 9, 9, 0, 0, time.UTC), Duration: 90 * time.Second,
		Cases: []*engine.CaseResult{
			{ID: "ios/01/a[email]", App: "iPhone", Scenario: "Cart", Title: "Adds a thing", Status: engine.Failed, Steps: []*engine.StepResult{step}},
			{ID: "ios/01/b", App: "iPhone", Scenario: "Cart", Title: "Looks", Status: engine.Passed, Steps: []*engine.StepResult{
				{Name: "GET /cart", Status: 200, Slow: true, Warnings: []string{"slow: 5s, the limit is 3s"}},
				{Name: "GET /cart", Status: 200, Slow: true, Warnings: []string{"slow: 4s, the limit is 3s"}},
			}},
			{ID: "android/01/c", App: "Android", Scenario: "Cart", Title: "Pays", Status: engine.Skipped, Reason: "manual"},
		},
	}
}

func TestHTML(t *testing.T) {
	ru, err := lang.Load(t.TempDir(), "ru")
	if err != nil {
		t.Fatal(err)
	}
	for texts, want := range map[*lang.Texts][]string{
		nil: {`<html lang="en">`, "What broke", "expected 200 or 201, got 500 (server error)", "slow answer", "×2", "30.12.2026 14:09"},
		ru:  {`<html lang="ru">`, "Что сломалось", "ждали 200 или 201, пришло 500 (ошибка сервера)", "Adds a thing (email)", "&#34;count&#34;: 2", "trace-1", "scenarios/a.yaml:9"},
	} {
		var b bytes.Buffer
		if err := HTML(&b, sample(), texts, time.FixedZone("+05", 5*3600)); err != nil {
			t.Fatal(err)
		}
		for _, part := range want {
			if !strings.Contains(b.String(), part) {
				t.Errorf("no %q", part)
			}
		}
		if strings.Contains(b.String(), "<script>") {
			t.Error("the answer of the server runs in the page")
		}
	}
	good := sample()
	good.Cases = good.Cases[1:]
	var b bytes.Buffer
	if err := HTML(&b, good, nil, nil); err != nil || !strings.Contains(b.String(), "All the checks passed.") {
		t.Error(err)
	}
}

func TestFileName(t *testing.T) {
	if name := FileName(sample(), nil); name != "shop-dev-2026-12-30-0909.html" {
		t.Error(name)
	}
}
