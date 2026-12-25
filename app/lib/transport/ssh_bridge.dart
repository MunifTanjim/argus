import 'dart:async';
import 'dart:convert';
import 'dart:math';
import 'dart:typed_data';

import 'package:dartssh2/dartssh2.dart';
import 'package:flutter/foundation.dart' show visibleForTesting;

import 'ssh_gateway.dart';
import 'ssh_hostkey_store.dart';
import 'ssh_key_store.dart';
import 'ssh_tunnel.dart';

/// The remote command a node SSH link runs unless the profile overrides it.
const defaultNodeSshCommand = 'argus bridge';

/// Where a node is reached over SSH: `ssh://[user@]host[:port]`.
class SshNodeTarget {
  const SshNodeTarget({required this.host, this.user, this.sshPort});

  final String host;
  final String? user;
  final int? sshPort; // null => kDefaultSshPort

  /// The host-key pinning key.
  String get hostPort => '$host:${sshPort ?? kDefaultSshPort}';
}

/// Parses a node SSH destination. Mirrors Go `sshconn.ParseSSHTarget`: no path,
/// query or fragment, and no user or host starting with `-`.
SshNodeTarget parseSshNodeTarget(String raw) {
  final Uri u;
  try {
    u = Uri.parse(raw.trim());
  } on FormatException catch (e) {
    throw FormatException('parse ssh url: ${e.message}', raw);
  }
  if (u.scheme != 'ssh') throw FormatException('not an ssh url', raw);
  if (u.host.isEmpty) throw FormatException('ssh url needs a host', raw);
  if ((u.path.isNotEmpty && u.path != '/') || u.hasQuery || u.hasFragment) {
    throw FormatException('ssh url takes no path or query', raw);
  }
  rejectDashTarget(u.userInfo, u.host, raw);
  return SshNodeTarget(
    host: u.host,
    user: u.userInfo.isEmpty ? null : u.userInfo,
    sshPort: sshUrlPort(u, raw),
  );
}

/// A profile's node SSH links: destinations by node id or label, the remote
/// command, and the library key to log in with.
class NodeSshSettings {
  const NodeSshSettings({this.targets = const {}, this.command, this.keyId});

  final Map<String, String> targets;
  final String? command;
  final String? keyId;

  String get effectiveCommand {
    final c = command?.trim() ?? '';
    return c.isEmpty ? defaultNodeSshCommand : c;
  }
}

/// Parses `name = ssh://[user@]host[:port]` lines (blank lines skipped) into
/// destinations by node id or label.
Map<String, String> parseNodeSshLines(String text) {
  final out = <String, String>{};
  final seen = <String>{};
  for (final raw in const LineSplitter().convert(text)) {
    final line = raw.trim();
    if (line.isEmpty) continue;
    final eq = line.indexOf('=');
    final name = eq < 0 ? '' : line.substring(0, eq).trim();
    final url = eq < 0 ? '' : line.substring(eq + 1).trim();
    if (name.isEmpty || url.isEmpty) {
      throw FormatException('expected "node = ssh://host"', line);
    }
    parseSshNodeTarget(url);
    final lower = name.toLowerCase();
    if (!seen.add(lower)) throw FormatException('duplicate node name', line);
    out[name] = url;
  }
  return out;
}

String formatNodeSshLines(Map<String, String> targets) =>
    [for (final e in targets.entries) '${e.key} = ${e.value}'].join('\n');

/// A node link's byte stream: the node's local-socket protocol.
abstract interface class NodeBridge {
  Stream<Uint8List> get stream;
  void add(List<int> data);
  Future<void> close();
}

/// What a bridge's command reported: [exit] is its exit status once it has
/// exited, else null; [stderr] is the tail of its stderr, maybe empty.
typedef BridgeReport = ({String? exit, String stderr});

/// What a bridge reports about why its command ended, for error messages.
abstract interface class BridgeDiagnostics {
  Future<BridgeReport> diagnostics();
}

/// How much of a command's stderr is kept for error messages.
const stderrTailSize = 4 << 10;

/// The last [stderrTailSize] bytes of a command's stderr, in a ring: a chunk
/// costs a copy of itself, at most [stderrTailSize] bytes.
class StderrTail {
  final _ring = Uint8List(stderrTailSize);
  int _start = 0; // index of the oldest byte
  int _len = 0;

  void add(List<int> data) {
    var from = 0;
    if (data.length >= stderrTailSize) {
      from = data.length - stderrTailSize;
      _start = _len = 0;
    }
    for (var i = from; i < data.length;) {
      final end = (_start + _len) % stderrTailSize;
      final n = min(data.length - i, stderrTailSize - end);
      _ring.setRange(end, end + n, data, i);
      i += n;
      final over = _len + n - stderrTailSize;
      if (over > 0) {
        _start = (_start + over) % stderrTailSize;
        _len = stderrTailSize;
      } else {
        _len += n;
      }
    }
  }

  String get text {
    final first = min(_len, stderrTailSize - _start);
    final b = Uint8List(_len)
      ..setRange(0, first, _ring, _start)
      ..setRange(first, _len, _ring);
    return utf8.decode(b, allowMalformed: true).trim();
  }
}

/// What a command that ends with [done] reported, waiting up to [wait] for it
/// to exit: its exit status from [exitCode], null while it still runs, and
/// [tail] of its stderr.
@visibleForTesting
Future<BridgeReport> bridgeReport(
  Future<void> done,
  int? Function() exitCode,
  StderrTail tail, {
  Duration wait = SshBridge.explainWait,
}) async {
  try {
    await done.timeout(wait);
  } catch (_) {}
  final code = exitCode();
  return (
    exit: code == null ? null : (code == 0 ? 'exited' : 'exit status $code'),
    stderr: tail.text,
  );
}

/// The profile has node SSH destinations but no key to log in with.
class NodeSshKeyMissingException implements Exception {
  const NodeSshKeyMissingException();

  @override
  String toString() => 'no SSH key for node links';
}

/// The user did not trust a node host's first-seen key.
class HostKeyDeclinedException extends SshTunnelException {
  HostKeyDeclinedException(super.message, {this.hostKey});

  /// The key not trusted, as `host:port fingerprint`.
  final String? hostKey;
}

/// A node host's first-seen key is waiting for the user's answer.
class HostKeyPendingException extends SshTunnelException {
  HostKeyPendingException(super.message);
}

/// The host-key check of one node SSH connection: pinned keys must match, a
/// first-seen key needs [confirm]. [failure] says why a key was refused.
class NodeHostKeyCheck {
  NodeHostKeyCheck(this._store, this.hostPort, this._confirm);

  final HostKeyStore _store;
  final String hostPort;
  final Future<bool> Function(String fingerprint) _confirm;
  SshTunnelException? failure;

  Future<bool> verify(String type, String fingerprint) async {
    final HostKeyDecision d;
    try {
      d = await verifyHostKey(
        _store,
        hostPort,
        type,
        fingerprint,
        confirmUnseen: _confirm,
      );
    } catch (e) {
      failure = SshTunnelException('host key check failed for $hostPort: $e');
      return false;
    }
    switch (d) {
      case HostKeyDecision.accept:
        return true;
      case HostKeyDecision.reject:
        failure = authFailureException(
          hostPort,
          hostKeyRejected: true,
          cause: 'host key changed',
        );
      case HostKeyDecision.declined:
        failure = HostKeyDeclinedException(
          'host key for $hostPort ($fingerprint) was not trusted',
          hostKey: '$hostPort $fingerprint',
        );
    }
    return false;
  }
}

typedef SshBridgeOpen =
    Future<NodeBridge> Function(
      SshNodeTarget t,
      SshKey key,
      HostKeyStore hk, {
      String command,
      required Future<bool> Function(String fingerprint) confirmHostKey,
      Duration timeout,
    });

/// A remote command's stdio over SSH. Closing it closes the exec channel and
/// the SSH connection.
class SshBridge implements NodeBridge, BridgeDiagnostics {
  SshBridge._(this._client, this._session) {
    _session.stderr.listen(_stderr.add, onError: (Object _) {});
  }

  /// How long [diagnostics] waits for the command to exit.
  static const explainWait = Duration(seconds: 2);

  final SSHClient _client;
  final SSHSession _session;
  final _stderr = StderrTail();
  bool _closed = false;

  static Future<SshBridge> open(
    SshNodeTarget t,
    SshKey key,
    HostKeyStore hk, {
    String command = defaultNodeSshCommand,
    required Future<bool> Function(String fingerprint) confirmHostKey,
    Duration timeout = const Duration(seconds: 15),
  }) async {
    final hostPort = t.hostPort;
    final check = NodeHostKeyCheck(hk, hostPort, confirmHostKey);
    final client = await connectSshClient(
      t.host,
      t.sshPort ?? kDefaultSshPort,
      t.user,
      key,
      hostPort: hostPort,
      timeout: timeout,
      verify: check.verify,
      failure: (e) =>
          check.failure ??
          authFailureException(hostPort, hostKeyRejected: false, cause: e),
    );
    try {
      return SshBridge._(
        client,
        await client.execute(command).timeout(timeout),
      );
    } catch (_) {
      client.close();
      rethrow;
    }
  }

  @override
  Stream<Uint8List> get stream => _session.stdout;

  /// Waits briefly for the command to exit: a link that closes has usually
  /// just failed.
  @override
  Future<BridgeReport> diagnostics() =>
      bridgeReport(_session.done, () => _session.exitCode, _stderr);

  @override
  void add(List<int> data) {
    if (_closed) return;
    try {
      _session.stdin.add(data is Uint8List ? data : Uint8List.fromList(data));
    } catch (_) {
      // The channel already ended; its stream's end closes the link.
    }
  }

  @override
  Future<void> close() async {
    if (_closed) return;
    _closed = true;
    try {
      _session.close();
    } catch (_) {}
    _client.close();
  }
}
