# Fabric layouts

The physical layer: where a switch lives, how a fiber leaves a node, what a rack holds, how a
row is dressed, and what changes when the fabric gains a tier. One page per plane, plus the
physics that belongs to neither vendor.

These pages sit **under** the build sheets, not beside them. A sheet answers *how many* (nodes,
leaf sets, transceivers, kW) by arithmetic over a published shape; a layout page answers *where*
and *in what order the copper and light run*, and names the gate that turns when the layout is
violated.

## Files

| page | plane | drawn from |
|---|---|---|
| [rack-and-cabling.md](rack-and-cabling.md) | vendor-neutral | EIA-310 / ETSI / TIA mounting and cabling standards, IEEE and IEEE 802.3 reach classes, vendor optics power figures as published in [../sizing-limits.md](../sizing-limits.md) |
| [amd-instinct.md](amd-instinct.md) | AMD Instinct MI300X / MI350X scale-out | [../../amd/designs/instinct-scale-out.md](../../amd/designs/instinct-scale-out.md), [../../amd/designs/mi350x-scale-out.md](../../amd/designs/mi350x-scale-out.md), [../../amd/network.md](../../amd/network.md), the `amd-instinct` profile in [../../config/gates.json](../../config/gates.json) |
| [oci-frontend.md](oci-frontend.md) | OCI front-end fabric, one region pod | [../oci-frontend.md](../oci-frontend.md), [../dc9k-9000.md](../dc9k-9000.md), [../../oracle/README.md](../../oracle/README.md), the `oci-frontend` profile in [../../config/gates.json](../../config/gates.json) |

## What a layout page claims, and how loudly

Every claim carries one of three labels, and the label is not decorative — it is the difference
between a number a reader can quote and a number a reader must check.

| label | means | example |
|---|---|---|
| **published** | a named external source says it. Where the repo keeps authorities, it is in [../references.md](../references.md) | 400G-DR4 reaches 500 m on single-mode |
| **modeled** | arithmetic over published shapes, reproducible in this repo | 2,048 nodes at radix 64, two tiers: `radix²/2` |
| **inferred** | layout reasoning, no source states it; the arithmetic is shown so the reader can disagree | a 500 mm frame is a cable budget that 16 MPO jumps spend |

A layout page **never** asserts anything about a vendor's own internal lab, cluster count,
topology, gate thresholds, or lab configuration. That is not public record, and a repository
this public is not where a guess about it belongs. The public product, sizing and design record
is the whole ceiling of what any of us can cite.

## The anti-drift rule

Counts are never retyped into a layout page as bare numbers: they are cited from the generated
sheet they come from, and the sheet is pinned to its generator
([../../ci/gen_amd.py](../../ci/gen_amd.py)).
A layout page that restates a bill of materials is a second copy that will disagree first.

```sh
make gen-docs                               # regenerates the docs/ sheets
python3 ci/gen_amd.py                       # regenerates the amd/ sheets
fab design --designs config/designs/oci-frontend.json
fab verify --profile oci-frontend --explain-skips
fab verify --profile amd-instinct --explain-skips
go test ./cmd/fab                           # links resolve, commands parse
```

`cmd/fab/docs_test.go` walks every page under `docs/` and fails on a relative link that resolves
to nothing and on a `fab` command the CLI parser refuses. That is the machine behind the rule.

## What stays out of the tree

`docs/drills/`, `drills/`, `prep/`, `scratch/` and `*.drill.md` are in `.gitignore`. Personal
prep notes and drills are private; this repository is MIT and public, and a layout page has no
business carrying them. Nothing in a tracked page cites them.
