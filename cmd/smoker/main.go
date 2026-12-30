// Command smoker runs the scenarios of a connected project against its API.
package main

import (
	"cmp"
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"
	_ "time/tzdata" // timezone of a project, also where the system has no time zones

	"github.com/trollsk1n/smoker/internal/engine"
	"github.com/trollsk1n/smoker/internal/lang"
	"github.com/trollsk1n/smoker/internal/project"
	"github.com/trollsk1n/smoker/internal/report"
	"github.com/trollsk1n/smoker/internal/watch"
)

const usage = `smoker repeats the requests of an application in their real order.

  smoker check -p <folder> -e <environment>             look for mistakes in the files, send nothing
  smoker list  -p <folder> -e <environment>             show the cases
  smoker run   -p <folder> -e <environment> [options]   run the cases
  smoker watch -p <folder> -e <environment> [options]   run the cases again and again, tell Telegram what changed

Exit code: 0 – all is well, 1 – a case failed, 2 – smoker could not run.

watch takes the Telegram bot from the variables SMOKER_TELEGRAM_TOKEN, SMOKER_TELEGRAM_CHAT and, for a topic of a
group, SMOKER_TELEGRAM_THREAD. Without the first two it only writes to the console.

Options:
`

type patterns []string

func (p *patterns) String() string     { return fmt.Sprint(*p) }
func (p *patterns) Set(v string) error { *p = append(*p, v); return nil }

func main() {
	code, err := run(os.Args[1:])
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
	}
	os.Exit(code)
}

func run(args []string) (int, error) {
	flags := flag.NewFlagSet("smoker", flag.ContinueOnError)
	dir := flags.String("p", ".", "`folder` of the project with "+project.FileName)
	environment := flags.String("e", "", "`environment` from "+project.FileName)
	verbose := flags.Bool("v", false, "show every request and warning")
	realPace := flags.Bool("real-pace", false, "keep the pauses of a person")
	onRequest := flags.Bool("on-request", false, "also run the cases marked as run: on_request")
	allowProtected := flags.Bool("allow-protected", false, "allow an environment marked as protected")
	jsonPath := flags.String("json", "", "write the report to a JSON `file`")
	htmlPath := flags.String("html", "", "write the report as a page for people to an HTML `file`")
	junitPath := flags.String("junit", "", "write the report to a JUnit `file`")
	every := flags.Duration("every", 3*time.Hour, "watch: `time` from the start of one run to the start of the next one")
	before := flags.String("before", "", "watch: shell `command` before each run, for example to update the documentation")
	after := flags.String("after", "", "watch: shell `command` after each run, for example to delete the test data")
	state := flags.String("state", "", "watch: `file` that keeps what is broken when smoker is restarted")
	language := flags.String("lang", "", "`language` of the reports and messages instead of the one in "+project.FileName+": "+strings.Join(lang.Builtin(), ", ")+" or a file of the project, lang/<code>.yaml")
	var only patterns
	flags.Var(&only, "only", "run the cases whose `ID` contains this text or matches the * pattern; may be repeated")
	flags.Usage = func() {
		fmt.Fprint(flags.Output(), usage)
		flags.PrintDefaults()
	}
	if len(args) == 0 || args[0][0] == '-' {
		flags.Usage()
		return 2, nil
	}
	if err := flags.Parse(args[1:]); errors.Is(err, flag.ErrHelp) {
		return 0, nil
	} else if err != nil {
		return 2, nil
	}
	if flags.NArg() > 0 {
		return 2, fmt.Errorf("unexpected argument %q", flags.Arg(0))
	}

	console := &report.Console{Out: os.Stdout, Verbose: *verbose}
	options := engine.Options{Only: only, RealPace: *realPace, OnRequest: *onRequest, OnCase: func(c *engine.CaseResult) { console.Case(c) }}
	load := func() (*project.Project, *engine.Engine, []string, error) {
		return load(*dir, *environment, *language, &options)
	}
	p, e, warnings, err := load()
	console.Texts = options.Texts
	// watch reads the files before every run and tells about their mistakes itself.
	if err != nil && args[0] != "watch" {
		return 2, err
	}

	switch args[0] {
	case "check":
		for _, line := range warnings {
			fmt.Println("~", line)
		}
		ids, err := e.IDs()
		if err != nil {
			return 2, err
		}
		fmt.Printf("%s: the files are correct, %d cases, %d warnings\n", p.Name, len(ids), len(warnings))
		return 0, nil
	case "list":
		ids, err := e.IDs()
		if err != nil {
			return 2, err
		}
		for _, id := range ids {
			fmt.Println(id)
		}
		return 0, nil
	case "run", "watch":
	default:
		return 2, fmt.Errorf("unknown command %q", args[0])
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	run := func(ctx context.Context) (*engine.Report, error) {
		if p.Environments[*environment].Protected && !*allowProtected {
			return nil, fmt.Errorf("%s is protected: add --allow-protected if you are sure", *environment)
		}
		result, err := e.Run(ctx)
		if err != nil {
			return nil, err
		}
		console.Summary(result)
		if *jsonPath != "" {
			err = report.JSON(*jsonPath, result)
		}
		if *htmlPath != "" {
			err = errors.Join(err, report.HTMLFile(*htmlPath, result, options.Texts, p.Timezone))
		}
		if *junitPath != "" {
			err = errors.Join(err, report.JUnit(*junitPath, result))
		}
		return result, err
	}

	if args[0] == "watch" {
		w := &watch.Watcher{
			Name: *environment, Every: *every, Before: *before, After: *after, State: *state, Log: os.Stdout, Texts: options.Texts,
		}
		w.Run = func(ctx context.Context) (*engine.Report, error) {
			// The command before the run may have changed the files.
			var err error
			if p, e, _, err = load(); err != nil {
				return nil, err
			}
			console.Texts, w.Texts, w.Zone = options.Texts, options.Texts, p.Timezone
			return run(ctx)
		}
		if p != nil {
			w.Name = p.Name + " " + *environment
		}
		bot := watch.Telegram{
			Token: os.Getenv("SMOKER_TELEGRAM_TOKEN"), Chat: os.Getenv("SMOKER_TELEGRAM_CHAT"), Thread: os.Getenv("SMOKER_TELEGRAM_THREAD"),
		}
		if bot.Token != "" && bot.Chat != "" {
			w.Send = bot.Send
		} else {
			fmt.Println("watch: Telegram is not set up, nobody will be told")
		}
		if err := w.Loop(ctx); err != nil {
			return 2, err
		}
		return 0, nil
	}

	result, err := run(ctx)
	if err != nil {
		return 2, err
	}
	if !result.OK() {
		return 1, nil
	}
	return 0, nil
}

// load reads the project and looks for mistakes in its files.
func load(dir, environment, language string, options *engine.Options) (*project.Project, *engine.Engine, []string, error) {
	p, err := project.Load(dir)
	if err != nil {
		return nil, nil, nil, err
	}
	texts, err := lang.Load(dir, cmp.Or(language, p.Language))
	if err != nil {
		return p, nil, nil, err
	}
	options.Texts = texts
	e, err := engine.New(p, environment, *options)
	if err != nil {
		return p, nil, nil, err
	}
	mistakes, warnings := e.Check()
	if len(mistakes) > 0 {
		return p, nil, nil, fmt.Errorf("%s\n%d mistakes in the project files", strings.Join(mistakes, "\n"), len(mistakes))
	}
	if n := len(texts.Missing); n > 0 {
		warnings = append(warnings, fmt.Sprintf("language %s: %d texts are not translated and stay in English: %s", texts.Code, n, strings.Join(texts.Missing, ", ")))
	}
	return p, e, warnings, nil
}
