part of 'e2e_client.dart';

/// Opens [node]'s SSH link: runs [command] on [target] and returns its stdio,
/// within [timeout]. [node] is the node's label, or its id without one.
typedef SshOpener =
    Future<NodeBridge> Function(
      SshNodeTarget target,
      String command,
      Duration timeout,
      String node,
    );

/// A node SSH link: the node's local-socket protocol, plain JSON-RPC with no
/// route, body or Noise. The channel's requests are written by [request], and
/// its replies and notifications go to [onReply] and [onNote] as they are
/// read, without becoming channel frames. The link's own frames (pings,
/// replies to them, which have `d`-prefixed ids, and node requests) come on
/// [incoming].
class _SshRpcLink implements RpcLink {
  _SshRpcLink(this._bridge) {
    _sub = _bridge.stream.listen(
      _onBytes,
      onError: (Object _) => close(),
      onDone: close,
      cancelOnError: false,
    );
  }

  final NodeBridge _bridge;
  final _reader = FrameReader();
  final _ctrl = StreamController<RpcMessage>.broadcast();
  late final StreamSubscription<Uint8List> _sub;
  bool _closed = false;

  /// Receives a reply to a channel request, by request id.
  void Function(String id, ({Uint8List? result, RpcError? error}) r)? onReply;

  /// Receives a notification with its `seq`, 0 when unnumbered.
  void Function(_Note n, int seq)? onNote;

  @override
  Stream<RpcMessage> get incoming => _ctrl.stream;

  void _onBytes(Uint8List chunk) {
    final List<Object> frames;
    try {
      frames = _reader.add(chunk);
    } catch (_) {
      unawaited(close());
      return;
    }
    for (final f in frames) {
      // CBOR is not negotiated on this link.
      if (f is JsonFrame) _onLine(f.line);
    }
  }

  void _onLine(String line) {
    final Map<String, dynamic> j;
    try {
      j = jsonDecode(line) as Map<String, dynamic>;
    } catch (_) {
      return;
    }
    final id = j['id'];
    final method = j['method'];
    if (method is String && id == null) {
      final seq = j['seq'];
      onNote?.call((
        method: method,
        params: utf8.encode(jsonEncode(j['params'])),
        cbor: false,
      ), seq is int && seq > 0 ? seq : 0);
      return;
    }
    if (method == null && id != null && !(id is String && id.startsWith('d'))) {
      final err = j['error'];
      final ({Uint8List? result, RpcError? error}) r;
      if (err == null) {
        r = (result: utf8.encode(jsonEncode(j['result'])), error: null);
      } else {
        try {
          r = (
            result: null,
            error: RpcError.fromJson(err as Map<String, dynamic>),
          );
        } catch (_) {
          return;
        }
      }
      onReply?.call(id.toString(), r);
      return;
    }
    final RpcMessage m;
    try {
      m = RpcMessage.fromJson(j);
    } catch (_) {
      return;
    }
    if (!_ctrl.isClosed) _ctrl.add(m);
  }

  /// Writes request [id] for [method] with the raw params JSON [params].
  void request(int id, String method, List<int> params) {
    if (_closed) return;
    final b = BytesBuilder(copy: false)
      ..add(
        utf8.encode(
          '{"jsonrpc":"2.0","id":$id,"method":${jsonEncode(method)},'
          '"params":',
        ),
      )
      ..add(params)
      ..add(const [0x7d, 0x0a]); // }\n
    _bridge.add(b.takeBytes());
  }

  @override
  void send(String frame) {
    if (_closed) return;
    for (final line in frame.split('\n')) {
      if (line.trim().isNotEmpty) _bridge.add(utf8.encode('$line\n'));
    }
  }

  @override
  void sendBytes(Uint8List frame) {}

  @override
  Future<void> close() async {
    if (_closed) return;
    _closed = true;
    unawaited(_sub.cancel());
    if (!_ctrl.isClosed) unawaited(_ctrl.close());
    await _bridge.close();
  }
}

/// Node SSH links. Mirrors the Go client's sshlink.go.
extension _Ssh on E2EClient {
  bool get _sshEnabled => _sshOpener != null && _sshTargets.isNotEmpty;

  /// The SSH destination configured for [desc], by id then by label, both
  /// case-insensitive. A label several open nodes share is skipped.
  String? _sshTargetFor(NodeDescriptor desc) {
    if (!_sshEnabled) return null;
    final id = desc.id.toLowerCase();
    for (final e in _sshTargets.entries) {
      if (e.key.toLowerCase() == id) return e.value;
    }
    final label = desc.label?.toLowerCase() ?? '';
    if (label.isEmpty) return null;
    for (final e in _sshTargets.entries) {
      if (e.key.toLowerCase() != label) continue;
      final shared = _nodes.values
          .where((st) => st.desc.label?.toLowerCase() == label)
          .length;
      if (shared > 1) {
        _logOnce(
          'ssh-label\x00${e.key}',
          'ssh destination "${e.key}" matches the label of several nodes; skipping it',
        );
        return null;
      }
      return e.value;
    }
    return null;
  }

  /// Dials [desc] over its SSH destination and switches the node onto the new
  /// link, for [run], the node's upgrade. Null when the node stays where it
  /// is.
  Future<NodeChannel?> _trySsh(NodeDescriptor desc, _UpgradeRun run) async {
    final target = _sshTargetFor(desc);
    if (target == null) return null;
    final NodeChannel nc;
    try {
      nc = await _dialSsh(desc, target);
    } catch (e) {
      _logOnce(
        '${desc.id}\x00ssh\x00$e',
        'node ${desc.id} ssh link unavailable: $e',
      );
      _recordFailure(
        desc.id,
        viaSsh,
        _sshFailureReason(target, e),
        hostKey: e is HostKeyDeclinedException ? e.hostKey : null,
      );
      return null;
    }
    return await _swapLink(desc.id, nc, run: run) ? nc : null;
  }

  /// Resolves call [id] on the SSH link [nc] with its reply [r].
  void _onSshReply(
    NodeChannel nc,
    String id,
    ({Uint8List? result, RpcError? error}) r,
  ) {
    if (_byChanId[nc.chanId] != nc || nc.isDone) return;
    final p = _pending[id];
    if (p == null || p.nc != nc || p.c.isCompleted) return;
    _removePending(id);
    _resolve(p, r);
  }

  /// Delivers a notification numbered [seq] from the SSH link [nc].
  void _onSshNote(NodeChannel nc, _Note n, int seq) {
    if (_byChanId[nc.chanId] != nc || nc.isDone) return;
    _deliverNote(nc, n, seq);
  }

  /// Words a failed SSH dial of [target] for the user.
  String _sshFailureReason(String target, Object e) => switch (e) {
    _DialError() => e.reason,
    NodeSshKeyMissingException() =>
      'no SSH key configured for node links; pick one in the connection',
    HostKeyDeclinedException() => 'SSH ${e.message}',
    HostKeyPendingException() => 'waiting for you to confirm the host key',
    SshTunnelException() => e.message,
    TimeoutException() =>
      'SSH to $target timed out; check the host is reachable and its SSH port',
    FormatException() => 'invalid SSH destination $target: ${e.message}',
    _ => 'cannot reach $target over SSH: $e',
  };

  /// Runs the bridge command on [target] and identifies the node over its
  /// local-socket protocol. The SSH host key authenticates the node; identify
  /// only checks it is the node expected, with the identity key its open
  /// channel was authenticated with. Trust re-checks and tip state stay keyed
  /// by that key. The node is not switched onto the link.
  Future<NodeChannel> _dialSsh(NodeDescriptor desc, String target) async {
    final t = parseSshNodeTarget(target);
    final cur = _linkOf(desc.id);
    // SSH is preferred: it replaces a relay or a tcp link.
    if (_closed || cur == null || cur.via == viaSsh) {
      throw StateError('node is not on the relay or tcp');
    }
    final chanId = 's${newHexId()}';
    final label = desc.label ?? '';
    NodeBridge? bridge;
    late final _SshRpcLink ssh;
    final link = await _dialLink(
      _sshOpener!(
        t,
        _sshCommand,
        handshakeTimeout,
        label.isEmpty ? desc.id : label,
      ),
      (b) => b.close(),
      (b) => ssh = _SshRpcLink(bridge = b),
    );
    NodeChannel? nc;
    try {
      if (_closed) throw StateError('client closed');
      final sc = nc = _directChannel(
        desc.id,
        chanId,
        Channel.plain(chanId),
        link,
        identityKey: cur.identityKey,
        via: viaSsh,
        request: ssh.request,
      );
      ssh
        ..onReply = ((id, r) => _onSshReply(sc, id, r))
        ..onNote = ((n, seq) => _onSshNote(sc, n, seq));
      final Object? res;
      try {
        // No cbor declared: the link carries JSON only.
        res = await _identify(nc, cbor: false).timeout(handshakeTimeout);
      } catch (e) {
        final r = switch (bridge) {
          final BridgeDiagnostics d => await d.diagnostics(),
          _ => null,
        };
        final exit = r?.exit;
        final stderr = r?.stderr ?? '';
        // Once ssh has exited, what it reported says more than the link's
        // own failure, which only says the link closed.
        if (exit != null) {
          throw _DialError(
            'ssh to $target: $exit${stderr.isEmpty ? '' : ': $stderr'}',
          );
        }
        final cause = e is TimeoutException
            ? 'SSH destination $target did not answer in time; check the '
                  'remote command'
            : null;
        if (stderr.isNotEmpty) {
          final what = e is RpcError ? e.message : '$e';
          throw _DialError(
            '${cause ?? 'ssh to $target: identify: $what'} (ssh: $stderr)',
          );
        }
        if (cause != null) throw _DialError(cause);
        rethrow;
      }
      _checkIdentify(
        res,
        'SSH destination $target',
        desc.id,
        _plaintext ? null : cur.identityKey,
      );
      if (!_plaintext) _recordTip(desc._withIdentityKey(cur.identityKey), res);
      nc.replaces = cur;
      return nc;
    } catch (_) {
      nc?.close();
      link.close();
      rethrow;
    }
  }
}
