package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/MunifTanjim/argus/internal/adapter"
	"github.com/MunifTanjim/argus/internal/adapters"
	"github.com/MunifTanjim/argus/internal/api"
	"github.com/MunifTanjim/argus/internal/session"
	"github.com/MunifTanjim/argus/internal/shell"
	"github.com/MunifTanjim/argus/internal/transcript"
)

func newSessionCmd() *cobra.Command { return sessionCmd(localCallerFor, humanCallerFor) }

// callerInfo identifies this process to the node by PID and agent identity variables.
func callerInfo() api.CallerInfo {
	info := api.CallerInfo{PID: os.Getpid()}
	for _, name := range callerEnvNames() {
		if v, ok := os.LookupEnv(name); ok {
			if info.Env == nil {
				info.Env = map[string]string{}
			}
			info.Env[name] = v
		}
	}
	return info
}

func callerEnvNames() []string {
	var names []string
	for _, a := range adapters.All() {
		if ci, ok := a.(adapter.CallerIdentity); ok {
			names = append(names, ci.CallerEnv())
		}
		if pe, ok := a.(adapter.AgentProcessEnv); ok {
			names = append(names, pe.AgentProcessEnv()...)
		}
	}
	return names
}

type sessionRun func(cmd *cobra.Command, call caller, args []string, asJSON bool) error

func sessionSub(dial callerFor, use, short, example string, args cobra.PositionalArgs, setup func(*cobra.Command), run sessionRun) *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:           use,
		Short:         short,
		Example:       example,
		Args:          args,
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			call, closeConn, err := dial(cmd)
			if err != nil {
				return fail(cmd, err)
			}
			defer closeConn()
			if err := run(cmd, call, args, asJSON); err != nil {
				return fail(cmd, err)
			}
			return nil
		},
	}
	addSocketFlag(cmd.Flags())
	cmd.Flags().BoolVar(&asJSON, "json", false, "output as JSON")
	if setup != nil {
		setup(cmd)
	}
	return cmd
}

// dualSessionSub is sessionSub for a command that acts for an agent session
// when run inside one, through agent, and for the user otherwise, through
// user over the connection human gives. A non-nil requestID is a
// --request-id flag, which the user may not pass.
func dualSessionSub(dial, human callerFor, use, short, example string, args cobra.PositionalArgs, setup func(*cobra.Command), agent, user sessionRun, requestID *string) *cobra.Command {
	noDial := func(*cobra.Command) (caller, func(), error) { return nil, func() {}, nil }
	cmd := sessionSub(noDial, use, short, example, args, setup, func(cmd *cobra.Command, _ caller, args []string, asJSON bool) error {
		if err := runAsAgent(cmd, dial, agent, args, asJSON); !errors.Is(err, errNotAgent) {
			return err
		}
		if requestID != nil {
			if err := userRequestID(*requestID); err != nil {
				return err
			}
		}
		call, closeConn, err := human(cmd)
		if err != nil {
			return err
		}
		defer closeConn()
		return user(cmd, call, args, asJSON)
	})
	addGatewayFlags(cmd.Flags())
	return cmd
}

// errNotAgent is runAsAgent's report that the command is not running inside
// an agent session, so it may act for the user.
var errNotAgent = errors.New("not inside an agent session")

// runAsAgent runs agent over the local node. It returns errNotAgent when the
// calling process is not inside an agent session, or when no node listens on
// the local socket.
func runAsAgent(cmd *cobra.Command, dial callerFor, agent sessionRun, args []string, asJSON bool) error {
	call, closeConn, err := dial(cmd)
	if err == nil {
		err = agent(cmd, call, args, asJSON)
		closeConn()
		if rpcErr, ok := errors.AsType[*api.RPCError](err); !ok || rpcErr.Code != api.CodeNoCaller {
			return err
		}
	} else if !api.SocketAbsent(err) {
		return err
	}
	if err := notUser(); err != nil {
		return err
	}
	return errNotAgent
}

// notUser refuses to act for the user when an agent's session variable is
// set: the node cannot see the agent above a process in a sandbox with its
// own process IDs, and that agent must not act as the user.
func notUser() error {
	for _, a := range adapters.All() {
		ci, ok := a.(adapter.CallerIdentity)
		if !ok {
			continue
		}
		if name := ci.CallerEnv(); os.Getenv(name) != "" {
			return fmt.Errorf("%s is set, but argus finds no %s session running this command", name, a.AgentName())
		}
	}
	return nil
}

func sessionCmd(dial, human callerFor) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "session",
		Short: "List, spawn, message and control agent sessions",
		Long: `List, spawn, message and control agent sessions, inside an agent session
or from your own terminal. Inside an agent session, spawn, send and kill act for
that session; from your own terminal they act for you, as the TUI does. whoami,
reply and respond work only inside an agent session. open opens one session in
the TUI.

Session IDs have the form <node>:<agent>:<agent session id>, for example
home:claude:5f1c0e2a-... or home:opencode:ses_01J..., and are printed by list,
spawn and whoami.

The rest is for agent sessions. Messages are asynchronous. send and reply return a message ID immediately and
never wait. The recipient receives the message as a new prompt once it can take
one, and any reply arrives later as a new prompt in your own session.

reply answers a message by its ID: use the ID shown in the prompt you received.
A reply chain holds at most 4 messages. reply fails on the 4th message of a
chain: to continue, send a new message.
respond answers a question from a child session; the message names the exact
form to use. Permission prompts and plans go to the user in the child's
session, and respond cannot answer them.

Tasks: spawn --prompt sends the prompt to the child as a task message and prints
its ID on a "task <id>" line. The child reports its result with
  argus session reply <task-id> "<result>"
and the result arrives in the parent as a new prompt.`,
		SilenceUsage: true,
	}
	cmd.AddCommand(
		sessionWhoami(dial), sessionList(dial), sessionShow(dial), sessionSpawn(dial, human),
		sessionSend(dial, human), sessionReply(dial), sessionRespond(dial),
		sessionOutput(dial), sessionTranscript(dial), sessionKill(dial, human), sessionRename(dial),
		newSessionOpenCmd(),
	)
	return cmd
}

func sessionWhoami(dial callerFor) *cobra.Command {
	return sessionSub(dial, "whoami", "Print this session's ID",
		"  argus session whoami", cobra.NoArgs, nil,
		func(cmd *cobra.Command, call caller, _ []string, asJSON bool) error {
			var s session.Session
			if err := call(api.MethodOrchSessionCurrent, api.CallerParams{Caller: callerInfo()}, &s); err != nil {
				return err
			}
			if asJSON {
				return printJSON(s)
			}
			shell.StdOutF("%s\n", s.ID)
			return nil
		})
}

func sessionList(dial callerFor) *cobra.Command {
	return sessionSub(dial, "list", "List the sessions you can see",
		"  argus session list", cobra.NoArgs, nil,
		func(cmd *cobra.Command, call caller, _ []string, asJSON bool) error {
			var res api.OrchListResult
			if err := call(api.MethodOrchSessionList, api.OrchListParams{Caller: callerInfo(), All: true}, &res); err != nil {
				return err
			}
			if asJSON {
				return printJSON(res)
			}
			if len(res.Unreachable) > 0 {
				warn("unreachable nodes, their sessions are not listed: " + strings.Join(res.Unreachable, ", "))
			}
			rows := make([][]string, 0, len(res.Sessions))
			for _, s := range res.Sessions {
				rows = append(rows, []string{s.ID, orDash(s.Name), s.Agent, string(s.Status), parentLabel(s.Parent), orDash(s.Cwd)})
			}
			printTable([]string{"ID", "NAME", "AGENT", "STATUS", "PARENT", "CWD"}, rows)
			return nil
		})
}

func parentLabel(p *session.ParentRef) string {
	switch {
	case p == nil:
		return "-"
	case p.Gone:
		return "gone"
	}
	return orDash(p.ID)
}

func sessionShow(dial callerFor) *cobra.Command {
	return sessionSub(dial, "show <id>", "Show a session, its pending prompt and its queued messages",
		"  argus session show home:claude:5f1c0e2a", cobra.ExactArgs(1), nil,
		func(cmd *cobra.Command, call caller, args []string, asJSON bool) error {
			var res api.OrchGetResult
			if err := call(api.MethodOrchSessionGet, api.OrchTargetParams{Caller: callerInfo(), SessionID: args[0]}, &res); err != nil {
				return err
			}
			if asJSON {
				return printJSON(res)
			}
			s := res.Session
			var prompt, tool string
			if s.Interaction != nil {
				prompt, tool = string(s.Interaction.Kind), s.Interaction.ToolName
			}
			printFields(s.ID, [][2]string{
				{"id", s.ID}, {"name", s.Name}, {"agent", s.Agent}, {"status", string(s.Status)},
				{"cwd", s.Cwd}, {"parent", parentLabel(s.Parent)}, {"prompt", prompt}, {"tool", tool},
			})
			for _, m := range res.Queued {
				shell.StdOutF("%s  from %s  %s\n", m.ID, m.From.Key, firstLine(m.Body))
			}
			return nil
		})
}

func firstLine(s string) string {
	line, _, _ := strings.Cut(s, "\n")
	return line
}

func sessionSpawn(dial, human callerFor) *cobra.Command {
	var p api.OrchSpawnParams
	return dualSessionSub(dial, human, "spawn --agent <agent> [--cwd <dir>] [--name <name>] [--model <model>] [--node <id|label>] [--prompt <text>] [--request-id <id>]",
		"Start a new agent session",
		`  argus session spawn --agent claude --cwd /path/to/repo --name reviewer --prompt "Review the diff on this branch"`,
		cobra.NoArgs,
		func(cmd *cobra.Command) {
			cmd.Long = `Start a new agent session and print its session ID.

Inside an agent session, the new session is your child. With --prompt, the
prompt becomes the child's task message and a second line "task <id>" prints
that message's ID. The child reports with argus session reply <task-id>
"<result>", and the result arrives in your session as a new prompt. Do not wait
or poll for it. Prefer your native subagent tool when it can do the task. Use
spawn when the task needs a different agent, or when the user asks for an argus
session.

From your own terminal, the session starts as it does from the TUI: --prompt is
its first prompt, and --request-id is not accepted.`
			f := cmd.Flags()
			f.StringVar(&p.Agent, "agent", "", "agent to run: claude, codex or opencode")
			f.StringVar(&p.Cwd, "cwd", "", "working directory (default: the current directory)")
			f.StringVar(&p.Name, "name", "", "session name")
			f.StringVar(&p.Model, "model", "", "model to use")
			f.StringVar(&p.Node, "node", "", "ID or label of the node to start it on (default: this node); cwd refers to that node")
			f.StringVar(&p.Prompt, "prompt", "", "the new session's task message inside an agent session, else its first prompt")
			f.StringVar(&p.RequestID, "request-id", "", requestIDUsage)
			_ = cmd.MarkFlagRequired("agent")
		},
		func(cmd *cobra.Command, call caller, _ []string, asJSON bool) error {
			cwd, err := filepath.Abs(p.Cwd)
			if err != nil {
				return err
			}
			p.Cwd = cwd
			p.Caller = callerInfo()
			var res api.OrchSpawnResult
			if err := call(api.MethodOrchSessionSpawn, p, &res); err != nil {
				return err
			}
			if asJSON {
				return printJSON(res)
			}
			shell.StdOutF("%s\n", res.SessionID)
			if res.TaskID != "" {
				shell.StdOutF("task %s\n", res.TaskID)
			}
			return nil
		},
		func(cmd *cobra.Command, call caller, _ []string, asJSON bool) error {
			cwd, err := filepath.Abs(p.Cwd)
			if err != nil {
				return err
			}
			nodeID, err := userNodeID(call, p.Node, func() (string, error) { return localNodeID(cmd, dial) })
			if err != nil {
				return err
			}
			var res api.SpawnResult
			sp := api.SpawnParams{NodeID: nodeID, Name: p.Name, Cwd: cwd, Agent: p.Agent, Prompt: p.Prompt, Model: p.Model}
			if err := call(api.MethodSessionSpawn, sp, &res); err != nil {
				return err
			}
			id := res.AgentID
			if id == "" {
				id = res.SessionID
			}
			// The session started, so print its ID even when the wait fails:
			// a caller that retries on failure would start another.
			waitErr := awaitSession(call, id)
			if asJSON {
				if err := printJSON(api.OrchSpawnResult{SessionID: id}); err != nil {
					return err
				}
			} else {
				shell.StdOutF("%s\n", id)
			}
			return waitErr
		},
		&p.RequestID)
}

// spawnWait bounds how long a spawn from the user waits for its session to
// show up under the printed ID; spawnPoll is the gap between looks.
var spawnWait, spawnPoll = 30 * time.Second, 250 * time.Millisecond

// awaitSession waits until id names a live session, so that the next command
// can use the ID spawn prints. A Claude session lists under its ID only once
// Claude reports it.
func awaitSession(call caller, id string) error {
	deadline := time.Now().Add(spawnWait)
	for {
		_, err := pickSession(call, id)
		if err == nil {
			return nil
		}
		if !errors.Is(err, errNoSessionMatch) {
			return err
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("session %s started but did not show up within %s", id, spawnWait)
		}
		time.Sleep(spawnPoll)
	}
}

// localNodeID is the ID of the node on this machine's local socket.
func localNodeID(cmd *cobra.Command, dial callerFor) (string, error) {
	call, closeConn, err := dial(cmd)
	if err != nil {
		return "", err
	}
	defer closeConn()
	var res api.IdentifyResult
	if err := call(api.MethodNodeIdentify, nil, &res); err != nil {
		return "", err
	}
	return res.ID, nil
}

// userRequestID refuses a --request-id from the user: retries by request id
// are for agent sessions.
func userRequestID(id string) error {
	if id != "" {
		return errors.New("--request-id applies only inside an agent session")
	}
	return nil
}

// userNodeID resolves ref, a node ID or label, against the nodes call
// reaches. An empty ref is the node local names when call reaches several,
// else "" for the only node there is.
func userNodeID(call caller, ref string, local func() (string, error)) (string, error) {
	var res api.NodesListResult
	listErr := call(api.MethodNodesList, nil, &res)
	if ref == "" {
		if listErr != nil || len(res.Nodes) <= 1 {
			return "", nil
		}
		id, err := local()
		if err != nil {
			return "", fmt.Errorf("--node is required: argus reaches several nodes and no node runs on this machine: %w", err)
		}
		return id, nil
	}
	if listErr != nil {
		return "", fmt.Errorf("--node needs a gateway: %w", listErr)
	}
	var ids []string
	for _, n := range res.Nodes {
		if n.ID == ref {
			return ref, nil
		}
		if n.Label == ref {
			ids = append(ids, n.ID)
		}
	}
	switch len(ids) {
	case 0:
		return "", fmt.Errorf("unknown node: %s", ref)
	case 1:
		return ids[0], nil
	}
	return "", fmt.Errorf("node label %q is ambiguous: %s", ref, strings.Join(ids, ", "))
}

const requestIDUsage = "retry key: a repeat with the same id returns the first result instead of acting again"

func sessionSend(dial, human callerFor) *cobra.Command {
	var requestID string
	return dualSessionSub(dial, human, "send <id> <text> [--request-id <id>]", "Send a prompt to a session",
		`  argus session send home:opencode:ses_01J... "Run the tests and report failures"`,
		cobra.ExactArgs(2),
		func(cmd *cobra.Command) {
			cmd.Long = `Send text to a session as a prompt.

Inside an agent session, the text is a message from your session: send prints
its message ID at once, and the recipient gets it as a new prompt once it can
take one.

From your own terminal, the text is your prompt, as if you typed it in the
session. The ID can also be a session name. --request-id is not accepted.`
			cmd.Flags().StringVar(&requestID, "request-id", "", requestIDUsage)
		},
		func(cmd *cobra.Command, call caller, args []string, asJSON bool) error {
			var res api.OrchSendResult
			p := api.OrchSendParams{Caller: callerInfo(), SessionID: args[0], Text: args[1], RequestID: requestID}
			if err := call(api.MethodOrchMessageSend, p, &res); err != nil {
				return err
			}
			return printMessageID(res, asJSON)
		},
		func(cmd *cobra.Command, call caller, args []string, asJSON bool) error {
			s, err := pickSession(call, args[0])
			if err != nil {
				return err
			}
			var res api.InputResult
			if err := call(api.MethodSessionInput, api.InputParams{SessionID: s.ID, Text: args[1], Submit: true, Prepare: true}, &res); err != nil {
				return err
			}
			if asJSON {
				return printJSON(res)
			}
			warn(res.Warning)
			return nil
		},
		&requestID)
}

func sessionReply(dial callerFor) *cobra.Command {
	return sessionSub(dial, "reply <msg-id> <text>", "Reply to a message by its ID",
		`  argus session reply home:m-7f3a09c1 "Done, all tests pass"`,
		cobra.ExactArgs(2), nil,
		func(cmd *cobra.Command, call caller, args []string, asJSON bool) error {
			var res api.OrchSendResult
			if err := call(api.MethodOrchMessageReply, api.OrchReplyParams{Caller: callerInfo(), MessageID: args[0], Text: args[1]}, &res); err != nil {
				return err
			}
			return printMessageID(res, asJSON)
		})
}

func printMessageID(res api.OrchSendResult, asJSON bool) error {
	if asJSON {
		return printJSON(res)
	}
	shell.StdOutF("%s\n", res.MessageID)
	return nil
}

func sessionRespond(dial callerFor) *cobra.Command {
	var reason string
	var answers []string
	return sessionSub(dial, "respond <message-id> [deny]", "Answer a child session's interaction",
		`  argus session respond home:m-7f3a09c1 deny --reason "Ask the user instead"
  argus session respond home:m-7f3a09c1 --answer "Which database?=Postgres"`,
		cobra.RangeArgs(1, 2),
		func(cmd *cobra.Command) {
			f := cmd.Flags()
			f.StringVar(&reason, "reason", "", "reason shown to the child when denying")
			f.StringArrayVar(&answers, "answer", nil, `answer to a question as "<question>=<option label>"; repeat per question`)
		},
		func(cmd *cobra.Command, call caller, args []string, _ bool) error {
			p := api.OrchRespondParams{Caller: callerInfo(), MessageID: args[0], Reason: reason}
			if len(args) == 2 {
				p.Behavior = args[1]
			}
			if len(answers) > 0 {
				p.Answers = map[string]any{}
				for _, a := range answers {
					i := strings.LastIndex(a, "=")
					if i < 0 {
						return fmt.Errorf("--answer %q must be \"<question>=<option label>\"", a)
					}
					p.Answers[a[:i]] = a[i+1:]
				}
			}
			return call(api.MethodOrchInteractionRespond, p, nil)
		})
}

func sessionOutput(dial callerFor) *cobra.Command {
	return sessionSub(dial, "output <id>", "Print the session's last assistant reply",
		"  argus session output home:claude:5f1c0e2a", cobra.ExactArgs(1), nil,
		func(cmd *cobra.Command, call caller, args []string, asJSON bool) error {
			var res api.OrchOutputResult
			if err := call(api.MethodOrchSessionOutput, api.OrchTargetParams{Caller: callerInfo(), SessionID: args[0]}, &res); err != nil {
				return err
			}
			if asJSON {
				return printJSON(res)
			}
			shell.StdOutF("%s", res.Text)
			if !strings.HasSuffix(res.Text, "\n") {
				shell.StdOutF("\n")
			}
			return nil
		})
}

func sessionTranscript(dial callerFor) *cobra.Command {
	var last int
	return sessionSub(dial, "transcript <id> [--last N]", "Print a session's conversation transcript",
		"  argus session transcript home:claude:5f1c0e2a --last 10", cobra.ExactArgs(1),
		func(cmd *cobra.Command) {
			cmd.Flags().IntVar(&last, "last", 0, "only the last N entries (default: all)")
		},
		func(cmd *cobra.Command, call caller, args []string, asJSON bool) error {
			var res api.OrchTranscriptResult
			if err := call(api.MethodOrchSessionTranscript, api.OrchTranscriptParams{Caller: callerInfo(), SessionID: args[0], Last: last}, &res); err != nil {
				return err
			}
			if asJSON {
				return printJSON(res)
			}
			for _, e := range res.Entries {
				shell.StdOutF("[%s] %s\n", e.Kind, entryText(e))
			}
			return nil
		})
}

func entryText(e transcript.Entry) string {
	if e.Kind == transcript.EntryTool {
		return e.ToolName + ": " + e.InputPreview
	}
	return e.Text
}

func sessionRename(dial callerFor) *cobra.Command {
	return sessionSub(dial, "rename <id> <name>", "Rename any session",
		"  argus session rename home:claude:5f1c0e2a \"Review the API\"", cobra.ExactArgs(2), nil,
		func(cmd *cobra.Command, call caller, args []string, asJSON bool) error {
			var res api.SessionRenameResult
			if err := call(api.MethodOrchSessionRename, api.OrchRenameParams{SessionID: args[0], Name: args[1]}, &res); err != nil {
				return err
			}
			if asJSON {
				return printJSON(res)
			}
			if !res.Applied {
				shell.StdOutF("%s (the agent applies it later)\n", res.Name)
				return nil
			}
			shell.StdOutF("%s\n", res.Name)
			return nil
		})
}

func sessionKill(dial, human callerFor) *cobra.Command {
	return dualSessionSub(dial, human, "kill <id>", "Kill a session with every session below it",
		"  argus session kill home:claude:5f1c0e2a", cobra.ExactArgs(1),
		func(cmd *cobra.Command) {
			cmd.Long = `Kill a session with every session below it, and print the IDs killed.

Inside an agent session, you can kill your children and your own session. From
your own terminal, you can kill any session, and the ID can also be a session
name.`
		},
		func(cmd *cobra.Command, call caller, args []string, asJSON bool) error {
			var res api.OrchKillResult
			if err := call(api.MethodOrchSessionKill, api.OrchTargetParams{Caller: callerInfo(), SessionID: args[0]}, &res); err != nil {
				return err
			}
			if asJSON {
				return printJSON(res)
			}
			printKilled(res.Killed, res.NotKilled)
			return nil
		},
		func(cmd *cobra.Command, call caller, args []string, asJSON bool) error {
			s, err := pickSession(call, args[0])
			if err != nil {
				return err
			}
			var res api.SessionKillResult
			if err := call(api.MethodSessionKill, api.SessionRef{SessionID: s.ID}, &res); err != nil {
				return err
			}
			if asJSON {
				return printJSON(res)
			}
			printKilled(res.Killed, res.NotKilled)
			return nil
		}, nil)
}

func printKilled(killed, notKilled []string) {
	for _, id := range killed {
		shell.StdOutF("%s\n", id)
	}
	if len(notKilled) > 0 {
		warn("not killed, unreachable or failed: " + strings.Join(notKilled, ", "))
	}
}
