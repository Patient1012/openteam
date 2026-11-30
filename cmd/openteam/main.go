// Command openteam is a thin client of the Go core. It contains no
// harness-specific code; the run and tui subcommands only load configuration
// and delegate to app or the interactive Bubble Tea model.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"

	tea "charm.land/bubbletea/v2"

	"github.com/Patient1012/openteam/internal/app"
	"github.com/Patient1012/openteam/internal/config"
	"github.com/Patient1012/openteam/internal/tui"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "openteam:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) == 0 {
		usage()
		return errors.New("missing command")
	}
	switch args[0] {
	case "help", "-h", "--help":
		usage()
		return nil
	case "run":
		return runOnce(args[1:])
	case "tui":
		return runTUI(args[1:])
	default:
		usage()
		return fmt.Errorf("unknown command %q", args[0])
	}
}

func usage() {
	fmt.Fprintln(os.Stderr, "usage:")
	fmt.Fprintln(os.Stderr, "  openteam run -config FILE.lua -agent NAME -message TEXT")
	fmt.Fprintln(os.Stderr, "  openteam tui -config FILE.lua")
}

func runOnce(args []string) error {
	fs := flag.NewFlagSet("run", flag.ContinueOnError)
	configPath := fs.String("config", "openteam.lua", "path to Lua configuration")
	agent := fs.String("agent", "", "configured agent name")
	text := fs.String("message", "", "message to send")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *agent == "" || *text == "" {
		return errors.New("run requires -agent and -message")
	}

	cfg, err := config.Load(*configPath)
	if err != nil {
		return err
	}
	a, err := app.New(cfg)
	if err != nil {
		return err
	}
	defer func() { _ = a.Close() }()

	task, err := a.Run(context.Background(), *agent, *text)
	if err != nil {
		return err
	}
	fmt.Printf("task %s: %s\n", task.ID, task.State)
	if task.Error != "" {
		fmt.Fprintln(os.Stderr, task.Error)
	}
	if task.Result != "" {
		fmt.Println(task.Result)
	}
	return nil
}

func runTUI(args []string) error {
	fs := flag.NewFlagSet("tui", flag.ContinueOnError)
	configPath := fs.String("config", "openteam.lua", "path to Lua configuration")
	if err := fs.Parse(args); err != nil {
		return err
	}
	cfg, err := config.Load(*configPath)
	if err != nil {
		return err
	}
	a, err := app.New(cfg)
	if err != nil {
		return err
	}
	defer func() { _ = a.Close() }()

	model, err := tui.New(a)
	if err != nil {
		return err
	}
	_, err = tea.NewProgram(model, tea.WithInput(os.Stdin)).Run()
	return err
}
