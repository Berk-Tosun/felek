package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Berk-Tosun/felek/internal/sandbox"
)

// Tool limits.
const (
	ExecTimeout   = 2 * time.Minute
	MaxExecOutput = 64 << 10
	MaxFileSize   = 256 << 10
)

// ReadFile reads a file, or lists a directory, inside dir. Paths may not escape dir.
func ReadFile(dir string) Tool {
	return Tool{
		Name:        "read_file",
		Description: "Read a text file, or list a directory, in the skill directory. Paths are relative to the skill directory. Past runs are in felek/runs/.",
		Parameters:  json.RawMessage(`{"type":"object","properties":{"path":{"type":"string","description":"Path relative to the skill directory"}},"required":["path"]}`),
		Call: func(_ context.Context, raw json.RawMessage) string {
			var args struct{ Path string }
			if err := json.Unmarshal(raw, &args); err != nil {
				return "error: " + err.Error()
			}
			out, err := readInside(dir, args.Path)
			if err != nil {
				return "error: " + err.Error()
			}
			return out
		},
	}
}

func readInside(dir, rel string) (string, error) {
	root, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return "", err
	}
	if filepath.IsAbs(rel) {
		// Accept absolute paths inside the skill dir, as exec reports them that way.
		if r, err := filepath.Rel(dir, rel); err == nil {
			rel = r
		}
	}
	path, err := filepath.EvalSymlinks(filepath.Join(root, rel))
	if err != nil {
		return "", fmt.Errorf("%s: not found", rel)
	}
	if path != root && !strings.HasPrefix(path, root+string(filepath.Separator)) {
		return "", fmt.Errorf("%s: outside the skill directory", rel)
	}

	fi, err := os.Stat(path)
	if err != nil {
		return "", err
	}
	if fi.IsDir() {
		entries, err := os.ReadDir(path)
		if err != nil {
			return "", err
		}
		var b strings.Builder
		for _, e := range entries {
			b.WriteString(e.Name())
			if e.IsDir() {
				b.WriteString("/")
			}
			b.WriteString("\n")
		}
		if b.Len() == 0 {
			return "(empty directory)", nil
		}
		return b.String(), nil
	}

	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	buf := make([]byte, MaxFileSize+1)
	n, err := io.ReadFull(f, buf)
	if err != nil && err != io.EOF && err != io.ErrUnexpectedEOF {
		return "", err
	}
	out := strings.ToValidUTF8(string(buf[:min(n, MaxFileSize)]), "�")
	if n > MaxFileSize {
		out += fmt.Sprintf("\n[truncated at %d bytes of %d]", MaxFileSize, fi.Size())
	}
	return out, nil
}

// Exec runs a shell command per spec (sandboxed unless disabled), from the skill directory.
func Exec(spec sandbox.Spec) Tool {
	return Tool{
		Name:        "exec",
		Description: fmt.Sprintf("Run a shell command with `sh -c` in the skill directory (read-only; /tmp is writable). Times out after %s. Returns combined stdout/stderr and the exit code.", ExecTimeout),
		Parameters:  json.RawMessage(`{"type":"object","properties":{"command":{"type":"string"}},"required":["command"]}`),
		Call: func(ctx context.Context, raw json.RawMessage) string {
			var args struct{ Command string }
			if err := json.Unmarshal(raw, &args); err != nil {
				return "error: " + err.Error()
			}
			if strings.TrimSpace(args.Command) == "" {
				return "error: empty command"
			}
			res, err := sandbox.Run(ctx, spec, args.Command, ExecTimeout, MaxExecOutput)
			if err != nil {
				return "error: " + err.Error()
			}
			status := fmt.Sprintf("[exit code %d]", res.ExitCode)
			if res.TimedOut {
				status = fmt.Sprintf("[killed: timed out after %s]", ExecTimeout)
			}
			return res.Output + "\n" + status
		},
	}
}
