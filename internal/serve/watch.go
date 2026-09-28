package serve

import (
	"context"
	"path/filepath"
	"time"

	"github.com/fsnotify/fsnotify"
)

const debounce = 300 * time.Millisecond

// watch reloads config when the global config, the set of skills, a SKILL.md presence or a
// felek/config.yaml changes. fsnotify is not recursive, so the watched set is refreshed after
// each reload.
func (s *Server) watch(ctx context.Context) error {
	w, err := fsnotify.NewWatcher()
	if err != nil {
		return err
	}
	defer w.Close()
	s.rewatch(w)

	var timer <-chan time.Time
	for {
		select {
		case <-ctx.Done():
			return nil
		case err := <-w.Errors:
			s.log.Warn("watching config", "err", err)
		case ev := <-w.Events:
			if s.relevant(ev) {
				timer = time.After(debounce)
			}
		case <-timer:
			timer = nil
			s.reload()
			s.rewatch(w)
		}
	}
}

// watchedDirs are the directories whose entries can change the loaded config.
func (s *Server) watchedDirs() []string {
	st := s.current()
	dirs := []string{filepath.Dir(s.configPath), st.Global.SkillsDir}
	for _, sk := range st.Skills {
		dirs = append(dirs, sk.Dir, sk.FelekDir())
	}
	return dirs
}

func (s *Server) rewatch(w *fsnotify.Watcher) {
	for _, d := range w.WatchList() {
		w.Remove(d)
	}
	for _, d := range s.watchedDirs() {
		w.Add(d) // a missing felek/ dir is fine: the skill dir watch sees it appear
	}
}

func (s *Server) relevant(ev fsnotify.Event) bool {
	if ev.Op == fsnotify.Chmod {
		return false
	}
	dir, base := filepath.Dir(ev.Name), filepath.Base(ev.Name)
	st := s.current()
	switch {
	case ev.Name == s.configPath:
		return true
	case dir == st.Global.SkillsDir:
		return true // a skill added, removed or renamed
	case base == "SKILL.md" || base == "felek":
		return true
	case base == "config.yaml" && filepath.Base(dir) == "felek":
		return true
	}
	return false
}
