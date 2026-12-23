# API

**Contents**

<!-- toc -->

The Simple IoT server currently provides both HTTP and NATS.io APIs. We've tried
to keep the two APIs a similar as possible so it is easy to switch from one to
the other. The Http API currently accepts JSON, and the NATS API uses a binary
encoding for points and nodes.

The [Python client](../../python/) and the
[JavaScript client](../../js/simpleiot-js/) wrap the NATS API.

To animate your own SVG drawings from point values, see
[Custom drawings](../user/dashboards.md#custom-drawings). Drawings use
`data-siot-*` attributes in the SVG markup, not this API.

**NOTE, the Simple IoT API is not final and will continue to be refined in the
coming months.**

## NATS

[NATS.io](https://nats.io/) allows more complex and efficient interactions
between various system components (device, cloud, and web UI). These three parts
of the system make IoT systems inherently distributed. NATS focuses on
simplicity and is written in Go which ensures the Go client is a 1st class
citizen and allows for interesting possibilities such as embedding in the NATS
server in various parts of the system. This allows us to keep our one-binary
deployment model.

The `siot` binary embeds the NATS server, so there is no need to deploy and run
a separate NATS server.

The store persists the points published on the subjects below in
[JetStream](https://docs.nats.io/nats-concepts/jetstream) streams, one per
boundary and origin. The streams and their `inst.<boundary>.<origin>.…` storage
subjects are internal and may change; clients write on `p` and `ep` subjects and
read with `nodes` requests. See the [store reference](./store.md) for the stream
layout, retention, and history.

Point data uses a compact binary encoding (see `data/point.go`), and a node
reply is a frame built from it (see `EncodeNodes` in `data/node.go`): a version
byte, an error string, a node count, then each node as id, type, parent, points,
and edge points. Strings and point data carry a two-byte length, or `0xffff` and
then a four-byte length for a field of 65,535 bytes or more. Integers are little
endian, and a frame holds at most 10,000 nodes. A message, and so any one field,
is at most 1 MB, the NATS `max_payload` SIOT runs with. Protocol buffers remain
only where a specification requires them (Sparkplug B) and for file transfer.
Each node point is sent as a single NATS message with `type` and `key` encoded
in the subject.

Because the type and key become subject tokens, they may not contain a period,
whitespace, or the NATS wildcards `*` and `>`. Listeners read the node ID and
parent ID from fixed positions in a subject, so a type or key carrying a period
would add a token and shift everything after it, delivering the point to the
wrong handler. The store checks every point on the way in and rejects any that
cannot be published, logging the offending type and key and setting an `error`
point on the node so the sender can be found. A client that generates keys from
names it does not control -- sysfs device names, mount points, network interface
names -- should pass them through `data.SubjectSafeToken` first.

To see how these subjects compare with typical NATS usage, see
[the store reference](./store.md#how-these-differ-from-typical-nats-subjects).

- Nodes
  - `nodes.<parentId>.<nodeId>.<type>.<key>`
    - Request/response -- returns an array of `data.EdgeNode` structs.
    - `parent="all"`, then all instances of the node are returned.
    - `parent is set and id="all"`, then all child nodes of the parent are
      returned.
    - `parent="root" and id="all"` to fetch the root node(s).
    - The following combinations are invalid:
      - `parent="all" && id="all"`
    - Parameters can be specified as points in payload
      - `tombstone` with value field set to 1 will include deleted points
      - `nodeType` with text field set to node type will limit returned nodes to
        this type
      - `depth` with value `n` also returns descendants `n` levels below the
        nodes requested (`1` adds their children, `2` grandchildren as well).
        The reply is flat; the `parent` field of each node says where it goes.
        `nodeType` applies to the requested nodes only.
      - `search` with the text field set, on a `nodes.<id>.all` request, finds
        nodes below `id` whose description starts with or contains the text, or
        whose ID equals it, or whose type contains it, in that order. The reply
        carries each match and its ancestors below `id`, placed by `parent`, so
        a client can show where a match sits. `limit` with value `n` caps the
        matches (20 by default, 100 at most). With `nodeType` only nodes of that
        type match, and an empty `search` then lists every node of the type
        below `id`.
  - `p.<nodeId>.<type>.<key>`
    - used to listen for or publish node point changes.
  - `ep.<nodeId>.<parentId>.<type>.<key>`
    - used to publish/subscribe node edge points. The `tombstone` point type is
      used to track if a node has been deleted or not.
  - `phr.<nodeId>` (not currently used)
    - high rate point data
  - `phrup.<upstreamId>.<nodeId>`
    - High rate point data is rebroadcast upstream. `upstreamId` is the parent
      of the node that is interested in HR data (currently the db node).
      `nodeId` is the node that is providing the HR data. In the case of a
      custom HR Dest Node (serial client), the serial client may not be a child
      of the upstream node.
  - `up.<upstreamId>.<nodeId>.<type>.<key>`
    - node points are rebroadcast at every upstream ID so that we can listen for
      point changes at any level. The sending node is also included in this. The
      store is responsible for posting to `up` subjects. Individual clients
      should not do this.
  - `up.<upstreamId>.<nodeId>.<parentId>.<type>.<key>`
    - edge points rebroadcast at every upstream node ID.
- User namespace
  - Requests from a browser signed in as a user. The NATS server limits such a
    connection to `u.<anchor>.<user>.>` for each _anchor_, a node the user sits
    directly under, so the anchor and user in the subject are already verified
    when the store sees them. The store then checks that the target is the
    anchor or below it (following live edges, mirrors included) and stamps every
    point with the user as its origin. See the
    [security reference](security.md#browser).
  - `u.<anchor>.<user>.nodes.<parentId>.<nodeId>`
    - Request/response, as `nodes.<parentId>.<nodeId>` above. `nodeId` (or
      `parentId` when `nodeId` is `all`) must be under the anchor.
  - `u.<anchor>.<user>.p.<nodeId>.<type>.<key>`
    - Node points, as `p.<nodeId>.<type>.<key>` above. `nodeId` must be under
      the anchor. The origin of each point is set to the user.
  - `u.<anchor>.<user>.ep.<nodeId>.<parentId>`
    - Edge points, as `ep.<nodeId>.<parentId>` above. `parentId` must be under
      the anchor.
  - Live points arrive on `up.<anchor>.>`, which the connection may subscribe to
    for each of its anchors, and replies on `_INBOX_<user>.>`, the reply inbox
    prefix the browser sets.
- Sync
  - `sync.streams.<nodeId>`
    - Request/response -- returns the names of the streams that hold data for
      the boundary `nodeId`, which is how a synced device learns what to pull. A
      device credential allows this request for the device's own ID only. See
      the [store reference](store.md) for the stream layout.
- Legacy APIs that are being deprecated
  - `node.<id>.file` (not currently implemented)
    - Is used to transfer files to a node in chunks, which is optimized for
      unreliable networks like cellular and is handy for transferring software
      update files.
- Auth
  - `auth.user`
    - Used to authenticate a user. Send a request with email/password points,
      and the system will respond with the User nodes if valid. There may be
      multiple user nodes if the user is instantiated in multiple places in the
      node graph. A JWT node will also be returned with a token point. This JWT
      should be used to authenticate future requests. The frontend can then
      fetch the parent node for each user node.
  - `auth.me`
    - Request with the user's JWT as the payload. The reply is the user's node
      at each place it sits in the tree (without the password hash), so the
      `parent` of each is an anchor the connection may reach. The browser calls
      this after connecting to learn what to fetch.
  - `enroll.request`
    - Request with a device ID, public key, and description. An instance with no
      credential asks the upstream for one here. The connection presents an
      enrollment token together with the key being enrolled, the request has to
      name that same key, and this subject plus its own reply inbox is all it
      may reach. See
      [devices that enroll themselves](../user/sync.md#2-devices-that-enroll-themselves).
  - `auth.deviceKey`
    - Request/response -- returns this instance's device public key as
      `{pubKey}`. The seed stays in the server process.
  - `auth.deviceSign`
    - Request with a nonce; the reply is the nonce signed with this instance's
      device key, or empty when the instance has none. The sync client uses it
      to authenticate to an upstream with the device key without holding the
      seed.
- Admin
  - `admin.error` (not implemented yet)
    - Any errors that occur are sent to this subject

## HTTP

For details on data payloads, it is simplest to just refer to the Go types which
have JSON tags. HTTP APIs currently return JSON payloads.

Most APIs that do not return specific data (update/delete) return a
[standard response](https://github.com/simpleiot/simpleiot/blob/master/data/api.go)

Every node route needs credentials: the shared token as the `Authorization`
header, or `Authorization: Bearer <jwt>` with a user's sign-in token or a
device's signed token. A user's request is refused when the node in the path, or
a parent named in the body, is outside the groups the user belongs to, and
replies to a user or device carry secret points with an empty value. See the
[security reference](security.md#http).

- Nodes
  - [data structure](https://github.com/simpleiot/simpleiot/blob/master/data/node.go)
  - `/v1/nodes`
    - POST: insert a new node
  - `/v1/nodes/:id`
    - GET: return info about a specific node. Body can optionally include the id
      of parent node to include edge point information.
    - DELETE: delete a node
  - `/v1/nodes/:id/parents`
    - POST: move node to new parent
    - PUT: mirror/duplicate node
    - body is JSON `api/nodes.go`:`NodeMove` or `NodeCopy` structs
  - `/v1/nodes/:id/points`
    - POST: post points for a node
  - `/v1/nodes/:id/cmd`
    - GET: gets a command for a node and clears it from the queue. Also clears
      the `CmdPending` flag in the Device state.
    - POST: posts a `cmd` for the node and sets the node `CmdPending` flag.
  - `/v1/nodes/:id/not`
    - POST: publish a
      [notification](https://github.com/simpleiot/simpleiot/blob/master/data/notification.go)
      point on the node, which reaches the users and messaging services in scope
      as described in the [notification documentation](./notifications.md)
  - Device access: a request with `Authorization: Bearer <jwt>` where the JWT is
    signed by an enrolled device key (`client.DeviceJWT`) may GET a node, POST
    points, or POST a notification, on the device node or below it. See the
    [security reference](security.md#http).
  - `/v1/nodes/:id/key`
    - POST: generate a token for `enrollToken` node `id`. The hash is written on
      the node and `{token}` is returned once; the token itself is never stored.
      See
      [devices that enroll themselves](../user/sync.md#2-devices-that-enroll-themselves).
- Auth
  - `/v1/auth`
    - POST: accepts `email` and `password` as form values, and returns a JWT
      Auth
      [token](https://github.com/simpleiot/simpleiot/blob/master/data/auth.go)

### HTTP Examples

You can post a point using the HTTP API without authorization using curl:

`curl -i -H "Content-Type: application/json" -H "Accept: application/json" -X POST -d '[{"type":"value", "value":100}]' http://localhost:4223/v1/nodes/e9qbhpn46zecd9qndhqebncqhg/points`

If you want HTTP authorization, set the `SIOT_AUTH_TOKEN` environment variable
before starting Simple IoT and then pass the token in the authorization header:

`curl -i -H "Authorization: f3084462-3fd3-4587-a82b-f73b859c03f9" -H "Content-Type: application/json" -H "Accept: application/json" -X POST -d '[{"type":"value", "value":100}]' http://localhost:4223/v1/nodes/e9qbhpn46zecd9qndhqebncqhg/points`
