# 07. DPU offload drift: it worked last month

Symptom: NCCL is fine, tenant throughput collapsed, `dmesg` is clean, and nobody changed
anything. The usual cause is a driver, firmware, kernel or OVS package update that reset a
DPU setting nobody scripted.

## First move

```sh
fab verify --targets role:gpu-node --profile dpu-node
fab diff --targets role:gpu-node --baseline /var/lib/fade/fabric/accepted-metrics.json
```

`dpu.switchdev` degrade + `dpu.offload_flows` warn + a clean underlay is the signature of
drift: the offload is gone, the fabric is not.

## What to check, in order

1. **`dpu.switchdev` degrade** — the eSwitch is back in legacy mode.

   ```sh
   devlink dev show
   for d in $(devlink dev show); do devlink dev eswitch show $d; done
   ```

   `mode legacy` after a driver reload is the common one: the mode is not persistent across
   a driver unload on some kernels, and the mlx5 reload during an update unloads it.

2. **`dpu.representors` warn with `representor_count: 0`** — mode is switchdev and the
   representors are gone. Firmware updates and SF teardown destroy them; OVS then has ports
   that no longer exist. The ports are created by the same script that set switchdev mode;
   find the script, and find out what runs it after boot.

3. **`dpu.peermem` degrade** — `nvidia_peermem` is not loaded.

   ```sh
   lsmod | grep -E 'nvidia_peermem|peermem'
   ls /sys/kernel/mm/memory_peers
   modinfo nvidia_peermem
   ```

   A DKMS rebuild against a new kernel is the usual cause: the module exists for the old
   kernel only. The GPU is then out of the RDMA path, and the collective pays for it in
   host RAM copies.

4. **`dpu.offload_flows` warn** — the pipeline is up and OVS has no offloaded flows.

   ```sh
   ovs-appctl dpctl/dump-flows -m | grep -c 'dp:doca\|dp:offloads'
   ovs-vsctl get Open_vSwitch . external_ids:hw-offload
   ovs-appctl dpctl/show
   ```

   `hw-offload` set in `conf.db` is not enough: the OVSDB schema/service restart can drop it,
   and a datapath that came up as `netdev` instead of `doca` silently stops offloading.

5. **`dpu.arm_side_reachable` in the artifact** — if the DPU's Arm side stopped answering, the
   offload is running on hardware nobody is administering. Check the Arm-side firmware
   version against the host driver's supported pair before touching anything else.

## The fix, written down

Every one of these settings has to be set by a script that runs **at boot** and verified by
`fab verify` **on a schedule**. A DPU configuration that lives in shell history is a
configuration that ends when the box updates.

```sh
# what a schedule looks like: read-only, exit 0 pass, 1 warn, 2 block
fab verify --targets role:gpu-node --profile dpu-node   # metrics.json lands in the run dir
```

Then keep the artifact: `fab diff` between last night and tonight names the field that moved,
which is the change that caused the outage.

## Proof it is fixed

`fab verify --profile dpu-node` passes, `dpu.offloaded_flows` is non-zero, and `fab diff`
against the accepted baseline shows no drift on `eswitch_mode`, `representor_count`,
`peermem_loaded`, `offloaded_flows`.
