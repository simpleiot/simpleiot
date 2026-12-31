# Simple IoT Store

Simple IoT stores all application data in
[NATS JetStream](https://docs.nats.io/nats-concepts/jetstream), using the NATS
server that is already embedded in every SIOT instance. There is no separate
database: the same technology that moves messages between components also
persists them, retains their history, and (see [Data Synchronization](sync.md))
replicates them between instances.

[ADR-7](../adr/7-jetstream-store.md) records the full analysis behind this
design. Earlier versions of SIOT used SQLite; existing SQLite data can be
migrated with `siot export` / `siot import`.

## Why JetStream

A JetStream stream is an append-only, persistent log of messages with sequence
numbers and per-subject indexing. That shape matches IoT data unusually well:

- **Points are already messages.** SIOT components communicate by publishing
  points over NATS. Persisting them is a matter of capturing the same messages
  in a stream, not translating them into a second data model.
- **History is the natural byproduct.** A stream retains every point written to
  a subject, so time-series history is stored in the same place as current
  state, rather than requiring a separate time-series database.
- **Sequence numbers replace the hash tree.** Streams are ordered and
  sequence-tracked, so another instance can replicate one and know exactly what
  it has and has not seen. This is the foundation of the synchronization design.
- **Small and embedded.** JetStream runs inside the NATS server SIOT already
  ships, on cloud instances and small edge devices alike.

## Boundaries and streams

Streams are created per **boundary**, not per node. A boundary is a node that
represents a SIOT instance:

- the local instance's root node, and
- any device-type node, which corresponds to a (potentially synced) remote
  instance.

Every node is owned by the nearest boundary found walking up the tree through
undeleted edges, skipping mirror edges. A node reachable from the instance root
and one device boundary belongs to the device, since every node hangs off the
root and only the device boundary says where the node lives. A node reachable
from no boundary, or from two device boundaries, is owned by the instance root
boundary. Boundaries align with the natural units of synchronization and
authorization: a device's subtree syncs as a unit, and permissions are typically
granted at device or group level.

![hub nodes stored in inst_R_R and the device subtree in the device's streams](images/store-boundaries.svg)

Each (boundary, origin instance) pair gets one stream:

```
inst_<boundaryID>_<originID>
```

where `originID` is the root node ID of the instance that writes the stream. The
`inst` (instance) prefix keeps the word "node" reserved for nodes in the data
tree — both stream tokens identify instances, since a boundary is a node that
represents one. **Only the origin instance ever appends to its stream** — this
single-writer property is what makes synchronization simple and echo-free. A
standalone instance with root `R` has a single stream, `inst_R_R`, holding its
entire tree.

A hub `R` with a synced device `X` sees three streams:

| Stream     | Written by | Contains                                            |
| ---------- | ---------- | --------------------------------------------------- |
| `inst_R_R` | hub        | the hub's own tree, including the edge to X         |
| `inst_X_R` | hub        | configuration the hub writes into X's subtree       |
| `inst_X_X` | device     | everything the device writes (a replica on the hub) |

## Subjects

Two subject spaces are in play. **Wire subjects** are how points move between
components in real time — they are plain NATS, not stored:

| Subject                                      | Purpose                   |
| -------------------------------------------- | ------------------------- |
| `p.<nodeID>.<type>.<key>`                    | node point                |
| `ep.<nodeID>.<parentID>`                     | edge points (batched)     |
| `up.<upID>.<nodeID>.<type>.<key>`            | point fan-out up the tree |
| `up.<upID>.<nodeID>.<parentID>.<type>.<key>` | edge point fan-out        |

Listeners tell the two fan-out subjects apart by counting tokens, so a point
type or key may not contain a period. The store checks this on every point it
accepts — see `checkPoints` in `store/store.go` and
[the data reference](./data.md).

**Storage subjects** are what streams capture. They carry both routing tokens so
stream subject spaces never overlap:

| Subject                                                | Purpose     |
| ------------------------------------------------------ | ----------- |
| `inst.<boundaryID>.<originID>.<nodeID>.p.<type>.<key>` | node point  |
| `inst.<boundaryID>.<originID>.<parentID>.ep.<childID>` | edge points |

The stream `inst_<b>_<o>` captures `inst.<b>.<o>.>`. Edges are stored with the
**parent** node's boundary, so the edge attaching a device into a hub's tree
lives in the hub's stream — the device never needs it.

### How these differ from typical NATS subjects

A typical NATS subject names a category of message, such as `orders.us.created`.
A Simple IoT subject names one data value, a single point on a single node, so
it works more like a database key than a topic.

|               | Typical NATS                           | Simple IoT                                |
| ------------- | -------------------------------------- | ----------------------------------------- |
| Example       | `orders.us.created`                    | `p.<nodeID>.<type>.<key>`                 |
| Subject names | An event or message class              | One point on one node                     |
| Tokens        | A small, readable vocabulary           | Mostly UUIDs, plus the point type and key |
| Hierarchy     | Follows the business domain            | Flat; the node tree is not in the subject |
| Payload       | Carries the meaning, often as JSON     | A binary point; the subject identifies it |
| Stream layout | A few streams, each capturing a domain | One stream per boundary and origin pair   |

This design shapes how the system behaves:

- **Subtrees use fan-out.** A node can sit in several places in the tree, so its
  subject cannot contain a path. The store publishes each point once for every
  ancestor on `up.<upID>.…`, and subscribing to `up.<id>.>` delivers a whole
  subtree.
- **Subjects hold state and history.** The last message on a storage subject is
  the point's current value, and earlier messages are its history. Retention is
  set per subject, so every point keeps its own bounded time series. See
  [retention](#retention-and-durability).
- **Subjects carry access control.** IDs in subjects let the NATS server enforce
  device and user scope with subject permissions. See [security](./security.md).
- **Token positions matter.** Listeners read IDs from fixed positions, so a
  point type or key may not contain a period. See
  [the data reference](./data.md#the-point-type-and-key-character-constraint).

Long subjects are the main cost of this design, because a storage subject
carries three UUIDs. See
[what a point costs](./bandwidth.md#what-a-point-costs).

## Current state: merge of subject tips

The current value of a point is the **tip** (last message) of its storage
subject. Because a boundary can have streams from several origins (the device's
own data plus hub-written configuration), current state is the merge of tips
across all `inst_<boundaryID>_*` streams, under one rule:

1. The newest point timestamp wins (timestamps are embedded in the point, not
   taken from the stream).
2. Equal timestamps from different origins resolve to the lexically greater
   origin ID, so every instance converges on the same winner.
3. An identical (timestamp, origin) delivery is a no-op, which makes the merge
   idempotent when the same point arrives more than once.

![the newest tip across two streams becomes the current point](images/store-tip-merge.svg)

The store holds this merged state in two in-memory caches — an edge cache (the
tree) and a point cache (current points) — populated by reading every stream's
current values at startup. The caches are the read path; queries never touch
JetStream. Writes check the cache tip first, append to the stream, then update
the cache, with a load-on-miss backstop.

### State streams

Each boundary-origin stream has a second stream beside it,
`state_<boundaryID>_<originID>`, that keeps one message per subject: the newest.
The stream `inst_<boundaryID>_<originID>` keeps the history.

- **NATS fills it.** The state stream has the history stream as a source, with
  the subject prefix changed from `inst` to `state`. SIOT publishes each point
  once, and NATS copies it.
- **Current values do not depend on the history.** A limit on the history stream
  cannot remove a current value, however long ago it was written.
- **Start-up reads it.** The state stream stays small however long the history
  grows, so loading current values does not read the history. The store then
  reads any history NATS had not copied yet, which is empty unless the instance
  stopped uncleanly.
- **Sync reads it** to send current values ahead of a backlog; see
  [Offline catch-up](sync.md#offline-catch-up).
- **A node that leaves a boundary** is removed from both streams.

Each point is stored twice, once in each stream. The state stream replaces a
subject's message in place, so it costs disk writes and little space: in
testing, about four times the bytes written per point and twice the CPU.

On the first start after an upgrade from a version without state streams, the
store creates each state stream and copies the newest message of each subject
into it. That takes about as long as loading current values did before, once.
The start-up deadline does not count it.

## Writes, deletes, and moves

A local write routes to `inst_<owningBoundary>_<self>`. Deleting a node writes a
tombstone point on its parent edge — history is preserved and the delete can be
undone. Moving a node (or subtree) across boundaries republishes its subject
tips into the new boundary's stream, preserving original point timestamps, then
purges the old subjects; ownership follows the tree.

## Recording policy

A recording policy on a node decides which points the store keeps. Every client,
rule, and open UI page still sees every point, and reading a node returns the
newest value whether or not it is stored.

**By default, samples are stored with `slope` and one point every 10 minutes**,
and settings are all stored. See [Samples and settings](#samples-and-settings)
for which is which. To store every sample, set `recordPolicy` to `all` on the
instance's root node, or on a node or group.

The [database client](../user/database.md) and [sync](sync.md) read from
JetStream, so one policy covers the store, the database, and any upstream.

| Point             | Meaning                                                                           |
| ----------------- | --------------------------------------------------------------------------------- |
| `recordPolicy`    | One of the values below                                                           |
| `recordPeriod`    | Seconds between stored points, or the longest gap. 60 in a policy that sets none. |
| `recordMinChange` | Smallest change to store, in the units of the point. Unset lets the policy decide |

| `recordPolicy` | In the UI                   | Stores                                                                       |
| -------------- | --------------------------- | ---------------------------------------------------------------------------- |
| `all`          | store all                   | Every point                                                                  |
| `none`         | store none                  | Nothing                                                                      |
| `period`       | average per period          | The average of the samples in each `recordPeriod`, at the time of the newest |
| `change`       | changes                     | A change of `recordMinChange`, and one per `recordPeriod`                    |
| `slope`        | shape (steps, peaks, bends) | Steps, turns, and bends, and one per `recordPeriod`                          |
| `sample`       | treat as samples            | The node's default or an inherited policy, or the built-in one               |

`period` averages samples only. For text, on and off values (0 and 1), and
settings, it stores the newest value. For other numbers that stand for a state,
use `change`. Live values are not averaged, but an upstream, and a node after a
restart, show the stored average.

The key of each point is the point type it applies to. Key `0` is the default
for every sample on the node:

```yaml
recordPolicy:
  "0": period
  temp: change
recordMinChange:
  temp: 0.5
```

`recordPolicy: period` is a short form that sets only the default.

### Samples and settings

A default or inherited policy applies to **samples**: the values a client
publishes about its own nodes, points from an MCU, and copies made by a
[function](../user/function.md). What users, rules, and files write is a
**setting**, and is stored at once. A policy that names a point type, on the
node itself, applies to both.

The sender marks a sample with the `Siot-Record-Policy` message header. A node
can also say that a type is a sample with `recordPolicy` set to `sample`. See
[Samples and settings](client.md#samples-and-settings) for writing a client.

| Header   | Meaning                                       |
| -------- | --------------------------------------------- |
| Not set  | A setting                                     |
| `sample` | A sample                                      |
| `none`   | Do not store this point, whatever the policy  |
| `all`    | Store this point at once, whatever the policy |

### Inheritance

A policy covers the nodes below it. The nearest node with a policy for the
point's type, or a default, decides, and its own period and smallest change
apply. The search follows the edges that say where a node lives, so mirroring a
node does not change what is stored, and it ends at the instance's root node.
With no policy found, the built-in one applies. When two parents at the same
distance both have a policy, the one with the lowest ID applies and the store
logs the conflict.

These points are always stored: points of a node another instance owns, deleted
points, and the policy points themselves. [Field mode](#field-mode) stores
everything for a while.

### Storing the shape of a signal

`slope` stores the points needed to draw a signal, and few others:

- **Steps.** When a value changes much faster than it has lately, the samples on
  both sides are stored.
- **Peaks and valleys.** When a signal turns back, its highest or lowest sample
  is stored with its own timestamp.
- **Bends.** When a line from the last stored point no longer follows the
  signal, a sample is stored.
- **Each change of an on and off value** (0 and 1).
- **One sample per `recordPeriod`**, so a graph has no long gaps.

These are signals from the filter's tests, with the points it stores of them:

![a step, a peak, a bend, and an on and off value, each drawn closely from a few stored points](images/slope-shape.svg)

A change counts when it is more than the noise in the signal, which the filter
learns over about 5 minutes, and more than 3% of the signal's range over about
the last hour. Set `recordMinChange` to choose the size yourself; on and off
values then follow it too.

In a signal that is mostly noise, some of the larger swings are still stored. A
smallest change above the size of the noise leaves them out:

![a steady, noisy signal, stored with the built-in settings and with a smallest change](images/slope-noise.svg)

- Points stored this way are unevenly spaced.
- Text points are stored when they change.
- For a number that stands for a state, such as a mode from 0 to 5, use
  `change`. A state that changes often can look like noise to `slope`.
- After a few minutes of wide swings, the next change can look like noise too. A
  graph may then show a straight line for up to `recordPeriod` where the signal
  dropped or rose at once. This is more likely just after a restart. Set
  `recordMinChange` where it matters.
- Stored points are samples, not averages, so a total worked out from them is
  approximate. To total a flow, use a [function](../user/function.md#memory),
  which sees every sample. Or store the rate with `period`, and multiply each
  average by the time since the point before it.

### Field mode

Field mode stores every point for 15 minutes, to graph a signal in full while
debugging. Press **Field mode** below an open node. It covers the node and
everything below it, and overrides every policy, including `none` and the fixes
a GPS node skips.

- Press the button again to stop early. The node shows the time left.
- Clients do not publish more often, and samples skipped before are not
  recovered.
- Pressed on an upstream, it applies on the device that owns the node once it
  syncs. A node above the device, such as a group on the upstream, does not turn
  it on for the device; press it on the device's own node.
- Every point also goes to the database and upstream, which can use a lot of
  data on a metered link.

The button sets the `fieldMode` point to 1. The 15 minutes count from the time
of that point, and the store then sets it back to 0.

### Skipped samples

With `period`, `change`, and `slope`, the store holds the newest skipped sample
and writes it when the period ends or the instance shuts down cleanly. A crash
can lose one period of samples.

- After a restart, a node shows its last stored value until a new point arrives.
  With `none` it shows nothing.
- An upstream sees stored points only.
- An acknowledgment for a skipped point means it was accepted, not that it is on
  disk.

The **Recording** section of a node's editor shows the policy in effect and
which node it comes from. A node that sets a policy of its own has a **recording
policy** badge.

## Retention and durability

History streams keep **one year** of messages by default, and NATS removes what
is older. The age is the only retention setting.

![the settings and commands that set how long history is kept, their defaults, and where the age in effect shows](images/store-retention.svg)

- **Current values are not history.** Each stream's
  [state stream](#state-streams) keeps the newest message of every subject and
  has no age limit. A configuration point written once, years ago, is still
  there.
- **NATS removes the oldest messages**, a block of the file at a time. That
  costs little, whatever the size of the store.
- **Long-term history** belongs in an external time-series database fed by the
  Db client, which reads the streams gap-free.

`--storeMaxAge` (or `SIOT_STORE_MAX_AGE`) sets the age: a number of days such as
`90d`, a Go duration such as `36h`, or `unlimited`. The shortest is one hour.
Each instance applies its own age to every history stream on its own disk —
including replica streams, which the sync pumps create bare and the store
configures when it discovers them — so a hub and a device can keep different
amounts of the same data. A new age applies at the next start.

The store logs the age it resolved when it starts:

```
STORE: retention: history kept 365d (default); current values are always kept
STORE: retention: history kept 90d; current values are always kept
STORE: retention: history kept without limit
```

The `storeAge` point on the root node holds the age in effect, in seconds, and
shows as **History kept** on the instance. It syncs upstream.

### Trimming when space runs short

The store shortens how long it keeps history when the disk runs short of space,
so writes keep succeeding and the instance keeps running.

![the trimmer shortening the age when the disk runs short of space](images/store-trim.svg)

- **When it starts:** once a minute the store checks the free space on the disk,
  and trimming starts below 10% free. JetStream's own storage limit is set out
  of reach: it counts messages before compression, so it would refuse writes on
  a compressed store while most of the disk was still free.
- **What it does:** it shortens the age by 5% and sets it on every history
  stream, replicas included. NATS removes what is now too old. The store waits
  until NATS has finished, then checks again, until the disk is more than 15%
  free. The first step starts from the age of the oldest message, so a store
  that holds a month of history goes from a month to 28.5 days.
- **What it never removes:** current values. They are in the state streams.
- **When the store is not the cause:** if the disk is short of more space than
  the store holds, something else fills it. The store leaves the history alone
  and reports it in `storeHealth`.
- **The floor:** the age never goes below one hour. If the store is still short
  of space there, it stops and reports it in `storeHealth`.
- **What it keeps:** nothing. The store never raises the age while it runs, and
  a restart sets every stream back to the configured age, which removes nothing.
  If the disk is still short of space, the next check continues from the oldest
  message. `storeAge` shows the shortened age meanwhile.

Each step is logged:

```
STORE: trimming, disk 912.4 MB free of 14890.2 MB, store 9180.3 MB on disk, 36244.8 MB before compression: history kept 30d -> 28d12h0m0s
STORE: trimming done, disk 2260.1 MB free of 14890.2 MB: history kept 27d1h48m0s
```

The store trims only when it runs an embedded NATS server, since that is where
it can measure its space.

### Removing history with siot stopped

`siot store trim` removes old history from a store while siot is stopped. Use it
when an instance cannot start or stay up, such as one with a full disk.

```
systemctl stop siot
SIOT_DATA=/var/lib/siot siot store trim -olderThan 30d -dryRun
SIOT_DATA=/var/lib/siot siot store trim -olderThan 30d
systemctl start siot
```

- **What it starts:** only the embedded NATS server, with no network listeners.
  The store, the clients, the HTTP API, and sync do not run.
- **What it removes:** history older than the age, by the same means as the
  trimmer: it sets the age on each history stream and waits for NATS. Current
  values are kept.
- **`-dryRun`** reports how many messages each stream would lose and changes
  nothing.
- **A store in use is refused.** The server and this command take a lock on the
  data directory (`siot.lock`), so the command exits if siot is still running.
- **A stream it skips:** one whose current values are not yet in a state stream,
  which is a store that has not started since upgrading. Start siot once first.
- **Afterward:** the next start sets the configured age again, which removes
  nothing more. Set a shorter `--storeMaxAge` if the store should stay smaller.

```
opened the store in 20ms
before: 5183.2 MB on disk, 20021.3 MB before compression
inst_A_A: 6638856 of 20002017 messages are older than 30d (oldest 2026-08-14 09:12), removing
inst_A_A: 11273893 messages kept
after: 2922.9 MB on disk, 11285.2 MB before compression
```

Messages keep aging while the command runs, so it can remove more than it
counted first.

### Compression

Streams are compressed with
[S2](https://github.com/klauspost/compress/tree/master/s2) by default. Point
data compresses unusually well, because the same point type repeats in every
message, keys come from a small set, and timestamps march forward — the kind of
repetition a compressor is built for. The cost is a small amount of CPU on write
and read, far below what any SIOT write rate produces.

JetStream compresses a block when it seals it, not while it is the active block
being written, so the saving appears once a store outgrows its first block.
Measured on scraped Prometheus points:

| Messages | Uncompressed | S2      | Saving |
| -------- | ------------ | ------- | ------ |
| 20,000   | 6.7 MB       | 6.7 MB  | none   |
| 100,000  | 33.4 MB      | 11.7 MB | 65%    |

The sealed blocks themselves compress to roughly a sixth of their size; the
uncompressed active block is what holds the whole-store figure short of that. A
small store therefore gives up nothing and gains nothing, and compression starts
paying exactly where disk begins to matter.

`--storeCompression` (or `SIOT_STORE_COMPRESSION`) accepts `s2` or `none`.
Turning it on for an instance that already has data is safe: existing messages
stay readable and are recompressed as their blocks are rewritten. As with
retention, each instance applies its own setting to every stream on its own
disk, replica streams included, and the effective value appears in the startup
log:

```
STORE: compression: s2 (default)
```

### Durability

The JetStream file store fsyncs on a 2-minute interval by default.
`--storeSyncInterval` (or `SIOT_STORE_SYNC_INTERVAL`) accepts a Go duration to
shorten that window, or `always` to fsync every write, for edge devices with
unreliable power, at a write-throughput cost.

### Start-up times

A start has two stages that grow with the store, and each is timed:

- **NATS opens the store.** The embedded server recovers every stream before it
  accepts connections. An unclean stop makes this longer, since NATS rebuilds
  its index.
- **SIOT loads current values.** The store reads every
  [state stream](#state-streams) into its caches before it serves requests.

Both are logged, and recorded in seconds on the root node as `storeStartNats`
and `storeStartLoad`, shown as **Store start** on the instance. The points sync
upstream and keep their history, so a start that slows as the store grows shows
as a trend.

```
NATS server opened the store in 1.204s
STORE: loaded current values in 312ms: 4 streams, 1830 subjects
```

## Message and payload limits

Retention bounds how much history a subject keeps. A separate limit bounds how
many points a single node can hold, and it is worth knowing because exceeding it
fails in a way that looks unrelated to the node that caused it.

When a node is requested, the store encodes the node, its points, and — for a
subtree request — its children into **one** NATS message and publishes it as the
reply (`getNodes` in `store/store.go`). SIOT runs the NATS default `max_payload`
of 1 MB and does not raise it, so that reply has to fit in 1 MB.

Point sizes measured with `cmd/point-size` and against real data:

| Point                                                             | Encoded size |
| ----------------------------------------------------------------- | ------------ |
| Typical reading (short type, no key)                              | ~34 bytes    |
| Long type with a multi-label key, as a Prometheus scrape produces | ~100 bytes   |

A node holding 10,000 scraped points therefore encodes to about 1 MB on its own.
`data.DecodePoints` independently refuses an array of more than 10,000 points.

### What exceeding it looks like

The publish is rejected, nothing is sent, and the requester waits out its
timeout:

```
NATS: Error publishing response to node request: nats: maximum payload exceeded
Error getting nodes for user: error getting children: nats: timeout
```

Because a reply carries a subtree rather than a single node, **every tree fetch
covering the node fails**, so the UI stops loading for that user entirely rather
than showing one broken node. The messages name neither the node nor the point
count, which is what makes this worth documenting.

Lowering whatever setting produced the points does not fix it. Points are
current state and persist until removed, so recovery means deleting the node —
or, if the UI cannot load, stopping SIOT, purging that node's subjects, and
restarting so the caches repopulate from the tips:

```sh
nats stream ls
nats stream purge <stream> --subject "inst.*.*.<nodeID>.p.>"
```

### Keeping nodes within it

A node with points in the hundreds is comfortable; one in the thousands deserves
thought. Clients that can generate points in bulk bound themselves:

- The [metrics client](../user/metrics.md) caps a Prometheus scrape at 3000
  series, about 350 KB, and reports a larger configured limit on the node rather
  than honoring it.
- The same client's `allProcesses` type is disabled in the UI, since a modern
  system has thousands of processes.

A source too large for one node is better split across several. Nodes are
inexpensive, and a limit or a failure then affects only the part of the source
it belongs to.

## Instance metadata

A small `META` key/value bucket (also JetStream) holds the instance's root node
ID and JWT signing key.
