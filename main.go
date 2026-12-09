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
	"strings"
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
  serve            start the daemon: runs added skills, collects feedback
  ls [flags]       list skills: schedule, next run, status, runs, errors
    --runs         one line per run: status, feedback, seen
    --cm           show confusion matrix of filter skills: precision, recall
    --path         show each skill's folder
  add <path>       add the skill folder at path for felek serve
  remove <skill>   remove an added skill; its folder is untouched
  run <path>       run the skill folder at path now, like a scheduled run
  version          print the version

Flags:
  --config <path>  global config (default ~/.config/felek/config.yaml)
`

func main() {
	os.Exit(cli(os.Args[1:], os.Stdout, os.Stderr))
}

func cli(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("felek", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() { fmt.Fprint(stderr, usage) }
	configPath := fs.String("config", "", "global config path")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if fs.Arg(0) == "version" && fs.NArg() == 1 { // needs no config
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
	case cmd == "ls":
		var opts lsOptions
		lsFlags := flag.NewFlagSet("ls", flag.ContinueOnError)
		lsFlags.SetOutput(io.Discard)
		lsFlags.BoolVar(&opts.matrix, "cm", false, "")
		lsFlags.BoolVar(&opts.runs, "runs", false, "")
		lsFlags.BoolVar(&opts.path, "path", false, "")
		perr := lsFlags.Parse(rest)
		if errors.Is(perr, flag.ErrHelp) {
			fs.Usage()
			return 0
		}
		if perr != nil { // a global flag after the command is the likely mistake
			for _, a := range rest {
				name, _, _ := strings.Cut(strings.TrimLeft(a, "-"), "=")
				if strings.HasPrefix(a, "-") && fs.Lookup(name) != nil {
					perr = fmt.Errorf("--%s goes before the command: felek --%s ... ls", name, name)
					break
				}
			}
		} else if lsFlags.NArg() > 0 {
			perr = fmt.Errorf("unexpected argument %q", lsFlags.Arg(0))
		}
		if perr != nil {
			fmt.Fprintln(stderr, "felek: ls:", perr)
			fs.Usage()
			return 2
		}
		err = cmdLs(path, stdout, stderr, time.Now(), opts)
	case cmd == "add" && len(rest) == 1:
		err = cmdAdd(path, rest[0], stdout, time.Now())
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

// cmdAdd links the skill and says when it will run: its schedule and next run, or manual.
func cmdAdd(configPath, skillPath string, stdout io.Writer, now time.Time) error {
	g, err := config.Load(configPath)
	if err != nil {
		return err
	}
	s, err := skill.Add(g.SkillsDir, skillPath)
	if err != nil {
		return err
	}
	when := ""
	if cfg, err := g.LoadSkill(s.Dir); err != nil {
		fmt.Fprintln(stdout, "warning:", err)
	} else if cfg.Schedule == "" {
		when = " (manual)"
	} else if sched, err := config.ParseSchedule(cfg.Schedule); err == nil {
		when = fmt.Sprintf(" (%s, next %s)", cfg.Schedule, sched.Next(now).Format("2006-01-02 15:04"))
	}
	fmt.Fprintf(stdout, "added %s: %s%s\n", s.Name, s.Dir, when)
	if w := serveWarning(g, []skill.Skill{s}); w != "" {
		fmt.Fprintln(stdout, "warning:", w)
	}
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
	log := slog.New(slog.NewTextHandler(stderr, nil))
	r, _, err := runner.New(g, stdout, log)
	if err != nil {
		return err
	}
	if !g.Sandbox {
		log.Warn("not sandboxed (sandbox: false)")
	}
	s, err := skill.Open(skillPath)
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	_, rec, err := r.Run(ctx, s, runner.TriggerManual)
	if err != nil {
		return err
	}
	if rec.DeliveryError != "" {
		return fmt.Errorf("delivery failed: %s", rec.DeliveryError)
	}
	if rec.Status != skill.StatusOK {
		return errRunFailed
	}
	return nil
}
