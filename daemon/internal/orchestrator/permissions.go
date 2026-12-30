package orchestrator

// Per-orchestrator permissions: which projects and which groups of Reck
// tools an orchestrator may use, whether it gets reports, and its own
// launch preferences and instructions. They are stored in its entry of
// orchestrators.json and enforced in the tool layer, keyed by the token
// the calling pane presents (see Controller.toolsForBearer); nothing the
// model writes can choose them. They bind the Reck tools only: the
// orchestrator's own shell is not sandboxed.

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/rudie-verweij/reck-connect/daemon/internal/config"
	"github.com/rudie-verweij/reck-connect/proto"
)

// Permissions are one orchestrator's permissions; see
// proto.OrchestratorPermissions. A JSON document missing a field keeps
// that field's default.
type Permissions proto.OrchestratorPermissions

// Action is a group of Reck tools.
type Action string

const (
	ActionRead  Action = "read"
	ActionSend  Action = "send"
	ActionOpen  Action = "open"
	ActionClose Action = "close"
	ActionPlace Action = "place"
)

var allActions = []Action{ActionRead, ActionSend, ActionOpen, ActionClose, ActionPlace}

// toolActions maps every Reck tool to the one action that allows it.
var toolActions = map[string]Action{
	"list_projects":     ActionRead,
	"list_chats":        ActionRead,
	"search_chats":      ActionRead,
	"read_chat":         ActionRead,
	"send_message":      ActionSend,
	"attach_chat":       ActionSend,
	"answer_question":   ActionSend,
	"set_chat_model":    ActionSend,
	"open_chat":         ActionOpen,
	"resume_chat":       ActionOpen,
	"unarchive_project": ActionOpen,
	"close_chat":        ActionClose,
	"place_chat":        ActionPlace,
	"remove_chat":       ActionPlace,
	"show_chat":         ActionPlace,
	// Orchestrators: create_orchestrator is also only the main one's.
	"list_orchestrators":  ActionRead,
	"create_orchestrator": ActionOpen,
	// Inboxes: reading needs read; every change decides what reaches
	// chats, so it needs send.
	"list_inboxes":         ActionRead,
	"inbox_log":            ActionRead,
	"create_inbox":         ActionSend,
	"pause_inbox":          ActionSend,
	"set_inbox_wait":       ActionSend,
	"subscribe_chat":       ActionSend,
	"unsubscribe_chat":     ActionSend,
	"set_inbox_permission": ActionSend,
	"add_sender":           ActionSend,
	"revoke_sender":        ActionSend,
}

const (
	ScopeAll  = "all"
	ScopeList = "list"

	MachineStation = "station"
	MachineMac     = "mac"

	// Panel values; see proto.OrchestratorPermissions.Panel.
	PanelDefault = ""
	PanelAll     = "all"
	PanelOwn     = "own"

	RemoteInherit = "inherit"
	RemoteOn      = "on"
	RemoteOff     = "off"

	// MaxPermissionProjects bounds the allow-list.
	MaxPermissionProjects = 500
	// MaxExtraInstructionsChars bounds the extra instructions.
	MaxExtraInstructionsChars = 4000
	maxModelChars             = 80
)

var (
	// ErrInvalidPermissions marks permissions refused by Validate.
	ErrInvalidPermissions = errors.New("invalid orchestrator permissions")

	modelRe      = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:\[\]/-]*$`)
	validEfforts = []string{"", "low", "medium", "high", "xhigh", "max"}
)

// DefaultPermissions allow everything, as before there were permissions.
func DefaultPermissions() Permissions {
	return Permissions{
		Projects: proto.OrchestratorProjectScope{Mode: ScopeAll, List: []proto.OrchestratorProject{}},
		Actions:  proto.OrchestratorActions{Read: true, Send: true, Open: true, Close: true, Place: true},
		Reports:  true,
		Launch:   proto.OrchestratorLaunchPrefs{RemoteControl: RemoteInherit},
	}
}

// lockedPermissions allow no tool, no project and no report. They stand
// in for stored permissions that cannot be read.
func lockedPermissions() Permissions {
	p := DefaultPermissions()
	p.Projects.Mode = ScopeList
	p.Actions = proto.OrchestratorActions{}
	p.Reports = false
	return p
}

// UnmarshalJSON starts from the defaults, so a stored entry or a request
// from before a field existed keeps that field's default.
func (p *Permissions) UnmarshalJSON(raw []byte) error {
	type plain Permissions
	out := plain(DefaultPermissions())
	if err := json.Unmarshal(raw, &out); err != nil {
		return err
	}
	*p = Permissions(out)
	return nil
}

// machineKind is how permissions name a daemon's machine: "station" is
// the home station only, an extra station keeps its full "station:<name>",
// and a "local:..." id is the satellite's own Mac.
func machineKind(machine string) string {
	if machine == MachineStation || namedStationRe.MatchString(machine) {
		return machine
	}
	return MachineMac
}

// Allows reports whether the tools of action a may be used.
func (p Permissions) Allows(a Action) bool {
	switch a {
	case ActionRead:
		return p.Actions.Read
	case ActionSend:
		return p.Actions.Send
	case ActionOpen:
		return p.Actions.Open
	case ActionClose:
		return p.Actions.Close
	case ActionPlace:
		return p.Actions.Place
	}
	return false
}

// AllowsTool reports whether the tool called name may be used. A tool
// with no action is never allowed.
func (p Permissions) AllowsTool(name string) bool {
	a, ok := toolActions[name]
	return ok && p.Allows(a)
}

// AllowsProject reports whether the project projectID on machine (a
// daemon's machine id) may be used. The zero value allows none.
func (p Permissions) AllowsProject(machine, projectID string) bool {
	if projectID == "" {
		return false
	}
	switch p.Projects.Mode {
	case ScopeAll:
		return true
	case ScopeList:
		want := proto.OrchestratorProject{Machine: machineKind(machine), ProjectID: projectID}
		return slices.Contains(p.Projects.List, want)
	}
	return false
}

// OwnChatsOnly reports whether the side panel shows only this
// orchestrator's own chats. The default keeps the first orchestrator as
// the home view with every awake chat, and gives every other one only
// its own: a work session sees what it opened (#283).
func (p Permissions) OwnChatsOnly(first bool) bool {
	switch p.Panel {
	case PanelAll:
		return false
	case PanelOwn:
		return true
	}
	return !first
}

// Validate reports permissions that cannot be stored.
func (p Permissions) Validate() error {
	if p.Projects.Mode != ScopeAll && p.Projects.Mode != ScopeList {
		return fmt.Errorf("%w: projects.mode is all or list", ErrInvalidPermissions)
	}
	if len(p.Projects.List) > MaxPermissionProjects {
		return fmt.Errorf("%w: at most %d projects", ErrInvalidPermissions, MaxPermissionProjects)
	}
	for _, ref := range p.Projects.List {
		if ref.Machine != MachineStation && ref.Machine != MachineMac && !namedStationRe.MatchString(ref.Machine) {
			return fmt.Errorf("%w: a project's machine is station, station:<name> or mac", ErrInvalidPermissions)
		}
		if hidden(ref.ProjectID) || config.ValidateProjectID(ref.ProjectID) != nil {
			return fmt.Errorf("%w: %q is not a project id", ErrInvalidPermissions, clip(ref.ProjectID, 40))
		}
	}
	if p.Panel != PanelDefault && p.Panel != PanelAll && p.Panel != PanelOwn {
		return fmt.Errorf("%w: panel is empty, all or own", ErrInvalidPermissions)
	}
	if err := validateLaunchPrefs(p.Launch); err != nil {
		return err
	}
	if n := utf8.RuneCountInString(p.ExtraInstructions); n > MaxExtraInstructionsChars {
		return fmt.Errorf("%w: extra instructions are %d characters; at most %d", ErrInvalidPermissions, n, MaxExtraInstructionsChars)
	}
	for _, r := range p.ExtraInstructions {
		if (unicode.IsControl(r) && r != '\n' && r != '\t') || unicode.Is(unicode.Cf, r) {
			return fmt.Errorf("%w: extra instructions hold control characters", ErrInvalidPermissions)
		}
	}
	return nil
}

func validateLaunchPrefs(l proto.OrchestratorLaunchPrefs) error {
	if l.Model != "" && (len(l.Model) > maxModelChars || !modelRe.MatchString(l.Model)) {
		return fmt.Errorf("%w: %q is not a model name", ErrInvalidPermissions, clip(l.Model, 40))
	}
	if !slices.Contains(validEfforts, l.Effort) {
		return fmt.Errorf("%w: effort is empty or one of low, medium, high, xhigh, max", ErrInvalidPermissions)
	}
	switch l.RemoteControl {
	case RemoteInherit, RemoteOn, RemoteOff:
		return nil
	}
	return fmt.Errorf("%w: remote_control is inherit, on or off", ErrInvalidPermissions)
}

// normalized trims the instructions, drops repeated projects and never
// has a nil list.
func (p Permissions) normalized() Permissions {
	out := p
	out.ExtraInstructions = strings.TrimSpace(p.ExtraInstructions)
	out.Projects.List = []proto.OrchestratorProject{}
	for _, ref := range p.Projects.List {
		if !slices.Contains(out.Projects.List, ref) {
			out.Projects.List = append(out.Projects.List, ref)
		}
	}
	return out
}

// isValued reports whether arg is flag, in its spaced or "=" form; the
// second result says whether the value is in the same token.
func isValued(arg, flag string) (match, joined bool) {
	if arg == flag {
		return true, false
	}
	return strings.HasPrefix(arg, flag+"="), true
}

// withoutFlag drops every occurrence of a valued flag and its value.
func withoutFlag(args []string, flag string) []string {
	out := make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		match, joined := isValued(args[i], flag)
		if !match {
			out = append(out, args[i])
			continue
		}
		if !joined && i+1 < len(args) {
			i++
		}
	}
	return out
}

// applyLaunchPrefs returns the user flags with one orchestrator's
// launch preferences applied. The result still goes through the flag
// allow-list (userLaunchArgs); the fixed flags are never touched here.
func applyLaunchPrefs(user []string, l proto.OrchestratorLaunchPrefs) []string {
	out := append([]string{}, user...)
	if l.Model != "" {
		out = append(withoutFlag(out, "--model"), "--model", l.Model)
	}
	if l.Effort != "" {
		out = append(withoutFlag(out, "--effort"), "--effort", l.Effort)
	}
	switch l.RemoteControl {
	case RemoteOn:
		if !slices.Contains(out, "--remote-control") {
			out = append(out, "--remote-control")
		}
	case RemoteOff:
		out = slices.DeleteFunc(out, func(a string) bool { return a == "--remote-control" })
	}
	return out
}

// extraInstructionsPreamble is how an orchestrator's own instructions are
// given to it, next to the shared role prompt.
func extraInstructionsPreamble(name, text string) string {
	if strings.TrimSpace(text) == "" {
		return ""
	}
	return fmt.Sprintf("Instructions for you alone, the orchestrator named %q (the user's, in addition to your role):\n%s", name, text)
}
