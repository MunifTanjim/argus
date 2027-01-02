# Protocol

Argus has two reference clients: the Go client, which the TUI and the CLI use,
and the mobile app.

Timeouts and intervals marked **client default** are the Go client's values.
A new client can use different ones. The node or the gateway fixes all other
values.

## Overview

### Components

| Component   | What it does                                                                                           |
| ----------- | ------------------------------------------------------------------------------------------------------ |
| **node**    | Runs on each machine. Discovers agent sessions, drives tmux, and serves the API.                       |
| **gateway** | Listens on HTTP and relays traffic between clients and nodes. It can run with a node or alone.         |
| **client**  | The TUI, the mobile app, or the CLI. It talks to a node directly or to nodes through a gateway.        |

A client reaches a node in one of two ways:

```
local:    client ──unix socket──▶ node

gateway:  client ──WebSocket /client──▶ gateway ◀──WebSocket /node── node
```

On the gateway path, the node dials out to the gateway. This connection is
the node uplink. The gateway never dials a node.

The gateway does not read session data, and it does not merge results from
several nodes. The client opens one relay channel per node and
merges the results itself.

### What a client implements

A client that uses the gateway path must implement these parts:

1. Line framing over a WebSocket byte stream. See [Framing](#framing).
   A client that wants CBOR terminal frames also implements
   [CBOR frames](#cbor-frames) and the `cbor` capability.
2. JSON-RPC 2.0 requests, responses, and notifications in both directions.
3. The roster: the `node.event` stream from the gateway.
4. One relay channel per online node. See [Relay channels](#relay-channels).
5. Noise IK and sealed records, if the client supports E2EE mode. See
   [End-to-end encryption](#end-to-end-encryption).
6. Composite ids, and routing of each call to the correct node. See
   [Aggregation](#aggregation).
7. The feature methods that the client needs. See [Features](#features).
8. Trust log verification, if the client supports locked mode. See
   [Locked mode](#locked-mode).

### Versions

The protocol has no version number and no version negotiation. The `version`
field in `server.info` and `node.identify` is the Argus build version.

A client can compare it with a minimum version that the client supports.

Optional features use capability flags, not versions. See
[CBOR frames](#cbor-frames).

## Wire format

### Transports

**Unix socket.** Each node listens on a unix socket. The default path is
`argus.sock` in the runtime directory (configuration key `socket`). The CLI
and the TUI on the same machine use this socket. Only the owner of the socket
file can connect. The socket has no token authentication. It is the only
transport that serves the `lock.*` methods.

A gateway also listens on `argus-gateway.sock`, in the same directory as the
node socket. This socket serves only `server.info` (with no `nodes`),
`server.checkUpgrade`, `server.upgrade`, `server.restart`, and `server.stop`.

**WebSocket.** The gateway serves plain HTTP on `:8443` by default
(`--listen-addr`). It has two WebSocket routes and no other HTTP routes:

| Route     | Who connects | Token accepted                     |
| --------- | ------------ | ---------------------------------- |
| `/node`   | nodes        | the master token only              |
| `/client` | clients      | the master token or a client token |

The gateway does not terminate TLS. For `wss://`, put a tunnel, an SSH uplink,
or a reverse proxy in front of the gateway. See
[Multi Machine](/guide/multi-machine). The gateway does not verify the
`Origin` header, because the token controls access. The read limit is 16 MiB
per WebSocket message.

**Gateway URLs.** A gateway URL is a base URL. The client appends the route.

- `ws://host[:port][/base-path]` or `wss://...`. The Go client appends
  `/node` or `/client` after the base path. The reverse proxy must remove the
  base path, because the gateway serves the routes at the root.
- `ssh://[user@]host[:sshport][?port=N]`. The Go client runs `ssh -W` to
  `127.0.0.1:N` on the gateway host and speaks WebSocket through that tunnel.
  `port` is `8443` by default. This form takes no path.

The mobile app accepts `ws://` and `wss://` URLs without a path, and
`ssh://[user@]host[:sshport][?port=N]` URLs. The app logs in as `root` when the
URL has no user. The app does not trust an SSH host key that it has not seen
until the user accepts it.

### Framing

The byte stream of a connection mixes two kinds of frame: JSON lines and CBOR
frames.

A JSON frame is one JSON object on one line, followed by `\n`. A JSON line
never starts with a `0x00` byte. A receiver skips empty lines.

A CBOR frame is a `0x00` byte, a `uint32` length in big-endian order, and then
that many bytes of CBOR. See [CBOR frames](#cbor-frames).

The maximum size is 16 MiB for a JSON line and for the CBOR bytes of a CBOR
frame. If a frame is larger, the receiver closes the connection.

On a WebSocket, JSON lines travel in text messages. CBOR frames travel in
binary messages, one frame per message. A receiver treats all messages, text
and binary, as one byte stream. A WebSocket message does not always hold
exactly one frame. For example, a large JSON frame can arrive as one message,
and its `\n` can arrive in the next message. A client must buffer the input
and split it into frames.

If a line is not valid JSON, the receiver sends back an error response with
code `-32700`, message `"parse error"`, and no `id`. Then it continues with
the next frame. A CBOR frame with a valid length but a payload that does not
decode gets the same reply.

### Envelope

The envelope is JSON-RPC 2.0 with two extra fields, `route` and `body`:

```ts
{
  jsonrpc: "2.0"
  id?:     number        // requests and responses (unsigned integer in CBOR)
  method?: string        // requests and notifications
  route?:  RouteHeader   // relay frames only
  body?:   string        // relay frames only (base64; a byte string in CBOR)
  params?: any           // direct frames only
  result?: any           // direct frames only
  error?:  { code: number, message: string }
}
```

A frame belongs to one of these classes:

| Class        | Rule                      |
| ------------ | ------------------------- |
| request      | has `method` and `id`     |
| notification | has `method` and no `id`  |
| response     | has `id` and no `method`  |
| relay frame  | has `route`, of any shape |

A relay frame never reaches the normal dispatch path. It carries its payload
in `body`, not in `params` or `result`. See [Relay channels](#relay-channels).

Both sides of a connection can send requests and notifications.

### CBOR frames

A CBOR frame carries the same envelope as a JSON frame. The fields and their
meaning do not change: `jsonrpc`, `id`, `method`, `route`, `body`, `params`,
`result`, and `error`. The keys are strings.

- `id` is an unsigned integer.
- `body` is a CBOR byte string, not base64.
- Byte data inside `params` is a CBOR byte string. For terminals, this is
  `data`.
- Indefinite-length items are not accepted.

A sealed body uses the encoding of the frame that carries it. In a CBOR relay
frame, `body` is `seal(CBOR(params))`. The sealed value of a CBOR response is a
CBOR map with exactly one of `result` or `error`. The gateway sees the same
cleartext fields as for a JSON relay frame. `e2e.handshake` always uses JSON.

Only these methods use CBOR frames: `terminal.output`, `terminal.input`,
`file.upload`, `screen.frame`, `screen.input`, and `screen.screenshot`.
`terminal.input`, `file.upload`, `screen.input`, and `screen.screenshot` are
still requests. The
response of `terminal.input` has `result: null` or an error, and the response
of `file.upload` has `{ id }` or an error. A receiver accepts JSON and CBOR
frames for these methods at any time. All other methods use JSON.

#### The `cbor` capability

Each side declares that it can receive CBOR frames:

| Declared by | Where                                                                  |
| ----------- | ---------------------------------------------------------------------- |
| gateway     | `capabilities: { cbor: boolean }` in its `server.info` result (optional) |
| gateway     | `node.identify` params to the node, on the uplink                      |
| client      | `node.identify` params to the node, on each relay channel or unix-socket connection |
| node        | `capabilities.cbor` in its `IdentifyResult`                            |

`node.identify` takes params `{ capabilities: { cbor: boolean } }`. If the
request has no params, or the params have no `capabilities` object, the
previous declaration stays. The node ignores malformed params.

The sending rules:

- A client can send CBOR on a channel when the node reported `cbor` in its
  identify result. Through a gateway, the gateway must also have reported
  `cbor` in its `server.info`.
- A node can send CBOR on a channel or connection when the client declared
  `cbor` there. Through a gateway, the gateway must also have declared `cbor`
  on the uplink.
- A side can always send JSON. All frames before `node.identify` completes are
  JSON.
- A response uses the encoding of its request.

### Request ids

Each side picks its own request ids. Use integers. A server echoes the `id`
exactly as it received it, but Argus peers match responses only by integer id.
On relay frames, use one counter for all channels of a connection, so that
each id is unique on the connection.

### Errors

| Code     | Name             | Use                                                        |
| -------- | ---------------- | ---------------------------------------------------------- |
| `-32700` | parse error      | The line is not valid JSON.                                |
| `-32600` | invalid request  | A refused operation. Some methods also use it for bad params. |
| `-32601` | method not found | The receiver does not serve the method on this connection. |
| `-32603` | internal error   | Any other failure.                                         |
| `410`    | push target gone | `push.test` or `push.register` hit a dead push subscription. |
| `4040`   | unknown upload   | A `sessions.input` attachment id is not a pending upload.  |

Most methods return `-32603` with the error text as `message`. Bad params
and a missing field often arrive as `-32603`. The code and the text also
differ between methods. For example, `sessions.capture` returns
`-32603 unknown session: <id>`, but `sessions.kill` returns
`-32600 unknown session <id>`. A client must not depend on the code to tell
these errors apart. The `message` text is the only detail.

Three exceptions exist:

- The `orch.*` methods return code `4404` and the
  text `unknown session: <id>` when the target session does not exist on the
  node. A node uses this code to tell a missing session from a transport
  failure.
- Before the node finishes its startup discovery, a missing target returns
  code `4503` instead, because the session can still appear.
  The caller retries later.
- The peer-only methods return code `4422` for a push
  that a retry cannot fix. The sending node drops the item from its outbox.
  See [Outbox](#outbox).

### Keepalive

`ping` is a request with no params and a `null` result. The peer answers it
directly, before any dispatch rule. As a result, a `ping` always works, even
on a connection that serves no other method.

The gateway does not ping clients. A client that must detect a dead
connection must send its own pings. The client default is a ping every 15
seconds with a 5-second timeout, and a close after two failed pings in a row.
Any reply counts as a success, including an error reply. The app uses a
20-second interval and a 10-second timeout, and closes after one failure.

### Slow readers

If the gateway cannot write a frame to a client in time, it closes the whole
connection, because a partial frame corrupts the stream. A client must read
its connection continuously.

## Connecting a client

### Authentication

The client sends its token in the WebSocket handshake:

```http
Authorization: Bearer <token>
```

If the header is absent, or if it does not start with the exact text
`Bearer `, the gateway reads the `token` query parameter. Browsers need this
fallback because they cannot set headers on a WebSocket handshake.

If the token is wrong, the gateway answers `401` with the body `unauthorized`
and does not upgrade the connection.

There are two kinds of token:

- **Master token.** This is the `--token` value (`$ARGUS_TOKEN`). Nodes must
  use it on `/node`. A client that uses it on `/client` is an **admin**
  connection. If `--token` is empty, `/node` accepts any token.
- **Client token.** The gateway issues it during pairing. It is exactly 64
  lowercase hex characters. It works only on `/client` and never grants admin
  rights.

Admin connections can call `clients.*` and `pushport.setToken`. Other
connections get `-32600` with the message `unauthorized: admin token required`.

### Connection sequence

The Go client connects in this order:

1. Open the WebSocket to `<gateway>/client` with the token.
2. Receive the roster. The gateway sends one `node.event` of type `added` for
   each node in the roster, then one `node.event` for each roster change.
3. For each node with `online: true`, call `relay.open`. Skip a node without
   `identity_pubkey` if you use E2EE mode.
4. In E2EE mode, do the Noise handshake on the channel. See
   [Handshake](#handshake).
5. Call `node.identify` on the channel. In locked mode, record the `tip`.
6. Receive the session snapshot. The node sends one `session.event` of type
   `added` for each current session, then live events.
7. Send feature calls.

The session snapshot starts when the channel exists. In plaintext mode, that
is when the first frame arrives at the node. As a result, `session.event`
notifications can arrive before the response to your first request. The
snapshot has no end marker. To get a complete list at a known time, call
`sessions.list`.

On the unix socket, the node starts the same `session.event` stream as soon as
the client connects. There is no roster and no relay channel. Send requests as
direct frames.

### Roster events

`node.event` has the type `added`, `online`, `offline`, `removed`, `updated`,
or `trust-changed`:

- A new node produces `added`.
- A node that reconnects within 30 seconds of a disconnect produces `online`,
  not `added`.
- A node that disconnects produces `offline`. After 30 seconds, the gateway
  removes it and sends `removed`.
- `updated` carries the new descriptor of an online node whose
  `p2p_endpoints` changed on the same uplink. Channels to the node stay open.
  A client keeps the identity key of its open channel to the node. A client
  that does not know the type can ignore it.
- `trust-changed` tells the client to sync the trust log. Its `node` field is
  an empty descriptor.

The initial snapshot also sends `added` for offline nodes that are in the
30-second window, with `online: false`. `relay.open` fails for these nodes.

A second uplink with the same node id replaces the first. The gateway
subscribes the client before it sends the snapshot, so a client can see one
node event twice. If the event buffer of a client (64 events) is full, the
gateway drops the event for that client.

### Reconnect

The client default is to dial again after a disconnect. The wait starts at
500 ms and doubles up to 15 seconds. After a successful connection, the wait
goes back to 500 ms. The app waits from 1 second up to 30 seconds.

After a reconnect, repeat the full connection sequence. Old channel ids are
not valid on a new connection.

### Pairing a new device

A client token is 32 random bytes, written as 64 lowercase hex characters. The
pairing flow is:

1. An admin client calls `clients.pairStart`. The gateway returns a new token
   and its public URL. The token stays pending in memory for 60 seconds. `url`
   can be empty if the gateway has no public URL.
2. The admin client shows a QR code with this URI:

   ```
   argus://pair?url=<ws|wss base URL>&token=<token>
   ```

   The Go generator keeps a reverse-proxy base path in `url`. The app also
   accepts an optional `&e2e=true`, which selects E2EE mode. Nothing else on
   the wire tells a client which mode to use.
3. The admin client calls `clients.pairAwait` with the token. The call blocks
   until a device connects with the token, or until 60 seconds pass.
4. The new device connects to `/client` with the token. The gateway stores the
   token and wakes the waiting `clients.pairAwait`.

`clients.pairAwait` returns `connected: false` for an unknown token, for a
second await on the same token, and after the timeout. It does not return an
error in these cases.

The gateway identifies each stored token by its SHA-256 hash. `clients.list`
returns this id in the field `token`, not the raw token. `clients.remove`
takes that id.

## Relay channels

A relay channel connects one client to one node through the gateway. Every
request that a client sends to a node travels on a relay channel. The gateway
forwards relay frames by channel id and does not decode `body`.

### Opening a channel

The client sends a normal request to the gateway:

```json
{"jsonrpc":"2.0","id":7,"method":"relay.open","params":{"node_id":"home"}}
```

If the client connected with a client token, the gateway checks that the token
is still paired. A revoked token gets `-32600 unauthorized: token revoked`.

The gateway answers with a channel id:

```json
{"jsonrpc":"2.0","id":7,"result":{"chan_id":"c12"}}
```

Channel ids come from one counter for the whole gateway. They start again at
`c1` when the gateway restarts. The gateway does not tell the node about the
new channel. The node learns about it from the first frame that arrives.

| Error                                           | Cause                            |
| ----------------------------------------------- | -------------------------------- |
| `-32600 invalid params: ...`                    | The params do not decode.        |
| `-32600 unknown node: <id>`                     | No live uplink for this node id. |
| `-32600 too many open channels for this client` | The client already holds 64 channels. |

### Route header

```ts
RouteHeader {
  chan_id:  string    // the routing key
  node_id?: string    // set on client-to-node requests
  sub_id?:  string    // reserved; current nodes do not set it
  term_id?: string    // reserved; current nodes do not set it
  seq?:     number    // set on session notifications; see Resuming a channel
}
```

The gateway forwards a frame only if its `chan_id` exists and the sender owns
that side of the channel. It drops other relay frames without a reply.

### Frame shapes

A relay frame keeps `id` and `method` in cleartext. The payload goes in `body`
as a JSON string with standard base64 (with padding). In a CBOR frame, `body`
is a byte string and the sealed payload is CBOR.

| Frame        | Cleartext fields        | `body` holds                                      |
| ------------ | ----------------------- | ------------------------------------------------- |
| request      | `id`, `method`, `route` | `seal(params)`                                    |
| response     | `id`, `route`           | `seal({"result": ...})` or `seal({"error": ...})` |
| notification | `method`, `route`       | `seal(params)`                                    |

A request:

```json
{"jsonrpc":"2.0","id":42,"method":"sessions.list","route":{"chan_id":"c12","node_id":"home"},"body":"<base64>"}
```

The response to it:

```json
{"jsonrpc":"2.0","id":42,"route":{"chan_id":"c12"},"body":"<base64>"}
```

The error detail of a response is inside `body`. The gateway cannot read it.
If a request has no params, `seal` gets an empty input.

`seal` depends on the mode:

- **Plaintext mode.** `seal` does nothing. `body` is the base64 of the inner
  JSON.
- **E2EE mode.** `seal` encrypts with the Noise session of the channel. See
  [Sealed records](#sealed-records).

### Plaintext mode

This mode is the default. There is no handshake. The client sends requests
directly after `relay.open`. If a frame arrives for an unknown `chan_id`, the
node creates the channel and starts the `session.event` stream on it. The Go
client sends `node.identify` as its first frame.

### Order and delivery

- The node serves requests concurrently. Responses can arrive in a different
  order than the requests.
- Notifications on one channel arrive in the order that the node sent them.
- The node acts only on requests. It ignores notifications and responses from
  the client on a channel.
- If the node cannot open the `body` of a request, it drops the frame without
  a reply. The client sees only its own timeout.

The client default timeout for a call on a relay channel is 30 seconds.
`server.upgrade` is the exception: its client default is 6 minutes. Calls to
the gateway itself have no client timeout.

### Mode mismatch

The client and the node must use the same mode. There is no error for a
mismatch:

- A node in E2EE mode drops frames for an unknown `chan_id` that are not
  `e2e.handshake`. A plaintext client sees only timeouts.
- A node in plaintext mode also accepts `e2e.handshake`.

### Limits and teardown

The gateway keeps a queue of 64 frames per channel and direction. If a queue
is full, the gateway closes the channel. It never drops one frame, because a
missing frame breaks the Noise nonce order.

The gateway closes a channel in these cases:

- The client calls `relay.close` with the `chan_id`.
- The client disconnects.
- The node uplink closes.
- A frame write to either side fails.
- A queue overflows.

The gateway sends the node a `relay.closed` notification with the `chan_id`,
and the node frees the channel's state, including its transcript
subscriptions. The node also frees every channel when its uplink closes. The
gateway sends the client no teardown frame. The client drops a channel when it
gets a `node.event` of type `offline` or `removed`. It opens a new channel when
the node is `online` again.

`relay.close` returns `null`, even for a channel that the caller does not own.

### Channels opened by a node

A node can open a channel to another node through the gateway. The node
sends `relay.open` and `relay.close` on its uplink with the same params as a
client. Other nodes use these channels for the `orch.*` methods (see
[Cross-node orchestration](#cross-node-orchestration)).

- Before the first relayed frame, the gateway sends the target node a
  `channel.opened` notification that names the node that opened the channel in
  `node_id`. A node that does not declare the `p2p` capability gets the legacy
  `relay.peer_opened` notification with `{ chan_id, from_node }` instead. See
  [Direct connections](#direct-connections).
- The gateway sends `relay.closed` to both ends of a node-opened channel.
- A node holds at most 64 channels that it opened. The next `relay.open`
  fails with `-32600 too many open channels for this node`.
- A node peer receives `node.event` roster events, like a client. A node uses
  them to find the node IDs, labels, and identity keys of its peers.
- `relay.open` fails with `-32600 unknown node: <id>` if the target node has
  no live uplink.

The channel is a normal relay channel. In E2EE mode, the opener runs the Noise
handshake as the initiator.

## Direct connections

A client or a node can reach a node without the gateway on the data path.
There are two direct paths: a WebSocket over Tailscale, and an SSH session
that runs a command on the node's machine. The gateway still handles the
roster, pairing, and the first connection. A direct link serves the same
methods as a relay channel.

### The `p2p` capability

A node declares `capabilities.p2p` in its `IdentifyResult` when it speaks this
protocol. A gateway declares `capabilities.p2p` in `server.info`, and in the
`node.identify` params that it sends to a node on the uplink. A client dials
a node directly only if the gateway and the node both declared it. Every
current node declares it.

A node lists the URLs where it accepts direct connections in `p2p_endpoints`
in its `IdentifyResult`. The gateway copies the field to the roster. The gateway
can replace it, so it only tells a client where to dial. The node still
authenticates the client, and the client authenticates the node.

### TCP direct

A node listens for direct connections only if `p2p.listen` is set. It serves
one WebSocket route, `/p2p`. A node accepts direct connections only over
Tailscale, in every fleet mode:

- The node closes a connection at once if its source address is neither
  loopback nor in the Tailscale address ranges (`100.64.0.0/10` and
  `fd7a:115c:a1e0::/48`).
- The node asks the local Tailscale daemon which tailnet device owns the
  source address of each incoming connection. It refuses a connection that
  does not come from a tailnet device with `403`.
- If the daemon is unavailable, the node refuses every direct connection.
- A node that has no gateway connection refuses direct connections with
  `503`, and closes the ones that are open.

A node that cannot bind a listen address keeps running and binds it again in
the background. A node announces only the addresses that it listens on. It
works out `p2p_endpoints` before each connection to the gateway, and again
when it starts or stops listening on an address. If the set changed, it sends
`node.update` on the uplink with params `{ p2p_endpoints: [...] }`, the full
current set. An empty list clears it. The result is `null`. The node sends
`node.update` only to a gateway that declared the `p2p` capability. The
gateway applies it to the descriptor of the node on that uplink and sends a
`node.event` of type `updated`. It fails with `-32600` if the uplink is not
identified, or if a newer uplink with the same node id replaced it.

The gateway keeps at most 8 endpoints from `node.identify` or `node.update`.
It drops an endpoint that is longer than 256 bytes or is not a `ws://` or
`wss://` URL with a host, and keeps the first 8 that remain.

A node announces only the addresses that are its own Tailscale addresses or
its MagicDNS name. It drops any other address from `p2p_endpoints`. By default,
it announces `ws://<address>/p2p` for each listen address. `p2p.advertise` sets
the URLs instead. Use it when the listen address is not the tailnet address,
for example in userspace-networking mode, where the node listens on loopback.
Tailscale forwards incoming tailnet connections to the same port on loopback.
A machine in that mode cannot dial direct endpoints, because direct dials
ignore proxy settings. Its own outgoing links use the relay, or SSH if
configured.

A client dials only the endpoints whose host is a device on its tailnet. It
ignores HTTP proxy environment variables, and it refuses redirects. A client
can override the endpoints of a node in its configuration.

#### Channel ids

The dialer picks the channel id of a direct link: `p` and 16 lowercase hex
characters, for example `p0123456789abcdef`. A relay id is still `c<N>`. A
direct connection carries one channel. Its frames use the same shapes as relay
frames, with the `route` and the `body` that
[Frame shapes](#frame-shapes) describes.

#### Telling the node who opened a relay channel

A node that declares `p2p` gets `channel.opened` instead of
`relay.peer_opened`:

```json
{"jsonrpc":"2.0","method":"channel.opened","params":{"chan_id":"c12","token_hash":"<sha256 hex>","node_id":"work"}}
```

- The gateway sends it before the first frame of every relay channel, for
  channels that clients open and for channels that nodes open.
- `token_hash` is the SHA-256 hex of the token that the opener connected to
  the gateway with. It is the same value that `clients.list` returns as
  `token`.
- `node_id` is set only for a channel that another node opened. It is the same
  value as `from_node` in `relay.peer_opened`.

A node that does not declare `p2p` still gets `relay.peer_opened`. That
notification is legacy.

The gateway also sends a `token.list.changed` notification with
`{ hashes: string[] }`. The list holds the token hashes of all paired clients.
The gateway sends it when a node connects, and every time the list changes. It
never includes the hash of the master token. A node hashes its own master
token itself.

#### Admission in E2EE mode

A direct connection uses the same Noise handshake as a relay channel, with the
same prologue, `argus-e2e/v1|<node_id>|<chan_id>`. The `chan_id` is the `p...`
id. The node admits a key like this:

- **A client key** is admitted only if the client completed a relay handshake
  with this key on the current gateway connection, and the token of that relay
  channel is still valid. A token is valid if it is a paired client token, or
  the master token. In locked mode, the trust log must also authorize the key.
  A node forgets the keys bound to a token when the token stops being valid.
- **A peer node key** is admitted if it is the `identity_pubkey` of another
  node in the roster. In locked mode, the trust log must also authorize it.
- A quarantined node admits no key.

As a result, the first connection of a client to a node goes through the
relay. The client then upgrades the link.

The node closes a direct client channel when its token is revoked, when its
key is not authorized anymore, or when the gateway connection of the node
drops. It closes a direct peer channel when its key stops matching the roster
key, or when its node leaves the roster.

#### Admission in plaintext mode

A plaintext direct connection has no handshake. The client proves that it knows
a token before it sends the token:

1. The client sends `token.challenge` with `{ chan_id, nonce, tag }`.
   `nonce` is 32 random bytes in standard base64 with padding.
2. The node finds the valid token hash for which `tag` matches. It answers
   `{ mac }`.
3. The client checks `mac`. Only then does it send `token.present` with
   `{ chan_id, token }`. The node answers `null`.

Both proofs are `HMAC-SHA256` with the hex-decoded token hash as the key, and
the output in lowercase hex. The message of each is:

- `tag` signs `"client|" + nonce`.
- `mac` signs `"node|" + node_id + "|" + chan_id + "|" + nonce`.

The token hash never crosses the wire. The node checks that the token hashes
to the hash that it matched. Any other request before admission, a request out
of order, or a failed check closes the connection. After admission, the
channel starts when the first frame arrives, like a plaintext relay channel.

If the token is the master token, the node calls `node.identify` on the
opener, like the gateway does on `/node`:

- If the `id` in the result is another node in the roster, the channel is a
  peer channel.
- If the `id` is the id of this node, or a node that the roster does not list,
  the node closes the connection. A peer node that the roster does not list yet
  uses the relay and tries TCP direct again later.
- If the call fails or times out, or the `id` is empty, the node serves the
  connection as a client channel. Clients answer that `node.identify` with
  `-32601`, so an admin client gets a client channel.

The node closes the connection if the token is revoked, or if a peer node
leaves the roster.

#### Limits

| Limit                                           | Value       |
| ----------------------------------------------- | ----------- |
| connections before admission, per tailnet device | 4           |
| connections before admission, total             | 16          |
| bytes read before admission                     | 64 KiB      |
| time from connect to admission                  | 10 seconds  |
| `node.identify` call on a master-token opener   | 3 seconds   |
| admitted channels                               | 64          |
| keepalive interval, timeout, failures           | 15 s, 5 s, 2 |

A connection over a limit gets `503` with the body `busy`. The node closes a
connection that is not admitted in time. After admission, the read limit is
the normal one.

### SSH

A client can reach a node over SSH instead. The client runs a command on the
node's machine, and the command connects its input and output to the node's
unix socket. The client configures an SSH destination per node. See
[Configuration](/getting-started/configuration#direct-connections).

The link speaks the unix-socket protocol: plain JSON-RPC and CBOR frames, with
no relay channel, no `route`, and no handshake. The client then calls
`node.identify` and checks the result:

- The `id` must be the node that the client expects.
- In E2EE mode, `identity_pubkey` must equal the key in the roster.

The SSH link trusts the SSH host key of the destination, and the SSH login is
owner access to the node, the same as the unix socket. It includes the `lock.*`
methods. To revoke the access of a client, revoke its SSH keys as well as its
tokens.

The Go client runs `ssh` with strict host key checking and no prompts, with no
agent, X11 or other forwarding, and without a shared control connection, so
the host key must already be known. SSH keepalives detect a dead link within
about 30 seconds. The app does not trust a host key that it has not seen until the user
accepts it. The app logs in as `root` when the destination has no user. A destination whose
user or host starts with `-` is refused, for node destinations and for
`ssh://` gateway URLs.

A non-interactive SSH session can have a different `PATH`. If the command is
not found, set an absolute path in the configuration.

### Resuming a channel

A client that moves a node to another link keeps its open work on the node: the
transcript subscriptions, the terminals, the session event stream, and the
other notifications. The node holds this state in a session, and the client
resumes the session on the new link. This works for relay channels, direct
channels, and unix-socket connections, and for the channels between two nodes.

#### The `resume` capability

A client declares `capabilities.resume` in the `node.identify` params on each
channel or connection. A node that gets it adds `resume_token` to its
`IdentifyResult`. The token is a secret that only the authenticated channel
learns. A plaintext relay channel whose gateway did not send `channel.opened`
for it gets no `resume_token`: the node cannot tell which client it speaks
for, so no link can resume its session. A channel that does not declare
`resume` has a session that ends when the channel closes. The node keeps
notifications for a resume only from the identify that declares it, so a
resume whose `last_seq` is older is refused.

#### `channel.resume`

After it opens the new link and identifies on it, the client calls
`channel.resume` with `{ token, last_seq }`. `token` is the `resume_token` of
the link that holds the session. `last_seq` is the `seq` of the last
notification that the client delivered. The result is `{ token }`, the token for
the next resume. A token works once.

On success, the new channel holds the session. The node writes the reply, then
sends the buffered notifications that follow `last_seq`, then the live ones. The
old link gets no more notifications. It stays open for the replies to calls that
were in flight on it. The session that the new channel had before the resume
ends.

The node refuses a resume if any of these holds, and leaves the session as it
was:

- The token is unknown, expired, or already used.
- The new channel does not speak for the principal of the session, and is not
  an owner link. The principal of a client session is its Noise key in E2EE
  mode, and its token otherwise. An owner link is the unix socket or SSH.
- The session started on an owner link and the new link is not one.
- The session belongs to a peer node and the new channel is not from the same
  peer node. The owner exception does not apply.
- The node no longer holds every notification after `last_seq`.

Every failure returns `-32600` with the message `resume refused`, whatever the
reason. A client treats a refused resume as the loss of the node, the same as
when the node goes offline.

#### `channel.end`

`channel.end` takes params `null` and returns `null`. It ends the session of
the channel at once, so its terminals and subscriptions stop without the grace
period. A client sends it when it closes a node on purpose. It does nothing
on a channel whose session a resume moved to another link.

#### Sequence numbers

Every notification of a session carries a `seq`. The first is 1, and each one
is larger by one. Replies carry none.

| Link                         | Where `seq` is                                                   |
| ---------------------------- | ---------------------------------------------------------------- |
| relay or direct channel      | `seq` in the [route header](#route-header), and an 8-byte big-endian prefix of the sealed plaintext |
| unix socket or SSH           | top-level `seq` of the JSON-RPC notification                     |

The sender omits `seq` when it is 0. In E2EE mode, the receiver checks the
route header value against the prefix, so the gateway cannot change it.

A client delivers notifications in `seq` order:

- It drops a notification with a `seq` that is at most the last one that it
  delivered.
- If the next `seq` is not the last one plus one, or if a link that declared
  `resume` sends a notification with no `seq`, the client treats it as the loss
  of the session, the same as the loss of the node.

#### Input order

Input that a client sends on two links of a session can reach the node out of
order: the old link can still carry input when the new link starts. To keep
the order, a client numbers its input with `input_seq` in the params of
`terminal.input`, `sessions.input`, and `sessions.key`.

- A client numbers input only on a session that has a `resume_token`. On
  other sessions, and with nodes that do not resume, it omits `input_seq`.
- The count is per session and per target. The target of `terminal.input` is
  its `term_id`. The target of `sessions.input` and `sessions.key` is the
  node-local `session_id`; the two methods share one count. The first input of
  a target is 1, and each one is larger by one. The count goes on across
  resumes, and starts again at 1 in a new session.
- A client writes the requests of each link in `input_seq` order.
- After a refused resume the new session's count cannot order its input
  with the old session's. The client holds the new session's input until
  every input call on the old link has replied, failed, or timed out, or
  that link has closed. If one of those calls timed out, the client first
  closes the old link. It then sends the held input one call at a time, in
  the order the calls were made, each once the one before it is written.
  Input made while any is held goes after it. If the node is lost while
  input is held, the client closes the old link.
- An `input_seq` of 0, or none, starts at once, outside the order.

The node starts the input of a target in `input_seq` order. An input waits
while an input with a lower `input_seq` has not started.

- A link serves the `terminal.input` and `terminal.close` requests of each
  terminal one at a time, in the order they arrive, each after the one before
  it has replied. Requests for other terminals do not wait for them.
- A `terminal.input` also waits for the input before it to finish.
- `sessions.input` and `sessions.key` do not wait for the input before them
  to finish.

A `terminal.close` may carry `last_input_seq`: the `input_seq` of the last
`terminal.input` that the client sent for the terminal. A client sends it
only when it sent numbered input for the terminal. A close that frees a
terminal after notifications were lost omits it. The node closes the terminal
once that input has finished, or has been skipped. So a close stays behind
the input sent before it, also when an old link still carries that input. A
close without `last_input_seq` does not wait for input on other links.

A close closes the terminal that was open when the close arrived. If a new
terminal takes the `term_id` over while the close waits, the close leaves the
new terminal open. If the terminal ends while the close waits, the close
replies at once.

A missing input is skipped, by a waiting input or a waiting close, when one
of these holds:

- Every other link that held the session has closed, and every input that
  arrived on the waiting request's link before it has reached the node's
  input order: it waits, has started, or was refused.
- The request waited 5 seconds.

The node refuses input with an `input_seq` that is not above the last one it
started or skipped for the target, or that another input waiting has, with
`-32600` and the message `input_seq out of order`. An input that waits fails,
and nothing is skipped for it, if its link closes or the session ends. A
close that waits is carried out even if its link closes: the node closes the
terminal once the wait ends, and the reply is lost. If the session ends, its
terminals close with it.

#### Detach and end

A session has two states. The channel that holds it can detach it, or the node
can end it.

- **Detach.** When the link that holds a session closes for a transport reason,
  the session keeps its subscriptions and terminals. While a link holds the
  session, the node keeps its notifications from the last 60 seconds, up to
  4 MiB. From the detach on, it keeps every notification it still has and
  every new one, up to 4 MiB. A client can resume it within 60 seconds of the
  detach.
- **End.** The session ends, its state is dropped, and its token stops
  working, when:
  - the 60 seconds pass without a resume;
  - the session is detached and its buffered notifications go over 4 MiB;
  - the sessions of the node together keep more than 64 MiB of notifications,
    and of the detached sessions that keep any, this one was detached first;
  - the node closes the channel because of admission: the token is revoked, the
    key is not authorized anymore, the node is quarantined, or the peer node
    left the roster or changed its key;
  - the node loses its connection to the gateway, for every session except
    those that started on an owner link, held or detached, and those that a
    unix-socket connection holds;
  - the client sends `channel.end`.

  When an admission reason ends a session that a resume moved to another link,
  the node closes that link too, even an owner link. The token or key that the
  session started with governs it on every link.

If the sessions of the node together keep more than 64 MiB of notifications
and no detached session keeps any, no session ends. The node drops the oldest
notifications of the sessions that keep the most, until all together keep at
most 56 MiB. Each session keeps at least its newest notification. A resume
that needs a dropped notification is refused.

A resume never admits a channel. The node admits the new link first, with the
rules in [Admission in E2EE mode](#admission-in-e2ee-mode) or
[Admission in plaintext mode](#admission-in-plaintext-mode), and only then
accepts `channel.resume` on it.

### Paths and switching

- A client opens every node on the relay first. It then upgrades the link in
  the background: SSH if the node has an SSH destination, else TCP direct. If
  that fails, the node stays on the relay. The client tries again while a
  node is not on its best path, with a growing wait.
- CLI commands (for example `argus ping`) connect the same way as the TUI,
  with the same link rules. A command does not wait for an upgrade.
- A node dials a peer node over TCP direct first, with a 3 second limit. If
  that fails, it uses the relay, and tries TCP direct again after 60 seconds.
  Each failure doubles the wait, up to 10 minutes. A `node.event` of type
  `updated` or `online` for the peer node resets the wait to 60 seconds.
- A client switches a node to the new link before it closes the old one. It
  [resumes the session](#resuming-a-channel) on the new link. Calls that are in
  flight on the old link finish there, and the client closes the old link when
  they are done, with no time limit.
- During a switch, the client holds new `transcript.subscribe` and
  `terminal.open` calls until the resume reply, then sends them on the new
  link. Other calls, such as `terminal.input` and `terminal.resize`, keep going
  to the old link until then. Input after the resume reply goes on the new
  link at once; the node starts it after the input still on the old link, or
  refuses that input once it has been skipped (see
  [Input order](#input-order)).
- On a switch, transcript subscriptions and terminal attaches continue on the
  new link without the client reopening them. If the resume is refused, the
  client treats the node as lost.
- If a direct link drops, the client moves the node back to the relay at once
  and resumes the session there, if it does so within 60 seconds. The calls
  that were in flight on the dropped link fail.
- The client tries again to reach a better path after 60 seconds. Each failure
  doubles the wait, up to 10 minutes. A `node.event` of type `updated` or
  `online` for the node resets the wait to 60 seconds.
- The roster decides. When a node goes offline or is removed, or the client
  loses the gateway connection, the client closes its direct links.
- The `p2p.enabled` setting turns off all direct paths, TCP and SSH, on Go
  clients (the TUI and the CLI). The app has no such setting, and uses SSH
  whenever SSH destinations are configured for a node.

## End-to-end encryption

In E2EE mode, each relay channel is a Noise session between the client and the
node. The gateway relays the handshake and the sealed frames, but it cannot
read them. Set `e2ee.enabled: true` on nodes and clients to use this mode. See
[End-to-End Encryption](/guide/e2ee).

### Keys

| Key             | Type       | Lifetime                                                               |
| --------------- | ---------- | ---------------------------------------------------------------------- |
| node identity   | Curve25519 | stored by the node                                                     |
| client identity | Curve25519 | Go client: stored in locked mode, else one key per process. App: stored. |
| node signer     | Ed25519    | stored by the node (locked mode)                                       |

Curve25519 keys are 32 bytes.

The node reports its identity public key in `node.identify` as
`identity_pubkey` (base64). The gateway copies it to the roster (`nodes.list`,
`node.event`). The client reads the key from the roster.

The gateway can replace a roster key. If it does, the Noise handshake fails
against the real node. In locked mode, the client also requires that the trust
log authorizes the key.

### Noise parameters

| Item      | Value                                          |
| --------- | ---------------------------------------------- |
| Protocol  | `Noise_IK_25519_ChaChaPoly_BLAKE2s`            |
| Initiator | the client                                     |
| Payloads  | Both handshake messages have an empty payload. |

The prologue is:

```
argus-e2e/v1|<node_id>|<chan_id>
```

The prologue binds the session to the node id and the channel id that the
gateway assigned. For example, node `home` and channel `c12` give the
prologue `argus-e2e/v1|home|c12`. Both sides must build it from the same
values.

Both sides follow the Noise specification:

- The ChaCha20-Poly1305 nonce is 4 zero bytes, then the 64-bit message counter
  in little-endian order.
- After the handshake, the initiator encrypts with the first cipher state and
  decrypts with the second. The responder uses the reverse.
- Message 1 is 96 bytes: ephemeral key (32), encrypted static key (48), and
  the tag of the empty payload (16).
- Message 2 is 48 bytes: ephemeral key (32) and the tag of the empty
  payload (16).

### Handshake

1. The client calls `relay.open` and gets a `chan_id`.
2. The client builds Noise message 1 and sends it as a relay notification.
   `body` is the base64 of the raw Noise message. It is not sealed.

   ```json
   {"jsonrpc":"2.0","method":"e2e.handshake","route":{"chan_id":"c12"},"body":"<base64(msg1)>"}
   ```

3. The node reads the static key of the client from message 1. The node drops
   the frame and sends nothing in these cases:
   - The node is quarantined.
   - Locked mode is on and the trust log does not authorize the key. See
     [Enforcement](#enforcement).
   - A channel with this `chan_id` already exists.
4. Otherwise, the node sends message 2 in the same frame shape.
5. The node starts the `session.event` stream on the channel.
6. The client completes the handshake.

A refused client gets no error frame. It sees only its own timeout. The client
default timeout for message 2 is 10 seconds. The app uses 15 seconds.

### Sealed records

`seal` turns one message into one or more records:

```
record = uint16_be(len(ciphertext)) || ciphertext
```

- Each record holds at most 65519 bytes of plaintext.
- The AEAD associated data of each record is 5 bytes: the 0-based record index
  as `uint32_be`, then `0x01` for the last record or `0x00` for the others.
- An empty message produces one empty final record.
- A receiver rejects an empty blob and a blob with a missing last record.

The Noise cipher state supplies the nonces. Each side must seal and open
messages in wire order. There is no rekey.

Each record that opens correctly advances the receive nonce. If the first
record of a blob fails, the nonce does not change and the receiver drops the
frame. If a later record fails, the earlier records already advanced the
nonce. The channel is then out of sync and cannot recover. Close it and open a
new channel.

### Methods on a channel

The node serves every method on a channel except `lock.*`. It returns
`-32601` for `lock.*`. It acts only on sealed requests, that is, frames with
both `id` and `method`.

## Aggregation

A client that talks to several nodes must merge their data and route each call
to one node. The gateway does not do this work.

### Composite ids

A node uses local ids. A client that talks to several nodes turns them into
composite ids:

```
<node_id>:<local_id>
```

The separator is the first `:`. A node id must not contain `:`. A local id can
contain `:`. For example, node `home` and session `default:%3` give
`home:default:%3`.

Local session ids have these forms:

| Form                         | Use                                                    |
| ---------------------------- | ------------------------------------------------------ |
| `<tmux_server>:<pane_id>`    | sessions in tmux. The servers are `default` and `argus` (sessions that Argus spawned). |
| `<agent>:<agent_session_id>` | headless agents (opencode, codex)                      |

The client makes these ids composite:

- `id`, `workspace_id`, and `parent.session_id` of each session, in
  `sessions.list`, `sessions.refresh`, and `session.event`
- `id` of each project and workspace in `project.list`
- `session_id` in the results of `sessions.spawn` and `sessions.resume`
- `workspace_id` in the result of `workspace.create`
- `session_id` in `tasks.changed`
- `id` and `workspace_id` of each terminal in `terminal.list` and in the
  result of `terminal.create`

The client adds `node_id` and `node_label` to sessions, projects, terminals,
and history items. History items are not composite. A node accepts a composite
id with its own prefix in `sessions.focus`.

### Routing

The client picks the node for each call:

| Rule | Methods |
| ---- | ------- |
| All nodes; merge results | `sessions.list`, `sessions.refresh`, `sessions.historyProjects`, `project.list`, `terminal.list` |
| All nodes; success if one node succeeds | `push.register`, `push.unregister`, `push.test`, `push.setPause` |
| Node from composite `session_id` | `sessions.transcriptView`, `sessions.toolDetail`, `sessions.capture`, `sessions.input`, `file.upload`, `sessions.key`, `sessions.respond`, `sessions.kill`, `session.descendant.count`, `sessions.focus`, `session.rename`, `session.prompt.complete`, `sessions.tasks`, `sessions.workflow`, `sessions.changedFiles`, `sessions.fileDiff`, `sessions.commits`, `sessions.commitFiles`, `transcript.subscribe`, `terminal.open` with `session_id` |
| Node from composite `terminal_id` | `terminal.kill`, `terminal.rename`, `terminal.open` with `terminal_id` |
| Node from composite `workspace_id` | `workspace.changedFiles`, `workspace.diff`, `workspace.listDir`, `workspace.readFile`, `workspace.commits`, `workspace.commitFiles`, `workspace.remove`, `workspace.setTarget`, `workspace.runSetup`, `workspace.setupLog` |
| Node from composite `project_id` | `workspace.create`, `project.rename`, `project.setHidden`, `project.setPinned`, `project.forget`, `project.branches`, `project.prs`, `project.issues` |
| Node from `node_id` param | `project.add`, `sessions.spawn`, `sessions.resume`, `agents.list`, `agent.model.list`, `sessions.exportBundle`, `sessions.historySessions`, `sessions.historyTranscript`, `sessions.historyToolDetail`, `sessions.historyWorkflow`, `terminal.create`, `host.info`, `host.setWakelock`, `host.completeDir` |
| Node that owns the `sub_id` or `term_id` | `transcript.unsubscribe`, `terminal.input`, `terminal.resize`, `terminal.close` |
| Node from `node_id` param, or the gateway when `node_id` is empty | `server.checkUpgrade`, `server.upgrade`, `server.restart` |
| The gateway | `ping`, `server.info`, `nodes.list`, `relay.open`, `relay.close`, `trustlog.sync`, `push.vapidKey`, `clients.*`, `pushport.setToken` |

The app does not use this routing for `push.register` and `push.setPause`. It
sends these calls to each node on its own and retries a node that fails. See
[Push notifications](#push-notifications).

The client removes the node prefix before it sends an id to a node. The Go
client uses these error texts:

| Error | Cause |
| ----- | ----- |
| `-32600 session id is not gateway-qualified: <id>` | The id has no node prefix. The same text exists for `workspace id`, `project id`, and `terminal id`. |
| `-32600 <method> requires node_id` | `node_id` is empty and more than one node is connected. |
| `-32600 <method> requires a handle id` | `sub_id` or `term_id` is empty. |
| `-32600 <method>: unknown handle <id>` | The client did not open this `sub_id` or `term_id`. |

If `node_id` is empty and exactly one node is connected, the client uses that
node. If no node channel exists, the `push.*` fan-out goes to the gateway,
which returns `-32601`.

`sub_id` and `term_id` are local to one connection on the node. The client
must remember which node owns each handle.

### Offline nodes

When a node goes offline, the Go client sends `updated` events with
`offline: true` for the sessions of that node. After 30 seconds, or when the
node is removed, it sends `removed` events. The next real `session.event` from
the node sets `offline` back to `false`. While a node is offline, calls to it
fail in the client without a request.

## Cross-node orchestration

The agent tools (`argus session ...` and the MCP tools) call the `orch.*`
methods on the local node. A node routes a call to another node when the target
session or the `node` param names one. This section describes the node-to-node
part. A node needs `capabilities.cross_node_orch` (a protocol version, at
least `1`) to accept these calls. Version `2` adds `orch.peer.state`.

### Peer channels

A node calls another node on a channel that it opened with `relay.open` (see
[Channels opened by a node](#channels-opened-by-a-node)). The receiving node
serves `orch.*` on the channel only if both conditions hold:

- The gateway named the opener in `channel.opened` (`relay.peer_opened` for a
  node without the `p2p` capability), or the opener proved the master token on a
  [direct connection](#direct-connections).
- In E2EE mode, the key of the Noise handshake equals the `identity_pubkey` of
  that node in the roster. In locked mode, the trust log also authorizes the
  key.

In locked mode, the opening node also checks the key of the target before it
opens the channel. It refuses a target whose roster `identity_pubkey` the trust
log does not authorize, because the gateway supplies the roster.

In E2EE mode without locked mode, the roster that holds the `identity_pubkey`
comes from the gateway. The checks then protect against other clients, but not
against the gateway itself, as for client channels. Only locked mode makes the
key independent of the gateway.

In plaintext mode, the node trusts the statement of the gateway. A channel
that fails the checks is a client channel. A client channel does not serve the
peer-only methods below, and it cannot send `CallerInfo.remote`. The node logs
a warning when it serves a node-opened channel as a client channel.

A peer channel carries only calls and their responses. The node does not send
it the `session.event` stream or the connection broadcasts that a client
channel gets.

### Caller identity

```ts
CallerInfo {
  pid:     number
  env?:    { [name: string]: string }   // the local agent's identity variables
  remote?: RemoteCaller                 // a caller on another node
}

RemoteCaller {
  actor: Actor    // the caller, as its own node states it
  label: string   // the label of the caller session
}
```

- A call on a peer channel must set `remote`.
- A peer channel rejects a call that carries a local `pid` or `env` identity.
- Only the peer channel of the node that `actor.node` names can send `remote`.
- `remote.actor.key` must not be `owner` or `argus`. The node rejects these
  reserved keys.
- A non-empty `remote.session_id` must start with `<actor.node>:`.

Caller identity tells cooperating agents apart. It is not a security
boundary: a local process can set the identity variables or the MCP `_meta`
values of another session. Such a process can already reach the node socket
or read the MCP token, which give it the same access.

### Calls that cross nodes

The call methods keep their local names. Their params and results gain these
fields:

| Method | Change |
| ------ | ------ |
| `orch.session.list` | Param `all: boolean`. With `all`, the node returns the sessions of every online node. The result is `OrchListResult { sessions, unreachable? }`. `unreachable` lists the nodes whose sessions are missing: nodes that did not answer, and offline nodes that are still in the gateway roster. |
| `orch.session.spawn` | Param `node: string`, an id or a label. Empty means the local node. An ambiguous label fails. The result's `session_id` is the child's agent ID; a caller on another node records the link from it. |
| `orch.session.kill` | The result is `OrchKillResult { killed, not_killed? }`. `not_killed` lists descendants on other nodes that the node could not reach or kill. A child that was just spawned and has not started yet is listed in `killed`: its link ends and its messages fail at once, and the session is killed when it starts. |

Session ids in params and results are agent ids: `<node>:<agent>:<agent session id>`. A session without an agent session id has no agent id: `orch.session.list` omits it, and no call can target it. A message to a child that was just spawned and has not started yet is queued until it starts, and fails if the child does not start.

`argus session list --json` prints the `OrchListResult` object,
`{ sessions, unreachable? }`, not a bare array of sessions.

### Peer-only methods

A node sends these methods to another node on a peer channel. The receiver
accepts them only from a peer channel, and only about actors of the sending
node. Every method is idempotent. A retry after a lost reply does no harm. All
five return `null`.

| Method | Params | Meaning |
| ------ | ------ | ------- |
| `orch.peer.deliver` | `{ message: Message }` | Deliver a message that the sender created. The message keeps its id and timestamps. |
| `orch.peer.withdraw` | `{ message_id, ended?, answered_by?: Actor }` | Withdraw an open message that the sender created. `ended` is the body of the `interaction_ended` message that the receiver gives the recipient when it already delivered the message. `answered_by` (an actor of the receiver) means that actor answered the interaction: the receiver marks its copy answered and gives no `interaction_ended` message. |
| `orch.peer.link_ended` | `{ child_key, ended_by }` | Record how a child on the sending node ended. |
| `orch.peer.parent_ended` | `{ parent_key }` | Record that a parent on the sending node ended. The receiver shows the parent as gone and refuses replies to it. |
| `orch.peer.state` | `{ message_id, state }` | Report that the sender's copy of a message the receiver created is now `delivered`, `replied`, or `failed`. The receiver moves its message forward only, and ignores an unknown message. Needs version `2`. |

### Outbox

A node queues messages and notices, withdraws, and link and parent ends for
another node that is offline. It sends them in order when the node returns.

- The node sends items only to a node with `capabilities.cross_node_orch`.
  For other nodes, it keeps the items queued. An item whose method needs a
  higher version than the peer speaks is dropped.
- If the peer rejects an item with code `4422`, or does not know the method
  (`-32601`), the node drops the item and logs it. The peer uses `4422` for a
  push that a retry cannot fix, for example a push about an actor of another
  node.
- For any other error reply, the node keeps the item and retries it later.
  After 10 error replies, the node parks the item: it keeps it but skips it,
  so the items behind it flow, and logs it once. An offline peer or a
  timeout does not count.
- Items expire after 7 days.

## Features

### Sessions

`session.event` is a notification from the node:

```ts
{ type: "added" | "updated" | "removed", session: Session }
```

`updated` carries the full session, not a patch. If the event buffer of a
subscriber (64 events) is full, the node drops the event for that subscriber.
The node subscribes before it sends the snapshot, so one event can arrive
twice. To repair the list, call `sessions.list` or `sessions.refresh`.

A session with a tmux pane accepts pane methods: `sessions.capture`,
`sessions.key`, and `sessions.focus`. For a session without a pane, these
methods fail with `session has no terminal control`. For an unknown id, they
fail with `unknown session: <id>`.

`sessions.input` uses the channel in the `input_mode` field of the session:

- `pane`: the node types the text into the tmux pane.
- `api`: the node sends the text through the agent itself. This applies to
  opencode, codex, and Claude Code while the Argus plugin is connected. A
  working Claude Code session with a tmux pane can read text during the
  running turn, except text that starts with `/`, which runs after the turn.
- No `input_mode`: the call fails with `session has no terminal control`.

`sessions.kill` kills the tmux pane of the session. For a headless agent
(opencode, codex), it also removes the session, with or without a viewer
pane. For Claude Code without a pane, Claude Code stops its running turn and
exits. The kill also kills the live sessions below the session in the parent
links, deepest first, with `ended_by` `"ancestor"`. `session.descendant.count`
returns how many sessions that is.

`session.rename` renames a session through the agent's own rename feature
(opencode's session title, codex's thread name, Claude's rename), so the new
name shows in the agent's own UI as well as in argus. It needs no tmux pane.
The node trims the name and returns the trimmed name. These errors are
`-32600`:

- `session_id and name are required`, also for a blank name.
- `name must not contain control characters`.
- `unknown session <id>`.
- `rename unsupported for <agent> sessions`, for an agent without a rename
  feature.

The result's `applied` is true once the agent has taken the name, and the
session update follows. While a Claude Code turn is running, Claude Code takes
the name only after the turn, so `applied` is false and the session update
arrives once it has. Claude Code renames only while the Argus plugin is
connected; otherwise the call fails with
`rename needs the Argus plugin connection`. While the plugin is connected, a
rename typed in Claude Code reaches argus too.

**Answering an interaction.** When a session waits for input, its
`interaction` field describes the request. Answer it with `sessions.respond`:

- If the agent waits on the node for the decision, for example Claude Code
  with the Argus plugin, the node turns the structured fields (`behavior`, `reason`, `answers`,
  `question_action`, `set_mode`, `option_value`) into the decision.
- Otherwise, if the agent is headless, the node passes the answer to the
  agent's service (opencode, the codex app-server daemon).
- In all other cases, the node drops the answer and returns success.

For `option_value`, the node maps `deny` to a deny, `allow` to an allow, and
any other value to an allow that also sets that permission mode. The node
ignores `kind`, `option_index`, and `text`.

An interaction with a `request_id` is one of several requests the agent may
have open (codex). Echo it in the respond's `request_id`: the answer then goes
to that request, and fails if the request was already answered or withdrawn.
Without it, the answer goes to the oldest open request. The codex service also
rejects a respond that does not fit its request: one whose `kind` differs from
the request's, answers or a `question_action` for an approval, an
`option_value` the request did not offer, or an approval with no decision.

A question with `allow_notes` also accepts a free-text note in `notes`, keyed
by question text like `answers`. Agents without note support ignore it.

For a question with `cancel_interrupts`, `question_action: "cancel"` interrupts
the asking thread's turn, which also ends its other open requests, and
`question_action: "chat"` is not accepted. A question with `allow_unanswered`
accepts a respond whose `answers` omits some or all questions; the omitted ones
get empty answers.

### Transcripts

1. The client picks a `sub_id` and calls `transcript.subscribe` with the
   number of entries it already holds (`have_entries`).
2. The result is a `TranscriptDelta` that brings the client up to date.
3. The node reads the transcript every second. If it changed, the node sends
   a `transcript.delta` notification.
4. The client calls `transcript.unsubscribe` with the `sub_id` to stop.

To apply a delta, the client cuts its entry list to `from_index`, then appends
`entries`. Filter deltas by `sub_id`.

For a Claude Code session transcript, the first result also carries `queue`:
the prompts waiting in the agent's queue, oldest first. A later delta carries
`queue` only when the queue changed, and then replaces it; a delta that changes
only the queue has no `entries` and a `from_index` equal to the length of the
client list. A prompt usually leaves the queue in the same delta that adds it to
`entries`. Subagent transcripts never carry `queue`.

- The first result starts at the first entry of the turn that holds the last
  cached entry, because entries of an unfinished turn can still change. A
  `turn_end`, `system`, `compact`, or `shell` entry ends a turn. If the last
  cached entry ends a turn, the first result starts at that entry
  (`have_entries - 1`).
- The node does not verify the cached entries of the client. The cache must
  come from the same session and the same `agent_id`.
- `from_index` can be less than the length of the client list, because the
  node can change the last entries.
- A delta can look identical on the client, because the node compares fields
  that it does not send.
- A second subscribe with the same `sub_id` replaces the first. All
  subscriptions end when the connection closes.
- Set `agent_id` to follow a subagent transcript.
- If the agent moves the session to a new transcript file, for example after
  `/resume` or `/clear` in Claude Code, the node follows it. The node sends a
  delta with `from_index: 0` and every entry of the new file. This applies
  only to subscriptions without `agent_id`.

Errors: `sub_id required`, `unknown session: <id>`,
`session has no transcript: <id>`, and `unknown subagent: <id>`.

Transcript entries do not carry `toolInput` and `result`. To get these fields,
the client calls `sessions.toolDetail`.

The node emits a `turn_end` entry only for a finished turn. Entry ids are
stable as the transcript grows.

The node sends `tasks.changed` on the same subscription when the task count
in the transcript goes up. The client then calls `sessions.tasks`. The node
sends it only for subscriptions without `agent_id`, only for agents with task
support (today, Claude Code), and never at subscribe time.

### Terminals

1. The client picks a `term_id` and calls `terminal.open` with the size and
   either a `session_id` or a `terminal_id`.
2. The node sends `terminal.output` notifications.
3. The client sends keystrokes with `terminal.input`.
4. The client sends `terminal.resize` when its size changes.
5. The client calls `terminal.close` to stop.

The terminal shows only the pane of the session. The first output is a full
redraw of the screen. There is no separate snapshot.

- `data` is standard base64 in JSON frames and a byte string in CBOR frames,
  in both directions. See [CBOR frames](#cbor-frames).
- One output chunk holds at most 32 KiB. A chunk can end inside a UTF-8
  sequence. A chunk can combine several reads of the terminal output. The
  first output after a quiet period goes out at once. After that, the node
  sends output at most every 8 ms, or sooner when a chunk reaches 32 KiB.
- The terminal size also changes the size of the real tmux window of the
  agent.
- The default size is 80×24. The maximum is 1000 in each direction. The node
  ignores a resize with a size of 0 or less.
- For a session without a pane, the node first creates a viewer pane.
- A second `terminal.open` with the same `term_id` replaces the first.
- Mouse input is SGR mouse reports in `terminal.input`. The node passes button
  and wheel events only to a program that turned on mouse reporting.
- `terminal.close` does not send `terminal.exited`.

The node sends `terminal.exited` when the terminal ends:

| `reason`  | Meaning                                                                  |
| --------- | ------------------------------------------------------------------------ |
| `exited`  | The process ended, or the session left the registry. An empty `reason` means the same. |
| `evicted` | A newer `terminal.open` for the same session, from any connection. The last opener wins. |

If the client sets `client_pane` and that pane shares a tmux window with the
session, the node refuses the open.

Errors: `term_id required`, `unknown term_id: <id>`, `bad base64`, and
`terminal not available for this session`.

#### Persistent terminals

A node with `capabilities.terminal` runs persistent shells. A terminal id is
opaque.

- `terminal.create` starts the default shell in the node user's home
  directory. With a node-local `workspace_id`, it starts the shell in the
  directory of that workspace, and the terminal carries that `workspace_id`.
  If the workspace directory no longer exists, the call fails with
  `workspace directory is gone: <dir>`.
- `terminal.list` returns the terminals in creation order. `cwd` shows the
  node user's home as `~`. `name` is empty until a rename. A node without
  `capabilities.terminal` returns an empty list.
- A shell stays alive after `terminal.close` and after a node restart.
- `terminal.kill` stops the shell. An open attach then gets
  `terminal.exited` with `exited`.
- The node sends `terminal.changed` after a create, kill, or rename, and when
  an attach to a terminal starts or ends. A shell that exits with no attach
  stays in the list until the next `terminal.list`.
- A terminal has one viewer at a time, with the same eviction rule as sessions.
- Over a shell without mouse reporting, a wheel-up enters tmux copy mode,
  which scrolls the terminal history.
- For a terminal, the node refuses `client_pane` when that pane is in the
  terminal's window.

Errors: `terminals not supported on this node`, `unknown terminal: <id>`,
`name required`, `set session_id or terminal_id, not both`,
`session_id or terminal_id required`, and
`this terminal holds your client; use it directly`.

### Screens

A node with a non-empty `capabilities.screen` can stream a screen and take
touch, key, and button input. Each screen target has a `kind`, and
`capabilities.screen` lists the kinds the node serves. The only kind now is
`simulator`: a simulator device. Every request that names a target carries its
`kind` and `id`. The node refuses an empty or unknown `kind` with an error
that names the valid kinds, for example `-32600 unknown screen kind "desktop";
valid kinds: simulator`, and a valid kind it does not serve with `-32600
<kind> screens not supported on this node`. `screen.list` takes an optional
`kind`; without one it lists the targets of every kind the node serves. With
`probe_input` set, it also checks the input state of each target that is `on`
(see below).

The protocol does not depend on the device's platform or on how the node
reaches it. A node serves simulators through connectors. A connector serves
the devices of one platform, and a platform can have more than one connector,
but a node runs only one connector for each platform. `screen.list` names each
simulator's `platform` and `connector`. The connector translates its devices
into the frame and input formats below, so a client handles every target the
same way. A target `id` is opaque to clients; the node routes a simulator `id`
to the connector that lists the device. The node lists `simulator` in
`capabilities.screen` when it runs at least one connector. Today the only
connector is `serve-sim` for the `ios` platform: it runs only on an Apple
silicon Mac with Xcode tools and the serve-sim launcher installed. See
[Screens](/guide/screen).

1. The client calls `screen.list` to find a target. Call `screen.start` to
   start a target that is not `on`: it boots a simulator that is `off` and
   waits for one that is `starting`. `screen.open` does not start a target: on
   a simulator that is not `on`, it fails at once with `-32600 simulator not
   booted: <id>`.
2. The client picks a `stream_id` and calls `screen.open` with the target's
   `kind` and `id`. The result holds the screen.
3. The node sends `screen.frame` notifications, `screen.config` when the screen
   changes, and `screen.input_state` when touch and keyboard input becomes
   blocked or unblocked.
4. The client sends input with `screen.input`.
5. The client calls `screen.close` to stop. The node ends the stream with
   `screen.closed`.

`screen.start` returns the target as a `ScreenTarget`. `screen.screenshot`
returns a PNG of a target without a stream. `screen.stop` closes the streams
that the link opened on a target and releases the link's hold on its server.

#### Transport

A screen carries video, and it needs a link with no gateway in the path.

- The node serves `screen.*` on the unix socket and on a direct TCP channel (a
  channel id that starts with `p`). It refuses a relay channel, a channel that
  another node opened, and a request that arrives on no link, with `-32600
  screen requires a direct connection`. SSH direct links arrive on the unix
  socket and work.
- The gateway also closes a relay channel that carries a `screen.*` frame. The
  method is in the clear even on an encrypted channel, and one frame cannot be
  dropped without breaking the sealed stream, so the gateway drops the whole
  channel, with the reason `screen traffic is not allowed on the relay`. Do not
  send `screen.*` on a relay channel.
- `screen.open` needs CBOR on the link. The client must have declared `cbor` in
  `node.identify` for the channel or connection. Otherwise the call fails with
  `-32600 screen requires CBOR`. See [CBOR frames](#cbor-frames). The methods
  `screen.frame`, `screen.input`, and `screen.screenshot` use CBOR frames, and a
  receiver accepts JSON for them too. The other `screen.*` methods use JSON.
- A stream belongs to the link that opened it. The frames are not numbered and
  do not enter the resume buffer, so they never follow a session to another
  link. When the link closes, the node closes its streams without a
  `screen.closed`, and the client must open them again on the next link. A
  `screen.input` for such a stream on the next link fails with `unknown
  stream_id: <id>`. See [Resuming a channel](#resuming-a-channel).
- A `stream_id` is chosen by the client and is scoped to the link. A second
  `screen.open` with the same `stream_id` on the same link replaces the first
  stream, and the node sends no `screen.closed` for the replaced stream.

#### Frames and input

These formats are Argus's own. Every connector produces and reads them,
whatever its device sends.

`screen.frame` carries `data`: one frame. Byte 0 is the tag and the rest is the
payload.

| Tag | Payload                                                           |
| --- | ----------------------------------------------------------------- |
| `1` | The H.264 decoder config (AVC decoder configuration record)       |
| `2` | An H.264 keyframe, AVCC (length-prefixed NAL units)               |
| `3` | An H.264 delta frame, AVCC                                        |
| `4` | A seed: a JPEG of the current screen, to show before a keyframe   |

The first frames of a stream are the seed, the config, and a keyframe. A
client starts decoding at a keyframe.

`screen.input` carries `data`: one input message, whose byte 0 is the tag and
whose remaining bytes are a JSON object. The node accepts only these tags and
fails any other with `-32600 input refused`:

| Tag    | Input       | JSON                                                           |
| ------ | ----------- | -------------------------------------------------------------- |
| `0x03` | touch       | `{ type: "begin" \| "move" \| "end", x, y }`, `x` and `y` in 0..1 |
| `0x04` | button      | `{ button }`, for example `"home"`                             |
| `0x06` | key         | `{ type: "down" \| "up", usage }`, a USB HID keyboard usage     |
| `0x07` | orientation | `{ orientation }`, one of the `ScreenGeometry` orientations    |

The screen of `screen.open` and `screen.config` is a `ScreenGeometry`: its
`width` and `height` in pixels, and its `orientation` when known.

#### Blocked input

A connector can find that a target refuses touch and keyboard input. The node
reports this state with a human-readable reason and remedy that the connector
writes, and a client shows that text as it is. The node does not repair it.

- `screen.list` with `probe_input` sets `input_blocked` and
  `input_blocked_reason` on such a target that is `on`. A check that fails leaves
  both unset. Without `probe_input` the node makes no check and leaves both
  unset.
- `screen.open` sets them in its result in the same way.
- When the state changes, the node sends `screen.input_state` with `blocked` and,
  while blocked, the `reason`. Like `screen.config`, it is not numbered and goes
  only to the link of the stream. The state starts from the check that
  `screen.open` made, so the first `screen.input_state` is a change from the
  `input_blocked` of the result.

For the `serve-sim` connector, Xcode's Device Hub can disconnect a simulator's
legacy touch and keyboard input. serve-sim then refuses touch and keyboard
input, and the Home button does nothing either. The reason says so and names
the command that repairs it: `repair-input -d <udid>` run through the node's
serve-sim command, for example `npx -y serve-sim@0.1.51 repair-input -d <udid>`.

- The connector finds the state on a booted device when the guest notify
  flag `com.apple.coredevice.dtuhidd.active` is 1. The node reads the flag with
  `xcrun simctl spawn <udid> notifyutil -g`, for each booted device at the same
  time when `screen.list` has `probe_input`, and waits at most 5 seconds for each. A check that fails or times out
  leaves `input_blocked` unset.
- `screen.open` checks the flag in the same way.
- The node adds a numeric `ack` id to the JSON object of each touch, key, and
  button input it forwards, except the Home button. An `ack` that the client
  set is replaced. serve-sim replies on its input socket with tag `0x84` and
  `{ ack, ok, error? }`. A reply with `ok` false and an `error` means input is
  blocked, and the next reply with `ok` true means it is unblocked. The node
  reads only the newest reply to an id it sent. The Home button gets no id
  because serve-sim acks it as delivered even while input is blocked. The
  reason in `screen.input_state` is the connector's, not serve-sim's `error`.

#### Back-pressure

Each stream has a queue of 32 frames. If the client does not read fast enough
and the queue fills, the node drops the frames it holds and restarts the video
from the connector (for `serve-sim`, a new video request). The client then receives a seed, a config, and a keyframe
again, and it resumes at that keyframe. The client sends nothing to ask for
this.

#### Closing

The node sends `screen.closed` when a stream ends, unless the link is gone:

| `reason` | Meaning                                                          |
| -------- | ---------------------------------------------------------------- |
| `closed` | The client ended it with `screen.close` or `screen.stop`.              |
| `exited` | The target's screen server went away and did not come back.      |
| `error`  | The stream failed for another reason, for example a failed send. |
| `link`   | Reserved. The node does not send it.                             |

`screen.close` sends `screen.closed` with `closed` before its reply. It is not an
error to close a `stream_id` that is unknown, because the stream may have
ended.

#### Servers

A connector may run a server for each target it streams. A `screen.start` holds
the server until `screen.stop` or until the link closes, and a stream holds it
until the stream ends. The node stops the server 2 minutes after the last hold
ends, and when the node stops.

The `serve-sim` connector starts one serve-sim server for each device it streams, on `127.0.0.1`
and a free port, with `--no-preview`. It never starts it with `--detach` or
`--allow-exec`, and it forwards only the video, config, and input routes to the
server. If a serve-sim server for the device already runs, found through
`$TMPDIR/serve-sim/server-<udid>.json`, the node uses it and never stops it.
Agents on the node can share a server in this way.

Errors: `screens not supported on this node`, `<kind> screens not supported on
this node`, `missing kind; valid kinds: <kinds>`, `unknown screen kind
"<kind>"; valid kinds: <kinds>`, `unknown simulator: <id>`, `simulator not
booted: <id>`, `missing id`, `missing stream_id`, `unknown stream_id: <id>`,
`invalid params: <error>`, `input refused`, `screen requires a direct
connection`, and `screen requires CBOR`. When a simulator connector failed to
list, `unknown simulator` also names the connectors that failed, for example
`unknown simulator: <id>; failed to list: ios/serve-sim: <error>`.

### Projects and workspaces

`project.changed` is a notification with empty params. It tells the client to
call `project.list` again.

- `project.add` takes an absolute path or one starting with `~`. It adds the
  project containing the path, regardless of `auto-adopt-dirs`, and unhides a
  project that is already known. It fails with `-32600` for a missing path, a
  path that is not a directory, a bare repository, and a path inside a git
  directory. It fails with `-32603` if the node cannot save the project. It sends
  `project.changed`.
- `project.forget` forgets the project and keeps its files. It fails if the
  project has live sessions.
- `workspace.remove` fails for the main worktree and for a workspace with live
  sessions. Without `force`, it fails for uncommitted changes and for a
  teardown script failure. With `force`, it removes the workspace and returns
  a teardown failure as `warning`.
- `against: "target"` has an effect only on `workspace.changedFiles`.
- `workspace.commits` always lists commits since the merge base with the
  target branch. It returns an empty list if the workspace has no target.
- `path: ""` is the root only for `workspace.listDir`. `workspace.diff` and
  `workspace.readFile` fail with `path is required`.

### Push notifications

Nodes send push notifications to mobile devices. The gateway delivers them but
cannot read them. The device side of the flow is:

1. Call `push.vapidKey` on the gateway to get the VAPID public key. An empty
   `key` means that Web Push is not available.
2. Subscribe with a push distributor (UnifiedPush or PushPort).
3. Call `push.register` with a stable `device_id`, the endpoint, and the
   subscription keys. The client sends this call to each node on its own. It
   retries a node that fails, with backoff, and it registers a node when that
   node's channel opens later. `p256dh` and `auth` are base64url without
   padding.
4. Decrypt each push message (RFC 8291, `aes128gcm`).

The node sends a push when a session changes to `awaiting_input`. It does not
send pushes for events in the initial snapshot. It skips a device whose
`paused_until` is in the future.

The cleartext payload is:

```json
{"id":"<32 hex>","title":"...","body":"...","data":{"session_id":"...","node_id":"..."}}
```

`id` is random for each delivery. The device uses it to drop duplicates.
`session_id` is the local id. Join it with `node_id` to get the composite id.
A `push.test` payload has `data: {"test": "1"}` and no `session_id`.

If the push service reports that a subscription is gone, the node marks the
device record gone and stops sending to it. `push.test` then returns error
`410`. `push.register` with the same endpoint also returns error `410`, so the
device must get a fresh endpoint. A different endpoint replaces the record. The
node deletes a gone record 30 days after its last register.

## Locked mode

Locked mode uses a signed, append-only trust log. The log controls which
client devices can open E2EE channels to a node, and which nodes a client
trusts. The design follows Tailscale tailnet lock. See
[End-to-End Encryption](/guide/e2ee) for the user guide.

A client that supports locked mode must decode and verify the log, pick one
chain, and refuse nodes that the log does not authorize.

### Entry encoding

All integers are big-endian. A field is a `uint32` length followed by the
bytes. A zero-length field decodes as empty.

| Kind value | Kind               | Payload                                         |
| ---------- | ------------------ | ----------------------------------------------- |
| `1`        | `genesis`          | `Signers`, `Disablements`                       |
| `2`        | `add-signer`       | `Key` = signer public key                       |
| `3`        | `remove-signer`    | `Key` = signer public key                       |
| `4`        | `authorize-device` | `Key` = device public key                       |
| `5`        | `revoke-device`    | `Key` = device public key                       |
| `6`        | `disable`          | `Key` = disablement secret                      |
| `7`        | `revoke-signer`    | `Signers` = revoked keys, `Replaces`, `CoSigns` |

The signed bytes are:

```
kind(1 byte)
field(Prev)
uint32(count) field(Signers[i])...
uint32(count) field(Disablements[i])...
field(Key)
field(Signer)
[kind 7 only] uint32(count) field(Replaces[i])...
```

The wire form of an entry is:

```
signed bytes
field(Sig)
[kind 7 only] uint32(count) (field(CoSign.Signer) field(CoSign.Sig))...
```

Co-signs are sorted by signer, then by signature. A decoder rejects trailing
bytes.

| Item         | Value                                                        |
| ------------ | ------------------------------------------------------------ |
| Hash         | BLAKE2s-256 over the wire form of the entry                  |
| Signature    | Ed25519 over the signed bytes. `Signer` is a 32-byte key.    |
| Link         | `Prev` is the hash of the previous entry. It is empty for genesis. |
| Genesis hash | the hash of entry 0. It identifies the log.                  |

A `revoke-signer` entry has an empty `Signer` and an empty `Sig`. Its co-signs
are its only authentication. Each co-sign is an Ed25519 signature over the
signed bytes. A client that fills `Signer` or `Sig` computes a different hash.

A chain (in files and in chain assembly) is `uint32(count)`, then
`field(entry wire form)` for each entry. The decoder limits are 1 MiB per
field, 4096 items per list, and 65536 entries per chain.

### Chain rules

- A genesis must have an empty `Prev`, at least one signer, no duplicate
  signers, and a `Signer` from its own `Signers`.
- Every other entry must extend the current tip, and the log must not be
  disabled.
- A decoder rejects an unknown kind.
- `add-signer`, `remove-signer`, `authorize-device`, and `revoke-device`
  need a non-empty `Key` and a signature from a trusted signer.
- `authorize-device` fails if the device is already authorized.
- `remove-signer` fails if the key is not a signer or if it is the last
  signer.
- A `disable` entry is valid if the Argon2id commitment of its secret is in the
  genesis `Disablements`. It needs a valid signature, but any key can sign it.
  A disable is permanent.
- When a signer is removed or revoked, the devices it authorized are also
  removed.

A `revoke-signer` entry has these extra rules:

- `Signers` (the revoked keys) and `Replaces` must not overlap.
- The number of distinct trusted co-signers must be more than the number of
  revoked keys.
- A co-sign from a revoked signer counts only if `Replaces` is not empty.
- At least one signer must remain, including the keys in `Replaces`.
- `Prev` is the fork point: the parent of the first entry of the revoked
  signer, or a chosen fork point.

The disablement commitment is Argon2id with the salt
`argus-trustlog-disablement-v1`, time 1, memory 64 MiB, 4 threads, and a
32-byte output. A secret is 32 random bytes.

### Fork choice

When two chains have the same genesis, pick one with these rules, in order:

1. A disabled chain beats a chain that is not disabled.
2. If one chain is a prefix of the other, the longer chain wins.
3. Otherwise, compare only the first different entry of each chain. The entry
   with more weight wins. The weight of a `revoke-signer` entry is its number
   of valid co-signs from signers that were trusted at the fork. The weight of
   any other entry is `1` if its signer was trusted at the fork.
4. On a tie, a removal (`remove-signer` or `revoke-signer`) wins.
5. On a second tie, the lower entry hash wins.

### Distribution

The gateway keeps the entries in memory. It removes duplicates by hash. It
does not verify signatures, but it cannot forge or reorder entries, because
every entry is signed and linked by hash.

`trustlog.sync` is available to nodes and clients:

- The caller sends `known`, the hashes of all entries it holds. If the list is
  longer than 4096 hashes, the caller cuts it and sets `truncated`.
- The gateway returns every entry that is not in `known`, parents first.
- `want` lists hashes in `known` that the gateway does not hold. A node answers
  with `trustlog.push`. A client ignores `want`.
- `disjoint` is true if `known` is not empty, not truncated, and shares no
  hash with the gateway.

To build chains from the result, merge the new entries with the entries that
you hold. Find each entry that no other entry names as `Prev`. Walk back from
each of these entries to the genesis, and drop incomplete branches. Then apply
[fork choice](#fork-choice) to each complete chain.

The client default is to sync on connect, every 5 minutes, and after each
`node.event` of type `trust-changed`. The app syncs every 30 seconds.

### Enforcement

A node verifies the client key at the end of each Noise handshake. It refuses
the channel in these cases:

- The node is quarantined and not locally disabled.
- Locked mode is on, the node is not locally disabled, the log is not
  disabled, and the log does not authorize the client key.

An empty log authorizes no device. When the log changes, the node closes
channels whose client is no longer authorized.

The client does the same check in the other direction. It opens a channel only
to nodes whose identity key the log authorizes, unless the log is disabled.
When the log changes, it closes channels to nodes that are no longer
authorized.

A node that runs `lock.localDisable` accepts channels from any device. It
reports `lock_disabled: true` in `node.identify`, and the gateway copies the
flag to the roster. The Go client opens a channel to such a node even when the
log does not authorize its own device.

The `signer_pubkey` and `lock_disabled` fields in the roster come from the
gateway. Use them as hints only. For a trust decision, read the values from
`node.identify` on an authenticated channel.

### Equivocation

A gateway can show different chains to different parties. The client detects
this with the node tips:

1. After each trust sync, call `node.identify` on each channel and record
   `tip`.
2. Look up each tip in the set of all entry hashes of the chosen chain.
3. If the same tip value is missing for two checks in a row, report
   equivocation. A changed tip starts the count again.

The client skips nodes that were connected and are now offline. The Go client
keeps the flag until it exits. It reports the flag but does not close
channels.

### Pinning and quarantine

A node and a client can pin the genesis hash. See
[Pin Devices](/guide/e2ee#pin-devices). A node that runs `lock.init` pins its
new genesis.

If a node without a log sees a valid chain on the gateway, or if its disabled
chain is superseded by another root, it becomes quarantined. A quarantined
node refuses all channels until an operator pins a genesis with `lock.pin` or
runs `lock.localDisable`. The Go client applies the same rules to itself.

The app does not use a pin configuration and has no quarantine. It pins the
first valid chain that it receives, and it enforces locked mode after it has
a log.

Keys in text form use a prefix and 64 hex characters: `sigpub:`, `devpub:`,
`gen:`, `dis:`, and `tip:`.

## Method reference

In the tables, **Served by** shows which component handles the method. The
type notation uses `?` for a field that can be absent. Byte arrays (`bytes`)
are standard base64 strings in JSON and byte strings in CBOR.

### Connection and nodes

| Method                | Kind               | Served by        | Params                  | Result                                |
| --------------------- | ------------------ | ---------------- | ----------------------- | ------------------------------------- |
| `ping`                | request            | all              | none                    | `null`                                |
| `node.identify`       | request            | node             | `{ capabilities?: { cbor: boolean, p2p?: boolean, resume?: boolean } }` | `IdentifyResult` |
| `server.info`         | request            | gateway, node    | none                    | `ServerInfo`                          |
| `server.checkUpgrade` | request            | gateway, node    | `{ node_id?: string }`  | `{ current: string, latest: string }` |
| `server.upgrade`      | request            | gateway, node    | `{ node_id?: string }`  | `{ from: string, to: string }`        |
| `server.restart`      | request            | gateway, node    | `{ node_id?: string }`  | `null`                                |
| `server.stop`         | request            | gateway, node    | none                    | `null`                                |
| `nodes.list`          | request            | gateway          | none                    | `{ nodes: NodeDescriptor[] }`         |
| `node.event`          | notification       | gateway → client or node | `NodeEvent`             | —                                     |
| `channel.resume`      | request            | client or node → node | `{ token: string, last_seq: number }` | `{ token: string }` |
| `channel.end`         | request            | client or node → node | `null`                  | `null`                                |
| `relay.open`          | request            | gateway (client or node) | `{ node_id: string }` | `{ chan_id: string }`                 |
| `relay.close`         | request            | gateway (client or node) | `{ chan_id: string }` | `null`                                |
| `relay.closed`        | notification       | gateway → node   | `{ chan_id: string }`   | —                                     |
| `relay.peer_opened`   | notification       | gateway → node   | `{ chan_id: string, from_node: string }` | — (legacy: nodes without `p2p`) |
| `channel.opened`      | notification       | gateway → node   | `{ chan_id: string, token_hash: string, node_id?: string }` | —              |
| `token.list.changed`  | notification       | gateway → node   | `{ hashes: string[] }`  | —                                     |
| `token.challenge`     | request            | client or node → node (direct) | `{ chan_id: string, nonce: string, tag: string }` | `{ mac: string }` |
| `token.present`       | request            | client or node → node (direct) | `{ chan_id: string, token: string }` | `null`          |
| `e2e.handshake`       | relay notification | client ↔ node    | Noise message in `body` | —                                     |

```ts
IdentifyResult {
  id:               string   // stable node id; composite-id prefix
  label:            string
  version:          string
  capabilities:     Capabilities
  identity_pubkey?: string   // base64 Curve25519
  p2p_endpoints?:   string[] // URLs for direct connections
  signer_pubkey?:   string   // base64 Ed25519 (locked mode)
  tip?:             bytes    // trust-log tip (locked mode)
  lock_disabled?:   boolean  // the node accepts any device
  resume_token?:    string   // set if the caller declared resume; see Resuming a channel
}

Capabilities {
  spawn_session:   boolean   // the node can spawn sessions (tmux present)
  terminal:        boolean   // the node can run persistent terminals
  host_wakelock:   boolean   // the node serves host.setWakelock
  cbor:            boolean   // the side accepts CBOR frames
  cross_node_orch: number    // the node-to-node orch protocol version; 0 means none (see Cross-node orchestration)
  p2p:             boolean   // the node speaks the direct-connection protocol (see Direct connections)
  screen?:         string[]  // the screen kinds the node serves, for example ["simulator"]; absent for none (see Screens)
}

ServerInfo {
  version:            string
  started_at?:        string   // RFC3339; server.restart changes it
  nodes:              { id, label, version, capabilities }[]
  pushPortConfigured: boolean
  capabilities?:      { cbor: boolean, p2p?: boolean }   // the gateway's own
}

NodeDescriptor {
  id, label, version: string
  capabilities:     Capabilities
  identity_pubkey?: string
  p2p_endpoints?:   string[] // from the node via the gateway; a hint for where to dial
  signer_pubkey?:   string   // from the gateway; discovery only
  lock_disabled?:   boolean  // from the gateway; a hint only
  online:           boolean
}

NodeEvent {
  type: "added" | "online" | "offline" | "removed" | "trust-changed"
  node: NodeDescriptor       // empty for trust-changed
}
```

A gateway relays capability keys that it does not know unchanged, so a client
can read the capabilities of a node that is newer than the gateway.

On a node's unix socket, `server.info` returns one entry in `nodes`, with an
empty `id`.

`server.upgrade` downloads the latest release, checks its SHA-256 against the
`.sha256` release asset, and replaces the binary. It does not restart. If the
binary on disk already matches the checksum, it skips the download. If `to`
equals `from`, the target already runs the latest version. `server.restart`
replies first, then shuts down and executes the binary on disk with the same
arguments and the same PID. The shutdown can close the connection before the
reply arrives, so only an error reply means that the restart failed. The new
process reports a new `started_at`. A target that does not support these
methods replies `-32601`.

`server.stop` replies first, then shuts the server down. A node accepts it
only on its unix socket, and a gateway accepts it only on
`argus-gateway.sock`. Relay channels and the gateway WebSocket routes reply
`-32601`.

`server.upgrade` and `server.restart` fail with
`an upgrade or restart is already in progress` while another one runs.
`server.upgrade` fails with `upgrade can only be run with the argus binary`
if the target runs from a binary with a different name.

### Host

Both methods are served by the node.

| Method             | Params                       | Result         |
| ------------------ | ---------------------------- | -------------- |
| `host.info`        | `{ node_id? }`               | `HostInfo`     |
| `host.setWakelock` | `{ node_id?, until? }`       | `HostWakelock` |

```ts
HostInfo {
  os?:            string   // for example "macOS 26.0.1 (arm64)"
  uptime_seconds: number
  battery?:       { percent: number, state: "charging" | "discharging" | "full" | "not_charging" | "unknown" }
  wakelock:       HostWakelock
}

HostWakelock { until?: string }   // RFC 3339
```

A wakelock keeps the machine of the node awake until `until`. An empty
`until` turns the wakelock off. `9999-12-31T23:59:59Z` keeps it on until a
client turns it off. The wakelock stays on after a node restart. `battery` is
absent if the machine has no battery.

`host.setWakelock` fails with `-32600` for an invalid `until`, for an `until`
in the past, and on a node without wakelock support. Use
`capabilities.host_wakelock` to check support before the call. Other failures
are `-32603`.

### Sessions

All methods in this table are served by the node. The node serves them on the
unix socket and on relay channels.

| Method                     | Kind         | Params                           | Result                          |
| ------------------------- -| ------------ | -------------------------------- | ------------------------------- |
| `sessions.list`            | request      | none                             | `Session[]`                     |
| `sessions.refresh`         | request      | none                             | `Session[]` (after a rescan)    |
| `session.event`            | notification | `{ type, session: Session }`     | —                               |
| `sessions.capture`         | request      | `SessionRef`                     | `{ screen: string }`            |
| `sessions.input`           | request      | `InputParams`                    | `null`, or `InputResult` for an image send |
| `file.upload`              | request      | `FileUploadParams`               | `{ id }`                        |
| `sessions.key`             | request      | `{ session_id, keys: string[], input_seq? }` | `null`              |
| `sessions.respond`         | request      | `RespondParams`                  | `null`                          |
| `sessions.spawn`           | request      | `SpawnParams`                    | `{ session_id, pane_id }`       |
| `sessions.resume`          | request      | `ResumeParams`                   | `{ session_id }`                |
| `sessions.kill`            | request      | `SessionRef`                     | `SessionKillResult`             |
| `session.descendant.count` | request      | `SessionRef`                     | `{ count }`                     |
| `sessions.focus`           | request      | `SessionRef`                     | `null`                          |
| `session.rename`           | request      | `{ session_id, name }`           | `{ name, applied }`             |
| `agents.list`              | request      | `{ node_id? }`                   | `{ agents: AgentInfo[] }`       |
| `agent.model.list`         | request      | `{ node_id?, agent }`            | `{ models: ModelInfo[] }`       |
| `session.prompt.complete`  | request      | `{ session_id, trigger }`        | `{ items: PromptCompletion[] }` |
| `host.completeDir`         | request      | `{ node_id?, path }`             | `{ home, paths: string[] }`     |
| `sessions.tasks`           | request      | `SessionRef`                     | `{ tasks: Task[] }`             |
| `tasks.changed`            | notification | `{ sub_id, session_id }`         | —                               |
| `sessions.exportBundle`    | request      | `ExportBundleParams`             | `{ filename, data: bytes }`     |

```ts
SessionKillResult {
  not_killed?: string[]   // descendants on other nodes that the node could not reach or kill
}
```

`sessions.kill` fails with `-32600 unknown session <id>` for an unknown
session. The session and its local descendants are dead when the call returns,
even if `not_killed` is not empty.

For a headless agent (opencode, codex), `pane_id` in the `sessions.spawn` result is
an empty string. For `sessions.spawn`, a `cwd` of `~` or one that starts with
`~/` is resolved against the node user's home directory. `sessions.spawn` and
`sessions.resume` reject (`-32600`) a `cwd` that is relative, does not exist,
is not a directory, or cannot be entered on the node. `sessions.resume` also
rejects an empty `cwd` with
`cannot resume: session working directory is unknown`.

`terminal.open` with the `session_id` of a session without a pane first
creates a viewer pane. It applies the same `cwd` checks to the directory of
the session, and fails with
`cannot open terminal: session working directory is unknown` if the directory
is unknown.

`agent.model.list` lists the models `agent` can be spawned on, in the agent's
order. An agent without a model choice returns no models. An unknown `agent` or a
failed listing is rejected (`-32600`). A `ModelInfo.id` is opaque: a client shows
`name` and passes `id` back unchanged as `model` in `sessions.spawn`.
`sessions.spawn` rejects (`-32600`) a `model` given with a `command`, or for an
agent without a model choice.

`session.prompt.complete` lists the commands and skills the session's agent
accepts after `trigger` (`/`, `$`, or `@`), as `{ name, description }`. `name` has
no trigger character. An agent without a list for the trigger returns no items.
An unknown session or a failed listing is rejected (`-32600`).

`host.completeDir` returns the node user's home directory as `home`. `paths` holds
the subdirectories of `path`'s parent whose names start with `path`'s last
segment, sorted, at most 200. Each is `path`'s parent as given, then the name and
a `/`. Names that start with `.` are included only when the last segment also
starts with `.`. A leading `~` in `path` names the home directory, and an empty
`path` lists the home directory. A relative or unreadable `path` gives no paths.

```ts
SessionRef { session_id: string }

InputParams {
  session_id: string
  text:       string
  submit:     boolean   // send Enter after the text
  prepare:    boolean   // leave copy mode and vim normal mode first
  attachments?: string[] // ids from file.upload, see below
  input_seq?:   number   // see Input order
}

InputResult { warning?: string }

FileUploadParams {
  session_id: string    // composite
  data:       bytes     // base64 in JSON, a byte string in CBOR
}
```

For an `api` session, the node ignores `submit` and `prepare` and always
submits the text. The call fails with `session has no terminal control` if
`text` is empty. A session's `can_prompt` says whether it takes the text now.
For opencode and Codex, the call fails with `session is busy` if the session
is not idle. Claude Code takes the text while it works and queues it: it can
read the text during the running turn when the session has a tmux pane, or
after the turn otherwise. A slash command always runs after the turn. Every
agent fails the call with `session is busy` while a permission, question, or
plan is pending.
For Claude Code, text that starts with `/` runs as a slash command. Claude Code
takes no prompt that starts with `/`, so other such text fails.

Codex and opencode run a prompt that is only `/compact` as a compaction.
opencode runs `/name args` as its command `name` when `name` is in its command
list. Codex attaches a skill input item for each `$skill` word, and opencode a
skill part for each `@skill` word, that names a listed skill.

**Image attachments.** A session with `can_attach_image` takes images with a
prompt. This is Claude Code in a tmux pane or a Rex block, with a connected
Argus plugin. The
client uploads each image with `file.upload`, which returns an `id`, then calls
`sessions.input` with the ids in `attachments`. `file.upload` is routed by its
composite `session_id`, like `sessions.input`. It accepts PNG, JPEG, GIF, and
WebP images of at most 8 MiB. The node checks the content of the data. An
upload that is empty, too large, or of another type fails. An upload for a
session that can't take images fails with `session can't take images`.

In `text`, `[Image #k]` marks where the k-th attachment goes, for k from 1 to
the number of attachments. A marker may appear more than once. Every
attachment needs a marker, or the call fails. Other `[Image #N]` text is
passed through as plain text. The node discards the uploads once it has tried
the send, whether the send succeeded or failed, so the client uploads again to
retry. A send refused before that, for an unknown upload id, a session that
can't take images, or a session that can't be reached, leaves them. An upload
also expires after a while. The node deletes expired uploads as it runs, and
the files of an earlier run when it starts.

A send with `attachments` needs `submit: true`, also for an `api` session.
The node always submits the prompt, so with `submit: false` the call fails with
code `-32600` before any upload is used. `prepare` is ignored: the node leaves
vim normal mode itself.

A send with `attachments` returns `InputResult`. Its `warning` is set when
Claude Code confirmed fewer images than were sent. The call fails if the
session can't take images, if an id is not a pending upload (error `4040`), if
a permission, question, or plan is pending, or if Claude Code's own draft
already holds images. In the last case Claude Code keeps its draft.

```ts
RespondParams {
  session_id:       string
  behavior?:        "allow" | "deny"
  reason?:          string            // deny message
  answers?:         { [question: string]: string | string[] }
  question_action?: "" | "chat" | "cancel"
  notes?:           { [question: string]: string }  // one note per question; only for allow_notes questions
  set_mode?:        "acceptEdits" | "default" | "auto"
  option_value?:    string            // echo of DecisionOption.value
  request_id?:      string            // echo of Interaction.request_id
  kind?:            string            // interaction kind; ignored by the node, checked by the codex service
  option_index?:    number            // ignored by the node
  text?:            string            // ignored by the node
}

SpawnParams {
  node_id?: string   // routing only
  name?:    string   // tmux session name
  cwd?:     string
  agent?:   string   // default agent if empty
  command?: string   // overrides agent
  prompt?:  string
  model?:   string   // agent's default if empty
}

ResumeParams {
  node_id?:         string
  agent:            string
  agent_session_id: string
  cwd:              string
}

AgentInfo { id, name, color: string, spawnable: boolean }

ModelInfo { id, name: string }

PromptCompletion { name, description: string }

Task {
  id, subject:  string
  description?: string
  active_form?: string
  status:       "pending" | "in_progress" | "completed"
  blocks?:      string[]
  blocked_by?:  string[]
}

ExportBundleParams {
  node_id?:        string
  agent:           string
  transcript_path: string
  metadata:        BundleMetadata   // written into the bundle manifest
}
```

### Messages

Agent sessions send messages to each other through the agent tools. The owner
reads these messages and sends messages of their own. All methods in this table
are served by the node, on the unix socket and on relay channels.

| Method            | Kind         | Params            | Result                                   |
| ----------------- | ------------ | ----------------- | ---------------------------------------- |
| `message.list`    | request      | none              | `{ messages: Message[], links: Link[] }` |
| `message.send`    | request      | `OwnerSendParams` | `{ message_id }`                         |
| `message.changed` | notification | none              | —                                        |

```ts
OwnerSendParams {
  session_id?: string   // agent id of the recipient; required without reply_to
  text:        string
  reply_to?:   string   // id of a message to the owner
}

Message {
  id:           string            // node id, ":m-", and 16 hex characters, e.g. "home:m-7f3a09c1b2d4e6f8"
  kind:         "text" | "task" | "reply" | "interaction" | "turn_ended" | "interaction_ended"
  from, to:     Actor
  from_label?:  string            // label of a session sender, recorded at creation
  body:         string
  reply_to?:    string
  depth?:       number            // position in the reply chain: 1 for a message that is not a reply
  child?:       Actor             // interaction, turn_ended, interaction_ended: the child the message is about
  interaction?: Interaction       // interaction messages
  state:        "queued" | "delivered" | "replied" | "withdrawn" | "failed"
  answered_by?: Actor             // interaction messages: the actor that answered
  created_at, updated_at: string  // RFC 3339
}

Link {
  child, parent:      Actor
  task_id?:           string
  ended_by?:          "owner" | "parent" | "self" | "ancestor"
  parent_ended?:      boolean   // a parent on another node ended
}

Actor {
  node: string
  key:  string   // "<agent>:<agent_session_id>", "owner", or "argus"
}
```

`message.list` returns the 500 newest messages. The node sends
`message.changed` after any change to the messages or links. A client then
calls `message.list` again.

The node of the sender owns every message: a send, a reply, or a notice. A
message to an actor on another node is stored on the sender's node and
delivered to the recipient's node through the outbox. The recipient's node
keeps a copy and reports `delivered`, `replied`, and `failed` back with
`orch.peer.state`.

A message id is local to the node that created it. A bare id from an older
node (`m-7f3a09c1`) resolves on the local node only. A reply to a message from
another node uses the full id, and the node sends the reply to the node that
created the message.

`message.send` fails if the recipient is not running, or if the sender of
`reply_to` is not running. A queued message fails when its recipient ends.

A reply chain holds at most 4 messages. A message that is not a reply has
depth 1, and a reply has the depth of its original plus one.
`orch.message.reply`, the agent tool `reply_to_message`, and `message.send`
with `reply_to` all fail on a message of depth 4. To continue, the sender sends
a new message. This rule stops two agents from replying to each other without
end. A node that does not know depth sends none. The receiving node gives such
a reply the depth of its original plus one, if it has the original, and gives
every other such message depth 1.

The prompt hints follow the depth. A text message gets the reply hint. A reply
at depth 2 or 3 gets the reply hint and a line that says to reply only when an
answer is necessary. A reply at depth 4 gets no reply hint.

Delivery is at least once. The node types a message into the prompt, then
marks it `delivered`. If the node fails between the two steps, it types the
message again later.

A parent answers only the questions of its children, with
`orch.interaction.respond`: `answers`, or `behavior: "deny"` to decline. A
permission prompt or a plan always goes to the user: the child's own session
asks the user, and the parent's `interaction` message says so.

### Transcripts and history

| Method                       | Kind         | Params                                                      | Result                |
| ---------------------------- | ------------ | ----------------------------------------------------------- | --------------------- |
| `sessions.transcriptView`    | request      | `SessionRef`                                                | `{ entries: Entry[] }` |
| `sessions.toolDetail`        | request      | `{ session_id, agent_id?, tool_id }`                        | `ToolDetail`          |
| `transcript.subscribe`       | request      | `TranscriptSubscribeParams`                                 | `TranscriptDelta`     |
| `transcript.unsubscribe`     | request      | `{ sub_id }`                                                | `null`                |
| `transcript.delta`           | notification | `TranscriptDelta`                                           | —                     |
| `sessions.historyProjects`   | request      | none                                                        | `HistoryProject[]`    |
| `sessions.historySessions`   | request      | `HistorySessionsParams`                                     | `HistorySessionPage`  |
| `sessions.historyTranscript` | request      | `{ node_id?, agent?, transcript_path, agent_id? }`          | `{ entries: Entry[] }` |
| `sessions.historyToolDetail` | request      | `{ node_id?, agent?, transcript_path, agent_id?, tool_id }` | `ToolDetail`          |
| `sessions.workflow`          | request      | `{ session_id, agent_id?, run_id }`                         | `WorkflowView`        |
| `sessions.historyWorkflow`   | request      | `{ node_id?, agent, transcript_path, agent_id?, run_id }`   | `WorkflowView`        |

`agent_id` selects a subagent trace. History methods use the transcript path on
the node, because past sessions have no live session id.

`sessions.workflow` and `sessions.historyWorkflow` return one Workflow run:
its status and its agents grouped by phase. `agent_id` names the trace that
launched the run; omit it for a run the main session launched. A run that is
still marked running but was launched before the session's agent process
started is returned as `stopped`. A run with no recorded progress yet has no
phases. An unknown `run_id` is an error.

`Session.workflows` lists the running runs that the main session launched from
its current transcript file. It does not list runs that a subagent launched.
Each entry carries only agent counts. To show agent
states, clients refetch `sessions.workflow` while the run is running.

```ts
TranscriptSubscribeParams {
  sub_id:      string
  session_id:  string
  agent_id?:   string
  have_entries: number
}

TranscriptDelta { sub_id: string, from_index: number, entries: Entry[], queue?: QueuedPrompt[] }
QueuedPrompt    { text: string }

ToolDetail { toolInput?: string, result?: string, resultIsError?: boolean }

WorkflowView {
  runId?:      string
  name?:       string
  status:      string   // running | completed | failed | stopped, or as reported
  remote?:     boolean
  launchedAt?: string   // RFC 3339
  phases:      { title?: string, agents: WorkflowAgent[] }[]
}
WorkflowAgent { id: string, label?: string, state: string, hasTrace?: boolean }

HistorySessionsParams {
  node_id?:    string
  project_dir: string
  limit?:      number   // 0 or less returns all from offset
  offset?:     number
}
```

### Terminals

| Method             | Kind         | Params                                                              | Result                      |
| ------------------ | ------------ | ------------------------------------------------------------------- | --------------------------- |
| `terminal.open`    | request      | `{ term_id, session_id?, terminal_id?, cols, rows, client_pane? }` | `null`                      |
| `terminal.input`   | request      | `{ term_id, data, input_seq? }`                                     | `null`                      |
| `terminal.resize`  | request      | `{ term_id, cols, rows }`                                           | `null`                      |
| `terminal.close`   | request      | `{ term_id, last_input_seq? }`                                      | `null`                      |
| `terminal.output`  | notification | `{ term_id, data }`                                                 | —                           |
| `terminal.exited`  | notification | `{ term_id, reason? }`                                              | —                           |
| `terminal.list`    | request      | none                                                                | `{ terminals: Terminal[] }` |
| `terminal.create`  | request      | `{ node_id?, workspace_id? }`                                       | `Terminal`                  |
| `terminal.kill`    | request      | `{ terminal_id }`                                                   | `null`                      |
| `terminal.rename`  | request      | `{ terminal_id, name }`                                             | `null`                      |
| `terminal.changed` | notification | empty; a gateway client adds `{ node_id }`                          | —                           |

`terminal.open` takes exactly one of `session_id` and `terminal_id`.

The `workspace_id` of `terminal.create` is node-local. A gateway client
removes the node prefix and sends the node id in `node_id`.

```ts
Terminal {
  id:            string
  name?:         string
  cwd:           string
  command:       string
  attached?:     boolean
  workspace_id?: string   // the workspace it was created in
  node_id?:      string
  node_label?:   string
}
```

### Screen methods

The node serves these methods on the unix socket and on direct TCP channels.
It refuses them on a relay channel. See [Screens](#screens).

| Method               | Kind         | Params                                | Result                                              |
| -------------------- | ------------ | ------------------------------------- | --------------------------------------------------- |
| `screen.list`        | request      | `{ node_id?, kind?, probe_input? }`   | `{ targets: ScreenTarget[] }`                       |
| `screen.start`       | request      | `{ node_id?, kind, id }`              | `ScreenTarget`                                      |
| `screen.stop`        | request      | `{ node_id?, kind, id }`              | `null`                                              |
| `screen.screenshot`  | request      | `{ node_id?, kind, id }`              | `{ png: bytes }`                                    |
| `screen.open`        | request      | `{ node_id?, stream_id, kind, id }`   | `{ screen, input_blocked?, input_blocked_reason? }` |
| `screen.input`       | request      | `{ node_id?, stream_id, data }`       | `null`                                              |
| `screen.close`       | request      | `{ node_id?, stream_id }`             | `null`                                              |
| `screen.frame`       | notification | `{ stream_id, data }`                 | —                                                   |
| `screen.config`      | notification | `{ stream_id, screen }`               | —                                                   |
| `screen.closed`      | notification | `{ stream_id, reason }`               | —                                                   |
| `screen.input_state` | notification | `{ stream_id, blocked, reason? }`     | —                                                   |

`kind` and `id` are those of a `ScreenTarget`. `screen` is a `ScreenGeometry`.

```ts
ScreenTarget {
  kind:                  string    // the screen kind: "simulator"
  id:                    string    // opaque; pass it with kind
  platform?:             string    // simulator: for example "ios"
  connector:             string    // the node's connector for the platform, for example "serve-sim"
  name:                  string
  runtime?:              string    // simulator: for example "iOS 26.5"
  state:                 "off" | "starting" | "on" | "stopping"   // a client can watch a target that is "on"
  streaming:             boolean   // a client has a stream of the target open
  input_blocked?:        boolean   // on, and touch and keyboard input is blocked
  input_blocked_reason?: string    // why, and how to fix it, written by the connector
}

ScreenGeometry {
  width:        number    // pixels
  height:       number    // pixels
  orientation?: string    // "portrait", "portrait_upside_down", "landscape_left" or "landscape_right"
}
```

### Changes and commits

| Method                  | Params                                   | Result               |
| ----------------------- | ---------------------------------------- | -------------------- |
| `sessions.changedFiles` | `SessionRef`                             | `ChangedFilesResult` |
| `sessions.fileDiff`     | `{ session_id, path, orig_path?, rev? }` | `FileDiffResult`     |
| `sessions.commits`      | `SessionRef`                             | `CommitsResult`      |
| `sessions.commitFiles`  | `{ session_id, sha }`                    | `ChangedFilesResult` |

```ts
ChangedFilesResult {
  root?: string
  files: {
    path:       string
    orig_path?: string
    change:     "added" | "modified" | "deleted" | "renamed" | "untracked"
    staged:     boolean
    unstaged?:  boolean
  }[]
}

FileDiffResult {
  path:         string
  old_content?: string   // HEAD, or the side before rev
  new_content?: string   // working tree, or the side after rev
  not_shown?:   boolean  // binary or too large
}

CommitsResult {
  commits:   { sha, short, subject, author: string, unix_sec: number }[]
  unpushed?: boolean
}
```

### Projects and workspaces

| Method                   | Params                            | Result                                |
| ------------------------ | --------------------------------- | ------------------------------------- |
| `project.list`           | none                              | `{ projects: ProjectNode[] }`         |
| `project.changed`        | notification, empty params        | —                                     |
| `project.add`            | `{ node_id?, path }`              | `{ project_id, name }`                |
| `project.rename`         | `{ project_id, name }`            | `{ name }` (as stored)                |
| `project.setHidden`      | `{ project_id, value }`           | `null`                                |
| `project.setPinned`      | `{ project_id, value }`           | `null`                                |
| `project.forget`         | `{ project_id }`                  | `null`                                |
| `project.branches`       | `{ project_id }`                  | `{ branches: BranchInfo[] }`          |
| `project.prs`            | `{ project_id }`                  | `{ prs: PRInfo[], truncated? }`       |
| `project.issues`         | `{ project_id }`                  | `{ issues: IssueInfo[], truncated? }` |
| `workspace.create`       | `WorkspaceCreateParams`           | `WorkspaceCreateResult`               |
| `workspace.remove`       | `{ workspace_id, force? }`        | `{ warning? }`                        |
| `workspace.setTarget`    | `{ workspace_id, target_branch }` | `{ target_branch }` (as stored)       |
| `workspace.runSetup`     | `WorkspaceRef`                    | `ScriptRun`                           |
| `workspace.setupLog`     | `WorkspaceRef`                    | `{ output: string }`                  |
| `workspace.changedFiles` | `WorkspaceRef`                    | `ChangedFilesResult`                  |
| `workspace.diff`         | `WorkspaceFileParams`             | `{ path, diff?, not_shown? }`         |
| `workspace.listDir`      | `WorkspaceFileParams`             | `ListDirResult`                       |
| `workspace.readFile`     | `WorkspaceFileParams`             | `{ path, content?, not_shown? }`      |
| `workspace.commits`      | `WorkspaceRef`                    | `CommitsResult`                       |
| `workspace.commitFiles`  | `{ workspace_id, sha }`           | `ChangedFilesResult`                  |

See [Projects and workspaces](#projects-and-workspaces) for the rules of each
method.

```ts
ProjectNode {
  id, name:        string
  kind:            "git" | "plain"
  dir:             string
  root?:           string   // empty for a bare repository
  default_branch?: string
  is_gone?, hidden?, pinned?: boolean
  error?:          string   // git failed; workspaces are the last known
  created_at?, last_seen_at?: string   // RFC 3339
  scripts?:        { setup?: string, teardown?: string }
  workspaces:      WorkspaceNode[]
  node_id?, node_label?: string        // added by the client
}

WorkspaceNode {
  id, dir:        string
  is_main?, is_gone?: boolean
  branch?:        string   // empty for a detached HEAD
  head?:          string
  target_branch?: string
  created_at?, last_seen_at?: string
  setup?:         ScriptRun
}

ScriptRun {
  state:        "running" | "ok" | "failed"
  command:      string
  exit_code?:   number
  started_at?, ended_at?: string
  output_tail?: string
}

WorkspaceRef {
  workspace_id: string
  against?:     "" | "target"   // workspace.changedFiles only
}

WorkspaceFileParams {
  workspace_id: string
  path:         string          // repository-relative; "" is the root for listDir
  against?:     "" | "target"   // diff only
  orig_path?:   string          // diff only
  rev?:         string          // diff only; a commit sha
}

WorkspaceCreateParams {
  project_id:     string
  source?:        "new" | "branch" | "pr" | "issue"   // default "new"
  branch?:        string
  number?:        number   // pr, issue
  target_branch?: string
}

WorkspaceCreateResult {
  workspace_id, dir: string
  warning?: string
  prompt?:  string   // issue text, for an agent spawn
  setup?:   string   // setup command that started
  setup_run?:     ScriptRun  // the setup's state when the reply was sent
  branch?:        string
  target_branch?: string     // absent: the repository's default branch
}

ListDirResult {
  root?, path?: string
  entries: { name, path: string, is_dir?, symlink?: boolean, target?: string }[]
}

BranchInfo { name: string, remote?, local?, checked_out?: boolean }
PRInfo     { number, title, author?, head_branch, base_branch, url? }
IssueInfo  { number, title, author?, url? }
```

### Push

| Method              | Served by            | Params                         | Result                 |
| ------------------- | -------------------- | ------------------------------ | ---------------------- |
| `push.vapidKey`     | gateway              | none                           | `{ key?: string }`     |
| `push.register`     | node                 | `PushRegisterParams`           | `null`, or error `410` |
| `push.unregister`   | node                 | `{ device_id }`                | `null`                 |
| `push.test`         | node                 | `{ device_id }`                | `null`, or error `410` |
| `push.setPause`     | node                 | `{ device_id, paused_until? }` | `null`                 |
| `pushport.setToken` | gateway (admin)      | `{ token }`                    | `null`                 |

```ts
PushRegisterParams {
  device_id:     string   // stable key; a new register replaces the old one
  endpoint:      string
  p256dh?:       string   // base64url, no padding
  auth?:         string   // base64url, no padding
  paused_until?: string   // RFC 3339; empty means enabled
}
```

### Client tokens

All methods in this table are served by the gateway and need an admin
connection.

| Method              | Params      | Result                                  |
| ------------------- | ----------- | --------------------------------------- |
| `clients.pairStart` | none        | `{ token, url }`                        |
| `clients.pairAwait` | `{ token }` | `{ connected: boolean }`                |
| `clients.list`      | none        | `{ token, created_at }[]`, newest first |
| `clients.remove`    | `{ token }` | `null`                                  |

In `clients.list` and `clients.remove`, `token` is the SHA-256 id of the
token.

`clients.remove` also closes the live connections of the removed token, and
every relay channel that they opened. It sends the new token list to the nodes
(see [Direct connections](#direct-connections)), so each node closes the
direct connections of the token too. The gateway does the same, at once, for a
token that is removed without `clients.remove`.

### Trust log distribution

| Method             | Kind         | Direction                | Params                            | Result                                             |
| ------------------ | ------------ | ------------------------ | --------------------------------- | -------------------------------------------------- |
| `trustlog.sync`    | request      | node or client → gateway | `{ known?: bytes[], truncated? }` | `{ entries?: bytes[], want?: bytes[], disjoint? }` |
| `trustlog.push`    | request      | node → gateway           | `{ entries?: bytes[] }`           | `null`                                             |
| `trustlog.changed` | notification | gateway → node           | `{ heads?: bytes[] }`             | —                                                  |

Each item in `entries` is one entry in wire form. Entries are in order, parents
first.

### Locked mode control

These methods are served on the unix socket only. On any other path, the node
returns `-32601`.

| Method                    | Params                                      | Result                                        |
| ------------------------- | ------------------------------------------- | --------------------------------------------- |
| `lock.init`               | `{ signers?, devices?, gen_disablements? }` | `{ tip, signer_count, disablement_secrets? }` |
| `lock.sign`               | `{ device }`                                | `{ tip, changed }`                            |
| `lock.revoke`             | `{ device }`                                | `{ tip, changed }`                            |
| `lock.addSigner`          | `{ signer }`                                | `{ tip, changed }`                            |
| `lock.removeSigner`       | `{ signer }`                                | `{ tip, changed }`                            |
| `lock.disable`            | `{ secret }`                                | `{ tip, disabled }`                           |
| `lock.pin`                | `{ genesis }`                               | `null`                                        |
| `lock.unpin`              | none                                        | `null`                                        |
| `lock.localDisable`       | none                                        | `null`                                        |
| `lock.status`             | none                                        | `LockStatusResult`                            |
| `lock.log`                | none                                        | `{ entries: LockLogEntry[], tip?, signers? }` |
| `lock.revokeSignerStart`  | `{ revoked, replaces?, fork_from? }`        | `{ blob }`                                    |
| `lock.revokeSignerCosign` | `{ blob }`                                  | `{ blob }`                                    |
| `lock.revokeSignerFinish` | `{ blob }`                                  | `{ tip }`                                     |

- `gen_disablements` is a number: the count of disablement secrets to create.
  All other keys, hashes, secrets, and blobs are `bytes`.
- `lock.init` needs the signer key of this node in `signers`. Signer and device
  keys must be 32 bytes. It returns the disablement secrets one time only.
- `changed` is `false` if the device or signer was already in the requested
  state.
- `lock.disable` does not need a trusted signer, but the node must have a
  signer key.

A revoke-signer blob is the wire form of a `revoke-signer` entry. It holds the
fork point, the revoked keys, the replacements, and the co-signs so far.
`lock.revokeSignerStart` adds the co-sign of this node. Each other signer adds
a co-sign with `lock.revokeSignerCosign`. `lock.revokeSignerFinish` needs
enough co-signs and appends the entry unchanged.

```ts
LockStatusResult {
  enabled:          boolean
  tip?:             bytes
  signers?:         bytes[]
  device_count:     number
  devices?:         bytes[]
  length?:          number
  signer_trusted:   boolean
  authorized:       boolean
  signer_pubkey?:   bytes
  identity_pubkey?: bytes
  disabled?, local_disabled?, pinned?, quarantined?: boolean
  pin_genesis?:     bytes
  seen_genesis?:    bytes    // genesis that caused the quarantine
  pin_source?:      "config" | "file"
}

LockLogEntry {
  index:         number
  kind:          "genesis" | "add-signer" | "remove-signer" | "authorize-device"
                 | "revoke-device" | "revoke-signer" | "disable"
  hash?:         bytes
  target?:       bytes
  signers?:      bytes[]   // genesis
  revoked?:      bytes[]   // revoke-signer
  replaces?:     bytes[]   // revoke-signer
  cosign_count?: number    // revoke-signer
}
```

## Data types

Session and API types use `snake_case` field names. Transcript types use
`camelCase` field names. `ServerInfo.pushPortConfigured` and the fields of
`ToolDetail` are also `camelCase`.

### Session

```ts
Session {
  id:                 string
  agent:              string          // for example "claude"
  agent_session_id?:  string
  name?:              string
  tmux: {
    server:       "default" | "argus"
    pane_id:      string              // for example "%3"
    session_name: string
    window_index: number
    current_path: string
  }
  cwd?:               string
  transcript_path?:   string
  status:             "discovered" | "starting" | "working" | "awaiting_input" | "idle" | "dead"
  status_label?:      string          // "awaiting" for awaiting_input, else the status
  status_since?:      string          // RFC 3339; when status last changed
  source:             "discovered" | "spawned" | "hooked"
  frontend?:          "tmux" | "vscode" | "external"
  input_mode?:        "pane" | "api"
  can_open_terminal?: boolean
  can_prompt?:        boolean         // takes a prompt now; see sessions.input
  can_attach_image?:  boolean         // takes image attachments; see file.upload
  repo?:              string
  branch?:            string          // short sha for a detached HEAD
  workspace_id?:      string
  summary?:           Summary
  interaction?:       Interaction     // present only while the session waits for input
  subagents?:         RunningSubagent[] // its subagents running now
  shells?:            RunningShell[]  // its background shells running now
  workflows?:         RunningWorkflow[] // its Workflow runs running now
  parent?:            ParentRef       // the session that started this one through the agent tools
  node_id?, node_label?: string       // added by the client
  offline?:           boolean         // added by the client
}

ParentRef {
  id:    string   // agent id of the parent
  gone?: boolean  // the parent is not running; for a parent on another node, the link ended
}

RunningSubagent {
  id:                 string
  type?, name?, desc?: string
  since?:             string          // RFC 3339 UTC; when the node first saw it running
}

RunningShell {
  id:                 string          // the agent's background task id
  tool_use_id?:       string          // the call that started it; see sessions.toolDetail
  command?, desc?:    string
  since?:             string          // RFC 3339 UTC; when the node first saw it running
}

RunningWorkflow {
  run_id:             string          // see sessions.workflow
  name?:              string
  done:               number          // agents finished
  total:              number          // agents known so far
  since?:             string          // RFC 3339 UTC; when the run was launched
}

Summary {
  model_name?, model_color?: string
  effort?:            string          // reasoning effort, e.g. "high"
  has_context?:       boolean
  context_pct?:       number          // 0 to 100
  tokens?:            number
  has_cost?:          boolean
  cost_usd?:          number          // the session's cost so far, as the agent reports it: an estimate at list prices, not a charge
  task?:              string
  last_activity?:     string          // RFC 3339
}

Interaction {
  kind:        "permission" | "question" | "plan" | "idle"
  message?:    string
  tool_name?:  string
  tool_input?: string
  questions?:  {
    header?, question?: string
    multi_select?:        boolean
    options?:             string[]
    option_descriptions?: string[]    // same order as options
    option_previews?:     string[]    // same order as options
    allow_notes?:         boolean     // the question accepts one free-text note (Codex)
  }[]
  plan?:       string
  options?:    { label, value: string, reject?: boolean, placeholder?: string }[]
  cancel_interrupts?: boolean  // questions cannot be declined: cancel interrupts the turn, no "chat" (Codex)
  allow_unanswered?:  boolean  // questions may be submitted with some or all unanswered (Codex)
  request_id?:        string   // the pending request this shows; echo it in RespondParams.request_id (Codex)
}
```

`subagents` is the session's top-level subagents that are running, as its agent
last reported them: each report replaces the set, and the set ends with the
session. A subagent keeps its `since` across reports.

`shells` is the same for the background shells that the session's main loop
started. A subagent's shells are not listed.

### History

```ts
HistoryProject {
  project_dir, cwd: string
  repo?:           string
  label:           string
  session_count:   number
  last_activity:   string
  node_id?, node_label?: string
  missing?:        boolean   // cwd no longer exists on the node
}

HistorySessionPage {
  items: {
    session_id:      string
    agent?:          string
    resumable?:      boolean
    title?, first_message?: string
    transcript_path: string
    model_name?, model_color?: string
    last_activity:   string
    tokens?, turn_count?, duration_ms?: number
    node_id?, node_label?: string
  }[]
  has_more: boolean
}
```

### Transcript

```ts
Entry {
  id:                  string
  kind:                "user" | "thinking" | "text" | "tool" | "subagent" | "skill"
                     | "turn_end" | "system" | "compact" | "shell"
  timestamp?, text?:   string
  signature?:          boolean
  toolName?, toolId?:  string
  inputPreview?:       string
  resultIsError?:      boolean
  subagents?: {
    id:     string
    name?, type?, desc?, status?, color?: string
    isTeammate?, idle?, hasTrace?: boolean
    trace?: Entry[]                   // history only
  }[]
  workflow?:           WorkflowRef    // tool only: the call is a Workflow run
  // turn_end only: emitted once a turn has finished
  modelName?, modelColor?: string
  usage?:              { input?, output?, cacheRead?, cacheCreation?: number }
  stopReason?:         string
  durationMs?:         number
  thinking?, toolCount?: number
  interrupted?:        boolean
  hasContext?:         boolean
  contextPct?, contextFirstPct?: number
  contextDeltaTokens?: number
  // system / compact / shell
  summary?, label?, detail?: string
  isError?:            boolean
  // user only: the entry's <argus-message> block, parsed (one per entry)
  argusMessages?: {
    id:     string
    kind:   "text" | "task" | "reply" | "interaction" | "turn_ended" | "interaction_ended" | string
    from?, session?, replyTo?, child?, childSession?: string
    body:   string
  }[]
}

WorkflowRef {
  runId?:      string   // see sessions.workflow
  toolId?:     string   // the Workflow tool call; see sessions.toolDetail
  name?:       string
  status:      string   // running | completed | failed | stopped, or as reported
  remote?:     boolean
  launchedAt?: string   // RFC 3339
}
```

`Entry` never carries `toolInput` or `result` on the wire. Use
`sessions.toolDetail` or `sessions.historyToolDetail` to get them.

`argusMessages` is set on a user entry whose prompt argus delivered. A
prompt that holds several messages becomes one user entry per message, so the
list holds one message. `text` keeps that message's raw block, so a client
that does not know the field shows the block as before. The agent's footer
after the blocks is dropped. For an `interaction`, `turn_ended`, or
`interaction_ended` message, `child` and `childSession` name the session the
message is about. The agent `get_session_transcript` tool leaves the field out.

The numbers on `turn_end` come from the agent's own logs; the node does not
count tokens.

- `usage.output` is the output the turn generated, summed over its API calls,
  reasoning included.
- `usage.input`, `usage.cacheRead`, and `usage.cacheCreation` are from the
  turn's last API call, so they describe the current context.
- `durationMs` is how long the turn ran.
- A field the agent does not record is omitted. Antigravity records no usage
  or duration.

### Bundle metadata

```ts
BundleMetadata {
  title?, model_name?, model_color?, cwd?, repo?: string
  git_user_name?, git_user_email?, first_message?: string
  tokens?, turn_count?, duration_ms?: number
  last_activity?: string
}
```
