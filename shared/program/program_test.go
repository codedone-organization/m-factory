//go:build darwin || linux

package program

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"testing"
)

func TestExitCode(t *testing.T) {
	for _, test := range []struct {
		err    error
		code   int
		stderr string
	}{
		{nil, 0, ""},
		{&RuntimeError{Cause: errors.New("not ready")}, 1, "m-runner: not ready\n"},
		{fmt.Errorf("start: %w", &RuntimeError{Cause: errors.New("disk full")}), 1, "m-runner: disk full\n"},
		{errors.New("unknown flag"), 2, "m-runner: unknown flag\n"},
	} {
		var stderr bytes.Buffer
		if code := ExitCode(test.err, &stderr, "m-runner"); code != test.code || stderr.String() != test.stderr {
			t.Errorf("ExitCode(%v) = %d, stderr %q; want %d, %q", test.err, code, stderr.String(), test.code, test.stderr)
		}
	}
}

func TestInterruptibleOutputRegularFilePassesThrough(t *testing.T) {
	f, err := os.CreateTemp(t.TempDir(), "out-*")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()

	got, cleanup, err := interruptibleOutput(f)
	if err != nil {
		t.Fatalf("interruptibleOutput(regular file): %v", err)
	}
	defer cleanup()
	if got != f {
		t.Fatalf("expected regular file to pass through unchanged, got %p vs %p", got, f)
	}
}

func TestInterruptibleOutputPipeDuplicatesAndCleansUp(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()

	got, cleanup, err := interruptibleOutput(w)
	if err != nil {
		t.Fatalf("interruptibleOutput(pipe): %v", err)
	}
	if got == w {
		cleanup()
		t.Fatal("expected pipe to be duplicated to a separate *os.File")
	}
	if _, err := got.WriteString("hello"); err != nil {
		cleanup()
		t.Fatalf("write duplicated pipe: %v", err)
	}
	cleanup()
	_ = w.Close()

	body, err := io.ReadAll(r)
	if err != nil {
		t.Fatalf("read pipe: %v", err)
	}
	if string(body) != "hello" {
		t.Fatalf("pipe body = %q, want %q", string(body), "hello")
	}
}

func TestInterruptibleOutputClosedFileErrors(t *testing.T) {
	f, err := os.CreateTemp(t.TempDir(), "closed-*")
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	if _, cleanup, err := interruptibleOutput(f); err == nil {
		cleanup()
		t.Fatal("expected error for closed file")
	}
}
