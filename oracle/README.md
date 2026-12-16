# OCI frontend fabric: the discovery, saved

A self-contained snapshot of the OCI frontend-fabric environment this repo models. The
source of truth is the repository (`fade-fabric`, `main`); this folder is a snapshot and it
is regenerable byte for byte by `python3 ci/gen_pack.py oracle`, which computes the joins, copies
the pages and writes `MANIFEST.sha256`. The rule that picks the joins is in that script and nowhere else: an
authority is OCI's when its publisher is `Oracle`, a practice is OCI's when the authority
it cites is OCI's, and a gate is in scope when the `oci-frontend` profile names it.

| file here | source in the repo | what it is |
|---|---|---|
| `oci-frontend.md` | `docs/oci-frontend.md` | the generated build sheet, top to bottom |
| `oci-frontend-request.json` | `config/designs/oci-frontend.json` | the request the sheet is derived from |
| `runbook-04-oci-frontend-change.md` | `docs/runbooks/04-oci-frontend-change.md` | the MOP for a change to the fabric |
| `oci-equipment.json` | `config/oci-equipment.json` | the equipment census: rows, capture recipes, improvements, provenance |
| `oci-equipment.md` | `docs/oci-equipment.md` | the generated census page |
| `gate-profile-oci-frontend.json` | `config/gates.json` | the `oci-frontend` profile (36 ids: 12 block, 17 degrade, 7 warn) joined to the gate definitions it resolves to |
| `references-oci.json` | `config/references.json` | the 39 OCI authorities (revision 4) |
| `practices-oci.json` | `config/best_practices.json` | the 40 practices (revision 3) that cite those authorities, with their enforcement block |
| `MANIFEST.sha256` | - | sha256 of every file above, so drift against the repo is detectable by `cd oracle && sha256sum -c MANIFEST.sha256` |

## The environment, in numbers

From `fab design --designs config/designs/oci-frontend.json` (the same model the page renders):

| item | value |
|---|---|
| GPUs / nodes | 9,000 / 1,125 (8-GPU shape, 2 x 100 Gb/s frontend NICs) |
| fabric | two-tier Clos, radix 64 @ 400G, non-blocking 1:1 |
| leaf sets / leaves / spines | 36 / 72 / 36 |
| server links / uplinks / transceivers | 2,250 / 2,304 / 9,108 |
| tenants / VNIs | 24 / 48 (route targets 65000-65023) |
| IT power / cooling | 13,500 kW, DLC at 48 kW per rack |
| headroom | 2,048-node tier-2 capacity = 16,384 GPUs, 1.8x the offer |

The plane split matters: the frontend fabric carries the cloud services (VCN overlay, DRG
hub, FastConnect, Private Link, load balancers); the RDMA cluster plane for the GPU offer is
a separate fabric and is not sized on this page. The node is 8 GPUs on one baseboard with
**two** frontend NICs, so `design.build` sizes 2 rails, not the 8 of the HGX rail-optimised
sheet: 9,000 GPUs ride behind a frontend plane of 4,554 links, 9,108 transceivers.

Corpus, from `fab references` and `fab practices` (both exit 0):

* 80 authorities over 15 subsystems and 17 publishers, revision 5; 66 of 76 gates cited, 10
  uncited, **0 gaps**; 39 of the authorities are the OCI frontend's, spread over
  cloud-networking (26), accelerators (9), rdma (8), multitenant (7), observability (7),
  security (7), methodology (7), switches (6), software (5), evpn (2), overlay (1) and
  collectives (1): the OCI Network Architecture and Maximum Availability whitepapers, VCN,
  DRG, FastConnect (overview, resiliency, requirements, FAQ, security), Private Link, Load
  Balancing, Supercluster, Regions/AD/FD, Resource Manager, Network Validator, Extreme
  Reliability, the GPU quick starts (`H100`, `H200`, `GB200`, `MI300X`, and the index),
  Compute Cloud@Customer's pod network, the Private Cloud Appliance spine, the verified-CPE
  matrix and the Juniper MX CPE recipe, the Acceleron multi-planar / multipath-RC /
  AI-at-scale papers and the zettascale statement, RFC 4271/7606/4273/9466/8674/7348/9391,
  OpenConfig gNMI and its telemetry tree, NetFlow v9/IPFIX, sFlow, MGMT-FLOW, Prometheus
  alert fences, gRPC, Terraform, the OCI Ansible collection and SDK, GitLab CI and Terraform
  plan JSON.
* 95 practices over 21 areas, revision 4, tiers baseline 59 / recommended 25 / advanced
  11, **0 gaps**; 40 of them cite an OCI authority, over 11 areas: frontend 9,
  cloud-connectivity 7, security 5, observability 4, capacity 4, methodology 3, rdma 3,
  automation 2, operations 1, switches 1, collectives 1.

Census, from `fab equipment` (exit 0): `fade-fabric.equipment.v1` revision 2, **35 rows over
6 families** (11 switch roles, 5 GPU shapes, 8 verified CPEs, 5 control planes, 5 network
planes, 1 UALoE family), **25 stated and 10 inferred**, citing 29 authorities and 11 gates, plus **14
improvements** to this repo's own instrumentation (9 need a new census key, 10 keys
declared); **0 gaps**. Every row names how it is known and cites the authority behind it;
the shape NIC split (`BM.GPU.H100.8` 1 x 100 G host against 8 x 2 x 200 G cluster, `H200.8`
1 x 100 G against 8 x 1 x 400 G, `GB200.4` InfiniBand 4 x 400 G, `MI300X.8` with its
375.21 GB/s two-node RCCL reference), the Compute Cloud@Customer pod, the PCA Nexus
9336C-FX2 spine, the FastConnect edge contract and the verified-CPE firmware floors are the
record the rows rest on.

The sheet's 12 layers, in reading order: region/availability domain/fault domain; utility,
power and cooling; rack and row; frontend underlay (eBGP, dual stack, 1:1); EVPN/VXLAN tenant
contract; cloud edges (VCN, subnets, DRG hub, private endpoints); hybrid edges (FastConnect,
IPsec); separation of planes (frontend vs cluster/RoCEv2); segmentation and rulebase hygiene;
telemetry, SLIs and SLOs; automation, canaries and change control; software, firmware and
skew - then the tenant model, the service layers (GPUaaS, PaaS, VCN connectivity, DRG and
hybrid edge, security, observability), the staging waves, and how every layer gets proven.

## How to regenerate (and why the snapshot cannot lie)

```sh
make gen-docs                                             # every page, all five
fab references --out docs/references.md                   # identical bytes
fab practices --out docs/best-practices.md                # identical bytes
fab equipment --out docs/oci-equipment.md                 # identical bytes
fab design --designs config/designs/oci-frontend.json --out docs/oci-frontend.md
python3 ci/gen_pack.py oracle                                  # this folder, and its manifest
```

`go test ./internal/design ./internal/practices ./internal/references ./internal/equipment`
fail when a committed page is not what the code renders, so the repo copy and this folder move
together, and `MANIFEST.sha256` pins the folder to the bytes the generator wrote.
`bash ci/run_local.sh --quick` is the repo's quick gate: a tool that is not installed is a
named skip, never a silent pass, and the exit status is the worst verdict actually earned.

## Status of the discovery

Nothing about OCI's silicon is measured from here: this is a discovery built from the public
record, and every number in this folder traces to a URL in `config/references.json`, a gate
in `config/gates.json`, or a row in `config/oci-equipment.json` marked `stated` (the
publisher states it) or `inferred` (this repo derived it, and names what from). What is
green: 80 authorities (revision 5, 0 gaps), 95 practices (revision 4, 0 gaps), 36 resolved
gates in the `oci-frontend` profile, 35 census rows (revision 2, 0 gaps), and a design sheet
whose BOM is arithmetic on the published shape. What is not green: 10 of the 76 gates have no
authority behind them, 10 census rows are `inferred` and only become `stated` when a probe
reads them off a box, and 9 of the 14 census improvements need a census key this repo does
not collect yet - so the CPE inventory, the administration-plane separation, and the per-shape
NIC split are recorded, not verified.
