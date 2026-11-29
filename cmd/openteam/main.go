// Command openteam is a thin headless client of the Go core. It contains no UI
// logic and no harness-specific code.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"

	"github.com/Patient1012/openteam/internal/app"
	"github.com/Patient1012/openteam/internal/config"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "openteam:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) == 0 || args[0] != "run" {
		fmt.Fprintln(os.Stderr, "usage: openteam run -config FILE(.json|.lua) -agent NAME -message TEXT")
		return errors.New("missing run command")
	}
	fs := flag.NewFlagSet("run", flag.ContinueOnError)
	configPath := fs.String("config", "openteam.json", "path to JSON or Lua (.lua) configuration")
	agent := fs.String("agent", "", "configured agent name")
	text := fs.String("message", "", "message to send")
	if err := fs.Parse(args[1:]); err != nil {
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
