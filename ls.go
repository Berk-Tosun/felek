package main

import (
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/Berk-Tosun/felek/internal/config"
	"github.com/Berk-Tosun/felek/internal/skill"
)

// cmdLs prints one line per skill. It reads files only; nothing is written or started.
func cmdLs(configPath string, w io.Writer, now time.Time) error {
	g, err := config.Load(configPath)
	if err != nil {
		return err
	}
	skills, err := skill.Discover(g.SkillsDir)
	if err != nil {
		return err
	}
	if !g.SandboxEnabled() {
		fmt.Fprintln(w, "WARNING: sandbox disabled (sandbox: false); exec runs directly on this machine")
	}
	if len(skills) == 0 {
		fmt.Fprintf(w, "no skills in %s (a skill is a folder with a SKILL.md)\n", g.SkillsDir)
		return nil
	}

	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "SKILL\tSCHEDULE\tNEXT\tLAST\tSTATUS\tNOTES")
	for _, s := range skills {
		r := row(g, s, now)
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n", s.Name, r.schedule, r.next, r.last, r.status, strings.Join(r.notes, "; "))
	}
	return tw.Flush()
}

type lsRow struct {
	schedule, next, last, status string
	notes                        []string
}

func row(g *config.Global, s skill.Skill, now time.Time) lsRow {
	r := lsRow{schedule: "-", next: "-", last: "-", status: "-"}
	cfg, err := g.LoadSkill(s.Dir)
	if err != nil {
		r.notes = append(r.notes, "CONFIG ERROR: "+oneLine(err))
	} else {
		if cfg.Schedule != "" {
			r.schedule = cfg.Schedule
			if sched, err := config.ParseSchedule(cfg.Schedule); err == nil {
				r.next = sched.Next(now).Format("2006-01-02 15:04")
			}
		} else {
			r.notes = append(r.notes, "manual only")
		}
		if !g.SandboxEnabled() && slices.Contains(cfg.Tools, "exec") {
			r.notes = append(r.notes, "UNSANDBOXED exec")
		}
	}

	run, ok, err := s.LatestRun()
	if err != nil {
		r.notes = append(r.notes, "runs: "+oneLine(err))
	}
	if !ok {
		return r
	}
	r.last = run.Name()
	rec, err := run.Record()
	if err != nil {
		r.status = "unknown"
		return r
	}
	r.status = rec.Status
	if rec.Status == skill.StatusRunning && !running(s) {
		r.status = "interrupted"
	}
	if rec.DeliveryError != "" {
		r.notes = append(r.notes, "delivery failed")
	}
	return r
}

// running reports whether a run holds the skill's lock right now.
func running(s skill.Skill) bool {
	unlock, err := s.Lock()
	if err != nil {
		return errors.Is(err, skill.ErrBusy)
	}
	unlock()
	return false
}

func oneLine(err error) string {
	return strings.Join(strings.Fields(err.Error()), " ")
}
