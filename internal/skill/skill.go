// Package skill owns a skill's on-disk layout: SKILL.md, and everything felek keeps under felek/.
package skill

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"go.yaml.in/yaml/v3"
)

// ErrBusy is returned by Lock when another run of the skill is in progress.
var ErrBusy = errors.New("a run is already in progress")

// Skill is a directory holding a SKILL.md.
type Skill struct {
	Name string
	Dir  string
}

// Discover lists the skills directly under dir, sorted by name.
func Discover(dir string) ([]Skill, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var skills []Skill
	for _, e := range entries {
		sdir := filepath.Join(dir, e.Name())
		if fi, err := os.Stat(sdir); err != nil || !fi.IsDir() {
			continue
		}
		if _, err := os.Stat(filepath.Join(sdir, "SKILL.md")); err == nil {
			skills = append(skills, Skill{Name: e.Name(), Dir: sdir})
		}
	}
	return skills, nil
}

// Find returns the named skill under dir.
func Find(dir, name string) (Skill, error) {
	if name == "" || strings.ContainsAny(name, `/\`) || name == "." || name == ".." {
		return Skill{}, fmt.Errorf("invalid skill name %q", name)
	}
	s := Skill{Name: name, Dir: filepath.Join(dir, name)}
	if _, err := os.Stat(filepath.Join(s.Dir, "SKILL.md")); err != nil {
		return Skill{}, fmt.Errorf("skill %q: no SKILL.md in %s", name, s.Dir)
	}
	return s, nil
}

// FelekDir is the removable felek/ folder.
func (s Skill) FelekDir() string { return filepath.Join(s.Dir, "felek") }

// RunsDir holds one folder per run.
func (s Skill) RunsDir() string { return filepath.Join(s.FelekDir(), "runs") }

// Instructions returns SKILL.md.
func (s Skill) Instructions() (string, error) {
	b, err := os.ReadFile(filepath.Join(s.Dir, "SKILL.md"))
	return string(b), err
}

// Lock takes an exclusive, non-blocking lock on the felek/ folder, shared across processes
// (e.g. `felek run` while `felek serve` is running). No lock file is created.
func (s Skill) Lock() (unlock func(), err error) {
	if err := os.MkdirAll(s.FelekDir(), 0o755); err != nil {
		return nil, err
	}
	f, err := os.Open(s.FelekDir())
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, ErrBusy
		}
		return nil, err
	}
	return func() { f.Close() }, nil
}

// Channel is felek/channel.yaml, written by felek.
type Channel struct {
	TopicID int64 `yaml:"topic_id"`
}

// Channel reads felek/channel.yaml; a zero TopicID means no Channel yet.
func (s Skill) Channel() (Channel, error) {
	var c Channel
	err := readYAML(filepath.Join(s.FelekDir(), "channel.yaml"), &c)
	if errors.Is(err, os.ErrNotExist) {
		return Channel{}, nil
	}
	return c, err
}

// SetChannel writes felek/channel.yaml.
func (s Skill) SetChannel(c Channel) error {
	if err := os.MkdirAll(s.FelekDir(), 0o755); err != nil {
		return err
	}
	return writeYAML(filepath.Join(s.FelekDir(), "channel.yaml"), c)
}

// NewRun creates runs/<YYYYMMDD-HHMM>, adding -2, -3, ... on collision.
func (s Skill) NewRun(now time.Time) (Run, error) {
	if err := os.MkdirAll(s.RunsDir(), 0o755); err != nil {
		return Run{}, err
	}
	base := now.Format("20060102-1504")
	for i := 1; ; i++ {
		name := base
		if i > 1 {
			name = fmt.Sprintf("%s-%d", base, i)
		}
		dir := filepath.Join(s.RunsDir(), name)
		err := os.Mkdir(dir, 0o755)
		if err == nil {
			return Run{Dir: dir}, nil
		}
		if !errors.Is(err, os.ErrExist) {
			return Run{}, err
		}
	}
}

// Runs lists the skill's runs, oldest first.
func (s Skill) Runs() ([]Run, error) {
	entries, err := os.ReadDir(s.RunsDir())
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var names []string
	for _, e := range entries {
		if e.IsDir() {
			names = append(names, e.Name())
		}
	}
	slices.SortFunc(names, compareRunNames)
	runs := make([]Run, len(names))
	for i, n := range names {
		runs[i] = Run{Dir: filepath.Join(s.RunsDir(), n)}
	}
	return runs, nil
}

// compareRunNames orders "20260901-0800" < "20260901-0800-2" < "20260901-0800-10".
func compareRunNames(a, b string) int {
	ab, an := splitRunName(a)
	bb, bn := splitRunName(b)
	if c := strings.Compare(ab, bb); c != 0 {
		return c
	}
	return an - bn
}

func splitRunName(name string) (string, int) {
	const stamp = len("20060102-1504")
	if len(name) > stamp+1 && name[stamp] == '-' {
		if n, err := strconv.Atoi(name[stamp+1:]); err == nil {
			return name[:stamp], n
		}
	}
	return name, 1
}

// LatestRun returns the most recent run, if any.
func (s Skill) LatestRun() (Run, bool, error) {
	runs, err := s.Runs()
	if err != nil || len(runs) == 0 {
		return Run{}, false, err
	}
	return runs[len(runs)-1], true, nil
}

// RunByMessage returns the run that delivered the given Messenger message id.
func (s Skill) RunByMessage(id int64) (Run, bool, error) {
	runs, err := s.Runs()
	if err != nil {
		return Run{}, false, err
	}
	for _, r := range slices.Backward(runs) {
		rec, err := r.Record()
		if err != nil {
			continue
		}
		if slices.Contains(rec.Messages, id) {
			return r, true, nil
		}
	}
	return Run{}, false, nil
}

// Run is one runs/<name> folder.
type Run struct {
	Dir string
}

// Name is the run's folder name.
func (r Run) Name() string { return filepath.Base(r.Dir) }

// Run statuses.
const (
	StatusRunning = "running"
	StatusOK      = "ok"
	StatusFailed  = "failed"
)

// Record is run.yaml.
type Record struct {
	Skill         string    `yaml:"skill"`
	Trigger       string    `yaml:"trigger"` // schedule | manual
	Status        string    `yaml:"status"`
	Error         string    `yaml:"error,omitempty"`
	Started       time.Time `yaml:"started"`
	Finished      time.Time `yaml:"finished,omitempty"`
	Model         string    `yaml:"model"`
	Sandbox       bool      `yaml:"sandbox"`
	Usage         Usage     `yaml:"usage"`
	Messages      []int64   `yaml:"messages,flow"` // delivered Messenger message ids
	DeliveryError string    `yaml:"delivery_error,omitempty"`
}

// Usage is what a run consumed.
type Usage struct {
	Calls            int `yaml:"calls"`
	PromptTokens     int `yaml:"prompt_tokens"`
	CompletionTokens int `yaml:"completion_tokens"`
	TotalTokens      int `yaml:"total_tokens"`
}

// Record reads run.yaml.
func (r Run) Record() (Record, error) {
	var rec Record
	err := readYAML(filepath.Join(r.Dir, "run.yaml"), &rec)
	return rec, err
}

// SetRecord writes run.yaml.
func (r Run) SetRecord(rec Record) error {
	return writeYAML(filepath.Join(r.Dir, "run.yaml"), rec)
}

// WriteOutput writes output.md.
func (r Run) WriteOutput(text string) error {
	return os.WriteFile(filepath.Join(r.Dir, "output.md"), []byte(text), 0o644)
}

// LogPath is agent.log.
func (r Run) LogPath() string { return filepath.Join(r.Dir, "agent.log") }

// AppendFeedback appends a timestamped entry to feedback.md.
func (r Run) AppendFeedback(at time.Time, text string) error {
	f, err := os.OpenFile(filepath.Join(r.Dir, "feedback.md"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(f, "## %s\n%s\n\n", at.Format("2006-01-02 15:04"), strings.TrimSpace(text))
	return errors.Join(err, f.Close())
}

func readYAML(path string, v any) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if err := yaml.Unmarshal(b, v); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	return nil
}

// writeYAML writes atomically, so readers never see a partial file.
func writeYAML(path string, v any) error {
	b, err := yaml.Marshal(v)
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
