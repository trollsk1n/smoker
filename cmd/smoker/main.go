// Command smoker runs the scenarios of a connected project against its API.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/trollsk1n/smoker/internal/engine"
	"github.com/trollsk1n/smoker/internal/project"
	"github.com/trollsk1n/smoker/internal/report"
)

const usage = `smoker repeats the requests of an application in their real order.

  smoker check -p <folder> -e <environment>             look for mistakes in the files, send nothing
  smoker list  -p <folder> -e <environment>             show the cases
  smoker run   -p <folder> -e <environment> [options]   run the cases

Exit code: 0 – all is well, 1 – a case failed, 2 – smoker could not run.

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
	junitPath := flags.String("junit", "", "write the report to a JUnit `file`")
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

	p, err := project.Load(*dir)
	if err != nil {
		return 2, err
	}
	console := report.Console{Out: os.Stdout, Verbose: *verbose}
	e, err := engine.New(p, *environment, engine.Options{Only: only, RealPace: *realPace, OnRequest: *onRequest, OnCase: console.Case})
	if err != nil {
		return 2, err
	}
	mistakes, warnings := e.Check()
	for _, line := range mistakes {
		fmt.Fprintln(os.Stderr, line)
	}
	if len(mistakes) > 0 {
		return 2, fmt.Errorf("%d mistakes in the project files", len(mistakes))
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
	case "run":
	default:
		return 2, fmt.Errorf("unknown command %q", args[0])
	}

	if p.Environments[*environment].Protected && !*allowProtected {
		return 2, fmt.Errorf("%s is protected: add --allow-protected if you are sure", *environment)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	result, err := e.Run(ctx)
	if err != nil {
		return 2, err
	}
	console.Summary(result)
	for _, out := range []struct {
		path  string
		write func(string, *engine.Report) error
	}{{*jsonPath, report.JSON}, {*junitPath, report.JUnit}} {
		if out.path != "" {
			if err := out.write(out.path, result); err != nil {
				return 2, err
			}
		}
	}
	if !result.OK() {
		return 1, nil
	}
	return 0, nil
}
