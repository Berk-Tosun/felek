// Command felek runs scheduled LLM skills and collects feedback on each run.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"runtime/debug"
	"syscall"
	"time"

	"github.com/Berk-Tosun/felek/internal/config"
	"github.com/Berk-Tosun/felek/internal/runner"
	"github.com/Berk-Tosun/felek/internal/serve"
	"github.com/Berk-Tosun/felek/internal/skill"
)

const usage = `felek - tame your personal assistant for recurring tasks

Usage:
  felek [--config <path>] <command>

Commands:
  serve          run schedules, collect feedback
  ls             list skills, schedule, next run, last status, config errors
  add <path>     add the skill folder at path: serve schedules it, collects its feedback
  remove <skill> remove an added skill; its folder is untouched
  run <path>     run the skill folder at path now, delivered like a scheduled run

Flags:
  --config <path>  global config (default ~/.config/felek/config.yaml)
  --version        print the version
`

func main() {
	os.Exit(cli(os.Args[1:], os.Stdout, os.Stderr))
}

func cli(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("felek", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() { fmt.Fprint(stderr, usage) }
	configPath := fs.String("config", "", "global config path")
	showVersion := fs.Bool("version", false, "print the version")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if *showVersion {
		fmt.Fprintln(stdout, "felek", version())
		return 0
	}

	path, err := resolveConfig(*configPath)
	if err != nil {
		fmt.Fprintln(stderr, "felek:", err)
		return 1
	}

	cmd, rest := fs.Arg(0), fs.Args()[min(1, fs.NArg()):]
	switch {
	case cmd == "serve" && len(rest) == 0:
		err = cmdServe(path, stdout, stderr)
	case cmd == "ls" && len(rest) == 0:
		err = cmdLs(path, stdout, time.Now())
	case cmd == "add" && len(rest) == 1:
		err = cmdAdd(path, rest[0], stdout)
	case cmd == "remove" && len(rest) == 1:
		err = cmdRemove(path, rest[0])
	case cmd == "run" && len(rest) == 1:
		err = cmdRun(path, rest[0], stdout, stderr)
	default:
		fs.Usage()
		return 2
	}
	if err != nil {
		fmt.Fprintln(stderr, "felek:", err)
		return 1
	}
	return 0
}

// version is stamped by the Go toolchain from the git tag (e.g. v0.0.1); there is no constant
// to keep in sync. Untagged or modified builds report a pseudo-version or "(devel)".
func version() string {
	if info, ok := debug.ReadBuildInfo(); ok && info.Main.Version != "" {
		return info.Main.Version
	}
	return "(devel)"
}

func resolveConfig(flagValue string) (string, error) {
	path := flagValue
	if path == "" {
		var err error
		if path, err = config.DefaultPath(); err != nil {
			return "", err
		}
	}
	return filepath.Abs(path)
}

func cmdServe(configPath string, stdout, stderr io.Writer) error {
	log := slog.New(slog.NewTextHandler(stderr, nil))
	srv, err := serve.New(configPath, log, stdout)
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return srv.Serve(ctx)
}

func cmdAdd(configPath, skillPath string, stdout io.Writer) error {
	g, err := config.Load(configPath)
	if err != nil {
		return err
	}
	s, err := skill.Add(g.SkillsDir, skillPath)
	if err != nil {
		return err
	}
	if _, err := g.LoadSkill(s.Dir); err != nil {
		fmt.Fprintln(stdout, "warning:", err)
	}
	fmt.Fprintf(stdout, "added %s: %s\n", s.Name, s.Dir)
	return nil
}

func cmdRemove(configPath, name string) error {
	g, err := config.Load(configPath)
	if err != nil {
		return err
	}
	return skill.Remove(g.SkillsDir, name)
}

var errRunFailed = errors.New("run failed")

func cmdRun(configPath, skillPath string, stdout, stderr io.Writer) error {
	g, err := config.Load(configPath)
	if err != nil {
		return err
	}
	r, _, err := runner.New(g, stdout)
	if err != nil {
		return err
	}
	s, err := skill.Open(skillPath)
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	run, rec, err := r.Run(ctx, s, runner.TriggerManual)
	if err != nil {
		return err
	}
	fmt.Fprintf(stderr, "\n%s: %s · %d tokens\n", run.Dir, rec.Status, rec.Usage.TotalTokens)
	if rec.DeliveryError != "" {
		return fmt.Errorf("delivery failed: %s", rec.DeliveryError)
	}
	if rec.Status != skill.StatusOK {
		return errRunFailed
	}
	return nil
}
