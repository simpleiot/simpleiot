# Plan: Embedded NATS health and JetStream metrics

**Branch:** `cbrake/master` **Branched from:** `b643c526`

Issue: [#918](https://github.com/simpleiot/simpleiot/issues/918).

## Context

The embedded NATS server is checked once, at start-up:
`ReadyForConnections(10s)` in `server/server.go`. After that, nothing notices
when the store stops accepting writes. On an unattended edge device that failure
is silent: the UI loads and current values may look right, while history and
sync stop.

What exists today that the plan builds on:

- **The monitor port** (`server/args.go`, NATS port + 2) binds to loopback. The
  plan does not use it; every check below runs in-process on the
  `*server.Server` the server already holds.
- **The NATS log is routed into ours** (`natsLogger` in
  `server/nats-server.go`), so NATS's own write errors already appear in the
  log.
- **Store writes report their errors.** `db.js.Publish` in `store/jetstream.go`
  returns an error for a failed node point or edge point write, and the store
  returns it to the caller.
- **Root node points written by the server**, such as the app version
  (`server/version.go`), give a pattern for a status point on the instance.
- **The metrics client** (`client/metrics.go`) has types `system`, `app`,
  `process`, `allProcesses`, and `prometheus`. It holds only a NATS connection,
  not the server.
- **Server-answered request subjects**, such as `auth.deviceSign`, are reachable
  only from full-access connections, which is where clients run.

Out of scope: an HTTP health route for load balancers, exposing the monitor
port, and clustered JetStream checks.

## Finding: healthz alone misses a store at its limit

This section was corrected after a full-disk test on a 16 MB tmpfs. The first
draft read only part of `healthz()` and concluded that it misses a full disk. It
does not: on a single server it checks each stream's write error, and it
reported `JetStream stream ... write error: no space left on device` within one
check of the disk filling.

What `Healthz()` does miss is a store at its JetStream storage limit. With no
limit configured, the limit is 75% of the disk space free at start-up
(`diskAvailable`). At that limit, writes are refused with an insufficient
resources error, which is not a stream write error, so `Healthz()` reports ok
(`TestWriteHealthStoreLimit`). The store's own write tracking covers that case.

A second constraint follows: when the store cannot write, a health point cannot
be recorded either, locally or upstream, since both go through the store. A
point is useful for warnings and for failures that leave some streams writable.
For a store that cannot write at all, the reliable signals are the log and the
process exit status.

## Goals

1. An instance detects, within about a minute, that its store has stopped
   accepting writes, whether JetStream turned off, a stream hit a write error,
   or the store reached its storage limit.
2. A failure that persists leads the process to exit non-zero, so the supervisor
   (systemd or similar) restarts it and the restart appears in the system log.
3. The instance node carries a health point that the UI shows and sync
   replicates whenever the store can still write it.
4. An optional `natsServer` metrics type records store use against its limit,
   API errors, slow consumers, connections, and traffic, so a disk filling up
   shows before it causes a failure.
5. Docs, changelog, and `siot_test` green at every phase.

## Design Decisions

### Health runs in the server, always on

Health is not a node someone adds. It runs as one goroutine in the server's run
group, beside version reporting, and starts once the store is up. It needs the
`*server.Server`, which only the server holds. When `natsDisableServer` is set,
only the store check runs.

### Two checks every 30 seconds

1. `natsServer.Healthz(&server.HealthzOptions{})`: the server accepts
   connections, JetStream is enabled, and every stream on disk was recovered.
2. **Store write errors.** The store records the time and text of the most
   recent failed JetStream write, and clears them on the next successful one.
   The health goroutine reads that state through `Store.WriteHealth()`. Tracking
   happens passively on writes that are already happening, so a healthy store
   gets no writes from the check.

After a failure, each check writes a small probe message to the same stream, on
`inst.<boundary>.<origin>.health`, and the state clears when the probe succeeds.
The probe subject has neither the point nor the edge shape, so loading the
stream and broadcasting replicas skip it. Retrying the failed write itself was
considered and rejected: it would land in the stream without updating the point
cache. A publish that no stream answers (`ErrNoStreamResponse`) is not counted,
since it says nothing about the disk.

### Exit after a sustained failure

Exit after three consecutive failed checks (about a minute), with a log line
naming the cause. That gives a brief error time to clear without restarting the
process. A restart helps after an I/O error or a removed and remounted disk. It
does not help a full disk: the store fails again at start-up, and the packaged
units (`Restart=always`, `RestartSec=2`) restart it every few seconds until
space is freed. Either way, the system log records the failure. The exit is on
by default; see Open Questions.

### The health point is written only when it changes

There is one point on the root node, `storeHealth`: `ok`, or the error text. It
is written when the state changes, not on every check, so a healthy instance
writes nothing. Because the write can itself fail, it is a best-effort
notification, and the code treats a failed write as expected.

### Metrics come from the server over a request subject

The metrics client cannot reach the server object, and adding that would break
the rule that clients talk only over NATS. The server answers a request subject,
`server.natsStats`, with a small encoded set of values from `Varz()` and
`Jsz()`. A metrics node of type `natsServer` requests it each period and
publishes points. Without an embedded server, nothing answers the request, and
the node gets an error point saying so, in the same way the Prometheus type
reports a failed scrape.

Values, all on the metrics node, with the metrics type `natsServer`. The
`metricNatsServer` prefix keeps them apart from the store's `metricNats*`
metrics on the root node:

| Point type                         | Source                                   | Kind       |
| ---------------------------------- | ---------------------------------------- | ---------- |
| `metricNatsServerStoreBytes`       | `Jsz` `JetStreamStats.Store`             | gauge      |
| `metricNatsServerStoreMax`         | `Jsz` `Config.MaxStore`                  | gauge      |
| `metricNatsServerAPIErrors`        | `Jsz` `API.Errors`                       | cumulative |
| `metricNatsServerSlowConsumers`    | `Varz` `SlowConsumers`                   | cumulative |
| `metricNatsServerConnections`      | `Varz` `Connections`                     | gauge      |
| `metricNatsServerStaleConnections` | `Varz` `StaleConnections`                | cumulative |
| `metricNatsServerMsgs`             | `Varz` `InMsgs`/`OutMsgs` (key in/out)   | cumulative |
| `metricNatsServerBytes`            | `Varz` `InBytes`/`OutBytes` (key in/out) | cumulative |

Cumulative values are published raw, as the system type does for network bytes.
The server replies with the points encoded, and an error in a reply header.

## Changes to note in the changelog

- An instance now exits non-zero when its store stays unable to write for about
  a minute. Deployments need a supervisor that restarts the process; the
  packaged systemd units (`install/siot.service`, `contrib/siot.service`)
  already do.
- New `storeHealth` point on the instance node.
- New `natsServer` metrics type.

## Phases

### Phase 1: Store health (complete)

- Track the last JetStream write error in `store/jetstream.go`, cleared on the
  next successful write. Add `Store.WriteHealth()`.
- Add `server/health.go`: a 30 s loop that runs `Healthz()` and `WriteHealth()`,
  logs each state change once, writes `storeHealth` on a change, and returns an
  error after three failed checks so the run group shuts down and the process
  exits non-zero.
- Add `PointTypeStoreHealth` to `data/schema.go` and
  `ui/src/lib/siot/schema.ts`. Show the point as **Store** on the device editor.
- Docs: a "Store health" section in `docs/ref/reliability.md` covering the
  checks, the point, and the exit.
- Tests: a store whose write fails reports through `WriteHealth()` and clears
  after a successful write. A server whose JetStream is turned off with
  `DisableJetStream()` reports unhealthy, and the loop returns an error after
  three checks (period shortened in the test).

### Phase 2: NATS metrics type (complete)

- Server answers `server.natsStats` from `Varz()` and `Jsz()`.
- Metrics client type `natsServer` requests it each period and publishes the
  points above, or sets an error point when no server answers.
- Point types in `data/schema.go` and `schema.ts`. Add the `natsServer` option
  to `ui/src/lib/nodes/metrics/Editor.svelte`.
- Confirm that user and device permissions do not grant `server.natsStats`.
- Docs: a "NATS Server Metrics" section in `docs/user/metrics.md`.
- Tests: a test server returns plausible values, and a client without a server
  gets an error point.

## Testing Strategy

- Unit tests per phase as listed above, under `go test -race ./...`.
- Manual check of the full-disk case, done on 2026-12-15 with a 16 MB tmpfs in
  an unprivileged mount namespace (`unshare -rm`) and a 1 s system metrics node
  to keep writes going. Healthz reported the stream write error 17 s after the
  disk filled, the process exited 60 s later with status 1, and a restart with
  the disk still full failed at store start with status 1. The first run took 2
  min 17 s to exit, because the failed `storeHealth` report, with its 20 s ack
  timeout, was retried on every check; a failed report is no longer retried.
- `siot_test` at the end of each phase.

## Open Questions

- Should the exit be configurable (for example `SIOT_HEALTH_EXIT=false`) for
  instances run without a supervisor, or is always exiting simpler and correct,
  given the project's preference against flags?
- Should the edge's upstream mark a device stale when its sync stops, so a dead
  store shows in the cloud even though the edge cannot write its health point?
  This may already be covered by sync status; check before adding anything.

## Follow-ups (not in this plan)

- An HTTP `/health` route on the HTTP port, backed by the same check, if a load
  balancer or orchestrator deployment needs one.
