package engine

import "time"

// Status of a case.
type Status string

const (
	Passed  Status = "passed"
	Failed  Status = "failed"
	Blocked Status = "blocked" // the preparation failed, the scenario itself was not checked
	Skipped Status = "skipped"
)

// Report is the result of one run. It has no secrets: every text goes through the redactor.
type Report struct {
	Project     string        `json:"project"`
	Environment string        `json:"environment"`
	Started     time.Time     `json:"started"`
	Duration    time.Duration `json:"duration_ns"`
	Waited      time.Duration `json:"waited_ns,omitempty"` // for limits.rate
	Cases       []*CaseResult `json:"cases"`
}

// CaseResult is the result of one case with one set of values.
type CaseResult struct {
	ID            string        `json:"id"`
	Scenario      string        `json:"scenario"`
	Title         string        `json:"title"`
	Profile       string        `json:"profile"`
	App           string        `json:"app"` // the profile for people: iPhone
	Pos           string        `json:"pos"`
	Status        Status        `json:"status"`
	Reason        string        `json:"reason,omitempty"`
	Started       time.Time     `json:"started"`
	Duration      time.Duration `json:"duration_ns"`
	Steps         []*StepResult `json:"steps"`
	KnownProblems []string      `json:"known_problems,omitempty"`
}

// StepResult is one request, or a step that could not run.
type StepResult struct {
	Phase    string        `json:"phase"` // "given <name>", "steps" or "cleanup"
	Pos      string        `json:"pos"`
	Name     string        `json:"name"` // GET /user
	Expected []int         `json:"expected,omitempty"`
	Status   int           `json:"status,omitempty"`
	Attempts int           `json:"attempts,omitempty"`
	Started  time.Time     `json:"started"`
	Duration time.Duration `json:"duration_ns"`
	Waited   time.Duration `json:"waited_ns,omitempty"` // before the request, not a part of its duration
	Problems []string      `json:"problems,omitempty"`
	Warnings []string      `json:"warnings,omitempty"`
	Slow     bool          `json:"slow,omitempty"`     // one of the warnings is about the time
	Request  string        `json:"request,omitempty"`  // body, only when the step failed
	Response string        `json:"response,omitempty"` // body, only when the step failed
	TraceID  string        `json:"trace_id,omitempty"`
}

// Count returns the number of cases with the status.
func (r *Report) Count(status Status) int {
	n := 0
	for _, c := range r.Cases {
		if c.Status == status {
			n++
		}
	}
	return n
}

// OK tells whether nothing failed.
func (r *Report) OK() bool { return r.Count(Failed)+r.Count(Blocked) == 0 }

// Broken lists the cases that did not pass.
func (r *Report) Broken() []*CaseResult {
	var list []*CaseResult
	for _, c := range r.Cases {
		if c.Status == Failed || c.Status == Blocked {
			list = append(list, c)
		}
	}
	return list
}

// Cause is the step that broke the case, nil when there is none.
func (c *CaseResult) Cause() *StepResult {
	for _, s := range c.Steps {
		if len(s.Problems) > 0 {
			return s
		}
	}
	return nil
}
