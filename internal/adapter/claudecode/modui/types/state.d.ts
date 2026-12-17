declare module 'claude-code' {
  interface PluginState {
    'argus-ui': {
      // Whether a click opened a message's frame, by row and place in it. Kept
      // for the session only: a resumed session draws every frame folded.
      open: StateFamily<boolean>
    }
  }
}
