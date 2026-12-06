package antigravity

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/MunifTanjim/argus/internal/adapter/hookset"
)

// argusHookSet is the top-level key argus owns in hooks.json; other sets are preserved.
const argusHookSet = "argus"

var DefaultHookEvents = []string{
	"SessionStart",
	"PreInvocation",
	"Stop",
	"PreToolUse",
	"PostToolUse",
}

// askQuestionTool is the only tool argus hooks: PreToolUse shows its question,
// PostToolUse takes the question down.
const askQuestionTool = "ask_question"

// hookMatcher limits the tool events to ask_question. Lifecycle events have no
// matcher.
func hookMatcher(event string) string {
	if isToolEvent(event) {
		return askQuestionTool
	}
	return ""
}

// isToolEvent reports whether agy expects an event's handlers wrapped in
// {matcher, hooks} groups. Lifecycle events take a flat handler list; agy 1.5
// rejects a grouped lifecycle entry ("command hook must specify 'command'").
func isToolEvent(event string) bool {
	return event == "PreToolUse" || event == "PostToolUse"
}

func hookTimeout(string) int { return 5 }

func managedCommand(argusBin, event string) string {
	return hookset.ManagedCommand(argusBin, Agent, event)
}

// store is one on-disk hooks.json backend. load returns os.IsNotExist for a missing file.
type store struct {
	path string
	load func() (hookset.Map, error)
	save func(hookset.Map) error
}

func newStore(path string) store {
	return store{
		path: path,
		load: func() (hookset.Map, error) {
			top, err := readTop(path)
			if err != nil {
				return nil, err
			}
			hooks := hookset.Map{}
			if raw, ok := top[argusHookSet]; ok && len(raw) > 0 {
				defs, _, err := splitSet(raw)
				if err != nil {
					return nil, fmt.Errorf("parse %s set: %w", argusHookSet, err)
				}
				hooks = defs
			}
			return hooks, nil
		},
		save: func(hooks hookset.Map) error { return saveToPath(path, hooks) },
	}
}

func specFor(s store) hookset.Spec {
	return hookset.Spec{
		Marker:        hookset.ManagedMarker,
		MatcherFor:    hookMatcher,
		Command:       managedCommand,
		Timeout:       hookTimeout,
		DefaultEvents: DefaultHookEvents,
		Load:          s.load,
		Save:          s.save,
	}
}

// agy-legacy: the primary store serves agy 1.0.x only; agy 1.5.25 reads the
// secondary (config) file.
func stores() ([]store, error) {
	primary, err := hooksJSONPath()
	if err != nil {
		return nil, err
	}
	secondary, err := configHooksJSONPath()
	if err != nil {
		return nil, err
	}
	return []store{newStore(primary), newStore(secondary)}, nil
}

// Install adds argus's managed hooks to both hook files. Idempotent.
func Install(argusBin string, events []string) error {
	all, err := stores()
	if err != nil {
		return err
	}
	for _, s := range all {
		if err := specFor(s).Install(argusBin, events); err != nil {
			return err
		}
	}
	return nil
}

// Reconcile aligns managed hooks with DefaultHookEvents, installing them into
// any store that lacks them.
func Reconcile(argusBin string) ([]string, error) {
	all, err := stores()
	if err != nil {
		return nil, err
	}

	type storeState struct {
		s          store
		hasManaged bool
	}
	states := make([]storeState, 0, len(all))
	anyOptedIn := false

	for _, s := range all {
		hooks, err := s.load()
		if err != nil {
			if os.IsNotExist(err) {
				states = append(states, storeState{s: s})
				continue
			}
			return nil, err
		}
		// agy-legacy: rewrites hooks that argus wrote before agy 1.5.
		if legacy, err := hasGroupedLifecycle(s.path); err != nil {
			return nil, err
		} else if legacy {
			if err := s.save(hooks); err != nil {
				return nil, err
			}
		}
		managed := specFor(s).AnyManaged(hooks)
		states = append(states, storeState{s: s, hasManaged: managed})
		if managed {
			anyOptedIn = true
		}
	}

	if !anyOptedIn {
		if err := Install(argusBin, DefaultHookEvents); err != nil {
			return nil, err
		}
		return slices.Clone(DefaultHookEvents), nil
	}

	addedSet := map[string]bool{}
	for _, ss := range states {
		if ss.hasManaged {
			newAdded, err := specFor(ss.s).Reconcile(argusBin)
			if err != nil {
				return nil, err
			}
			for _, ev := range newAdded {
				addedSet[ev] = true
			}
		} else {
			if err := specFor(ss.s).Install(argusBin, DefaultHookEvents); err != nil {
				return nil, err
			}
		}
	}

	if len(addedSet) == 0 {
		return nil, nil
	}
	added := make([]string, 0, len(addedSet))
	for ev := range addedSet {
		added = append(added, ev)
	}
	return added, nil
}

// Uninstall removes argus-managed hooks from both hook files. Removes a file if it becomes empty.
func Uninstall() error {
	all, err := stores()
	if err != nil {
		return err
	}
	for _, s := range all {
		if err := specFor(s).Uninstall(); err != nil {
			return err
		}
	}
	return nil
}

// agy-legacy: the agy 1.0.x path. The CLI uses its folder to decide if agy is
// set up, so change the check before moving this to configHooksJSONPath.
func SettingsPath() (string, error) { return hooksJSONPath() }

// readTop reads hooks.json into a set-name → raw map. A missing file returns
// os.IsNotExist; an empty file yields an empty map.
func readTop(path string) (map[string]json.RawMessage, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	top := map[string]json.RawMessage{}
	if len(strings.TrimSpace(string(b))) == 0 {
		return top, nil
	}
	if err := json.Unmarshal(b, &top); err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}
	return top, nil
}

// splitSet separates an agy hook set into event-definition arrays and scalar
// members (e.g. "enabled"), preserving both. Flat handlers read as one-handler
// groups, so callers see one shape.
func splitSet(raw json.RawMessage) (hookset.Map, map[string]json.RawMessage, error) {
	defs, extras, _, err := splitSetShape(raw)
	return defs, extras, err
}

// splitSetShape is splitSet that also reports a lifecycle event written in the
// grouped shape that agy 1.5 rejects.
func splitSetShape(raw json.RawMessage) (defs hookset.Map, extras map[string]json.RawMessage, groupedLifecycle bool, err error) {
	obj := map[string]json.RawMessage{}
	if err := json.Unmarshal(raw, &obj); err != nil {
		return nil, nil, false, err
	}
	defs = hookset.Map{}
	extras = map[string]json.RawMessage{}
	for k, v := range obj {
		if !isJSONArray(v) {
			extras[k] = v
			continue
		}
		groups, grouped, err := parseEventEntries(v)
		if err != nil {
			return nil, nil, false, err
		}
		if grouped && !isToolEvent(k) {
			groupedLifecycle = true
		}
		defs[k] = groups
	}
	return defs, extras, groupedLifecycle, nil
}

// parseEventEntries reads an event array whose elements are either groups
// ({matcher, hooks}) or flat handlers ({type, command, timeout}).
func parseEventEntries(raw json.RawMessage) (groups []hookset.Group, grouped bool, err error) {
	var elems []json.RawMessage
	if err := json.Unmarshal(raw, &elems); err != nil {
		return nil, false, err
	}
	for _, el := range elems {
		var probe struct {
			Hooks json.RawMessage `json:"hooks"`
		}
		if err := json.Unmarshal(el, &probe); err != nil {
			return nil, false, err
		}
		if probe.Hooks != nil {
			var g hookset.Group
			if err := json.Unmarshal(el, &g); err != nil {
				return nil, false, err
			}
			groups = append(groups, g)
			grouped = true
			continue
		}
		var c hookset.Cmd
		if err := json.Unmarshal(el, &c); err != nil {
			return nil, false, err
		}
		groups = append(groups, hookset.Group{Hooks: []hookset.Cmd{c}})
	}
	return groups, grouped, nil
}

// encodeEvent writes an event in the shape agy expects for it.
func encodeEvent(event string, groups []hookset.Group) (json.RawMessage, error) {
	if isToolEvent(event) {
		return hookset.MarshalNoEscape(groups)
	}
	cmds := []hookset.Cmd{}
	for _, g := range groups {
		cmds = append(cmds, g.Hooks...)
	}
	return hookset.MarshalNoEscape(cmds)
}

// agy-legacy: needed only to migrate hooks written before agy 1.5.
// hasGroupedLifecycle reports whether path's argus set holds a lifecycle event
// in the grouped shape (written by argus before agy 1.5).
func hasGroupedLifecycle(path string) (bool, error) {
	top, err := readTop(path)
	if err != nil {
		if os.IsNotExist(err) {
			return false, nil
		}
		return false, err
	}
	raw, ok := top[argusHookSet]
	if !ok || len(raw) == 0 {
		return false, nil
	}
	_, _, legacy, err := splitSetShape(raw)
	if err != nil {
		return false, fmt.Errorf("parse %s set: %w", argusHookSet, err)
	}
	return legacy, nil
}

func isJSONArray(raw json.RawMessage) bool {
	for _, b := range raw {
		switch b {
		case ' ', '\t', '\n', '\r':
			continue
		case '[':
			return true
		default:
			return false
		}
	}
	return false
}

// saveToPath writes the argus set back, preserving other sets. Removes the set/file when empty.
func saveToPath(path string, hooks hookset.Map) error {
	top, err := readTop(path)
	if os.IsNotExist(err) {
		top = map[string]json.RawMessage{}
	} else if err != nil {
		return err
	}
	if len(hooks) == 0 {
		delete(top, argusHookSet)
	} else {
		// Preserve scalar members; force "enabled": true so agy runs the hooks.
		extras := map[string]json.RawMessage{}
		if raw, ok := top[argusHookSet]; ok && len(raw) > 0 {
			if _, ex, err := splitSet(raw); err == nil {
				extras = ex
			}
		}
		setObj := map[string]json.RawMessage{}
		for k, v := range extras {
			setObj[k] = v
		}
		setObj["enabled"] = json.RawMessage("true")
		for event, groups := range hooks {
			gb, err := encodeEvent(event, groups)
			if err != nil {
				return err
			}
			setObj[event] = gb
		}
		raw, err := hookset.MarshalNoEscape(setObj)
		if err != nil {
			return err
		}
		top[argusHookSet] = raw
	}
	if len(top) == 0 {
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			return err
		}
		return nil
	}
	out, err := hookset.MarshalIndentNoEscape(top)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return os.WriteFile(path, out, 0o600)
}
