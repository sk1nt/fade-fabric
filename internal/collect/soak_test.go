package collect

// The soak's honesty contract on a box with no GPU: every reading the hardware
// does not answer is a skip or a nil, never a fabricated zero. The fakes stand
// in for nvidia-smi, dmesg and dcgmi on a PATH of their own, so the test never
// sees the host's real telemetry.

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/sk1nt/fade-fabric/internal/spec"
)

// soakTarget is a local-transport target: the soak shells out on this box.
func soakTarget() spec.Target {
	return spec.Target{Name: "soak-test", Host: "localhost", Transport: "local"}
}

// fakeBin writes an executable /bin/sh script into dir.
func fakeBin(t *testing.T, dir, name, body string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte("#!/bin/sh\n"+body), 0o755); err != nil {
		t.Fatalf("write %s: %v", name, err)
	}
	return p
}

// soakPATH returns a PATH of dir alone, with symlinks to the sh, grep and tail
// the soak scripts shell out to. Nothing else — no real nvidia-smi, dmesg,
// journalctl or dcgmi — is reachable.
func soakPATH(t *testing.T, dir string) string {
	t.Helper()
	for _, tool := range []string{"sh", "grep", "tail"} {
		real, err := exec.LookPath(tool)
		if err != nil {
			t.Fatalf("host %s: %v", tool, err)
		}
		if err := os.Symlink(real, filepath.Join(dir, tool)); err != nil {
			t.Fatalf("symlink %s: %v", tool, err)
		}
	}
	return dir
}

const validRow = "GPU-0123456789,45,0x0,50,100.5,1500"

func TestSoakEmptyTelemetryIsSkip(t *testing.T) {
	dir := t.TempDir()
	fakeBin(t, dir, "nvidia-smi", "exit 0\n")
	t.Setenv("PATH", soakPATH(t, dir))

	got := Soak(soakTarget(), 0, 10, "", "", false)
	if got["status"] != "skip" {
		t.Fatalf("status = %v, want skip", got["status"])
	}
	if got["samples"] != 0 {
		t.Fatalf("samples = %v, want 0", got["samples"])
	}
}

func TestSoakUnparseableRowsIsSkip(t *testing.T) {
	dir := t.TempDir()
	// Non-empty output, but no row carries the three cells a sample needs.
	fakeBin(t, dir, "nvidia-smi", "echo 'no devices were found'\n")
	t.Setenv("PATH", soakPATH(t, dir))

	got := Soak(soakTarget(), 0, 10, "", "", false)
	if got["status"] != "skip" {
		t.Fatalf("status = %v, want skip", got["status"])
	}
	if got["reason"] != "no GPU telemetry: nvidia-smi returned no sample rows" {
		t.Fatalf("reason = %v", got["reason"])
	}
	if got["samples"] != 0 {
		t.Fatalf("samples = %v, want 0", got["samples"])
	}
}

func TestSoakNonNumericTempIsNil(t *testing.T) {
	dir := t.TempDir()
	fakeBin(t, dir, "nvidia-smi", "echo 'GPU-0123456789,abc,0x0,50,100.5,1500'\n")
	t.Setenv("PATH", soakPATH(t, dir))

	got := Soak(soakTarget(), 0, 10, "", "", false)
	if got["status"] != "ok" {
		t.Fatalf("status = %v, want ok", got["status"])
	}
	if got["max_gpu_temp_c"] != nil {
		t.Fatalf("max_gpu_temp_c = %v, want nil", got["max_gpu_temp_c"])
	}
}

func TestSoakAbsentDcgmiIsNil(t *testing.T) {
	dir := t.TempDir()
	fakeBin(t, dir, "nvidia-smi", "echo '"+validRow+"'\n")
	t.Setenv("PATH", soakPATH(t, dir))

	got := Soak(soakTarget(), 0, 10, "", "", true)
	if got["status"] != "ok" {
		t.Fatalf("status = %v, want ok", got["status"])
	}
	if got["dcgmi_diag_pass"] != nil {
		t.Fatalf("dcgmi_diag_pass = %v, want nil when dcgmi is absent", got["dcgmi_diag_pass"])
	}
}

func TestSoakXidCount(t *testing.T) {
	t.Run("readable log with zero xids", func(t *testing.T) {
		dir := t.TempDir()
		fakeBin(t, dir, "nvidia-smi", "echo '"+validRow+"'\n")
		fakeBin(t, dir, "dmesg", "echo '[   12.34] kernel: boot'\nexit 0\n")
		t.Setenv("PATH", soakPATH(t, dir))

		got := Soak(soakTarget(), 0, 10, "", "", false)
		if got["xid_count"] != 0 {
			t.Fatalf("xid_count = %v, want 0", got["xid_count"])
		}
	})
	t.Run("unreadable log is nil", func(t *testing.T) {
		dir := t.TempDir()
		fakeBin(t, dir, "nvidia-smi", "echo '"+validRow+"'\n")
		fakeBin(t, dir, "dmesg", "exit 1\n")
		t.Setenv("PATH", soakPATH(t, dir))

		got := Soak(soakTarget(), 0, 10, "", "", false)
		if got["xid_count"] != nil {
			t.Fatalf("xid_count = %v, want nil when the log is unreadable", got["xid_count"])
		}
	})
}
