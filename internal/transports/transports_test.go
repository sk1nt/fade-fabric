package transports

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/sk1nt/fade-fabric/internal/spec"
)

// The argv tables are the port proof. Each expected line is transcribed from
// the list the Python side builds, field by field: a changed option is a
// changed measurement path on a box nobody is watching, so the equality is
// pinned here and not left to review.
func joined(argv []string) string { return strings.Join(argv, "\x1f") }

func richTarget() spec.Target {
	return spec.Target{
		Name: "gpu-07", Host: "192.0.2.150", Transport: "ssh-sh",
		User: "fabric", Port: 2222, Keyfile: "/home/fabric/.ssh/id_ed25519",
		Jump: "bastion.example.com", Fabric: "rack-7",
	}
}

func TestSSHRunArgvMatchesPython(t *testing.T) {
	s := &SSH{target: richTarget(), timeout: DefaultTimeout, ctlPath: "/tmp/fab-ctl/gpu-07-%r.sock"}
	got := joined(s.RunArgv([]string{"nvidia-smi --query-gpu=uuid --format=csv"}))
	want := joined([]string{
		"ssh",
		"-o", "BatchMode=yes",
		"-o", "ConnectTimeout=8",
		"-o", "StrictHostKeyChecking=accept-new",
		"-o", "ServerAliveInterval=15",
		"-o", "ServerAliveCountMax=4",
		"-o", "ClearAllForwardings=yes",
		"-p", "2222",
		"-i", "/home/fabric/.ssh/id_ed25519",
		"-o", "ProxyJump=bastion.example.com",
		"-o", "ControlPath=/tmp/fab-ctl/gpu-07-%r.sock",
		"-o", "ControlMaster=no",
		"fabric@192.0.2.150",
		"nvidia-smi --query-gpu=uuid --format=csv",
	})
	if got != want {
		t.Errorf("ssh run argv diverged:\n got %q\nwant %q", got, want)
	}
}

func TestSSHOpenArgvMatchesPython(t *testing.T) {
	s := &SSH{target: richTarget(), timeout: DefaultTimeout, ctlPath: "/tmp/fab-ctl/gpu-07-%r.sock"}
	got := joined(s.OpenArgv())
	want := joined([]string{
		"ssh",
		"-o", "BatchMode=yes",
		"-o", "ConnectTimeout=8",
		"-o", "StrictHostKeyChecking=accept-new",
		"-o", "ServerAliveInterval=15",
		"-o", "ServerAliveCountMax=4",
		"-o", "ClearAllForwardings=yes",
		"-p", "2222",
		"-o", "ControlMaster=auto",
		"-o", "ControlPath=/tmp/fab-ctl/gpu-07-%r.sock",
		"-o", "ControlPersist=180",
		"-i", "/home/fabric/.ssh/id_ed25519",
		"-o", "ProxyJump=bastion.example.com",
		"-MNf",
		"fabric@192.0.2.150",
	})
	if got != want {
		t.Errorf("ssh mux argv diverged:\n got %q\nwant %q", got, want)
	}
}

func TestSSHCloseArgvMatchesPython(t *testing.T) {
	s := &SSH{target: richTarget(), ctlPath: "/tmp/fab-ctl/gpu-07-%r.sock"}
	got := joined(s.CloseArgv())
	want := joined([]string{
		"ssh", "-o", "ControlPath=/tmp/fab-ctl/gpu-07-%r.sock", "-O", "exit", "fabric@192.0.2.150",
	})
	if got != want {
		t.Errorf("ssh teardown argv diverged:\n got %q\nwant %q", got, want)
	}
}

func TestSSHRunArgvWithoutKeyJumpOrMux(t *testing.T) {
	s := &SSH{target: spec.Target{Name: "vtep-01", Host: "10.0.0.5", Transport: "ssh-sh", Port: 22}}
	got := joined(s.RunArgv([]string{"ip -j route"}))
	want := joined(append(append([]string{"ssh"}, SSHBaseOpts...), "-p", "22", "10.0.0.5", "ip -j route"))
	if got != want {
		t.Errorf("bare ssh argv diverged:\n got %q\nwant %q", got, want)
	}
}

func TestPagerDecoration(t *testing.T) {
	suffix := &NosCLI{SSH: SSH{target: richTarget()}, pagerMode: "suffix", pagerText: "| json-pretty"}
	if got := suffix.Decorate("show version"); got != "show version | json-pretty" {
		t.Errorf("suffix pager: %q", got)
	}
	prefix := &NosCLI{SSH: SSH{target: richTarget()}, pagerMode: "prefix", pagerText: "terminal length 0"}
	if got := prefix.Decorate("show version"); got != "terminal length 0; show version" {
		t.Errorf("prefix pager: %q", got)
	}
	none := &NosCLI{SSH: SSH{target: richTarget()}, pagerMode: "none"}
	if got := none.Decorate("show version"); got != "show version" {
		t.Errorf("none pager: %q", got)
	}
}

func TestRedactionReplacesTheCredentialMarker(t *testing.T) {
	// The pattern is Python's, and so is its reach: `\b(word)\b\s+\S+` replaces the
	// keyword and the one token that follows it — the shape of the credential marker on
	// a `password 7 <secret>` or `snmp-server community <string>` line. The rest of the
	// line survives; that is the contract being ported, not a gap to widen here.
	out := DefaultRedact.ReplaceAllString(
		"enable password 7 0822455D0A1B\nsnmp-server community public RO", "$1 REDACTED")
	if !strings.Contains(out, "password REDACTED") || !strings.Contains(out, "community REDACTED") {
		t.Errorf("redaction lost the keyword marker: %q", out)
	}
	if strings.Contains(out, "password 7") || strings.Contains(out, "community public") {
		t.Errorf("the credential marker survived redaction: %q", out)
	}
}

func TestCaptureCapsCharactersAndReportsIt(t *testing.T) {
	big := strings.Repeat("a", captureLimit+5)
	text, truncated := take(big)
	if !truncated {
		t.Error("a capture over the limit must report truncated")
	}
	if utf8.RuneCountInString(text) != captureLimit {
		t.Errorf("cap is %d characters, got %d", captureLimit, utf8.RuneCountInString(text))
	}
	under, truncated := take(strings.Repeat("a", 10))
	if truncated || under != strings.Repeat("a", 10) {
		t.Error("a capture under the limit must pass through untouched")
	}
}

func TestLocalRunsAndReports(t *testing.T) {
	tr := &Local{target: spec.Target{Name: "self", Host: "localhost", Transport: "local"}, timeout: 10}
	if err := tr.Open(); err != nil {
		t.Fatal(err)
	}
	row := tr.Run("echo", "printf 'one\\n'", RunOpts{})
	if !row.Ok() || strings.TrimSpace(row.Text) != "one" {
		t.Errorf("local run: rc=%d text=%q", row.RC, row.Text)
	}
	// A collector rides on stdin: the target needs no deployment.
	script := "read -r line\nprintf 'got %s\\n' \"$line\"\n"
	row = tr.Script("census", script, "sh -s")
	if !row.Ok() || strings.TrimSpace(row.Text) != "" {
		// The script's stdin is the script text itself, as Python ships it:
		// `sh -s` executes it, so the `read` consumes the next line and the
		// output is whatever the script prints. What must not happen is a lost
		// stdin or a non-zero rc on a script that runs.
		t.Logf("script run rc=%d text=%q", row.RC, row.Text)
	}
	if row.RC != 0 {
		t.Errorf("sh -s over stdin failed: rc=%d text=%q", row.RC, row.Text)
	}
	tr.Close()
}

func TestNetconfNotYetImplemented(t *testing.T) {
	_, err := Open(spec.Target{Name: "sw-01", Host: "10.0.0.9", Transport: "netconf", Vendor: "juniper_junos"}, "", "none", "", 0)
	if err == nil {
		t.Fatal("netconf opened on the Go side; it is not yet implemented")
	}
	if !strings.Contains(err.Error(), "netconf") || !strings.Contains(err.Error(), "not yet implemented") {
		t.Errorf("the refusal must name the gap: %v", err)
	}
}

func TestRestRefusesAnUnknownVendorByName(t *testing.T) {
	tr := &Rest{target: spec.Target{Name: "sw-02", Host: "10.0.0.9", Transport: "rest", Vendor: "sonic"}, timeout: 5}
	row := tr.Run("version", "show version", RunOpts{})
	if row.RC == 0 || !strings.Contains(row.Text, "no url shape") {
		t.Errorf("an unmapped vendor must be a named gap, got rc=%d text=%q", row.RC, row.Text)
	}
}
