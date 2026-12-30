# Plan: Function node

**Branch:** `cbrake/main` **Branched from:** `08187d96`

## Why

The point link node copies points from one node to another, and with an
expression it calculates a value from several. The second job does not fit it:

- **A result has no home.** "Hottest zone" is a new value with units and
  history. A link has to write it to another node, so it takes a variable, a
  link, and an input for each value.
- **Results cannot be combined.** A link ignores what another link wrote, so one
  calculation cannot use the result of another.
- **One result each, and no memory.** Running totals, hysteresis, and several
  results from the same inputs are out of reach.

## Goal

One **Function** node replaces the point link. It has named inputs, named
outputs, and a short script that sets the outputs from the inputs. The same node
covers a copy, a formula, and a small control program. Everything is on the one
node, as points.

## Complete example

A cooling controller reads every temperature of a metrics node. It works out the
hottest, sets a fan on an MCU, passes the temperatures on, and counts how long
the fan has run above its minimum. It ignores old temperatures, and runs the fan
at full speed when there are no recent ones. It raises an alarm when either that
or a zone more than 5 degrees above the target has lasted 5 minutes.

```yaml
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
      over: self # stays on this function; the script compares it with the last run
      over_since: self # stays on this function, and is read back as memory
      alarm: self # stays on this function, for a rule to act on
    outputType:
      fan: fanSpeed # the point type to write on EC
      temps: temp # the point type to write on EC, with the same keys
    outputInitial:
      runtime: 0 # value before the first run
    outputTime:
      over_since: 1 # holds a time, not a number
    outputSetting:
      over: 1 # stored on every change, so a restart reads the right value
      over_since: 1 # the same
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

      if out.fan > 20:
          out.runtime += dt / 3600     # hours

      # an alarm after 5 minutes without data, or too far above the target
      over = not fresh or too_hot
      if over and not out.over:
          out.over_since = now

      out.over  = over
      out.alarm = over and since(out.over_since) > 5 * time.minute
```

Each entry under `inputNode`, `inputType`, and so on is one ordinary point: the
setting is the point type, the input or output's name is the key, and the data
is text or a number. There is no JSON.

### The inputs

| Input    | Comes from                                     | In the script                                  |
| -------- | ---------------------------------------------- | ---------------------------------------------- |
| `temps`  | every key of `temp` on the Metrics System node | a set of values, `{"cpu": 72, "gpu": 78, ...}` |
| `target` | a value entered on the function                | the number 70                                  |

- `temps` is left out of `inputValue` and `target` out of `inputNode`: an input
  is one or the other.
- `target` is like a variable that belongs to this function. A person or a rule
  can change it, and the script runs again. The script cannot change it.
- `temps` keeps the last value of every key, however old. The script checks the
  ages itself; see [Old values](#old-values).

### The outputs

| Output       | `outputNode` | Point on the function          | Also sent to                 |
| ------------ | ------------ | ------------------------------ | ---------------------------- |
| `hottest`    | `self`       | `hottest` / `0`                |                              |
| `runtime`    | `self`       | `runtime` / `0`                |                              |
| `fan`        | EC           | `fan` / `0`                    | `fanSpeed` / `0` on EC       |
| `temps`      | EC           | `temps` / `cpu`, `gpu`, `soc0` | `temp` / the same keys on EC |
| `over`       | `self`       | `over` / `0`                   |                              |
| `over_since` | `self`       | `over_since` / `0`, a time     |                              |
| `alarm`      | `self`       | `alarm` / `0`                  |                              |

- Every output is a point on the function, named after the output. Dashboards,
  rules, and other functions can read it there.
- `self` means the output stays on the function. Naming another node sends it
  there as well.

### The script

| Line                                               | What it does                                                                                                            |
| -------------------------------------------------- | ----------------------------------------------------------------------------------------------------------------------- |
| `def recent(name, values, max_age):`               | A [helper function](#helper-functions). It lists the values whose timestamp is recent enough.                           |
| `fresh = recent("temps", temps, 30 * time.second)` | The temperatures from the last 30 s. A plain name is a working value, gone when the run ends.                           |
| `if fresh:`                                        | True when at least one value is recent enough.                                                                          |
| `hottest = max(fresh)`                             | Another working value, used on the next three lines.                                                                    |
| `too_hot = hottest - target > 5`                   | Set in both branches, so the alarm can use it either way.                                                               |
| `out.hottest = hottest`                            | Sets an output. With no recent values it is not assigned, so it keeps its old value and time.                           |
| `out.fan = 100`                                    | What to do without data.                                                                                                |
| `out.temps = temps`                                | Copies every key, including ones that appear later. Only keys that changed are sent, so an old value is not sent again. |
| `if out.fan > 20:`                                 | Reads back an output, here the value set earlier in this run.                                                           |
| `out.runtime += dt / 3600`                         | Adds to the value from the last run, so the output is also memory.                                                      |
| `if over and not out.over:`                        | True only on the run where the trouble starts, since `out.over` still has the last run's value.                         |
| `out.over_since = now`                             | Keeps the time that happened.                                                                                           |
| `since(out.over_since) > 5 * time.minute`          | Compares how long ago that was with a duration.                                                                         |

`dt` is the number of seconds since the last run, and `now` is the time this run
started. `period: 5` runs the script every 5 s even when no temperature changes,
so the running time is counted and the alarm is raised on time.

### What it produces

These results are from running the script in Starlark with stand-ins for `out`,
`clamp`, `since`, and `time_of`. Each row starts with a `runtime` of 12.5 h and
a `dt` of 5 s:

| cpu, gpu, soc0        | `target` | `hottest` | `fan` | `runtime` |
| --------------------- | -------- | --------- | ----- | --------- |
| 72, 78, 69            | 70       | 78        | 52    | 12.5014   |
| 72, 78, 69            | 65       | 78        | 72    | 12.5014   |
| 60, 61, 58            | 70       | 61        | 20    | 12.5      |
| 72, 78 (40 s old), 69 | 70       | 72        | 28    | 12.5014   |

The second row is what happens when someone lowers the target. In the third the
fan is at its minimum, so no time is added. In the last the gpu value is too old
to use, so the cpu is the hottest.

The alarm depends on what came before, so this is one sequence with a `target`
of 70, starting with no stored outputs. The metrics node stops after the first
line and comes back at the end:

| Time     | Age of `temps` | `hottest` | `fan` | `over` | `over_since` | `alarm` |
| -------- | -------------- | --------- | ----- | ------ | ------------ | ------- |
| 08:00:00 | 0 s            | 72        | 28    | 0      |              | 0       |
| 08:00:30 | 30 s           | 72        | 28    | 0      |              | 0       |
| 08:00:35 | 35 s           | 72        | 100   | 1      | 08:00:35     | 0       |
| 08:05:35 | 335 s          | 72        | 100   | 1      | 08:00:35     | 0       |
| 08:05:40 | 340 s          | 72        | 100   | 1      | 08:00:35     | 1       |
| 08:05:45 | 0 s            | 72        | 28    | 0      | 08:00:35     | 0       |

At 08:05:35 it has been exactly 5 minutes, which is not yet more than 5. A zone
that is too hot raises the alarm in the same way. Time spent switched off counts
too: if `over` was set before a restart and still is after it, the alarm goes by
the original time. That is why `over` and `over_since` are settings: stored as
samples, they could be minutes old after a restart and belong to an earlier
alarm.

`hottest` stays at 72 while there is no data, since the script does not assign
it then. Its time shows how old it is.

### Old values

There are two ways to leave out old values:

|                     | `inputMaxAge`                                                          | `time_of` in the script                      |
| ------------------- | ---------------------------------------------------------------------- | -------------------------------------------- |
| Old keys of a set   | left out before the script sees them                                   | the script decides                           |
| Nothing recent left | the script does not run, `error` is set, and outputs keep their values | the script runs and can choose a safe value  |
| Needs a `period`    | no                                                                     | yes, since nothing arrives to start a run    |
| Suits               | displays and calculations                                              | control, where the last output may be unsafe |

An input that has never had a value is different: the script does not run until
there is one, unless the input is marked optional.

### Smaller functions

A formula is one line, with the inputs `cpu` and `gpu` and the output `hottest`:

```python
out.hottest = max(cpu, gpu)
```

So is a copy of three of the temperatures, which is a point link's job today:

```python
out.temps = pick(temps, "cpu", "gpu", "soc0")
```

### Helper functions

A script can define its own functions with `def`, to name a step, as `recent`
does in the complete example, or to use it more than once. With `cpu` 72, `gpu`
78, and `target` 70, this gives 28 and 68:

```python
def fan_speed(temp, target, gain=4):
    """Fan speed in percent for a temperature."""
    if temp > 95:
        return 100
    return clamp(20 + (temp - target)*gain, 20, 100)

out.cpu_fan = fan_speed(cpu, target)
out.gpu_fan = fan_speed(gpu, target, gain=6)
```

- A name set inside a helper function stays inside it. To keep a value for the
  next run, use an output.
- A helper function cannot call itself; Starlark stops with an error.
- An unknown name is found before the script runs, even in a helper function
  that is never called.

The documentation says "Function node" for the node and "helper function" for
these, so the two are not confused.

## Design

### Points

| Point           | Key    | Meaning                                            | If not set           |
| --------------- | ------ | -------------------------------------------------- | -------------------- |
| `script`        |        | the script                                         | nothing runs         |
| `period`        |        | run this often, in seconds                         | only on a change     |
| `minInterval`   |        | shortest time between runs, in seconds             | 10 ms                |
| `error`         |        | why the function is not running                    |                      |
| `disabled`      |        | the function does not run                          | it runs              |
| `inputNode`     | input  | node to read                                       |                      |
| `inputType`     | input  | point type to read                                 | `value`              |
| `inputKey`      | input  | point key to read, or `*` for a set with every key | `0`                  |
| `inputMaxAge`   | input  | oldest value to use, in seconds                    | any age              |
| `inputOptional` | input  | run without this input, which is then `None`       | the input is needed  |
| `inputValue`    | input  | a value entered here, in place of a node           |                      |
| `outputNode`    | output | node to send to, or `self`                         |                      |
| `outputType`    | output | point type to write there                          | `value`              |
| `outputKey`     | output | point key to write there; not allowed for a set    | `0`                  |
| `outputInitial` | output | value before the first run                         | `None`               |
| `outputSetting` | output | send as a setting, so that every change is stored  | a sample             |
| `outputRepeat`  | output | send on every run that assigns it, changed or not  | only when it changes |
| `outputTime`    | output | the output holds a time                            | a number or text     |
| `units`         | output | units                                              |                      |

An input is declared by `inputNode` or `inputValue`, and an output by
`outputNode`. Points for a name that is not declared are an error.

### Names

- Names are letters, digits, and underscores, do not start with a digit, and are
  not Starlark keywords or built-in names. `dt`, `now`, and `out` are taken.
- An output's name becomes a point type on the function, so it cannot be any
  point type in the table above (`script`, `period`, `units`, and the rest), a
  type every node uses (`description`, `recordPolicy`, `fieldMode`), or a secret
  type. The list of the function's own types is built from the `point` tags of
  its config struct, so a new setting is covered when it is added. This is the
  same problem as `promReservedTypes` in `client/metrics-prom.go`.
- An input and an output may share a name, as `temps` does.
- Assigning an output that is not declared is an error. A declared output that
  the script never mentions is reported too.

### When it runs

- When an input changes, when an `inputValue` is edited, and each `period`.
  Never because of the function's own outputs.
- A write to an output by someone else, such as a total set back to 0, does not
  start a run either. The next run reads the new value.
- Once at the start, and after the function is edited, as soon as the needed
  inputs are available. `dt` is 0 for this run.
- With `period` blank, only on those events. This suits copies and formulas. A
  script that depends on time needs a period: without one, a timeout is not
  noticed until an input changes, and `dt` covers the whole gap, so a total
  counts all of it by the state at the new run.
- The function keeps its own timer for `inputMaxAge`, whether or not there is a
  period. When a needed input becomes too old, `error` is set then, rather than
  at the next run. When a key of a set or an optional input becomes too old, the
  script runs without it.
- At least 10 ms apart, using the newest values. If a key changes twice within
  that time, only the newer value is copied.
- If a needed input is missing or too old, the script does not run and `error`
  names the input. A set with no values left counts as missing.
- A run succeeds or fails as a whole. After an error nothing is sent, and
  `error` gives the line. One missing input therefore stops every output, unless
  it is marked optional and the script handles `None`.
- `dt` is 0 on the first run after a start, and after a run was skipped for a
  missing input, so that time is not counted.

### What is sent

- An output is sent when the script assigns it a value that differs from its
  current one. With `period: 5`, an unchanged result is therefore not published
  every 5 s. `outputRepeat` sends it on every run that assigns it, for a target
  that may have lost the value, such as an MCU that restarted.
- An output that a branch skips keeps its value and time. A dashboard still
  shows it, so the documentation says to check its time, or to assign a value
  for that case.
- `True` and `False` are sent as 1 and 0, and text as text. In an `if`, 0 is
  false, so on/off inputs work as expected.
- **Copies of a set keep the original times**, and only keys that changed are
  sent. The set is a type of ours that carries the time of each key, through
  `pick` as well.
- When a key of a set is deleted at its source, it leaves the set, and a copy
  deletes the same key at its target.
- Any other output has the time of the input that caused the run, or the current
  time for a periodic run or if that would not be newer than its last value.
- If someone else writes the target point, the newest value applies, as with
  rules and links today.

### Outputs as memory

Reading `out.name` gives the value set earlier in the run, or else the
function's current value. That value is an ordinary point, so it can be seen,
and a rule or a person can set a total back to 0.

After a restart it is the last value stored, which depends on the recording
policy. Policies apply to a point type, so each output can have its own. The
documentation has to say:

- With the built-in policy a slow total may be stored only every 10 minutes, and
  a crash loses the rest. Give an important one a shorter period.
- **Average per period** stores averages, and **store none** stores nothing.
  Neither suits an output used as memory.
- An output that the script compares with the last run, such as `over`, and one
  that goes with it, such as `over_since`, should be settings (`outputSetting`).
  Stored as samples, they can be out of date after a restart and out of step
  with each other, and the script then acts on a change that did not happen.

### Time

The `time` module has two types, both with nanosecond resolution: `time.time`,
and `time.duration` for the difference between two times. Adding a duration to a
plain number is an error, so units are not mixed up by accident.

| In the script             | Gives                                                        |
| ------------------------- | ------------------------------------------------------------ |
| `now`                     | the time the run started                                     |
| `time_of("count")`        | the timestamp of an input, or `None` if it has no value      |
| `time_of("temps", "cpu")` | the timestamp of one key of a set; without a key, the newest |
| `since(t)`                | `now - t`                                                    |
| `5 * time.minute`         | a duration                                                   |
| `(a - b).seconds`         | a duration as a number                                       |

- `time.now()` returns the same time as `now`, so every line of a run agrees and
  tests are repeatable.
- `now` is in UTC. `now.in_location("America/New_York").hour` gives local time.
  The binary includes the time zone data (`time/tzdata`), so this works on an
  image that has none.
- The name in `time_of` is quoted, because `count` itself is only a number. An
  unknown name is an error.
- An input's time comes from the clock of the device that measured it, so
  `since(time_of("count"))` is only as good as the two clocks agree.
  `inputMaxAge` has the same limit.

**Keeping a time between runs.** An output with `outputTime` set holds a time.
It is stored as an integer point in nanoseconds since 1970, so nothing is lost,
and reading it gives a time again. The UI shows it as a date. Assigning a time
to any other output is an error, as is a number to this one.

`dt` is the time between runs, not between samples, so a rate has to use the
input's own time. Flow in units per minute from a counter, with `last_time`
marked as a time:

```python
t = time_of("count")

if out.last_time != None and t > out.last_time:
    out.flow = (count - out.last_count) / (t - out.last_time).seconds * 60

out.last_count = count
out.last_time  = t
```

The alarm in the [complete example](#complete-example) shows how to act on
something that has lasted for a time. It needs a `period`, so that the script
runs while nothing changes.

A lower limit at night, with the time zone entered as the `inputValue` named
`zone`, such as `America/New_York`. It also needs a `period`, such as 60 s, so
that the limit changes on time:

```python
local = now.in_location(zone)
quiet = local.hour >= 22 or local.hour < 7

out.limit = 40 if quiet else 100
```

To compare with a specific time,
`time.time(year=..., month=..., day=..., hour=..., minute=..., location=zone)`
builds one.

A script cannot set the timestamp of an output; see
[What is sent](#what-is-sent).

### The language

Scripts are [Starlark](https://github.com/google/starlark-go), a small Python
dialect. It has no access to files or the network. We add `out`, `dt`, `now`,
`time_of`, `since`, `clamp`, `sum`, `avg`, `round`, `pick`, and the `math` and
`time` modules that come with it. `load` is not available.

Scripts are compiled with the `TopLevelControl` and `GlobalReassign` options,
which are off by default. With them, `if` and `for` work outside a helper
function, and a plain name can be set in more than one place, as `too_hot` is in
the complete example. `while` and recursion stay off.

It adds about 1.2 MB to the 33.5 MB stripped ARM binary, a third of which is the
time zone data.

**Limits.** Scripts run on Google's interpreter, in a goroutine of the server. A
run may take 1,000,000 steps (`Thread.SetMaxExecutionSteps`) and one second, and
a script may be 32 KB long. A script can only be cancelled between two
operations. One long operation is left to finish in the background while the
function reports the time limit, and the script does not run again until it has.

### What a function can reach

Unchanged from point links. A node named by an input or output must be the
function's parent or below it (`checkScope` and `checkWriteTarget` in
`client/scope.go`). A secret point type is refused as an input, since a copy
under another name would reveal it. The checks run again when the tree changes.
The script never sees a node ID.

### Loops

Functions may read each other's results, so loops have to be found. Inputs and
outputs are declared, so this happens before anything runs:

1. List every function with `GetNodes(nc, "all", "all", "function", false)`,
   which reads the store's cache.
2. Function A leads to function B when B reads a result on A or a point that A
   sends to, or when A sends to an `inputValue` of B. Points match by node,
   type, and key. When either side is a set, they match by node and type alone,
   since the keys of a set are not known ahead.
3. A function that can reach itself does not run, and its `error` names the
   functions in the loop.

Each function makes this check for itself and sets only its own `error`, so the
instance that runs a function is the one that reports on it. A device's function
that is mirrored upstream runs on the device. A loop through functions on two
instances is found by the instance that can see both, usually the upstream one;
its function stops, and that opens the loop.

The check runs again when any function is added, removed, or edited. It replaces
`isFromLink`. An input that reads the function's own output is refused, since
`out.name` does that.

A loop through something else, such as a rule or an MCU that sends a value back,
is not seen. The 10 ms limit bounds the work it causes.

### One client for each function

`pointLink` is in `treeScopedTypes`, so a link with several edges runs once for
each. A function writes its own points, and a total would be counted twice, so
`function` goes in `primaryTypes` in `data/edge_role.go`: it runs in one place,
and mirrors only show it.

### YAML files

`inputNode` and `outputNode` join `refTypes` in `client/apply.go`, so a file
names a node by its description. `self` is stored as it is and is never
resolved, in a file or in an export. A node whose description is `self`
therefore cannot be named by these two points.

### User interface

- One form: a box for each input, a box for each output, and the script between
  them. Adding, renaming, or removing one changes all of its points in one save.
- An input's box offers **from a node** or **a value**. An output's box shows
  its current value, as a date for one that holds a time, and **Also send to**
  for another node.
- The script uses the code editor in `ui/src/lib/inputs/code/`. It has no Python
  highlighting today, which would be a new dependency.
- Renaming an input or output does not change the script; the error that follows
  names the line.
- Where a rule, a dashboard, or another function picks a point, a function's
  outputs are offered by name.

### Alternatives considered

- **Child nodes for inputs and outputs.** Each would hold its settings together
  and could be picked in the tree. But a copy would be three nodes, and the
  inputs could not be seen beside the script.
- **[Expr](https://github.com/expr-lang/expr) for the script.** It checks types
  before running and has a memory limit, and outputs could run independently. It
  has no assignment, `if` blocks, or loops over steps, so memory and sequencing
  would need a second language later. It adds 0.85 MB.
- **The current expression evaluator with assignments.** No new dependency, but
  the language would be ours to design and document.
- **Matching inputs to outputs by order or name.** Unclear when the counts
  differ. An assignment in the script says it plainly.
- **Separate link, equation, and script nodes.** They would share inputs,
  outputs, checks, and loop detection.
- **An expression on the variable node.** People, rules, and links write a
  variable. A calculated one would need rules for what happens when they do.

## Phase 1: Script engine

- [x] Add Starlark, with `out`, `dt`, sets, and the added functions, as a
      package that knows nothing about nodes. Compile with `TopLevelControl` and
      `GlobalReassign`.
- [x] Step, time, and script size limits.
- [x] Include `time/tzdata`, and measure the binary again.
- [x] Time: `now`, `time_of`, `since`, the `time` module with its clock set to
      the start of the run, and outputs that hold a time.
- [x] Check names and assignments before the first run.
- [x] Tests: the complete example with the results in its table, memory between
      runs, an undeclared output, `None`, on/off values, text, the flow, quiet
      hours, and helper function examples, a time that is unchanged after being
      stored, the step limit, a helper function that calls itself, and an
      unknown name in a helper function that is never called.

## Phase 2: Function client

- [ ] Replace the `pointLink` and `pointLinkInput` schema with `function` in
      `data/schema.go` and `ui/src/lib/siot/schema.ts`, and classify it in
      `data/edge_role.go`.
- [ ] Remove `ui/src/lib/nodes/pointLink*` and add a minimal
      `ui/src/lib/nodes/function/` editor in the same commit, since
      `coverage.test.ts` needs an editor for every type in `schema.ts`. Phase 4
      replaces it with the full form.
- [ ] Replace `client/point-link*.go` and `client/expression.go` with the
      function client: inputs, sets, ages, outputs, times, and `period`.
- [ ] `refTypes`, including `self`.
- [ ] Until phase 3, a function ignores a point that another function wrote, as
      `isFromLink` does for links today, so that two copies cannot form a loop
      in the meantime.
- [ ] Port the point link tests that still apply. Add: a set whose keys appear
      and become too old, original times on a copy, a setting stored at once, a
      total that continues after a restart, a total set to 0 by someone else, an
      output named after each of the function's own point types, a mirrored
      function that runs once, a run at the start, an input that becomes too old
      with no period set, an unchanged output that is sent once and one with
      `outputRepeat` that is sent each run, a key deleted at the source, and an
      alarm like the example's across a restart.

## Phase 3: Loops

- [ ] Find loops as described, and check again after an edit to any function.
      Remove the guard from phase 2, so functions can read each other's results.
- [ ] Tests: A to B to A, a loop through an `inputValue`, two copies in opposite
      directions, a loop closed by an edit and one opened by an edit, a chain of
      three without a loop, a set written by one function and a single key of it
      read by another, and a loop through a rule held to the 10 ms limit.

## Phase 4: User interface

- [ ] The full form, replacing the minimal editor from phase 2.
- [ ] A function's outputs in the point pickers and dashboard widgets.
- [ ] Check in a browser: a copy, a formula, and the complete example.

## Phase 5: Documentation

- [ ] Replace `docs/user/point-link.md` with `docs/user/function.md`, built
      around the complete example, with the notes on memory and loops. Update
      the pages that link to it, `docs/ref/data.md`, and `CLAUDE.md`.
- [ ] Update the screenshot demo, its shots, and the `siot-build` skill.
- [ ] Rewrite the point link entries under Unreleased in `CHANGELOG.md` for the
      function node.

## Incompatible changes

The point link node has not been in a release, so the changelog needs no
incompatibility note. An instance built from this branch has to have its point
links entered again as functions.

## Verification

1. On a Jetson with an MCU, run the complete example. Confirm on the MCU's
   console that the temperatures and the fan speed arrive.
2. Show `hottest` on a dashboard and use it in a rule condition.
3. Lower `target` from the UI and confirm that the fan speed follows, and that
   `alarm` turns on once a zone has been 5 degrees over for 5 minutes. Raise
   `target` again and confirm that `alarm` turns off.
4. Stop the metrics node. Confirm that the fan goes to full speed after about 30
   s, and that `alarm` turns on 5 minutes later.
5. Restart while `alarm` is on, and confirm that `runtime` continues and that
   `alarm` comes back on without waiting another 5 minutes.

## Out of scope

- **Choosing a target while running**, such as every pump in a group.
- **Sharing code between functions.**
