# 05 — MRC spraying incident triage: attribute the spray, degrade-vs-kill, and the MAS hard line

MRC (multi-rail congestion) sprays every collective's flows across the pod's rails and
planes, so a degraded collective is never "the fabric is sick" — it is a specific rail,
plane or domain carrying less than its share. This is the triage half of the Instinct-pod
MAS work. It reuses the bring-up half's domain model (`domains.json`) and its contract
verbatim: **`fab` measures and judges; it does not orchestrate, and admission is a gate
verdict, never a triage opinion.**

## 1. Attribute the spray to a domain

`fab map` writes `triage.json` per target from the domain model. A spraying incident is
attributed only to a domain the census called `degraded`:

| domain | admission impact | a spray incident does |
|---|---|---|
| `ainic-vulcano` | `drain-rail` | degrades — the collective loses that rail's share |
| `fabric-planes` | `drain-plane` | degrades — a plane carries a fraction of every sprayed flow |
| `dpu-salina` | `degrade-node` | degrades — front-end bandwidth, not the scale-out fabric |
| `ualoe-scaleup` | `degrade-domain` | degrades — the scale-up domain to its surviving stations |
| `host-gpu` | `quarantine-node` | **kills** — a throttling or Xid GPU leaves the node out of admission |

An `unmeasured` domain is a coverage gap, never an incident: it is never attributed. An
`ok` domain carried its share of the spray. `fab triage` prints the view — verdict first,
then each attributed domain with its severity, blast radius and owning checks.

## 2. Name the rails and planes the spray touched

When a spraying capture (`spray.json`, `fade-fabric.spray-evidence.v1`) is present, its
per-rail and per-plane counters are echoed: which carried flows, which dropped or
congested. Without one, the evidence is derived from the domain model and **named as
derived** — a domain verdict with no per-rail counters is a finding, never a manufactured
number.

```sh
fab triage                       # the spraying-incident view of the newest runs
fab triage --brief               # the read-only MAS triage brief JSON (correlation + causes)
fab --results <dir> triage          # the same view, pinned to one run directory
fab --results <dir> triage --brief   # the same brief, pinned to one run directory
```

## 3. Move a killed node through the stack-set

A spraying incident that kills — a GPU that fell off the bus — is recorded into the
stack-set ledger, and the judge reads it quarantined:

```sh
# stackup.quarantine records a `fail` event naming the cause
fab stackup quarantine --target pod-01 --component host-gpu --reason "Xid 79: fallen off the bus"
fab stackup quarantine --target pod-01 --component host-gpu --reason "Xid 79"
fab stackup judge --stall-s 3600   # pod-01 -> quarantined, reason names host-gpu
```

The node leaves the scheduler on the next judge. Only an explicit `admit` on a ready
node — complete, unfailed, on-set, verify `pass` — moves it back. Triage never admits.

## 4. The MAS hard line

`fab agent --phase triage` hands the run to the model with a bounded brief
(`agent.triage_brief`): the triage model, the candidate root causes narrated from the
attributions, and the contract. The agent may read, correlate, summarize, propose next
steps and narrate; it may **not** admit nodes, change gates, mutate fabric state or write
artifacts. Conflicting recommendations are arbitrated by measured gate verdicts, not by
agent confidence. There is no write path in the brief: an agent that correlates faster
cannot also mutate.
