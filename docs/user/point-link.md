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

![a point link that copies the system load to a variable](images/point-link.png)

A copy with the same type and key as one of the destination's own points
overwrites it. Set a destination type when the names could collide.

## Calculating a value

With an **Expression**, a link writes a value calculated from several points
instead of copying them, such as the highest of three temperatures or a unit
conversion. Add an **Input** node under the link for each value:

- **Name**: what the expression calls the value.
- **Node**, **Point Type**, and **Point Key**: the point to read.
- **Oldest value (s)**: how old the value may be. Blank sets no limit. Set it
  for readings, so a sensor that stops does not leave an old value in the
  result.

On the link, set the destination node and **Destination Type**. The result is
calculated when any input changes, at most once each **Shortest interval (s)**
if that is set. When an input is missing or too old, or the result is not a
number, nothing is written and the link shows the reason.

![a point link with an expression and one of its inputs](images/point-link-expression.png)

| Part       | Accepted                                                                                                                                 |
| ---------- | ---------------------------------------------------------------------------------------------------------------------------------------- |
| Arithmetic | `+` `-` `*` `/` `%` and parentheses                                                                                                      |
| Comparison | `<` `<=` `>` `>=` `==` `!=`, giving 1 or 0                                                                                               |
| Logic      | `&&`, `\|\|`, and `!`, where any value but 0 is true                                                                                     |
| Functions  | `abs` `avg` `ceil` `clamp(x, low, high)` `exp` `floor` `ln` `log10` `max` `min` `pow(x, y)` `round` `sqrt` `when(condition, then, else)` |

The result is stored like any reading, by the
[recording policy](../ref/store.md#recording-policy) of the destination.

## Readings and settings

A copy keeps the timestamp of the original, and a value is copied only when a
new point arrives, so a consumer can tell when the source has stopped.

Leave **Send current values on start** off for readings: an old temperature sent
at start would look current to an MCU, which does not check timestamps. Turn it
on for settings, such as a setpoint in a variable. It does not cover an MCU that
restarts while the link keeps running, so the MCU should save the settings it
needs.

## What a link can reach

The source, each input, and the destination must be the link's parent or a node
below it. A link that joins two groups belongs at a level that contains both. A
node that moves out of reach stops the link, and one that moves back starts it
again. The reason a link is not copying is shown on its node.

A link does not copy:

- a point another link wrote, whether copied or calculated, so links cannot form
  a loop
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

This sends the highest of two temperatures, in Fahrenheit:

```yaml
nodes:
  - pointLink:
      description: Hottest zone
      expression: max(cpu, gpu)*1.8 + 32
      minInterval: 5
      destNodeID: EC
      destPointType: tempMaxF
      children:
        - pointLinkInput:
            description: CPU
            name: cpu
            nodeID: Metrics System
            pointType: temp
            pointKey: cpu-thermal
            maxAge: 30
        - pointLinkInput:
            description: GPU
            name: gpu
            nodeID: Metrics System
            pointType: temp
            pointKey: gpu-thermal
            maxAge: 30
```
