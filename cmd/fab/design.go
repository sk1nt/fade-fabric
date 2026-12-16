package main

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"github.com/sk1nt/fade-fabric/internal/design"
	"github.com/sk1nt/fade-fabric/internal/exitcode"
	"github.com/sk1nt/fade-fabric/internal/jsonx"
	"github.com/sk1nt/fade-fabric/internal/pyfmt"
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
		return exitcode.Error
	}
	gpus := opts.gpus
	if gpus == 0 {
		if n, ok := cfg["target_gpus"].(json.Number); ok {
			f, _ := n.Float64()
			gpus = int(f)
		} else {
			gpus = pyfmt.ToInt(cfg["target_gpus"])
		}
	}
	model, err := design.Build(gpus, cfg, opts.practices, opts.gates, ".")
	if err != nil {
		fmt.Fprintf(os.Stderr, "fab: inventory: %v\n", err)
		return exitcode.Error
	}
	if opts.hld || opts.lld {
		return runDesignDocs(opts, model)
	}
	switch {
	case opts.json:
		printJSON(model)
	case opts.out != "":
		if err := os.WriteFile(opts.out, []byte(design.RenderMarkdown(model)), 0o644); err != nil {
			fmt.Fprintf(os.Stderr, "fab: %s: %v\n", opts.out, err)
			return exitcode.Error
		}
		fmt.Printf("wrote %s\n", opts.out)
	default:
		fmt.Println(design.Describe(model))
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

// runDesignDocs renders the versioned HLD/LLD from the SSoT: the references
// revision plus a content hash over the intent files. A missing file or a
// sheet with no assumptions is a refusal (exit 2), per the 0/1/2/3 contract.
func runDesignDocs(opts *options, model map[string]any) int {
	s, err := design.LoadSSoT(opts.references,
		opts.expectations, opts.templates, opts.gates, opts.references)
	if err != nil {
		fmt.Fprintf(os.Stderr, "fab: ssot: %v\n", err)
		return exitcode.Rejected
	}
	var page string
	switch {
	case opts.hld:
		doc, err := design.BuildHLD(model, s,
			loadJSONFile(opts.expectations), readArtifactN(opts.gates),
			readArtifactN(opts.templates), readArtifactN(opts.references))
		if err != nil {
			fmt.Fprintf(os.Stderr, "fab: hld: %v\n", err)
			return exitcode.Rejected
		}
		page = design.RenderHLD(doc, "")
	case opts.lld:
		doc, err := design.BuildLLD(model, s,
			loadJSONFile(opts.expectations), readArtifactN(opts.gates))
		if err != nil {
			fmt.Fprintf(os.Stderr, "fab: lld: %v\n", err)
			return exitcode.Rejected
		}
		page = design.RenderLLD(doc, "")
	}
	if opts.out != "" {
		if err := os.WriteFile(opts.out, []byte(page), 0o644); err != nil {
			fmt.Fprintf(os.Stderr, "fab: %s: %v\n", opts.out, err)
			return exitcode.Error
		}
		fmt.Printf("wrote %s\n", opts.out)
		return exitcode.OK
	}
	fmt.Print(page)
	return exitcode.OK
}
