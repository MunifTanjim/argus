import 'package:argus/core/result.dart';
import 'package:argus/data/session_repository.dart';
import 'package:argus/state/grouping.dart';
import 'package:argus/state/projects_api.dart';
import 'package:argus/transport/jsonrpc.dart';
import 'package:argus/ui/add_project_dialog.dart';
import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';

import '../support/fake_gateway_client.dart';
import '../support/fake_session_repository.dart';

class _Repo extends FakeSessionRepository {
  _Repo(this.nodeList, {this.homes = const {}});
  final List<NodeRef> nodeList;
  final Map<String, String> homes; // by node id ('' = sole node)
  final completedOn = <String>[];
  @override
  Future<Result<List<NodeRef>>> nodes() async => Result.ok(nodeList);
  @override
  Future<Result<DirCompletion>> completeDir(String? nodeId, String path) async {
    completedOn.add(nodeId ?? '');
    return Result.ok(DirCompletion(home: homes[nodeId ?? ''] ?? '', paths: []));
  }
}

final _path = find.byKey(const Key('add-project-path'));
final _add = find.widgetWithText(FilledButton, 'Add');

Future<FakeGatewayClient> _pump(
  WidgetTester tester,
  _Repo repo, {
  Future<Object?> Function(String m, Object? p)? handler,
}) async {
  final client = FakeGatewayClient(
    handler ?? (m, p) async => {'project_id': 'n2:p', 'name': 'repo'},
  );
  await tester.pumpWidget(
    ProviderScope(
      overrides: [
        sessionRepositoryProvider.overrideWithValue(repo),
        projectsApiProvider.overrideWithValue(ProjectsApi(() => client)),
      ],
      child: MaterialApp(
        home: Scaffold(
          body: Builder(
            builder: (ctx) => TextButton(
              onPressed: () => Navigator.of(ctx).push(addProjectRoute()),
              child: const Text('go'),
            ),
          ),
        ),
      ),
    ),
  );
  await tester.tap(find.text('go'));
  await tester.pumpAndSettle();
  return client;
}

void main() {
  testWidgets('with two nodes a node picker shows on the first node', (
    tester,
  ) async {
    final repo = _Repo(
      const [
        NodeRef('n1', 'box1', spawnSupported: false),
        NodeRef('n2', 'box2'),
      ],
      homes: {'n1': '/home/me'},
    );
    await _pump(tester, repo);
    expect(find.text('Node'), findsOneWidget);
    expect(find.text('box1'), findsOneWidget);
    expect(tester.widget<TextField>(_path).controller!.text, '/home/me/');
    expect(repo.completedOn.last, 'n1');

    await tester.tap(find.text('box1'));
    await tester.pumpAndSettle();
    await tester.tap(find.text('box2'));
    await tester.pumpAndSettle();
    expect(find.text('box2'), findsOneWidget);
    expect(repo.completedOn.last, 'n2');
  });

  testWidgets('a single node shows no node picker', (tester) async {
    await _pump(tester, _Repo(const [NodeRef('n1', 'box1')]));
    expect(find.text('Node'), findsNothing);
    expect(_path, findsOneWidget);
  });

  testWidgets('Add is disabled for a blank path', (tester) async {
    await _pump(tester, _Repo(const []));
    expect(tester.widget<FilledButton>(_add).onPressed, isNull);
    await tester.enterText(_path, '   ');
    await tester.pump();
    expect(tester.widget<FilledButton>(_add).onPressed, isNull);
    await tester.enterText(_path, '/srv/repo');
    await tester.pump();
    expect(tester.widget<FilledButton>(_add).onPressed, isNotNull);
    await tester.pumpAndSettle(); // let the completion debounce finish
  });

  testWidgets('Add sends the node and trimmed path and closes', (tester) async {
    final client = await _pump(
      tester,
      _Repo(const [
        NodeRef('n1', 'box1', spawnSupported: false),
        NodeRef('n2', 'box2'),
      ]),
    );
    await tester.enterText(_path, '  /srv/repo  ');
    await tester.pump();
    await tester.tap(_add);
    await tester.pumpAndSettle();
    final add = client.calls.where((c) => c.$1 == 'project.add').single;
    expect(add.$2, {'node_id': 'n1', 'path': '/srv/repo'});
    expect(find.byType(AddProjectDialog), findsNothing);
    expect(find.text('Added repo'), findsOneWidget);
  });

  testWidgets('an error shows and the dialog stays open', (tester) async {
    await _pump(
      tester,
      _Repo(const []),
      handler: (m, p) async => throw const RpcError(-32600, 'not a repository'),
    );
    await tester.enterText(_path, '/srv/x');
    await tester.pump();
    await tester.tap(_add);
    await tester.pumpAndSettle();
    expect(find.text('add project failed: not a repository'), findsOneWidget);
    expect(find.byType(AddProjectDialog), findsOneWidget);
  });
}
