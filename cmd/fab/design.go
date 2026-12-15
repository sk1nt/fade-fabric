package main

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"github.com/sk1nt/fade-fabric/internal/design"
)

// runDesign is `fab design`: the top-to-bottom build sheet for a GPU
// count. Nothing is measured: the sheet is arithmetic over a design request -
// nodes, rails, leaf sets, tiers, tenants, service layers - and every planning
// figure is labelled as an assumption with the census key that replaces it. A
// check that fails (a fabric that is not non-blocking, a stage plan that does
// not add up) exits non-zero.
func runDesign(opts *options) int {
	cfg, err := design.Load(opts.designs)
	if err != nil {
		fmt.Fprintf(os.Stderr, "fab: inventory: %v\n", err)
		return exitError
	}
	gpus := opts.gpus
	if gpus == 0 {
		if n, ok := cfg["target_gpus"].(json.Number); ok {
			f, _ := n.Float64()
			gpus = int(f)
		} else {
			gpus = toInt(cfg["target_gpus"])
		}
	}
	model, err := design.Build(gpus, cfg, opts.practices, opts.gates, ".")
	if err != nil {
		fmt.Fprintf(os.Stderr, "fab: inventory: %v\n", err)
		return exitError
	}
	switch {
	case opts.json:
		printJSON(model)
	case opts.out != "":
		if err := os.WriteFile(opts.out, []byte(design.RenderMarkdown(model)), 0o644); err != nil {
			fmt.Fprintf(os.Stderr, "fab: %s: %v\n", opts.out, err)
			return exitError
		}
		fmt.Printf("wrote %s\n", opts.out)
	default:
		fmt.Println(design.Describe(model))
	}
	var fails []string
	for _, check := range anyList(model["checks"]) {
		row := anyMap(check)
		if ok, _ := row["ok"].(bool); !ok {
			fails = append(fails, anyText(row["id"]))
		}
	}
	if len(fails) > 0 {
		fmt.Fprintf(os.Stderr, "check failed: %s\n", strings.Join(fails, ", "))
		return exitIncomplete
	}
	return exitOK
}
