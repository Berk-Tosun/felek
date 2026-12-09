// Package sandbox runs shell commands for a skill, isolated with bubblewrap (bwrap) on Linux.
//
// Inside the sandbox: the skill dir is read-only and the working directory, /tmp is private,
// system dirs are read-only, $HOME is absent, and the network is off unless enabled.
package sandbox

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

// Path is the PATH inside the sandbox.
const Path = "/usr/local/bin:/usr/bin:/bin:/usr/local/sbin:/usr/sbin:/sbin"

// systemDirs are bound read-only when present.
var systemDirs = []string{"/usr", "/bin", "/sbin", "/lib", "/lib32", "/lib64", "/libx32", "/etc", "/opt", "/nix", "/run/current-system"}

// Spec describes where and how a command runs.
type Spec struct {
	Dir     string   // skill dir: working directory, read-only inside the sandbox
	Enabled bool     // false runs the command directly on the host
	Network bool     // sandbox only; the host always has network
	Env     []string // KEY=VALUE pairs passed through, besides PATH, HOME and LANG
}

// Result of one command. Each stream is cut at the output limit.
type Result struct {
	Stdout    string
	Stderr    string
	Truncated bool // stdout exceeded the output limit
	ExitCode  int
	TimedOut  bool
}

// Available reports whether bwrap can be used.
func Available() error {
	if _, err := exec.LookPath("bwrap"); err != nil {
		return errors.New("bwrap not found: install bubblewrap, or set `sandbox: false` in the global config")
	}
	return nil
}

// MaxStderr is how much stderr a command keeps; it only goes to run.log, so it is capped to
// stop a runaway command, never to fail it.
const MaxStderr = 1 << 20

// Run executes command with `sh -c`, killing it and its children after timeout.
// Stdout beyond maxOutput bytes and stderr beyond MaxStderr bytes are dropped.
func Run(ctx context.Context, spec Spec, command string, timeout time.Duration, maxOutput int) (Result, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	cmd := exec.CommandContext(ctx, "sh", "-c", command)
	if spec.Enabled {
		cmd = exec.CommandContext(ctx, "bwrap", append(bwrapArgs(spec), "sh", "-c", command)...)
	}
	cmd.Dir = spec.Dir
	cmd.Env = append([]string{"PATH=" + Path, "HOME=/tmp", "LANG=C.UTF-8"}, spec.Env...)
	cmd.Stdin = nil
	stdout, stderr := &capped{max: maxOutput}, &capped{max: MaxStderr}
	cmd.Stdout, cmd.Stderr = stdout, stderr
	// Own process group, so a timeout kills the whole tree, not just sh.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = time.Second

	err := cmd.Run()
	res := Result{
		Stdout:    stdout.String(),
		Stderr:    stderr.String(),
		Truncated: stdout.truncated,
		TimedOut:  errors.Is(ctx.Err(), context.DeadlineExceeded),
	}
	var exitErr *exec.ExitError
	switch {
	case err == nil:
	case errors.As(err, &exitErr):
		res.ExitCode = exitErr.ExitCode()
	case res.TimedOut:
		res.ExitCode = -1
	default:
		return res, fmt.Errorf("sandbox: %w", err)
	}
	return res, nil
}

func bwrapArgs(spec Spec) []string {
	args := []string{"--die-with-parent", "--new-session", "--unshare-all"}
	if spec.Network {
		args = append(args, "--share-net")
	}
	for _, d := range systemDirs {
		args = append(args, "--ro-bind-try", d, d)
	}
	if spec.Network {
		// /etc/resolv.conf is often a symlink (systemd-resolved, WSL); bind its target in place.
		if real, err := filepath.EvalSymlinks("/etc/resolv.conf"); err == nil && real != "/etc/resolv.conf" {
			args = append(args, "--ro-bind-try", real, real)
		}
	}
	return append(args,
		"--proc", "/proc",
		"--dev", "/dev",
		"--tmpfs", "/tmp",
		"--ro-bind", spec.Dir, spec.Dir,
		"--chdir", spec.Dir,
	)
}

// capped keeps the first max bytes.
type capped struct {
	buf       bytes.Buffer
	max       int
	truncated bool
}

func (c *capped) Write(p []byte) (int, error) {
	if room := c.max - c.buf.Len(); room < len(p) {
		c.buf.Write(p[:max(room, 0)])
		c.truncated = true
	} else {
		c.buf.Write(p)
	}
	return len(p), nil
}

func (c *capped) String() string {
	s := strings.ToValidUTF8(c.buf.String(), "")
	if c.truncated {
		s += fmt.Sprintf("\n[output truncated at %d bytes]", c.max)
	}
	return s
}

// HostEnv returns KEY=VALUE for each named variable, failing on any that is unset.
func HostEnv(names []string) ([]string, error) {
	var env, missing []string
	for _, n := range names {
		v, ok := os.LookupEnv(n)
		if !ok {
			missing = append(missing, n)
			continue
		}
		env = append(env, n+"="+v)
	}
	if len(missing) > 0 {
		return nil, fmt.Errorf("env not set: %s (a running felek serve sees new env vars only after a restart)", strings.Join(missing, ", "))
	}
	return env, nil
}
