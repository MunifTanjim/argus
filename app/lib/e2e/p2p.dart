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

/// A node's sessions from `sessions.list` after a switch whose resume
/// failed, or after its link lost notifications, stamped with node origin.
/// They replace the node's sessions in the view.
typedef NodeSessions = ({String nodeId, List<Map<String, dynamic>> sessions});

/// A node whose handles were dropped; [gone] when it left the roster.
typedef NodeLoss = ({String nodeId, bool gone});

/// Why a node is not on a direct link: [kind] is `tcp` or `ssh`; [reason] says
/// what failed, worded for the user. [hostKey] is the SSH host key the user
/// did not trust, as `host:port fingerprint`, when that is the reason.
typedef LinkFailure = ({String kind, String reason, String? hostKey});

/// A retry wait that doubles from [base] up to [max].
@visibleForTesting
class RetryBackoff {
  RetryBackoff(this.base, this.max);

  final Duration base;
  final Duration max;
  Duration _cur = Duration.zero;

  /// The wait before the next retry; the one after is doubled.
  Duration next() {
    if (_cur == Duration.zero) _cur = base;
    final d = _cur;
    final doubled = _cur * 2;
    _cur = doubled > max ? max : doubled;
    return d;
  }

  /// Makes the next wait [base] again.
  void restart() => _cur = Duration.zero;
}

/// One node's upgrade loop. Losing the node stops its run, so a loop left
/// over from before the loss stops instead of acting on the node's next
/// channel.
class _UpgradeRun {
  /// Retries while on the relay.
  final wait = RetryBackoff(E2EClient.p2pRetryInterval, E2EClient.p2pRetryMax);

  /// SSH retries while on tcp: a new one for each tcp link held.
  RetryBackoff? sshWait;

  /// Restarts the wait in progress from its new delay.
  void Function()? _rearm;

  /// Ends the wait in progress at once.
  Completer<void>? _wake;

  /// Set when a retry was asked for while no wait was in progress: the loop
  /// runs one more attempt instead of waiting.
  bool retryAgain = false;

  /// Starts both waits over from the first delay.
  void reset() {
    wait.restart();
    sshWait?.restart();
    _rearm?.call();
  }

  /// Ends the wait in progress, and reports whether there was one.
  bool wake() {
    final c = _wake;
    _wake = null;
    if (c == null) return false;
    if (!c.isCompleted) c.complete();
    return true;
  }

  /// Ends the run: a wait in progress ends, and the loop finds the run is
  /// no longer its node's.
  void stop() {
    retryAgain = false;
    wake();
  }
}

/// Where a node's upgrade loop is.
enum _Upgrade {
  /// On the relay, with an attempt at a direct link due.
  attempt,

  /// On the relay after an attempt, waiting to retry.
  relay,

  /// On a direct link until it ends; while it is tcp, SSH is retried.
  direct,

  /// The direct link ended: the node is moved back onto the relay.
  dead,
}

/// Ends whichever retry wait is running when a future completes, and every
/// later one at once. It listens to the future once, however many waits it
/// cuts.
class _WaitCut {
  _WaitCut(Future<void> future) {
    future.then((_) {
      _fired = true;
      _wait?.call();
    });
  }

  bool _fired = false;

  /// Ends the running wait; null between waits.
  void Function()? _wait;
}

/// node.identify params on a node link: [cbor] declares CBOR support; resume
/// is always declared.
Map<String, Object?> _identifyParams({bool cbor = true}) => {
  'capabilities': {if (cbor) 'cbor': true, 'resume': true},
};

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
  void _recordFailure(
    String nodeId,
    String kind,
    String reason, {
    String? hostKey,
  }) {
    final st = _nodes[nodeId];
    if (st == null || st.link.via != viaGateway) return;
    _setLinkFailure(st, (kind: kind, reason: reason, hostKey: hostKey));
  }

  void _logOnce(String key, String message) {
    if (_p2pWarned.add(key)) {
      developer.log(message, name: 'e2e', level: 900);
    }
  }

  /// Runs [st]'s upgrade loop unless one is running. A node still
  /// identifying on the relay starts its loop once identify replies.
  void _startUpgrade(_NodeState st) {
    if (_closed ||
        (_directDialer == null && !_sshEnabled) ||
        st.run != null ||
        st.identifying ||
        _nodes[st.id] != st) {
      return;
    }
    final run = st.run = _UpgradeRun();
    unawaited(_upgradeLoop(st, run));
  }

  /// The node's descriptor while [run] is the upgrade of [st], the node's
  /// state.
  NodeDescriptor? _upgradeTarget(_NodeState st, _UpgradeRun run) {
    if (st.run != run || _nodes[st.id] != st) return null;
    if (_closed) {
      st.run = null;
      return null;
    }
    return st.openDesc;
  }

  /// Ends [run], [st]'s upgrade, while it is still the node's.
  void _endUpgrade(_NodeState st, _UpgradeRun run) {
    if (st.run == run) st.run = null;
  }

  /// Moves a relay node to a direct link, retrying with backoff (or at once on
  /// [retryUpgradesNow]) while it stays on the relay, and falls back to the
  /// relay when the direct link drops. Ends once the node is lost. Each state
  /// keeps its own backoff: [_UpgradeRun.wait] on the relay,
  /// [_UpgradeRun.sshWait] on tcp, and a fallback backoff while dead.
  Future<void> _upgradeLoop(_NodeState st, _UpgradeRun run) async {
    final id = st.id;
    await _serverInfo;
    // SSH needs no p2p capability on the gateway.
    if (!_gatewayP2P && !_sshEnabled) {
      _endUpgrade(st, run);
      final desc = _openDescriptor(id);
      final why = desc == null ? null : _directEndpoints(desc).$2;
      if (why != null) _recordFailure(id, viaTcp, why);
      return;
    }
    var state = _Upgrade.attempt;
    // The node as the latest attempt found it, and the direct link it got.
    late NodeDescriptor desc;
    late NodeChannel link;
    // Ends the SSH retry wait when the tcp link ends.
    late _WaitCut cut;
    late RetryBackoff fallbackWait;
    String? logged;
    // [_wakeGen] as of the latest attempt, and of the latest SSH retry on
    // tcp: a wake since then skips the next wait.
    var gen = 0, sshGen = 0;
    void toRelay() {
      run.wait.restart();
      state = _Upgrade.relay;
    }

    while (true) {
      switch (state) {
        case _Upgrade.attempt:
          final target = _upgradeTarget(st, run);
          if (target == null) return;
          desc = target;
          gen = _wakeGen;
          final direct = await _tryUpgrade(desc, run);
          if (direct == null) {
            state = _Upgrade.relay;
            break;
          }
          // A retry asked for during an attempt that succeeded is moot.
          run.retryAgain = false;
          link = direct;
          sshGen = gen;
          run.sshWait = RetryBackoff(
            E2EClient.p2pRetryInterval,
            E2EClient.p2pRetryMax,
          );
          cut = _WaitCut(direct.done);
          state = _Upgrade.direct;
        case _Upgrade.relay:
          if (_upgradeTarget(st, run) == null) return;
          final again = run.retryAgain;
          run.retryAgain = false;
          if (gen == _wakeGen && !again) await _waitRetry(run, run.wait);
          state = _Upgrade.attempt;
        case _Upgrade.direct:
          // SSH is preferred: it replaces a tcp link once it answers. A link
          // the client closed (roster, trust, close) is not fallen back from.
          if (link.via == viaTcp &&
              !link.isDone &&
              _sshTargetFor(_openDescriptor(id) ?? desc) != null) {
            if (sshGen == _wakeGen) {
              await _waitRetry(run, run.sshWait!, cut: cut);
            }
            sshGen = _wakeGen;
            if (!_closed && !link.isDone && _linkOf(id) == link) {
              final ssh = await _trySsh(_openDescriptor(id) ?? desc, run);
              if (ssh != null) link = ssh;
              break;
            }
          }
          await link.done;
          fallbackWait = RetryBackoff(
            E2EClient.fallbackRetryMin,
            E2EClient.fallbackRetryMax,
          );
          logged = null;
          state = _Upgrade.dead;
        case _Upgrade.dead:
          // Retried while the node stays on the dead link: a roster event or
          // a close that takes it off ends the retries. Once the first
          // attempt fails the node is reported without a link until the
          // relay opens. Mirrors Go fallBack.
          if (_closed) {
            _endUpgrade(st, run);
            return;
          }
          if (_linkOf(id) != link) {
            toRelay();
            break;
          }
          try {
            await _fallBack(desc, link);
            toRelay();
            break;
          } catch (e) {
            if (_closed) {
              _endUpgrade(st, run);
              return;
            }
            if (_linkOf(id) != link) {
              toRelay();
              break;
            }
            if (!link._dead) {
              link._dead = true;
              _emitPath(id, '');
            }
            final msg = 'node $id direct link dropped and the relay failed: $e';
            if (msg != logged) {
              developer.log(msg, name: 'e2e', level: 900);
              logged = msg;
            }
          }
          // Like Go fallBack, news of the node does not restart this wait.
          await _waitRetry(run, fallbackWait, resets: false);
      }
    }
  }

  /// Waits out [wait]'s next delay, or less: a wake or [cut] firing ends it
  /// at once, and [run]'s reset restarts it from the first delay unless
  /// [resets] is false.
  Future<void> _waitRetry(
    _UpgradeRun run,
    RetryBackoff wait, {
    _WaitCut? cut,
    bool resets = true,
  }) async {
    final c = Completer<void>();
    run._wake = c;
    void done() {
      if (!c.isCompleted) c.complete();
    }

    var t = Timer(wait.next(), done);
    if (resets) {
      run._rearm = () {
        t.cancel();
        t = Timer(wait.next(), done);
      };
    }
    cut?._wait = done;
    if (cut?._fired ?? false) done();
    await c.future;
    t.cancel();
    if (resets) run._rearm = null;
    cut?._wait = null;
    if (run._wake == c) run._wake = null;
  }

  /// Retries [st]'s upgrade now: wakes its loop, or has a running attempt
  /// followed by another.
  void _retryUpgradeNow(_NodeState st) {
    final run = st.run;
    if (run == null) {
      _startUpgrade(st);
    } else if (!run.wake()) {
      run.retryAgain = true;
    }
  }

  void _wakeUpgrades() {
    for (final st in _nodes.values) {
      st.run?.wake();
    }
  }

  /// SSH if configured for the node, then TCP direct, for [run], the node's
  /// upgrade.
  Future<NodeChannel?> _tryUpgrade(NodeDescriptor desc, _UpgradeRun run) async {
    final ssh = await _trySsh(desc, run);
    if (ssh != null) return ssh;
    // A failed SSH attempt's reason is kept over why tcp cannot be tried.
    final direct = await dialTcp(
      desc,
      keepFailure: _sshTargetFor(desc) != null,
    );
    if (direct == null) return null;
    return await _swapLink(desc.id, direct, run: run) ? direct : null;
  }

  /// The direct endpoints of [desc] while it may be dialed: on the relay, the
  /// gateway and the node both p2p-capable, and a key (E2EE) or a token
  /// (plaintext) to be admitted with.
  /// The reason is set when a tcp attempt is expected but impossible; it is
  /// null when tcp is off or the node is not on the relay. Mirrors Go
  /// p2pEligible.
  (List<String>, String?) _directEndpoints(NodeDescriptor desc) {
    final cur = _linkOf(desc.id);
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

  /// Identifies the node on [nc], declaring resume, and cbor support when
  /// [cbor] is set.
  Future<Object?> _identify(NodeChannel nc, {bool cbor = true}) async {
    final r = await callNode(
      nc,
      'node.identify',
      utf8.encode(jsonEncode(_identifyParams(cbor: cbor))),
      inline: (r) => _recordResumeToken(nc, r),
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

  /// Registers a standby channel on [link]; [request], when set, writes its
  /// requests instead of channel frames. Its close drops the connection
  /// and removes it from the client's maps; a remote drop fails its calls at
  /// once but leaves it registered for the upgrade loop to replace.
  NodeChannel _directChannel(
    String nodeId,
    String chanId,
    Channel channel,
    DirectLink link, {
    required String identityKey,
    String via = viaTcp,
    void Function(int id, String method, List<int> params)? request,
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
      request: request,
      holding: true,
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
    return _dialDirect(desc, url, chanId, desc.identityPubKey, (link) async {
      final pending = _PendingHandshake(desc, link);
      final hc = pending.msg2;
      _handshakes[chanId] = pending;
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
      return Channel.noise(chanId, hs.finish(msg2));
    });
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
    final nonce = base64.encode(randomBytes(32));
    final hash = hashToken(token);
    final tag = p2pTag(hash, nonce);
    final want = p2pMac(hash, desc.id, chanId, nonce);
    return _dialDirect(desc, url, chanId, null, (link) async {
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
      // The node creates its side of the channel on the first channel frame.
      return Channel.plain(chanId);
    });
  }

  /// Connects to [url], admits the client on channel [chanId] with [admit],
  /// and identifies the node on the new channel. In E2EE [pin] is the identity
  /// key the node must report. The node is not switched onto the link.
  Future<NodeChannel> _dialDirect(
    NodeDescriptor desc,
    String url,
    String chanId,
    String? pin,
    Future<Channel> Function(DirectLink link) admit,
  ) async {
    final link = await _connectDirect(url);
    NodeChannel? nc;
    try {
      if (_closed) throw StateError('client closed');
      final channel = await admit(link);
      nc = _directChannel(
        desc.id,
        chanId,
        channel,
        link,
        identityKey: desc.identityPubKey,
      );
      final res = await _identify(nc);
      _checkIdentify(res, 'endpoint $url', desc.id, pin);
      // No gateway on this link: the node's declaration alone decides CBOR.
      nc.cbor = E2EClient._hasCbor(res);
      if (pin != null) _recordTip(desc, res);
      return nc;
    } catch (_) {
      nc?.close();
      link.close();
      rethrow;
    }
  }

  /// Makes [next] the node's link, only while [next.replaces] still is: a
  /// node lost and reopened meanwhile keeps its new channel. New transcript
  /// subscribes and terminal opens wait from the start of the switch until
  /// it settles, and
  /// those in flight are let finish, so none replies on the old link after
  /// its notifications arrive on [next]. Other calls keep using the old link
  /// until the resume reply. Input then goes on [next] at once: the node
  /// orders it by input_seq within the resumed session. After a refused
  /// resume, input waits for the old link's input to reply.
  ///
  /// On [next], channel.resume moves the old link's session over: handles
  /// carry on and the node resends what the client missed. When the node
  /// refuses, [next] keeps its own fresh session and the node's handles take
  /// the node-loss path. The old link closes once its calls finish. An
  /// upgrade's switch also needs its [run] to still be the node's: a run the
  /// node's loss ended must not move the node's next channel.
  ///
  /// A switch starts once the node's seq gaps have recovered; a gap during
  /// the switch keeps [next] holding past a resume until it has.
  Future<bool> _swapLink(
    String nodeId,
    NodeChannel next, {
    _UpgradeRun? run,
  }) async {
    await _gapsRecovered(nodeId);
    if (next.isDone) return false;
    final st = _nodes[nodeId];
    if (_closed ||
        st == null ||
        st.link != next.replaces ||
        st.sw != null ||
        (run != null && st.run != run)) {
      next.close();
      return false;
    }
    final old = st.link;
    final sw = st.sw = _LinkSwitch();
    void release() {
      if (st.sw == sw) st.sw = null;
      sw.release();
    }

    try {
      // The opens in flight on [old] reply first, unless the switch is
      // released.
      await (old._inflight.busy(_Calls.open)
          ? Future.any([old._inflight.drained(_Calls.open), sw.released.future])
          : null);
      // A node lost meanwhile released the switch: [next] must not take the
      // session.
      if (_closed || st.sw != sw || st.link != old) {
        next.close();
        return false;
      }
      final token = old._sess.token;
      final lastSeq = old._sess.lastSeq;
      var installed = false;
      var resumed = false;
      // [next]'s hold at the settle, which a refused resume's list ends: a
      // seq gap on [next] after it starts a hold of its own.
      var holdGen = 0;
      if (token.isEmpty || next._sess.token.isEmpty) {
        // Nothing to resume: an old node, or one that stopped resuming.
        installed = _settleSwitch(sw, st, old, next, '');
        holdGen = next._hold.gen;
      } else {
        try {
          // The reply settles the switch before any later frame on [next].
          await callNode(
            next,
            'channel.resume',
            utf8.encode(jsonEncode({'token': token, 'last_seq': lastSeq})),
            inline: (r) {
              final res = r.error == null && r.result != null
                  ? E2EClient._decodeJson(r.result!)
                  : null;
              final t = res is Map ? res['token'] : null;
              final got = t is String ? t : '';
              installed = _settleSwitch(sw, st, old, next, got);
              holdGen = next._hold.gen;
              resumed = got.isNotEmpty;
            },
          );
        } catch (e) {
          if (e is! RpcError && _claimSwitch(sw)) {
            _resumeLost(nodeId, old, next);
            return false;
          }
        }
      }
      if (!installed) {
        next.close();
        return false;
      }
      if (resumed) {
        unawaited(_retire(old));
      } else {
        // The old session cannot follow: end it on the old link, which may
        // still serve calls, and list the node's sessions on [next]. The
        // held opens go on [next] now; their notifications wait behind the
        // ones [next] holds until the list replies.
        unawaited(_endAndRetire(old));
        release();
        final hook = E2EClient.beforeListFresh;
        if (hook != null) await hook();
        await _listFresh(nodeId, next, holdGen);
      }
      return true;
    } finally {
      release();
    }
  }

  /// Installs [next] as the link of [st]'s node while the switch still
  /// applies, and reports whether it did. A non-empty [token] means the node resumed the
  /// old link's session on [next]: [next] takes it over, and the
  /// notifications [next] held, from its own session, are dropped. Otherwise
  /// [next] keeps its own session, still holding its notifications for
  /// [_listFresh], and the node's handles are lost. Either way the old link's
  /// notifications stop, and an installed link's path is reported. It runs
  /// for a resume reply before any later frame.
  bool _settleSwitch(
    _LinkSwitch sw,
    _NodeState st,
    NodeChannel old,
    NodeChannel next,
    String token,
  ) {
    if (!_claimSwitch(sw)) return false;
    final resumed = token.isNotEmpty;
    old._retired = true;
    if (resumed) {
      old._sess.token = token;
      next._sess = old._sess;
    }
    final nodeId = st.id;
    final installed = !_closed && _linkOf(nodeId) == old;
    if (installed) {
      st.link = next;
      next.replaces = null; // retired links must not stay reachable
      if (next.via != viaGateway) _setLinkFailure(st, null);
      if (!resumed) {
        _dropHandles(nodeId);
        // The node orders input by input_seq only within a session: input
        // on [next]'s new one waits for the input in flight on [old].
        next._sess.prior = _PriorGate(old, next._sess);
      }
      // A link that dropped meanwhile is never reported: its fallback is.
      if (!next.isDone) _emitPath(nodeId, next.via);
    }
    // An overflow of what [next] held, from its own session, is cancelled
    // either way, and only here is one cancelled: a resume moves past what
    // was dropped, and a refusal's sessions.list covers it.
    next._hold.cancelOverflow();
    if (resumed) {
      // What [next] held came from its own session. A resumed session's
      // seq gap still recovering keeps [next] holding for it.
      final gen = next._hold.gen;
      final g = st.gap;
      if (installed && g != null) {
        next._hold.clear();
        g.hold(next, gen);
      } else {
        next._hold.end(gen);
      }
    }
    return installed;
  }

  /// Settles [sw] for the resume reply or the switch giving up on it, and
  /// reports whether it did: the other may have come first.
  bool _claimSwitch(_LinkSwitch sw) {
    if (sw.settled) return false;
    sw.settled = true;
    return true;
  }

  /// Handles a resume whose reply never came; [next] is dropped. The node may
  /// have moved the session off [old], so a live old link can no longer be
  /// trusted to carry the node's notifications: the node is lost and opened
  /// again. A dead old link is left to its fallback.
  void _resumeLost(String nodeId, NodeChannel old, NodeChannel next) {
    next.close();
    if (old.isDone || _linkOf(nodeId) != old) return;
    developer.log(
      'node $nodeId: link switch failed before the resume reply; reopening '
      'the node',
      name: 'e2e',
      level: 900,
    );
    _reopenNode(nodeId);
  }

  /// Loses [nodeId]'s link and opens the node again.
  void _reopenNode(String nodeId) {
    final desc = _nodes[nodeId]?.desc;
    _loseNode(nodeId);
    if (desc != null) unawaited(_adoptNode(desc));
  }

  /// Brings the node's sessions in line with those listed on [next], after a
  /// refused resume. The sessions.list reply is handled before any later
  /// frame on [next]: the session events [next] held are covered by it and
  /// dropped, its other held notifications are delivered, and later ones go
  /// through as they come. Only [next]'s hold [gen] ends: a seq gap on
  /// [next] meanwhile takes its hold over. The app is then told to reload
  /// its lists: the old session's notifications past last_seq are lost, and
  /// so are those a seq gap on [next] lost before the settle.
  Future<void> _listFresh(String nodeId, NodeChannel next, int gen) async {
    try {
      await callNode(
        next,
        'sessions.list',
        utf8.encode('null'),
        inline: (r) {
          final result = r.result;
          // A node lost meanwhile is not brought back.
          final ok =
              r.error == null &&
              result != null &&
              _linkOf(nodeId) == next &&
              _reconcileSessions(nodeId, result);
          _releaseHeld(next, gen, skipSessions: ok);
          _surfaceListsStale(nodeId);
        },
      );
    } catch (e) {
      developer.log(
        'node $nodeId: sessions.list to reconcile failed: $e',
        name: 'e2e',
        level: 900,
      );
      _releaseHeld(next, gen, skipSessions: false);
      _surfaceListsStale(nodeId);
    }
  }

  /// Delivers the notifications [nc] held, while its hold [gen] is still on,
  /// and lets later ones through. [skipSessions] drops held session events a
  /// reconcile covered.
  void _releaseHeld(NodeChannel nc, int gen, {required bool skipSessions}) {
    final held = nc._hold.end(gen);
    if (held == null) return;
    for (final n in held) {
      if (!(skipSessions && n.method == 'session.event')) _emitFrom(nc, n);
    }
  }

  /// Reports [nodeId]'s sessions from a sessions.list [result]; false when it
  /// does not decode.
  bool _reconcileSessions(String nodeId, Uint8List result) {
    final Object? list;
    try {
      list = result.isEmpty ? const [] : jsonDecode(utf8.decode(result));
    } catch (_) {
      return false;
    }
    if (list is! List) return false;
    if (_reconciles.isClosed) return true;
    final label = _label(nodeId);
    _reconciles.add((
      nodeId: nodeId,
      sessions: [
        for (final s in list)
          if (s is Map<String, dynamic>) withOriginJson(s, nodeId, label),
      ],
    ));
    return true;
  }

  /// Ends the session on [old], a replaced link whose session did not follow,
  /// then retires it.
  Future<void> _endAndRetire(NodeChannel old) async {
    if (!old.isDone) {
      try {
        await _callOn(old, 'channel.end', null);
      } catch (_) {}
    }
    await _retire(old);
  }

  /// Closes a replaced link once its pending calls settle; a call times out
  /// on its own timeout.
  Future<void> _retire(NodeChannel nc) async {
    if (!nc.isDone && nc._inflight.busy(_Calls.all)) {
      await Future.any([nc._inflight.drained(_Calls.all), nc.done]);
    }
    nc.close();
  }
}
