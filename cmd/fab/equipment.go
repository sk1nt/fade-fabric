package main

import (
	"fmt"
	"os"
	"strings"

	"github.com/sk1nt/fade-fabric/internal/equipment"
	"github.com/sk1nt/fade-fabric/internal/exitcode"
	"github.com/sk1nt/fade-fabric/internal/jsonx"
	"github.com/sk1nt/fade-fabric/internal/pyfmt"
)

// runEquipment is `fab equipment`: the equipment census of a cloud
// frontend fabric, and the record behind each row. Every row states how it is
// known (`stated` / `inferred`), cites an authority in the reference corpus,
// and - for a box - names a vendor with a capture recipe. A row that cannot be
// cited, collected or gated is a gap; a census whose own claims fail exits
// non-zero, so a census cannot read as coverage after the record, the capture
// recipes or the gate file stopped backing it.
func runEquipment(opts *options) int {
	census, err := equipment.Load(opts.equipment)
	if err != nil {
		fmt.Fprintf(os.Stderr, "fab: %v\n", err)
		return exitcode.Error
	}
	model, order, err := equipment.Build(census, opts.references, opts.gates, opts.templates, ".")
	if err != nil {
		fmt.Fprintf(os.Stderr, "fab: %v\n", err)
		return exitcode.Error
	}
	totals := jsonx.Map(model["totals"])
	switch {
	case opts.json && opts.search != "":
		printJSON(equipment.Search(model, opts.search))
	case opts.json:
		printJSON(model)
	case opts.search != "":
		hits := equipment.Search(model, opts.search)
		fmt.Printf("%d of %d rows match %q\n", len(hits), pyfmt.ToInt(totals["rows"]), opts.search)
		for _, row := range hits {
			if _, isRow := row["family"]; isRow {
				fmt.Printf("  %s  [%s/%s]  %s\n", pyfmt.Text(row["id"]),
					pyfmt.Text(row["family"]), pyfmt.Text(row["confidence"]), pyfmt.Text(row["model"]))
				fmt.Printf("    %s\n", pyfmt.Text(row["statement"]))
				record := strings.Join(jsonx.Texts(jsonx.Map(row["resolution"])["source"]), ", ")
				if record == "" {
					record = "MISSING"
				}
				fmt.Printf("    record: %s\n", record)
			} else {
				target := pyfmt.Text(row["gate"])
				if target == "" {
					target = pyfmt.Text(row["new_metric"])
				}
				fmt.Printf("  %s  [improvement/%s]  %s\n", pyfmt.Text(row["id"]),
					pyfmt.Text(row["area"]), pyfmt.Text(row["authority"]))
				fmt.Printf("    %s\n", pyfmt.Text(row["statement"]))
				fmt.Printf("    target: %s\n", target)
			}
		}
	case opts.out != "":
		if err := os.WriteFile(opts.out, []byte(equipment.RenderMarkdown(model, order)), 0o644); err != nil {
			fmt.Fprintf(os.Stderr, "fab: %s: %v\n", opts.out, err)
			return exitcode.Error
		}
		fmt.Printf("wrote %s\n", opts.out)
	default:
		fmt.Println(equipment.Summarize(model, order))
		if opts.verbose {
			fmt.Println()
			fmt.Println(equipment.Describe(model, order))
		}
	}
	if pyfmt.ToInt(totals["gaps"]) != 0 || pyfmt.ToInt(totals["checks_failed"]) != 0 {
		return exitcode.Incomplete
	}
	return exitcode.OK
}
