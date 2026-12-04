import '../data/transcript_disk_cache.dart';
import 'transcript.dart';

/// Shows the on-disk copy of a transcript until the node's catch-up arrives.
Future<void> restoreTranscript(
  TranscriptDiskCache cache,
  TranscriptNotifier store, {
  required String diskKey,
  String? agentSessionId,
}) async {
  final entries = await cache.load(diskKey, agentSessionId: agentSessionId);
  if (entries != null) store.restore(entries);
}

/// Saves transcripts that came from the node; never a disk-restored or
/// mid-sync state.
void persistTranscript(
  TranscriptDiskCache cache,
  TranscriptState? prev,
  TranscriptState next, {
  required String diskKey,
  String? agentSessionId,
}) {
  if (!next.loaded || next.fromDisk || next.syncing) return;
  if (identical(prev?.entries, next.entries)) return;
  cache.save(diskKey, agentSessionId: agentSessionId, entries: next.entries);
}
