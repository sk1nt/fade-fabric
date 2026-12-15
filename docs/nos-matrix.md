# NOS vendor matrix: what each platform can answer

`fab` speaks to a network OS with one transport (`nos-cli`: a single SSH exec channel, the
command on stdin, the pager disabled in the channel) and a per-vendor command table in
`config/nos_templates.json`. The table is the whole difference between a tool that works on
five NOSes and a tool that works on one.

## What each vendor answers

| canonical key | arista | cisco-nxos | cisco-iosxr | sonic | epzg |
|---|---|---|---|---|---|
| `overlay.vteps` | `show vxlan vrf` | `show vxlan remote-mac summary` | `show l2vpn bridge-domain brief` | `show vxlan remote-mac` | `show bridge-table` |
| `overlay.vnis` | `show vxlan vni` | `show vni` | `show l2vpn xconnect group brief` | `show vxlan vni` | `show vni` |
| `overlay.peers` | `show bgp l2vpn evpn summary` | `show bgp l2vpn evpn summary` | `show bgp l2vpn evpn summary` | `show bgp summary` | `show bgp l2vpn evpn summary` |
| `net.interfaces` | `show interfaces description` | `show interface brief` | `show interface brief` | `show interfaces status` | `show netdev` |
| `net.lldp` | `show lldp neighbors detail` | `show lldp neighbors` | `show lldp neighbors` | `show lldp table` | `show lldp` |
| `ptp.boundary_clock` | `show ptp` | `show ptp brief` | `show ptp clock` | `show ptp mode` | `show ptp` |
| `tenancy.vrfs` | `show vrf` | `show vrf all` | — | `show vrf` | `show vrf` |
| pager suppression | `\| no-more` (suffix) | `terminal length 0` (prefix) | `terminal length 0` (prefix) | none needed | `no page` (prefix) |

`spec.pager_style()` classifies the configured text: a `|`-prefixed string attaches to the
command and **always works**; anything else is a session prefix, which over a fresh exec
channel is best-effort. Prefer the suffix form when a vendor supports it.

## What no NOS answers, and what happens then

Every vendor block lists `unavailable`: `pci`, `gpu`, `rdma`, `dev`, `storage`, `sched`,
`topo`, `limits` (and `dpu` on all five). A NOS box has no `/proc`, no `lspci`, no
`/sys/class/infiniband`. `fab` does not fake it:

* the section is **absent** from the artifact, not empty, not zero;
* every gate whose `requires` names that substrate reports `skip` with
  `substrate absent: <name>`;
* `fab map` builds the topology from `net.*` and the LLDP/vendor adjacency captures, and
  says which edges are unverified.

The switch profile is deliberately narrow for this reason: `topo.oversubscription`,
`topo.uplink_min`, `topo.link_discovery`, `net.mtu_jumbo`, `net.rx_counters_clean`,
`ptp.clock_source`. Anything wider would be a gate that can only ever skip.

## Degradations to expect, by vendor

| vendor | degradation | consequence |
|---|---|---|
| arista | no `python3` on EOS: the POSIX probes' JSON post-processing is unavailable, and captures are text | table parsing is `overlay.parse_table`, so a column rename in a new EOS release shows up as a missing field, not a wrong number |
| cisco-nxos | `show vni` output shape changes across releases (9.3 vs 10.x) | compare the artifact across runs; a field that vanishes is a parser gap, not a fabric change |
| cisco-iosxr | no VRF/VNI table in the shipped template: IOS-XR is a transport/PE box, not a VTEP | `tenancy.*` gates skip on IOS-XR targets; profile them as `switch`, not `tenant` |
| sonic | `show` is a Python CLI over Redis: a slow box truncates long tables, and `show bgp summary` has no EVPN AFI | verify `overlay.peers` row count against the configured peer list; a table that stops mid-list is a capture problem |
| epzg | `show netdev` is a JSON-lines dump, not a table | `overlay.parse_table` yields nothing; the raw text is in the artifact and the diff catches changes |

## Adding a vendor

1. Add the block to `config/nos_templates.json`: `transport`, `privilege`, `pager_off`,
   `detect`, `unavailable`, `commands` (`spec.load_templates` refuses a block missing any).
2. Put `<vnet>` / `<vni>` placeholders in commands that need them; `spec.fill_template`
   raises on an unfilled placeholder, and `collect.collect_vendor` records the raise as
   `skipped` on that key rather than shipping a command that reads real and returns garbage.
3. Capture one artifact from a real box and commit it as `tests/fixtures/nos/<vendor>.json`,
   and add a case that runs that artifact through `overlay.build`. The vendor contract lives
   in `internal/spec` (and `cmd/fab`): every template must answer `overlay.vteps` and
   `overlay.vnis`, and every non-Linux block must declare `pci` and `gpu` unavailable. A
   template that parses its own committed capture is a template that parses the box, so a
   release that renames a column fails a test and not a fabric.
4. Add the vendor to the matrix above, naming the command and the degradation.

A template is a claim. The committed artifact is the proof, and the test is what keeps the
claim honest when the vendor changes a column.
