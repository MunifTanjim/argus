import 'package:argus/core/result.dart';
import 'package:argus/models/entry.dart';
import 'package:argus/state/tool_detail.dart';

/// A ToolDetailApi that returns a fixed body without any RPC.
class FakeToolDetailApi implements ToolDetailApi {
  FakeToolDetailApi([this._detail = const ToolDetail()]);
  final ToolDetail _detail;
  int calls = 0;

  @override
  Future<Result<ToolDetail>> fetch(ToolDetailRef ref, String toolId) async {
    calls++;
    return Result.ok(_detail);
  }
}
