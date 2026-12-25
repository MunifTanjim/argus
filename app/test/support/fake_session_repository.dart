// app/test/support/fake_session_repository.dart
import 'package:argus/core/result.dart';
import 'package:argus/data/session_repository.dart';
import 'package:argus/state/grouping.dart';

/// Base fake for [SessionRepository] where every method succeeds with a no-op
/// result. Tests subclass this and override only the methods they exercise.
class FakeSessionRepository implements SessionRepository {
  FakeSessionRepository({
    this.resumeResult = const Result.ok(ResumeOutcome(sessionId: '')),
  });

  final Result<ResumeOutcome> resumeResult;
  Map<String, dynamic>? lastResumeArgs;

  @override
  Future<Result<void>> respond(Map<String, dynamic> params) async =>
      const Result.ok(null);

  @override
  Future<Result<void>> sendInput(String sessionId, String text) async =>
      const Result.ok(null);

  @override
  Future<Result<String>> capture(String sessionId) async => const Result.ok('');

  @override
  Future<Result<void>> sendKeys(String sessionId, List<String> keys) async =>
      const Result.ok(null);

  @override
  Future<Result<void>> sendRaw(String sessionId, String text) async =>
      const Result.ok(null);

  @override
  Future<Result<void>> spawn({
    String? nodeId,
    String? cwd,
    String? agent,
    String? model,
    String? name,
    required String prompt,
  }) async =>
      const Result.ok(null);

  @override
  Future<Result<void>> kill(String sessionId) async => const Result.ok(null);

  @override
  Future<Result<int>> descendantCount(String sessionId) async =>
      const Result.ok(0);

  @override
  Future<Result<bool>> rename(String sessionId, String name) async =>
      const Result.ok(true);

  @override
  Future<Result<List<NodeRef>>> nodes() async => const Result.ok(<NodeRef>[]);

  @override
  Future<Result<List<AgentInfo>>> listAgents(String? nodeId) async =>
      const Result.ok(<AgentInfo>[]);

  @override
  Future<Result<List<ModelInfo>>> listModels(
          String? nodeId, String agent) async =>
      const Result.ok(<ModelInfo>[]);

  @override
  Future<Result<DirCompletion>> completeDir(String? nodeId, String path) async =>
      const Result.ok(DirCompletion(home: '', paths: []));

  @override
  Future<Result<List<PromptCompletion>>> completePrompt(
          String sessionId, String trigger) async =>
      const Result.ok(<PromptCompletion>[]);

  @override
  Future<Result<ResumeOutcome>> resume({
    String? nodeId,
    required String agent,
    required String agentSessionId,
    required String cwd,
  }) async {
    lastResumeArgs = {
      'nodeId': nodeId,
      'agent': agent,
      'agentSessionId': agentSessionId,
      'cwd': cwd,
    };
    return resumeResult;
  }
}
