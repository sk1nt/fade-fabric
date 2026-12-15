// The docs are the first surface a claimant reads, so every relative link
// must resolve and every documented `fab` command must parse against the real
// CLI. The scans are the cheap regressions for the two defect classes they
// caught: a handoff command the CLI rejects at the first line, and a README
// link to a page that was never written.
package main

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
	"unicode"

	"github.com/sk1nt/fade-fabric/internal/commission"
)

// docFiles collects the markdown that documents the CLI: the four root
// READMEs, the nvidia README, plus every page under docs/, recursively.
func docFiles(t *testing.T) []string {
	t.Helper()
	root := filepath.Clean(filepath.Join("..", ".."))
	fixed := []string{
		filepath.Join(root, "README.md"),
		filepath.Join(root, "CONTRIBUTING.md"),
		filepath.Join(root, "amd", "README.md"),
		filepath.Join(root, "oracle", "README.md"),
		"../../nvidia/README.md",
	}
	var found []string
	err := filepath.WalkDir(filepath.Join(root, "docs"), func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() && strings.HasSuffix(path, ".md") {
			found = append(found, path)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk docs: %v", err)
	}
	return append(fixed, found...)
}

// a markdown link's target: relative paths are the contract, schemes and anchors are not
var linkRe = regexp.MustCompile(`\[[^\]]*\]\(([^)\s]+)\)`)

func TestRelativeDocLinksResolve(t *testing.T) {
	var dead []string
	for _, doc := range docFiles(t) {
		data, err := os.ReadFile(doc)
		if err != nil {
			t.Fatalf("read %s: %v", doc, err)
		}
		for _, m := range linkRe.FindAllStringSubmatch(string(data), -1) {
			target := strings.SplitN(m[1], "#", 2)[0]
			if target == "" || strings.Contains(target, "://") || strings.HasPrefix(target, "mailto:") {
				continue
			}
			if _, err := os.Stat(filepath.Join(filepath.Dir(doc), target)); err != nil {
				dead = append(dead, fmt.Sprintf("%s -> %s", doc, target))
			}
		}
	}
	if len(dead) > 0 {
		t.Fatalf("dead doc links: %s", strings.Join(dead, "; "))
	}
}

// ---------------------------------------------------------------- command scans

var codeSpanRe = regexp.MustCompile("`([^`]+)`")

// docCommands is every `fab …` a reader can paste: a fenced block in full, a
// prose span only when it carries a flag (a bare prose mention like `fab diff`
// names the tool, it is not a command to run). The fence is stripped before
// the span scan so a code-span regex cannot pair a closing tick with the
// opening ones of the next block.
func docCommands(text string) []string {
	var found, prose []string
	inBlock := false
	for _, line := range strings.SplitAfter(text, "\n") {
		if strings.HasPrefix(strings.TrimLeft(line, " \t"), "```") {
			inBlock = !inBlock
			continue
		}
		if inBlock {
			if strings.Contains(line, "fab ") {
				found = append(found, strings.Join(strings.Fields(line), " "))
			}
			continue
		}
		prose = append(prose, line)
	}
	for _, m := range codeSpanRe.FindAllStringSubmatch(strings.Join(prose, ""), -1) {
		span := m[1]
		if strings.HasPrefix(strings.TrimSpace(span), "fab ") && strings.Contains(span, " --") {
			found = append(found, strings.Join(strings.Fields(span), " "))
		}
	}
	sort.Strings(found)
	return found
}

// the verbs cmd/fab/main.go dispatches on, the same set reorderArgs scans for
var docVerbs = map[string]bool{
	"probe": true, "bench": true, "preflight": true, "domains": true, "triage": true,
	"stackup": true, "rebar": true, "mas-brief": true, "agent": true, "map": true,
	"verify": true, "overlay": true, "topo": true, "dpu": true, "tenancy": true,
	"burnin": true, "run": true, "mas": true, "status": true, "diff": true,
	"report": true, "sw": true, "baseline": true, "references": true, "model": true,
	"equipment": true, "practices": true, "design": true, "fleet": true, "exec": true,
	"help": true, "-h": true, "--help": true,
}

// a documented command ends where the shell would: a pipe, a redirect, a list operator
var stopTokens = map[string]bool{
	"|": true, "||": true, ">": true, ">>": true, "&&": true, ";": true, "&": true, "2>&1": true,
}

// a span with an ellipsis, a substitution, a backtick, a printf placeholder or
// a shell placeholder is prose, not a command to run
var proseTokens = []string{"…", "$(", "`", "%s", "{site}", "<"}

// tokenize splits a documented line the way shlex(comments=True) would:
// quotes group, whitespace separates, and a `#` at token start ends the line.
func tokenize(line string) []string {
	var toks []string
	var cur strings.Builder
	started := false
	inSingle, inDouble := false, false
	flush := func() {
		if started {
			toks = append(toks, cur.String())
			cur.Reset()
			started = false
		}
	}
	for _, r := range line {
		switch {
		case inSingle:
			if r == '\'' {
				inSingle = false
			} else {
				cur.WriteRune(r)
			}
		case inDouble:
			if r == '"' {
				inDouble = false
			} else {
				cur.WriteRune(r)
			}
		case r == '\'':
			inSingle, started = true, true
		case r == '"':
			inDouble, started = true, true
		case unicode.IsSpace(r):
			flush()
		case r == '#' && !started:
			flush()
			return toks
		default:
			cur.WriteRune(r)
			started = true
		}
	}
	flush()
	return toks
}

// validateDocCommand parses one documented command against the real CLI: the
// verb is found the way cmd/fab/main.go's reorderArgs finds it (first known verb wins, tokens ahead
// of it move ahead of the verb's own arguments), then the arguments go through
// parseFlags. The four commands that take their own subcommands or flag sets
// (preflight, stackup, rebar, exec) are validated on the subcommand name.
func validateDocCommand(line string) error {
	if strings.Contains(line, "--help") {
		return nil
	}
	for _, tok := range proseTokens {
		if strings.Contains(line, tok) {
			return nil
		}
	}
	toks := tokenize(line)
	idx := -1
	for i, t := range toks {
		if t == "fab" {
			idx = i
			break
		}
	}
	if idx < 0 {
		return nil
	}
	argv := toks[idx+1:]
	for i, t := range argv {
		if stopTokens[t] {
			argv = argv[:i]
			break
		}
	}
	verbIdx := -1
	for i, t := range argv {
		if docVerbs[t] {
			verbIdx = i
			break
		}
	}
	if verbIdx < 0 {
		// no known verb: the line mentions fab (as in `go build -o fab`) but
		// is not a fab invocation, so there is nothing to validate
		return nil
	}
	verb := argv[verbIdx]
	args := append(argv[:verbIdx:verbIdx], argv[verbIdx+1:]...)
	switch verb {
	case "exec":
		if len(args) == 0 {
			return fmt.Errorf("fab exec needs a subcommand")
		}
		switch args[0] {
		case "init", "status", "checklist", "sign", "verify", "bundle", "import":
		default:
			return fmt.Errorf("fab exec: unknown subcommand %q", args[0])
		}
		return nil
	case "stackup":
		if len(args) == 0 {
			return fmt.Errorf("fab stackup needs a subcommand")
		}
		switch args[0] {
		case "record", "judge", "quarantine":
		default:
			return fmt.Errorf("fab stackup: unknown subcommand %q", args[0])
		}
		return nil
	case "preflight", "rebar":
		return nil
	default:
		return parseFlags(&options{}, args)
	}
}

func TestDocumentedCommandsParse(t *testing.T) {
	var bad []string
	for _, doc := range docFiles(t) {
		data, err := os.ReadFile(doc)
		if err != nil {
			t.Fatalf("read %s: %v", doc, err)
		}
		for _, cmd := range docCommands(string(data)) {
			if err := validateDocCommand(cmd); err != nil {
				bad = append(bad, fmt.Sprintf("%s: %s", doc, err))
			}
		}
	}
	if len(bad) > 0 {
		t.Fatalf("documented commands the CLI rejects:\n%s", strings.Join(bad, "\n"))
	}
}

func TestCommissionHandoffCommandsParse(t *testing.T) {
	scope := map[string]any{
		"schema":         commission.ScopeSchema,
		"site":           "lab9",
		"targets":        []any{"gpu-01", "vtep-01"},
		"gates_profile":  "fabric",
		"burnin_minutes": 60,
		"witness_runs":   2,
	}
	checklist, err := commission.NewChecklist([]map[string]any{
		{"id": "i1", "text": "probe", "phase": "probe"},
	})
	if err != nil {
		t.Fatalf("checklist: %v", err)
	}
	accept := commission.DefaultAcceptance("fabric")
	page, err := commission.RenderScopeMarkdown(scope, checklist, accept)
	if err != nil {
		t.Fatalf("render scope: %v", err)
	}
	text := commission.RenderHowTo(scope) + page
	var bad []string
	for _, cmd := range docCommands(text) {
		if err := validateDocCommand(cmd); err != nil {
			bad = append(bad, err.Error())
		}
	}
	if len(bad) > 0 {
		t.Fatalf("the handoff emits commands the CLI rejects: %s", strings.Join(bad, "\n"))
	}
}
