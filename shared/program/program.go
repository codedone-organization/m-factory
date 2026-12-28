//go:build darwin || linux

// Package program runs an M-Factory command line program: it sets up signals
// and standard output the same way for every binary and maps a command's
// error to its exit code.
package program

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"
)

// Main runs execute with the process arguments, standard streams and a
// context that is cancelled on interrupt or SIGTERM, and returns its exit
// code. A pipe or socket on stdout or stderr is written through a
// non-blocking duplicate, so a stalled reader cannot block shutdown.
func Main(name string, execute func(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) int) int {
	sigpipe := make(chan os.Signal, 1)
	signal.Notify(sigpipe, syscall.SIGPIPE)
	defer signal.Stop(sigpipe)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	stdout, closeStdout, err := interruptibleOutput(os.Stdout)
	if err != nil {
		fmt.Fprintf(os.Stderr, "%s: prepare stdout: %s\n", name, err)
		return 1
	}
	defer closeStdout()
	stderr, closeStderr, err := interruptibleOutput(os.Stderr)
	if err != nil {
		fmt.Fprintf(os.Stderr, "%s: prepare stderr: %s\n", name, err)
		return 1
	}
	defer closeStderr()

	return execute(ctx, os.Args[1:], os.Stdin, stdout, stderr)
}

// RuntimeError is a failure of the program itself rather than of how it was
// called. It exits 1, where any other error exits 2.
type RuntimeError struct {
	Cause error
}

func (err *RuntimeError) Error() string { return err.Cause.Error() }
func (err *RuntimeError) Unwrap() error { return err.Cause }

// ExitCode prints err to stderr after the program's name and returns the
// exit code for it: 0 for nil, 1 for a RuntimeError and 2 otherwise.
func ExitCode(err error, stderr io.Writer, name string) int {
	if err == nil {
		return 0
	}
	var runtime *RuntimeError
	if errors.As(err, &runtime) {
		fmt.Fprintf(stderr, "%s: %s\n", name, runtime.Error())
		return 1
	}
	fmt.Fprintf(stderr, "%s: %s\n", name, err)
	return 2
}

func interruptibleOutput(file *os.File) (*os.File, func(), error) {
	info, err := file.Stat()
	if err != nil {
		return nil, func() {}, err
	}
	if info.Mode()&(os.ModeNamedPipe|os.ModeSocket) == 0 {
		return file, func() {}, nil
	}
	descriptor, err := syscall.Dup(int(file.Fd()))
	if err != nil {
		return nil, func() {}, err
	}
	syscall.CloseOnExec(descriptor)
	if err := syscall.SetNonblock(descriptor, true); err != nil {
		_ = syscall.Close(descriptor)
		return nil, func() {}, err
	}
	duplicate := os.NewFile(uintptr(descriptor), file.Name())
	if duplicate == nil {
		_ = syscall.Close(descriptor)
		return nil, func() {}, fmt.Errorf("wrap duplicated descriptor")
	}
	return duplicate, func() { _ = duplicate.Close() }, nil
}
