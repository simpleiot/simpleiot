# Plan: Store trimming that fits in memory

**Branch:** `cbrake/master` **Branched from:** `e4f80e9d`

Follows
[2026-12-18-store-size-limit-and-trim.md](2026-12-18-store-size-limit-and-trim.md).

## Why

The 0.37.0 trimmer put a cloud hub in an out-of-memory restart loop on its first
start. The hub has 951 MB of RAM and 28 streams holding 9.5 million messages and
2.5 GB on disk. Its two largest streams hold 24 million and 6.8 million
messages. Four things combined:

1. **The trigger.** The streams use S2 compression. `Jsz().Store` reported 20.9
   GB of a 21.9 GB limit (95%), although the store used 2.5 GB of a 25 GB disk.
   The trimmer started two seconds after start-up.
2. **The deletion.** Lowering `MaxMsgsPerSubject` makes NATS run
   `enforceMsgPerSubjectLimit` (`server/filestore.go` in nats-server 2.15.3)
   over the whole stream. It removes messages one at a time, loads the
   uncompressed cache of every block it touches, and releases those caches only
   when the pass ends. Memory grows with the uncompressed size of what it
   removes, and siot reached 700 MB.
3. **The lock.** The pass holds the stream's lock throughout. Every other
   JetStream request timed out, including the reads that authorize device
   credentials, so devices could not connect and sync stopped.
4. **The saved cap.** The lowered cap was saved to `storeMsgsPerSubject` before
   NATS finished. Each restart read it, found the store still "full", and
   lowered it 25% further, so every start ran a larger deletion and was killed
   again.

The rollback to 0.36.9 restored service. The old version ignores the point, and
the streams' saved limits had not been lowered yet.

## Goal

- Trimming starts only when space is really short.
- Current state and history live in separate streams. Each boundary-origin
  stream keeps its history, and NATS copies it into a second stream that keeps
  one message per subject. This is the layout the NATS maintainers recommend
  ([nats-server #5811](https://github.com/nats-io/nats-server/issues/5811#issuecomment-5278201314)).
- History is kept by age only, and NATS removes what is older. No trim can
  remove a current value, because current values are in the other stream
  (ADR-7). The per-subject count limit (`--storeMaxMsgsPerSubject` and the
  `storeMsgsPerSubject` point) is removed.
- When space is short, the trimmer shortens the age by one small step and waits
  for NATS to finish. A store fills slowly, so the trimmer acts slowly and stays
  simple.
- The trimmer saves no state. An age is an absolute limit, so applying it again
  after a crash or restart removes nothing more.

![each point is written to a history stream, which NATS copies into a state stream holding one message per subject; when space is short the trimmer shortens the age limit on the history streams and NATS expires the oldest history](images/paced-store-trim.svg)

The phases ship together in one release. The trimmer that lowers the per-subject
cap is replaced, not repaired, so no phase changes it.

## Phase 1: An accurate trigger and start-up times

- **What fills the limit.** Find out whether JetStream counts compressed or
  uncompressed bytes against `JetStreamMaxStore`, and how NATS computes its
  default limit at start-up. Fill a small store until writes fail with error
  10023, and compare `Jsz().Store` with the bytes on disk at that point.
- **Result (2026-12-23):** NATS counts uncompressed bytes. A stream of
  compressible 4 KB messages was refused at a 48 MB limit with 48.0 MB counted
  and 8.6 MB on disk (`server/store_limit_spike_test.go`). The default limit is
  75% of the free disk plus 75% of the counted bytes (`finalizeDynamicMaxStore`
  in nats-server 2.15.3), so a compressed store nears its limit as it grows,
  whatever the disk holds. No value of the limit tracks the disk when the
  compression ratio is unknown, so `JetStreamMaxStore` is set out of reach and
  the trimmer's only trigger is free disk space. The `natsServer` metrics report
  the store's size on disk in place of the limit.
- The options considered before the result:
  - If NATS counts uncompressed bytes against its limit, `Jsz` is the right
    measure, and a large compressed store is close to refused writes no matter
    what SIOT does. Set `JetStreamMaxStore` from the disk size instead of taking
    the NATS default, so compression adds headroom rather than taking it away.
  - If NATS counts compressed bytes, compare the bytes on disk under the store
    directory with the limit instead of `Jsz().Store`.
- Log both numbers (counted and on disk) on each pass, so the log shows which
  one started a trim.
- Log how long each stage of start-up takes, so a slow start shows where the
  time went:
  - NATS recovering its streams: the time `natsServer.Start()` takes in
    `server/server.go`.
  - SIOT loading current values into its caches: the time `loadAllStreams()`
    takes in `store/jetstream.go`, with the number of streams and subjects.
- Record the same two times as points on the root node, in seconds, once the
  store is up: `storeStartNats` and `storeStartLoad`. They sync upstream, so the
  cloud sees how long each instance took to start, and their history shows a
  start that slows as the store grows.
  - The server measures the first before the store exists, and passes it to the
    store to write.
  - Add both point types to `data/schema.go` and `ui/src/lib/siot/schema.ts`.
  - Show both, read-only, in the device editor
    (`ui/src/lib/nodes/device/Editor.svelte`) next to the store settings.

## Phase 2: Measure the two-stream layout

Answer these with numbers before Phase 3. A test tool (`cmd/storefill`) writes a
store shaped like the hub's: one stream with about 500 subjects and 20 million
S2-compressed messages. Run each test under
`systemd-run --user -p MemoryMax=600M`.

- **Check the test store.** Lower the cap 25% on the current code and confirm
  the test store fails the way the hub did. The later results then apply to the
  hub.
- **First fill.** Add a mirror stream with `MaxMsgsPerSubject: 1` to the filled
  store. Record how long NATS takes to fill it from the whole history, the peak
  RSS, and whether other requests keep working meanwhile.
- **Write cost.** The state stream holds one message per subject, so it takes
  little space. Each point is still written a second time. Compare the bytes
  written to disk and the CPU per point, with and without the mirror, at the
  hub's write rate and on an ARM device.
- **Lag.** Record how far the mirror trails the history stream under load.
- **Start-up.** Use the two start-up times Phase 1 records. Record both on the
  filled store as it is today, after a clean stop and after `kill -9`. Then
  record both with current state loaded from the state stream. The state stream
  can only shorten the second time, so this shows how much of a slow start it
  removes.
- **Shorten the age.** Set `MaxAge` on the filled store so that 5% of it is too
  old, then lower it by 5% again. NATS removes the excess one message at a time.
  For each step record how long it takes, the CPU, the peak RSS, whether other
  requests keep working, and how soon the bytes on disk drop. Confirm the state
  stream is unchanged.
- **Restart while expiring.** Stop siot during one of those steps and start it
  again. NATS expires by age while it opens the store, so record how long that
  start takes.
- **Crash.** Stop siot with `kill -9` under load. After the restart, the state
  stream must hold the same newest message per subject as the history stream.
- **Catch-up.** With a backlog of the filled store and a slow link, record how
  long the state stream takes to send, and how many messages cross the link
  twice. Confirm the receiving side's current values are right before the
  history finishes, and that a history sink on the receiving side handles a
  repeated point.
- **Stream count.** Start a store with twice the hub's number of streams and
  record the start-up time and idle memory.
- **Full disk.** Fill a small disk until no bytes are free, then lower `MaxAge`.
  Record whether NATS can expire and how much free space it needs.
- **Removing the count limit.** Set `MaxMsgsPerSubject` to unlimited on the
  filled store. Raising a limit should remove nothing and return at once;
  confirm it, and that the next start does not run the per-subject pass.
- Write the results into this plan before starting Phase 3.

### Results (2026-12-23)

Measured with `cmd/storefill` and its probes on a store of 20.0 million messages
in one stream: 500 busy subjects, 2,000 subjects written once and spread through
the history, 20.0 GB before compression and 5.2 GB on disk. Each run had
`MemoryMax=600M` unless noted, on a 24-core workstation, so the times are
shorter than a small host would see. The process held only the NATS server,
without siot's own memory.

| Operation                                        | Time     | Peak RSS | Longest stall | Disk written |
| ------------------------------------------------ | -------- | -------- | ------------- | ------------ |
| Lower the count limit 25% (the 0.37.0 trim)      | 34 s     | 469 MB   | 6.2 s         | 0            |
| Load current values from history (today's start) | 9 s      | 480 MB   | 12 ms         | 0            |
| Open the store after `kill -9`                   | 44 s     | 466 MB   |               |              |
| Fill the state stream as a mirror, no limit      | 2 m 31 s | 2,307 MB | 9 ms          | 25.2 GB      |
| Fill the state stream as a mirror, 600 MB        | killed   |          |               |              |
| The same with `GOMEMLIMIT=400MiB`                | 5 m 51 s | 461 MB   | 49 ms         | 25.4 GB      |
| Seed the state stream from each subject's newest | 9.6 s    | 314 MB   | 12 ms         | 1 MB         |
| Load current values from the state stream        | 0.12 s   | 69 MB    | 8 ms          | 0            |
| Expire the oldest 5% by age (1 GB)               | 3.0 s    | 64 MB    | 252 ms        | 0            |
| Lift the count limit                             | 1 ms     |          |               |              |
| 1 million writes, history only                   | 4.6 s    | 115 MB   | 27 ms         | 182 MB       |
| 1 million writes with the state stream           | 19 s     | 363 MB   | 64 ms         | 735 MB       |

What the results decide:

- **The test store behaves like the hub.** Lowering the count limit grew the
  NATS server from 243 MB to 469 MB and stalled other requests for 6 s. With
  siot's own memory on top, that is the hub's 700 MB.
- **A mirror is not usable for the first fill.** NATS replays the whole history
  into it: minutes of work, 25 GB of writes, and more memory than a small host
  has. The state stream is instead an ordinary stream that NATS feeds from the
  history stream with a source starting at the next new message, and SIOT seeds
  it once with the newest message of each subject. Seeding costs what one
  start-up load costs today.
- **Start-up load drops from 9 s and 480 MB to 0.12 s and 69 MB.** Today's load,
  after an unclean stop, also exceeded 600 MB and was killed.
- **Expiry by age is cheap.** It needs little memory, returns disk space at
  once, and barely delays other requests.
- **Expiry while NATS opens the store is slow.** A store stopped with an age
  limit that had since passed every message took 3 m 8 s to open while NATS
  removed all 20 million. A 5% step adds seconds. A long outage adds more, in
  proportion to the history that aged out meanwhile.
- **The state stream costs about four times the disk writes and twice the CPU**,
  roughly 550 bytes written for each stored point on top of 180. Compression on
  the state stream makes no difference. At 10 points a second that is about 0.5
  GB a day.
- **The state stream survives an unclean stop.** After `kill -9` under load, it
  held the newest message of all 2,512 subjects once NATS caught up.
- Not measured: a full disk, twice the stream count, an ARM device, and catch-up
  over a slow link. The catch-up is covered by the Phase 3 tests.

**Fallback.** If the write cost rules the state stream out, keep one stream and
carry values forward instead: before history expires, republish the newest
message of each idle subject with the `Nats-Expected-Last-Subject-Sequence`
header. That design must first show that rules, sync, and history sinks ignore a
republished message.

## Phase 3: State streams

- For each boundary-origin stream `inst_<boundary>_<origin>`, create
  `state_<boundary>_<origin>`. It captures `state.<boundary>.<origin>.>`, keeps
  one message per subject, and has no age limit.
- NATS feeds it: the state stream has the history stream as a source, with a
  subject transform from `inst.…` to `state.…`. SIOT publishes each point once,
  as it does today.
- For a history stream that already holds messages, the source starts at the
  next new message, and SIOT seeds the state stream once: it copies the newest
  message of each subject, with the history sequence in a `Siot-Seq` header.
  Each copy is published with an expected last subject sequence of 0, so a
  subject that has already received a newer message through the source keeps it.
- A state stream records that seeding has finished in its stream metadata. A
  start that finds a state stream without the mark seeds it again, which changes
  nothing already copied.
- Create and seed the state stream wherever the history stream is created or
  found (`ensureOriginStreamFor`, the start-up load, and the replica manager for
  replica streams).
- Read current state from the state stream:
  - the start-up load (`loadPointSubjects`, `loadEdgeSubjects`),
  - a replica's catch-up consumer (`consumeReplica`).
- Reads that follow a write in the same request keep using the caches, because
  the state stream trails the history stream slightly.
- A purge by subject, such as `purgeNodeSubjects` when a node leaves a boundary,
  applies to both streams. A source does not copy purges.
- A history stream gets an age limit only once its state stream is seeded.
- `siot dump -streams` lists both streams.

### Sync sends current values from the state stream

A pump copies a history stream through a durable consumer. Once history expires
by age, the expiry can pass a pump's position: a peer was offline longer than
the age, or the trimmer shortened the age during a backlog. The expired messages
then never reach the other side. For a subject that has been idle since, that
includes its current value.

Before, a snapshot sent current values ahead of a backlog on `snap.…` subjects,
and the receiving store merged them into its caches without storing them. The
state stream replaces it, and the values are stored.

- When a pump starts with a backlog, it first reads the state stream and
  publishes those messages to the receiving side on their storage subjects, as
  it does history. The history follows.
- The pump asks the state stream for messages stored since the first message of
  its backlog. When history has aged out past what the receiving side
  acknowledged, it reads the whole state stream. It sees that in one of two
  ways: the backlog does not start right after the ack floor, or it starts at
  the oldest message the history holds, since NATS moves the floor past messages
  it removes.
- A backlog that fits in one window is sent as it is.
- A subject whose newest message has expired has no older history left, so its
  state message is the only one sent, and the receiving side stores it.
- Other subjects that changed are sent twice: once from the state stream and
  once when the history reaches them. The receiving store merges by point time,
  so the repeat changes nothing.
- The current values go before the history, not alongside it. A current value
  sent alongside could arrive after a newer history message and become the
  subject's last stored value. A point written during a catch-up therefore
  arrives with the history.
- During a catch-up the receiving side stores a subject's newest value before
  its older history. Its caches keep the newest value. Its own state stream
  holds an older value for a busy subject until the history catches up, and a
  restart in that window loads it until the next session resends.
- A pump does not hold back expiry. An offline peer must not keep the disk full.
- The snapshot is removed: `runSnapshot` and its settings in `client/sync.go`,
  `SnapshotPrefix` and `SubjectSnapshot` in `client/subject.go`,
  `handleSnapshot` and its subscription in the store, and the `snap.…` publish
  permission in `server/auth.go`.
- A device reads its upstream's state stream for the pull direction, so
  `devicePermissions` allows an ephemeral consumer on `state_<device>_<root>`.

### Result (2026-12-23)

- Implemented as above, in `store/state.go`, `store/replica.go`, and
  `client/sync.go`.
- A replica's consumer still reads its history stream, so local clients see
  every replicated point. It now starts after the history the state stream
  covers instead of at the last message of each subject.
- The store also reads the end of a history stream that NATS has not copied to
  the state stream yet. Each copied message carries its history sequence, so the
  store knows where to continue.
- On the 20 GB test store under a 600 MB limit, the first start copied 2,512
  current values in 9.6 s, and the next start loaded them in 12 ms.
- That first start showed that siot stopped itself when loading the store took
  more than nine seconds. The start-up deadline now begins after the load.

## Phase 4: History retention by age

- `--storeMaxAge` (`SIOT_STORE_MAX_AGE`), one year by default, is the only
  retention setting. SIOT sets it as `MaxAge` on every history stream, and NATS
  expires older messages. State streams have no age limit.
- Each instance applies its own age to its own streams, replicas included, so a
  device and the cloud can keep different windows of the same data.
- A history stream gets its age limit once its state stream is seeded. Before
  that, an old message may be the only copy of a current value.

### The trimmer shortens the age

The trimmer keeps its checks and thresholds, and replaces what it does about
pressure.

- It does not run during start-up. Its first pass runs after `WaitStart`, once
  the store has loaded every stream, and after one full `trimPeriod` more.
- A pass under pressure:
  1. If any history stream still holds a message older than its age limit, NATS
     is still expiring. Do nothing and check again next pass.
  2. Otherwise take the age in effect: the shortest of the configured age and
     the age of the oldest message in any history stream. Stream information
     already gives the oldest message's time.
  3. Shorten it by 5% (`trimStep`) and set it as `MaxAge` on every history
     stream.
- Step 1 is what keeps the trimmer from shortening the age again before the last
  step has taken effect.
- The floor is one hour. If pressure remains there, stop and report it through
  `storeHealth`: the space is held outside the store, or by current state.
- The trimmer never raises the age and saves nothing. Each start sets every
  history stream back to the configured age, which removes nothing. If the store
  is still short of space, the first pass returns to the age that fits, because
  it starts from the oldest message.
- Log each step: the trigger, the old and new age, and the bytes counted and on
  disk.
- Report the age in effect in a `storeAge` point on the root node, in seconds,
  when it changes. It syncs upstream, so the cloud sees a device whose history
  has been shortened. Add it to `data/schema.go` and
  `ui/src/lib/siot/schema.ts`, and show it read-only in the device editor.

### Remove the count limit

- `--storeMaxMsgsPerSubject` and `SIOT_STORE_MAX_MSGS_PER_SUBJECT`
  (`server/args.go`), `JsConfig.MaxMsgsPerSubject`, and
  `defaultMaxMsgsPerSubject`.
- The `storeMsgsPerSubject` point: its schema entries, its field in the device
  editor, and the trimmer code that lowers, saves, and follows it.
- On each history stream, set `MaxMsgsPerSubject` to unlimited once its state
  stream is seeded, in the same update that sets its age.

### Result (2026-12-23)

Implemented as planned, with these differences:

- **The trimmer checks once a minute**, not every 15 seconds. A disk fills
  slowly, and a step waits for NATS in any case.
- **The store has to be what fills the disk.** The trimmer shortens the age only
  when the store holds at least as much as the disk is short of. Otherwise it
  leaves the history alone and reports through `storeHealth`. The development
  machine showed why: its disk was 92% full with other data, and the trimmer
  took a 5 GB store down to its floor without clearing anything.
- **A refused write no longer starts a pass.** JetStream's own limit is out of
  reach since Phase 1, so that path had nothing left to do.
- **Setting an age waits up to two minutes for NATS.** NATS removes what is too
  old before it answers, and the client's default of five seconds was too short
  on the 20 GB store.
- **`--storeMaxAge` takes days** (`90d`), a Go duration, or `unlimited`, with a
  minimum of one hour.

Checked with the real binary on the 20 GB store under a 600 MB memory limit: the
first start seeded the state stream in 9.4 s at 308 MB peak and lifted the count
limit; the second start loaded in 14 ms at 61 MB peak. A trim at that size was
not run through the binary, since the guard above holds it back on this machine;
Phase 2 measured the same NATS operation at 3.0 s and 64 MB.

## Phase 5: Trim from the command line

`siot store trim` shortens history while siot is stopped. It recovers an
instance that cannot start or stay up, such as one with a full disk.

- `siot store trim --olderThan <duration>` starts only the embedded NATS server
  with JetStream on the store directory, without network listeners. The SIOT
  store, clients, HTTP API, and sync do not start.
- It sets the duration as `MaxAge` on each history stream, with the same code as
  the trimmer, and waits until NATS has expired everything older. It skips a
  history stream whose state stream is not seeded.
- It refuses to run while siot is using the store directory.
- It prints each stream's progress, and the bytes counted and on disk before and
  after. `-dryRun` lists what each stream would lose and changes nothing.
- If Phase 2 shows NATS cannot expire with no free bytes, the command reports
  how much space it needs and exits before changing anything.

### Result (2026-12-23)

Implemented as `siot store trim -olderThan AGE [-dryRun]`, with the flag
spelling the other commands use.

- **The lock is new.** Nothing kept two processes off one store before. The
  server and the command now take a lock file, `siot.lock`, in the data
  directory, so a second `siot serve` on the same directory is refused as well.
  Windows has no lock yet.
- **A dry run counts** with a consumer that starts at the cutoff, so it reads no
  messages.
- **Measured on the 20 GB store under a 600 MB limit:** removing 8.7 M of 20.0 M
  messages took about 20 s at 79 MB peak, and the store went from 5.2 GB to 2.9
  GB on disk. The next start opened the store in 1.0 s and loaded in 12 ms.
- **Not measured:** a disk with no free bytes at all. NATS deletes whole block
  files for most of what it removes, so it should need little space, but that is
  not shown.

## Tests

- No trim starts before the store has loaded every stream.
- After a start, the root node holds `storeStartNats` and `storeStartLoad`, and
  each restart adds a new value to their history.
- `cmd/storefill` store under `MemoryMax=600M`: the first fill of the state
  stream, and two 5% steps of the age, each finish without an OOM kill. Peak RSS
  is recorded in the test log and stays under the limit.
- During the first fill and while NATS expires, a node read and a credential
  lookup each return within 1 s.
- After the age expires a subject's whole history, the subject still has its
  current value after a restart.
- Under pressure the trimmer shortens the age one step, and does not shorten it
  again while any history stream holds a message older than its limit.
- A store that fills before it reaches the configured age: the first step starts
  from the age of the oldest message, not from the configured age.
- A restart sets every history stream back to the configured age and removes
  nothing. Under continued pressure the next pass returns to the same age as
  before the restart.
- `storeAge` reports the age in effect and changes with each step.
- A restart before a state stream is seeded loads current state from the history
  stream, and that history is not trimmed.
- After `kill -9` under load, the state stream and the history stream agree on
  each subject's newest message.
- A node removed from a boundary is gone from both streams.
- A peer that was offline past the age window receives the current value of
  every subject, including one written once at the start of the outage, and
  still has it after a restart.
- History expired during a backlog: the receiving side ends with the same
  current values as the sender.
- During a catch-up the receiving side shows current values before the history
  finishes, and a value written during the catch-up arrives ahead of it.
- After a catch-up the receiving side's state stream and caches match the
  sender's, with busy subjects sent twice.
- A device can read its upstream's state stream for its own boundary and no
  other, and can no longer publish on `snap.…`.
- A replica's state stream gives a new subscriber the current values without
  reading the replica's history.
- At the one-hour floor with pressure remaining, the trimmer stops and reports
  it.
- With `--storeMaxAge` set, a subject written faster than the old count limit
  keeps every message inside the window, and a subject written once keeps its
  value in the state stream after the window passes.
- A history stream keeps its count limit, and has no age limit, until its state
  stream is seeded. Afterward it has the age and no count limit. A replica
  stream created later is the same.
- `siot store trim --olderThan` on a stopped instance removes history older than
  the duration and keeps every subject's current value.
- `siot store trim` exits with an error, and changes nothing, while siot is
  running on the same store directory.

## Docs and changelog

- `docs/ref/store.md`: the two streams, what starts a trim, and the age setting.
  Replace `docs/ref/images/store-trim.svg` with the new diagram and update the
  gallery in `docs/ref/diagrams.md`.
- `docs/adr/7-jetstream-store.md`: add a dated section on separate state and
  history streams, why retention led to it, and the move from a count limit to
  an age limit.
- `docs/ref/store.md` and `docs/ref/reliability.md`: how to recover a store with
  `siot store trim` when siot cannot stay up.
- `docs/ref/store.md`: replace the per-subject history setting with
  `--storeMaxAge`, and explain that the trimmer shortens the age when the
  history it allows does not fit, and how `storeAge` reports it.
- `docs/ref/sync.md` (Offline catch-up) and `docs/ref/security.md`: current
  values come from the state stream and are stored; the snapshot subjects are
  gone. Update the catch-up diagram.
- `CLAUDE.md`: the store keeps two streams per boundary-origin pair.
- CHANGELOG (Changed): **Sync sends current values from the state stream during
  a catch-up.** A peer that was offline longer than the history window still
  receives every current value. Upgrade both sides: an older peer sends or
  expects the snapshot subjects, and catches up from history alone until then.
- CHANGELOG (Fixed): **Trimming no longer starts on a store that has room.** It
  also waits until start-up has finished.
- CHANGELOG (Added): **Each start records how long it took.** The
  `storeStartNats` and `storeStartLoad` points on the root node, and the log,
  give the time NATS took to open the store and the time SIOT took to load
  current values.
- `docs/ref/store.md`: the two start-up points and what each one measures.
- CHANGELOG (Changed): **Current state is kept in its own stream.** The first
  start after upgrading builds it from the stored history, which takes time on a
  large store. Each instance holds twice as many streams.
- CHANGELOG (Added): **`--storeMaxAge` keeps history for a set time, one year by
  default.** Every value's current state is kept regardless of age. History
  older than a year is removed after upgrading unless a longer age is set.
- CHANGELOG (Removed): **`--storeMaxMsgsPerSubject` and the
  `storeMsgsPerSubject` point are removed.** History is kept by age with
  `--storeMaxAge`. An instance started with the old flag does not start, so
  remove it from the service configuration before upgrading; the environment
  variable is ignored. History that the count limit used to remove is now kept
  until it ages out.
- CHANGELOG (Changed): **A store short of space keeps a shorter history.** It
  shortens the age in small steps until the history fits, and reports the age in
  effect in the `storeAge` point. Every value's current state is kept.
- CHANGELOG (Added): **`siot store trim --olderThan` removes old history while
  siot is stopped.** Use it to free space on an instance that cannot start.

## Not included

- No state-only mode without a history stream.
- No trimming by size or by count, and no purge by SIOT to free space. The age
  limit NATS enforces is the only thing that removes history for retention.
- No automatic raising of the age. A restart applies the configured age again.
