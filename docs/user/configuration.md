# Configuration

## Environment variables

Environment variables are used to control various aspects of the application.
The following are currently defined:

- **General**
  - `SIOT_HTTP_PORT`: HTTP network port the SIOT server attaches to (default is
    one above `SIOT_NATS_PORT`, 4223)
  - `SIOT_DATA`: directory where any data is stored, including the instance's
    device key in `device.nkey`
  - `SIOT_AUTH_TOKEN`: auth token used for NATS and HTTP device API, default is
    blank (no auth)
  - `SIOT_DEVICE_AUTH`: `optional` (the default) accepts the auth token from
    anywhere; `required` accepts it only from this host, so remote devices need
    a [device credential](sync.md#device-credentials). See the
    [security reference](../ref/security.md#nats).
  - `SIOT_OUTBOUND_DENY_PRIVATE`: set to `true` to refuse connections a client
    makes to a loopback, link-local, or private address taken from a point: the
    metrics scraper's URI, a Shelly device's `ip`, an ntfy server, a Modbus TCP
    `uri`, and a gpsd address. Everything is allowed by default, since an edge
    device talks to peers on its own network; set it on an instance that other
    people configure, such as one in the cloud, so its nodes cannot be used to
    probe the network it sits on. The check runs after the name is resolved.
  - `OS_VERSION_FIELD`: the field in `/etc/os-release` used to extract the OS
    version information. Default is `VERSION`, which is common in most distros.
    The Yoe Distribution populates `VERSION_ID` with the update version, which
    is probably more appropriate for embedded systems built with Yoe. See
    [ref/version](../ref/version.md).
  - `GOMEMLIMIT`: the Go runtime's soft memory limit. When it is not set and
    SIOT runs under a cgroup memory limit, such as a systemd unit's `MemoryMax`,
    SIOT sets the Go limit to 90% of the cgroup limit, so the garbage collector
    works harder as memory nears the limit rather than the process being killed
    on reaching it. Set it to override that, or to `off` to run with no Go
    limit.
- **NATS configuration**
  - `SIOT_NATS_PORT`: Port to run NATS on (default is 4222). The HTTP and
    monitoring ports follow it, so setting this alone moves a second instance on
    the same machine off the defaults; step it by 10 (4232, 4242, ...).
  - `SIOT_NATS_MONITOR_PORT`: Port for the NATS monitoring interface (default is
    two above `SIOT_NATS_PORT`, 4224; 0 turns it off). It needs no credentials
    and lists connections and subjects, so it listens on `127.0.0.1` only.
  - `SIOT_NATS_SERVER`: the NATS server the process connects to (default is
    `nats://127.0.0.1:` followed by `SIOT_NATS_PORT`)
  - `SIOT_NATS_TLS_CERT`: points to TLS certificate file. If not set, TLS is not
    used. These settings cover the NATS, MQTT, and NATS WebSocket listeners; the
    HTTP port is served without TLS, so put a reverse proxy in front of it. The
    server's own connections over loopback, and the HTTP port's WebSocket proxy,
    accept exactly this certificate, so it does not have to be issued for
    `localhost`. The files are read again when they change, so a renewed
    certificate is served without a restart.
  - `SIOT_NATS_TLS_KEY`: points to TLS certificate key
  - `SIOT_NATS_TLS_DIR`: a directory to find the certificate and key in, as an
    alternative to the two paths above. The directory and its subdirectories are
    searched for a certificate named `*.crt` or `fullchain.pem` with its key
    beside it as `*.key` or `privkey.pem`, and the certificate issued most
    recently is used. That matches the directories Caddy and certbot write, so
    the setting can point at either tool's store for a domain, such as Caddy's
    `certificates/` directory. The search runs again when the files are checked
    for a change, so a renewal under another issuer is picked up too.
  - `SIOT_NATS_TLS_DOMAIN`: the instance's public name. When set, Simple IoT
    obtains a certificate for it from an ACME CA (Let's Encrypt by default),
    serves it on the NATS, MQTT, and NATS WebSocket listeners, keeps it under
    `SIOT_DATA/certs`, and renews it a month before it expires. The CA checks
    the name over HTTP on port 80, and the web proxy in front of the HTTP port
    passes that request through; see the
    [installation page](installation.md#cloudserver-deployments). Set this or
    the file settings above, not both.
  - `SIOT_NATS_TLS_EMAIL`: a contact address registered with the CA (optional).
  - `SIOT_NATS_TLS_CA`: the ACME directory URL. The default is Let's Encrypt
    (`https://acme-v02.api.letsencrypt.org/directory`); its staging CA
    (`https://acme-staging-v02.api.letsencrypt.org/directory`) issues
    certificates browsers do not trust and has generous limits, so use it while
    setting a host up. Switch the URL, delete `SIOT_DATA/certs`, and restart to
    move to the production CA.
  - `SIOT_NATS_TLS_TIMEOUT`: Configure the TLS upgrade timeout. NATS defaults to
    a 0.5 second timeout for TLS upgrade, but that is too short for some
    embedded systems that run on low end CPUs connected over cellular modems
    (we've see this process take as long as 4 seconds). See NATS
    [documentation](https://docs.nats.io/nats-server/configuration/securing_nats/tls#tls-timeout)
    for more information.
  - `SIOT_NATS_WS_ORIGINS`: the web UI reaches NATS through the HTTP port, which
    proxies to a WebSocket listener on `127.0.0.1` at a port the system picks.
    This setting lists the page origins, comma-separated, allowed to open that
    WebSocket, such as `https://siot.example.com`. Empty (the default) allows
    any origin. When `SIOT_AUTH_TOKEN` is set, a browser still has to present a
    user JWT to connect; with no token the listener accepts anonymous
    connections, so set both on an instance other people can reach.
  - `SIOT_NATS_MQTT_PORT`: Port to serve MQTT on (disabled by default; 1883 is
    the conventional port). See the [MQTT page](mqtt.md).
- **Provisioning**
  - `SIOT_PROVISIONING_DIR`: directory of YAML files applied at start-up and
    whenever they change. If it is not set, `<SIOT_DATA>/provisioning` is used
    when that directory exists, so an image can ship the directory and say
    nothing else.
  - `SIOT_PROVISIONING_INTERVAL`: how often to look for changes the directory
    watch and the tree subscription might have missed, written as a Go duration
    such as `60s`. The default is one minute.
- **Particle.io**
  - `SIOT_PARTICLE_API_KEY`: key used to fetch data from Particle.io devices
    running [Simple IoT firmware](https://github.com/simpleiot/firmware)

## The configuration file format

One format describes a tree of nodes, and `siot export`, `siot import`, and
provisioning all use it. The node type is the key, and each point type is a key
of its own:

```yaml
apiVersion: 1
nodes:
  - group:
      description: Sensors
      children:
        - modbus:
            description: Modbus sensors
            port: /dev/ttyS1
            baud: 9600
            debug: 0
```

How a value is written decides what it becomes:

| YAML value               | Point                                            |
| ------------------------ | ------------------------------------------------ |
| string (`hello`, `"10"`) | text                                             |
| integer (`10`)           | integer value                                    |
| float (`1.5`)            | float value                                      |
| bool (`true`)            | value 1 or 0                                     |
| null                     | a point with no value                            |
| mapping                  | one point per entry, the key becomes a point key |
| sequence                 | one point per element, keyed `"0"`, `"1"`, …     |

Quoting is what tells a text value from a numeric one, which matters when a
value looks like a number: `port: 502` is numeric and `port: "502"` is text. If
a client expects text and the file gives it a number, the client reads an empty
value, so quote anything that is really text.

A mapping under a point type is a set of keyed points, and a sequence is an
array:

```yaml
- metrics:
    metricSysCPUFreq:
      cpu0: 1400
      cpu1: 1600
    tag: [alpha, beta] # keys "0" and "1"
```

Four keys inside a node are reserved: `parent`, `children`, `edgePoints`, and
`mirror`. Every other key is a point type, `id` included -- Modbus and OneWire
nodes configure a point named `id`, and it is written like any other point. A
node's own ID never appears in a file.

Edge points, such as a user's role, are spelled the same way under their own
key:

```yaml
- user:
    firstName: Admin
    email: admin@example.com
    edgePoints:
      role: admin
```

Points that a file does not need to carry are left out of an export. The
`nodeType` edge point is one of them, since the node type is the key each node
is written under, and the system fills it in when a file is applied. The
`active` point on rules, conditions, and actions is another, since the rule
works it out where the file is applied.

### How nodes are found

A file describes what the tree should look like rather than naming the nodes it
means by ID, so applying one twice does what applying it once did. A node in a
file matches an existing node when the parent and the description agree:

- **No match:** the node is created.
- **A match of the same type:** only the points whose values differ are sent.
- **A match of a different type:** an error, since a file that says `modbus`
  where the tree holds a `group` is either a mistake or a rename.
- **More than one match:** an error, since nothing says which node was meant.

A user node has no description, so an email address identifies it, and a name if
there is no email. An entry with no description at all matches the single node
of its type, which is how a `metrics` or `serial` node is addressed.

**A description is how a file finds a node.** Renaming one in the UI detaches it
from the file that describes it, and the next time that file is applied it
creates a second node beside the renamed one. The same is true of renaming a
node in a file. Renaming deliberately is a two step change: delete the old
description in the same file that introduces the new one. Give nodes
descriptions that are meant to last.

### Where nodes attach

A top level entry with no `parent` is applied under this instance's device node.
A `parent` names a node anywhere in the tree by description, which is how a file
adds to a subtree it did not create:

```yaml
nodes:
  - group:
      description: Tank farm
  - variable:
      parent: Tank farm
      description: Tank level
```

Entries apply in the order they are written, so a `parent` naming a node the
same file creates has to come after the entry that creates it.

### Mirroring a node

A node can sit in more than one place in the tree: a user in two groups, or a
device's Modbus bus shown in a site group as well as under the device. An entry
with a `mirror` key adds an existing node under the entry's parent rather than
creating one. It names the node by description, the way `parent` does, and is
nested or given a `parent` the way any other entry is:

```yaml
nodes:
  - group:
      description: Sensors
      children:
        - modbus:
            description: Modbus sensors
            port: /dev/ttyS1
  - group:
      description: Site B
      children:
        - modbus:
            mirror: Modbus sensors
```

The node type is still the key, and it has to agree with the node being
mirrored. A mirror entry carries no points or children of its own, since those
belong to the entry that creates the node; `edgePoints` are allowed, which is
how a user mirrored into a second group gets a role there. The new edge's role
is worked out from the node, as it is in the UI, so a node with a primary
location is displayed in the second place without running a second client there.
See [Primary and mirror edges](../ref/data.md#primary-and-mirror-edges).

A mirror is resolved after the whole file has been read, so it may name a node
the file creates further down, or one that another file created. Applying the
file again finds the edge already there and does nothing, and a mirror entry in
the `delete` list removes that one edge.

### Configuring this instance

A `root` section sets points on this instance's own device node, such as its
description and tags:

```yaml
root:
  description: Pump station 4
  tag: [north, pumps]
nodes:
  - group:
      description: Sensors
```

The section holds points only. It describes whichever instance applies the file,
so it never creates or matches a node, and `parent`, `children`, and
`edgePoints` do not apply in it. Like any other entry, it sends only the points
that differ, and it leaves points it does not mention alone.

### Referring to another node

A point of type `nodeID`, `inputNode`, or `outputNode` names the node it refers
to by description, and is resolved the same way `parent` is. A dashboard
widget's `bindNode` points, one per prop, and a user's `homeDashboard` are
resolved the same way:

```yaml
nodes:
  - variable:
      description: Tank level
  - rule:
      description: Tank low
      children:
        - condition:
            description: Level below 10
            nodeID: Tank level
            operator: "<"
            value: 10
```

References resolve after the whole file has been read, so one may point at a
node the file creates further down, or at a node another file created.

### Removing nodes

Applying a file adds and updates; it never removes something for going
unmentioned. A `delete` list removes nodes, matched the way `nodes` entries are:

```yaml
delete:
  - modbus:
      parent: Tank farm
      description: Old sensors
```

Deleting what is already gone does nothing, so a file with a `delete` list is as
safe to apply repeatedly as any other.

## Configuration export

Nodes can be exported to a YAML file. This is useful to:

- Back up the current configuration
- Transfer a configuration, or part of one, from one instance to another
- Build a configuration in the UI and then ship it as a provisioning file

To look at an instance rather than reproduce it, use `siot dump` instead, which
is described below.

To export the entire tree:

`siot export > backup.yaml`

A subset of the tree can be exported by specifying the node ID:

`siot export -nodeID 37f5d5ytag9g6920tx6y9edwbr > export.yaml`

An export describes configuration and nothing else, which is what makes it
usable as a provisioning file:

- The root node is left out. It is this instance rather than configuration, so
  exporting the tree exports what is under the root. Add a `root` section by
  hand to give an instance its description and tags.
- Node IDs are left out, since a file finds its nodes by description. A `nodeID`
  point is written as the description of the node it points at.
- A node that sits in more than one place is written in full once, under its
  primary edge, and as a `mirror` entry everywhere else.
- Points that carry no value are left out, as is the origin recording which
  client last wrote each point.
- Secret points (`authToken`, `enrollToken`, `pass`, `psk`, and `sid`) are left
  out, and a comment at the top of the file says so. `siot export -secrets`
  includes them, and a file made that way should be handled like the credentials
  themselves.

Two nodes that share a parent and a description cannot be told apart by a file,
so `siot export` writes them with a suffix, as `Sensors_1` and `Sensors_2`,
skipping any suffix a sibling already uses, and a comment at the top of the file
says which descriptions were changed. Mirror entries and `nodeID` points that
refer to a renamed node use the new description, so the file is consistent with
itself. Applying it creates nodes under the new descriptions rather than
matching the originals, so give those nodes distinct descriptions in the tree
when the file is meant to describe it, which is worth doing anyway. Two nodes of
one type with no description at all still stop the export, since there is
nothing to add a suffix to.

## Instance dump

`siot dump` describes an instance as it actually is. Export answers "what would
recreate this configuration"; dump answers "why is this instance behaving the
way it is", so it reports the identifiers and structure export leaves out:

`siot dump`

- The instance root node ID, which is the identity this instance replicates
  under
- The tree with every node ID and type, including deleted nodes
- Every parent of each node, so a node that appears in more than one place says
  so
- An `anomalies` section listing any node other than the root that carries the
  virtual `root` parent, which would give the instance a second root

Two flags add detail:

- `siot dump -points` includes every point with the origin that wrote it and the
  time it was written, which is what to compare when two instances disagree
  about a value
- `siot dump -streams` lists the boundary-origin replication streams and their
  message counts, which shows at a glance which instances this one replicates
  with

`siot dump -all` turns on both, and `siot dump -nodeID <id>` limits the tree to
one subtree.

Comparing the same dump from two instances is the quickest way to tell a
replication problem from a configuration one. Instances that disagree about
their root IDs, or that are missing a stream for each other, have a replication
problem; instances that agree on structure but differ on a point's origin or
time have a configuration one.

## Configuration import

`siot import` applies a file to a running instance, reading it from `STDIN`:

`siot import < config.yaml`

Nodes are matched by description, as described above, so importing a file
creates what is missing, updates what has drifted, and does nothing when the
tree already agrees. Importing the same file twice does what importing it once
did.

`siot import -dryRun < config.yaml` prints what the file would do without
applying any of it.

If authentication or a different server is required, this can be specified
through command line arguments or the following environment variables (see
descriptions above):

- `SIOT_NATS_SERVER`
- `SIOT_AUTH_TOKEN`

`siot import --help` for more details.

Example YAML file:

```yaml
nodes:
  - group:
      description: group 1
      children:
        - variable:
            description: var 1
            value: 10
```

## Configuration provisioning

An instance can be configured from files rather than by hand. Provisioning
applies the same files `siot import` does, and applies them at start-up and
whenever they change, so a unit built from an image comes up configured with no
import step and no operator involvement.

![provisioning applies files from a directory and uploads, creates nodes, and records status](images/provisioning.svg)

There are two places files come from:

- **A directory on disk**, given by `-provisioningDir` or
  `SIOT_PROVISIONING_DIR`, defaulting to `<SIOT_DATA>/provisioning` when that
  directory exists. Files are applied in lexical order, so the familiar `10-`,
  `20-` prefixes express which file goes first.
- **Files uploaded through the UI**, which are `file` nodes under the
  `provisioning` node. This is how a unit whose filesystem you cannot reach gets
  configured. A program can upload one the same way; the
  [Python client](../../python/)'s `provision()` writes the file node and waits
  for the result.

Files on disk are applied first and uploads layer on top, so an uploaded file
can attach to a group a shipped file created. Uploads are applied oldest first,
by when the file was added rather than when its contents were last replaced, so
correcting a file does not change its place in the order.

A file node exists from the moment it is added and its contents arrive when you
upload them, so provisioning waits for the upload and leaves an empty file node
alone.

A file is applied when its contents change, and so is every file after it in the
order. A later file can then override a point an earlier one sets and keep the
override: a `90-test.yaml` that moves a bus to a
[virtual port](modbus.md#simulating-devices) stays in effect when `10-io.yaml`
is edited. A value edited in the UI is left alone until the file describing it,
or a file before it, changes. A file that fails to parse or apply records its
error and leaves the other files alone.

An instance applies only the files under the `provisioning` node directly below
its own root. A device synced from below keeps its `provisioning` node under its
device node, so the upstream instance shows that device's files but does not
apply them.

### Checking files

`siot provision -dir ./provisioning` prints what the files in a directory would
do to a running instance without applying any of it.

`siot provision -dir ./provisioning -check` only parses them, which needs no
running instance and is what a build can use to fail on a bad file.

### Seeing what happened

A `provisioning` node under the root records what was applied. Each file on disk
gets a `provisioningFile` child carrying its name, the checksum of what was
applied, and the last error if it failed. An uploaded file records the same
thing on the file node itself, so a file and its status are one node in the UI.

![provisioning status in the tree](images/provisioning.png)

Removing a file from the directory removes its status. The nodes it created stay
where they are: provisioning describes what should exist, and does not own what
it made. Use a `delete` list to remove nodes.
