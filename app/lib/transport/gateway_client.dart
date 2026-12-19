import 'dart:async';

import 'jsonrpc.dart';

/// The gateway RPC surface the app consumes, implemented by [RpcClient]
/// (cleartext) and by the E2E client (blind-relay), so the connection + state
/// layer is transport-agnostic.
abstract class GatewayClient {
  Future<Object?> call(String method, [Object? params]);
  Stream<RpcMessage> get notifications;
  FutureOr<void> close();
}

/// A client that reaches each node on its own channel. Each node keeps its own
/// push registration, so the push layer tracks and retries it per node.
abstract class NodeFanout implements GatewayClient {
  /// The nodes a fan-out reaches now, the ones still opening included.
  Future<List<String>> fanoutNodeIds();

  /// Calls [method] on the node [nodeId] alone.
  Future<Object?> callNodeById(String nodeId, String method, [Object? params]);

  /// Emits a node id each time a channel to that node opens, including a node
  /// that joins or comes back after the client connected.
  Stream<String> get nodeOpened;
}
