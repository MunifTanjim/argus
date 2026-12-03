part of 'e2e_client.dart';

/// The link a node's channel travels on.
const viaGateway = 'gateway';
const viaTcp = 'tcp';
const viaSsh = 'ssh';

/// Dials a direct endpoint (a ws/wss URL) within [timeout], following no
/// redirects.
typedef DirectDialer = Future<RpcLink> Function(String url, Duration timeout);

/// A node's link: [via] is `gateway`, `tcp` or `ssh`, or empty when the node
/// lost its link.
typedef NodePath = ({String nodeId, String via});

/// A node's sessions from `sessions.list` on its new link after a switch,
/// stamped with node origin. They replace the node's sessions in the view.
typedef NodeSessions = ({String nodeId, List<Map<String, dynamic>> sessions});

/// Why a node is not on a direct link: [kind] is `tcp` or `ssh`; [reason] says
/// what failed, worded for the user.
typedef LinkFailure = ({String kind, String reason});

/// A failed direct dial, worded for the user.
class _DialError implements Exception {
  const _DialError(this.reason);
  final String reason;

  @override
  String toString() => reason;
}

/// [nodeId] names the node expected on a direct link, and in E2EE [pub] is the
/// identity key it was authenticated with; [res] is the link's node.identify
/// result.
void _checkIdentify(Object? res, String where, String nodeId, String? pub) {
  final m = res is Map ? res : const {};
  final got = m['id'];
  if (got != nodeId) {
    throw _DialError('$where served node "$got", expected "$nodeId"');
  }
  if (pub != null && m['identity_pubkey'] != pub) {
    throw _DialError(
      '$where served node "$nodeId" with an identity key other than the one '
      'it was authenticated with',
    );
  }
}

final _rng = Random.secure();

Uint8List _randomBytes(int n) =>
    Uint8List.fromList([for (var i = 0; i < n; i++) _rng.nextInt(256)]);

/// hex(SHA-256(token)), the value nodes know a client token by.
String hashToken(String token) =>
    hexEncode(SHA256Digest().process(Uint8List.fromList(utf8.encode(token))));

String _p2pHmac(String tokenHash, String msg) {
  final key = hexDecode(tokenHash);
  if (key.isEmpty) throw ArgumentError('token hash is not hex');
  final mac = HMac(SHA256Digest(), 64)..init(KeyParameter(key));
  return hexEncode(mac.process(Uint8List.fromList(utf8.encode(msg))));
}

/// The client's proof of a token hash in plaintext direct admission.
String p2pTag(String tokenHash, String nonce) =>
    _p2pHmac(tokenHash, 'client|$nonce');

/// The node's proof of the same hash, bound to its id and the channel.
String p2pMac(String tokenHash, String nodeId, String chanId, String nonce) =>
    _p2pHmac(tokenHash, 'node|$nodeId|$chanId|$nonce');

/// "p" and 16 lowercase hex digits.
String newDirectChanId() => 'p${newHexId()}';

bool _constantTimeEquals(String a, String b) {
  final x = utf8.encode(a), y = utf8.encode(b);
  if (x.length != y.length) return false;
  var d = 0;
  for (var i = 0; i < x.length; i++) {
    d |= x[i] ^ y[i];
  }
  return d == 0;
}

/// One direct connection to a node: it carries a single channel's frames and
/// answers the node's direct requests. Keepalive closes it when a ping goes
/// unanswered.
class DirectLink {
  DirectLink(this._raw) {
    _sub = _raw.incoming.listen(
      _onMessage,
      onError: (Object _) => close(),
      onDone: close,
      cancelOnError: false,
    );
    _keepalive = Timer.periodic(E2EClient.p2pKeepaliveInterval, (_) => _ping());
  }

  final RpcLink _raw;
  late final StreamSubscription<RpcMessage> _sub;
  late final Timer _keepalive;

  /// Receives the channel frames, by chan id.
  void Function(RpcMessage m, String chanId)? onRelay;

  final _pending = <String, Completer<Object?>>{};
  final _done = Completer<void>();
  int _nextId = 0;
  int _fails = 0;
  bool _pinging = false;

  /// Completes once the link is closed, from either side.
  Future<void> get done => _done.future;
  bool get isClosed => _done.isCompleted;

  void sendLine(String line) {
    if (!isClosed) _raw.send(line);
  }

  void sendBytes(Uint8List framed) {
    if (!isClosed) _raw.sendBytes(framed);
  }

  /// A direct JSON-RPC request to the node (not on the channel).
  Future<Object?> call(String method, [Object? params, Duration? timeout]) {
    if (isClosed) return Future.error(StateError('direct link closed'));
    final id = 'd${++_nextId}';
    final c = Completer<Object?>();
    _pending[id] = c;
    _raw.send(encodeRequest(id, method, params));
    if (timeout == null) return c.future;
    return c.future.timeout(
      timeout,
      onTimeout: () {
        _pending.remove(id);
        throw TimeoutException('direct $method timed out');
      },
    );
  }

  void _onMessage(RpcMessage m) {
    final route = m.route;
    if (route is Map && route['chan_id'] is String) {
      onRelay?.call(m, route['chan_id'] as String);
    } else if (m.id != null && m.method != null) {
      _serve(m);
    } else if (m.isResponse) {
      final c = _pending.remove(m.id);
      if (c == null) return;
      if (m.error != null) {
        c.completeError(m.error!);
      } else {
        c.complete(m.result);
      }
    }
  }

  /// Answers ping; any other request (node.identify during plaintext
  /// admission) gets method-not-found at once, so the node does not wait.
  void _serve(RpcMessage m) {
    final id = int.tryParse(m.id!) ?? m.id;
    sendLine(
      '${jsonEncode({
        'jsonrpc': '2.0',
        'id': id,
        if (m.method == 'ping') 'result': null else 'error': {'code': -32601, 'message': 'method not found: ${m.method}'},
      })}\n',
    );
  }

  Future<void> _ping() async {
    if (_pinging || isClosed) return;
    _pinging = true;
    try {
      await call('ping', null, E2EClient.p2pKeepaliveTimeout);
      _fails = 0;
    } on RpcError {
      _fails = 0; // an error reply still proves the node is there
    } catch (_) {
      if (++_fails >= E2EClient.p2pKeepaliveFailures) close();
    } finally {
      _pinging = false;
    }
  }

  void close() {
    if (_done.isCompleted) return;
    _done.complete();
    _keepalive.cancel();
    unawaited(_sub.cancel());
    final err = StateError('direct link closed');
    for (final c in _pending.values) {
      if (!c.isCompleted) c.completeError(err);
    }
    _pending.clear();
    unawaited(_raw.close().catchError((Object _) {}));
  }
}

/// The background upgrade of relay nodes to direct links. Mirrors the Go
/// client's p2p.go.
extension _P2P on E2EClient {
  void _emitPath(String nodeId, String via) {
    if (!_paths.isClosed) _paths.add((nodeId: nodeId, via: via));
  }

  /// Records why [nodeId] is not on a direct link, while it is on the relay.
  void _recordFailure(String nodeId, String kind, String reason) {
    if (_byNodeId[nodeId]?.via != viaGateway) return;
    _setLinkFailure(nodeId, (kind: kind, reason: reason));
  }

  void _logOnce(String key, String message) {
    if (_p2pWarned.add(key)) {
      developer.log(message, name: 'e2e', level: 900);
    }
  }

  /// Runs [nodeId]'s upgrade loop unless one is running.
  void _startUpgrade(String nodeId) {
    if (_closed ||
        (_directDialer == null && !_sshEnabled) ||
        _upgrading.containsKey(nodeId) ||
        _byNodeId[nodeId] == null) {
      return;
    }
    final run = Object();
    _upgrading[nodeId] = run;
    unawaited(_upgradeLoop(nodeId, run));
  }

  /// The node's descriptor while [run] is its upgrade and the node is open.
  NodeDescriptor? _upgradeTarget(String id, Object run) {
    if (_upgrading[id] != run) return null;
    if (_closed || _byNodeId[id] == null) {
      _upgrading.remove(id);
      return null;
    }
    return _openDescriptor(id);
  }

  /// Moves a relay node to a direct link, retrying every [p2pRetryInterval]
  /// (or at once on [retryUpgradesNow]) while it stays on the relay, and
  /// falls back to the relay when the direct link drops. Ends once the node
  /// is lost.
  Future<void> _upgradeLoop(String id, Object run) async {
    await _serverInfo;
    // SSH needs no p2p capability on the gateway.
    if (!_gatewayP2P && !_sshEnabled) {
      _upgrading.remove(id);
      final desc = _openDescriptor(id);
      final why = desc == null ? null : _directEndpoints(desc).$2;
      if (why != null) _recordFailure(id, viaTcp, why);
      return;
    }
    while (true) {
      final desc = _upgradeTarget(id, run);
      if (desc == null) return;
      final gen = _wakeGen;
      final direct = await _tryUpgrade(desc);
      // A retry asked for during an attempt that succeeded is moot.
      if (direct != null) _retryAgain.remove(id);
      if (direct != null && !await _holdDirect(desc, direct, gen)) {
        if (_upgrading[id] == run) _upgrading.remove(id);
        return;
      }
      if (_upgradeTarget(id, run) == null) return;
      final again = _retryAgain.remove(id);
      if (gen == _wakeGen && !again) await _waitRetry(id);
    }
  }

  /// Waits [p2pRetryInterval], a wake, or [until], whichever comes first.
  Future<void> _waitRetry(String id, {Future<void>? until}) async {
    final c = Completer<void>();
    _upgradeWake[id] = c;
    until?.then((_) {
      if (!c.isCompleted) c.complete();
    });
    final t = Timer(E2EClient.p2pRetryInterval, () {
      if (!c.isCompleted) c.complete();
    });
    await c.future;
    t.cancel();
    if (_upgradeWake[id] == c) _upgradeWake.remove(id);
  }

  /// Retries [id]'s upgrade now: wakes its loop, or has a running attempt
  /// followed by another.
  void _retryUpgradeNow(String id) {
    final wake = _upgradeWake.remove(id);
    if (wake != null) {
      if (!wake.isCompleted) wake.complete();
    } else if (_upgrading.containsKey(id)) {
      _retryAgain.add(id);
    } else {
      _startUpgrade(id);
    }
  }

  void _wakeUpgrades() {
    for (final c in _upgradeWake.values.toList()) {
      if (!c.isCompleted) c.complete();
    }
    _upgradeWake.clear();
  }

  /// SSH if configured for the node, then TCP direct.
  Future<NodeChannel?> _tryUpgrade(NodeDescriptor desc) async {
    final ssh = await _trySsh(desc);
    if (ssh != null) return ssh;
    // A failed SSH attempt's reason is kept over why tcp cannot be tried.
    final direct = await dialTcp(
      desc,
      keepFailure: _sshTargetFor(desc) != null,
    );
    if (direct == null) return null;
    return await _swapLink(desc.id, direct) ? direct : null;
  }

  /// The direct endpoints of [desc] while it may be dialed: on the relay, the
  /// gateway and the node both p2p-capable, and a key (E2EE) or a token
  /// (plaintext) to be admitted with.
  /// The reason is set when a tcp attempt is expected but impossible; it is
  /// null when tcp is off or the node is not on the relay. Mirrors Go
  /// p2pEligible.
  (List<String>, String?) _directEndpoints(NodeDescriptor desc) {
    final cur = _byNodeId[desc.id];
    if (_closed ||
        _directDialer == null ||
        cur == null ||
        cur.via != viaGateway) {
      return (const [], null);
    }
    final String? why = switch (desc) {
      _ when !_gatewayP2P => 'the gateway does not support direct links',
      _ when !desc.p2p => 'the node does not support direct links',
      // A plaintext node is admitted by the token instead of a key.
      _ when _plaintext && (_p2pToken ?? '').isEmpty =>
        'no gateway token to present to the node',
      _ when !_plaintext && desc.identityPubKey.isEmpty =>
        'the node has no identity key',
      _ when desc.p2pEndpoints.isEmpty =>
        'the node announces no direct endpoints',
      _ => null,
    };
    return why == null ? (desc.p2pEndpoints, null) : (const <String>[], why);
  }

  /// Waits for [direct] to end. While it is a tcp link and the node has an SSH
  /// destination, SSH is retried on the retry cadence and on a wake (one
  /// since [gen] included) and replaces it, as SSH is preferred. A remote
  /// drop falls back to the relay; a link closed by the client (roster,
  /// trust, close) does not. Reports whether the upgrade loop goes on.
  Future<bool> _holdDirect(
    NodeDescriptor desc,
    NodeChannel link,
    int gen,
  ) async {
    var direct = link;
    while (direct.via == viaTcp &&
        _sshTargetFor(_openDescriptor(desc.id) ?? desc) != null) {
      if (gen == _wakeGen) await _waitRetry(desc.id, until: direct.done);
      gen = _wakeGen;
      if (_closed || direct.isDone || _byNodeId[desc.id] != direct) break;
      final ssh = await _trySsh(_openDescriptor(desc.id) ?? desc);
      if (ssh != null) direct = ssh;
    }
    await direct.done;
    if (_closed) return false;
    if (_byNodeId[desc.id] != direct) return true;
    try {
      await _fallBack(desc, direct);
    } catch (e) {
      developer.log(
        'node ${desc.id} direct link dropped and the relay failed: $e',
        name: 'e2e',
        level: 900,
      );
      // A roster event that landed meanwhile has already accounted for it.
      if (_byNodeId[desc.id] == direct) _loseNode(desc.id);
    }
    return true;
  }

  /// Opens a relay channel to [desc] and switches the node onto it from the
  /// dead link [direct].
  Future<void> _fallBack(NodeDescriptor desc, NodeChannel direct) async {
    final relay = await openChannel(desc, standby: true);
    relay.replaces = direct;
    final Object? res;
    try {
      res = await _identify(relay);
    } catch (_) {
      relay.close();
      rethrow;
    }
    relay.cbor = _gatewayCbor && E2EClient._hasCbor(res);
    _recordTip(desc, res);
    if (!await _swapLink(desc.id, relay)) {
      throw StateError('node ${desc.id} is no longer open');
    }
  }

  /// Identifies the node on [nc], declaring cbor support when [cbor] is set.
  Future<Object?> _identify(NodeChannel nc, {bool cbor = true}) async {
    final r = await callNode(
      nc,
      'node.identify',
      utf8.encode(
        jsonEncode({
          if (cbor) 'capabilities': {'cbor': true},
        }),
      ),
    );
    return r.isEmpty ? null : jsonDecode(utf8.decode(r));
  }

  void _recordTip(NodeDescriptor desc, Object? res) {
    if (res is! Map<String, dynamic> || desc.identityPubKey.isEmpty) return;
    try {
      _authTip[hexEncode(base64.decode(desc.identityPubKey))] = _decodeTip(
        res['tip'],
      );
    } catch (_) {}
  }

  Future<DirectLink> _connectDirect(String url) async {
    try {
      return await _dialLink(
        _directDialer!(url, handshakeTimeout),
        (l) => l.close(),
        (l) => l,
      );
    } on TimeoutException {
      throw _DialError(
        'connecting to $url timed out; check the tailnet ACL and the port',
      );
    } catch (e) {
      throw _DialError('cannot reach $url: $e');
    }
  }

  /// Words a failed dial of [url] for the user.
  String _tcpFailureReason(String url, Object e) => switch (e) {
    _DialError() => e.reason,
    TimeoutException() =>
      'handshake with $url timed out; check the tailnet ACL and the port',
    _ => '$url: $e',
  };

  /// Awaits [dial] within [handshakeTimeout] and wraps the connection, via
  /// [wrap], in a [DirectLink] that routes relay frames to the client.
  Future<DirectLink> _dialLink<T>(
    Future<T> dial,
    FutureOr<void> Function(T) close,
    RpcLink Function(T) wrap,
  ) async {
    final T conn;
    try {
      conn = await dial.timeout(handshakeTimeout);
    } on TimeoutException {
      // A connection that completes after the deadline is closed.
      unawaited(dial.then(close, onError: (Object _) {}));
      rethrow;
    }
    final link = DirectLink(wrap(conn));
    link.onRelay = (m, chanId) => _onRelay(m, chanId, link);
    return link;
  }

  /// Registers a standby channel on [link]. Its close drops the connection
  /// and removes it from the client's maps; a remote drop fails its calls at
  /// once but leaves it registered for [_holdDirect] to replace.
  NodeChannel _directChannel(
    String nodeId,
    String chanId,
    Channel channel,
    DirectLink link, {
    required String identityKey,
    String via = viaTcp,
  }) {
    late final NodeChannel nc;
    nc = NodeChannel._(
      nodeId,
      chanId,
      channel,
      via: via,
      identityKey: identityKey,
      link: link,
      send: link.sendLine,
      sendBytes: link.sendBytes,
      routeNotes: false,
      onClose: () {
        _unregister(nc);
        link.close();
      },
    );
    _byChanId[chanId] = nc;
    unawaited(
      link.done.then((_) {
        nc._end();
        _failPending(nc, StateError('direct link to $nodeId closed'));
      }),
    );
    return nc;
  }

  /// Connects to [url], runs the Noise handshake on a fresh direct channel and
  /// identifies the node, pinned to the identity key in [desc]: the one the
  /// node's open channel was authenticated with. The node is not switched onto
  /// it.
  Future<NodeChannel> _dialEndpoint(NodeDescriptor desc, String url) async {
    final chanId = newDirectChanId();
    final (hs, msg1) = await HandshakeState.initiate(
      staticKey: _static,
      remoteStatic: base64.decode(desc.identityPubKey),
      prologue: channelPrologue(desc.id, chanId),
    );
    final link = await _connectDirect(url);
    NodeChannel? nc;
    try {
      if (_closed) throw StateError('client closed');
      final hc = Completer<Uint8List>();
      _handshakes[chanId] = (link: link, c: hc);
      link.sendLine('${utf8.decode(marshalHandshakeFrame(chanId, msg1))}\n');
      final Uint8List msg2;
      try {
        msg2 = await Future.any([
          hc.future,
          link.done.then<Uint8List>(
            (_) => throw StateError('direct link closed'),
          ),
        ]).timeout(handshakeTimeout);
      } finally {
        _handshakes.remove(chanId);
      }
      nc = _directChannel(
        desc.id,
        chanId,
        Channel.noise(chanId, hs.finish(msg2)),
        link,
        identityKey: desc.identityPubKey,
      );
      final res = await _identify(nc);
      _checkIdentify(res, 'endpoint $url', desc.id, desc.identityPubKey);
      // No gateway on this link: the node's declaration alone decides CBOR.
      nc.cbor = E2EClient._hasCbor(res);
      _recordTip(desc, res);
      return nc;
    } catch (_) {
      nc?.close();
      link.close();
      rethrow;
    }
  }

  /// Connects to [url] and admits the client with its token, which is written
  /// only after the node proved it holds the token's hash. The hash itself is
  /// never sent. The node is not switched onto the new link.
  Future<NodeChannel> _dialPlainEndpoint(
    NodeDescriptor desc,
    String url,
  ) async {
    final token = _p2pToken!;
    final chanId = newDirectChanId();
    final nonce = base64.encode(_randomBytes(32));
    final hash = hashToken(token);
    final tag = p2pTag(hash, nonce);
    final want = p2pMac(hash, desc.id, chanId, nonce);
    final link = await _connectDirect(url);
    NodeChannel? nc;
    try {
      if (_closed) throw StateError('client closed');
      final chal = await link.call('token.challenge', {
        'chan_id': chanId,
        'nonce': nonce,
        'tag': tag,
      }, handshakeTimeout);
      final mac = chal is Map ? chal['mac'] : null;
      if (mac is! String || !_constantTimeEquals(mac, want)) {
        throw _DialError(
          'endpoint $url did not prove it is node "${desc.id}" of this gateway',
        );
      }
      await link.call('token.present', {
        'chan_id': chanId,
        'token': token,
      }, handshakeTimeout);
      if (_closed) throw StateError('client closed');
      nc = _directChannel(
        desc.id,
        chanId,
        Channel.plain(chanId),
        link,
        identityKey: desc.identityPubKey,
      );
      // The node creates its side of the channel on the first channel frame.
      final res = await _identify(nc);
      _checkIdentify(res, 'endpoint $url', desc.id, null);
      nc.cbor = E2EClient._hasCbor(res);
      return nc;
    } catch (_) {
      nc?.close();
      link.close();
      rethrow;
    }
  }

  /// Makes [next] the node's link, only while [next.replaces] still is: a
  /// node lost and reopened meanwhile keeps its new channel. The old link
  /// stops delivering notifications at once (replies to its pending calls
  /// still route) and closes once those settle or [switchSettleTimeout]
  /// passes. Terminal attaches are opened again on [next] first, holding their
  /// input meanwhile (an open still awaiting its reply on the old link is
  /// opened again once it lands); then the node's sessions are reconciled from
  /// sessions.list on [next] and its subscriptions opened again, before the
  /// path change is reported.
  Future<bool> _swapLink(String nodeId, NodeChannel next) async {
    final old = _byNodeId[nodeId];
    if (_closed || old == null || old != next.replaces) {
      next.close();
      return false;
    }
    _byNodeId[nodeId] = next;
    _linkChanged(nodeId);
    next.replaces = null; // retired links must not stay reachable
    old.routeNotes = false;
    unawaited(_retire(old));
    if (next.via != viaGateway) _setLinkFailure(nodeId, null);
    // Marked before any await, so input sent from now on waits for its attach.
    final replays = <String, ({_Handle h, Completer<bool> c})>{};
    for (final MapEntry(key: term, value: h) in _terms.entries) {
      if (h.nodeId != nodeId || h.open == null) continue;
      final c = Completer<bool>();
      // A reattach left waiting by a dead link is taken over by this one.
      final prev = h.replay;
      h.replay = c;
      if (prev != null && !prev.isCompleted) prev.complete(false);
      replays[term] = (h: h, c: c);
    }
    await _replayTerminals(nodeId, next, replays);

    // The reply is handled before any later frame on the link: notifications
    // before it are covered by the list and stay dropped, later ones are
    // delivered.
    try {
      await _call(
        'sessions.list',
        next,
        (id) => next.send(
          next.channel.sealRequestFrame(
            id,
            'sessions.list',
            nodeId,
            utf8.encode('null'),
          ),
        ),
        inline: (r) {
          next.routeNotes = true;
          final result = r.result;
          if (result != null) _reconcileSessions(nodeId, result);
        },
      );
    } catch (e) {
      next.routeNotes = true;
      developer.log(
        'node $nodeId: sessions.list after switch failed: $e',
        name: 'e2e',
        level: 900,
      );
    }
    await _replaySubs(nodeId, next);
    // A node lost during the list has already been reported with an empty via.
    // A link that dropped meanwhile is never reported: its fallback is.
    if (_byNodeId[nodeId] == next && !next.isDone) {
      _emitPath(nodeId, next.via);
    }
    return true;
  }

  void _reconcileSessions(String nodeId, Uint8List result) {
    final Object? list;
    try {
      list = result.isEmpty ? const [] : jsonDecode(utf8.decode(result));
    } catch (_) {
      return;
    }
    if (list is! List || _reconciles.isClosed) return;
    final label = _roster[nodeId]?.label;
    _reconciles.add((
      nodeId: nodeId,
      sessions: [
        for (final s in list)
          if (s is Map<String, dynamic>) withOriginJson(s, nodeId, label),
      ],
    ));
  }

  /// Opens [nodeId]'s terminal attaches in [replays] again on [next], its new
  /// link, one by one.
  Future<void> _replayTerminals(
    String nodeId,
    NodeChannel next,
    Map<String, ({_Handle h, Completer<bool> c})> replays,
  ) async {
    for (final MapEntry(key: term, value: (:h, :c)) in replays.entries) {
      await _reattach(nodeId, next, term, h, c);
    }
    // Terminal changes during the switch were dropped with the old link.
    _emitNote(nodeId, 'terminal.changed', utf8.encode('{}'));
  }

  /// Opens [term]'s attach [h] again on [next] and releases its held input
  /// through [c] once the open settles: sent on success, dropped on failure. A
  /// failed open is logged; the handle stays for the next switch or the
  /// caller's own resync. When [next] ended before the reply and is still the
  /// node's link, the input keeps waiting for the replay on the fallback.
  Future<void> _reattach(
    String nodeId,
    NodeChannel next,
    String term,
    _Handle h,
    Completer<bool> c,
  ) async {
    var ok = false;
    var died = false;
    try {
      final open = h.open;
      if (open == null || _terms[term] != h) return;
      try {
        await _callOn(next, 'terminal.open', open);
      } catch (e) {
        died = _linkDied(next, e);
        rethrow;
      }
      ok = true;
      // Closed meanwhile, possibly before the replay reached the node. The id
      // may be open again: an attach recorded since, or an open awaiting its
      // reply on [next], is the newer one's, and a close would end it.
      if (_terms.containsKey(term)) return;
      if (_termOpens.any((p) => p.id == term && p.nc == next)) return;
      await _callOn(next, 'terminal.close', {'term_id': term});
    } catch (e) {
      developer.log(
        'node $nodeId: reattach $term after switch failed: $e',
        name: 'e2e',
        level: 900,
      );
    } finally {
      final wait =
          died &&
          h.replay == c &&
          _terms[term] == h &&
          _byNodeId[nodeId] == next;
      if (!wait) {
        if (h.replay == c) h.replay = null;
        if (!c.isCompleted) c.complete(ok);
      }
    }
  }

  /// Waits while [term]'s attach is opened again on a new link. False when
  /// that failed, so the caller's input is dropped.
  /// Only the handle the input is for counts: one closed and reopened under
  /// the same id is not held by the old one's replay.
  Future<bool> _awaitReplay(String term) async {
    final h = _terms[term];
    while (true) {
      final c = h?.replay;
      if (h == null || c == null || _terms[term] != h) return true;
      final ok = await c.future;
      if (_terms[term] != h) return true; // closed, or reopened meanwhile
      // A later switch replays it again: wait for that one.
      final again = h.replay;
      if (again != null && again != c) continue;
      return ok;
    }
  }

  /// Opens [nodeId]'s subscriptions again on [next], its new link.
  Future<void> _replaySubs(String nodeId, NodeChannel next) async {
    for (final MapEntry(key: sub, value: h) in _subs.entries.toList()) {
      if (h.nodeId == nodeId) await _resubscribe(nodeId, next, sub, h);
    }
  }

  /// Opens subscription [h] again on [next] unless it was already opened
  /// there. Its catch-up is delivered as a delta, so the caller sees no gap. A
  /// failed open is logged; the handle stays for the next switch or the
  /// caller's own resync.
  Future<void> _resubscribe(
    String nodeId,
    NodeChannel next,
    String sub,
    _Handle h,
  ) async {
    final open = h.open;
    if (open == null || _subs[sub] != h || h.nc == next) return;
    h.nc = next;
    final have = h.have;
    try {
      await _callOn(
        next,
        'transcript.subscribe',
        {...open, 'have_entries': have},
        inline: (r) {
          final result = r.result;
          if (result == null || _subs[sub] != h) return;
          final total = _deltaTotal(E2EClient._decodeJson(result), have);
          if (total != null) h.have = total;
          _emitNote(nodeId, 'transcript.delta', result);
        },
      );
      // Unsubscribed meanwhile, possibly before the replay reached the node.
      // A handle reopened under the same id is the caller's; leave it.
      if (!_subs.containsKey(sub)) {
        await _callOn(next, 'transcript.unsubscribe', {'sub_id': sub});
      }
    } catch (e) {
      developer.log(
        'node $nodeId: resubscribe $sub after switch failed: $e',
        name: 'e2e',
        level: 900,
      );
    }
  }

  void _emitNote(String nodeId, String method, Uint8List params) {
    if (_events.isClosed) return;
    _events.add((method: method, params: params, nodeId: nodeId, cbor: false));
  }

  /// Closes a replaced link once its pending calls settle, or after
  /// [switchSettleTimeout].
  Future<void> _retire(NodeChannel nc) async {
    if (!nc.isDone && nc._calls > 0) {
      final drained = nc._drained = Completer<void>();
      await Future.any([
        drained.future,
        nc.done,
      ]).timeout(E2EClient.switchSettleTimeout, onTimeout: () {});
    }
    nc.close();
  }
}
