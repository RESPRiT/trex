package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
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
