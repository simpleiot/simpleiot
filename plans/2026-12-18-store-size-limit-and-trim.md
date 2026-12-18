# Store size limit and automatic trimming

## Goal
- A full JetStream store must never block writes. When the store nears its limit, SIOT drops old history and keeps each subject's newest value (ADR-7).
- Today the limit is chosen by NATS at startup: 75% of free disk plus 75% of the recovered store. siot.bec-systems.com reached it on 2026-12-18.
- Builds on the 2026-12-11 NATS health and metrics plan. At the limit, the health monitor (`server/health.go`) fails `WriteHealth` and exits after 3 checks (about 90 s). With `Restart=always`, that becomes a restart loop that frees no space and takes down the UI, rules, and sync on every cycle.
- Decision: siot never exits on its own because of store health. It logs, reports, and keeps serving from its caches.

## Phase 1: Health monitor reports, never exits
- Remove `failLimit` and the exit from `healthMonitor.run`. Keep the checks, the log line on each change of state, and the `storeHealth` point.
- After a disk-full write error, NATS keeps the error on the stream (`setWriteErr` in `filestore.go`), even once space is freed. Detect that case: a stream write error while the disk has free space. Log and report "restart siot to resume writes". Do not restart.
- Update the exit description in `docs/ref/reliability.md` (line 39) and the store health entry in `CHANGELOG.md` (Unreleased).

## Phase 2: Configurable limit
- Add `--storeMaxBytes` / `SIOT_STORE_MAX_BYTES`, read in `server/args.go`.
- Set `opts.JetStreamMaxStore` in `newNatsServer` (`server/nats-server.go`) when it is given.
- Without it, keep the limit NATS derives. The trimmer reads whatever the effective limit is, so it works either way.
- Log the effective limit at startup next to `retentionDescription`, and state that it counts uncompressed bytes.
- Add `--storeMinFreeDisk` / `SIOT_STORE_MIN_FREE_DISK`, the free-disk fraction that starts trimming (default 10%).

## Phase 3: Trimmer in the store
- The server passes a usage function to the store config that returns stored bytes and the limit, from `Server.Jsz`, the same source as `natsStatsPoints` (`server/nats-stats.go`). The store's JetStream client cannot see server-level limits.
- The trimmer also checks free space on the `SIOT_DATA` filesystem with gopsutil `disk.Usage`, as `client/update.go` does. The JetStream limit is fixed at startup and counts only JetStream's messages, so free disk covers what the limit misses: update downloads, transferred files, logs, and other programs on the disk, a `--storeMaxBytes` set larger than the disk, and file store overhead such as index files and space not yet reclaimed after deletes.
- A store goroutine checks both every 15 s. It also runs right away when a publish fails with error 10023.
- Trim when either is under pressure: JetStream usage above 85% of its limit, or free disk below 10% of the filesystem. Take the stream with the most bytes and halve its `MaxMsgsPerSubject` with `UpdateStream`. NATS trims every subject to its newest N messages.
- Repeat with the next stream until both are clear again: usage below 75%, and free disk above 15%. The floor is 100 messages per subject (`trimFloorMsgsPerSubject`). That keeps current state plus some recent history, and it is never higher than the configured cap.
- Space on disk may come back only after NATS compacts the trimmed blocks. Re-check free disk on the next pass instead of trimming further in the same pass.
- When every stream is at the floor and the store is still over its limit or the disk is still low, stop trimming, then log and report it through `storeHealth`. Either the space is held by something other than the store, or the subjects are too many or too large for the limit.
- Keep the trimmed caps in memory, so that `applyPolicy` (`store/replica.go`) does not raise them again while the instance runs. A restart goes back to the configured retention, and the store refills toward the limit.
- Log every trim: stream, old and new cap, and bytes before and after.

## Phase 4: Visibility
- Store bytes and the limit are already reported by the `natsServer` metrics type (`metricNatsServerStoreBytes`, `metricNatsServerStoreMax`). Reuse them, without adding new store metrics.
- Add one root-node point, `storeTrimmed`, holding the time of the last trim. Set `storeHealth` to a warning while usage is above the high mark.
- Write these after trimming, when the store accepts writes again. The root node syncs upstream, so the cloud sees a device under storage pressure.
- Add the point type to `data/schema.go` and `ui/src/lib/siot/schema.ts`.

## Tests
- Set a small `JetStreamMaxStore` in a store test and write until trimming runs. Check that writes keep succeeding and every subject still returns its newest value.
- Check that a rarely written config point survives trimming of a busy stream.
- Use an injected disk usage function to check that low free disk starts trimming with the JetStream limit far away, and that trimming stops and reports once every stream is at the floor.
- Check that `applyPolicy` does not undo a trimmed cap.
- Extend `TestWriteHealthStoreLimit`: with trimming on, the store recovers and `storeHealth` returns to ok.
- Health monitor tests: a failing check is reported and logged, and `run` keeps going.

## Docs and changelog
- `docs/ref/store.md`: the limit, the free-disk threshold, how trimming works, and what is lost (history, never current state).
- ADR-7: update the retention default from 5000 to 20000 and add a note on size pressure.
- CHANGELOG: siot no longer exits when the store is unhealthy; a full store trims old history and keeps accepting writes; new `--storeMaxBytes` and `--storeMinFreeDisk` options.

## Open questions
- Should replica streams be trimmed before this instance's own streams?
