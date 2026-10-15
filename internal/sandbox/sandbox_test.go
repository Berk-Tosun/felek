package sandbox

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func run(t *testing.T, spec Spec, command string) Result {
	t.Helper()
	res, err := Run(context.Background(), spec, command, 10*time.Second, 1<<16)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func TestRunHost(t *testing.T) {
	dir := t.TempDir()
	res := run(t, Spec{Dir: dir, Env: []string{"FOO=bar"}}, `echo "$FOO $PWD"; echo err >&2; exit 3`)
	if res.ExitCode != 3 {
		t.Errorf("exit = %d, want 3", res.ExitCode)
	}
	if res.Stdout != "bar "+dir+"\n" || res.Stderr != "err\n" {
		t.Errorf("stdout = %q, stderr = %q", res.Stdout, res.Stderr)
	}
}

func TestRunTimeoutKillsTree(t *testing.T) {
	start := time.Now()
	res, err := Run(context.Background(), Spec{Dir: t.TempDir()}, "sleep 30 & sleep 30", 200*time.Millisecond, 100)
	if err != nil {
		t.Fatal(err)
	}
	if !res.TimedOut || time.Since(start) > 5*time.Second {
		t.Errorf("res=%+v after %v", res, time.Since(start))
	}
}

func TestRunTruncates(t *testing.T) {
	res, err := Run(context.Background(), Spec{Dir: t.TempDir()}, "yes | head -c 1000", time.Second, 10)
	if err != nil {
		t.Fatal(err)
	}
	if !res.Truncated || !strings.HasPrefix(res.Stdout, "y\ny\ny\ny\ny\n") || !strings.HasSuffix(res.Stdout, "[output truncated at 10 bytes]") {
		t.Errorf("res = %+v", res)
	}
}

func TestRunStderrHasItsOwnCap(t *testing.T) {
	res, err := Run(context.Background(), Spec{Dir: t.TempDir()}, "head -c 1000 /dev/zero | tr '\\0' e >&2", time.Second, 10)
	if err != nil {
		t.Fatal(err)
	}
	if res.Truncated || len(res.Stderr) != 1000 {
		t.Errorf("stderr is capped at MaxStderr, not the stdout limit: truncated=%v len=%d", res.Truncated, len(res.Stderr))
	}
}

func TestHostEnv(t *testing.T) {
	t.Setenv("FELEK_A", "1")
	env, err := HostEnv([]string{"FELEK_A"})
	if err != nil || len(env) != 1 || env[0] != "FELEK_A=1" {
		t.Errorf("env=%v err=%v", env, err)
	}
	if _, err := HostEnv([]string{"FELEK_UNSET_XYZ"}); err == nil {
		t.Error("expected error for unset var")
	}
}

// countIfaces counts non-loopback interfaces in the command's network namespace.
const countIfaces = `echo ifaces=$(tail -n +3 /proc/net/dev | grep -vc '^ *lo:')`

func TestBwrap(t *testing.T) {
	if err := Available(); err != nil {
		t.Skip(err)
	}
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte("hello"), 0o644)
	spec := Spec{Dir: dir, Enabled: true, Env: []string{"KEY=v"}}

	cases := map[string]struct {
		command string
		want    string
	}{
		"reads skill dir":     {"cat SKILL.md", "hello"},
		"skill dir read-only": {"touch x 2>/dev/null && echo writable || echo readonly", "readonly"},
		"private tmp":         {"echo hi > /tmp/f && cat /tmp/f", "hi"},
		"no home":             {"ls " + os.Getenv("HOME") + " 2>/dev/null && echo visible || echo hidden", "hidden"},
		"env passed":          {"echo $KEY", "v"},
		"no network":          {countIfaces, "ifaces=0"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			res := run(t, spec, tc.command)
			if !strings.Contains(res.Stdout, tc.want) {
				t.Errorf("output = %q, want %q (exit %d)", res.Stdout, tc.want, res.ExitCode)
			}
		})
	}

	spec.Network = true
	if res := run(t, spec, countIfaces); strings.Contains(res.Stdout, "ifaces=0") {
		t.Errorf("network: true still has no interfaces: %q", res.Stdout)
	}

	if res := run(t, spec, "cat /etc/resolv.conf >/dev/null && echo dns-config"); !strings.Contains(res.Stdout, "dns-config") {
		t.Errorf("resolv.conf unreadable with network: %q", res.Stdout)
	}

	if _, err := os.Stat(filepath.Join(dir, "x")); err == nil {
		t.Error("sandbox wrote into the skill dir")
	}
}
