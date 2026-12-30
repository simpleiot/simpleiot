# Point Link

A point link copies points from one node to another as they arrive. Use it to
give a node a reading another node produces, such as sending the temperatures a
metrics node reports to an MCU that controls a fan.

## Configuration

Add a **Point Link** node under a device or a group:

- **Source Node** and **Point Type**: the points to copy.
- **Point Keys**: the keys to copy. With none listed, every key is copied.
- **Destination Node**: the node to write to.
- **Destination Type** and **Destination Key**: rename the copy. When blank, the
  copy keeps the source's type and key. A destination key needs exactly one
  source key.
- **Send current values on start**: also send the source's current values once
  when the link starts, is enabled, or is given another source or destination.
- **Disabled**: stops copying.

A copy with the same type and key as one of the destination's own points
overwrites it. Set a destination type when the names could collide.

## Readings and settings

A copy keeps the timestamp of the original, and a value is copied only when a
new point arrives, so a consumer can tell when the source has stopped.

Leave **Send current values on start** off for readings: an old temperature sent
at start would look current to an MCU, which does not check timestamps. Turn it
on for settings, such as a setpoint in a variable. It does not cover an MCU that
restarts while the link keeps running, so the MCU should save the settings it
needs.

## What a link can reach

The source and destination must be the link's parent or a node below it. A link
that joins two groups belongs at a level that contains both. A node that moves
out of reach stops the link, and one that moves back starts it again. The reason
a link is not copying is shown on its node.

A link does not copy:

- a point another link wrote, so links cannot form a loop
- a point type that holds a credential, such as `pass` or `authToken`

## Schema

This sends three temperatures to an MCU:

```yaml
nodes:
  - pointLink:
      description: AGX temperatures to EC
      nodeID: Metrics System
      pointType: temp
      pointKey: [cpu-thermal, gpu-thermal, soc0-thermal]
      destNodeID: EC
```

`nodeID` and `destNodeID` name nodes by description. `destPointType`,
`destPointKey`, `sendOnStart`, and `disabled` are optional.
