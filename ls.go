package main

import (
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/Berk-Tosun/felek/internal/config"
	"github.com/Berk-Tosun/felek/internal/filter"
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
	if !g.Sandbox {
		fmt.Fprintln(w, "WARNING: sandbox disabled (sandbox: false); scripts run directly on this machine")
	}
	missing, err := skill.Missing(g.SkillsDir)
	if err != nil {
		return err
	}
	if len(skills)+len(missing) == 0 {
		fmt.Fprintln(w, "no skills added (felek add <path>, a folder with a SKILL.md)")
		return nil
	}

	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "SKILL\tSCHEDULE\tNEXT\tLAST\tSTATUS\tMATRIX\tNOTES")
	for _, s := range skills {
		r := row(g, s, now)
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\n", s.Name, r.schedule, r.next, r.last, r.status, r.matrix, strings.Join(r.notes, "; "))
	}
	for _, name := range slices.Sorted(maps.Keys(missing)) {
		fmt.Fprintf(tw, "%s\t-\t-\t-\t-\t-\tMISSING: no SKILL.md in %s\n", name, missing[name])
	}
	return tw.Flush()
}

type lsRow struct {
	schedule, next, last, status, matrix string
	notes                                []string
}

func row(g *config.Global, s skill.Skill, now time.Time) lsRow {
	r := lsRow{schedule: "-", next: "-", last: "-", status: "-", matrix: "-"}
	if m, ok, err := matrix(s); err != nil {
		r.notes = append(r.notes, "matrix: "+oneLine(err))
	} else if ok {
		r.matrix = m.String()
	}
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
		if cfg.Output == config.OutputConsole {
			r.notes = append(r.notes, "console output")
		}
		if !g.Sandbox && len(cfg.Scripts.Run) > 0 {
			r.notes = append(r.notes, "UNSANDBOXED scripts")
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
	if rec.Silent {
		r.notes = append(r.notes, "nothing to report")
	}
	return r
}

// matrix sums the confusion matrix of every run in runs/ that judged Items; ok is false when
// none did. A silent run's unlabeled Items count as unreviewed.
func matrix(s skill.Skill) (m filter.Matrix, ok bool, err error) {
	runs, err := s.Runs()
	if err != nil {
		return m, false, err
	}
	for _, run := range runs {
		items, found, err := run.Items()
		if err != nil {
			return m, false, err
		}
		if !found {
			continue
		}
		feedback, err := run.Feedback()
		if err != nil {
			return m, false, err
		}
		rec, err := run.Record()
		if err != nil {
			return m, false, err
		}
		verdicts := make([]filter.Verdict, len(items))
		for i, it := range items {
			verdicts[i] = filter.Verdict{N: it.N, Keep: it.Keep}
		}
		m.Add(verdicts, filter.Labels(feedback), !rec.Silent)
		ok = true
	}
	return m, ok, nil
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
