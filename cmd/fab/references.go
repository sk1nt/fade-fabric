package main

import (
	"fmt"
	"os"
	"strings"

	"github.com/sk1nt/fade-fabric/internal/artifact"
	"github.com/sk1nt/fade-fabric/internal/exitcode"
	"github.com/sk1nt/fade-fabric/internal/jsonx"
	"github.com/sk1nt/fade-fabric/internal/pyfmt"
	"github.com/sk1nt/fade-fabric/internal/references"
)

// runReferences is `fab references`: the external authorities, joined to the
// processes that enforce them. The join is the point: a citation bound to a
// gate id the gate file does not define is a gap, and a gap exits non-zero.
// Freshness is a separate axis — `unknown` until something fetched the source,
// `unpinned` when the fetch found a version and nobody recorded a baseline, and
// `--offline` is all-unknown by construction.
func runReferences(opts *options) int {
	header, err := references.Meta(opts.references)
	if err != nil {
		return corpusError(err, opts.references)
	}
	entries, err := references.Load(opts.references)
	if err != nil {
		return corpusError(err, opts.references)
	}
	gatesDoc := readArtifactN(opts.gates)
	if gatesDoc == nil {
		fmt.Fprintf(os.Stderr, "fab: missing file: %s\n", opts.gates)
		return exitcode.Error
	}
	revision, _ := header["revision"].(int)
	model := references.Build(entries, gatesDoc, ".", &revision)
	if opts.check {
		model = references.Check(model, nil, opts.timeout, opts.offline)
	}
	totals := jsonx.Map(model["totals"])

	switch {
	case opts.json && opts.search != "":
		printJSON(references.Search(model, opts.search))
	case opts.json:
		printJSON(model)
	case opts.search != "":
		hits := references.Search(model, opts.search)
		fmt.Printf("%d of %d authorities match %q\n", len(hits), pyfmt.ToInt(totals["entries"]), opts.search)
		for _, row := range hits {
			fmt.Printf("  %s  [%s]  %s\n", pyfmt.Text(row["id"]),
				strings.Join(jsonx.Texts(row["subsystems"]), ", "), pyfmt.Text(row["verdict"]))
			fmt.Printf("    %s (%s, %s)  %s\n", pyfmt.Text(row["title"]), pyfmt.Text(row["publisher"]),
				pyfmt.Text(row["kind"]), pyfmt.Text(row["url"]))
			pinned := pyfmt.Text(row["version_seen"])
			if pinned == "" {
				pinned = "nothing"
			}
			fmt.Printf("    pinned %s; %s\n", pinned, pyfmt.Text(row["verdict_detail"]))
			fmt.Printf("    claim: %s\n", pyfmt.Text(row["claim"]))
			resolution := jsonx.Map(row["resolution"])
			for _, key := range references.InternalKeys {
				if names := jsonx.Texts(jsonx.Map(resolution["present"])[key]); len(names) > 0 {
					fmt.Printf("    %s: %s\n", key, strings.Join(names, ", "))
				}
			}
			for _, key := range references.InternalKeys {
				if names := jsonx.Texts(jsonx.Map(resolution["missing"])[key]); len(names) > 0 {
					fmt.Printf("    MISSING %s: %s\n", key, strings.Join(names, ", "))
				}
			}
		}
	case opts.out != "":
		if err := os.WriteFile(opts.out, []byte(references.RenderMarkdown(model)), 0o644); err != nil {
			fmt.Fprintf(os.Stderr, "fab: %s: %v\n", opts.out, err)
			return exitcode.Error
		}
		fmt.Printf("wrote %s\n", opts.out)
	default:
		fmt.Println(references.Describe(model))
		if opts.verbose {
			for _, row := range jsonx.List(model["entries"]) {
				entry := jsonx.Map(row)
				fmt.Printf("  %s: %s %s\n", pyfmt.Text(entry["id"]), pyfmt.Text(entry["verdict"]),
					pyfmt.Text(entry["verdict_detail"]))
			}
		}
	}

	verdicts := jsonx.Map(totals["verdicts"])
	worst := exitcode.OK
	if pyfmt.ToInt(totals["gaps"]) > 0 {
		worst = exitcode.Incomplete
	}
	if opts.check && (pyfmt.ToInt(verdicts["stale"]) > 0 || pyfmt.ToInt(verdicts["unknown"]) > 0 || pyfmt.ToInt(verdicts["unpinned"]) > 0) {
		exitcode.Accumulate(&worst, exitcode.Incomplete)
	}
	return worst
}

// corpusError is the cli's two refusals of a corpus: a missing file and an
// entry that cannot be judged, both exit 3.
func corpusError(err error, path string) int {
	if os.IsNotExist(err) || strings.Contains(err.Error(), "no such file") {
		fmt.Fprintf(os.Stderr, "fab: missing file: %s\n", path)
		return exitcode.Error
	}
	fmt.Fprintf(os.Stderr, "fab: inventory: %v\n", err)
	return exitcode.Error
}

func printJSON(v any) {
	b, err := artifact.Encode(v)
	if err != nil {
		fmt.Fprintf(os.Stderr, "fab: %v\n", err)
		os.Exit(exitcode.Error)
	}
	os.Stdout.Write(b)
}
