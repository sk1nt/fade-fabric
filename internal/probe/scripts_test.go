package probe

// The probes and benches are POSIX sh, and they are the only parts that touch the fabric.
// They run on a box with no interpreter installed, under `sh`, over a pipe:
//
//	ssh <target> 'sh -s -- <args>' < probes/facts.sh
//
// So each file must parse under a POSIX shell, must emit exactly one JSON document, and must
// degrade to a skip with a reason when a tool is missing. Ported from tests/test_probes_sh.py.

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const minPath = "/usr/bin:/bin:/usr/sbin:/sbin:/usr/local/bin"

var probeNames = []string{"facts.sh", "overlay.sh", "dpu.sh", "tenancy.sh"}
var benchNames = []string{"nccl.sh", "overlay.sh", "dpu.sh", "multitenant.sh"}

func repoRoot(t *testing.T) string {
	t.Helper()
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	return root
}

func scriptPath(t *testing.T, rel string) string {
	t.Helper()
	path := filepath.Join(repoRoot(t), rel)
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("%s: %v", rel, err)
	}
	return path
}

func scriptBody(t *testing.T, rel string) string {
	t.Helper()
	body, err := os.ReadFile(scriptPath(t, rel))
	if err != nil {
		t.Fatalf("%s: %v", rel, err)
	}
	return string(body)
}

// runScript runs `interpreter -s -- args...` with body on stdin and the given env, and
// returns the exit code, stdout and stderr.
func runScript(t *testing.T, timeout time.Duration, env []string, dir string, interpreter string, args []string, body string) (int, string, string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, interpreter, append([]string{"-s", "--"}, args...)...)
	cmd.Stdin = strings.NewReader(body)
	cmd.Env = env
	if dir != "" {
		cmd.Dir = dir
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	code := 0
	if err != nil {
		if exit, ok := err.(*exec.ExitError); ok {
			code = exit.ExitCode()
		} else {
			t.Fatalf("%s: %v", interpreter, err)
		}
	}
	return code, stdout.String(), stderr.String()
}

func parseJSON(t *testing.T, out string) map[string]any {
	t.Helper()
	var payload map[string]any
	if err := json.Unmarshal([]byte(out), &payload); err != nil {
		t.Fatalf("stdout is not one JSON document: %v\n%s", err, out)
	}
	return payload
}

func asStrings(t *testing.T, v any, what string) []string {
	t.Helper()
	list, ok := v.([]any)
	if !ok {
		t.Fatalf("%s: not a list: %T", what, v)
	}
	out := make([]string, 0, len(list))
	for _, item := range list {
		s, ok := item.(string)
		if !ok {
			t.Fatalf("%s: element not a string: %T", what, item)
		}
		out = append(out, s)
	}
	return out
}

func asFloat(t *testing.T, v any, what string) float64 {
	t.Helper()
	f, ok := v.(float64)
	if !ok {
		t.Fatalf("%s: not a number: %T", what, v)
	}
	return f
}

func TestScriptsExist(t *testing.T) {
	for _, name := range probeNames {
		scriptPath(t, filepath.Join("probes", name))
	}
	for _, name := range benchNames {
		scriptPath(t, filepath.Join("benches", name))
	}
}

func TestScriptIsExecutableAndCarriesTheContractHeader(t *testing.T) {
	type script struct{ dir, name string }
	scripts := []script{}
	for _, name := range probeNames {
		scripts = append(scripts, script{"probes", name})
	}
	for _, name := range benchNames {
		scripts = append(scripts, script{"benches", name})
	}
	for _, tc := range scripts {
		tc := tc
		t.Run(tc.dir+"/"+tc.name, func(t *testing.T) {
			rel := filepath.Join(tc.dir, tc.name)
			info, err := os.Stat(scriptPath(t, rel))
			if err != nil {
				t.Fatal(err)
			}
			if info.Mode().Perm()&0o111 == 0 {
				t.Fatalf("%s is not executable", tc.name)
			}
			lines := strings.Split(scriptBody(t, rel), "\n")
			if len(lines) > 6 {
				lines = lines[:6]
			}
			found := false
			for _, line := range lines {
				if strings.Contains(line, "ssh ") {
					found = true
					break
				}
			}
			if !found {
				t.Fatalf("%s: no invocation example in the header", tc.name)
			}
		})
	}
}

func TestScriptParses(t *testing.T) {
	for _, name := range probeNames {
		name := name
		t.Run("sh/"+name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
			defer cancel()
			out, err := exec.CommandContext(ctx, "/bin/sh", "-n", scriptPath(t, filepath.Join("probes", name))).CombinedOutput()
			if err != nil {
				t.Fatalf("%s: %v: %s", name, err, out)
			}
		})
	}
	for _, name := range benchNames {
		name := name
		t.Run("bash/"+name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
			defer cancel()
			out, err := exec.CommandContext(ctx, "bash", "-n", scriptPath(t, filepath.Join("benches", name))).CombinedOutput()
			if err != nil {
				t.Fatalf("%s: %v: %s", name, err, out)
			}
		})
	}
}

func TestFactsProbeEmitsOneJSONDocument(t *testing.T) {
	body := scriptBody(t, "probes/facts.sh")
	code, out, stderr := runScript(t, 180*time.Second, os.Environ(), "", "/bin/sh", nil, body)
	if code != 0 {
		t.Fatalf("facts.sh exit %d: %s", code, tail(stderr, 2000))
	}
	payload := parseJSON(t, out)
	schema, _ := payload["schema"].(string)
	if !strings.HasPrefix(schema, "fade-fabric") {
		t.Fatalf("schema %q does not start with fade-fabric", schema)
	}
	sections, ok := payload["sections"].(map[string]any)
	if !ok || len(sections) == 0 {
		t.Fatalf("the census returned no sections: %T", payload["sections"])
	}
	for name, row := range sections {
		entry, ok := row.(map[string]any)
		if !ok {
			t.Fatalf("section %s: not an object: %T", name, row)
		}
		status, _ := entry["status"].(string)
		if status != "ok" && status != "skip" {
			t.Fatalf("section %s: status %q not in {ok, skip}", name, status)
		}
		if status != "ok" {
			reason, _ := entry["reason"].(string)
			if reason == "" {
				t.Fatalf("section %s: skip without a reason: %v", name, entry)
			}
		}
	}
	// A box with no GPU: the gpu section is a skip with a reason, never a count of 0.
	if gpu, ok := sections["gpu"].(map[string]any); ok {
		if status, _ := gpu["status"].(string); status != "ok" {
			if reason, _ := gpu["reason"].(string); reason == "" {
				t.Fatalf("gpu section skipped without a reason: %v", gpu)
			}
		}
	}
}

type benchCase struct {
	script string
	args   []string
}

func TestBenchEmitsOneJSONDocumentAndDegradesHonestly(t *testing.T) {
	cases := []benchCase{
		{"benches/overlay.sh", []string{"--peer", "127.0.0.1", "--count", "2", "--pmtu-sizes", "1472"}},
		{"benches/nccl.sh", []string{"--ops", "all_reduce", "--iters", "1", "--warmup", "0"}},
		{"benches/dpu.sh", []string{"--peer", "127.0.0.1", "--seconds", "2"}},
		{"benches/multitenant.sh", []string{"--peer", "127.0.0.1", "--seconds", "2"}},
	}
	env := []string{"PATH=" + minPath, "FABRIC_I_KNOW_LOAD_IS_SHARED=1", "HOME=/tmp"}
	for _, tc := range cases {
		tc := tc
		t.Run(filepath.Base(tc.script), func(t *testing.T) {
			code, out, stderr := runScript(t, 300*time.Second, env, "", "bash", tc.args, scriptBody(t, tc.script))
			// 0 = measured or skipped, 3 = refused because the node is loaded. Both are answers.
			if code != 0 && code != 3 {
				t.Fatalf("%s exit %d: stdout %s stderr %s", tc.script, code, tail(out, 800), tail(stderr, 800))
			}
			payload := parseJSON(t, out)
			expected := "fade-fabric.bench.v1"
			if strings.HasSuffix(tc.script, "nccl.sh") {
				expected = "fade-fabric.bench.v2"
			}
			if schema, _ := payload["schema"].(string); schema != expected {
				t.Fatalf("schema %q, want %q", payload["schema"], expected)
			}
			status, _ := payload["status"].(string)
			if status != "ok" && status != "skip" && status != "rejected" {
				t.Fatalf("status %q not in {ok, skip, rejected}", status)
			}
			if status == "rejected" {
				reason, _ := payload["reason"].(string)
				if !strings.Contains(reason, "FABRIC_I_KNOW_LOAD_IS_SHARED") {
					t.Fatalf("rejected without naming the env var: %q", reason)
				}
			}
			stem := strings.TrimSuffix(filepath.Base(tc.script), ".sh")
			body, _ := payload[stem].(map[string]any)
			checks, _ := body["checks"].([]any)
			for _, check := range checks {
				entry, ok := check.(map[string]any)
				if !ok {
					t.Fatalf("check not an object: %T", check)
				}
				verdict, _ := entry["verdict"].(string)
				switch verdict {
				case "pass", "fail", "warn", "skip":
				default:
					t.Fatalf("verdict %q not in {pass, fail, warn, skip}: %v", verdict, entry)
				}
				detail, _ := entry["detail"].(string)
				if detail == "" {
					t.Fatalf("check without detail: %v", entry)
				}
			}
		})
	}
}

// fakeNCCLTests writes the fake nccl-tests binaries, in the two header orders the tools
// really use, plus the nvidia-smi and ldconfig the bench consults before it sweeps. The
// numbers are constants: no GPU is involved.
func fakeNCCLTests(t *testing.T) string {
	t.Helper()
	binDir := filepath.Join(t.TempDir(), "nccl-tests-build")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	write := func(name, body string) {
		path := filepath.Join(binDir, name)
		if err := os.WriteFile(path, []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	write("all_reduce_perf", "#!/bin/sh\n"+
		"echo \"#       size         count      type   redop    root     time   algbw   busbw #wrong\"\n"+
		"echo \"     8388608       2097152     float     sum      -1    312.4    26.85    50.44\"\n"+
		"echo \"   268435456     67108864     float     sum      -1   8123.0    33.05    62.10\"\n"+
		"exit 0\n")
	// rccl-tests style: `count` before `size`, and busbw not in the documented position.
	write("all_gather_perf", "#!/bin/sh\n"+
		"echo \"#     count       size   type   root    time  busbw  algbw  #wrong\"\n"+
		"echo \"    262144    2097152  float   -1   154.2   12.75   13.60\"\n"+
		"exit 0\n")
	// The bench counts GPUs through nvidia-smi before it sweeps; a runner with no GPU
	// would skip the whole sweep, so the fake box reports two.
	write("nvidia-smi", "#!/bin/sh\n"+
		"case \"$1\" in\n"+
		"  -L) printf 'GPU 0: Fake (UUID: GPU-0)\\nGPU 1: Fake (UUID: GPU-1)\\n' ;;\n"+
		"esac\n"+
		"exit 0\n")
	// The bench also reads the nccl library out of the loader cache; a runner with no
	// libnccl2 would skip the sweep for that reason instead.
	write("ldconfig", "#!/bin/sh\n"+
		"case \"$1\" in\n"+
		"  -p) printf 'libnccl.so.2 (libc6,x86-64) => /usr/lib/x86_64-linux-gnu/libnccl.so.2\\n' ;;\n"+
		"esac\n"+
		"exit 0\n")
	return binDir
}

func TestCollectiveSweepReadsBothHeaderOrders(t *testing.T) {
	binDir := fakeNCCLTests(t)
	env := []string{"PATH=" + binDir + ":" + minPath, "FABRIC_I_KNOW_LOAD_IS_SHARED=1", "HOME=/tmp"}
	args := []string{"--dir", binDir, "--ops", "all_reduce,all_gather", "--sizes", "8M,8M", "--iters", "1", "--warmup", "0"}
	code, out, stderr := runScript(t, 300*time.Second, env, "", "bash", args, scriptBody(t, "benches/nccl.sh"))
	if code != 0 {
		t.Fatalf("nccl.sh exit %d: stdout %s stderr %s", code, tail(out, 800), tail(stderr, 800))
	}
	payload := parseJSON(t, out)
	rows, ok := payload["rows"].([]any)
	if !ok || len(rows) != 3 {
		t.Fatalf("want 3 rows, got %v", payload["rows"])
	}
	type row struct {
		op    string
		size  float64
		count float64
		algbw float64
		busbw float64
	}
	parsed := make([]row, 0, len(rows))
	for _, item := range rows {
		entry, ok := item.(map[string]any)
		if !ok {
			t.Fatalf("row not an object: %T", item)
		}
		parsed = append(parsed, row{
			op:    entry["op"].(string),
			size:  asFloat(t, entry["size_bytes"], "size_bytes"),
			count: asFloat(t, entry["count"], "count"),
			algbw: asFloat(t, entry["algbw_gbps"], "algbw_gbps"),
			busbw: asFloat(t, entry["busbw_gbps"], "busbw_gbps"),
		})
	}
	// nccl-tests column order: both sweep rows, sizes and bus bandwidth from the header names.
	reduce := map[float64]row{}
	for _, r := range parsed {
		if r.op == "all_reduce" {
			reduce[r.size] = r
		}
	}
	if len(reduce) != 2 {
		t.Fatalf("want 2 all_reduce rows, got %d: %v", len(reduce), parsed)
	}
	if reduce[8388608].busbw != 50.44 {
		t.Fatalf("8M busbw %v, want 50.44", reduce[8388608].busbw)
	}
	if reduce[8388608].count != 2097152 {
		t.Fatalf("count is the element count, not the byte count: %v", reduce[8388608].count)
	}
	if reduce[268435456].busbw != 62.10 {
		t.Fatalf("256M busbw %v, want 62.10", reduce[268435456].busbw)
	}
	// rccl-tests order: its header puts `count` before `size` and busbw in a different place,
	// so a positional parse would report 262144 as the size and 12.75 under algbw.
	var gather []row
	for _, r := range parsed {
		if r.op == "all_gather" {
			gather = append(gather, r)
		}
	}
	if len(gather) != 1 {
		t.Fatalf("want 1 all_gather row, got %d: %v", len(gather), parsed)
	}
	if gather[0].size != 2097152 {
		t.Fatalf("gather size %v, want 2097152", gather[0].size)
	}
	if gather[0].algbw != 13.60 {
		t.Fatalf("gather algbw %v, want 13.60", gather[0].algbw)
	}
	if gather[0].busbw != 12.75 {
		t.Fatalf("gather busbw %v, want 12.75", gather[0].busbw)
	}
}

func TestBuildTestsCLIValidation(t *testing.T) {
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 absent")
	}
	script := scriptPath(t, filepath.Join("scripts", "build_tests.py"))
	const fullSHA = "0123456789abcdef0123456789abcdef01234567"
	cases := []struct {
		name   string
		args   []string
		want   int
		inMsg  string
		dirSet bool
	}{
		{"missing-revision", []string{"nccl"}, 2, "--revision", false},
		{"short-sha", []string{"nccl", "--revision", "abc123"}, 2, "full 40-hex", false},
		{"mpi-without-home", []string{"nccl", "--revision", fullSHA, "--mpi", "1"}, 2, "--mpi 1 requires --mpi-home", false},
		{"fetch-omitted", []string{"nccl", "--revision", fullSHA, "--cuda-archs", "120"}, 3, "source missing; pass --fetch", true},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			dir := ""
			if tc.dirSet {
				dir = t.TempDir()
			}
			ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, python, append([]string{script}, tc.args...)...)
			if dir != "" {
				cmd.Dir = dir
			}
			var stdout, stderr bytes.Buffer
			cmd.Stdout = &stdout
			cmd.Stderr = &stderr
			err := cmd.Run()
			code := 0
			if err != nil {
				exit, ok := err.(*exec.ExitError)
				if !ok {
					t.Fatal(err)
				}
				code = exit.ExitCode()
			}
			if code != tc.want {
				t.Fatalf("exit %d, want %d: stdout %s stderr %s", code, tc.want, stdout.String(), stderr.String())
			}
			if !strings.Contains(stderr.String(), tc.inMsg) {
				t.Fatalf("stderr %q does not contain %q", stderr.String(), tc.inMsg)
			}
		})
	}
}

func tail(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[len(s)-n:]
}
