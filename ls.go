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

// lsOptions are the flags of felek ls.
type lsOptions struct {
	matrix bool // add the confusion matrix of filter skills
	runs   bool // one line per run instead of per skill
}

// cmdLs prints one line per skill, or per run with opts.runs. It reads files only; nothing is
// written or started.
func cmdLs(configPath string, w io.Writer, now time.Time, opts lsOptions) error {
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
	if opts.runs {
		lsRuns(tw, skills, opts.matrix)
	} else {
		lsSkills(tw, g, skills, missing, now, opts.matrix)
	}
	return tw.Flush()
}

func lsSkills(w io.Writer, g *config.Global, skills []skill.Skill, missing map[string]string, now time.Time, withMatrix bool) {
	cols := []string{"SKILL", "SCHEDULE", "NEXT", "STATUS", "RUNS"}
	if withMatrix {
		cols = append(cols, "MATRIX")
	}
	cols = append(cols, "NOTES")
	fmt.Fprintln(w, strings.Join(cols, "\t"))
	for _, s := range skills {
		r := row(g, s, now)
		fields := []string{s.Name, r.schedule, r.next, r.status, r.runs}
		if withMatrix {
			fields = append(fields, r.matrix)
		}
		fmt.Fprintln(w, strings.Join(append(fields, strings.Join(r.notes, "; ")), "\t"))
	}
	for _, name := range slices.Sorted(maps.Keys(missing)) {
		fmt.Fprintln(w, name+strings.Repeat("\t-", len(cols)-2)+"\tMISSING: no SKILL.md in "+missing[name])
	}
}

// lsRuns prints one line per run of every skill, oldest first.
func lsRuns(w io.Writer, skills []skill.Skill, withMatrix bool) {
	cols := []string{"SKILL", "RUN", "STATUS", "FEEDBACK", "SEEN"}
	if withMatrix {
		cols = append(cols, "MATRIX")
	}
	cols = append(cols, "NOTES")
	fmt.Fprintln(w, strings.Join(cols, "\t"))
	for _, s := range skills {
		runs, err := readRuns(s)
		if err != nil {
			fmt.Fprintln(w, s.Name+strings.Repeat("\t-", len(cols)-2)+"\truns: "+oneLine(err))
			continue
		}
		for _, r := range runs {
			fields := []string{s.Name, r.name, r.status, yesNo(r.feedback), yesNo(r.seen)}
			if r.err != nil {
				fields[3], fields[4] = "-", "-"
			}
			if withMatrix {
				m := "-"
				if r.judged {
					m = r.matrix.String()
				}
				fields = append(fields, m)
			}
			var notes []string
			if r.err != nil {
				notes = append(notes, "run.yaml: "+oneLine(r.err))
			}
			if r.deliveryFailed {
				notes = append(notes, "delivery failed")
			}
			fmt.Fprintln(w, strings.Join(append(fields, strings.Join(notes, "; ")), "\t"))
		}
	}
}

func yesNo(b bool) string {
	if b {
		return "yes"
	}
	return "no"
}

type lsRow struct {
	schedule, next, status, runs, matrix string
	notes                                []string
}

func row(g *config.Global, s skill.Skill, now time.Time) lsRow {
	r := lsRow{schedule: "-", next: "-", status: "-", runs: "-", matrix: "-"}
	runs, err := readRuns(s)
	for _, run := range runs {
		if run.err != nil {
			err = errors.Join(err, fmt.Errorf("%s: %w", run.name, run.err))
		}
	}
	if err != nil {
		r.notes = append(r.notes, "runs: "+oneLine(err))
	} else if len(runs) > 0 {
		h := summarize(runs)
		r.runs = h.String()
		if h.judged {
			r.matrix = h.matrix.String()
		}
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
	if len(runs) > 0 {
		latest := runs[len(runs)-1]
		r.status = latest.status
		if latest.deliveryFailed {
			r.notes = append(r.notes, "delivery failed")
		}
	}
	return r
}

// runInfo is what ls shows of one run. A run is seen when it was sent or got Feedback; a silent
// run without Feedback is unseen. err is set when run.yaml can't be read (status unknown).
type runInfo struct {
	name, status   string
	feedback, seen bool
	deliveryFailed bool
	matrix         filter.Matrix
	judged         bool // the run judged Items: matrix is set
	err            error
}

// readRuns reads every run in a skill's runs/, oldest first.
func readRuns(s skill.Skill) ([]runInfo, error) {
	runs, err := s.Runs()
	if err != nil {
		return nil, err
	}
	var infos []runInfo
	for i, run := range runs {
		info := runInfo{name: run.Name()}
		feedback, err := run.Feedback()
		if err != nil {
			return nil, err
		}
		info.feedback = strings.TrimSpace(feedback) != ""
		rec, err := run.Record()
		if err != nil {
			info.status, info.err = "unknown", err
			infos = append(infos, info)
			continue
		}
		info.status = rec.Status
		if rec.Status == skill.StatusRunning && (i < len(runs)-1 || !running(s)) {
			info.status = "interrupted"
		}
		info.seen = !rec.Silent || info.feedback
		info.deliveryFailed = rec.DeliveryError != ""

		items, found, err := run.Items()
		if err != nil {
			return nil, err
		}
		if found {
			verdicts := make([]filter.Verdict, len(items))
			for i, it := range items {
				verdicts[i] = filter.Verdict{N: it.N, Keep: it.Keep}
			}
			info.matrix.Add(verdicts, filter.Labels(feedback), info.seen)
			info.judged = true
		}
		infos = append(infos, info)
	}
	return infos, nil
}

// history sums a skill's runs: how many, how many got Feedback, how many are unseen, and the
// confusion matrix of the runs that judged Items (judged is false when none did).
type history struct {
	runs, feedback, unseen int
	matrix                 filter.Matrix
	judged                 bool
}

func summarize(runs []runInfo) (h history) {
	for _, r := range runs {
		h.runs++
		if r.feedback {
			h.feedback++
		}
		if !r.seen {
			h.unseen++
		}
		if r.judged {
			h.matrix.Merge(r.matrix)
			h.judged = true
		}
	}
	return h
}

// String is "12 runs, 3 feedback", then ", 2 unseen" if any.
func (h history) String() string {
	s := fmt.Sprintf("%d runs, %d feedback", h.runs, h.feedback)
	if h.unseen > 0 {
		s += fmt.Sprintf(", %d unseen", h.unseen)
	}
	return s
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
