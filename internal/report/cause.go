package report

import (
	"fmt"
	"slices"

	"github.com/trollsk1n/smoker/internal/engine"
	"github.com/trollsk1n/smoker/internal/lang"
)

// Cause is one reason why cases did not pass: the same step with the same answer.
type Cause struct {
	Step  *engine.StepResult // of the first case, nil when no step has a problem
	Cases []*engine.CaseResult
}

// Causes groups the cases by what broke them, the most frequent reason first.
func Causes(cases []*engine.CaseResult) []*Cause {
	var list []*Cause
	index := map[string]*Cause{}
	for _, c := range cases {
		key, step := c.Reason, c.Cause()
		if step != nil {
			key = fmt.Sprint(step.Pos, " ", step.Status)
		}
		if index[key] == nil {
			index[key] = &Cause{Step: step}
			list = append(list, index[key])
		}
		index[key].Cases = append(index[key].Cases, c)
	}
	slices.SortStableFunc(list, func(a, b *Cause) int { return len(b.Cases) - len(a.Cases) })
	return list
}

// Request is what was asked, empty when the case has no broken step.
func (c *Cause) Request() string {
	if c.Step == nil {
		return ""
	}
	return c.Step.Name
}

// Problem is what went wrong, with the meaning of an unexpected status.
func (c *Cause) Problem(texts *lang.Texts) string {
	if c.Step == nil {
		return c.Cases[0].Reason
	}
	return Problem(c.Step, texts)
}

// Problem is the first problem of the step.
func Problem(s *engine.StepResult, texts *lang.Texts) string {
	if s.Status != 0 && !slices.Contains(s.Expected, s.Status) && len(s.Expected) > 0 {
		list := make([]string, len(s.Expected))
		for i, status := range s.Expected {
			list[i] = fmt.Sprint(status)
		}
		want := list[0]
		for _, status := range list[1:] {
			want += texts.T("or") + status
		}
		return texts.T("expected_status", "want", want, "got", texts.Status(s.Status))
	}
	return s.Problems[0]
}

// App is a client of the API with its cases.
type App struct {
	Name  string
	Cases []*engine.CaseResult
}

// Apps groups the cases by the application, in the order of the run.
func Apps(cases []*engine.CaseResult) []*App {
	var list []*App
	for _, c := range cases {
		i := slices.IndexFunc(list, func(a *App) bool { return a.Name == c.App })
		if i < 0 {
			i, list = len(list), append(list, &App{Name: c.App})
		}
		list[i].Cases = append(list[i].Cases, c)
	}
	return list
}
