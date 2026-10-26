package lockfile

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestLock(t *testing.T) {
	path := filepath.Join(t.TempDir(), "x.lock")
	if held, err := Held(path); held || err != nil {
		t.Fatalf("Held before Lock = %v, %v", held, err)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("Held created the file: %v", err)
	}

	f, err := Lock(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Lock(path); !errors.Is(err, ErrHeld) {
		t.Errorf("second Lock: %v, want ErrHeld", err)
	}
	if held, err := Held(path); !held || err != nil {
		t.Errorf("Held while locked = %v, %v", held, err)
	}

	f.Close() // the file stays; the lock is gone
	if held, err := Held(path); held || err != nil {
		t.Errorf("Held after close = %v, %v", held, err)
	}
	f, err = Lock(path)
	if err != nil {
		t.Errorf("Lock after close: %v", err)
	}
	f.Close()
}
