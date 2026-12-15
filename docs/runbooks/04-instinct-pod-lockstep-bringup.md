# 04 — Instinct pod lockstep bring-up: domains, stack-set, quarantine, and the MAS hard line

A 64-GPU rack-scale Instinct pod (EPYC hosts, Pensando Salina DPUs, Pensando Vulcano 800G
AI NICs, a UALoE scale-up domain, liquid cooling) rotating onto a new software/firmware
stack. Three problems, three artifacts, one rule: **`fab` measures and judges; it does not
orchestrate, and admission is a gate verdict, never an agent opinion.**

## 1. Separate the responsibilities — and the failure domains

`fab map` writes `domains.json` per target: five domains, each with the checks that own
it, its blast radius, and its admission impact.

| domain | owns | blast radius | admission impact |
|---|---|---|---|
| `dpu-salina` | front-end packet processing, host CPU offload, DPU-managed NVMe | front-end bandwidth and offload; not the scale-out fabric | `degrade-node` |
| `ainic-vulcano` | the scale-out rails that carry the collectives | one rail per NIC; a NIC fault costs that rail's share of every collective | `drain-rail` |
| `ualoe-scaleup` | the rack scale-up domain: stations across trays, vPods | degrades to the surviving station count; a tray event is degraded, not dead | `degrade-domain` |
| `host-gpu` | EPYC hosts, Instinct GPUs, thermal, power | the node's own compute; a throttling GPU slows every collective it joins | `quarantine-node` |
| `fabric-planes` | the leaves and spines between the rails | a plane carries a fraction of every sprayed flow; losing one degrades, not kills | `drain-plane` |

`fab domains` prints the view. A domain the census did not read is `unmeasured` — a
coverage gap, never a pass. The gates over it: `domain.degraded_zero` (block) fails the
pod when any domain is degraded — a rail under the published shape, a GPU throttling in
dmesg — because that is a finding about the pod, not about one node.

## 2. Keep the stack in lockstep without false timeouts

The stack-set is the named version-set the pod converges to: `kernel`, `bios_ifwi`,
`gpu_vbios`, `rocm`, `nccl`, `penso_nic_fw`, `nos` (`swmatrix.STACK_COMPONENTS`). The
census reads BIOS/IFWI and GPU VBIOS from DMI/`nvidia-smi`, Pensando NIC firmware from
`ethtool -i` on the ionic/pensando driver; `fab sw` prints the stack-set per component
and `sw.stackset_converged` (block) fails the pod when a stack component sits at two
versions outside the declared rollout window.

Updates take 30–60 minutes, so the ledger judges **liveness, not wall clock**:

```sh
fab stackup record --target gpu-07 --component bios_ifwi --event start
fab stackup record --target gpu-07 --component bios_ifwi --event progress --note "512/4096 MiB"
fab stackup record --target gpu-07 --component bios_ifwi --event complete --version 1.4.2
fab stackup judge          # per-node phase: pending/upgrading/upgraded/verified/quarantined/admitted
```

A component whose last event is older than `--stall-s` (default 3600) is `stalled` —
named, not failed. A `fail` event quarantines. A component the matrix then reads at a
version other than the one the ledger completed at quarantines regardless of the ledger:
a half-upgraded node is quarantined by definition.

## 3. Quarantine before admission

The phase order is `upgraded -> verified -> admitted`, and only `admitted` is
scheduler-visible. `verified` requires the ledger complete **and** the run's verify
verdict `pass`; `admitted` requires an explicit event, e.g.
`fab stackup record --target gpu-07 --component bios_ifwi --event admit`.
Nothing promotes a node by inference, so a half-upgraded node cannot slip into the
scheduler: the matrix quarantines it, and the scheduler reads the phase, not the
updater's exit code.

## 4. Where the MAS assists, and where the hard line is

`fab agent --phase bringup` (and `fab mas-brief`) hand a MAS agent a read-only brief:
the stack-set, the per-node phases, the domain verdicts, the failing gates — with the
contract inside it.

| the MAS may | the hard line |
|---|---|
| read the brief and the artifacts | never admit a node: admission is `fab stackup judge` + an explicit admit event |
| correlate switch counters, Redfish/BMC, GPU traces | never change a gate or a threshold |
| propose next steps, narrate the rollout | never mutate fabric state or write a run artifact |
| surface conflicting signals | conflicts are arbitrated by measured gate verdicts, not agent confidence |

One writer per domain: every artifact in the run directory is written by `fab`. An agent
that correlates faster cannot also mutate, because there is no write path in the brief.

## 5. The Go control plane

The same commands run from the static binary: `fab domains`, `fab stackup record`,
`fab stackup judge`, `fab mas-brief`. The Go and Python outputs are byte-identical
on the same tree (verified by `go test ./internal/stackup ./internal/domains`); the ledger line
is the same JSONL either way.
