package config

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/spf13/viper"
	"go.yaml.in/yaml/v3"

	"github.com/MunifTanjim/argus/internal/api"
)

// Config is the resolved argus configuration. Precedence: flags > env > file > defaults.
type Config struct {
	Socket string
	Bin    string // argus binary that agent hooks invoke
	Token  string // shared gateway token: presented by clients/nodes, required by the gateway
	// Mode selects the run topology: "node", "gateway", or empty to infer from URL/token.
	Mode      string
	Gateway   GatewayConfig
	Node      NodeConfig
	Push      PushConfig
	Log       LogConfig
	Tunnel    TunnelConfig
	Tmux      TmuxConfig
	Mux       MuxConfig
	Rex       RexConfig
	E2EE      E2EEConfig
	Lock      LockConfig
	Workspace WorkspaceConfig
	TUI       TUIConfig
	MCP       MCPConfig
	P2P       P2PConfig
	Screen    ScreenConfig
	// LuaPath is the init.lua to load; empty when config is off.
	LuaPath string
}

// WorkspaceConfig tunes workspace (git worktree) management.
type WorkspaceConfig struct {
	// WorktreeDirTemplate is the Go-template path for a new worktree, resolved
	// relative to the project's main working tree. Vars: {{.Repo.Name}},
	// {{.Branch.Name}}, {{.Branch.Slug}}.
	WorktreeDirTemplate string
	// IssueBranchTemplate names the branch of a workspace created from an
	// issue. Vars: {{.Issue.Number}}, {{.Issue.Title}}, {{.Issue.Slug}}.
	IssueBranchTemplate string
	// AutoAdoptDirs bounds automatic adoption: a session or worktree outside
	// every listed directory is not recorded. A leading "~" is the home
	// directory; an empty list turns automatic adoption off.
	AutoAdoptDirs []string
}

type TUIConfig struct {
	// KeyTimeout is how long a key that also starts a longer mapping waits for
	// the next key.
	KeyTimeout time.Duration
	// LeaderKey is the key that `<Leader>` stands for in keymaps.
	LeaderKey string
	// Mouse captures the mouse on every screen when on. When off, the terminal
	// keeps text selection, and only the live screen takes the wheel.
	Mouse MouseMode
	// VerboseTranscript shows groups of thinking and tool calls expanded by
	// default instead of folded into a one-line summary.
	VerboseTranscript bool
	// GroupSummary is how a folded group reads: the node's summary words, or an
	// icon and count per kind.
	GroupSummary GroupSummaryStyle
	// Keymaps is tui.keymap as written: screen → key sequence → mapping.
	Keymaps map[string]map[string]Mapping
}

type GroupSummaryStyle string

const (
	GroupSummaryText  GroupSummaryStyle = "text"
	GroupSummaryIcons GroupSummaryStyle = "icons"
)

type MouseMode string

const (
	MouseOff MouseMode = "off"
	MouseOn  MouseMode = "on"
)

type GatewayConfig struct {
	URL        string
	ListenAddr string
}

type NodeConfig struct {
	ID    string
	Label string
}

type PushConfig struct {
	Desktop DesktopConfig
	Mobile  MobileConfig
}

type DesktopConfig struct {
	Enabled bool // render native desktop notifications on this node (opt-in)
}

// MobileConfig tunes device (mobile) push delivery.
type MobileConfig struct {
	// Delay is the grace period before a mobile push fires. 0 (default) or any
	// non-positive value fires immediately. Re-checked when it elapses: sent
	// only if the session is still awaiting input or idle.
	Delay time.Duration
}

type LogConfig struct {
	Level  string
	Format string
}

type TunnelConfig struct {
	Provider   string
	Cloudflare CloudflareConfig
	External   ExternalConfig
	Zrok       ZrokConfig
	Ngrok      NgrokConfig
}

type CloudflareConfig struct {
	Token      string
	TunnelName string
	Hostname   string
}

type ExternalConfig struct {
	URL string // gateway's public URL when the tunnel is managed outside argus
}

type ZrokConfig struct {
	Name string // reserved name selection ("namespace:name" or "name") for a stable URL
}

type NgrokConfig struct {
	Domain string // reserved/custom domain ("" => the account's static dev domain)
}

// TmuxConfig names the tmux mirror sessions spawned for terminal.* calls. The
// prefix and suffix wrap the "argus-mirror-<termID>" marker so a reaper can
// match them without touching unrelated sessions.
type TmuxConfig struct {
	MirrorSessionPrefix string
	MirrorSessionSuffix string
}

// MuxKind names a kind of terminal multiplexer.
type MuxKind string

const (
	MuxTmux MuxKind = "tmux"
	MuxRex  MuxKind = "rex"
)

// allMuxKinds lists every kind.
var allMuxKinds = []MuxKind{MuxTmux, MuxRex}

// MuxConfig chooses the terminal multiplexers that the node uses. Each kind has
// the user's own server and a private server for argus.
type MuxConfig struct {
	// Discover lists the kinds whose servers the node scans for agent sessions.
	// The private server of Spawn and of Terminal is scanned even when its kind
	// is not listed.
	Discover []MuxKind
	// Spawn is the kind whose private server sessions.spawn creates sessions on.
	// Empty means tmux.
	Spawn MuxKind
	// Terminal is the kind for the terminals that argus creates. Empty means tmux.
	Terminal MuxKind
}

// RexConfig configures Rex.
type RexConfig struct {
	// Path is the rex CLI. Empty looks in the macOS app, then for rex on PATH.
	Path string
}

// E2EE enables the blind-relay end-to-end-encrypted transport. Off by default; must be set on gateway, node, and client to opt the fleet in.
type E2EEConfig struct {
	Enabled bool
}

// MCPConfig configures the node's local MCP server. Port 0 disables it.
type MCPConfig struct {
	Port int
}

// P2PConfig configures direct client-to-node links.
type P2PConfig struct {
	Listen    []string // addresses the node listens on for direct clients
	Advertise []string // URLs announced to clients, overriding derived ones
	Enabled   bool
	// Endpoints and SSH are client-side overrides keyed by node id or label.
	Endpoints  map[string][]string
	SSH        map[string]string
	SSHCommand string
}

// ScreenConfig configures the screen kinds a node serves. It is not read from
// config.yaml: FromViper fills it with DefaultScreenConfig, and the node
// reads the screen.* keys of init.lua at start (node.LoadScreenConfig).
type ScreenConfig struct {
	Disabled bool
	// Connectors names the active connector of each platform.
	Connectors map[string]string
	ServeSim   ServeSimConfig
}

// ServeSimConfig configures the serve-sim iOS connector.
type ServeSimConfig struct {
	Command []string // serve-sim launcher; the device UDID and flags are appended
}

// DefaultScreenConfig returns the screen settings every node uses: not
// disabled, iOS through serve-sim, serve-sim 0.1.51 through npx.
func DefaultScreenConfig() ScreenConfig {
	return ScreenConfig{
		Connectors: map[string]string{api.ScreenPlatformIOS: api.ScreenConnectorServeSim},
		ServeSim:   ServeSimConfig{Command: []string{"npx", "-y", "serve-sim@0.1.51"}},
	}
}

// Lock.Genesis is the base64 trust-log genesis this install is pinned to; "" = not configured (open/TOFU).
type LockConfig struct {
	Genesis string
}

func DefaultSocket() string { return GetRuntimePath("argus.sock") }

// defaults are the built-in fallback values for unset keys.
var defaults = map[string]any{
	"socket":                          DefaultSocket(),
	"bin":                             "argus",
	"token":                           "",
	"gateway.url":                     "",
	"gateway.listen-addr":             ":8443",
	"mode":                            "",
	"node.id":                         "",
	"node.label":                      "",
	"push.desktop.enabled":            false,
	"push.mobile.delay":               "0s",
	"log.level":                       "info",
	"log.format":                      "pretty",
	"tunnel.provider":                 "",
	"tunnel.cloudflare.token":         "",
	"tunnel.cloudflare.tunnel-name":   "",
	"tunnel.cloudflare.hostname":      "",
	"tunnel.external.url":             "",
	"tunnel.zrok.name":                "",
	"tunnel.ngrok.domain":             "",
	"tmux.mirror-session-prefix":      "_",
	"tmux.mirror-session-suffix":      "_",
	"mux.discover":                    []string{"tmux", "rex"},
	"mux.spawn":                       "tmux",
	"mux.terminal":                    "tmux",
	"rex.path":                        "",
	"e2ee.enabled":                    false,
	"lock.genesis":                    "",
	"workspace.worktree-dir-template": ".worktrees/{{.Branch.Slug}}",
	"workspace.issue-branch-template": "issue-{{.Issue.Number}}-{{.Issue.Slug}}",
	"workspace.auto-adopt-dirs":       []string{"~"},
	"tui.key-timeout":                 "1s",
	"tui.leader-key":                  "<Space>",
	"tui.mouse":                       "on",
	"tui.verbose-transcript":          false,
	"tui.group-summary":               "icons",
	"mcp.port":                        7734,
	"p2p.listen":                      []string{},
	"p2p.advertise":                   []string{},
	"p2p.enabled":                     true,
	"p2p.endpoints":                   map[string][]string{},
	"p2p.ssh":                         map[string]string{},
	"p2p.ssh-command":                 "argus bridge",
}

// Load configures v with argus's defaults, env binding, and config file. configPath,
// when non-empty, is read instead of the default ConfigDir/config.yaml. skipFile skips
// reading any config file, leaving only defaults and env.
// A missing default file is not an error; a missing explicit configPath is.
func Load(v *viper.Viper, configPath string, skipFile bool) error {
	for key, val := range defaults {
		v.SetDefault(key, val)
	}

	v.SetEnvPrefix("ARGUS")
	v.SetEnvKeyReplacer(strings.NewReplacer(".", "_", "-", "_"))
	for key := range defaults {
		// Workspace settings come only from the config file.
		if !strings.HasPrefix(key, "workspace.") {
			_ = v.BindEnv(key)
		}
	}
	// Preserve historical env var names where the derived ARGUS_<KEY_PATH> would differ.
	_ = v.BindEnv("tunnel.cloudflare.token", "ARGUS_CLOUDFLARE_TOKEN")
	_ = v.BindEnv("tunnel.cloudflare.tunnel-name", "ARGUS_CLOUDFLARE_TUNNEL_NAME")
	_ = v.BindEnv("tunnel.cloudflare.hostname", "ARGUS_CLOUDFLARE_HOSTNAME")
	_ = v.BindEnv("tunnel.external.url", "ARGUS_EXTERNAL_URL")
	_ = v.BindEnv("tunnel.zrok.name", "ARGUS_ZROK_NAME")
	_ = v.BindEnv("tunnel.ngrok.domain", "ARGUS_NGROK_DOMAIN")

	if skipFile {
		return nil
	}

	v.SetConfigType("yaml")
	if configPath != "" {
		v.SetConfigFile(configPath)
	} else {
		v.SetConfigName("config")
		v.AddConfigPath(ConfigDir)
	}

	if err := v.ReadInConfig(); err != nil {
		if configPath != "" {
			return fmt.Errorf("read config %s: %w", configPath, err)
		}
		var notFound viper.ConfigFileNotFoundError
		if !errors.As(err, &notFound) {
			return fmt.Errorf("read config: %w", err)
		}
		return nil
	}
	return checkNodeNames(v.ConfigFileUsed())
}

// checkNodeNames refuses p2p.ssh and p2p.endpoints names, in the config file
// at path, that differ only by case: names match nodes case-insensitively,
// and the config keeps only one of them.
func checkNodeNames(path string) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("read config %s: %w", path, err)
	}
	var top map[string]any
	if yaml.Unmarshal(b, &top) != nil {
		return nil // viper already read it; nothing more to check
	}
	p2p := stringKeys(lookupFold(top, "p2p"))
	for _, name := range []string{"ssh", "endpoints"} {
		m := stringKeys(lookupFold(p2p, name))
		keys := slices.Sorted(maps.Keys(m))
		seen := map[string]string{}
		for _, k := range keys {
			if prev, ok := seen[strings.ToLower(k)]; ok {
				return fmt.Errorf("p2p.%s: node names %q and %q differ only by case; node names are matched case-insensitively", name, prev, k)
			}
			seen[strings.ToLower(k)] = k
		}
	}
	return nil
}

// stringKeys returns v as a map with string keys. A YAML map whose keys are
// not all strings, as with a bare-number node name, decodes with any keys.
func stringKeys(v any) map[string]any {
	switch m := v.(type) {
	case map[string]any:
		return m
	case map[any]any:
		out := make(map[string]any, len(m))
		for k, v := range m {
			out[fmt.Sprint(k)] = v
		}
		return out
	}
	return nil
}

// lookupFold returns m's value under key, matched case-insensitively.
func lookupFold(m map[string]any, key string) any {
	for k, v := range m {
		if strings.EqualFold(k, key) {
			return v
		}
	}
	return nil
}

// Validate checks resolved values for constraints that would otherwise fail
// opaquely at runtime. Returns the first problem found.
func (c Config) Validate() error {
	// tmux session names cannot contain ':' or '.' (target-spec separators), so a
	// mirror-session affix carrying either would silently break mirror creation.
	for _, a := range []struct{ name, val string }{
		{"tmux.mirror-session-prefix", c.Tmux.MirrorSessionPrefix},
		{"tmux.mirror-session-suffix", c.Tmux.MirrorSessionSuffix},
	} {
		if strings.ContainsAny(a.val, ":.") {
			return fmt.Errorf("%s %q must not contain ':' or '.' (tmux session name constraint)", a.name, a.val)
		}
	}
	for _, k := range c.Mux.Discover {
		if !k.valid() {
			return fmt.Errorf("mux.discover: unknown kind %q (valid: %s)", k, muxKindList())
		}
	}
	for _, k := range []struct {
		name string
		val  MuxKind
	}{{"mux.spawn", c.Mux.Spawn}, {"mux.terminal", c.Mux.Terminal}} {
		if _, err := ParseMuxKind(string(k.val)); err != nil {
			return fmt.Errorf("%s: %w", k.name, err)
		}
	}
	if m := c.TUI.Mouse; m != MouseOn && m != MouseOff {
		return fmt.Errorf("tui.mouse %q must be %q or %q", m, MouseOn, MouseOff)
	}
	if g := c.TUI.GroupSummary; g != GroupSummaryText && g != GroupSummaryIcons {
		return fmt.Errorf("tui.group-summary %q must be %q or %q", g, GroupSummaryText, GroupSummaryIcons)
	}
	if c.MCP.Port < 0 || c.MCP.Port > 65535 {
		return fmt.Errorf("mcp.port %d must be between 0 and 65535", c.MCP.Port)
	}
	return nil
}

// FromViper reads resolved values out of v into a Config. Explicit Get calls (not
// Unmarshal) keep bound-flag precedence predictable.
func FromViper(v *viper.Viper) Config {
	return Config{
		Socket: v.GetString("socket"),
		Bin:    v.GetString("bin"),
		Token:  v.GetString("token"),
		Mode:   v.GetString("mode"),
		Gateway: GatewayConfig{
			URL:        v.GetString("gateway.url"),
			ListenAddr: v.GetString("gateway.listen-addr"),
		},
		Node: NodeConfig{
			ID:    v.GetString("node.id"),
			Label: v.GetString("node.label"),
		},
		Push: PushConfig{
			Desktop: DesktopConfig{
				Enabled: v.GetBool("push.desktop.enabled"),
			},
			Mobile: MobileConfig{
				Delay: v.GetDuration("push.mobile.delay"),
			},
		},
		Log: LogConfig{
			Level:  v.GetString("log.level"),
			Format: v.GetString("log.format"),
		},
		Tunnel: TunnelConfig{
			Provider: v.GetString("tunnel.provider"),
			Cloudflare: CloudflareConfig{
				Token:      v.GetString("tunnel.cloudflare.token"),
				TunnelName: v.GetString("tunnel.cloudflare.tunnel-name"),
				Hostname:   v.GetString("tunnel.cloudflare.hostname"),
			},
			External: ExternalConfig{
				URL: v.GetString("tunnel.external.url"),
			},
			Zrok: ZrokConfig{
				Name: v.GetString("tunnel.zrok.name"),
			},
			Ngrok: NgrokConfig{
				Domain: v.GetString("tunnel.ngrok.domain"),
			},
		},
		Tmux: TmuxConfig{
			MirrorSessionPrefix: v.GetString("tmux.mirror-session-prefix"),
			MirrorSessionSuffix: v.GetString("tmux.mirror-session-suffix"),
		},
		Mux: MuxConfig{
			Discover: muxKinds(v.GetStringSlice("mux.discover")),
			Spawn:    MuxKind(v.GetString("mux.spawn")),
			Terminal: MuxKind(v.GetString("mux.terminal")),
		},
		Rex: RexConfig{
			Path: v.GetString("rex.path"),
		},
		E2EE: E2EEConfig{
			Enabled: v.GetBool("e2ee.enabled"),
		},
		Lock: LockConfig{
			Genesis: v.GetString("lock.genesis"),
		},
		Workspace: WorkspaceConfig{
			WorktreeDirTemplate: v.GetString("workspace.worktree-dir-template"),
			IssueBranchTemplate: v.GetString("workspace.issue-branch-template"),
			AutoAdoptDirs:       v.GetStringSlice("workspace.auto-adopt-dirs"),
		},
		TUI: TUIConfig{
			KeyTimeout:        v.GetDuration("tui.key-timeout"),
			LeaderKey:         v.GetString("tui.leader-key"),
			Mouse:             MouseMode(v.GetString("tui.mouse")),
			VerboseTranscript: v.GetBool("tui.verbose-transcript"),
			GroupSummary:      GroupSummaryStyle(v.GetString("tui.group-summary")),
		},
		MCP: MCPConfig{
			Port: v.GetInt("mcp.port"),
		},
		P2P: P2PConfig{
			Listen:     v.GetStringSlice("p2p.listen"),
			Advertise:  v.GetStringSlice("p2p.advertise"),
			Enabled:    v.GetBool("p2p.enabled"),
			Endpoints:  v.GetStringMapStringSlice("p2p.endpoints"),
			SSH:        v.GetStringMapString("p2p.ssh"),
			SSHCommand: v.GetString("p2p.ssh-command"),
		},
		Screen: DefaultScreenConfig(),
	}
}

func (k MuxKind) valid() bool { return slices.Contains(allMuxKinds, k) }

// ParseMuxKind returns the kind named s, or tmux when s is empty. An unknown
// name is an error that lists the valid kinds.
func ParseMuxKind(s string) (MuxKind, error) {
	k := orTmux(MuxKind(s))
	if !k.valid() {
		return "", fmt.Errorf("unknown kind %q (valid: %s)", s, muxKindList())
	}
	return k, nil
}

func muxKindList() string {
	names := make([]string, len(allMuxKinds))
	for i, k := range allMuxKinds {
		names[i] = string(k)
	}
	return strings.Join(names, ", ")
}

func muxKinds(names []string) []MuxKind {
	out := make([]MuxKind, 0, len(names))
	for _, n := range names {
		if n = strings.TrimSpace(n); n != "" {
			out = append(out, MuxKind(n))
		}
	}
	return out
}

// Discovers reports whether the node scans the servers of kind k.
func (c MuxConfig) Discovers(k MuxKind) bool { return slices.Contains(c.Discover, k) }

// SpawnKind is Spawn, or tmux when Spawn is empty.
func (c MuxConfig) SpawnKind() MuxKind { return orTmux(c.Spawn) }

// TerminalKind is Terminal, or tmux when Terminal is empty.
func (c MuxConfig) TerminalKind() MuxKind { return orTmux(c.Terminal) }

func orTmux(k MuxKind) MuxKind {
	if k == "" {
		return MuxTmux
	}
	return k
}
