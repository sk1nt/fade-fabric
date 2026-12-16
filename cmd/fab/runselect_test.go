package main

import (
	"os"
	"path/filepath"
	"testing"
)

// A named run directory ("runner-scratch") sorts after a timestamp runid
// ("runner-131003") by name, so every newest-run selector must compare by
// runid, not by directory name: a leftover --run scratch must not hijack the
// run that map/verify/report continue.
func seedRunTree(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	day := filepath.Join(root, "2026-12-16")
	for _, name := range []string{"runner-131003", "runner-scratch"} {
		dir := filepath.Join(day, name)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		for _, f := range []string{"state.json", "facts.json"} {
			if err := os.WriteFile(filepath.Join(dir, f), []byte("{}"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	return root
}

func TestNewestRunDirIgnoresNamedRuns(t *testing.T) {
	root := seedRunTree(t)
	day, run := newestRunDir(root)
	if day != "2026-12-16" || run != "runner-131003" {
		t.Fatalf("newestRunDir = %q/%q, want 2026-12-16/runner-131003", day, run)
	}
}

func TestNewestRunForIgnoresNamedRuns(t *testing.T) {
	root := seedRunTree(t)
	day, run := newestRunFor(root, "runner")
	if day != "2026-12-16" || run != "131003" {
		t.Fatalf("newestRunFor = %q/%q, want 2026-12-16/131003", day, run)
	}
}

func TestNewestRunForTargetIgnoresNamedRuns(t *testing.T) {
	root := seedRunTree(t)
	day, run := newestRunForTarget(root, "runner")
	if day != "2026-12-16" || run != "131003" {
		t.Fatalf("newestRunForTarget = %q/%q, want 2026-12-16/131003", day, run)
	}
}

func TestDiscoverRunsIgnoresNamedRuns(t *testing.T) {
	root := seedRunTree(t)
	runs := discoverRuns(root)
	got := runs["runner"]
	if filepath.Base(got) != "runner-131003" {
		t.Fatalf("discoverRuns[runner] = %q, want runner-131003", got)
	}
}

func TestRunIDNewer(t *testing.T) {
	cases := []struct {
		a, b string
		want bool
	}{
		{"131003", "130642", true},
		{"130642", "131003", false},
		{"131003", "scratch", true},  // timestamp beats named
		{"scratch", "131003", false}, // named loses to timestamp
		{"scratch", "other", true},   // named compares by name
		{"", "131003", false},
	}
	for _, c := range cases {
		if got := runIDNewer(c.a, c.b); got != c.want {
			t.Errorf("runIDNewer(%q, %q) = %v, want %v", c.a, c.b, got, c.want)
		}
	}
}
