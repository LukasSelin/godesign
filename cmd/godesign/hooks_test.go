package main

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// stubGodesign stands in for the godesign on PATH that the plugin's hooks run.
// It writes down how conform was called, prints the findings it was given, and
// exits with the status it was given.
const stubGodesign = `#!/bin/sh
case "$1" in
spec) printf '%%s\n' '%[1]s' ;;
conform)
	printf '%%s\n' "$*" >>'%[2]s'
	printf '%%s' '%[3]s'
	exit %[4]d
	;;
esac
`

// TestConformCheckHook runs the hook script itself. macOS has bash 3.2, where
// some of what later versions accept is an error under set -u, and a script
// that dies there exits 1, which is also how conform reports findings.
func TestConformCheckHook(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the stub godesign is a shell script")
	}
	script, err := filepath.Abs("../../plugin/hooks/conform-check.sh")
	if err != nil {
		t.Fatal(err)
	}
	const finding = "error: unplanned-type: type :store.Memo is new, and no plan names it"

	for _, tt := range []struct {
		name, base string
		findings   string
		status     int
		wantArgs   string
		wantExit   int
	}{
		{name: "no base, no findings", wantArgs: "conform -fail-on warning -seen "},
		{name: "a base, no findings", base: "HEAD", wantArgs: "conform -base HEAD -fail-on warning -seen "},
		{name: "no base, a finding", findings: finding, status: exitFailed,
			wantArgs: "conform -fail-on warning -seen ", wantExit: 2},
	} {
		t.Run(tt.name, func(t *testing.T) {
			dir := storeRepo(t)
			onMain(t, dir)
			bin, calls := t.TempDir(), filepath.Join(t.TempDir(), "calls")
			stub := fmt.Sprintf(stubGodesign, t.TempDir(), calls, tt.findings, tt.status)
			if err := os.WriteFile(filepath.Join(bin, "godesign"), []byte(stub), 0o755); err != nil {
				t.Fatal(err)
			}
			t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
			t.Setenv("TMPDIR", t.TempDir())
			t.Setenv("CLAUDE_PROJECT_DIR", dir)
			// Setenv first, so that the value is put back after the test.
			t.Setenv("GODESIGN_DESIGN_BASE", tt.base)
			if tt.base == "" {
				os.Unsetenv("GODESIGN_DESIGN_BASE")
			}

			stderr, exit := runHook(t, script, `{"session_id": "s1"}`)
			if exit != tt.wantExit {
				t.Errorf("exit = %d, want %d", exit, tt.wantExit)
			}
			if tt.findings == "" && stderr != "" {
				t.Errorf("nothing was found, so stderr should be empty:\n%s", stderr)
			}
			if !strings.Contains(stderr, tt.findings) {
				t.Errorf("stderr should contain %q:\n%s", tt.findings, stderr)
			}
			got, err := os.ReadFile(calls)
			if err != nil {
				t.Fatalf("the hook never ran godesign conform: %v\n%s", err, stderr)
			}
			if !strings.HasPrefix(string(got), tt.wantArgs) || strings.Count(string(got), "\n") != 1 {
				t.Errorf("godesign was called with %q, want one call starting %q", got, tt.wantArgs)
			}
		})
	}
}

// runHook runs a hook script with a payload on stdin, as Claude Code does, and
// returns what it wrote to stderr and its exit status.
func runHook(t *testing.T, script, payload string) (string, int) {
	t.Helper()
	bash := "bash"
	if runtime.GOOS == "darwin" {
		// The bash every Mac has, rather than a newer one installed beside it.
		bash = "/bin/bash"
	}
	cmd := exec.Command(bash, script)
	cmd.Stdin = strings.NewReader(payload)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	err := cmd.Run()
	var exit *exec.ExitError
	if err != nil && !errors.As(err, &exit) {
		t.Fatal(err)
	}
	return stderr.String(), cmd.ProcessState.ExitCode()
}
