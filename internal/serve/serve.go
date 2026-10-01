// Package serve is the `felek serve` daemon: it fires schedules and collects Feedback from the
// Messenger. It keeps no config in memory: every tick and every message re-reads it from disk,
// so edits apply without a reload and never trigger a run.
package serve

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"path/filepath"
	"sync"
	"time"

	"github.com/robfig/cron/v3"

	"github.com/Berk-Tosun/felek/internal/config"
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
}

// New checks the config once, so `felek serve` fails fast on an invalid global config.
func New(configPath string, log *slog.Logger, console io.Writer) (*Server, error) {
	g, _, _, err := load(configPath, console)
	if err != nil {
		return nil, err
	}
	if !g.Sandbox {
		log.Warn("sandbox disabled: skills run commands directly on this machine")
	}
	return &Server{configPath: configPath, log: log, console: console, errs: map[string]string{}}, nil
}

func load(configPath string, console io.Writer) (*config.Global, *runner.Runner, *telegram.Bot, error) {
	g, err := config.Load(configPath)
	if err != nil {
		return nil, nil, nil, err
	}
	r, bot, err := runner.New(g, console)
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
	return nil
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
	g, r, _, err := load(s.configPath, s.console)
	if s.report("config", err) {
		return
	}
	skills, err := skill.Discover(g.SkillsDir)
	if s.report("skills", err) {
		return
	}
	for _, sk := range skills {
		cfg, err := g.LoadSkill(sk.Dir)
		if s.report(sk.Name, err) || cfg.Schedule == "" {
			continue
		}
		sched, _ := config.ParseSchedule(cfg.Schedule) // validated by LoadSkill
		if Due(sched, last, now) {
			s.start(ctx, r, sk)
		}
	}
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
		s.log.Info("run started", "skill", sk.Name)
		run, rec, err := r.Run(ctx, sk, runner.TriggerSchedule)
		switch {
		case errors.Is(err, skill.ErrBusy):
			s.log.Warn("tick skipped: previous run still in progress", "skill", sk.Name)
		case err != nil:
			s.log.Error("run not started", "skill", sk.Name, "err", err)
		default:
			attrs := []any{"skill", sk.Name, "run", filepath.Base(run.Dir), "status", rec.Status, "tokens", rec.Usage.TotalTokens}
			if rec.Error != "" {
				attrs = append(attrs, "err", rec.Error)
			}
			if rec.DeliveryError != "" {
				attrs = append(attrs, "delivery_error", rec.DeliveryError)
			}
			s.log.Info("run finished", attrs...)
		}
	})
}
