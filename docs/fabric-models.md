# The fabric model: one object, one description

`fab map` derives one artifact **per target**: a box can only describe itself over a shell.
A fabric is not a list of boxes. The interesting numbers exist between two of them --
which switch port a node's rail lands on, how many VTEPs share a VNI, what the peak
`all_reduce` was, and which stage has no capture at all.

`fab model` merges the per-target artifacts with the inventory (`config/hosts.json`) into
one description of the whole thing, and prints it as prose.

```sh
fab model                        # one summary line, the checks, and the gaps
fab model --walkthrough          # the narrative below
fab model --json                 # the payload itself
fab model --walkthrough --out docs/fabric-models.md   # regenerate this page
```

## The payload (`schema: fade-fabric.model.v1`)

| field | what it is |
|---|---|
| `fabrics[]` | targets grouped by `fabric`: nodes, VTEPs, GPU count each |
| `nodes[<name>]` | GPUs, GPUs per root complex, PCIe width/gen, accelerator links (NVLink/xGMI: fan-out, full mesh), rail layout, NICs with a stated speed, rail vs interface bandwidth and which basis was used, VNI/VRF/tenant membership, DPU device count, the switch ports it is seen on |
| `switches[<name>]` | downlinks, uplinks, radix, oversubscription, the ports and nodes it is seen attached to, and **which captures named it** |
| `links[]` | every LLDP link, deduplicated: two targets that saw the same link count it once, because a duplicate doubles every bandwidth claim built from the list |
| `overlay` | the union of VNI, VTEP and tenant views, with each VNI's VTEP count and which targets can see it |
| `stages` | fan-out at each stage: `node`, `leaf`, `overlay`, and the `clos` tier plan from `config/fabric_design.json` |
| `bench[<name>]` | peak bus bandwidth per op with its size, the versions that produced it, PCIe H2D/D2D, and the ops **not** measured with the reason |
| `totals` | nodes, GPUs, switches, links, VNIs, VTEPs, tenants, aggregate rail bandwidth, software skew, gate fail/skip counts |
| `checks[]` | `model.substrate`, `model.wiring`, `model.adjacency`, `model.overlay`, `model.collectives`, `model.software` -- pass / fail / skip, with the detail |
| `gaps[]` | everything the artifacts never said, as sentences an operator can close |

Two rules the model will not bend:

1. **Nothing is inferred across targets.** If node A's LLDP names `leaf-1` and node B's
   names `leaf-2`, the model reports two leaves. If no capture names a switch, the model
   says the underlay is unmapped -- it does not assume a Clos.
2. **A gap is a finding, not a zero.** A target with no artifacts, a GPU node reporting no
   GPU, an inventory that expects 8 GPUs where the box says 4, a component nobody reported,
   an unmeasured collective: each one appears in `gaps[]` with the command that closes it.
   A fabric description that fills its own holes is how a commissioning sign-off gets
   signed on a fabric that was never measured.

`fab model` exits non-zero when a **check fails** (a 4-wire node on a GPU-node fabric, a
version skew, a rail that contradicts the design). Gaps alone exit 0: a gap is an honest
statement about coverage, and a run is allowed to be incomplete.

## The worked example

Generated, not typed: `go test ./internal/model`. It is the output of
`model.walkthrough()` over a mock fleet -- two 8-GPU nodes, one leaf, one VNI, one tenant,
one measured `all_reduce` -- so the sentences below are lookups into the model, and they
cannot drift from the artifact they were generated from.

## Fabric model: rack-a

2 nodes, 16 GPUs, 1 switches, 2 links, 1 VNIs, 2 VTEPs, 1 tenants.

> model: 2 nodes (16 GPUs) in 1 fabric(s), 1 switches, 2 links | node: 4 GPUs/root, x16 gen5, rails 8, 8-wire True | leaf: 32 downlinks, 16 uplinks, oversub 2.0 | overlay: 1 VNIs, 2 VTEPs, BUM 0 | 6400 Gb/s of rail bandwidth | 2 tiers at radix 64 for 256 nodes | gaps 0

## Fabrics

- `rack-a`: 2 nodes, 16 GPUs, 2 VTEP(s): gpu-01, gpu-02

## One node

- `gpu-01` (10.20.0.11): 8 nvidia GPU(s), 4 behind one root complex, PCIe x16 gen5, nvlink fan-out 7 (full mesh); rails 8 @ 400.0 Gb/s, 3200 Gb/s from the rails, local NIC per GPU True
- `gpu-02` (10.20.0.12): 8 nvidia GPU(s), 4 behind one root complex, PCIe x16 gen5, nvlink fan-out 7 (full mesh); rails 8 @ 400.0 Gb/s, 3200 Gb/s from the rails, local NIC per GPU True

## One packet

- `gpu-01` reaches the fabric on leaf-1:Ethernet31
- `gpu-02` reaches the fabric on leaf-1:Ethernet32
- `leaf-1`: 32 server-facing ports, 16 uplinks, radix 48, oversubscription 2.0; attached: gpu-01, gpu-02
- inside a node: NVLink fan-out 7, full mesh True; off-node traffic takes the rail

## One collective

- `gpu-01`: all_gather 341.9 Gb/s busbw at 1073741824 B, all_reduce 372.4 Gb/s busbw at 2147483648 B (cuda 13.2, driver 570.172.08, nccl 2.28.7, nccl_tests v2.17.6)
  - carried: H2D 212.0 Gb/s, D2D 690.0 Gb/s, overlay RTT 42 us, overlay TCP 312.4 Gb/s
  - not measured: alltoall (binary alltoall_perf absent: build nccl-tests)

## Overlay and tenants

- VNI 1010: 2 VTEP(s); named `train`; BUM 239.1.1.10; seen by gpu-01, gpu-02
- tenant `train`: VNIs 1010, 2 VTEP(s)
- tenant `train` on `gpu-01`: VRF vrf-train, VNI 1010
- tenant `train` on `gpu-02`: VRF vrf-train, VNI 1010

## What this fabric can vouch for

- pass `model.substrate`: 16 GPUs on 2 node(s)
- pass `model.wiring`: 2 node(s) report the standard 8-wire layout
- pass `model.adjacency`: 2 LLDP links, 1 switches named
- pass `model.overlay`: 1 VNIs, 2 VTEPs, max 2 VTEPs on one VNI
- pass `model.collectives`: 2 collective(s) measured: all_gather, all_reduce
- pass `model.software`: no version skew across the fabric

## What the artifacts never said

- nothing: every stage of this fabric has a capture behind it
