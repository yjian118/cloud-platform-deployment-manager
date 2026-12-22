# HostConfig

`HostConfig` (`starlingx.windriver.com/v1`) publishes the merged configuration
of one host so that domain operators can watch it with standard Kubernetes
informers instead of polling System Inventory.

* One `HostConfig` exists per `Host`, with the same name and namespace.
* It is written only by the HostConfig controller of the Deployment Manager
  (see Architecture) and is owner-referenced to its `Host`, so it is
  garbage-collected when the `Host` is deleted. Consumers must not author it.
* `spec` is derived from the composite profile (HostProfile chain plus Host
  overrides), the same data the Host controller reconciles. System Inventory is
  not read to fill it, and discovered hardware is not exposed. Field names and
  types are those of `HostProfile` (the profile types are reused), including
  `processors` and `memory`.
* `spec` always reflects what has **already been applied** to the system,
  per entry of each group, not all-or-nothing. An entry is applied when System
  Inventory accepted its update during a reconcile pass, or already held the
  desired value. When a host is partly configured, for example CPU applied while
  memory is still waiting for a lock, `spec.processors` holds the new values and
  `spec.memory` keeps the previously applied values (and the reverse).
  The Host controller reports at the end of every reconcile pass of an existing
  host, including passes that fail, wait for a monitor, or return early because
  the host is in sync or changes after in-sync are not allowed, so `spec` does
  not lag behind what is applied. After a Deployment Manager restart `spec`
  catches up when the Host controller has reconciled the host once (see
  Restart behavior).
* Granularity: see the table below. The Deployment Manager decides it by
  comparing each entry desired by the composite profile with the profile built
  from the inventory snapshot it already holds (the `DeepEqual` of the profile
  types, as the Host reconcilers do). The published values come from the
  composite profile, never from System Inventory. A group whose reconciler is
  disabled is not applied by the Deployment Manager and is left as published.
  The inventory snapshot is refreshed by the group reconcilers after each
  update, so an entry shows up in the same pass in which it was applied.

* Before any entry is applied, no `HostConfig` is created, so consumers never
  read an empty set as real configuration. On a first partial apply it is
  created with only the applied entries; **an absent entry means "not applied
  yet"**, while a present entry with zero values is a real zero. An entry
  removed from both the desired and the system configuration is removed from
  `spec`; an entry removed from the desired configuration but still on the
  system stays published until it is removed from the system. Because the
  defaults of a host are collected from the system, most attributes are already
  equal on the first pass, so the first `HostConfig` usually carries them.
* Nothing is written when the applied configuration is unchanged, so consumers
  get no needless watch events.
* `status` is written only when the whole `Host` reconcile succeeded and the
  host is in sync: `status.observedGeneration` (the `Host` generation),
  `status.deploymentScope`, `status.lastAppliedToInventory` (time `spec` last
  changed or was first accepted) and `status.conditions[type=Applied]` set to
  `True` (reason `ConfigurationAccepted`). Partial refreshes change `spec` only:
  they do not set `Applied` and do not move `observedGeneration`. `Applied` is
  not reset to `False` while a new change is in progress; that design is open.
* `status.deploymentScope` mirrors the owning `Host`. With `principal` the
  configuration is the current, enforced one. With `bootstrap` it is the
  configuration last accepted by System Inventory and may differ from the live
  system after changes made by other means. Consumers decide by scope whether to
  act.

## Architecture
Two controllers cooperate. Neither calls the API of the other, and only one
writes `HostConfig`.

```mermaid
flowchart LR
    SI[(System Inventory)]
    HC[Host controller]
    ST[(HostConfig store<br/>namespace/name)]
    CH{{signal channel<br/>GenericEvent, identity only}}
    HCC[HostConfig controller]
    API[(Kubernetes API)]
    HC -->|reconcile| SI
    HC -->|1. put state| ST
    HC -->|2. non-blocking send| CH
    CH -->|source.Channel| HCC
    ST -->|read latest state| HCC
    HCC -->|create / patch spec, patch status| API
    API -->|watch Host, own HostConfig| HCC
```

| | Host controller (`internal/controller/host`) | HostConfig controller (`internal/controller/hostconfig`) |
|---|---|---|
| Talks to System Inventory | yes | never |
| Reads | System Inventory, Host, HostProfile | the store, `Host`, `HostConfig` |
| Writes | the store and the signal; `Host` status | `HostConfig` spec and status (including the `Applied` condition) |
| Triggers | `Host` changes, monitors, retries | signals from the Host controller, `Host` create/delete/spec change, any change of an owned `HostConfig` |

* **Store** (`hostconfig.Store`, reached through `hostconfig.Hub`): a
  concurrency safe map keyed by `namespace/name` of the `Host`. Per host it
  holds the desired spec built from the composite profile, the spec built from
  the current profile (the inventory snapshot the Host reconcilers compare
  against), the `Host` generation and `deploymentScope`, whether the host is in
  sync, the pass outcome (`Applying`, `Accepted`, `Waiting`, `Failed`) with a
  failure class (`Transient`, `UserAction`, `StrategyRequired`, derived from the
  error classes of the Host error handler and `ErrSystemAPI.Retry()`), the
  error text and timestamps. It holds no secrets: both specs come from
  `BuildHostConfigSpec`, which never copies board management or credentials.
  Entries exist only for existing hosts, so memory is bounded by the number of
  hosts; an entry is removed when its `Host` is gone.
* **Signal** (`Hub.Publish`, `Hub.Signal`): a buffered channel (256) of
  `event.GenericEvent` carrying only the name and namespace of the host. The Host
  controller writes the store first and then sends without blocking; when the
  channel is full the signal is dropped and counted (`Hub.Dropped`), which is
  harmless because the store holds the latest state and signals for one key are
  coalesced by the work queue. The HostConfig controller receives the channel
  with `source.Channel`.
* **HostConfig controller** reconciles by key: it overlays the spec per entry
  as described above (`AppliedHostConfigSpec(published, desired, current)`),
  writes it only when it changed, creates the `HostConfig` only once something
  is applied, sets the controller owner reference to the `Host`
  (`controllerutil.SetControllerReference`), and patches the status. It owns
  `HostConfig`, so a deleted or hand-edited `HostConfig` is reconciled and
  restored from the store (entries not applied yet keep their published value).
* **Applied** is written by the HostConfig controller only when the stored state
  is `Accepted` and in sync, that is the whole Host reconcile pass succeeded.
  `observedGeneration` and `deploymentScope` come from the store, so they are
  those of the pass that was accepted.
* **Host deletion**: the HostConfig controller (and the Host controller, when its
  reconcile finds the `Host` gone) clears the store entry. The `HostConfig` is
  removed by the garbage collector through the owner reference; the controller
  never deletes it.

### Restart behavior
The store is in memory. After a Deployment Manager restart or a leader change it
is empty, and the HostConfig controller treats a host without an entry as
"nothing to say yet": it does not delete, blank or rewrite the existing
`HostConfig`. Each `Host` is reconciled once at startup; at the end of that pass
the Host controller repopulates the entry and signals, and the HostConfig
controller brings `spec` and `status` up to date. Between the restart and that
first pass consumers keep reading the last published `HostConfig`. A host whose
early returns happen before the end-of-pass report (for example the platform
client is not ready, or the host is not stable and a monitor is started) is
reported once it gets that far.

### Where the in-progress and failed `Applied` states plug in
Not implemented; the semantics are undecided. The Host controller already stores
the lifecycle signals: `Phase` `Applying` is stored (and signalled) when a pass
starts, `Accepted`, `Waiting` or `Failed` when it ends, with `Failure`,
`Message`, `StartedAt` and `CompletedAt`. The HostConfig controller ignores them
except for `Accepted`. They are written in one place, `markApplied` in
`internal/controller/hostconfig/hostconfig_controller.go`, called at the end of
`Reconcile`: a `Failed` condition (option A) or `Applied=Unknown/False` (option
B) is added there, branching on `state.Phase` and `state.Failure`, with no
change to the Host controller.

## Groups

| `spec` field | Profile source | Applied by (Host reconciler) | Granularity (key) |
|---|---|---|---|
| `processors` | `processors` | `ReconcileProcessors` | NUMA node |
| `memory` | `memory` | `ReconcileMemory` | NUMA node |
| `personality`, `location`, `console`, `installOutput`, `bootDevice`, `rootDevice`, `bootMAC`, `clockSynchronization`, `maxCPUMhzConfigured`, `appArmor`, `hwSettle` | same names | `ReconcileAttributes` | each attribute |
| `subfunctions` | `subfunctions` | `ReconcileAttributes` | each subfunction (sorted) |
| `administrativeState` | `administrativeState` | `ReconcileInitialState`, `ReconcileFinalState` | the attribute |
| `powerOn` | `powerOn` | `ReconcilePowerState` | the attribute |
| `kernel` | `kernel` | `ReconcileKernel` | the attribute |
| `labels` | `labels` | `ReconcileLabels` | each label key |
| `ptpInstances` | `ptpInstances` | `ReconcilePTPInstances` | each instance name (sorted) |
| `storage.monitor` | `storage.monitor` | `ReconcileMonitor` | the monitor |
| `storage.osds` | `storage.osds` | `ReconcileOSDs`, `ReconcileStaleOSDs` | device path |
| `storage.volumeGroups` | `storage.volumeGroups` (with partitions and physical volumes) | `ReconcileVolumeGroups`, `ReconcilePartitions`, `ReconcilePhysicalVolumes` | volume group name (physical volumes are part of the entry) |
| `storage.filesystems` | `storage.filesystems` | `ReconcileFileSystemTypes`, `ReconcileFileSystemSizes` | file system name |
| `interfaces.ethernet`, `.vlan`, `.bond`, `.vf` | `interfaces` (with platform networks, data networks, PTP interfaces, channels, SR-IOV attributes) | `ReconcileEthernetInterfaces`, `ReconcileVLANInterfaces`, `ReconcileBondInterfaces`, `ReconcileSRIOVInterfaces`, `ReconcileVFInterfaces`, `ReconcileInterfaceNetworks`, `ReconcileInterfaceDataNetworks`, `ReconcilePTPInterface`, `ReconcileInterfaceChannels`, and the stale variants | interface name within its type. An interface is applied as a whole, including its networks and channels, so a half applied interface keeps its previous entry |
| `addresses` | `addresses` | `ReconcileAddresses`, `ReconcileStaleAddresses` | interface + address (prefix is the value) |
| `routes` | `routes` | `ReconcileRoutes`, `ReconcileStaleRoutes` | interface + subnet + prefix + gateway (metric is the value) |

No group falls back to per-group tracking. Keyed lists are sorted by key,
unordered string lists are sorted, and system assigned interface UUIDs are
dropped, so an unchanged configuration produces an identical `spec` and no
write.

## Intentionally excluded

* `boardManagement` (type, address, credentials, secret reference). The
  credentials and the secret name must never be readable by all domain
  operators, and the address of the BMC is infrastructure information that is
  not needed by consumers. Open point: publish `type` and `address` only if a
  consumer needs them.
* `provisioningMode`. The Host controller does not apply it to existing hosts
  (it is cleared before reconciling), so there is no applied state to publish.
  The field exists in the schema because the profile types are reused, and it
  is never populated.
* `base`, and everything outside the `Host`/`HostProfile` pair: platform
  networks, address pools, data networks, PTP instances and interfaces as
  resources, and the `System` resource. These have their own resources.

## Size

`HostConfig` is stored in etcd (object limit about 1.5 MiB) and every write is
a watch event for every consumer. A synthetic large host with 200 VLAN
interfaces, 200 routes, 200 addresses and 200 labels (plus the usual
interfaces, storage and attributes) serializes to about 65 kB of `spec`, around
4% of the limit, so one `HostConfig` per host is kept and no split is needed at
this scale. A host with an order of magnitude more entries would still fit;
splitting into separate resources (for example compute and network) is only
worth considering if consumers report that they react to unrelated groups.
`internal/controller/hostconfig/build_test.go` asserts a 256 kB bound for that host.

If the API server rejects a value of the `HostConfig` schema (for example a
system value that does not match a pattern inherited from the profile types),
the Deployment Manager logs it and raises a warning event but does not fail the
reconcile of the host.

## Consumer guidance

Consumers read `spec`, which only ever holds configuration accepted by System
Inventory, possibly only some entries of a group. Treat a missing entry
as "not applied yet" and do not use `observedGeneration` to decide that
`spec` matches the latest `Host` generation while the host is not yet in sync.
Use a predicate that compares only the `spec` fields the operator
needs (for example the Kubernetes Operator applying kubelet reservations).
## Access

`config/rbac/hostconfig_viewer_role.yaml` (`hostconfig-viewer-role`) grants `get`,
`list` and `watch` on `hostconfigs`, with no access to `Host` or
`HostProfile`. Bind it to domain operator service accounts. Write access is
part of the Deployment Manager `manager-role`.

## Alignment with the inventory-operator spec
The spec `design.md` shows a separate `HostConfig Controller` fed by the resource
controllers ("merged config" flows from the Host controller to it, and it writes
to the API server, without talking to sysinv). The design options document
`inventory-operator-host-config.md` (implementation plan, step 3) instead says to
extend the Deployment Manager reconcile loop to write `HostConfig` after a
successful sysinv application. This repository follows `design.md`: the Host
controller never writes `HostConfig`, and the `HostConfig` controller is the
single writer of its spec and status. The channel and the store are the
in-process form of the "merged config" arrow. The `Failed` condition and the
failure handling of the options document are the open `Applied` semantics
described above.

## Consuming

Import `github.com/wind-river/cloud-platform-deployment-manager/api/v1`, where
`HostConfig` is registered alongside the other kinds, register it with
`AddToScheme`, and watch `HostConfig` with a predicate that compares only the
`spec` fields the operator needs.
