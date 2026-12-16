package main

import (
	"fmt"
	"os"
	"sort"

	"github.com/sk1nt/fade-fabric/internal/agent"
	"github.com/sk1nt/fade-fabric/internal/exitcode"
	"github.com/sk1nt/fade-fabric/internal/pyfmt"
)

// runAgent hands every newest run to the model and records the exchange under each
// run's agent/ directory, exactly as `fab agent` does: one line per target with the
// backend, the model and the child's rc, then the rendered answer. The exit is
// incomplete when any child failed, ok when every exchange recorded.
func runAgent(opts *options) int {
	phase := opts.agentPhase
	if phase == "" {
		phase = "verify"
	}
	if _, ok := agent.Prompts[phase]; !ok {
		fmt.Fprintf(os.Stderr, "fab agent: unknown phase %q\n", phase)
		return exitcode.Rejected
	}
	backend := opts.agentBackend
	if backend == "" {
		backend = "omp"
	}
	if backend != "omp" && backend != "basalt" {
		fmt.Fprintf(os.Stderr, "fab agent: unknown backend %q\n", backend)
		return exitcode.Rejected
	}
	model := opts.agentModel
	if model == "" {
		model = agent.DefaultOMPModel
	}
	runs := discoverRuns(opts.results)
	names := make([]string, 0, len(runs))
	for name := range runs {
		names = append(names, name)
	}
	sort.Strings(names)
	worst := exitcode.OK
	for _, name := range names {
		dir := runs[name]
		record, err := agent.Ask(dir, phase, backend, model, opts.agentURL, opts.agentExtra, "", agent.DefaultTimeout)
		if err != nil {
			fmt.Fprintf(os.Stderr, "fab agent: %v\n", err)
			return exitcode.Error
		}
		rc := 0
		if n, ok := record["rc"].(int); ok {
			rc = n
		}
		fmt.Printf("--- %s %s via %s/%s rc=%d\n", name, phase, backend, model, rc)
		fmt.Println(pyfmt.Clip(agent.Render(record), 4000))
		if rc != 0 {
			worst = exitcode.Incomplete
		}
	}
	return worst
}
