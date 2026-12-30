// Package project reads the files of a connected project: smoker.yaml, profiles and scenarios.
package project

import (
	"fmt"
	"time"

	"go.yaml.in/yaml/v3"
)

// Project is everything smoker knows about a connected API.
type Project struct {
	Dir          string
	Name         string
	Language     string         // of the reports and messages
	Timezone     *time.Location // of the times in them
	OpenAPI      OpenAPI
	Environments map[string]*Environment
	Limits       Limits
	Retry        Retry
	Redact       []string
	Vars         map[string]any
	Groups       map[string][]*Step
	Given        map[string]*Recipe
	Profiles     map[string]*Profile
	Scenarios    []*Scenario
}

// OpenAPI points at the documentation the responses are compared with.
type OpenAPI struct {
	File       string            `yaml:"file"`
	Refs       map[string]string `yaml:"refs"`       // absolute $ref prefix -> folder, when the document is split for a web server
	Components []string          `yaml:"components"` // files whose components every other file uses as its own
	Strict     bool              `yaml:"strict"`     // a mismatch fails the step instead of a warning
}

// Environment is one installation of the API.
type Environment struct {
	Name      string         `yaml:"-"`
	BaseURL   string         `yaml:"base_url"`
	Secrets   string         `yaml:"secrets"`   // file NAME=value next to smoker.yaml
	Protected bool           `yaml:"protected"` // needs --allow-protected
	Vars      map[string]any `yaml:"vars"`
}

// Duration is written as seconds (1.5) or with a unit (300ms).
type Duration time.Duration

// UnmarshalYAML reads the duration.
func (d *Duration) UnmarshalYAML(node *yaml.Node) error {
	value, err := duration(node)
	*d = Duration(value)
	return err
}

// Limits of one request and of the whole pace.
type Limits struct {
	Timeout  Duration `yaml:"timeout"`
	Slow     Duration `yaml:"slow"`      // a slower answer is a warning
	MaxPause Duration `yaml:"max_pause"` // human pauses are cut to this
	Rate     []Rate   `yaml:"rate"`
}

// Rate makes the robot wait instead of running into a limit of the server.
type Rate struct {
	Match []string `yaml:"match"` // as in the auth rules
	Times int      `yaml:"times"`
	Per   Duration `yaml:"per"`
	By    string   `yaml:"by"` // expression: a separate count for each value, for example $login
}

// Retry repeats requests that failed for reasons outside of the scenario. POST and PATCH are never repeated.
type Retry struct {
	Times  int      `yaml:"times"`
	Delay  Duration `yaml:"delay"`
	Status []int    `yaml:"status"`
}

// Profile is a client of the API: an application, a site, a TV.
type Profile struct {
	Name    string
	Title   string // for people: iPhone
	File    string
	BaseURL string // instead of the one of the environment, when the client has its own API
	OpenAPI string // instead of the common document
	Vars    map[string]any
	Headers map[string]string
	Auth    []AuthRule
	Groups  map[string][]*Step
	Given   map[string]*Recipe
}

// AuthRule chooses the authorization of a request; the first matching rule wins.
type AuthRule struct {
	Match  []string `yaml:"match"`  // "/device/*" or "POST /token"; empty: any request
	When   string   `yaml:"when"`   // expression, for example $token
	Header string   `yaml:"header"` // Authorization by default
	Value  string   `yaml:"value"`
}

// Recipe prepares a state before the scenario: a device, an account, an expired token.
type Recipe struct {
	Name    string
	Pos     string
	Given   []string
	Steps   []*Step
	Cleanup []*Step
}

// Scenario is one file with cases of one feature.
type Scenario struct {
	ID          string // android/03-login
	Name        string
	Profile     string
	Cases       []*Case
	NotRepeated []string
}

// Case is one path of a user through the application.
type Case struct {
	ID            string
	Pos           string
	Title         string
	Source        string
	Manual        bool // only a person can do it
	OnRequest     bool // runs only with --on-request, for example because it costs money
	Given         []string
	Repeat        any // list of maps, map of lists or an expression that returns one of them
	Steps         []*Step
	Cleanup       []*Step
	KnownProblems []string
}

// File is sent in a form: a path from the folder of the project or { path, type, name }.
type File struct {
	Path string
	Type string // by the content when empty
	Name string
}

// UnmarshalYAML reads the short and the full form.
func (f *File) UnmarshalYAML(node *yaml.Node) error {
	if node.Kind == yaml.ScalarNode {
		f.Path = node.Value
		return nil
	}
	fields := map[string]string{}
	if err := node.Decode(&fields); err != nil {
		return err
	}
	for key, value := range fields {
		switch key {
		case "path":
			f.Path = value
		case "type":
			f.Type = value
		case "name":
			f.Name = value
		default:
			return fmt.Errorf("unknown key %q of a file", key)
		}
	}
	return nil
}

// Kind of a step.
type Kind int

const (
	Request Kind = iota
	Parallel
	Use
	Pause
	Set
	Isolated
)

// Step of a scenario.
type Step struct {
	Kind Kind
	Pos  string // file:line
	When string

	// Request
	Method, Path string
	Status       []int
	Body         any
	HasBody      bool
	Form         map[string]any
	Files        map[string]File
	Query        map[string]any
	Headers      map[string]any
	NoAuth       bool
	Expect       map[string]any
	Save         map[string]string
	Forget       []string
	Slow         time.Duration
	Within       time.Duration // repeat a GET until the answer is as expected: the server works in the background

	Steps  []*Step        // Parallel, Isolated
	Group  string         // Use
	Pause  time.Duration  // Pause
	Set    map[string]any // Set
	With   map[string]any // Isolated: values the other client gets from this one
	Client string         // Isolated: the profile of the other client, the same one when empty
	As     string         // Isolated: the name of the other client, it stays the same person in every step with this name
}
