package main

import (
	"fmt"
	"os"
	"strings"

	"github.com/sk1nt/fade-fabric/internal/exitcode"
	"github.com/sk1nt/fade-fabric/internal/fleet"
	"github.com/sk1nt/fade-fabric/internal/jsonx"
	"github.com/sk1nt/fade-fabric/internal/pyfmt"
)

// runFleet is `fab fleet`: the fleet-telemetry answer, from the signal
// contract and the pod request. Nothing is measured and nothing is installed:
// the estate, the volume, the GPU count, the depot plan and the contract
// cohort verdicts are arithmetic over --telemetry and --request. A check that
// fails exits non-zero, because a sheet whose arithmetic broke is not a plan.
func runFleet(opts *options) int {
	model, err := fleet.Build(opts.telemetry, opts.request, opts.practices, opts.gates, ".")
	if err != nil {
		fmt.Fprintf(os.Stderr, "fab: inventory: %v\n", err)
		return exitcode.Error
	}
	switch {
	case opts.json:
		printJSON(model)
	case opts.out != "":
		if err := os.WriteFile(opts.out, []byte(fleet.RenderMarkdown(model)), 0o644); err != nil {
			fmt.Fprintf(os.Stderr, "fab: %s: %v\n", opts.out, err)
			return exitcode.Error
		}
		fmt.Printf("wrote %s\n", opts.out)
	default:
		fmt.Println(fleet.Describe(model))
	}
	var fails []string
	for _, check := range jsonx.List(model["checks"]) {
		row := jsonx.Map(check)
		if ok, _ := row["ok"].(bool); !ok {
			fails = append(fails, pyfmt.Text(row["id"]))
		}
	}
	if len(fails) > 0 {
		fmt.Fprintf(os.Stderr, "check failed: %s\n", strings.Join(fails, ", "))
		return exitcode.Incomplete
	}
	return exitcode.OK
}
