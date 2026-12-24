# Reliability

Reliability is an important consideration in any IoT system as these systems are
often used to monitor and control critical systems and processes. Performance is
a key aspect of reliability because if the system is not performing well, then
it can't keep up and do its job.

## High Availability

Reliability also covers what happens when part of the system is down. The
[high availability reference](high-availability.md) describes what the store and
synchronization design already protect, what running against an external or
hosted NATS cluster would take, and what happens to points published while the
application is stopped.

## Store health

All data goes through the JetStream store, so a store that cannot write is a
silent failure: the web UI loads and current values may look right, while new
values, history, and sync stop. The server checks the store every 30 seconds:

- The embedded NATS server accepts connections, JetStream is enabled, and every
  stream was recovered and has no write error. A full disk shows here as a write
  error on a stream.
- The store's last write succeeded. JetStream limits the store to 75% of the
  disk space free when it starts, and at that limit it refuses writes while
  reporting healthy, so the store tracks its own failed writes. After a failure
  it writes a small probe message to the same stream on each check, and reports
  healthy again once the probe succeeds. A healthy store is not probed, so the
  check adds no writes.

The result is the `storeHealth` point on the root device node: `ok`, or the
error. The point is written when the state changes, and the web UI shows it as
**Store** on the instance. It replicates upstream like any other point, but only
while the store can still write it, so it reports a partial failure or a
recovery. A store that cannot write at all is reported in the log.

A failed check never stops the process, since a restart frees no space and the
rest of the instance keeps working. The error is logged once, when it starts.
After a write fails because the disk is full, NATS refuses further writes to
that stream until it restarts, even once space has been freed, so the state then
says to free space and restart siot.

If siot cannot stay up long enough to free space, stop it and remove old history
with [`siot store trim`](store.md#removing-history-with-siot-stopped).

To see a disk filling up before it stops the store, add a metrics node of type
`natsServer`; see [NATS server metrics](../user/metrics.md#nats-server-metrics).

## Point Metrics

The fundamental operation of SimpleIoT is that it process `points`, which are
changes to `nodes`. If the system can't process points at the rate they are
coming in, then we have a problem as data will start to back up and the system
will not be responsive.

Points and other data flow through the NATS messaging system, therefore it is
perhaps the first place to look. We track several metrics that are written to
the root device node to help track how the system is performing.

These metrics are off by default. Turn them on with **Store metrics** on the
root device node (the `storeMetrics` point), and set how often they are reported
with `storeMetricsPeriod`, in seconds (60 when unset, 10 at the least). They are
ordinary points on the root node, so they replicate upstream like any other
data, and an upstream can turn them on for a device it syncs with.

The NATS client buffers messages that are received for each subscription and
then messages are
[dispatched serially one message at a time](https://docs.nats.io/developing-with-nats/receiving/async).
If the application can't keep up with processing messages, then the number of
buffered messages increases. This number is occasionally read and then
`min/max/avg` written to the `metricNatsPending*` points in the root device
node.

The time required to process points is tracked in the `metricNatsCycle*` points
in the root device node. The cycle time is in milliseconds.

We also track point throughput (messages/sec) for various NATS subjects in the
`metricNatsThroughput*` points.

These metrics should be graphed and notifications sent when they are out of the
normal range. Rules that trigger on the point type can be installed high in the
tree above a group of devices so you don't have to write rules for every device.

## Database interactions

Database operations greatly affect system performance. When Points come into the
system, we need to store this data in the primary and time series stores (ex
Victoria Metrics). The time it takes to read and write data greatly impacts how
much data we can handle.

## IO failures

All errors reading/writing IO devices should be tracked at both the device and
bus level. These can be observed over time and abnormal rates can trigger
notifications. Error counts should be reported at a low rate to avoid using
bandwidth and resources - especially if multiple counts are incremented on an
error (IO and bus).

## Logging

Many errors are currently reported as log messages. Eventually some effort
should be made to turn these into error counts and possibly store them in the
time series store for later analysis.
