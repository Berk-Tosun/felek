// Package serve is the `felek serve` daemon: it fires schedules, collects Feedback from the
// Messenger, and reloads config on change. Reloading never triggers a run.
package serve

import (
	"context"
	"errors"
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

// State is one loaded configuration.
type State struct {
	Global    *config.Global
	Skills    []skill.Skill            // every discovered skill, valid or not (for Feedback)
	Schedules map[string]cron.Schedule // valid, scheduled skills by name
	Runner    *runner.Runner
	Bot       *telegram.Bot
}

// Load reads the config and skills. Invalid skills are logged and left unscheduled; an invalid
// global config is an error.
func Load(configPath string, log *slog.Logger) (*State, error) {
	g, err := config.Load(configPath)
	if err != nil {
		return nil, err
	}
	r, bot, err := runner.New(g)
	if err != nil {
		return nil, err
	}
	skills, err := skill.Discover(g.SkillsDir)
	if err != nil {
		return nil, err
	}
	st := &State{Global: g, Skills: skills, Schedules: map[string]cron.Schedule{}, Runner: r, Bot: bot}
	for _, s := range skills {
		cfg, err := g.LoadSkill(s.Dir)
		if err != nil {
			log.Error("skill config invalid; not scheduled", "skill", s.Name, "err", err)
			continue
		}
		if cfg.Schedule == "" {
			continue
		}
		sched, _ := config.ParseSchedule(cfg.Schedule) // validated by LoadSkill
		st.Schedules[s.Name] = sched
	}
	if !g.SandboxEnabled() {
		log.Warn("sandbox disabled: skills run commands directly on this machine")
	}
	log.Info("config loaded", "skills", len(skills), "scheduled", len(st.Schedules), "skills_dir", g.SkillsDir)
	return st, nil
}

// Server is the daemon.
type Server struct {
	configPath string
	log        *slog.Logger

	mu    sync.Mutex
	state *State
	runs  sync.WaitGroup
}

// New loads the config; it fails if the global config is invalid.
func New(configPath string, log *slog.Logger) (*Server, error) {
	st, err := Load(configPath, log)
	if err != nil {
		return nil, err
	}
	return &Server{configPath: configPath, log: log, state: st}, nil
}

func (s *Server) current() *State {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.state
}

func (s *Server) reload() {
	st, err := Load(s.configPath, s.log)
	if err != nil {
		s.log.Error("config reload failed; keeping previous config", "err", err)
		return
	}
	s.mu.Lock()
	s.state = st
	s.mu.Unlock()
}

// Serve runs until ctx is cancelled, then waits for in-flight runs to record and deliver.
func (s *Server) Serve(ctx context.Context) error {
	var wg sync.WaitGroup
	wg.Go(func() { s.schedule(ctx) })
	wg.Go(func() { s.poll(ctx) })
	wg.Go(func() {
		if err := s.watch(ctx); err != nil {
			s.log.Error("config watching stopped", "err", err)
		}
	})
	s.log.Info("felek serve started")
	wg.Wait()
	s.runs.Wait()
	return nil
}

func (s *Server) schedule(ctx context.Context) {
	last := time.Now()
	for {
		wait := time.Until(last.Truncate(time.Minute).Add(time.Minute))
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		now := time.Now()
		st := s.current()
		for _, name := range Due(st.Schedules, last, now) {
			s.start(ctx, st, name)
		}
		last = now
	}
}

// Due returns the skills whose latest activation in (last, now] is no older than Grace.
func Due(schedules map[string]cron.Schedule, last, now time.Time) []string {
	var due []string
	for name, sched := range schedules {
		t := sched.Next(last)
		if t.After(now) {
			continue
		}
		for n := sched.Next(t); !n.After(now); n = sched.Next(n) {
			t = n
		}
		if now.Sub(t) <= Grace {
			due = append(due, name)
		}
	}
	return due
}

func (s *Server) start(ctx context.Context, st *State, name string) {
	sk, err := skill.Find(st.Global.SkillsDir, name)
	if err != nil {
		s.log.Error("scheduled skill vanished", "skill", name, "err", err)
		return
	}
	s.runs.Go(func() {
		s.log.Info("run started", "skill", name)
		run, rec, err := st.Runner.Run(ctx, sk, runner.TriggerSchedule)
		switch {
		case errors.Is(err, skill.ErrBusy):
			s.log.Warn("tick skipped: previous run still in progress", "skill", name)
		case err != nil:
			s.log.Error("run not started", "skill", name, "err", err)
		default:
			attrs := []any{"skill", name, "run", filepath.Base(run.Dir), "status", rec.Status, "calls", rec.Usage.Calls, "tokens", rec.Usage.TotalTokens}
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
