# 06 — Helios rack bring-up: Digital Rebar provisioning into the stack-set ledger

A Helios rack (72 × MI455X on one UALoE domain, runbook 04's pod shape) comes up in two
halves: **Digital Rebar images the machines**, and **the stack-set ledger rotates the
stack onto them**. `fab` owns neither half — it reads the first and judges the second.
This runbook is the seam between them: what the provisioner's record has to say, what
`fab rebar` does with it, and the three findings that stop a bring-up before admission.

## 1. The provisioner is a source, not a driver

Digital Rebar runs the bring-up workflow on every machine in the rack. `fab` never
orchestrates it: no rebar API call mutates a machine, no workflow is triggered from here.
The integration is one read — a snapshot of the provisioner's own machine record — and
the artifact it writes:

```sh
fab rebar --snapshot drp-machines.json     # build rebar.json at the run root
fab rebar                                  # print the built view again, no snapshot
```

`rebar.json` is rack-level, like `stackup.json`: one snapshot covers the whole rack, so
every target in the run is gated over the same numbers. The snapshot is the DRP machine
list — `{"machines": [...]}` or the bare API list — and every field is optional except
the name: a machine the snapshot does not name is not in the model, and a field the
snapshot does not carry is absent, never zero.

## 2. Three findings stop a bring-up

| finding | verdict | gate | why it stops |
|---|---|---|---|
| a machine whose phase has not advanced within the stall window (default 3600 s) | `stuck` | `rebar.stuck_zero` | an imaging that hangs is a bring-up that has stopped: the node is neither imaged nor failed, and the ledger cannot judge it |
| a machine in the `error` phase | `errored` | `rebar.errored_zero` | the node was never imaged: it does not exist to the stack-set ledger, and a rack with a hole in it is not a rack |
| two versions of the bring-up workflow across the rack | `skew` | `rebar.no_workflow_skew` | a Helios rack converges on one workflow version the way it converges on one kernel: two versions is two stacks, and lockstep is the point |

Stalled is liveness, not wall clock — the same rule the stack-set judge uses, because a
60-minute imaging is normal and a 60-minute silence is not. `--stall-s` widens the
window for a rack whose images are large.

## 3. Handoff: imaged is not admitted

A machine in `provisioned`/`done` has finished imaging. It is **not** in lockstep until
the stack-set ledger has seen it:

```sh
fab stackup record --target helios-03 --component kernel --event start
```

`fab rebar --snapshot drp-machines.json` cross-reads every target's `stackup.jsonl` and marks each done
machine `handoff=closed` or `handoff=open`; `rebar.handoff_closed` fails the rack while
any done machine is open. With no ledger in hand the check is `unmeasured` — a coverage
gap, never a pass — and the gate skips on its substrate rather than reading a zero.

The order is therefore: **imaged → ledger start → verified → admitted**, and admission
stays an explicit event (runbook 04 §3). Digital Rebar finishing a machine is not
admission; it is the handoff that makes admission possible.

## 4. Where the MAS sees it

`fab agent --phase bringup` (and `fab mas-brief`) carry the provisioning view in the
brief: per-machine phase, verdict and handoff, and the workflow versions. The contract is
unchanged — the agent reads and correlates, it never re-images, never admits, never
writes: `rebar.json` is written by `fab`, and a machine leaves `handoff=open` only when
the ledger says so.

## 5. The Go control plane

`fab rebar --snapshot drp-machines.json` builds the same `rebar.json` at the same
path, and the two writers are byte-identical on the same snapshot (graded in
`internal/rebar`'s golden-bytes test against the committed fixture). The verdicts, the
stall window and the handoff rule are the same numbers in both languages.
