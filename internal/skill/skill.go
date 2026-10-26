// Package skill owns a skill's on-disk layout: SKILL.md, and everything felek keeps under felek/.
package skill

import (
	"cmp"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"

	"github.com/Berk-Tosun/felek/internal/lockfile"
)

// ErrBusy is returned by Lock when another run of the skill is in progress.
var ErrBusy = errors.New("a run is already in progress")

// Skill is a directory holding a SKILL.md.
type Skill struct {
	Name string
	Dir  string
}

// Discover lists the added skills: the symlinks in dir, each resolved to its skill folder.
// Links whose target is gone or has no SKILL.md are left out; Missing lists them.
func Discover(dir string) ([]Skill, error) {
	skills, _, err := scan(dir)
	return skills, err
}

// Missing maps each link in dir that Discover leaves out to its target.
func Missing(dir string) (map[string]string, error) {
	_, missing, err := scan(dir)
	return missing, err
}

func scan(dir string) (skills []Skill, missing map[string]string, err error) {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	missing = map[string]string{}
	for _, e := range entries {
		link := filepath.Join(dir, e.Name())
		target, err := filepath.EvalSymlinks(link)
		if err == nil {
			if _, err = os.Stat(filepath.Join(target, "SKILL.md")); err == nil {
				skills = append(skills, Skill{Name: e.Name(), Dir: target})
				continue
			}
		}
		missing[e.Name()], _ = os.Readlink(link)
	}
	return skills, missing, nil
}

// Open returns the skill in the folder at path, named after the folder.
func Open(path string) (Skill, error) {
	dir, err := filepath.Abs(path)
	if err != nil {
		return Skill{}, err
	}
	if resolved, err := filepath.EvalSymlinks(dir); err == nil {
		dir = resolved
	}
	if _, err := os.Stat(filepath.Join(dir, "SKILL.md")); err != nil {
		return Skill{}, fmt.Errorf("no SKILL.md in %s", dir)
	}
	return Skill{Name: filepath.Base(dir), Dir: dir}, nil
}

// Add links the skill at path into dir, so serve schedules it and collects its feedback.
func Add(dir, path string) (Skill, error) {
	s, err := Open(path)
	if err != nil {
		return Skill{}, err
	}
	link := filepath.Join(dir, s.Name)
	if target, err := os.Readlink(link); err == nil {
		if target == s.Dir {
			return s, nil
		}
		return Skill{}, fmt.Errorf("a skill named %q is already added: %s", s.Name, target)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return Skill{}, err
	}
	return s, os.Symlink(s.Dir, link)
}

// Remove unlinks the named skill from dir. The skill's folder, felek/ included, is untouched.
func Remove(dir, name string) error {
	if name == "" || strings.ContainsAny(name, `/\`) || name == "." || name == ".." {
		return fmt.Errorf("invalid skill name %q", name)
	}
	link := filepath.Join(dir, name)
	if fi, err := os.Lstat(link); err != nil || fi.Mode()&os.ModeSymlink == 0 {
		return fmt.Errorf("no skill named %q is added", name)
	}
	return os.Remove(link)
}

// felekDir is the removable felek/ folder.
func (s Skill) felekDir() string { return filepath.Join(s.Dir, "felek") }

// runsDir holds one folder per run.
func (s Skill) runsDir() string { return filepath.Join(s.felekDir(), "runs") }

// Instructions returns SKILL.md.
func (s Skill) Instructions() (string, error) {
	b, err := os.ReadFile(filepath.Join(s.Dir, "SKILL.md"))
	return string(b), err
}

// Lock takes the run lock, felek/run.lock, without waiting; it is shared across processes
// (e.g. `felek run` while `felek serve` is running).
func (s Skill) Lock() (unlock func(), err error) {
	if err := os.MkdirAll(s.felekDir(), 0o755); err != nil {
		return nil, err
	}
	f, err := lockfile.Lock(s.lockPath())
	if errors.Is(err, lockfile.ErrHeld) {
		return nil, ErrBusy
	}
	if err != nil {
		return nil, err
	}
	return func() { f.Close() }, nil
}

// Running reports whether a run holds the lock right now; an unreadable lock counts as not.
// It writes nothing.
func (s Skill) Running() bool {
	held, _ := lockfile.Held(s.lockPath())
	return held
}

func (s Skill) lockPath() string { return filepath.Join(s.felekDir(), "run.lock") }

// Channel is felek/channel.yaml, written by felek.
type Channel struct {
	TopicID int64 `yaml:"topic_id"`
}

// Channel reads felek/channel.yaml; a zero TopicID means no Channel yet.
func (s Skill) Channel() (Channel, error) {
	var c Channel
	err := readYAML(filepath.Join(s.felekDir(), "channel.yaml"), &c)
	if errors.Is(err, os.ErrNotExist) {
		return Channel{}, nil
	}
	return c, err
}

// SetChannel writes felek/channel.yaml.
func (s Skill) SetChannel(c Channel) error {
	if err := os.MkdirAll(s.felekDir(), 0o755); err != nil {
		return err
	}
	return writeYAML(filepath.Join(s.felekDir(), "channel.yaml"), c)
}

// NewRun creates runs/<YYYYMMDD-HHMM>, adding -2, -3, ... on collision.
func (s Skill) NewRun(now time.Time) (Run, error) {
	if err := os.MkdirAll(s.runsDir(), 0o755); err != nil {
		return Run{}, err
	}
	base := now.Format("20060102-1504")
	for i := 1; ; i++ {
		name := base
		if i > 1 {
			name = fmt.Sprintf("%s-%d", base, i)
		}
		dir := filepath.Join(s.runsDir(), name)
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
	entries, err := os.ReadDir(s.runsDir())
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
		runs[i] = Run{Dir: filepath.Join(s.runsDir(), n)}
	}
	return runs, nil
}

// compareRunNames orders "20260901-0800" < "20260901-0800-2" < "20260901-0800-10": within one
// minute, a longer name has a larger suffix.
func compareRunNames(a, b string) int {
	const stamp = len("20060102-1504")
	return cmp.Or(strings.Compare(a[:min(stamp, len(a))], b[:min(stamp, len(b))]), cmp.Compare(len(a), len(b)), strings.Compare(a, b))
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
	Messages      []int64   `yaml:"messages,flow"`    // delivered Messenger message ids
	Silent        bool      `yaml:"silent,omitempty"` // quiet skill, nothing to report: nothing was sent
	DeliveryError string    `yaml:"delivery_error,omitempty"`
}

// Usage is what a run consumed.
type Usage struct {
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

// Item is one entry of items.yaml, written by a filter skill's run: an Item and the model's
// Verdict on it.
type Item struct {
	N      int    `yaml:"n"`
	Title  string `yaml:"title"`
	URL    string `yaml:"url,omitempty"`
	Keep   bool   `yaml:"keep"`
	Reason string `yaml:"reason"`
}

// Items reads items.yaml; ok is false when the run has none (not a filter run, or it failed
// before the model judged).
func (r Run) Items() (items []Item, ok bool, err error) {
	err = readYAML(filepath.Join(r.Dir, "items.yaml"), &items)
	if errors.Is(err, os.ErrNotExist) {
		return nil, false, nil
	}
	return items, err == nil, err
}

// SetItems writes items.yaml.
func (r Run) SetItems(items []Item) error {
	return writeYAML(filepath.Join(r.Dir, "items.yaml"), items)
}

// Feedback reads feedback.md; "" when there is none.
func (r Run) Feedback() (string, error) {
	b, err := os.ReadFile(filepath.Join(r.Dir, "feedback.md"))
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	return string(b), err
}

// LogPath is run.log.
func (r Run) LogPath() string { return filepath.Join(r.Dir, "run.log") }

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
