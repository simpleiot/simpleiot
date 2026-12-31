# Function

A function sets named outputs from named inputs with a short script. Use it to
copy points from one node to another, such as temperatures to an MCU, to
calculate a value, such as the highest of several temperatures, or to control
something.

**Contents**

<!-- toc -->

## Configuration

Add a **Function** node under a device or a group. It has inputs, a script, and
outputs:

```python
out.hottest = max(cpu, gpu)
```

![a function that calculates two outputs from two inputs](images/function.png)

An **input** has the name the script uses for it, and comes from:

- **a node**: choose the node, the **Point Type**, and the **Point Key**. The
  key `*` gives the script a [set](#sets) with every key.
- **a value** entered here, such as a target temperature. A
  [rule](rules.md#set-node-point) can change it by setting the point type
  `inputValue` with the input's name as the key.

An **output** is what the script assigns to `out.name`. It is stored on the
function as a point whose type is that name, so a
[rule condition](rules.md#node-state), a [dashboard](dashboards.md), or another
function can use it. Choose a node under **Also send to** to write it there too.

Other settings:

| Setting               | Meaning                                                                                                   |
| --------------------- | --------------------------------------------------------------------------------------------------------- |
| Oldest value (s)      | an input older than this is not used; blank sets no limit                                                 |
| Optional              | the script runs without this input, which is then `None`                                                  |
| Period (s)            | also run this often; blank runs only on a change                                                          |
| Shortest interval (s) | run at most this often                                                                                    |
| Initial value         | what the script reads from an output before it is first set                                               |
| Store every change    | send the output as a setting, which a [recording policy](../ref/store.md#recording-policy) does not limit |
| Send on every run     | send the output even when it has not changed                                                              |

When something is wrong, nothing is sent and the function shows the reason, with
the line of the script.

Changing the name of an input or output does not change the script.

## Copying points

One line copies a value, or a whole set:

```python
out.temps = temps
```

![a function that copies a set of points to another node](images/function-copy.png)

Each key keeps its own timestamp and is sent when a newer point arrives, so the
receiver can tell when the source has stopped. A key that is deleted at the
source is deleted in the copy. To copy only some keys, use
`pick(temps, "cpu", "gpu")`.

A single value has the time of the input that changed. At the start it has the
current time, so set **Oldest value** on an input if an old value would be
unsafe.

## The script

Scripts are written in
[Starlark](https://github.com/google/starlark-go/blob/master/doc/spec.md), a
small language that looks like Python. It has `if`, `for`, and `def`, and cannot
use files or the network. [Limits](#limits-and-errors) keep a run short.

| Name                  | Gives                                                 |
| --------------------- | ----------------------------------------------------- |
| `out.name`            | an output, to assign or to read                       |
| `dt`                  | seconds since the last run, 0 for the first           |
| `now`                 | the time of this run                                  |
| `time_of("a")`        | the timestamp of an input                             |
| `since(t)`            | how long ago a time was                               |
| `clamp(x, low, high)` | `x`, kept between two limits                          |
| `held`, `rising`, ... | timers, edges, and counts; see [Memory](#memory)      |
| `avg`, `sum`, `round` | the average or sum of values, and a rounded number    |
| `min`, `max`, `abs`   | as in Python                                          |
| `pick(set, "a", "b")` | the set with only these keys                          |
| `math`, `time`        | modules, such as `math.sqrt(x)` and `5 * time.minute` |
| `print(...)`          | writes to the log of the server                       |

A part that is needed more than once can be a helper function:

```python
def fan_speed(temp, target, gain=4):
    return clamp(20 + (temp - target)*gain, 20, 100)

out.cpu_fan = fan_speed(cpu, target)
out.gpu_fan = fan_speed(gpu, target, gain=6)
```

### Sets

An input with the key `*` is a set of values by key. It works like a Python
dictionary, and `max`, `min`, `avg`, and `sum` take its values with
`temps.values()`:

```python
out.hottest = max(temps.values())
out.count   = len(temps)
```

### When it runs

The script runs once when the function starts or is edited, when an input
changes, and every **Period** if one is set. It needs every input that is not
optional. A script that waits for time to pass needs a period.

### Memory

Reading `out.name` gives the value from the last run, so an output can hold a
total or a state. It is an ordinary point: it can be graphed, and a rule or a
person can set it back to 0.

```python
if running:
    out.hours += dt / 3600
```

After a restart, the function continues from the last value that was stored:

- With the default recording policy, a slow total may be stored only every 10
  minutes. Give it a shorter period if that matters.
- Do not use **average per period** or **store none** for an output used as
  memory.
- Turn on **Store every change** for an output that is compared with the last
  run.

To total a flow from its rate, here in gallons per minute, set the **Initial
value** of the output to 0:

```python
out.gallons += flow * dt / 60
```

The function sees every live value, so the total does not depend on how the rate
is stored. The flow over any time is the difference between two readings of the
total. Set a **Period**, such as 10 seconds, if the meter sends its rate only
when it changes. If the meter keeps its own total, use that instead, as it also
counts while Simple IoT is stopped.

Three functions keep their own memory, for the common cases:

| Function                    | Gives                                               |
| --------------------------- | --------------------------------------------------- |
| `held("name", x, duration)` | true once `x` has been on that long without a break |
| `rising("name", x)`         | 1 in the run where `x` turns on, and 0 otherwise    |
| `falling("name", x)`        | 1 in the run where `x` turns off, and 0 otherwise   |

```python
out.alarm = held("too_hot", temp > 80, 5 * time.minute)

if rising("door", door_open):
    out.opened = now

out.starts += rising("pump_on", running)
```

The last line is a counter. The count is an output, so it can be graphed and set
back to 0 like any total, and it needs an **Initial value** of 0.

The name is where the function keeps what it remembers, so each call has its
own. That memory is stored on every change, so after a restart a timer goes by
when its condition started and a start is not counted again. `held` needs a
**Period**, so that the script runs when the time is up.

A name has letters, digits, `_`, and `-`. It can be put together in a loop, such
as `held("hot_" + k, v > 80, time.minute)` for each key of a set.

### Time

Two times can be subtracted, and the result compared with a duration:

```python
if since(time_of("temp")) > 5 * time.minute:
    out.stale = True
```

An input's time comes from the clock of the device that measured it. **Oldest
value** counts from when the value arrived instead.

To remember a time, assign it to an output. It is stored as a time, to the
nanosecond, and shown as a date:

```python
if rising("heating", heating):
    out.on_since = now
```

`now` is in UTC. This uses a lower limit at night in local time, with `zone` as
an entered value such as `America/New_York`:

```python
local = now.in_location(zone)
quiet = local.hour >= 22 or local.hour < 7
out.limit = 40 if quiet else 100
```

`dt` is the time between runs. For a rate, use the time of the input:

```python
t = time_of("count")
if out.last_time != None and t > out.last_time:
    out.flow = (count - out.last_count) / (t - out.last_time).seconds * 60
out.last_count = count
out.last_time  = t
```

### Limits and errors

| Limit         | Value     |
| ------------- | --------- |
| Script length | 32 KB     |
| Steps per run | 1,000,000 |
| Time per run  | 3 seconds |

A step is one operation of the script, so a formula takes a few and a loop over
a large set takes more.

A run succeeds or fails as a whole. When it reaches a limit, or stops for any
other reason such as an input that is missing or a mistake in the script:

- The node turns red and shows the reason, with the line of the script where
  there is one. The reason is also the function's `error` point, so a rule can
  act on it.
- No output is sent. Every output keeps its last value and time.
- The function stays on. It runs again at the next input change or period, and
  the error clears when a run succeeds. `dt` is 0 for that run, so the time
  spent stopped is not counted.

A script that is too long, or that has a mistake found before it runs, does not
run until it is edited.

## What a function can reach

A node named by an input or output must be the function's parent or a node below
it. A function that joins two groups belongs at a level that contains both. A
node that moves out of reach stops the function, and one that moves back starts
it again. A point type that holds a credential, such as `pass`, cannot be read.

Functions can use each other's results. Functions that form a loop do not run,
and each one shows the names in the loop.

## Schema

A copy of every temperature to an MCU, which appears as a serial node:

```yaml
nodes:
  - function:
      description: Temperatures to EC
      inputNode:
        temps: Metrics System
      inputType:
        temps: temp
      inputKey:
        temps: "*"
      outputNode:
        temps: EC
      outputType:
        temps: temp
      script: out.temps = temps
```

Each setting is keyed by the name of its input or output. Nodes are named by
description, and `outputNode` is `self` for an output that stays on the
function. The types default to `value` and the keys to `0`.

This is a complete cooling controller. It sets a fan from the hottest recent
temperature, and counts the hours it runs and how often it starts. It runs the
fan at full speed when there is no recent temperature, and raises an alarm when
that, or a zone more than 5 degrees above the target, has lasted 5 minutes:

```yaml
nodes:
  - function:
      description: Cooling # name shown in the tree
      period: 5 # also run every 5 s, even when no input changes

      # Inputs: the key is the name the script uses
      inputNode:
        temps: Metrics System # read from this node
      inputType:
        temps: temp # the point type to read there
      inputKey:
        temps: "*" # every key, as a set: cpu, gpu, soc0
      inputValue:
        target: 70 # entered here, not read from a node; can be changed at any time

      # Outputs: the key is the name after "out." in the script
      outputNode:
        hottest: self # stays on this function
        runtime: self # stays on this function, and is read back as memory
        fan: EC # kept here, and also sent to the EC node
        temps: EC # kept here, and also sent to the EC node
        starts: self # stays on this function
        alarm: self # stays on this function, for a rule to act on
      outputType:
        fan: fanSpeed # the point type to write on EC
        temps: temp # the point type to write on EC, with the same keys
      outputInitial:
        runtime: 0 # value before the first run
        starts: 0 # the same
      outputRepeat:
        fan: 1 # sent on every run, so the MCU has it again after it restarts
      units:
        hottest: C # shown beside the value
        runtime: h # shown beside the value

      # The script: sets the outputs from the inputs
      script: |
        def recent(name, values, max_age):
            """The values of a set that are no older than max_age."""
            return [v for k, v in values.items()
                    if since(time_of(name, k)) <= max_age]

        fresh = recent("temps", temps, 30 * time.second)

        if fresh:
            hottest     = max(fresh)
            too_hot     = hottest - target > 5
            out.hottest = hottest
            out.fan     = clamp(20 + (hottest - target)*4, 20, 100)
        else:
            too_hot = False
            out.fan = 100     # nothing to go by, so cool as much as possible

        out.temps = temps

        running = out.fan > 20
        if running:
            out.runtime += dt / 3600     # hours
        out.starts += rising("fan_on", running)

        # an alarm after 5 minutes without data, or too far above the target
        out.alarm = held("over", not fresh or too_hot, 5 * time.minute)
```

The script checks the age of each temperature itself, so it keeps running and
can choose a safe speed when they stop. With **Oldest value** set instead, the
function would stop and the fan would keep its last speed. That suits a
calculation better than control.
