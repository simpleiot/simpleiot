# Rules

**Contents**

<!-- toc -->

The Simple IoT application has the ability to run rules - see the video below
for a demo:

<iframe width="640" height="360" src="https://www.youtube.com/embed/pb_a6oEdFJI" title="Simple IoT Rules Demo" frameborder="0" allow="accelerometer; autoplay; clipboard-write; encrypted-media; gyroscope; picture-in-picture; web-share" referrerpolicy="strict-origin-when-cross-origin" allowfullscreen></iframe>

Rules are composed of one or more conditions and actions. All conditions must be
true for the rule to be active.

To calculate a value rather than act on one, use a [function](function.md). A
condition can watch its outputs, such as the highest of several temperatures.

Node point changes cause rules of any parent node in the tree to be run. This
allows general rules to be written higher in the tree that are common for all
device nodes (for instance device offline).

In the below configuration, a change in the SBC propagates up the node tree,
thus both the `D5 on rule` or the `Device offline rule` are eligible to be run.

![rules](images/rules.png)

## Node linking

A condition watches a node and an action sets one. To choose it, start typing
its description in the Node field and pick from the matches. The search runs on
the server, so the node need not be expanded in the tree. The field then shows
the node's description with a link to it, and stores the node's ID. A node that
no longer exists shows as not found, with its ID.

A node copied in the tree is offered first, before anything is typed.

Once a node is chosen, the point type list includes the types that node carries,
and the point key field suggests the keys it has for the chosen type.

## Conditions

Each condition may optionally specify a minimum active duration (`minActive`),
in minutes, that it has to hold continuously before it is considered met. This
is a pending period, and it keeps a brief spike — a level that grazes a
threshold, a device that drops offline for a few seconds — from activating the
rule at all. An input that crosses the threshold and returns before the period
expires never activates the condition, and the wait starts over the next time it
crosses.

A condition may also specify a minimum inactive duration (`minInactive`), the
mirror image of `minActive`: once the condition is met, it stays met until its
input has been clear for that many minutes. An input that returns before the
duration expires cancels the wait and the condition never goes inactive, so a
value oscillating around a threshold is one incident and one notification rather
than one per cycle.

Both durations are in-process state, so they restart if the instance restarts or
the rule is edited. Disabling a rule clears them as well.

Together with the [repeat interval](#notifications) on a notify action, these
durations follow the model Grafana alerting and Prometheus Alertmanager have
converged on, because they address the same problems: noisy conditions,
flapping, and notification fatigue. Two of Grafana's defenses are handled
elsewhere in Simple IoT rather than in the rule. Evaluating over an aggregation
window instead of raw samples belongs in the client producing the point, and a
recovery threshold separate from the firing threshold is done with two rules or
an inactive action as described in [Set node point](#set-node-point).

### Node state

![point value condition](images/rule-condition.png)

A point value condition looks at the point value of a node to determine if a
condition is met. Qualifiers that filter points the condition is interested in
can set including:

- Node ID (if left blank, any node that is a descendant of the rule parent)
- Point type ("value" is probably the most common type)
- Point Key (used to index into point arrays and objects)

If the provided qualification is met, then the condition may check the point
value/text fields for a number of conditions including:

- number: `>`, `<`, `=`, `!=`
- text: `=`, `!=`, `contains`
- boolean: `on`, `off`

A condition that names a node starts from that node's current points, so a rule
takes the state it finds when it starts rather than waiting for the node's next
change. A rule watching a switch that is already on is active as soon as it
starts, and a rule created by an import follows its switches from the first
change.

### Schedule

Rule conditions can be driven by a schedule that is composed of:

- start/stop time
- weekdays
- dates

If no weekdays are selected, then all weekdays are included.

When the dates are used, then weekdays are disabled.

Conversely, when a weekday is enabled, dates are disabled.

As a time range can span two days, the start time is used to qualify weekdays
and dates.

![schedule condition](images/rule-schedule.png)

See also a video demo:

<iframe width="791" height="445" src="https://www.youtube.com/embed/WllM0acCOss" title="Creating an Alarm Clock with Simple IoT schedules" frameborder="0" allow="accelerometer; autoplay; clipboard-write; encrypted-media; gyroscope; picture-in-picture; web-share" allowfullscreen></iframe>

## Actions

Actions run when the rule changes state. Actions of type `action` run on the
inactive to active transition, and actions of type `actionInactive` run on the
active to inactive transition. Editing a rule, a condition, or an action while
the rule is active does not re-run the actions — only a change of state does.

Disabling a rule makes it inactive, which is a transition like any other, so
disabling an active rule runs its inactive actions once and further edits while
it stays disabled run nothing.

Rule state is persisted, so a restart resumes in the state the rule was in and
does not re-run the actions or re-send the notification for a state that has not
changed.

An action that has never run is the exception. On a new or restored instance, or
when an action is added to a rule, it runs as soon as the rule is in the state
it belongs to, so a rule that starts inactive still sets its outputs. Each
action records that it has run in its `active` point.

### Notifications

A notify action publishes a [notification](notifications.md) point on the rule
node each time the rule goes active (or inactive, for an inactive action). The
notification carries the rule description as the subject and names the node that
triggered the rule in the message. From there it is delivered to users and
messaging services in scope as described in the
[notifications documentation](notifications.md).

Each state transition sends one notification. A notify action may also set a
repeat interval, in minutes, which turns on two behaviors at once:

- **A reminder.** While the rule stays active, an action of type `action`
  re-sends its notification every interval, so a long running condition is not a
  single message that scrolled away hours ago. An inactive action does not
  repeat — a resolved rule is the normal state, so a reminder about it would
  never stop.
- **A rate limit.** An action does not notify more often than its repeat
  interval no matter how often the rule transitions. The transition still
  happens and the rule state is still correct; only the notification is dropped.
  This bounds the damage from a condition that flaps faster than its `minActive`
  and `minInactive` durations guard against.

With no repeat interval set, an action sends one notification per transition and
is not rate limited. Send times are in-process state, so they reset if the
instance restarts.

### Set node point

![set node point action](images/rule-action.png)

Rules can also set points in other nodes. For simplicity, the node ID must be
currently specified along with point parameters and a number/bool/text value.

The target has to be the rule's parent or a node below it. An action that names
a node elsewhere in the tree is refused, and the reason is shown as an error on
the action. A rule that needs to reach across groups belongs at a level that
contains both.

Typically a rule action is only used to set one value. In the case of on/off
actions, one rule is used to turn a value on, and another rule is used to turn
the same value off. This allows for hysteresis and more complex logic than in
one rule handled both the on and off states. This also allows the rules logic to
be stateful. If you don't need hysteresis or complex state, the rule "inactive
action" can be used, which allows the rule to take action when it goes both
active and inactive.

To change a value entered on a [function](function.md), such as a target
temperature, set its `inputValue` point with the name of the input as the key.

### Play audio

A play audio action plays a sound file with [mpv](https://mpv.io/), which must
be installed on the instance running the rule. mpv plays any common format, such
as WAV, MP3, or OGG.

- **Device** is the ALSA device, such as `default`. Leave it empty to use mpv's
  default output.
- **Channel** is `0` to play the file as it is, `1` to play it on the left
  channel only, or `2` for the right. The file is mixed down to mono first, so
  one stereo output, such as a USB DAC, can drive two sets of speakers.
- **Repeat** loops the sound until the rule changes state. A sound that does not
  repeat plays to the end.

To play on both channels of one device at the same time, use a device that
mixes, such as `default` or a `dmix` device, rather than a raw `hw:` device,
which only one sound can open at a time. An error from mpv, such as a device
that cannot be opened, is shown on the action.

## Disable Rule/Condition/Action

![rule-disable](images/rule-disable.png)

### Disable Rule

A rule can be disabled. If the rule is disabled while active, then the rule
inactive actions are run so that things get cleaned up if necessary and the
actions are not left active.

### Disable Condition

If there are no conditions, or all conditions are disabled, the rule is
inactive. Otherwise, disabled conditions are simply ignored. For example, if
there is a disabled condition and a non-disabled active condition, the rule is
active.

### Disable Action

A disabled action is not run.

## Schema

The configuration of a rule with a point value condition, a schedule condition,
and an action for each direction:

```yaml
nodes:
  - rule:
      description: Tank low
      disabled: 0
      children:
        - condition:
            conditionType: pointValue
            description: Level below 10
            disabled: 0
            minActive: 5
            minInactive: 10
            nodeID: Tank level
            operator: <
            pointKey: ""
            pointType: value
            value: 10
            valueType: number
        - condition:
            conditionType: schedule
            description: Working hours
            end: "17:00"
            start: "08:00"
            weekday:
              - 0
              - 1
              - 1
              - 1
              - 1
              - 1
              - 0
        - action:
            action: notify
            description: Tell the operators
            repeatInterval: 240
        - actionInactive:
            action: setValue
            description: Clear the alarm
            nodeID: Alarm relay
            pointType: switchSet
            value: 0
            valueType: onOff
```

Conditions and actions are children of the rule, and an inactive action is a
child of type `actionInactive`, which is what lets one rule act in both
directions.

`nodeID` names the node a condition watches or an action writes to, and it is
written as that node's description rather than as an ID, so a rule can be moved
between instances. Leaving it out of a condition watches every node below the
rule's parent. See
[referring to another node](configuration.md#referring-to-another-node) for how
the name is resolved.

`conditionType` is `pointValue` or `schedule`. A point value condition qualifies
the points it is interested in with `pointType` and `pointKey`, and `valueType`
decides how it compares them: a `number` condition compares `value` using
`operator`, one of `>`, `<`, `=`, or `!=`; a `text` condition compares
`valueText` using `=`, `!=`, or `contains`; and an `onOff` condition matches a
`value` of `1` or `0` and needs no operator. `minActive` is how many minutes the
condition has to hold before it is considered met, and `minInactive` is how many
minutes its input has to be clear before it stops being met.

A schedule condition uses `start` and `end`, written as text so `08:00` keeps
its leading zero, along with `weekday` and `date`. `weekday` is seven points,
Sunday first, each `1` or `0`. `date` is a list of dates, and a schedule carries
dates or weekdays rather than both.

`action` is `notify`, `setValue`, or `playAudio`. A `notify` action takes an
optional `repeatInterval`, in minutes, which reminds while the rule stays active
and rate limits the action in both directions. A `setValue` action names what to
write with `nodeID`, `pointType`, and `pointKey`, and what to write with
`valueType` and `value` or `valueText`. A `playAudio` action names the file to
play with `filePath` (an absolute path, or a file name with no directory), the
ALSA device to play it on with `device`, the channel with `channel` (`0` all,
`1` left, `2` right), and whether it repeats with `loop`.

The rule's `active` state, its most recent notification, and any error are
points the client maintains, so an export of a running rule carries them as
well.
