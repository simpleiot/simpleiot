# Store size limit and automatic trimming

## Goal
- A full JetStream store must never block writes. When the store nears its limit, SIOT drops old history and keeps each subject's newest value (ADR-7).
- Today the limit is chosen by NATS at startup: 75% of free disk plus 75% of the recovered store. siot.bec-systems.com reached it on 2026-12-18.
- Builds on the 2026-12-11 NATS health and metrics plan. At the limit, the health monitor (`server/health.go`) fails `WriteHealth` and exits after 3 checks (about 90 s), and the restart raises the NATS limit a little. When free disk falls below about a third of the store, the restart no longer helps and the process restarts in a loop. Trimming has to free space before the health monitor reaches its fail limit.

## Phase 1: Configurable limit
- Add `--storeMaxBytes` / `SIOT_STORE_MAX_BYTES`, read in `server/args.go`.
- Set `opts.JetStreamMaxStore` in `newNatsServer` (`server/nats-server.go`) when it is given.
- Without it, keep the limit NATS derives. The trimmer reads whatever the effective limit is, so it works either way.
- Log the effective limit at startup next to `retentionDescription`, and state that it counts uncompressed bytes.

## Phase 2: Trimmer in the store
- The server passes a usage function to the store config that returns stored bytes and the limit, from `Server.Jsz`, the same source as `natsStatsPoints` (`server/nats-stats.go`). The store's JetStream client cannot see server-level limits.
- A store goroutine checks usage every 15 s, faster than the health period. It also runs right away when a publish fails with error 10023.
- Above the high mark (85%), take the stream with the most bytes and halve its `MaxMsgsPerSubject` with `UpdateStream`. NATS trims every subject to its newest N messages.
- Repeat with the next stream until usage is below the low mark (75%). The floor is 1 message per subject, which always keeps current state.
- Keep the trimmed caps in memory, so that `applyPolicy` (`store/replica.go`) does not raise them again while the instance runs. A restart goes back to the configured retention, and the store refills toward the limit.
- Log every trim: stream, old and new cap, and bytes before and after.

## Phase 3: Visibility
- Store bytes and the limit are already reported by the `natsServer` metrics type (`metricNatsServerStoreBytes`, `metricNatsServerStoreMax`). Reuse them, without adding new store metrics.
- Add one root-node point, `storeTrimmed`, holding the time of the last trim. Set `storeHealth` to a warning while usage is above the high mark.
- Write these after trimming, when the store accepts writes again. The root node syncs upstream, so the cloud sees a device under storage pressure.
- Add the point type to `data/schema.go` and `ui/src/lib/siot/schema.ts`.

## Tests
- Set a small `JetStreamMaxStore` in a store test and write until trimming runs. Check that writes keep succeeding and every subject still returns its newest value.
- Check that a rarely written config point survives trimming of a busy stream.
- Check that `applyPolicy` does not undo a trimmed cap.
- Extend `TestWriteHealthStoreLimit`: with trimming on, the store recovers and the health monitor does not exit.

## Docs and changelog
- `docs/ref/store.md`: the limit, how trimming works, and what is lost (history, never current state).
- ADR-7: update the retention default from 5000 to 20000 and add a note on size pressure.
- CHANGELOG: a full store now trims old history and keeps accepting writes; new `--storeMaxBytes` option.

## Open questions
- Should the default limit be a fixed value, or a fraction of disk recomputed at each check?
- Should replica streams be trimmed before this instance's own streams?
