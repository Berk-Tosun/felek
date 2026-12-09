// Package serve is the `felek serve` daemon: it fires schedules and collects Feedback from the
// Messenger. It keeps no config in memory: every tick and every message re-reads it from disk,
// so edits apply without a reload and never trigger a run.
package serve

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/robfig/cron/v3"

	"github.com/Berk-Tosun/felek/internal/config"
	"github.com/Berk-Tosun/felek/internal/lockfile"
	"github.com/Berk-Tosun/felek/internal/runner"
	"github.com/Berk-Tosun/felek/internal/skill"
	"github.com/Berk-Tosun/felek/internal/telegram"
)

// Grace is how late a scheduled run may still start; older ticks (machine asleep) are skipped.
const Grace = 90 * time.Second

// Server is the daemon.
type Server struct {
	configPath string
	log        *slog.Logger
	console    io.Writer // where output: console skills are delivered
	runs       sync.WaitGroup
	errs       map[string]string // last logged config error per source, so each is logged once
	pid        *os.File          // serve.pid, locked so only one serve runs per config
}

// New checks the config once, so `felek serve` fails fast on an invalid global config, and takes
// serve.pid, so a second serve for the same config fails instead of running beside the first.
func New(configPath string, log *slog.Logger, console io.Writer) (*Server, error) {
	g, _, _, err := load(configPath, console, log)
	if err != nil {
		return nil, err
	}
	pid, err := lockPID(g.ServePID)
	if err != nil {
		return nil, err
	}
	if !g.Sandbox {
		log.Warn("not sandboxed (sandbox: false)")
	}
	return &Server{configPath: configPath, log: log, console: console, errs: map[string]string{}, pid: pid}, nil
}

// lockPID locks path and writes this process's pid into it.
func lockPID(path string) (*os.File, error) {
	f, err := lockfile.Lock(path)
	if errors.Is(err, lockfile.ErrHeld) {
		other, _ := os.ReadFile(path)
		return nil, fmt.Errorf("serve is already running (pid %s, see %s)", strings.TrimSpace(string(other)), path)
	}
	if err != nil {
		return nil, err
	}
	if err := f.Truncate(0); err != nil {
		f.Close()
		return nil, err
	}
	if _, err := fmt.Fprintln(f, os.Getpid()); err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

func load(configPath string, console io.Writer, log *slog.Logger) (*config.Global, *runner.Runner, *telegram.Bot, error) {
	g, err := config.Load(configPath)
	if err != nil {
		return nil, nil, nil, err
	}
	r, bot, err := runner.New(g, console, log)
	return g, r, bot, err
}

// Serve runs until ctx is cancelled, then waits for in-flight runs to record and deliver.
func (s *Server) Serve(ctx context.Context) error {
	var wg sync.WaitGroup
	wg.Go(func() { s.schedule(ctx) })
	wg.Go(func() { s.poll(ctx) })
	s.log.Info("felek serve started")
	wg.Wait()
	s.runs.Wait()
	return s.pid.Close()
}

func (s *Server) schedule(ctx context.Context) {
	last := time.Now()
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Until(last.Truncate(time.Minute).Add(time.Minute))):
		}
		now := time.Now()
		s.tick(ctx, last, now)
		last = now
	}
}

// tick starts every valid skill whose schedule is due in (last, now].
func (s *Server) tick(ctx context.Context, last, now time.Time) {
	g, r, _, err := load(s.configPath, s.console, s.log)
	if s.report("config", err) {
		return
	}
	skills, err := skill.Discover(g.SkillsDir)
	if s.report("skills", err) {
		return
	}
	for _, sk := range skills {
		cfg, err := g.LoadSkill(sk.Dir)
		if err != nil && err.Error() != s.errs[sk.Name] {
			s.notify(ctx, r.Messengers[config.OutputTelegram], sk, err)
		}
		if s.report(sk.Name, err) || cfg.Schedule == "" {
			continue
		}
		sched, _ := config.ParseSchedule(cfg.Schedule) // validated by LoadSkill
		if Due(sched, last, now) {
			s.start(ctx, r, sk)
		}
	}
}

// notify posts a skill's new config error to its topic: the skill is not scheduled until it is
// fixed, so without a word it would just go quiet. Skipped without telegram (m is nil) or when
// the skill has no topic yet.
func (s *Server) notify(ctx context.Context, m runner.Messenger, sk skill.Skill, err error) {
	if c, cerr := sk.Channel(); m == nil || cerr != nil || c.TopicID == 0 {
		return
	}
	text := fmt.Sprintf("⚠️ %s is not scheduled until its config is fixed: %s",
		sk.Name, strings.ReplaceAll(err.Error(), sk.Dir+string(filepath.Separator), ""))
	s.runs.Go(func() {
		if _, err := m.Deliver(ctx, sk, text); err != nil {
			s.log.Warn("config error not sent", "skill", sk.Name, "err", err)
		}
	})
}

// report logs err when it differs from the last one logged for source, and reports whether
// err is non-nil. A config error is thus logged once, not every minute.
func (s *Server) report(source string, err error) bool {
	msg := ""
	if err != nil {
		msg = err.Error()
	}
	if msg != s.errs[source] {
		if err != nil {
			s.log.Error("config invalid; not scheduled", "source", source, "err", err)
		} else {
			s.log.Info("config valid again", "source", source)
		}
		s.errs[source] = msg
	}
	return err != nil
}

// Due reports whether sched's latest activation in (last, now] is no older than Grace.
func Due(sched cron.Schedule, last, now time.Time) bool {
	t := sched.Next(last)
	if t.After(now) {
		return false
	}
	for n := sched.Next(t); !n.After(now); n = sched.Next(n) {
		t = n
	}
	return now.Sub(t) <= Grace
}

func (s *Server) start(ctx context.Context, r *runner.Runner, sk skill.Skill) {
	s.runs.Go(func() {
		// The runner logs the run's progress itself.
		_, _, err := r.Run(ctx, sk, runner.TriggerSchedule)
		switch {
		case errors.Is(err, skill.ErrBusy):
			s.log.Warn("tick skipped: previous run still in progress", "skill", sk.Name)
		case err != nil:
			s.log.Error("run not started", "skill", sk.Name, "err", err)
		}
	})
}
