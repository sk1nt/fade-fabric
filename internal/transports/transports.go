// Package transports is how a question reaches a fabric member.
//
// The port is argv-for-argv: every command line here is the list Python builds,
// in the same order, because a silent option change is a changed measurement
// path on a switch you cannot watch. Two rules carry over unchanged:
//
//   - Nothing here mutates a target. There is no code path that writes.
//   - One SSH connection per target: the `-M` mux is opened once and every
//     probe reuses it, so forty probes cost one authentication.
//
// The capture cap (262_144 characters, `truncated` recorded) and the redaction
// of secret-bearing lines are the artifact contract: a captured banner is
// committed, and a committed password is a leaked password.
package transports

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/sk1nt/fade-fabric/internal/spec"
)

// DefaultTimeout is the per-command budget, seconds.
const DefaultTimeout = 30

// captureLimit is the per-command byte budget, in characters, matching
// Python's `_capture`.
const captureLimit = 262144

// SSHBaseOpts are the ssh options every invocation carries: no prompts, a short
// connect timeout, a host key accepted on first contact, and liveness so a dead
// tunnel is noticed before a probe hangs.
var SSHBaseOpts = []string{
	"-o", "BatchMode=yes",
	"-o", "ConnectTimeout=8",
	"-o", "StrictHostKeyChecking=accept-new",
	"-o", "ServerAliveInterval=15",
	"-o", "ServerAliveCountMax=4",
	"-o", "ClearAllForwardings=yes",
}

// DefaultRedact is the pattern applied to the output of any command a template
// marks `"redact"`. The template's own pattern text is a flag, exactly as in
// Python, which calls `redact(text)` with the default; what ships in a template
// is the intent, what runs is this regex.
var DefaultRedact = regexp.MustCompile(`(?i)\b(password|passwd|secret|community|key|token|shared-secret)\b\s+\S+`)

// Exec is one command, its result, and the fact that it ran.
type Exec struct {
	Name      string
	Cmd       string
	RC        int
	Text      string
	MS        int64
	Transport string
	Truncated bool
	Redacted  bool
}

// Ok is rc 0 with a non-empty body: an empty stdout is not a measurement.
func (e Exec) Ok() bool { return e.RC == 0 && strings.TrimSpace(e.Text) != "" }

// ToDict is the run.json row, the same keys Python writes.
func (e Exec) ToDict() map[string]any {
	return map[string]any{
		"name":      e.Name,
		"cmd":       e.Cmd,
		"rc":        e.RC,
		"ms":        int(e.MS),
		"ok":        e.Ok(),
		"transport": e.Transport,
		"truncated": e.Truncated,
		"redacted":  e.Redacted,
		"bytes":     len([]rune(e.Text)),
	}
}

// RunOpts carry the two things a call may ask for: a stdin body (the collector
// script) and redaction of the reply.
type RunOpts struct {
	Stdin  string
	Redact bool
}

// Transport runs commands on one target.
type Transport interface {
	Kind() string
	Open() error
	Run(name, cmd string, opts RunOpts) Exec
	Script(name, text, argv string) Exec
	Close()
}

// ctlPathFor is the mux socket path, `%r` is ssh's master-slot token.
func ctlPathFor(t spec.Target, ctlDir string) string {
	if ctlDir == "" {
		return ""
	}
	if t.Transport != "ssh-sh" && t.Transport != "nos-cli" {
		return ""
	}
	return filepath.Join(ctlDir, t.Name+"-%r.sock")
}

// Open builds and opens the transport for a target. The caller owns Close.
func Open(t spec.Target, ctlDir, pagerMode, pagerText string, timeout int) (Transport, error) {
	if timeout <= 0 {
		timeout = DefaultTimeout
	}
	ctlPath := ctlPathFor(t, ctlDir)
	var tr Transport
	switch t.Transport {
	case "local":
		tr = &Local{target: t, timeout: timeout}
	case "ssh-sh":
		tr = &SSH{target: t, timeout: timeout, ctlPath: ctlPath}
	case "nos-cli":
		tr = &NosCLI{SSH: SSH{target: t, timeout: timeout, ctlPath: ctlPath}, pagerMode: pagerMode, pagerText: pagerText}
	case "rest":
		tr = &Rest{target: t, timeout: timeout}
	case "netconf":
		return nil, fmt.Errorf(
			"%s: netconf transport is not yet implemented in fab (requires an SSH netconf subsystem client)", t.Name)
	default:
		return nil, &spec.Error{Msg: fmt.Sprintf("%s: no transport for %q", t.Name, t.Transport)}
	}
	if err := tr.Open(); err != nil {
		return nil, err
	}
	return tr, nil
}

// Local runs on the box that started the run: dev, CI, the self-census.
type Local struct {
	target  spec.Target
	timeout int
}

func (l *Local) Kind() string { return "local" }

func (l *Local) Open() error { return nil }

func (l *Local) Run(name, cmd string, opts RunOpts) Exec {
	return l.exec(name, cmd, []string{"sh", "-c", cmd}, opts)
}

func (l *Local) Script(name, text, argv string) Exec {
	return l.Run(name, argv, RunOpts{Stdin: text})
}

func (l *Local) Close() {}

func (l *Local) exec(name, cmd string, argv []string, opts RunOpts) Exec {
	start := time.Now()
	rc, out, _ := runProcess(l.timeout, argv, opts.Stdin)
	return capture(l.Kind(), name, cmd, rc, out, start, opts)
}

// SSH is ssh-sh: a POSIX shell on the far side, so the whole no-install
// collector runs over stdin.
type SSH struct {
	target   spec.Target
	timeout  int
	ctlPath  string
	started  bool
	closedAt bool
}

func (s *SSH) Kind() string { return "ssh-sh" }

// RunArgv is the exec command line: base options, port, key, jump, then the
// mux socket, then the destination and the remote command.
func (s *SSH) RunArgv(remote []string) []string {
	t := s.target
	argv := append([]string{"ssh"}, SSHBaseOpts...)
	argv = append(argv, "-p", fmt.Sprint(t.Port))
	if t.Keyfile != "" {
		argv = append(argv, "-i", t.Keyfile)
	}
	if t.Jump != "" {
		argv = append(argv, "-o", "ProxyJump="+t.Jump)
	}
	if s.ctlPath != "" {
		argv = append(argv, "-o", "ControlPath="+s.ctlPath, "-o", "ControlMaster=no")
	}
	argv = append(argv, t.SSHDestination())
	return append(argv, remote...)
}

// OpenArgv is the mux bootstrap: master auto, the socket, persist so a
// connection outlives the command that opened it, then -MNf.
func (s *SSH) OpenArgv() []string {
	t := s.target
	argv := append([]string{"ssh"}, SSHBaseOpts...)
	argv = append(argv,
		"-p", fmt.Sprint(t.Port),
		"-o", "ControlMaster=auto",
		"-o", "ControlPath="+s.ctlPath,
		"-o", "ControlPersist=180",
	)
	if t.Keyfile != "" {
		argv = append(argv, "-i", t.Keyfile)
	}
	if t.Jump != "" {
		argv = append(argv, "-o", "ProxyJump="+t.Jump)
	}
	return append(argv, "-MNf", t.SSHDestination())
}

// CloseArgv tears the mux down.
func (s *SSH) CloseArgv() []string {
	return []string{
		"ssh",
		"-o", "ControlPath=" + s.ctlPath,
		"-O", "exit",
		s.target.SSHDestination(),
	}
}

func (s *SSH) Open() error {
	if _, err := exec.LookPath("ssh"); err != nil {
		return fmt.Errorf("ssh binary absent on the control plane")
	}
	if s.ctlPath == "" {
		return nil
	}
	s.started = true
	// The mux bootstrap is best effort, as in Python: the first real command
	// re-establishes it on demand, and a failure here is not an outage.
	runProcess(s.timeout, s.OpenArgv(), "")
	return nil
}

func (s *SSH) Run(name, cmd string, opts RunOpts) Exec {
	start := time.Now()
	rc, out, _ := runProcess(s.timeout, s.RunArgv([]string{cmd}), opts.Stdin)
	return capture(s.Kind(), name, cmd, rc, out, start, opts)
}

// Script pipes the collector over stdin: zero deployment on the target.
func (s *SSH) Script(name, text, argv string) Exec {
	return s.Run(name, argv, RunOpts{Stdin: text})
}

func (s *SSH) Close() {
	if s.ctlPath != "" {
		s.closedAt = true
		// A teardown that fails leaves a socket that expires with ControlPersist.
		runProcess(10, s.CloseArgv(), "")
	}
}

// NosCLI is a vendor CLI over one SSH exec channel. `pager_off` is applied per
// command: a `|`-suffix is the only form that survives a fresh exec channel; a
// command form is chained with `;` and is best effort, because a non-interactive
// exec channel has no session state to keep it in.
type NosCLI struct {
	SSH
	pagerMode string
	pagerText string
}

func (n *NosCLI) Kind() string { return "nos-cli" }

// Decorate applies the pager style to one command.
func (n *NosCLI) Decorate(cmd string) string {
	switch n.pagerMode {
	case "suffix":
		return cmd + " " + n.pagerText
	case "prefix":
		return n.pagerText + "; " + cmd
	default:
		return cmd
	}
}

func (n *NosCLI) Run(name, cmd string, opts RunOpts) Exec {
	return n.SSH.Run(name, n.Decorate(cmd), opts)
}

func (n *NosCLI) Script(name, text, argv string) Exec {
	return n.SSH.Script(name, text, argv)
}

// Rest is the HTTPS command-api via curl: EOS `command-api`, RouterOS
// `/rest/...`. Credentials come from the environment only,
// `FABRIC_<NAME>_PASSWORD`; a missing credential is a skip-shaped Exec, not a
// guess.
type Rest struct {
	target  spec.Target
	timeout int
}

func (r *Rest) Kind() string { return "rest" }

func (r *Rest) Open() error { return nil }

func (r *Rest) Close() {}

func (r *Rest) Run(name, cmd string, opts RunOpts) Exec {
	if _, err := exec.LookPath("curl"); err != nil {
		return Exec{Name: name, Cmd: cmd, RC: 127, Text: "curl absent on the control plane", Transport: r.Kind()}
	}
	t := r.target
	password := credential(t)
	var argv []string
	switch t.Vendor {
	case "mikrotik_routeros":
		url := fmt.Sprintf("https://%s/rest%s", t.Host, cmd)
		argv = []string{"curl", "-sS", "-k", "-m", fmt.Sprint(r.timeout),
			"-u", fmt.Sprintf("%s:%s", userOrDefault(t), password), url}
	case "eos":
		url := fmt.Sprintf("https://%s/command-api", t.Host)
		payload := fmt.Sprintf(`{"format": "json", "version": 1, "cmds": [%s]}`, quoteJSON(cmd))
		argv = []string{"curl", "-sS", "-k", "-m", fmt.Sprint(r.timeout),
			"-u", fmt.Sprintf("%s:%s", userOrDefault(t), password),
			"-H", "content-type: application/json", "-d", payload, url}
	default:
		return Exec{
			Name: name, Cmd: cmd, RC: 127, Transport: r.Kind(),
			Text: fmt.Sprintf("rest transport has no url shape for vendor %q", t.Vendor),
		}
	}
	start := time.Now()
	rc, out, _ := runProcess(r.timeout+5, argv, "")
	return capture(r.Kind(), name, cmd, rc, out, start, opts)
}

func (r *Rest) Script(name, text, argv string) Exec {
	return Exec{
		Name: name, Cmd: argv, RC: 127, Transport: r.Kind(),
		Text: fmt.Sprintf("transport rest cannot pipe a script; target %s needs ssh-sh/local", r.target.Name),
	}
}

func capture(kind, name, cmd string, rc int, out []byte, start time.Time, opts RunOpts) Exec {
	text, truncated := take(string(out))
	redacted := opts.Redact
	if redacted {
		text = DefaultRedact.ReplaceAllString(text, "$1 REDACTED")
	}
	return Exec{
		Name: name, Cmd: cmd, RC: rc, Text: text,
		MS: time.Since(start).Milliseconds(), Transport: kind,
		Truncated: truncated, Redacted: redacted,
	}
}

// take decodes with replacement and caps at captureLimit characters, reporting
// the cap rather than hiding it.
func take(raw string) (string, bool) {
	text := toUTF8(raw)
	if utf8.RuneCountInString(text) > captureLimit {
		return string([]rune(text)[:captureLimit]), true
	}
	return text, false
}

// toUTF8 replaces invalid bytes with U+FFFD, the way Python's
// decode("utf-8", "replace") does.
func toUTF8(raw string) string {
	if utf8.ValidString(raw) {
		return raw
	}
	var b strings.Builder
	for _, r := range raw {
		b.WriteRune(r) // ranging yields RuneError for an invalid byte
	}
	return b.String()
}

// runProcess runs argv to completion with stdin, capturing stdout and stderr
// together, under a wall-clock budget.
//
// One recorded divergence, in the safe direction: a Python timeout raises and
// aborts the run; Go reports rc 124 with a named reason, so the phase records a
// skip that says which command timed out. A hung target becomes a visible gap,
// not a lost run.
func runProcess(timeout int, argv []string, stdin string) (int, []byte, error) {
	if len(argv) == 0 {
		return 2, nil, fmt.Errorf("transports: empty argv")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(timeout)*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
	}
	out, err := cmd.CombinedOutput()
	if ctx.Err() == context.DeadlineExceeded {
		note := fmt.Sprintf("timeout after %ds: %s", timeout, strings.Join(argv, " "))
		return 124, append(out, []byte("\n"+note)...), fmt.Errorf("%s", note)
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return exitErr.ExitCode(), out, nil
	}
	if err != nil {
		// The binary is missing, or the fork failed: a 127 with the reason, so
		// the artifact names the gap instead of showing an empty cell.
		return 127, append(out, []byte("\n"+err.Error())...), err
	}
	return cmd.ProcessState.ExitCode(), out, nil
}

// credential reads a target's password from the environment only,
// `FABRIC_<NAME>_PASSWORD` with `-` folded to `_`. Nothing credential-bearing is
// read from a file in the repo.
func credential(t spec.Target) string {
	return os.Getenv("FABRIC_" + strings.ToUpper(strings.ReplaceAll(t.Name, "-", "_")) + "_PASSWORD")
}

func userOrDefault(t spec.Target) string {
	if t.User != "" {
		return t.User
	}
	return "admin"
}

func quoteJSON(s string) string {
	return fmt.Sprintf("%q", s)
}
