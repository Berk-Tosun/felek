package main

import (
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/Berk-Tosun/felek/internal/config"
	"github.com/Berk-Tosun/felek/internal/filter"
	"github.com/Berk-Tosun/felek/internal/lockfile"
	"github.com/Berk-Tosun/felek/internal/skill"
)

// lsOptions are the flags of felek ls.
type lsOptions struct {
	matrix bool // add the confusion matrix of filter skills
	runs   bool // one line per run instead of per skill
	path   bool // add each skill's folder
}

// optional appends the columns the flags ask for, in order: the matrix, then the path.
func (o lsOptions) optional(fields []string, matrix, path string) []string {
	if o.matrix {
		fields = append(fields, matrix)
	}
	if o.path {
		fields = append(fields, path)
	}
	return fields
}

// cmdLs prints one line per skill, or per run with opts.runs, to w, then the errors behind the
// statuses and the warnings to stderr. It reads files only; nothing is written or started.
func cmdLs(configPath string, w, stderr io.Writer, now time.Time, opts lsOptions) error {
	g, err := config.Load(configPath)
	if err != nil {
		return err
	}
	skills, err := skill.Discover(g.SkillsDir)
	if err != nil {
		return err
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
	var errs, warns []string
	if opts.runs {
		errs, warns = lsRuns(tw, g, skills, opts)
	} else {
		errs, warns = lsSkills(tw, g, skills, missing, now, opts)
	}
	if err := tw.Flush(); err != nil {
		return err
	}
	if w := serveWarning(g, skills); w != "" {
		warns = append(warns, w)
	}
	if len(errs)+len(warns) > 0 {
		fmt.Fprintln(stderr)
	}
	for _, e := range errs {
		fmt.Fprintln(stderr, "error: "+e)
	}
	for _, w := range warns {
		fmt.Fprintln(stderr, "warning: "+w)
	}
	return nil
}

// lsSkills prints one line per skill and returns the errors behind its statuses and its warnings.
func lsSkills(w io.Writer, g *config.Global, skills []skill.Skill, missing map[string]string, now time.Time, opts lsOptions) (errs, warns []string) {
	cols := opts.optional([]string{"SKILL", "SCHEDULE", "NEXT", "STATUS", "RUNS"}, "MATRIX", "PATH")
	fmt.Fprintln(w, strings.Join(cols, "\t"))
	for _, s := range skills {
		r := row(g, s, now)
		fields := opts.optional([]string{s.Name, r.schedule, r.next, r.status, r.runs}, r.matrix, tilde(s.Dir))
		fmt.Fprintln(w, strings.Join(fields, "\t"))
		for _, e := range r.errs {
			errs = append(errs, s.Name+": "+e)
		}
		if r.unsandboxed {
			warns = append(warns, unsandboxedWarning(s))
		}
	}
	for _, name := range slices.Sorted(maps.Keys(missing)) {
		fields := opts.optional([]string{name, "-", "-", "missing", "-"}, "-", tilde(missing[name]))
		fmt.Fprintln(w, strings.Join(fields, "\t"))
		errs = append(errs, name+": no SKILL.md in "+missing[name])
	}
	return errs, warns
}

// lsRuns prints one line per run of every skill, oldest first, and returns the errors behind
// its statuses and the skills' warnings.
func lsRuns(w io.Writer, g *config.Global, skills []skill.Skill, opts lsOptions) (errs, warns []string) {
	cols := opts.optional([]string{"SKILL", "RUN", "STATUS", "FEEDBACK", "SEEN"}, "MATRIX", "PATH")
	fmt.Fprintln(w, strings.Join(cols, "\t"))
	for _, s := range skills {
		if cfg, err := g.LoadSkill(s.Dir); err == nil && unsandboxed(g, cfg) {
			warns = append(warns, unsandboxedWarning(s))
		}
		runs, err := readRuns(s)
		if err != nil {
			fields := opts.optional([]string{s.Name, "-", "error", "-", "-"}, "-", tilde(s.Dir))
			fmt.Fprintln(w, strings.Join(fields, "\t"))
			errs = append(errs, s.Name+": runs: "+skillErr(s, err))
			continue
		}
		for _, r := range runs {
			fields := []string{s.Name, r.name, r.status, yesNo(r.feedback), yesNo(r.seen)}
			if r.err != nil {
				fields[3], fields[4] = "-", "-"
				errs = append(errs, s.Name+" "+r.name+": run.yaml: "+skillErr(s, r.err))
			}
			m := "-"
			if r.judged {
				m = r.matrix.String()
			}
			fmt.Fprintln(w, strings.Join(opts.optional(fields, m, tilde(s.Dir)), "\t"))
		}
	}
	return errs, warns
}

// tilde shortens a path in the home directory to ~/...
func tilde(path string) string {
	home, err := os.UserHomeDir()
	if err != nil {
		return path
	}
	if rel, err := filepath.Rel(home, path); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return filepath.Join("~", rel)
	}
	return path
}

// unsandboxed is true when the skill has scripts and the sandbox is off.
func unsandboxed(g *config.Global, cfg config.Skill) bool {
	return !g.Sandbox && len(cfg.Scripts.Run) > 0
}

func unsandboxedWarning(s skill.Skill) string {
	return s.Name + ": not sandboxed (sandbox: false)"
}

func yesNo(b bool) string {
	if b {
		return "yes"
	}
	return "no"
}

type lsRow struct {
	schedule, next, status, runs, matrix string
	errs                                 []string // the errors to print below the table
	unsandboxed                          bool
}

func row(g *config.Global, s skill.Skill, now time.Time) lsRow {
	r := lsRow{schedule: "-", next: "-", status: "-", runs: "-", matrix: "-"}
	runs, err := readRuns(s)
	for _, run := range runs {
		if run.err != nil {
			r.errs = append(r.errs, run.name+": run.yaml: "+skillErr(s, run.err))
		}
	}
	if err != nil {
		r.status = "error"
		r.errs = append(r.errs, "runs: "+skillErr(s, err))
	} else if len(runs) > 0 {
		r.status = runs[len(runs)-1].status
		h := summarize(runs)
		r.runs = h.String()
		if h.judged {
			r.matrix = h.matrix.String()
		}
	}
	cfg, err := g.LoadSkill(s.Dir)
	if err != nil {
		r.status = "config error"
		r.errs = append(r.errs, skillErr(s, err))
		return r
	}
	r.unsandboxed = unsandboxed(g, cfg)
	if cfg.Schedule == "" {
		r.schedule = "manual"
	} else {
		r.schedule = cfg.Schedule
		if sched, err := config.ParseSchedule(cfg.Schedule); err == nil {
			r.next = sched.Next(now).Format("2006-01-02 15:04")
		}
	}
	return r
}

// runInfo is what ls shows of one run. A run is seen when it was sent or got Feedback; a silent
// run without Feedback is unseen. err is set when run.yaml can't be read (status unknown).
type runInfo struct {
	name, status   string
	feedback, seen bool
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
		if rec.Status == skill.StatusRunning && (i < len(runs)-1 || !s.Running()) {
			info.status = "interrupted"
		}
		if rec.DeliveryError != "" {
			info.status = "undelivered"
		}
		info.seen = !rec.Silent || info.feedback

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

// serveWarning says when skills have a schedule but no felek serve is running to fire it.
func serveWarning(g *config.Global, skills []skill.Skill) string {
	if held, _ := lockfile.Held(g.ServePID); held {
		return ""
	}
	for _, s := range skills {
		if cfg, err := g.LoadSkill(s.Dir); err == nil && cfg.Schedule != "" {
			return "felek serve is not running: scheduled skills won't run"
		}
	}
	return ""
}

// skillErr is oneLine with paths inside the skill's folder made relative to it.
func skillErr(s skill.Skill, err error) string {
	return strings.ReplaceAll(oneLine(err), s.Dir+string(filepath.Separator), "")
}

func oneLine(err error) string {
	lines := strings.Split(err.Error(), "\n")
	for i, l := range lines {
		lines[i] = strings.Join(strings.Fields(l), " ")
	}
	return strings.Join(slices.DeleteFunc(lines, func(l string) bool { return l == "" }), "; ")
}
