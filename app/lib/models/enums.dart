enum SessionStatus { discovered, starting, working, awaitingInput, idle, dead, unknown }

SessionStatus statusFromWire(String? s) {
  switch (s) {
    case 'discovered':
      return SessionStatus.discovered;
    case 'starting':
      return SessionStatus.starting;
    case 'working':
      return SessionStatus.working;
    case 'awaiting_input':
      return SessionStatus.awaitingInput;
    case 'idle':
      return SessionStatus.idle;
    case 'dead':
      return SessionStatus.dead;
    default:
      return SessionStatus.unknown;
  }
}

enum SessionSource { discovered, spawned, hooked, unknown }

SessionSource sourceFromWire(String? s) {
  switch (s) {
    case 'discovered':
      return SessionSource.discovered;
    case 'spawned':
      return SessionSource.spawned;
    case 'hooked':
      return SessionSource.hooked;
    default:
      return SessionSource.unknown;
  }
}

enum TmuxServerKind { default_, argus, rex, rexArgus, unknown }

TmuxServerKind tmuxServerFromWire(String? s) {
  switch (s) {
    case 'default':
      return TmuxServerKind.default_;
    case 'argus':
      return TmuxServerKind.argus;
    case 'rex':
      return TmuxServerKind.rex;
    case 'rex-argus':
      return TmuxServerKind.rexArgus;
    default:
      return TmuxServerKind.unknown;
  }
}

/// terminal: the agent shows its own dialog in its terminal, which only the
/// terminal can answer.
enum InteractionKind { permission, question, plan, idle, terminal, unknown }

InteractionKind interactionKindFromWire(String? s) {
  switch (s) {
    case 'permission':
      return InteractionKind.permission;
    case 'question':
      return InteractionKind.question;
    case 'plan':
      return InteractionKind.plan;
    case 'idle':
      return InteractionKind.idle;
    case 'terminal':
      return InteractionKind.terminal;
    default:
      return InteractionKind.unknown;
  }
}

/// [detached]: the client lost the terminal's node, so the attach is gone;
/// only the client reports it, never a node.
enum TerminalExitReason { exited, evicted, detached }

// Absent/unknown reasons mean the attach simply ended, so default to exited
// (mirrors the node's empty-reason == process-exit contract).
TerminalExitReason terminalExitReasonFromWire(String? s) {
  switch (s) {
    case 'evicted':
      return TerminalExitReason.evicted;
    case 'detached':
      return TerminalExitReason.detached;
    default:
      return TerminalExitReason.exited;
  }
}

/// How argus sends input to a session. Mirrors the backend session.InputMode.
/// [InputMode.none] means argus cannot send a prompt; the wire value is
/// omitted in that case.
enum InputMode { none, pane, api }

InputMode inputModeFromWire(String? s) {
  switch (s) {
    case 'pane':
      return InputMode.pane;
    case 'api':
      return InputMode.api;
    default:
      return InputMode.none;
  }
}

enum FrontendKind { tmux, rex, vscode, external, unknown }

FrontendKind frontendFromWire(String? s) {
  switch (s) {
    case 'tmux':
      return FrontendKind.tmux;
    case 'rex':
      return FrontendKind.rex;
    case 'vscode':
      return FrontendKind.vscode;
    case 'external':
      return FrontendKind.external;
    default:
      return FrontendKind.unknown;
  }
}
