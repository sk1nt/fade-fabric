package main

import (
	"fmt"
	"os"
	"strings"

	"github.com/sk1nt/fade-fabric/internal/exitcode"
	"github.com/sk1nt/fade-fabric/internal/jsonx"
	"github.com/sk1nt/fade-fabric/internal/practices"
	"github.com/sk1nt/fade-fabric/internal/pyfmt"
)

// runPractices is `fab practices`: the catalog of expected practices,
// joined to the authority that states it and the internal process that can
// fail it. A practice that binds to nothing is a slogan, and a slogan exits
// non-zero, so the catalog cannot read as compliance after the code stopped
// enforcing it.
func runPractices(opts *options) int {
	catalog, err := practices.Load(opts.practices)
	if err != nil {
		fmt.Fprintf(os.Stderr, "fab: %v\n", err)
		return exitcode.Error
	}
	model, err := practices.Build(catalog, opts.references, opts.gates, ".")
	if err != nil {
		fmt.Fprintf(os.Stderr, "fab: %v\n", err)
		return exitcode.Error
	}
	totals := jsonx.Map(model["totals"])
	switch {
	case opts.json && opts.search != "":
		printJSON(practices.Search(model, opts.search))
	case opts.json:
		printJSON(model)
	case opts.search != "":
		hits := practices.Search(model, opts.search)
		fmt.Printf("%d of %d practices match %q\n", len(hits), pyfmt.ToInt(totals["practices"]), opts.search)
		for _, row := range hits {
			title := pyfmt.Text(row["authority_title"])
			if title == "" {
				title = "MISSING"
			}
			fmt.Printf("  %s  [%s/%s]  %s\n", pyfmt.Text(row["id"]),
				pyfmt.Text(row["area"]), pyfmt.Text(row["tier"]), pyfmt.Text(row["status"]))
			fmt.Printf("    %s\n", pyfmt.Text(row["statement"]))
			fmt.Printf("    judged by: %s\n", strings.Join(jsonx.Texts(row["lingo"]), ", "))
			fmt.Printf("    authority: %s (%s)\n", pyfmt.Text(row["authority"]), title)
			res := jsonx.Map(row["resolution"])
			for _, key := range practices.EnforceKeys {
				bucket := jsonx.Map(res[key])
				if present := jsonx.Texts(bucket["present"]); len(present) > 0 {
					fmt.Printf("    %s: %s\n", key, strings.Join(present, ", "))
				}
				if missing := jsonx.Texts(bucket["missing"]); len(missing) > 0 {
					fmt.Printf("    MISSING %s: %s\n", key, strings.Join(missing, ", "))
				}
			}
		}
	case opts.out != "":
		if err := os.WriteFile(opts.out, []byte(practices.RenderMarkdown(model)), 0o644); err != nil {
			fmt.Fprintf(os.Stderr, "fab: %s: %v\n", opts.out, err)
			return exitcode.Error
		}
		fmt.Printf("wrote %s\n", opts.out)
	default:
		fmt.Println(practices.Describe(model))
		if opts.verbose {
			for _, row := range jsonx.List(model["entries"]) {
				r := jsonx.Map(row)
				lingo := jsonx.Texts(r["lingo"])
				if len(lingo) > 4 {
					lingo = lingo[:4]
				}
				fmt.Printf("  %s: %s %s\n", pyfmt.Text(r["id"]), pyfmt.Text(r["status"]), strings.Join(lingo, ", "))
			}
		}
	}
	if pyfmt.ToInt(totals["gaps"]) != 0 {
		return exitcode.Incomplete
	}
	return exitcode.OK
}
