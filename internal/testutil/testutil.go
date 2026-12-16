// Package testutil holds the fixture plumbing the package tests repeat:
// write-and-read JSON artifacts, and run a built binary capturing its streams
// and exit code. Tests may import it without creating an internal cycle.
package testutil

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sk1nt/fade-fabric/internal/artifact"
)

// WriteJSON encodes v with artifact.Encode and writes it to path, creating
// parent directories. It fails the test on any error.
func WriteJSON(t *testing.T, path string, v any) {
	t.Helper()
	b, err := artifact.Encode(v)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, b, 0o644); err != nil {
		t.Fatal(err)
	}
}

// MustRead returns path's bytes, failing the test if it cannot be read.
func MustRead(t *testing.T, path string) []byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// ReadJSON decodes path as a JSON object, failing the test on any error.
func ReadJSON(t *testing.T, path string) map[string]any {
	t.Helper()
	v, err := artifact.Read(path)
	if err != nil {
		t.Fatalf("reading %s: %v", path, err)
	}
	m, ok := v.(map[string]any)
	if !ok {
		t.Fatalf("parsing %s: not a JSON object", path)
	}
	return m
}

// Run executes bin with dir as the working directory, capturing stdout,
// stderr and the exit code. A non-ExitError failure fails the test.
func Run(t *testing.T, bin, dir string, args ...string) (string, string, int) {
	t.Helper()
	cmd := exec.Command(bin, args...)
	cmd.Dir = dir
	var stdout, stderr strings.Builder
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	code := 0
	if err != nil {
		ee, ok := err.(*exec.ExitError)
		if !ok {
			t.Fatalf("%s %s: %v", bin, strings.Join(args, " "), err)
		}
		code = ee.ExitCode()
	}
	return stdout.String(), stderr.String(), code
}
