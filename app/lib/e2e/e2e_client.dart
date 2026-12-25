import 'dart:async';
import 'dart:collection';
import 'dart:convert';
import 'dart:developer' as developer;
import 'dart:typed_data';

import 'package:cbor/simple.dart';
import 'package:flutter/foundation.dart' show visibleForTesting;
import 'package:pointycastle/digests/sha256.dart';
import 'package:pointycastle/macs/hmac.dart';
import 'package:pointycastle/api.dart' show KeyParameter;

import '../transport/connection.dart' show RpcLink;
import '../transport/frame_reader.dart' show FrameReader, JsonFrame;
import '../transport/gateway_client.dart';
import '../transport/jsonrpc.dart'
    show RpcError, RpcMessage, cborToDart, encodeRequest, jsonSafe;
import '../transport/rpc_client.dart';
import '../transport/ssh_bridge.dart'
    show
        BridgeDiagnostics,
        HostKeyDeclinedException,
        HostKeyPendingException,
        NodeBridge,
        NodeSshKeyMissingException,
        SshNodeTarget,
        defaultNodeSshCommand,
        parseSshNodeTarget;
import '../transport/ssh_tunnel.dart' show SshTunnelException;
import '../util/id.dart' show newHexId, randomBytes;
import 'aggregate.dart';
import 'bytes.dart' show bytesEqual, hexDecode, hexEncode;
import 'channel.dart';
import 'handshake.dart';
import 'keypair.dart';
import 'trustlog/assemble.dart' show assembleChainsReport, chainEntries;
import 'trustlog/codec.dart' show hashEntry, unmarshalChain;
import 'trustlog/entry.dart' show Entry;
import 'trustlog/entry_store.dart' show EntryStore;
import 'trustlog/superseding.dart' show detectSupersession;
import 'trustlog/trust_store.dart';

part 'p2p.dart';
part 'ssh_link.dart';

/// A node reachable through the blind gateway. [identityPubKey] is the node's
/// base64 Curve25519 static key (its Noise responder identity).
class NodeDescriptor {
  const NodeDescriptor({
    required this.id,
    this.label,
    required this.identityPubKey,
    this.online = true,
    this.lockDisabled = false,
    this.p2p = false,
    this.p2pEndpoints = const [],
  });
  final String id;
  final String? label;
  final String identityPubKey;
  final bool online;

  /// The node turned off locked-mode enforcement for itself, so it accepts any
  /// device. Gateway-forgeable: a hint for which nodes to try, never trust.
  final bool lockDisabled;

  /// The node declared the p2p capability.
  final bool p2p;

  /// Direct URLs the node accepts clients on. Gateway-forgeable: a hint for
  /// where to dial; admission still authenticates the node.
  final List<String> p2pEndpoints;

  Map<String, dynamic> toJson() => {
    'id': id,
    if (label != null) 'label': label,
    'identity_pubkey': identityPubKey,
    'online': online,
    'lock_disabled': lockDisabled,
    if (p2p) 'capabilities': {'p2p': true},
    if (p2pEndpoints.isNotEmpty) 'p2p_endpoints': p2pEndpoints,
  };

  /// This descriptor with [key] as its identity key.
  NodeDescriptor _withIdentityKey(String key) => key == identityPubKey
      ? this
      : NodeDescriptor(
          id: id,
          label: label,
          identityPubKey: key,
          online: online,
          lockDisabled: lockDisabled,
          p2p: p2p,
          p2pEndpoints: p2pEndpoints,
        );
}

/// Tracks consecutive unreconciled ticks for a single node's tip.
class _TipMissState {
  _TipMissState({required this.tip, this.misses = 0});
  final Uint8List tip;
  int misses;
}

/// Number of consecutive unreconciled ticks before the equivocation flag is set.
const int _tipMissThreshold = 2;

/// A channel to a node on one link: the gateway relay or a direct connection.
class NodeChannel {
  NodeChannel._(
    this.nodeId,
    this.chanId,
    this.channel, {
    required this.via,
    required this.identityKey,
    required Object link,
    required void Function(String line) send,
    void Function(Uint8List framed)? sendBytes,
    this._request,
    required void Function() onClose,
    bool holding = false,
  }) : _link = link,
       _send = send,
       _sendBytes = sendBytes,
       _onClose = onClose,
       _hold = _NoteHold(on: holding);

  final String nodeId;
  final String chanId;
  final Channel channel;

  /// The link this channel travels on: `gateway`, `tcp` or `ssh`.
  final String via;

  /// The base64 identity key the node's first channel was opened with, carried
  /// across link switches. Trust re-checks, the Noise pin of a direct dial and
  /// the SSH identity check use it, never the gateway's later roster.
  final String identityKey;

  // Frames are accepted only from this link.
  final Object _link;
  final void Function(String line) _send;
  final void Function(Uint8List framed)? _sendBytes;
  final void Function(int id, String method, List<int> params)? _request;
  final void Function() _onClose;
  final _done = Completer<void>();
  bool _closed = false;

  /// The link's cbor declarations allow CBOR; set after node.identify.
  bool cbor = false;

  /// The node session whose notifications this link delivers. A resume moves
  /// the replaced link's session onto the new link.
  _LinkSession _sess = _LinkSession();

  /// Set once a switch replaced this link: it delivers no notifications, and
  /// still resolves replies to its calls.
  bool _retired = false;

  /// Notifications a standby link holds until its switch settles: a resumed
  /// session drops them, a fresh one delivers them. A seq gap holds them too,
  /// until its list replies.
  final _NoteHold _hold;

  /// The link a pending switch replaces.
  NodeChannel? replaces;

  /// Set on a dropped direct link still the node's while the relay is
  /// retried: the node has no link.
  bool _dead = false;

  /// The calls awaiting a reply on this link.
  final _inflight = _InFlight();

  /// Set once an input call on this link timed out: its input can still
  /// land late.
  bool _inputTimedOut = false;

  /// Completes once the link has ended, closed by the client or dropped.
  Future<void> get done => _done.future;
  bool get isDone => _done.isCompleted;

  /// Writes a JSON frame.
  void send(Uint8List frame) => _send('${utf8.decode(frame)}\n');

  /// Writes a framed CBOR frame.
  void sendCbor(Uint8List framed) => _sendBytes!(framed);

  /// Writes request [id] for [method] with the raw params JSON [params]: as a
  /// sealed channel frame, or as the link writes it natively (SSH).
  void _sendRequest(int id, String method, List<int> params) {
    final request = _request;
    if (request != null) {
      request(id, method, params);
    } else {
      send(channel.sealRequestFrame(id, method, nodeId, params));
    }
  }

  void _end() {
    if (!_done.isCompleted) _done.complete();
  }

  /// Ends the channel and its link, and removes it from the client.
  void close() {
    if (_closed) return;
    _closed = true;
    _end();
    _onClose();
  }
}

/// A handshake waiting for the node's msg2 on [link], with the node it opens,
/// kept to reopen the node if the gateway drops the channel mid-handshake.
class _PendingHandshake {
  _PendingHandshake(this.node, this.link);
  final NodeDescriptor node;
  final Object link;
  final msg2 = Completer<Uint8List>();
}

/// The client's side of a node's link session: its resume token and the last
/// notification delivered.
class _LinkSession {
  /// From identify or the last resume; empty when the node does not resume.
  /// Once it is set, every notification carries a sequence number.
  String token = '';
  int lastSeq = 0;

  /// The last input_seq sent for each input target: `t:` and a term id, or
  /// `s:` and a node-local session id.
  final _inputSeqs = <String, int>{};

  /// Set while a refused resume that started this session holds its input.
  _PriorGate? prior;

  /// [params] of input [method] with the next input_seq of its target, while
  /// the node resumes this session; else [params] as they are.
  Object? numberInput(String method, Object? params) {
    if (token.isEmpty || params is! Map) return params;
    final target = method == 'terminal.input'
        ? 't:${params['term_id']}'
        : 's:${params['session_id']}';
    final seq = _inputSeqs[target] = (_inputSeqs[target] ?? 0) + 1;
    return {...params.cast<String, Object?>(), 'input_seq': seq};
  }

  /// [params] of a terminal.close for [termId] with the input_seq of the
  /// last input sent for the terminal, while the node resumes this session
  /// and input was sent; else [params] as they are.
  Object? closeParams(String termId, Object? params) {
    final last = _inputSeqs['t:$termId'];
    if (token.isEmpty || last == null || params is! Map) return params;
    return {...params.cast<String, Object?>(), 'last_input_seq': last};
  }
}

/// Holds the input of a session that a refused resume started until the
/// input calls in flight on the old session's link have ended, since
/// input_seq cannot order input across the two sessions. If one of those
/// calls timed out, the old link is closed first, so its input cannot land
/// after the new session's. Input passes one at a time in arrival order, and
/// each keeps its turn until its request is written. The session drops the
/// gate once it is open and nothing waits.
class _PriorGate {
  _PriorGate(this.old, this._sess) {
    Future.any([
      old._inflight.drained(_Calls.input).then((_) => true),
      old.done.then((_) => false),
    ]).then((drained) {
      if (drained && old._inputTimedOut) old.close();
      open = true;
      _advance();
    });
  }

  final NodeChannel old;
  final _LinkSession _sess;
  bool open = false;

  /// Set while an input that passed is not yet written.
  bool _busy = false;
  final _queue = Queue<Completer<void>>();

  /// Takes the turn when the gate is open and nothing waits.
  bool tryPass() {
    if (!open || _busy || _queue.isNotEmpty) return false;
    _busy = true;
    return true;
  }

  /// Completes once the turn is the caller's.
  Future<void> pass() {
    final turn = Completer<void>();
    _queue.add(turn);
    return turn.future;
  }

  /// Ends the turn.
  void release() {
    _busy = false;
    _advance();
  }

  void _advance() {
    if (!open || _busy) return;
    if (_queue.isEmpty) {
      if (_sess.prior == this) _sess.prior = null;
      return;
    }
    _busy = true;
    _queue.removeFirst().complete();
  }
}

typedef _Note = ({String method, Uint8List params, bool cbor});

/// The notifications a link holds instead of delivering. Each seq gap starts
/// a hold of a new generation, so a hold ends only for its latest gap.
class _NoteHold {
  _NoteHold({bool on = false}) : _held = on ? [] : null;

  /// Null once delivering.
  List<_Note>? _held;

  /// What [_held] counts toward the cap: its params bytes plus a fixed
  /// overhead for each note.
  int _bytes = 0;

  /// Set once the hold passed its cap; the hold drops everything after. It
  /// stays set, past the hold's end, until [takeOverflow] handles it or
  /// [cancelOverflow] cancels it.
  bool _overflowed = false;

  /// The generation of the latest hold.
  int gen = 0;

  bool get on => _held != null;

  /// Starts a hold for a seq gap, or takes over the one on, and returns its
  /// generation.
  int begin() {
    _held ??= [];
    return ++gen;
  }

  /// Holds [n], unless an overflow dropped the hold. Reports whether [n]
  /// took the hold past [cap]: what was held is dropped, and the overflow is
  /// to be handled.
  bool add(_Note n, int cap) {
    final held = _held!;
    if (_overflowed) return false;
    held.add(n);
    _bytes += n.params.length + E2EClient._heldNoteOverhead;
    if (_bytes <= cap) return false;
    _overflowed = true;
    _bytes = 0;
    held.clear();
    return true;
  }

  /// Ends the hold [gen] while it is still on, and returns what it held.
  List<_Note>? end(int gen) {
    final held = _held;
    if (held == null || this.gen != gen) return null;
    _held = null;
    _bytes = 0;
    return held;
  }

  /// Drops what is held and keeps holding, under the same generation.
  void clear() {
    _held = [];
    _bytes = 0;
  }

  /// Clears an overflow and reports whether there was one to handle.
  bool takeOverflow() {
    if (!_overflowed) return false;
    _overflowed = false;
    return true;
  }

  void cancelOverflow() => _overflowed = false;
}

/// A seq gap's recovery: its handles' frees, then a list of the node's
/// sessions, with the node's notifications held meanwhile. A later gap takes
/// over the holds of one still recovering.
class _NodeGap {
  _NodeGap(this.prev) : holders = [...?prev?.holders];

  /// The gap it took over; null when none was recovering, or once its frees
  /// have replied.
  _NodeGap? prev;

  /// The links holding for it, in seq order, with their hold's generation:
  /// the link the gap came on, and the one a switch resumed its session on.
  final List<({NodeChannel nc, int gen})> holders;

  /// Completes once its frees and [prev]'s have replied.
  final freed = Completer<void>();

  /// Completes once it is over.
  final done = Completer<void>();

  /// Adds [nc]'s hold [gen] to the holders.
  void hold(NodeChannel nc, int gen) {
    holders
      ..removeWhere((h) => h.nc == nc)
      ..add((nc: nc, gen: gen));
  }
}

/// An open node: its link and roster entry, and the work in progress on it.
/// Losing the node closes it, and a reopened node gets a new one, so work
/// begun before the loss finds it is no longer the node's.
class _NodeState {
  _NodeState(this.id, this.link, this.desc);

  final String id;

  /// The node's link; a switch or a fallback replaces it.
  NodeChannel link;

  /// The node's roster entry, updated by the roster. Its identity key may
  /// differ from the one [link] was opened with.
  NodeDescriptor desc;

  /// Set until the open's node.identify replies: the upgrade waits for the
  /// resume token it records.
  bool identifying = false;

  /// The node's upgrade loop, while it runs.
  _UpgradeRun? run;

  /// The node's link switch in progress.
  _LinkSwitch? sw;

  /// The node's latest seq gap still recovering.
  _NodeGap? gap;

  /// Why the node is not on a direct link, while it is on the relay.
  LinkFailure? failure;

  /// [desc] carrying the identity key [link] was opened with.
  NodeDescriptor get openDesc => desc._withIdentityKey(link.identityKey);

  /// Ends the work in progress on the node: its upgrade stops, a switch in
  /// progress settles without it (the opens it holds go on to find the node
  /// gone, or opened again), and a gap still recovering is over, dropping
  /// what its links held.
  void close() {
    run?.stop();
    run = null;
    sw?.release();
    sw = null;
    final g = gap;
    gap = null;
    for (final h in g?.holders ?? const <({NodeChannel nc, int gen})>[]) {
      h.nc._hold.end(h.gen);
    }
  }
}

/// A node's open in progress. [abort] completes when the node goes offline,
/// so a handshake bound to a dead uplink fails at once instead of at
/// [E2EClient.handshakeTimeout]. [registered] completes once the node's
/// channel is registered, before the open's node.identify, so a call to an
/// opening node waits no longer than needed. [done] completes once the open
/// has finished.
class _Opening {
  final abort = Completer<void>();
  final registered = Completer<void>();
  late final Future<void> done;
}

/// A node's link switch in progress. New transcript subscribes and terminal
/// opens wait for [released], so none goes out on the old link once the
/// switch has started; it waits for those already in flight to reply.
class _LinkSwitch {
  final released = Completer<void>();

  /// Set by whichever of the resume reply and the switch giving up on it
  /// comes first.
  bool settled = false;

  /// Lets held opens go and the switch stop waiting.
  void release() {
    if (!released.isCompleted) released.complete();
  }
}

/// What a link counts its calls in flight as: every call, and the
/// transcript subscribes and terminal opens, and the input, among them.
/// Input after a refused resume waits for the replaced link's input.
enum _Calls { all, open, input }

/// A link's calls awaiting a reply, by kind.
class _InFlight {
  final _counts = List.filled(_Calls.values.length, 0);
  final _drained = <_Calls, Completer<void>>{};

  void begin(_Calls kind) => _counts[kind.index]++;

  /// Counts a [kind] call as replied, and reports whether none is left.
  bool end(_Calls kind) {
    if (--_counts[kind.index] > 0) return false;
    _drained.remove(kind)?.complete();
    return true;
  }

  bool busy(_Calls kind) => _counts[kind.index] > 0;

  /// Completes once no [kind] call is left.
  Future<void> drained(_Calls kind) => busy(kind)
      ? (_drained[kind] ??= Completer<void>()).future
      : Future.value();
}

typedef _Pending = ({
  Completer<Uint8List> c,
  NodeChannel nc,
  void Function(({Uint8List? result, RpcError? error}) r)? inline,
});

/// A terminal.open or transcript.subscribe awaiting its reply.
class _PendingOpen {
  _PendingOpen(this.nodeId, this.id);

  final String nodeId;

  /// The term id or sub id.
  final String id;

  /// The link it was sent on; null until sent.
  NodeChannel? nc;

  /// Completes with [nc] once sent, or with null when it fails unsent.
  final sent = Completer<NodeChannel?>();

  /// Set when it was closed, or its node lost, before the reply: the reply
  /// then records no handle.
  bool dropped = false;

  /// Set when its node, or the node's session, was lost after it was sent:
  /// the node may still open it, so a reply is ended on the node and the
  /// open fails.
  bool lost = false;

  /// Completes once it has replied and, when a free was sent, the free has
  /// replied too.
  final settled = Completer<void>();
}

typedef NodeEvent = ({
  String method,
  Uint8List params,
  String nodeId,
  bool cbor,
});

/// Methods whose params travel as CBOR on a channel that negotiated it.
const cborMethods = {'terminal.output', 'terminal.input', 'file.upload'};

/// Talks to nodes over end-to-end encrypted channels relayed by a blind gateway.
/// Gateway-level RPCs (relay.open/ping) go through a reused [RpcClient]; relay
/// frames are demuxed to per-node channels. Single dial (no reconnection here).
class E2EClient implements GatewayClient, NodeFanout {
  E2EClient(
    this._incoming,
    this._send,
    this._static, {
    this.handshakeTimeout = const Duration(seconds: 15),
    this.callTimeout = const Duration(seconds: 30),
    this.upgradeCallTimeout = const Duration(minutes: 6),
    Uint8List? genesisHash,
    this._initialTrustChain,
    bool tofu = false,
    TrustStore? trustStore,
    this.trustResyncInterval,
    this.onTrustChainAdvance,
    bool plaintext = false,
    void Function(Uint8List)? sendBytes,
    DirectDialer? directDialer,
    String? p2pToken,
    SshOpener? sshOpener,
    Map<String, String> sshTargets = const {},
    String sshCommand = defaultNodeSshCommand,
  }) : _sendBytes = sendBytes,
       _directDialer = directDialer,
       _p2pToken = p2pToken,
       _sshOpener = sshOpener,
       _sshTargets = sshTargets,
       _sshCommand = sshCommand,
       _trust =
           trustStore ??
           (tofu
               ? TrustStore.tofu()
               : (genesisHash != null ? TrustStore(genesisHash) : null)),
       _plaintext = plaintext {
    _sub = _incoming.listen(_onMessage, onDone: _onDone, cancelOnError: false);
    _gateway = RpcClient(incoming: _gatewayCtrl.stream, sendFrame: _send);
    _gatewayNotifSub = _gateway.notifications.listen(_onGatewayNotification);
  }

  final Stream<RpcMessage> _incoming;
  final void Function(String) _send;
  // CBOR is used only when set.
  final void Function(Uint8List)? _sendBytes;
  bool _gatewayCbor = false;
  final KeyPair _static;
  final Duration handshakeTimeout;
  final Duration callTimeout;
  // Outlasts the daemon's own five-minute download budget.
  final Duration upgradeCallTimeout;
  final TrustStore? _trust;
  final Uint8List? _initialTrustChain;
  final bool _plaintext;

  /// Dials direct endpoints; null keeps every node on the relay.
  final DirectDialer? _directDialer;

  /// The client token plaintext direct admission presents.
  final String? _p2pToken;

  /// Opens node SSH links; null or no [_sshTargets] keeps SSH off.
  final SshOpener? _sshOpener;

  /// SSH destinations by node id or label.
  final Map<String, String> _sshTargets;

  /// The remote command node SSH links run.
  final String _sshCommand;

  /// The first wait before a node retries a better link; each failed retry
  /// doubles it, up to [p2pRetryMax].
  static Duration p2pRetryInterval = const Duration(seconds: 60);
  static Duration p2pRetryMax = const Duration(minutes: 10);

  /// Caps the notification bytes a link holds: past it they are lost, and
  /// the link's session with them.
  static int maxHeldBytes = 8 << 20;

  /// What each held notification counts besides its params.
  static const _heldNoteOverhead = 64;

  /// When set, awaited before a hold overflow is handled.
  @visibleForTesting
  static Future<void> Function()? beforeHoldOverflowed;

  /// When set, awaited before a refused resume's list.
  @visibleForTesting
  static Future<void> Function()? beforeListFresh;

  /// Relay retries after a direct link died: from [fallbackRetryMin],
  /// doubling to [fallbackRetryMax], while the node stays on the dead link.
  static Duration fallbackRetryMin = const Duration(seconds: 1);
  static Duration fallbackRetryMax = const Duration(seconds: 30);

  /// Keepalive on direct links, so a half-open link is detected.
  static Duration p2pKeepaliveInterval = const Duration(seconds: 20);
  static Duration p2pKeepaliveTimeout = const Duration(seconds: 10);
  static int p2pKeepaliveFailures = 2;

  /// How long [close] waits for nodes to end the client's sessions.
  static Duration sessionEndTimeout = const Duration(seconds: 1);

  // The gateway connection, as a link identity.
  static final _gatewayLink = Object();
  bool _gatewayP2P = false;
  Future<void> _serverInfo = Future.value();
  // Bumped by retryUpgradesNow, so a wake during an attempt is not lost.
  int _wakeGen = 0;
  final _p2pWarned = <String>{};
  final _paths = StreamController<NodePath>.broadcast();
  final _reconciles = StreamController<NodeSessions>.broadcast();
  final _handlesLost = StreamController<NodeLoss>.broadcast();
  final _linkFailureChanges = StreamController<String>.broadcast();

  /// Each node's link: on every open (gateway), switch and fallback, and an
  /// empty via when the node loses its link (roster, trust, gateway loss).
  Stream<NodePath> get nodePaths => _paths.stream;

  /// A node's sessions listed again after a switch whose resume failed, or
  /// after its link lost notifications; they replace the node's sessions in
  /// the view. After a switch they come before it is reported on
  /// [nodePaths].
  Stream<NodeSessions> get sessionReconciles => _reconciles.stream;

  /// A node whose terminal attaches and transcript subscriptions were
  /// dropped: the node, or its session on the node, was lost. Its sessions
  /// come again on [sessionReconciles] or as session events once it reopens;
  /// until then a view should treat them as offline. A node that left the
  /// roster is gone: its sessions go at once. Mirrors Go loseNodeIf.
  Stream<NodeLoss> get nodeHandlesLost => _handlesLost.stream;

  /// The link each open node uses, by node id. A node whose direct link
  /// dropped is left out while the relay is retried.
  Map<String, String> get nodeVias => {
    for (final MapEntry(key: id, value: st) in _nodes.entries)
      if (!st.link._dead) id: st.link.via,
  };

  /// Why each node on the relay is not on a direct link: its last failed
  /// upgrade, by node id. Cleared once the node moves onto a direct link or
  /// loses its link.
  Map<String, LinkFailure> get linkFailures => Map.unmodifiable({
    for (final MapEntry(key: id, value: st) in _nodes.entries) id: ?st.failure,
  });

  /// The id of each node whose entry in [linkFailures] changed.
  Stream<String> get linkFailureChanges => _linkFailureChanges.stream;

  void _setLinkFailure(_NodeState st, LinkFailure? f) {
    if (st.failure == f) return;
    st.failure = f;
    if (!_linkFailureChanges.isClosed) _linkFailureChanges.add(st.id);
  }

  /// Retries every relay node's upgrade, and SSH for nodes on tcp, now (app
  /// resume, a trusted host key).
  void retryUpgradesNow() {
    _wakeGen++;
    _wakeUpgrades();
  }

  /// Opens and identifies a direct link to [node] on the first endpoint that
  /// admits it, without switching the node onto it. Null when the node may
  /// not be dialed or no endpoint answered; the last endpoint's failure is
  /// recorded in [linkFailures], as is why the node cannot be dialed unless
  /// [keepFailure] (an SSH attempt just recorded its own).
  Future<NodeChannel?> dialTcp(
    NodeDescriptor node, {
    bool keepFailure = false,
  }) async {
    final cur = _linkOf(node.id);
    // Pinned to the key the open channel was authenticated with.
    if (cur != null) node = node._withIdentityKey(cur.identityKey);
    final (endpoints, why) = _directEndpoints(node);
    if (why != null && !keepFailure) _recordFailure(node.id, viaTcp, why);
    Object? err;
    var reason = '';
    for (final raw in endpoints) {
      final u = Uri.tryParse(raw);
      if (u == null ||
          (u.scheme != 'ws' && u.scheme != 'wss') ||
          u.host.isEmpty) {
        _logOnce(
          'endpoint\x00$raw',
          'node ${node.id}: ignoring direct endpoint "$raw": not a ws or wss URL',
        );
        err ??= FormatException('not a ws or wss URL', raw);
        reason = 'direct endpoint "$raw" is not a ws or wss URL';
        continue;
      }
      try {
        final nc = _plaintext
            ? await _dialPlainEndpoint(node, raw)
            : await _dialEndpoint(node, raw);
        nc.replaces = cur;
        return nc;
      } catch (e) {
        err = e;
        reason = _tcpFailureReason(raw, e);
      }
    }
    if (err != null) {
      _logOnce(
        '${node.id}\x00$err',
        'node ${node.id} direct link unavailable: $err',
      );
      _recordFailure(node.id, viaTcp, reason);
    }
    return null;
  }

  final _entryStore = EntryStore();
  // Last unplaced count that triggered a warning. 0 means no active warning;
  // reset to 0 when the count returns to 0 so a later recurrence is reported again.
  int _lastUnplacedLogged = 0;
  // Latch for the disjoint warning: log on false→true, stay quiet while true,
  // reset to false when the flag clears so a later recurrence is reported again.
  bool _lastDisjointLogged = false;

  /// When set (with a trust store), the client periodically re-pulls the trust
  /// log so mid-session revocations take effect; null disables background re-sync.
  final Duration? trustResyncInterval;

  /// Called with the new chain bytes whenever a background re-sync advances the
  /// verified trust chain, so the caller can persist it. Storage-agnostic.
  final Future<void> Function(Uint8List chain)? onTrustChainAdvance;
  Timer? _resyncTimer;
  bool _resyncInFlight = false;
  bool _resyncPending = false;
  Uint8List? get trustChainBytes => _trust?.chainBytes;
  Uint8List? get trustTip => _trust?.tip;
  List<Uint8List>? get trustSigners => _trust?.signers;

  Uint8List? _supersededBy;
  Uint8List? _supersedingChain;

  /// The successor root, or null. Non-null only when this device's pinned root
  /// was disabled and a different root is served.
  Uint8List? get supersededByGenesis => _supersededBy;

  /// True when a live successor is held. False when superseded but no live root
  /// exists yet.
  bool get canAdoptSupersedingRoot => _supersedingChain != null;

  /// null when there is no trust store or the network is open (not locked);
  /// true when locked-mode enforcement is active.
  bool? get isLocked => (_trust == null || !_trust.locked) ? null : true;

  /// Whether this device's static identity is authorized by the current trust log.
  bool get isAuthorized => _trust?.deviceAuthorized(_static.publicKey) ?? false;

  /// Whether the trust log has been disabled (break-glass).
  bool get isDisabled => _trust?.disabled ?? false;

  /// Whether the client has detected a trust-log equivocation: one or more
  /// nodes reported a tip over its authenticated channel that could not be
  /// reconciled with the client's resolved chain after [_tipMissThreshold]
  /// consecutive pulls. Once set, this flag is never cleared for the lifetime
  /// of the session.
  bool get equivocation => _equivocation;

  @visibleForTesting
  void debugCheckTipConsistency() => _checkTipConsistency();
  @visibleForTesting
  Set<String>? get debugKnownSet => _knownSet;
  @visibleForTesting
  int get debugLastUnplacedLogged => _lastUnplacedLogged;

  late final StreamSubscription<RpcMessage> _sub;
  final _gatewayCtrl = StreamController<RpcMessage>();
  late final RpcClient _gateway;

  final _byChanId = <String, NodeChannel>{};
  final _handshakes = <String, _PendingHandshake>{};
  final _pending = <String, _Pending>{};
  final _events = StreamController<NodeEvent>.broadcast();
  final _nodeOpened = StreamController<String>.broadcast();
  int _nextId = 0;
  bool _closed = false;

  // Each open node, by node id.
  final _nodes = <String, _NodeState>{};
  // Each node's open in progress.
  final _openings = <String, _Opening>{};
  // Completes once connect has loaded the trust log. Before that a TOFU store
  // holds no chain and reads as an open network, so adoption must wait.
  final _trustLoaded = Completer<void>();
  // A transcript subscription or terminal attach on a node, by sub_id or
  // term_id, to its node id. The node keeps it in the link session, which a
  // switch resumes on the new link; the client tracks it to route its calls
  // and to drop it when the node, or its session, is lost.
  final _subs = <String, String>{}; // sub_id -> transcript.subscribe
  final _terms = <String, String>{}; // term_id -> terminal.open
  final _termOpens = <_PendingOpen>{}; // terminal.open calls awaiting a reply
  final _subOpens = <_PendingOpen>{}; // transcript.subscribe awaiting a reply

  // Tip cross-check state (mirrors Go E2EClient tip fields).
  // [_authTip] maps identity-pub hex to the tip each node reported over its
  // authenticated channel (node.identify), refreshed once per sync tick.
  // [_tipMiss] tracks consecutive unreconciled ticks per node; cleared on reconcile.
  // [_everConnected] records identity-pub hex keys for which a channel was
  // successfully opened at any point; used by [_checkTipConsistency] to
  // distinguish "once connected, now offline" (skip stale tip) from "never
  // connected" (still check — legitimate equivocation signal).
  final _authTip = <String, Uint8List>{};
  final _tipMiss = <String, _TipMissState>{};
  final _everConnected = <String>{}; // identity-pub hex; never removed
  bool _equivocation = false;
  Uint8List? _knownSetTip; // caches the known-set key
  Set<String>? _knownSet; // resolved chain entry-hash set for tip checks

  Stream<NodeEvent> get events => _events.stream;

  Set<String> get connectedNodeIds => _nodes.keys.toSet();

  @override
  Stream<String> get nodeOpened => _nodeOpened.stream;

  @override
  Future<List<String>> fanoutNodeIds() => _settledNodeIds();

  @override
  Future<Object?> callNodeById(String nodeId, String method, [Object? params]) =>
      _callNodeDecoded(nodeId, method, params);

  /// Their sessions are not yet loaded.
  Set<String> get openingNodeIds => _openings.keys.toSet();

  /// Lets a fan-out reach the nodes still opening too.
  Future<void> _channelsSettled() =>
      Future.wait([for (final o in _openings.values) o.registered.future]);

  /// Completes once the channels [connect] started have opened or failed.
  @visibleForTesting
  Future<void> get channelsSettled => _channelsSettled();

  /// Every node a fan-out reaches, the ones still opening included.
  Future<List<String>> _settledNodeIds() async {
    await _channelsSettled();
    return _nodes.keys.toList();
  }

  /// Fans out [method] (sessions.list / sessions.refresh) to every connected node,
  /// invoking [onNode] with each node's composited sessions AS THAT NODE RESPONDS
  /// — not gated on the slowest. A node that errors or times out is skipped (its
  /// prior sessions stay in the store). Completes when all nodes have settled.
  Future<void> forEachNodeSessions(
    String method,
    void Function(String nodeId, List<Map<String, dynamic>> sessions) onNode,
  ) async {
    final entries = {..._nodes.keys, ..._openings.keys};
    await Future.wait(
      entries.map((nodeId) async {
        try {
          final r = await _callNodeDecoded(nodeId, method, null);
          final list = r is List ? r : const [];
          final label = _label(nodeId);
          final out = <Map<String, dynamic>>[
            for (final s in list)
              if (s is Map<String, dynamic>) withOriginJson(s, nodeId, label),
          ];
          onNode(nodeId, out);
        } catch (_) {}
      }),
    );
  }

  StreamController<RpcMessage>? _notificationsCtrl;
  StreamSubscription<({String method, Object? params})>? _notificationsSub;
  StreamSubscription<RpcMessage>? _gatewayNotifSub;

  @override
  Stream<RpcMessage> get notifications {
    final existing = _notificationsCtrl;
    if (existing != null) return existing.stream;
    final ctrl = StreamController<RpcMessage>.broadcast();
    _notificationsCtrl = ctrl;
    _notificationsSub = aggregatedEvents.listen(
      (e) => ctrl.add(RpcMessage(method: e.method, params: e.params)),
      onError: ctrl.addError,
    );
    return ctrl.stream;
  }

  /// The per-node notification stream, decoded and (for session.event,
  /// tasks.changed, and terminal.changed) stamped with node origin — the
  /// aggregated view the app consumes.
  Stream<({String method, Object? params})> get aggregatedEvents => events.map((
    e,
  ) {
    Object? params;
    try {
      params = e.cbor
          ? cborToDart(cbor.decode(e.params))
          : jsonDecode(utf8.decode(e.params));
    } catch (_) {
      return (method: e.method, params: null);
    }
    if (e.method == 'session.event' && params is Map<String, dynamic>) {
      final sess = params['session'];
      if (sess is Map<String, dynamic>) {
        params = {
          ...params,
          'session': withOriginJson(sess, e.nodeId, _label(e.nodeId)),
        };
      }
    } else if (e.method == 'tasks.changed' && params is Map<String, dynamic>) {
      final sid = params['session_id'];
      if (sid is String && sid.isNotEmpty) {
        params = {...params, 'session_id': compositeId(e.nodeId, sid)};
      }
    } else if (e.method == 'terminal.changed') {
      params = {'node_id': e.nodeId};
    }
    return (method: e.method, params: params);
  });

  static bool _hasCbor(Object? info) {
    final caps = info is Map ? info['capabilities'] : null;
    return caps is Map && caps['cbor'] == true;
  }

  /// Discovers nodes (nodes.list) and opens an E2E channel to each node that
  /// advertises an identity key. When a genesis hash is configured, pulls and
  /// ingests the trust log first, then skips any node whose identity key is not
  /// authorized (fail-closed: a failed pull leaves prior state in place).
  ///
  /// It returns once the trust log is loaded; the channels keep opening in the
  /// background.
  Future<void> connect() async {
    final serverInfo = _gateway
        .call('server.info')
        .then<Object?>((i) => i, onError: (Object _) => null);
    _serverInfo = serverInfo.then((i) {
      final caps = i is Map ? i['capabilities'] : null;
      _gatewayP2P = caps is Map && caps['p2p'] == true;
    });
    final res = await _gateway.call('nodes.list');
    final nodes = (res is Map ? res['nodes'] : null) as List? ?? const [];
    if (_sendBytes != null) _gatewayCbor = _hasCbor(await serverInfo);
    if (_trust != null) {
      // Rollback anchor: re-verify the last-known-good chain before pulling, so the
      // gateway's chain must be a monotonic extension (a stale/shorter chain is
      // rejected). A tampered/rolled-back stored chain fails verification and is
      // dropped (fail-closed).
      final seed = _initialTrustChain;
      if (seed != null) {
        try {
          await _trust.ingest(seed);
        } catch (_) {
          /* corrupt/rolled-back seed: ignore, fail-closed */
        }
      }
      try {
        await _syncTrustLog(_trust);
      } catch (_) {
        /* keep prior/seeded state (fail-closed) */
      }
    }
    if (!_trustLoaded.isCompleted) _trustLoaded.complete();
    unawaited(_openEligible(nodes));
    final interval = trustResyncInterval;
    if (_trust != null && interval != null && !_closed) {
      _resyncTimer = Timer.periodic(interval, (_) => _kickResync());
    }
  }

  Future<void> _openEligible(List<Object?> nodes) => Future.wait([
    for (final n in nodes)
      if (n is Map<String, dynamic>) _parseNodeDescriptor(n),
  ].where(_eligible).map(_openNode));

  bool get _enforcing {
    final trust = _trust;
    return trust != null && trust.locked && !trust.disabled;
  }

  /// Whether locked-mode nodes will reject this device's channels, as the trust
  /// log does not authorize its identity key.
  bool get _selfUnauthorized =>
      _enforcing && !_trust!.deviceAuthorized(_static.publicKey);

  /// The connect/adopt gate. An offline node (within grace, no live relay peer)
  /// is skipped: relay.open would fail, and it attaches on a later roster update.
  bool _eligible(NodeDescriptor desc) {
    if (!desc.online) return false;
    if (_plaintext) return true;
    if (desc.identityPubKey.isEmpty) return false;
    if (_enforcing &&
        !_trust!.deviceAuthorized(base64.decode(desc.identityPubKey)))
      return false;
    return !_selfUnauthorized || desc.lockDisabled;
  }

  /// Opens a channel to [desc] unless one is open or opening; a second caller
  /// waits for the in-flight open, since a node is registered only once its
  /// handshake finishes. If that open failed (its uplink was replaced
  /// mid-handshake), the waiter opens anew. Mirrors Go openIfEligible.
  Future<void> _openNode(NodeDescriptor desc) async {
    while (true) {
      if (_closed || _nodes.containsKey(desc.id)) return;
      final inflight = _openings[desc.id];
      if (inflight == null) break;
      await inflight.done;
    }
    final o = _openings[desc.id] = _Opening();
    o.done = _doOpenNode(desc, o).whenComplete(() {
      _openings.remove(desc.id);
      if (!o.registered.isCompleted) o.registered.complete();
    });
    await o.done;
  }

  /// Opens a channel to [desc], records it in the roster, and reads its
  /// authenticated tip. A failed open is logged and swallowed so one unreachable
  /// node does not abort the caller (mirrors the Go client).
  Future<void> _doOpenNode(NodeDescriptor desc, _Opening o) async {
    try {
      final nc = await openChannel(desc, abort: o.abort.future);
      final st = _nodes[desc.id] = _NodeState(desc.id, nc, desc);
      // A trust advance during the handshake may have revoked the node.
      if (_closed || !_eligible(desc)) {
        _loseNode(desc.id);
        return;
      }
      _emitPath(desc.id, nc.via);
      o.registered.complete();
      if (!_nodeOpened.isClosed) _nodeOpened.add(desc.id);
      // Record identity pub hex so checkTipConsistency can distinguish
      // "was connected, now offline" from "never connected", then read the
      // node's tip over its authenticated channel (node.identify), declaring
      // cbor there.
      try {
        String? key;
        if (desc.identityPubKey.isNotEmpty) {
          key = hexEncode(base64.decode(desc.identityPubKey));
          _everConnected.add(key);
        }
        st.identifying = true;
        final res = await _callOn(
          nc,
          'node.identify',
          _identifyParams(),
          inline: (r) => _recordResumeToken(nc, r),
        );
        if (res is Map<String, dynamic>) {
          if (key != null) _authTip[key] = _decodeTip(res['tip']);
          nc.cbor = _gatewayCbor && _hasCbor(res);
        }
      } catch (e) {
        developer.log(
          'node ${desc.id} identify failed: $e',
          name: 'e2e',
          level: 900,
        );
      } finally {
        st.identifying = false;
      }
      _startUpgrade(st);
    } catch (e) {
      developer.log(
        'skipping node ${desc.id}: open channel failed: $e',
        name: 'e2e',
        level: 900,
      );
    }
  }

  /// Adopts a node that joined the roster or came back online after [connect].
  /// Applies the same eligibility gate as connect (online, then the trust gate in
  /// e2e mode) and skips a node that is already connected. Mirrors Go
  /// E2EClient.adoptNode.
  Future<void> _adoptNode(NodeDescriptor desc) async {
    await _trustLoaded.future;
    if (_closed || !_eligible(desc)) return;
    // An open node keeps its link and the identity key it was opened with; a
    // later upgrade uses its new endpoints and label.
    final st = _nodes[desc.id];
    if (st != null) {
      final old = st.desc;
      st.desc = desc;
      // New endpoints are worth a retry now rather than on the next tick.
      if (st.link.via == viaGateway &&
          (old.p2p != desc.p2p ||
              !_sameEndpoints(old.p2pEndpoints, desc.p2pEndpoints))) {
        _retryUpgradeNow(st);
      }
    }
    await _openNode(desc);
  }

  static bool _sameEndpoints(List<String> a, List<String> b) {
    final x = a.toSet(), y = b.toSet();
    return x.length == y.length && x.containsAll(y);
  }

  /// [id]'s roster descriptor carrying the identity key its channel was opened
  /// with, while the node is open. The gateway may change the roster's key.
  NodeDescriptor? _openDescriptor(String id) => _nodes[id]?.openDesc;

  /// [id]'s link while the node is open.
  NodeChannel? _linkOf(String id) => _nodes[id]?.link;

  /// [id]'s label while the node is open.
  String? _label(String id) => _nodes[id]?.desc.label;

  /// Forgets a node that left the roster or went offline: drops its channel and
  /// prunes its tip state, so its sessions stop appearing and its stale tip cannot
  /// accumulate equivocation misses. Mirrors Go E2EClient.loseNode.
  void _loseNode(String id, {bool gone = false}) {
    final abort = _openings[id]?.abort;
    if (abort != null && !abort.isCompleted) abort.complete();
    final st = _nodes[id];
    if (st != null) _setLinkFailure(st, null);
    _dropHandles(id, gone: gone);
    _nodes.remove(id);
    st?.close();
    final nc = st?.link;
    final gate = nc?._sess.prior;
    // Input on a later link must not be overtaken by the old link's.
    if (gate != null && !gate.open) gate.old.close();
    if (nc != null) {
      // Closing it fails the calls waiting on it: a reply cannot arrive on a
      // dropped channel, and waiting out the call timeout would also hold up
      // a reopen that waits on an open's node.identify.
      nc.close();
      // A dead link was reported lost already.
      if (!nc._dead) _emitPath(id, '');
    }
    final pub = nc?.identityKey ?? '';
    if (pub.isNotEmpty) {
      try {
        final key = hexEncode(base64.decode(pub));
        _authTip.remove(key);
        _tipMiss.remove(key);
      } catch (_) {}
    }
  }

  /// Forgets [id]'s terminal attaches, subscriptions and opens in flight:
  /// the node, or its session, is lost. Opens a switch still holds are not
  /// sent yet: they go to the node's link once released, or fail when it has
  /// none. Each attach is reported exited as
  /// detached, as the node can no longer report it.
  void _dropHandles(String id, {bool gone = false}) {
    if (!_handlesLost.isClosed) _handlesLost.add((nodeId: id, gone: gone));
    for (final p in [..._termOpens, ..._subOpens]) {
      if (p.nodeId == id && p.nc != null && !p.dropped) {
        p
          ..dropped = true
          ..lost = true;
      }
    }
    _subs.removeWhere((_, n) => n == id);
    final terms = [
      for (final MapEntry(key: term, value: n) in _terms.entries)
        if (n == id) term,
    ];
    for (final term in terms) {
      _terms.remove(term);
      _emit(id, (
        method: 'terminal.exited',
        params: utf8.encode(
          jsonEncode({'term_id': term, 'reason': 'detached'}),
        ),
        cbor: false,
      ));
    }
  }

  /// Re-pulls the trust log and, on a verified advance, persists it (via
  /// [onTrustChainAdvance]) and drops channels to now-unauthorized nodes. Also
  /// runs periodically when [trustResyncInterval] is set; exposed for a manual
  /// refresh and for tests. Errors are swallowed (the current view is kept).
  Future<void> resyncNow() async {
    final trust = _trust;
    if (trust == null || _closed) return;
    final wasUnauthorized = _selfUnauthorized;
    final before = trust.chainBytes;
    try {
      await _syncTrustLog(trust);
    } catch (_) {
      return; // keep the current verified view (fail-closed)
    }
    final after = trust.chainBytes;
    final changed =
        after != null && (before == null || !bytesEqual(before, after));
    if (changed) {
      await onTrustChainAdvance?.call(after);
      _reevaluateChannels();
    }
    // Connect skipped every node while this device was unauthorized.
    if (wasUnauthorized && !_selfUnauthorized && !_closed) {
      try {
        final res = await _gateway.call('nodes.list');
        await _openEligible(
          (res is Map ? res['nodes'] : null) as List? ?? const [],
        );
      } catch (e) {
        developer.log(
          'nodes.list after authorization failed: $e',
          name: 'e2e',
          level: 900,
        );
      }
    }
    // Re-read each node's tip over its authenticated channel, then cross-check
    // those tips against the resolved chain on every successful pull — regardless
    // of whether the chain advanced this tick. Mirrors Go's syncTrustLog which
    // always calls refreshAuthTips + checkTipConsistency.
    await _refreshAuthTips();
    _checkTipConsistency();
  }

  /// Coalesces resync requests: a burst of trust-changed nudges (or a nudge
  /// overlapping the periodic tick) collapses to at most one in-flight run plus
  /// one queued follow-up — mirrors Go's buffered(1) kick consumed by the single
  /// trustSyncLoop, bounding gateway-driven work.
  Future<void> _kickResync() async {
    if (_resyncInFlight) {
      _resyncPending = true;
      return;
    }
    _resyncInFlight = true;
    try {
      do {
        _resyncPending = false;
        await resyncNow();
      } while (_resyncPending && !_closed);
    } finally {
      _resyncInFlight = false;
    }
  }

  /// Calls trustlog.sync, stores returned raw entries, assembles complete
  /// genesis-rooted chains, and ingests each into [trust]. Derives the offer
  /// from the entry store at call time — every retained entry hash is advertised,
  /// so the gateway computes the delta by set subtraction. Throws on RPC error
  /// (caller decides whether to swallow).
  Future<void> _syncTrustLog(TrustStore trust) async {
    // Seed from the verified trust chain first so the offer always reflects
    // what is locally held, including on the first call after a restart.
    final cb = trust.chainBytes;
    if (cb != null) {
      try {
        _entryStore.putAll(chainEntries(cb));
      } catch (_) {}
    }

    final (known, truncated) = _entryStore.hashes();
    final result = await _gateway.call('trustlog.sync', {
      'known': [for (final h in known) base64.encode(h)],
      if (truncated) 'truncated': true,
    });
    final gatewayEntries = <Uint8List>[];
    if (result is Map) {
      final disjoint = result['disjoint'] == true;
      if (disjoint && !_lastDisjointLogged) {
        developer.log(
          'trust log: this device shares no history with the network\'s; '
          'it is likely pinned to a different trust root',
          name: 'e2e',
          level: 900,
        );
      }
      _lastDisjointLogged = disjoint;

      // Decode gateway entries into the merge slice only — store write happens
      // after assembly, so only entries belonging to a complete genesis-rooted
      // chain are ever retained. Mirrors Go syncTrustChains exactly.
      final rawList = result['entries'];
      if (rawList is List) {
        for (final e in rawList) {
          if (e is String && e.isNotEmpty) {
            try {
              gatewayEntries.add(Uint8List.fromList(base64.decode(e)));
            } catch (_) {}
          }
        }
      }
    }

    final merged = <Uint8List>[];
    merged.addAll(gatewayEntries);
    final cb2 = trust.chainBytes;
    if (cb2 != null) {
      try {
        merged.addAll(chainEntries(cb2));
      } catch (_) {}
    }
    merged.addAll(_entryStore.all());

    final (chains, unplaced) = assembleChainsReport(merged);
    final prevUnplaced = _lastUnplacedLogged;
    _lastUnplacedLogged = unplaced;
    if (unplaced > 0 && unplaced != prevUnplaced) {
      developer.log(
        'trust-log sync has $unplaced unplaced entries; gateway may hold an incomplete branch',
        name: 'e2e',
        level: 900,
      );
    }

    var refused = 0;
    for (final chain in chains) {
      List<Uint8List> raw;
      try {
        raw = chainEntries(chain);
      } catch (_) {
        continue;
      }
      final (_, r) = _entryStore.putAll(raw);
      refused += r;
      try {
        await trust.ingest(chain);
      } catch (_) {
        /* bad branch: skip, keep best state so far */
      }
    }
    if (refused > 0) {
      developer.log(
        'trust-log entry store at ceiling; entries refused after assembly: $refused',
        name: 'e2e',
        level: 900,
      );
    }
    _detectSupersession(chains);
  }

  /// Only a device whose own pinned root is disabled looks for a successor,
  /// mirroring the node's detectSupersedingChain. Recomputed every sync
  /// ("observe, not trip") so a second re-lock names the newest root, not a stale
  /// one.
  void _detectSupersession(List<Uint8List> chains) {
    final trust = _trust;
    final own = trust?.genesisHash;
    if (trust == null || !trust.disabled || own == null) {
      _supersededBy = null;
      _supersedingChain = null;
      return;
    }
    final s = detectSupersession(chains, own);
    _supersededBy = s?.genesis;
    _supersedingChain = s?.liveChain;
  }

  /// Adopts the live successor surfaced by [supersededByGenesis], re-pinning the
  /// store to it. Returns false when no live successor is held. Persists the new
  /// anchor and re-evaluates channels.
  Future<bool> adoptSupersedingRoot() async {
    final chain = _supersedingChain;
    final trust = _trust;
    if (chain == null || trust == null) return false;
    await trust.reanchor(chain);
    _supersededBy = null;
    _supersedingChain = null;
    await onTrustChainAdvance?.call(chain);
    _reevaluateChannels();
    return true;
  }

  /// Closes channels to nodes no longer authorized by the current trust log.
  /// A nil/disabled/unlocked store closes nothing (disabled intentionally opens
  /// access). Only closes — never opens newly-authorized nodes. Also prunes tip
  /// state for each dropped node so its stale tip cannot accumulate misses and
  /// false-positive the equivocation flag.
  void _reevaluateChannels() {
    final trust = _trust;
    if (trust == null || !trust.locked || trust.disabled) return;
    final drop = <String>[];
    for (final MapEntry(key: id, value: st) in _nodes.entries) {
      if (st.link.identityKey.isEmpty) continue;
      final pub = base64.decode(st.link.identityKey);
      if (!trust.deviceAuthorized(pub)) drop.add(id);
    }
    for (final id in drop) {
      _loseNode(id);
    }
  }

  /// Aggregating RPC: reproduces the gateway's cross-node aggregation. Mirrors
  /// RpcClient.call's signature so the app can swap transports.
  @override
  Future<Object?> call(String method, [Object? params]) async {
    switch (method) {
      case 'sessions.list':
      case 'sessions.refresh':
        return _fanoutSessions(method, params);
      case 'sessions.historyProjects':
        return _fanoutHistoryProjects(params);
      case 'project.list':
        return _fanoutProjects(params);
      case 'terminal.list':
        return _fanoutTerminals(params);
      case 'transcript.unsubscribe':
        final sub = stringField(params, 'sub_id');
        final p = _subOpens.where((p) => p.id == sub && !p.dropped).lastOrNull;
        if (p != null) return _cancelOpen(p, _subs, method, params);
        return _routeByHandle(_subs, sub, method, params);
    }
    if (terminalAddressed.contains(method) ||
        (method == 'terminal.open' && stringField(params, 'terminal_id') != null)) {
      return _routeByTerminal(method, params);
    }
    if (sessionAddressed.contains(method))
      return _routeBySession(method, params);
    if (workspaceAddressed.contains(method))
      return _routeByWorkspace(method, params);
    if (projectAddressed.contains(method))
      return _routeByProject(method, params);
    if (serverAddressed.contains(method)) {
      return routesToNode(params)
          ? _routeByNode(method, params)
          : _gateway.call(method, params);
    }
    if (nodeAddressed.contains(method)) return _routeByNode(method, params);
    if (terminalHandleAddressed.contains(method)) {
      final term = stringField(params, 'term_id');
      if (method == 'terminal.close' &&
          term != null &&
          !_terms.containsKey(term)) {
        final p = _termOpens
            .where((p) => p.id == term && !p.dropped)
            .lastOrNull;
        if (p != null) return _cancelOpen(p, _terms, method, params);
      }
      return _routeByHandle(_terms, term, method, params);
    }
    if (pushFanoutMethods.contains(method)) return _fanoutPush(method, params);
    return _gateway.call(method, params); // gateway-native passthrough
  }

  /// Cancels the open [p] awaiting its reply: the close is sent after the
  /// open on its link, once the open is sent, so the node closes what it
  /// opens. A link that ended took the open with it, so nothing is sent.
  Future<Object?> _cancelOpen(
    _PendingOpen p,
    Map<String, String> table,
    String method,
    Object? params,
  ) async {
    p.dropped = true;
    if (table[p.id] == p.nodeId) table.remove(p.id);
    final nc = await p.sent.future;
    if (nc == null || nc.isDone) return null;
    return _callOn(nc, method, params);
  }

  /// Calls [method] for [p] on its node's link, counted as an open: it waits
  /// out a link switch in progress, which waits in turn for the opens in
  /// flight. The link is picked and the call counted on it in one
  /// synchronous step, so a switch cannot retire the link before it is sent.
  Future<Object?> _callOpen(
    _PendingOpen p,
    String method,
    Map<String, dynamic> local, {
    void Function(({Uint8List? result, RpcError? error}) r)? inline,
  }) async {
    final nodeId = p.nodeId;
    try {
      while (true) {
        final st = _nodes[nodeId];
        final sw = st?.sw;
        if (sw != null) {
          await sw.released.future;
        } else if (st == null) {
          await _nodeChannel(nodeId);
        } else {
          break;
        }
      }
    } catch (_) {
      p.sent.complete(null);
      rethrow;
    }
    final nc = p.nc = _linkOf(nodeId)!;
    p.sent.complete(nc);
    nc._inflight.begin(_Calls.open);
    try {
      return await _callOn(nc, method, local, inline: inline);
    } finally {
      nc._inflight.end(_Calls.open);
    }
  }

  /// Calls [method] on [nodeId]'s link, waiting for a channel opening to it.
  /// The link is picked and the call counted on it in one synchronous step.
  Future<Object?> _callNodeDecoded(
    String nodeId,
    String method,
    Object? params, {
    void Function(({Uint8List? result, RpcError? error}) r)? inline,
  }) async {
    if (_linkOf(nodeId) == null) await _nodeChannel(nodeId);
    final nc = _linkOf(nodeId);
    if (nc == null) throw StateError('unknown node $nodeId');
    return _callOn(nc, method, params, inline: inline);
  }

  /// [nodeId]'s link, waiting for a channel opening to it to be registered.
  Future<NodeChannel> _nodeChannel(String nodeId) async {
    var nc = _linkOf(nodeId);
    final registering = _openings[nodeId]?.registered.future;
    if (nc == null && registering != null) {
      await registering;
      nc = _linkOf(nodeId);
    }
    if (nc == null) throw StateError('unknown node $nodeId');
    return nc;
  }

  /// Calls [method] on [nc] and decodes the result. [inline] sees the reply
  /// before any later frame on the link.
  Future<Object?> _callOn(
    NodeChannel nc,
    String method,
    Object? params, {
    void Function(({Uint8List? result, RpcError? error}) r)? inline,
  }) async {
    final result = nc.cbor && cborMethods.contains(method)
        ? await _callNodeCbor(nc, method, params, inline: inline)
        : await callNode(
            nc,
            method,
            utf8.encode(jsonEncode(jsonSafe(params))),
            inline: inline,
          );
    if (result.isEmpty) return null;
    return jsonDecode(utf8.decode(result));
  }

  Future<List<dynamic>> _fanoutSessions(String method, Object? params) async {
    final entries = await _settledNodeIds();
    final results = await Future.wait(
      entries.map((nodeId) async {
        try {
          final r = await _callNodeDecoded(nodeId, method, params);
          return (nodeId, r is List ? r : const []);
        } catch (_) {
          return (nodeId, const <dynamic>[]);
        }
      }),
    );
    final merged = <dynamic>[];
    for (final (nodeId, list) in results) {
      final label = _label(nodeId);
      for (final s in list) {
        if (s is Map<String, dynamic>)
          merged.add(withOriginJson(s, nodeId, label));
      }
    }
    return merged;
  }

  Future<List<dynamic>> _fanoutHistoryProjects(Object? params) async {
    final entries = await _settledNodeIds();
    final results = await Future.wait(
      entries.map((nodeId) async {
        try {
          final r = await _callNodeDecoded(
            nodeId,
            'sessions.historyProjects',
            params,
          );
          return (nodeId, r is List ? r : const []);
        } catch (_) {
          return (nodeId, const <dynamic>[]);
        }
      }),
    );
    final all = <Map<String, dynamic>>[];
    for (final (nodeId, list) in results) {
      final label = _label(nodeId);
      for (final p in list) {
        if (p is Map<String, dynamic>)
          all.add({...p, 'node_id': nodeId, 'node_label': label});
      }
    }
    all.sort(
      (a, b) => (b['last_activity'] as String? ?? '').compareTo(
        a['last_activity'] as String? ?? '',
      ),
    );
    return all;
  }

  // Unlike the session fan-out, a failure on every node surfaces, so the drawer
  // can show an error instead of an empty tree. A partial failure lists the
  // failed nodes, so the caller can keep their last good projects.
  Future<Map<String, dynamic>> _fanoutProjects(Object? params) async {
    final entries = await _settledNodeIds();
    final results = await Future.wait(
      entries.map((nodeId) async {
        try {
          final r = await _callNodeDecoded(nodeId, 'project.list', params);
          final list = r is Map ? r['projects'] : null;
          return (nodeId, list is List ? list : const <dynamic>[], null as Object?);
        } catch (e) {
          return (nodeId, const <dynamic>[], e as Object?);
        }
      }),
    );
    final errors = [for (final r in results) if (r.$3 != null) r.$3!];
    if (entries.isNotEmpty && errors.length == entries.length) throw errors.first;
    final merged = <Map<String, dynamic>>[];
    for (final (nodeId, list, _) in results) {
      final label = _label(nodeId);
      for (final p in list) {
        if (p is Map<String, dynamic>)
          merged.add(projectWithOriginJson(p, nodeId, label));
      }
    }
    return {
      'projects': merged,
      'failed_nodes': [for (final r in results) if (r.$3 != null) r.$1],
    };
  }

  Future<Object?> _routeByTerminal(String method, Object? params) async {
    final composite = stringField(params, 'terminal_id');
    if (composite == null) {
      throw RpcError(-32600, '$method requires terminal_id');
    }
    final (nodeId, localId, ok) = splitCompositeId(composite);
    if (!ok) {
      throw RpcError(-32600, 'terminal id is not gateway-qualified: $composite');
    }
    final local = {
      ...(params as Map).cast<String, dynamic>(),
      'terminal_id': localId,
    };
    if (method == 'terminal.open') return _openTerm(nodeId, local);
    return _callNodeDecoded(nodeId, method, local);
  }

  // Ordered by node so the list does not reshuffle between loads.
  Future<Map<String, dynamic>> _fanoutTerminals(Object? params) async {
    final entries = await _settledNodeIds();
    final results = await Future.wait(
      entries.map((nodeId) async {
        try {
          final r = await _callNodeDecoded(nodeId, 'terminal.list', params);
          final list = r is Map ? r['terminals'] : null;
          return (nodeId, list is List ? list : const <dynamic>[], null as Object?);
        } catch (e) {
          // A node older than terminals answers method-not-found: it has none.
          final old = e is RpcError && e.isMethodNotFound;
          return (nodeId, const <dynamic>[], old ? null : e as Object?);
        }
      }),
    );
    final errors = [for (final r in results) if (r.$3 != null) r.$3!];
    if (entries.isNotEmpty && errors.length == entries.length) throw errors.first;
    final merged = <Map<String, dynamic>>[];
    for (final (nodeId, list, _) in results) {
      final label = _label(nodeId);
      for (final t in list) {
        if (t is Map<String, dynamic>) merged.add(terminalWithOriginJson(t, nodeId, label));
      }
    }
    return {
      'terminals': sortByNode(merged, (t) => '${t['node_label'] ?? ''}\u0000${t['node_id']}'),
      'failed_nodes': [for (final r in results) if (r.$3 != null) r.$1],
    };
  }

  Future<Object?> _routeByWorkspace(String method, Object? params) async {
    final composite = stringField(params, 'workspace_id');
    if (composite == null) {
      throw RpcError(-32600, '$method requires workspace_id');
    }
    final (nodeId, localId, ok) = splitCompositeId(composite);
    if (!ok) {
      throw RpcError(-32600, 'workspace id is not gateway-qualified: $composite');
    }
    return _callNodeDecoded(nodeId, method, {
      ...(params as Map).cast<String, dynamic>(),
      'workspace_id': localId,
    });
  }

  Future<Object?> _routeByProject(String method, Object? params) async {
    final composite = stringField(params, 'project_id');
    if (composite == null) {
      throw RpcError(-32600, '$method requires project_id');
    }
    final (nodeId, localId, ok) = splitCompositeId(composite);
    if (!ok) {
      throw RpcError(-32600, 'project id is not gateway-qualified: $composite');
    }
    final res = await _callNodeDecoded(nodeId, method, {
      ...(params as Map).cast<String, dynamic>(),
      'project_id': localId,
    });
    return compositeResult(method, res, nodeId);
  }

  /// Fans out a [pushFanoutMethods] call to every connected node channel.
  /// Succeeds (at-least-one) if any node accepts. For push.test, returns
  /// [pushGoneCode] only when every node reported gone. If no nodes are connected,
  /// falls back to the gateway so a plain-RPC connection still works. The push
  /// controller sends register and setPause to each node itself, to track and
  /// retry each one.
  Future<Object?> _fanoutPush(String method, Object? params) async {
    final nodeIds = await _settledNodeIds();
    if (nodeIds.isEmpty) return _gateway.call(method, params);
    final results = await Future.wait(
      nodeIds.map((nodeId) async {
        try {
          return (
            null as Object?,
            await _callNodeDecoded(nodeId, method, params),
          );
        } on Object catch (e) {
          return (e, null as Object?);
        }
      }),
    );
    Object? lastResult;
    var successCount = 0;
    final errors = <Object>[];
    var goneCount = 0;
    for (final (err, res) in results) {
      if (err == null) {
        successCount++;
        lastResult = res;
      } else {
        errors.add(err);
        if (err is RpcError && err.code == pushGoneCode) goneCount++;
      }
    }
    if (successCount > 0) return lastResult;
    if (method == 'push.test' && goneCount == nodeIds.length) {
      throw const RpcError(pushGoneCode, 'push target gone');
    }
    throw errors.first;
  }

  String? _soleNode() => _nodes.length == 1 ? _nodes.keys.first : null;

  Future<Object?> _routeBySession(String method, Object? params) async {
    final composite = stringField(params, 'session_id');
    if (composite == null) {
      throw RpcError(-32600, '$method requires session_id');
    }
    final (nodeId, localId, ok) = splitCompositeId(composite);
    if (!ok) {
      throw RpcError(-32600, 'session id is not gateway-qualified: $composite');
    }
    final local = rewriteSessionId(params, localId);
    final sub = method == 'transcript.subscribe'
        ? stringField(params, 'sub_id')
        : null;
    if (sub != null && sub.isNotEmpty) return _subscribe(nodeId, sub, local);
    if (method == 'terminal.open') return _openTerm(nodeId, local);
    if (inputMethods.contains(method)) return _callInput(nodeId, method, local);
    return _callNodeDecoded(nodeId, method, local);
  }

  /// Opens a transcript subscription and records it from the reply, before
  /// any later delta. An unsubscribe sent meanwhile goes to the subscribe's
  /// link.
  Future<Object?> _subscribe(
    String nodeId,
    String sub,
    Map<String, dynamic> local,
  ) async {
    final p = _PendingOpen(nodeId, sub);
    _subOpens.add(p);
    try {
      final r = await _callOpen(
        p,
        'transcript.subscribe',
        local,
        inline: (r) {
          if (r.error == null && !p.dropped) _subs[sub] = nodeId;
        },
      );
      if (p.lost) {
        p.settled.complete(_freeHandles(p.nc!, subs: [sub]));
        throw StateError('node $nodeId was lost');
      }
      return r;
    } finally {
      _subOpens.remove(p);
      if (!p.settled.isCompleted) p.settled.complete();
    }
  }

  /// Ends subscriptions [subs] and attaches [terms] on [nc], best effort:
  /// the client dropped them, but the node may still hold them in the
  /// session [nc] carries. Completes once every free has replied.
  Future<void> _freeHandles(
    NodeChannel nc, {
    List<String> subs = const [],
    List<String> terms = const [],
  }) async {
    if (nc.isDone) return;
    await Future.wait([
      for (final (method, params) in [
        for (final id in subs) ('transcript.unsubscribe', {'sub_id': id}),
        for (final id in terms) ('terminal.close', {'term_id': id}),
      ])
        _callOn(nc, method, params).then<void>((_) {}, onError: (Object _) {}),
    ]);
  }

  static Object? _decodeJson(Uint8List b) {
    try {
      return b.isEmpty ? null : jsonDecode(utf8.decode(b));
    } catch (_) {
      return null;
    }
  }

  /// Opens a terminal attach and records it from the reply, before any later
  /// notification for it.
  Future<Object?> _openTerm(String nodeId, Map<String, dynamic> local) async {
    final term = local['term_id'];
    if (term is! String || term.isEmpty) {
      return _callNodeDecoded(nodeId, 'terminal.open', local);
    }
    final p = _PendingOpen(nodeId, term);
    _termOpens.add(p);
    try {
      final r = await _callOpen(
        p,
        'terminal.open',
        local,
        inline: (r) {
          if (r.error == null && !p.dropped) _terms[term] = nodeId;
        },
      );
      if (p.lost) {
        p.settled.complete(_freeHandles(p.nc!, terms: [term]));
        throw StateError('node $nodeId was lost');
      }
      return r;
    } finally {
      _termOpens.remove(p);
      if (!p.settled.isCompleted) p.settled.complete();
    }
  }

  /// Ends the attach a delivered terminal.exited reports.
  void _trackNote(String nodeId, _Note n) {
    if (n.method != 'terminal.exited') return;
    final Object? p;
    try {
      p = n.cbor ? cborToDart(cbor.decode(n.params)) : _decodeJson(n.params);
    } catch (_) {
      return;
    }
    final term = p is Map ? p['term_id'] : null;
    if (term is String && _terms[term] == nodeId) _terms.remove(term);
  }

  Future<Object?> _routeByNode(String method, Object? params) async {
    var nodeId = stringField(params, 'node_id') ?? '';
    if (nodeId.isEmpty) {
      await _channelsSettled();
      nodeId = _soleNode() ?? '';
      if (nodeId.isEmpty) throw RpcError(-32600, '$method requires node_id');
    }
    final result = await _callNodeDecoded(nodeId, method, params);
    if (method == 'terminal.create' && result is Map<String, dynamic>) {
      return terminalWithOriginJson(result, nodeId, _label(nodeId));
    }
    if (compositeResultFields.containsKey(method)) {
      return compositeResult(method, result, nodeId);
    }
    if (method == 'sessions.historySessions' &&
        result is Map<String, dynamic>) {
      final items = result['items'];
      if (items is List) {
        final label = _label(nodeId);
        return {
          ...result,
          'items': [
            for (final it in items)
              if (it is Map<String, dynamic>)
                {...it, 'node_id': nodeId, 'node_label': label}
              else
                it,
          ],
        };
      }
    }
    return result;
  }

  Future<Object?> _routeByHandle(
    Map<String, String> table,
    String? id,
    String method,
    Object? params,
  ) async {
    if (id == null || id.isEmpty) {
      throw RpcError(-32600, '$method requires a handle id');
    }
    final nodeId = table[id];
    if (method == 'transcript.unsubscribe' || method == 'terminal.close') {
      table.remove(id);
    }
    if (nodeId == null) {
      throw RpcError(-32600, '$method: unknown handle $id');
    }
    if (inputMethods.contains(method)) {
      return _callInput(nodeId, method, params);
    }
    if (method == 'terminal.close') return _callClose(nodeId, id, params);
    return _callNodeDecoded(nodeId, method, params);
  }

  /// Calls terminal.close for [termId] on [nodeId]'s link. While the node
  /// resumes the link's session, the close carries the input_seq of the last
  /// input sent for the terminal, so the node closes it only once that input
  /// has finished, also when an earlier link carries it.
  Future<Object?> _callClose(
    String nodeId,
    String termId,
    Object? params,
  ) async {
    if (_linkOf(nodeId) == null) await _nodeChannel(nodeId);
    final nc = _linkOf(nodeId);
    if (nc == null) throw StateError('unknown node $nodeId');
    return _callOn(nc, 'terminal.close', nc._sess.closeParams(termId, params));
  }

  /// Calls input [method] on [nodeId]'s link, numbered with input_seq while
  /// the node resumes the link's session, so the node applies it in the
  /// order it was sent across a link switch too. A session a refused resume
  /// started holds its input at its [_PriorGate]. The link is picked, the
  /// call counted, numbered and written in one synchronous step.
  Future<Object?> _callInput(
    String nodeId,
    String method,
    Object? params,
  ) async {
    // The gate whose turn this call holds.
    _PriorGate? held;
    try {
      while (true) {
        final nc = _linkOf(nodeId);
        if (nc == null) {
          held?.release();
          held = null;
          await _nodeChannel(nodeId);
          continue;
        }
        final gate = nc._sess.prior;
        if (gate != held) {
          held?.release();
          held = null;
          if (gate != null && !gate.tryPass()) {
            await gate.pass();
            held = gate;
            continue;
          }
          held = gate;
        }
        nc._inflight.begin(_Calls.input);
        try {
          final reply = _callOn(
            nc,
            method,
            nc._sess.numberInput(method, params),
          );
          // Written, or failed to be: the next held input may go.
          held?.release();
          held = null;
          return await reply;
        } on TimeoutException {
          // Before the count drops: the gate of a refused resume sees it.
          nc._inputTimedOut = true;
          rethrow;
        } finally {
          nc._inflight.end(_Calls.input);
        }
      }
    } finally {
      held?.release();
    }
  }

  NodeDescriptor _parseNodeDescriptor(Map<String, dynamic> n) {
    final caps = n['capabilities'];
    final eps = n['p2p_endpoints'];
    return NodeDescriptor(
      id: n['id'] as String? ?? '',
      label: n['label'] as String?,
      identityPubKey: n['identity_pubkey'] as String? ?? '',
      online: n['online'] as bool? ?? true,
      lockDisabled: n['lock_disabled'] as bool? ?? false,
      p2p: caps is Map && caps['p2p'] == true,
      p2pEndpoints: eps is List
          ? [
              for (final e in eps)
                if (e is String) e,
            ]
          : const [],
    );
  }

  /// Decodes a node.identify result's `tip` field (base64) into raw bytes.
  /// Returns an empty list when the field is absent or malformed.
  Uint8List _decodeTip(Object? raw) {
    if (raw is String && raw.isNotEmpty) {
      try {
        return Uint8List.fromList(base64.decode(raw));
      } catch (_) {}
    }
    return Uint8List(0);
  }

  /// Handles a gateway-level notification. Filters for [node.event]:
  /// - type [trust-changed]: pulls the trust log promptly (mirrors Go's kick →
  ///   syncTrustLog nudge).
  /// - type [online] or [added]: adopts the node so a node that was offline at
  ///   connect, or that reconnected, gets a channel and its sessions appear.
  /// - type [offline] or [removed]: drops the node's channel and tip state so its
  ///   sessions stop appearing and its stale tip cannot accumulate misses.
  /// Mirrors Go E2EClient.onPeerNotify.
  void _onGatewayNotification(RpcMessage msg) {
    final params = msg.params;
    if (msg.method == 'relay.closed') {
      final chanId = params is Map ? params['chan_id'] : null;
      if (chanId is String) _onRelayClosed(chanId);
      return;
    }
    if (msg.method != 'node.event') return;
    if (params is! Map<String, dynamic>) return;
    final evType = params['type'];
    if (evType == 'trust-changed') {
      unawaited(_kickResync());
      return;
    }
    final nodeJson = params['node'];
    if (nodeJson is! Map<String, dynamic>) return;
    final desc = _parseNodeDescriptor(nodeJson);
    // Surface the roster change to the app so views bound to the node list (e.g.
    // the settings screen) refresh without waiting for a reconnect.
    // updated: the node's descriptor changed (p2p endpoints) after it
    // connected; adoption refreshes an open node and opens one that is not.
    if (evType == 'online' || evType == 'added' || evType == 'updated') {
      // News of the node: a retry toward a better link starts over from the
      // first wait.
      if (evType != 'added') _nodes[desc.id]?.run?.reset();
      // Off the read loop: adoptNode calls the gateway and awaits msg2, both of
      // which are answered on this very stream. Surface only once the channel is
      // open, so a reload on this event already reaches the new node.
      unawaited(_adoptNode(desc).whenComplete(() => _surface(msg)));
    } else if (evType == 'offline' || evType == 'removed') {
      _loseNode(desc.id, gone: evType == 'removed');
      _surface(msg);
    }
  }

  /// Surfaces [msg] to the app, unless no one listens or the stream is closed.
  void _surface(RpcMessage msg) {
    final ctrl = _notificationsCtrl;
    if (ctrl != null && !ctrl.isClosed) ctrl.add(msg);
  }

  /// Handles the gateway dropping one of this client's relay channels: its
  /// node uplink was replaced, or the channel overflowed or failed a write. A
  /// handshake on it fails now instead of at [handshakeTimeout], and a relay
  /// that is still the node's link is lost. Either way the node is reopened:
  /// it did not leave the roster, and nothing else reports a dropped channel.
  /// Any other relay (a standby, or one a switch is retiring) is closed, so its
  /// calls fail now; the node keeps its link. The gateway released the
  /// channel, so it is not released again. A chan id this client already
  /// forgot is ignored. Mirrors Go E2EClient.onRelayClosed.
  void _onRelayClosed(String chanId) {
    final NodeDescriptor? desc;
    final pending = _handshakes[chanId];
    if (pending != null) {
      if (pending.link != _gatewayLink) return;
      // Removed so the open sees the drop, even after msg2, and does not
      // release a channel the gateway already released.
      _handshakes.remove(chanId);
      if (!pending.msg2.isCompleted) {
        pending.msg2.completeError(StateError(_droppedMidHandshake));
      }
      desc = _nodes.containsKey(pending.node.id) ? null : pending.node;
    } else {
      final nc = _byChanId[chanId];
      if (nc == null || nc.via != viaGateway) return;
      // Forgotten first, so its close does not release it on the gateway.
      _byChanId.remove(chanId);
      final st = _nodes[nc.nodeId];
      if (st != null && st.link == nc) {
        desc = st.desc;
        _loseNode(nc.nodeId);
      } else {
        desc = null;
        nc.close();
      }
    }
    if (desc != null) unawaited(_reopenDropped(desc));
  }

  /// Reopen backoff after a relay.closed. A full relay queue means this client
  /// is not draining the node, and each reopen replays the node's whole
  /// snapshot, so reopening at once on every drop can feed the next overflow.
  static const _droppedMidHandshake =
      'channel closed by the gateway during handshake';

  static const reopenBackoffMin = Duration(seconds: 1);
  static const reopenBackoffMax = Duration(seconds: 30);

  /// A channel up this long resets the reopen backoff.
  static const reopenBackoffReset = Duration(seconds: 30);

  // node id -> when its last reopen after a relay.closed ran, and its delay.
  final _reopens = <String, ({DateTime at, Duration delay})>{};

  /// How long to wait before reopening [nodeId] after a relay.closed at [now].
  /// The first drop reopens at once. A drop within [reopenBackoffReset] of the
  /// last reopen (the channel did not stay up) waits [reopenBackoffMin], then
  /// twice as long each time, up to [reopenBackoffMax]. Mirrors Go
  /// E2EClient.reopenDelay.
  @visibleForTesting
  Duration reopenDelay(String nodeId, DateTime now) {
    final last = _reopens[nodeId];
    var delay = Duration.zero;
    if (last != null && now.difference(last.at) < reopenBackoffReset) {
      delay = Duration(
        microseconds: (last.delay * 2).inMicroseconds.clamp(
          reopenBackoffMin.inMicroseconds,
          reopenBackoffMax.inMicroseconds,
        ),
      );
    }
    _reopens[nodeId] = (at: now.add(delay), delay: delay);
    return delay;
  }

  /// Reopens [desc] after a relay.closed, once its backoff passes. If the failed
  /// handshake has not returned yet, this waits for it and opens anew. The app
  /// gets an online node.event once the channel is back, as for a roster online
  /// event: anything the node announced while the channel was down is lost, so
  /// views bound to it reload.
  Future<void> _reopenDropped(NodeDescriptor desc) async {
    final delay = reopenDelay(desc.id, DateTime.now());
    if (delay > Duration.zero) await Future<void>.delayed(delay);
    if (_closed) return;
    await _adoptNode(desc);
    if (!_nodes.containsKey(desc.id)) return;
    _surface(
      RpcMessage(
        method: 'node.event',
        params: {'type': 'online', 'node': desc.toJson()},
      ),
    );
  }

  /// Re-reads each connected node's trust-log tip over its authenticated Noise
  /// channel (node.identify) and records it in [_authTip]. The tip is bound to the
  /// trust-log-authorized identity, unlike the forgeable gateway roster; it is the
  /// only source the equivocation check trusts. A node that fails to answer is
  /// logged and left on its previously-known tip. Mirrors Go E2EClient.refreshAuthTips.
  Future<void> _refreshAuthTips() async {
    final targets = <(String, String)>[]; // (nodeId, identity-pub hex)
    for (final MapEntry(key: nodeId, value: st) in _nodes.entries) {
      if (st.link.identityKey.isEmpty) continue;
      try {
        targets.add((nodeId, hexEncode(base64.decode(st.link.identityKey))));
      } catch (_) {}
    }
    await Future.wait(
      targets.map((tg) async {
        try {
          final res = await _callNodeDecoded(tg.$1, 'node.identify', null);
          if (res is Map<String, dynamic>)
            _authTip[tg.$2] = _decodeTip(res['tip']);
        } catch (e) {
          developer.log(
            'node ${tg.$1} identify (tip refresh) failed: $e',
            name: 'e2e',
            level: 900,
          );
        }
      }),
    );
  }

  /// Cross-checks each connected node's authenticated tip against the current
  /// resolved trust-log chain. Mirrors Go E2EClient.checkTipConsistency:
  /// a tip not present in the client's linear chain history is tracked per-node;
  /// if the same unreconciled tip persists for [_tipMissThreshold] consecutive
  /// ticks, [_equivocation] is set. Tips for nodes that WERE connected (in
  /// [_everConnected]) but are no longer connected are skipped — a legitimate
  /// fork that orphans an offline node's cached tip must not accumulate misses
  /// and false-positive the flag. Nodes that reported a tip but were NEVER
  /// connected are still checked. No-op when the trust store is absent or the
  /// chain is empty.
  void _checkTipConsistency() {
    final trust = _trust;
    if (trust == null) return;
    final chainBytes = trust.chainBytes;
    if (chainBytes == null || chainBytes.isEmpty) return;
    if (_authTip.isEmpty)
      return; // no tips yet: skip the chain parse/hash entirely
    final tip = trust.tip;
    var known = _knownSet;
    if (known == null ||
        tip == null ||
        !bytesEqual(tip, _knownSetTip ?? const [])) {
      List<Entry> entries;
      try {
        entries = unmarshalChain(chainBytes);
      } catch (_) {
        return; // parse failure: be lenient rather than false-positive
      }
      if (entries.isEmpty) return;
      known = <String>{};
      for (final e in entries) {
        known.add(hexEncode(hashEntry(e)));
      }
      _knownSet = known;
      _knownSetTip = tip == null ? null : Uint8List.fromList(tip);
    }
    final connected = <String>{};
    for (final st in _nodes.values) {
      if (st.link.identityKey.isEmpty) continue;
      try {
        connected.add(hexEncode(base64.decode(st.link.identityKey)));
      } catch (_) {}
    }
    for (final entry in _authTip.entries) {
      final key = entry.key;
      final tipBytes = entry.value;
      if (_everConnected.contains(key) && !connected.contains(key)) continue;
      if (tipBytes.isEmpty) {
        _tipMiss.remove(key); // no tip yet: clear any prior miss
        continue;
      }
      if (known.contains(hexEncode(tipBytes))) {
        _tipMiss.remove(key); // tip reconciled: reset miss streak
        continue;
      }
      var ms = _tipMiss[key];
      if (ms == null || !bytesEqual(ms.tip, tipBytes)) {
        ms = _TipMissState(tip: Uint8List.fromList(tipBytes), misses: 1);
        _tipMiss[key] = ms;
      } else {
        ms.misses++;
      }
      if (ms.misses >= _tipMissThreshold && !_equivocation) {
        developer.log(
          'equivocation detected — node tip diverges from resolved chain: key=$key tip=${hexEncode(tipBytes)}',
          name: 'e2e',
          level: 900, // WARNING
        );
        _equivocation = true;
      }
    }
  }

  /// Opens a relay channel to [node]. A [standby] channel holds its
  /// notifications until a switch makes it the node's link. When [abort]
  /// completes first, the handshake fails and the channel is released on the
  /// gateway.
  Future<NodeChannel> openChannel(
    NodeDescriptor node, {
    bool standby = false,
    Future<void>? abort,
  }) async {
    final res = await _gateway
        .call('relay.open', {'node_id': node.id})
        .timeout(handshakeTimeout);
    final chanId = (res as Map)['chan_id'] as String;
    if (_plaintext) {
      return _relayChannel(
        node.id,
        chanId,
        Channel.plain(chanId),
        standby,
        node.identityPubKey,
      );
    }
    final pub = base64.decode(node.identityPubKey);
    final (hs, msg1) = await HandshakeState.initiate(
      staticKey: _static,
      remoteStatic: pub,
      prologue: channelPrologue(node.id, chanId),
    );
    final pending = _PendingHandshake(node, _gatewayLink);
    final hc = pending.msg2;
    _handshakes[chanId] = pending;
    abort?.then((_) {
      if (!hc.isCompleted) {
        hc.completeError(StateError('node went offline during handshake'));
      }
    });
    _send('${utf8.decode(marshalHandshakeFrame(chanId, msg1))}\n');
    final Uint8List msg2;
    try {
      msg2 = await hc.future.timeout(handshakeTimeout);
      if (_handshakes[chanId] != pending) {
        throw StateError(_droppedMidHandshake);
      }
    } catch (_) {
      // Release the abandoned channel on the gateway; best effort. A channel
      // the gateway dropped is no longer in [_handshakes] and needs no release.
      if (!_closed && _handshakes[chanId] == pending) {
        _gateway.call('relay.close', {'chan_id': chanId}).ignore();
      }
      rethrow;
    } finally {
      _handshakes.remove(chanId);
    }
    return _relayChannel(
      node.id,
      chanId,
      Channel.noise(chanId, hs.finish(msg2)),
      standby,
      node.identityPubKey,
    );
  }

  NodeChannel _relayChannel(
    String nodeId,
    String chanId,
    Channel channel,
    bool standby,
    String identityKey,
  ) {
    late final NodeChannel nc;
    nc = NodeChannel._(
      nodeId,
      chanId,
      channel,
      via: viaGateway,
      identityKey: identityKey,
      link: _gatewayLink,
      send: _send,
      sendBytes: _sendBytes,
      holding: standby,
      onClose: () {
        // A relay the gateway dropped is already forgotten: no release.
        final released = _byChanId[chanId] != nc;
        _unregister(nc);
        if (_closed || released) return;
        unawaited(
          _gateway
              .call('relay.close', {'chan_id': chanId})
              .catchError((Object _) => null),
        );
      },
    );
    _byChanId[chanId] = nc;
    return nc;
  }

  /// Removes [nc] from the maps and fails the calls waiting on it.
  void _unregister(NodeChannel nc) {
    if (_byChanId[nc.chanId] == nc) _byChanId.remove(nc.chanId);
    final st = _nodes[nc.nodeId];
    if (st != null && st.link == nc) {
      _nodes.remove(nc.nodeId);
      st.close();
    }
    _failPending(nc, StateError('channel to ${nc.nodeId} closed'));
  }

  void _failPending(NodeChannel nc, Object err) {
    final ids = [
      for (final e in _pending.entries)
        if (e.value.nc == nc) e.key,
    ];
    for (final id in ids) {
      final c = _removePending(id)!.c;
      if (!c.isCompleted) c.completeError(err);
    }
  }

  _Pending? _removePending(String id) {
    final p = _pending.remove(id);
    p?.nc._inflight.end(_Calls.all);
    return p;
  }

  Duration callTimeoutFor(String method) => switch (method) {
    'server.upgrade' => upgradeCallTimeout,
    // An image of up to 8 MiB on a slow uplink.
    'file.upload' => const Duration(minutes: 2),
    _ => callTimeout,
  };

  Future<Uint8List> callNode(
    NodeChannel nc,
    String method,
    List<int> params, {
    void Function(({Uint8List? result, RpcError? error}) r)? inline,
  }) => _call(
    method,
    nc,
    (id) => nc._sendRequest(id, method, params),
    inline: inline,
  );

  Future<Uint8List> _callNodeCbor(
    NodeChannel nc,
    String method,
    Object? params, {
    void Function(({Uint8List? result, RpcError? error}) r)? inline,
  }) {
    final body = Uint8List.fromList(cbor.encode(params));
    return _call(method, nc, (id) {
      nc.sendCbor(nc.channel.sealRequestCbor(id, method, nc.nodeId, body));
    }, inline: inline);
  }

  /// Registers a pending reply on [nc] for a fresh request id, then sends the
  /// sealed request via [send]; the reply resolves to the raw result JSON
  /// bytes. [inline] sees the reply before any later frame on the link.
  Future<Uint8List> _call(
    String method,
    NodeChannel nc,
    void Function(int id) send, {
    void Function(({Uint8List? result, RpcError? error}) r)? inline,
  }) {
    if (_closed) return Future.error(StateError('client closed'));
    if (nc.isDone) {
      return Future.error(StateError('channel to ${nc.nodeId} closed'));
    }
    final idn = ++_nextId;
    final id = idn.toString();
    final c = Completer<Uint8List>();
    _pending[id] = (c: c, nc: nc, inline: inline);
    nc._inflight.begin(_Calls.all);
    send(idn);
    return c.future.timeout(
      callTimeoutFor(method),
      onTimeout: () {
        _removePending(id);
        throw TimeoutException('callNode $method timed out');
      },
    );
  }

  void _onMessage(RpcMessage m) {
    final route = m.route;
    if (route is Map && route['chan_id'] is String) {
      _onRelay(m, route['chan_id'] as String, _gatewayLink);
    } else {
      if (!_gatewayCtrl.isClosed) _gatewayCtrl.add(m);
    }
  }

  /// Handles a channel frame that arrived on [link]; a frame for a channel on
  /// another link is dropped.
  void _onRelay(RpcMessage m, String chanId, Object link) {
    if (m.method == methodE2EHandshake) {
      final h = _handshakes[chanId];
      if (h != null && h.link == link && !h.msg2.isCompleted) {
        try {
          h.msg2.complete(handshakeFromFrame(RelayFrame.fromMessage(m)));
        } catch (_) {
          /* malformed handshake: leave pending -> openChannel times out */
        }
      }
      return;
    }
    final nc = _byChanId[chanId];
    if (nc == null || nc._link != link || nc.isDone) return;
    final f = RelayFrame.fromMessage(m);
    if (m.id != null && m.method == null) {
      final p = _pending[m.id];
      if (p == null || p.nc != nc || p.c.isCompleted) {
        // A late reply (its call timed out) is opened and discarded, so the
        // channel's nonces stay in step.
        try {
          nc.channel.openResponse(f);
        } catch (_) {}
        return;
      }
      final ({Uint8List? result, RpcError? error}) r;
      try {
        r = nc.channel.openResponse(f);
      } catch (_) {
        // injected/garbage or desynced frame: drop it, keep the pending slot so
        // the genuine reply (which decrypts at the still-unadvanced nonce) resolves.
        return;
      }
      _removePending(m.id!);
      _resolve(p, r);
    } else if (m.method != null && m.id == null) {
      final Uint8List params;
      try {
        // Opened even when dropped, so the channel's nonces stay in step.
        params = nc.channel.openParams(f);
      } catch (_) {
        return;
      }
      _deliverNote(nc, (
        method: m.method!,
        params: params,
        cbor: f.cbor,
      ), f.route?.seq ?? 0);
    }
  }

  /// Completes the call [p], already removed, with its reply [r]; [p]'s
  /// inline hook sees it first.
  void _resolve(_Pending p, ({Uint8List? result, RpcError? error}) r) {
    p.inline?.call(r);
    if (r.error != null) {
      p.c.completeError(r.error!);
    } else {
      p.c.complete(r.result!); // non-null on the non-error path
    }
  }

  /// Delivers a notification arriving on [nc] when it is the next of [nc]'s
  /// session, numbered [seq]; a standby link holds it instead, and a retired
  /// link delivers nothing. Before identify returns a token the node numbers
  /// notifications without sending the number, so each one counts. A
  /// duplicate is dropped; a gap, or an unnumbered one once numbered, means
  /// the session lost notifications, so the node's handles take the
  /// node-loss path.
  void _deliverNote(NodeChannel nc, _Note n, int seq) {
    if (nc._retired) return;
    final s = nc._sess;
    if (seq == 0 && s.token.isEmpty) {
      s.lastSeq++;
    } else if (seq != 0 && seq <= s.lastSeq) {
      return;
    } else if (seq != s.lastSeq + 1) {
      _sessionGap(nc, n.method, seq);
      return;
    } else {
      s.lastSeq = seq;
    }
    if (!nc._hold.on) {
      _emitFrom(nc, n);
    } else if (nc._hold.add(n, maxHeldBytes)) {
      scheduleMicrotask(() => unawaited(_holdOverflowed(nc)));
    }
  }

  /// Handles a link that held more notifications than it may: what it
  /// dropped is lost, and the link's session with it. The node's link is
  /// lost and the node opened again; a standby link is dropped, and its
  /// switch with it.
  Future<void> _holdOverflowed(NodeChannel nc) async {
    final hook = beforeHoldOverflowed;
    if (hook != null) await hook();
    // A settle meanwhile cancelled the overflow.
    if (!nc._hold.takeOverflow()) return;
    // A link whose session a resume moved on still lost it.
    final cur = _linkOf(nc.nodeId);
    if (cur == null || cur._sess != nc._sess) {
      developer.log(
        'node ${nc.nodeId}: too many notifications held on a link no '
        'longer carrying the node\'s session; dropping it',
        name: 'e2e',
        level: 900,
      );
      nc.close();
      return;
    }
    developer.log(
      'node ${nc.nodeId}: too many notifications held; reopening the node',
      name: 'e2e',
      level: 900,
    );
    _reopenNode(nc.nodeId);
  }

  /// Takes the node-loss path for the handles of [nc]'s session, which
  /// skipped notifications: [method] arrived numbered [seq] (0: unnumbered).
  /// The node's sessions are listed again, as after a refused resume. The
  /// node still holds the handles, so they are ended on [nc].
  void _sessionGap(NodeChannel nc, String method, int seq) {
    final s = nc._sess;
    _logOnce(
      'seq\x00${nc.nodeId}',
      seq == 0
          ? 'node ${nc.nodeId}: $method arrived without a sequence number; '
                'dropping its terminals and subscriptions'
          : 'node ${nc.nodeId}: $method arrived as #$seq, expected '
                '#${s.lastSeq + 1}; dropping its terminals and subscriptions',
    );
    if (seq > 0) s.lastSeq = seq;
    final id = nc.nodeId;
    final st = _nodes[id];
    if (st == null || st.link != nc) return;
    final subs = [
      for (final MapEntry(key: sub, value: n) in _subs.entries)
        if (n == id) sub,
    ];
    final terms = [
      for (final MapEntry(key: term, value: n) in _terms.entries)
        if (n == id) term,
    ];
    final inFlight = [
      for (final p in [..._termOpens, ..._subOpens])
        if (p.nodeId == id && p.nc != null && !p.dropped) p,
    ];
    _dropHandles(id);
    // The list brings the sessions back, and a resubscribe under a freed id
    // with them: every free goes first, the ones opens in flight send when
    // they reply too. Until the list replies [nc] holds its notifications,
    // as a session event would bring a session back as well.
    final g = st.gap = _NodeGap(st.gap);
    g.hold(nc, nc._hold.begin());
    unawaited(_recoverGap(st, nc, g, subs, terms, inFlight));
  }

  /// Ends the handles [g] dropped on [nc], the link the gap came on, and once
  /// they and every earlier gap's have been freed lists the node's sessions,
  /// while [g] is still the node's latest gap. The list goes on the node's
  /// link by then: [nc], or the link a switch resumed [nc]'s session on. A
  /// node lost or opened afresh meanwhile is not listed.
  Future<void> _recoverGap(
    _NodeState st,
    NodeChannel nc,
    _NodeGap g,
    List<String> subs,
    List<String> terms,
    List<_PendingOpen> inFlight,
  ) async {
    final id = nc.nodeId;
    try {
      await _freeHandles(nc, subs: subs, terms: terms);
      for (final p in inFlight) {
        await p.settled.future;
      }
      await g.prev?.freed.future;
      g.prev = null;
      g.freed.complete();
      // A switch in progress may still move the session: the list goes on
      // the link it settles on.
      for (var sw = st.sw; sw != null; sw = st.sw) {
        await sw.released.future;
      }
      if (st.gap != g) return;
      final cur = st.link;
      if (!g.holders.any((h) => h.nc._sess == cur._sess)) {
        _endGap(st, g, listed: false);
        return;
      }
      try {
        await callNode(
          cur,
          'sessions.list',
          utf8.encode('null'),
          inline: (r) {
            if (st.gap != g) return;
            final result = r.result;
            // A node lost meanwhile is not brought back.
            final ok =
                r.error == null &&
                result != null &&
                _linkOf(id) == cur &&
                _reconcileSessions(id, result);
            _endGap(st, g, listed: ok);
          },
        );
      } catch (e) {
        developer.log(
          'node $id: sessions.list to reconcile failed: $e',
          name: 'e2e',
          level: 900,
        );
        _endGap(st, g, listed: false);
      }
    } finally {
      if (!g.freed.isCompleted) g.freed.complete();
      g.done.complete();
    }
  }

  /// Ends [g]'s holds while [g] is still the latest gap of [st]'s node. A
  /// link carrying the session of the node's link delivers what it held,
  /// without the session events a list covered when [listed]; any other link
  /// drops it.
  void _endGap(_NodeState st, _NodeGap g, {required bool listed}) {
    if (st.gap != g) return;
    st.gap = null;
    final sess = st.link._sess;
    for (final h in g.holders) {
      if (h.nc._sess == sess) {
        _releaseHeld(h.nc, h.gen, skipSessions: listed);
      } else {
        h.nc._hold.end(h.gen);
      }
    }
    _surfaceListsStale(st.id);
  }

  /// Tells the app that [id]'s notifications were lost: the sessions are
  /// reconciled, but the project, terminal and message changes among them
  /// are not, so views reload, as for an online node.event. It goes after
  /// what the lost notifications' recovery delivered. Mirrors Go
  /// E2EClient.emitListsStale.
  void _surfaceListsStale(String id) {
    final st = _nodes[id];
    if (st == null) return;
    _surface(
      RpcMessage(
        method: 'node.event',
        params: {'type': 'online', 'node': st.desc.toJson()},
      ),
    );
  }

  /// Completes once [id] has no seq gap recovering.
  Future<void> _gapsRecovered(String id) async {
    for (var g = _nodes[id]?.gap; g != null; g = _nodes[id]?.gap) {
      await g.done.future;
    }
  }

  /// Hands a notification from [nc] to the event stream. A session event
  /// from a link not carrying the session of the node's link is dropped: a
  /// lost node or a replaced session cannot bring a session back.
  void _emitFrom(NodeChannel nc, _Note n) {
    if (n.method == 'session.event') {
      final cur = _linkOf(nc.nodeId);
      if (cur == null || cur._sess != nc._sess) return;
    }
    _emit(nc.nodeId, n);
  }

  /// Hands a notification from [nodeId] to the event stream.
  void _emit(String nodeId, _Note n) {
    if (_events.isClosed) return;
    _trackNote(nodeId, n);
    _events.add((
      method: n.method,
      params: n.params,
      nodeId: nodeId,
      cbor: n.cbor,
    ));
  }

  /// Records the resume token in [nc]'s identify reply, before any later
  /// frame, so notifications after it are checked for seq.
  void _recordResumeToken(
    NodeChannel nc,
    ({Uint8List? result, RpcError? error}) r,
  ) {
    final result = r.result;
    if (r.error != null || result == null) return;
    final res = _decodeJson(result);
    final token = res is Map ? res['resume_token'] : null;
    if (token is! String || token.isEmpty) return;
    nc._sess.token = token;
  }

  /// Ends every link. Each open node is reported as having none.
  void _closeLinks() {
    final states = [..._nodes.values];
    final chans = {for (final st in states) st.link, ..._byChanId.values};
    _nodes.clear();
    for (final st in states) {
      st.close();
      if (!st.link._dead) _emitPath(st.id, '');
    }
    for (final nc in chans) {
      nc.close();
    }
    if (!_paths.isClosed) _paths.close();
    if (!_reconciles.isClosed) _reconciles.close();
    if (!_handlesLost.isClosed) _handlesLost.close();
    if (!_linkFailureChanges.isClosed) _linkFailureChanges.close();
  }

  void _onDone() {
    if (_closed) return;
    _closed = true;
    _closeLinks();
    _gateway.close();
    if (!_gatewayCtrl.isClosed) _gatewayCtrl.close();
    _failAll(StateError('gateway link closed'));
    if (!_events.isClosed) _events.close();
    if (!_nodeOpened.isClosed) _nodeOpened.close();
  }

  void _failAll(Object e) {
    for (final c in [
      for (final h in _handshakes.values) h.msg2,
      for (final p in _pending.values) p.c,
    ]) {
      if (!c.isCompleted) c.completeError(e);
    }
    _handshakes.clear();
    for (final p in _pending.values) {
      p.nc._inflight.end(_Calls.all);
    }
    _pending.clear();
  }

  Future<void>? _closing;

  /// Ends the client's sessions on its node links, best effort, and tears
  /// down the gateway connection.
  @override
  Future<void> close() => _closing ??= _close();

  /// Sends channel.end on every node link, so the nodes tear down terminals
  /// and subscriptions now rather than after the grace period. It waits at
  /// most [sessionEndTimeout] in all.
  Future<void> _endSessions() async {
    final chans = {
      for (final st in _nodes.values) st.link,
      ..._byChanId.values,
    };
    await Future.wait([
      for (final nc in chans)
        if (!nc.isDone)
          _callOn(
            nc,
            'channel.end',
            null,
          ).then<void>((_) {}, onError: (Object _) {}),
    ]).timeout(sessionEndTimeout, onTimeout: () => const []);
  }

  Future<void> _close() async {
    if (_closed) return;
    await _endSessions();
    if (_closed) return;
    _closed = true;
    if (!_trustLoaded.isCompleted) _trustLoaded.complete();
    _resyncTimer?.cancel();
    _closeLinks();
    await _sub.cancel();
    await _gatewayNotifSub?.cancel();
    _gateway.close();
    if (!_gatewayCtrl.isClosed) await _gatewayCtrl.close();
    _failAll(StateError('client closed'));
    if (!_events.isClosed) await _events.close();
    if (!_nodeOpened.isClosed) await _nodeOpened.close();
    await _notificationsSub?.cancel();
    final ctrl = _notificationsCtrl;
    if (ctrl != null && !ctrl.isClosed) await ctrl.close();
  }
}
