package permission

import "context"

// Mode says how often the user is asked.
type Mode string

const (
	Normal       Mode = "normal"
	Restricted   Mode = "restricted"
	Unrestricted Mode = "unrestricted"
)

// ParseMode returns Normal for everything that is not a mode.
func ParseMode(text string) (Mode, bool) {
	switch mode := Mode(text); mode {
	case Normal, Restricted, Unrestricted:
		return mode, true
	}
	return Normal, false
}

// Kind groups actions. "Allow until this answer is finished" and the permissions of a
// scheduled task are given for a kind.
type Kind string

const (
	Commands Kind = "commands"
	Messages Kind = "messages" // to another chat
	Tasks    Kind = "tasks"    // scheduled tasks, HEARTBEAT.md and new skills
	Files    Kind = "files"
	Tools    Kind = "tools" // of MCP servers, and the hardware tools
	// ProgramFiles are files that another program runs later, such as a hook of git.
	// They are asked for like a command, but permission for commands does not cover them.
	ProgramFiles Kind = "program_files"
	Websites     Kind = "websites"
)

// JobKinds are the permissions that a scheduled task can have.
var JobKinds = []Kind{Commands, Messages, Tasks, Files, Tools}

// Level says in which modes an action is asked for.
type Level int

const (
	// Free actions are never asked for: reading, websites, answers in the same chat.
	Free Level = iota
	// Careful actions are asked for in Restricted: commands that only read, files.
	Careful
	// Change is also asked for in Normal, once the chat has text from outside.
	Change
)

// Needed reports whether an action needs the user's permission.
func Needed(mode Mode, level Level, outsideContent bool) bool {
	switch mode {
	case Unrestricted:
		return false
	case Restricted:
		return level != Free
	default:
		return level == Change && outsideContent
	}
}

// Skipped is a step that a scheduled task did not do.
type Skipped struct {
	Kind   Kind   `json:"kind"`
	Action string `json:"action"`
}

// Unattended is a run that nobody watches. It does not ask: what is not allowed is left
// out, and Skip is told.
type Unattended struct {
	Allowed []Kind
	Skip    func(Skipped)
}

type unattendedKey struct{}

// WithUnattended marks a run that nobody watches.
func WithUnattended(ctx context.Context, run *Unattended) context.Context {
	return context.WithValue(ctx, unattendedKey{}, run)
}

// UnattendedFrom returns nil for a run that the user watches.
func UnattendedFrom(ctx context.Context) *Unattended {
	run, _ := ctx.Value(unattendedKey{}).(*Unattended)
	return run
}
