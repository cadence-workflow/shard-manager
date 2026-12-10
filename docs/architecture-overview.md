# Architecture overview

Shard Manager assigns shards to the hosts of a sharded application and keeps that
assignment balanced as hosts come and go. Applications hand over ownership decisions.
Callers route directly to the owning host, so Shard Manager stays out of the
application request path; the only exception is a spectator cache miss, which falls
back to a `GetShardOwner` RPC.

![Architecture overview](images/architecture-overview.svg)

## Components

- **Shard Manager service** (`service/sharddistributor`): the distributor. It has a gRPC
  handler, one elected leader per namespace, load balancers, and the etcd-backed store.
- **Executor client** (`service/sharddistributor/client/executorclient`) is embedded in
  hosts that run shards. It heartbeats to the distributor, receives its assignments, and
  starts/stops a `ShardProcessor` per assigned shard.
- **Spectator client** (`service/sharddistributor/client/spectatorclient`) is embedded in
  hosts that only need to route. It watches assignments and answers
  `GetShardOwner(shardKey)`; it can be plugged in as a YARPC peer chooser.
- **etcd** (`service/sharddistributor/store/etcd`) persists assignment state and backs
  leader election. Application clients never talk to etcd directly.
- **smctl** (`cmd/smctl`) is the CLI for inspecting and operating a running distributor:
  inspect a shard's owner, list executors, drain a host or a shard.

## How ownership is assigned

Namespaces are the unit of configuration: a namespace has a static set of shards
(`shardNum`), distributed across its executors. Each namespace has one leader, elected
through etcd using a lease-backed leader key; the term ends when the lease expires. The
leader's assignment writes (`AssignShards`, `DeleteExecutors`) are guarded on
leadership: the guard conditions the write on the leader key's revision, so only the
current leader's assignment changes apply. Other writes are not guarded. Executor
heartbeats write in an unguarded transaction, and drain/undrain writes use `NopGuard`.

The leader rebalances when its term starts and whenever executor state changes. Each
pass drops executors that stopped heartbeating and shards/hosts that are drained,
spreads unassigned shards across the active executors, and applies load-balance moves
from the namespace's configured strategy (`naive` or `greedy`; see [Greedy load
balancing](greedy-load-balancing.md)). Only changed assignments are written to etcd.
If nothing changed, the leader writes nothing.

## How executors learn their assignments

The executor client heartbeats to the distributor on an interval, sending its status and
a per-shard load report (`ShardProcessor.GetShardReport()`) for every shard it runs. The
distributor records the heartbeat and returns the executor's current assignments. The
client starts a `ShardProcessor` for each newly `READY` shard and stops processors for
shards that are no longer assigned. A drain signal stops the processors and sends a
draining heartbeat; shutdown does the same.

## How callers find owners

The spectator client keeps a local registry of shard → owner, fed by a watch stream
(`WatchNamespaceState`, versioned by assignment revision) with a poller that triggers a
reconnect when the stream lags or fails. `GetShardOwner(shardKey)` waits for the initial
state, reads the cache, and falls back to a direct `GetShardOwner` RPC on a miss. Drained
shards are refused without an RPC. Because the spectator routes straight to the executor
host, Shard Manager stays out of the application request path. A host can be both an
executor and a spectator.

## What etcd stores

Per namespace, under `<prefix>/<namespace>/`:

- `executors/<executorID>/` holds `heartbeat`, `status`, `reported_shards`,
  `assigned_state`, `metadata`, `statistics`, and `host_metadata`
- `drained_shards/<shardID>` and `drained_hosts/<hostname>` are drain markers
- `ranges/<rangeID>` holds range assignments

Outside the namespace prefix, at `<prefix>/_assignment_versions/<namespace>`: a
revision bumped by every write that changes assignments, drained shards, or executor
metadata. It sits beside the namespace prefixes on purpose, so a namespace reset can
delete the whole prefix and touch the version key in the same atomic write.

Leader election uses a separate lease-backed key per namespace.

## Background

This overview summarizes the design introduced in Uber Engineering's
[Introducing Shard Manager](https://www.uber.com/us/en/blog/introducing-shard-manager/),
which also reports the production results at Uber (38% lower CPU on the hottest host in
the first onboarded service).
