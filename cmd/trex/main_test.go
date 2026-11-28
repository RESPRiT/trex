package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/RESPRiT/trex/internal/client"
)

func TestMain(m *testing.M) {
	if os.Getenv("TREX_TEST_MAIN") == "1" {
		os.Args = append([]string{"trex"}, strings.Fields(os.Getenv("TREX_TEST_ARGS"))...)
		main()
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// A bad -prefix fails before trex dials the server, so "new" creates
// nothing. The socket doesn't exist: reaching it would fail differently.
func TestBadPrefixBeforeServer(t *testing.T) {
	sock := filepath.Join(t.TempDir(), "none.sock")
	cmd := exec.Command(os.Args[0])
	cmd.Env = append(os.Environ(), "TREX_TEST_MAIN=1", "TREX_TEST_ARGS=-S "+sock+" -prefix junk new")
	out, err := cmd.CombinedOutput()
	if err == nil {
		t.Fatalf("succeeded: %s", out)
	}
	if got := strings.TrimSpace(string(out)); got != "trex: prefix: unknown key: junk" {
		t.Errorf("output %q", got)
	}
}

// What trex prints, where, and its exit status, for each way Attach can
// end.
func TestAttachResult(t *testing.T) {
	for _, tc := range []struct {
		err      error
		line     string
		toStderr bool
		status   int
	}{
		{nil, "[detached]", false, 0},
		{client.ErrExited, "[exited]", false, 0},
		{fmt.Errorf("wrapped: %w", client.ErrExited), "[exited]", false, 0},
		{errors.New("lost connection to the Rex server: x"), "trex: lost connection to the Rex server: x", true, 1},
		{&client.SignalError{Signal: syscall.SIGHUP}, "[detached]", false, 0},
		{&client.SignalError{Signal: syscall.SIGTERM}, "", false, 143},
		{&client.SignalError{Signal: syscall.SIGINT}, "", false, 130},
		{fmt.Errorf("wrapped: %w", &client.SignalError{Signal: syscall.SIGTERM}), "", false, 143},
		{&client.SignalError{Signal: syscall.SIGUSR1}, "trex: ended by signal: user defined signal 1", true, 1},
	} {
		line, toStderr, status := attachResult(tc.err)
		if line != tc.line || toStderr != tc.toStderr || status != tc.status {
			t.Errorf("attachResult(%v) = %q, %v, %d; want %q, %v, %d", tc.err, line, toStderr, status, tc.line, tc.toStderr, tc.status)
		}
	}
}

// The status for each stop signal, whether Attach returned or trex had
// to exit by itself.
func TestSignalStatus(t *testing.T) {
	for sig, want := range map[os.Signal]int{syscall.SIGHUP: 0, syscall.SIGTERM: 143, syscall.SIGINT: 130, syscall.SIGUSR1: 1} {
		if got := signalStatus(sig); got != want {
			t.Errorf("signalStatus(%v) = %d, want %d", sig, got, want)
		}
	}
}
