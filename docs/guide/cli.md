# Command Line

`argus session` lists and controls agent sessions from your own terminal. Agent
sessions use the same commands to work with each other.

argus must already be running on this machine. `spawn`, `send`, `kill` and
`open` reach every node that argus reaches. The other commands need a node on
this machine.

## Session IDs

A session ID has the form `<node>:<agent>:<agent session id>`, for example
`home:claude:5f1c0e2a-...`. `argus session list` prints the IDs. `open`, `send`
and `kill` also take a session name.

## Commands

```sh
argus session list
argus session show <id>
argus session output <id>
argus session transcript <id> --last 10
argus session rename <id> <name>
argus session open <id>
```

`output` prints the session's last reply. `open` opens one session in the TUI,
as described in [Open One Session](/guide/tui#open-one-session).

### Start a Session

```sh
argus session spawn --agent claude --cwd ~/src/argus --prompt "Fix the login flow"
```

The session starts as it does from the TUI, and the command prints its ID once
other commands can use it. `--prompt` is its first prompt. `--cwd` defaults to
the current directory. `--name` and `--model` set its name and model. `--node`
starts it on another node, by ID or label, and `--cwd` then refers to that node.

### Send a Prompt

```sh
argus session send fix-login "Run the tests"
```

The text reaches the session as your prompt, as if you typed it there.

### Kill a Session

```sh
argus session kill fix-login
```

This kills the session and every session it started, and prints their IDs.

## Inside an Agent Session

Run from inside an agent session, `spawn`, `send` and `kill` act for that
session: a spawned session becomes its child, `send` delivers a message, and a
session can kill only its children and itself. `argus session --help` describes
these rules.
