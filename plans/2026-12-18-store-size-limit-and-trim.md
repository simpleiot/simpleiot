# Store size limit and automatic trimming

## Goal

- A full store never blocks writes and never stops siot. Under pressure, SIOT
  lowers per-subject history on every stream at once, and each subject always
  keeps its newest messages (ADR-7).
- The health monitor (`server/health.go`) exits after about 90 s of failed write
  checks. With `Restart=always`, that becomes a restart loop that frees no
  space.

![the trimmer lowering the per-subject cap under pressure](images/store-trim.svg)

## Phase 1: Health monitor never exits

- Remove `failLimit` and the exit from `healthMonitor.run`. Keep the checks, the
  log line, and the `storeHealth` point.
- After a disk-full write error, NATS keeps the error on the stream until a
  restart (`setWriteErr`). Report it as "restart siot to resume writes".
- Update `docs/ref/reliability.md` and the store health entry in `CHANGELOG.md`
  (Unreleased).

## Phase 2: Trimmer

- Pressure means either of two things. JetStream usage is above 85% of its
  limit, read from `Server.Jsz` through a function the server passes to the
  store. Or free disk on `SIOT_DATA` is below 10%, from gopsutil `disk.Usage`.
- Check every 15 s, and right away when a publish fails with error 10023.
- Under pressure, lower one effective `MaxMsgsPerSubject` by 25%.
  `maxMsgsForStream` returns it, so `applyPolicy` applies it to every stream,
  including replicas found later. Only subjects deeper than the cap lose
  history.
- Lower it by 25% again on each following pass until usage is below 75% and free
  disk is above 15%. Space on disk comes back as NATS compacts, so wait for the
  next pass before lowering again. From 90000 to the floor takes 24 steps, about
  6 minutes. That is fast enough, since trimming starts at 85%, before writes
  fail.
- The floor is 100 messages per subject, and the cap never goes above the
  configured value. If pressure remains at the floor, stop and report it through
  `storeHealth`: the space is held outside the store, or the subjects are too
  many or too large.
- The effective cap is saved as a root-node point, `storeMsgsPerSubject`, read
  at startup like `storeMetrics` (`store/store.go`). The cap at startup is the
  lower of the configured value and the point, or the configured value when
  there is no point. Streams keep a lowered cap across restarts, instead of
  being raised and trimmed again.
- The trimmer never raises the cap. To raise it, edit or clear the point in the
  UI, or from upstream through sync. A lower `--storeMaxMsgsPerSubject` takes
  effect at the next start.
- Write the point after each trim, once writes succeed again. If that write
  fails, the streams still hold the lowered cap, and the trimmer lowers the cap
  again if a restart brings back the older value.
- When the point changes at runtime, apply the new cap to every stream; this is
  how an edit in the UI raises history.
- Log each step: the trigger, the old and new cap, and the bytes before and
  after.

## Phase 3: Visibility

- `storeMsgsPerSubject` syncs upstream, so the cloud sees a device under
  pressure.
- Store bytes and the limit are already reported by the `natsServer` metrics
  type.
- Add the point type to `data/schema.go` and `ui/src/lib/siot/schema.ts`.
- Show `storeMsgsPerSubject` as a number input in the device editor
  (`ui/src/lib/nodes/device/Editor.svelte`), next to the `storeMetrics`
  settings, with a note that the trimmer lowers it and that raising it lets
  history grow again. This is how someone raises the cap after freeing space.

## Tests

- With a small `JetStreamMaxStore`, write until trimming runs. Writes keep
  succeeding, every subject still has its newest value, and a rarely written
  config point survives.
- With an injected disk usage function, low free disk starts trimming, and
  trimming stops and reports at the floor.
- A replica stream created after a trim gets the lowered cap.
- After a restart the cap is the lower of the point and the configured value;
  editing the point raises the cap on every stream.
- The health monitor keeps running when a check fails, and
  `TestWriteHealthStoreLimit` sees `storeHealth` return to ok.

## Docs and changelog

- `docs/ref/store.md`: when trimming starts, what it keeps, and the
  `storeMsgsPerSubject` point.
- ADR-7: change the retention default from 5000 to 20000, and add a note on
  trimming under size pressure.
- CHANGELOG: siot no longer exits when the store is unhealthy, and a full store
  trims old history and keeps accepting writes.

## Not included

- No `--storeMaxBytes`. The NATS default limit, 75% of free disk plus the store
  at each start, scales with the disk, and the free-disk check covers the rest.
  If a deployment needs to cap the store's share of a shared disk, add a
  percentage option at that point.
- No `--storeMinFreeDisk`. The thresholds are fixed.
