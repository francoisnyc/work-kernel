package typedef

import "regexp"

// Items mirrored from a workflow, Phase B (docs/plans/mirror-from-a-workflow.md).
//
// A Type may declare that a workflow on another system owns its Items and
// the kernel mirrors them:
//
//	mirror:
//	  by: agent:assistant   # acting for each Item's user; or service:<id>
//	  state: true           # the state comes from the source
//	  owns: all             # Phase M: a list of field IDs
//
// Only MirrorItem writes such an Item. The load checks (checkMirror) keep
// everything else from moving or writing it: with state: true, no
// transitions, timers, hooks, frozen fields, claims or migrate block; with
// owns: all, no field writable_by anyone, no consent to other Types'
// reactions, and no invariant at all.

// Mirror is a Type's mirror block.
type Mirror struct {
	// By is who keeps the Items: agent:<id> (acting for the user each Item
	// is bound to) or service:<id>.
	By string `yaml:"by" json:"by"`
	// State: the source sets the state, outside any transition. Required
	// to be true in Phase B.
	State bool `yaml:"state" json:"state,omitempty"`
	// Owns is what the mirror replaces on every write: the word all, the
	// only value in Phase B. Phase M makes it all or a list of field IDs.
	Owns string `yaml:"owns" json:"owns,omitempty"`
}

// MirrorAll is the word for "the mirror owns every field".
const MirrorAll = "all"

// OwnsAll reports whether the mirror owns every field.
func (m *Mirror) OwnsAll() bool { return m != nil && m.Owns == MirrorAll }

// Mirrored reports whether Items of the Type are mirrored from a workflow.
// A method may be called on a nil pointer in Go, as here on a nil *Type.
func (t *Type) Mirrored() bool { return t != nil && t.Mirror != nil }

// mirrorWriter is a writer's ID after agent: or service: (the same
// characters a principal ID takes in the dev tokens: letters, digits, _ and -).
var mirrorWriter = regexp.MustCompile(`^(agent|service):[a-z0-9][a-z0-9_-]{0,62}$`)

// checkMirror checks the mirror block on this Type alone, failing closed:
// nothing but its source moves or writes its Items.
func (t *Type) checkMirror(r reporter) {
	m := t.Mirror
	if m == nil {
		return
	}
	switch {
	case m.By == "":
		r.fail(CodeRequired, "mirror.by", "Name who keeps the Items, such as by: agent:assistant",
			"mirror.by is required")
	case !mirrorWriter.MatchString(m.By):
		r.fail(CodeInvalidValue, "mirror.by", "Name an agent:<id> or a service:<id>",
			"mirror.by %q is neither an agent: nor a service: principal", m.By)
	}
	if !m.State {
		r.fail(CodeInvalidValue, "mirror.state", "Write state: true: the source sets the state",
			"mirror.state must be true: a mirrored Type whose state is its own comes later")
	}
	switch m.Owns {
	case MirrorAll:
	case "":
		r.fail(CodeRequired, "mirror.owns", "Write owns: all", "mirror.owns is required")
	default:
		r.fail(CodeInvalidValue, "mirror.owns", "Write owns: all",
			"mirror.owns %q is not all: a list of fields comes later", m.Owns)
	}

	// The state is the source's: nothing else moves the Item.
	const why = "a mirrored Type's state is set by its source"
	for i := range t.Transitions {
		r.fail(CodeConflict, at("transitions", i), "Remove the transition", "%s: it has no transitions", why)
	}
	for i, s := range t.States {
		if s.Timer != nil {
			r.fail(CodeConflict, at("states", i, "timer"), "Remove the timer", "%s: it has no timers", why)
		}
		if s.At != nil {
			r.fail(CodeConflict, at("states", i, "at"), "Remove the timer", "%s: it has no timers", why)
		}
		for j := range s.Acting {
			r.fail(CodeConflict, at("states", i, "acting", j), "Remove the acting timer", "%s: it has no timers", why)
		}
		if len(s.Frozen) > 0 {
			r.fail(CodeConflict, at("states", i, "frozen"), "Remove frozen", "a mirrored Item's record is replaced whole: no field is frozen")
		}
		if s.Claim != "" {
			r.fail(CodeConflict, at("states", i, "claim"), "Remove the claim", "%s: nobody claims it", why)
		}
		if len(s.RequesterOnly) > 0 {
			r.fail(CodeConflict, at("states", i, "requester_only"), "Remove requester_only", "a mirrored Item is written by its source only")
		}
	}
	for i := range t.Hooks {
		r.fail(CodeConflict, at("hooks", i), "Remove the hook", "%s: it has no hooks of its own", why)
	}
	if t.Migrate != nil {
		r.fail(CodeConflict, "migrate", "Remove the migrate block", "a mirrored Item is not migrated (later)")
	}

	// The record is the source's: nobody else writes it.
	for i, f := range t.Fields {
		if f.WritableBy != WritableByAnyone || len(f.WritableByRoles) > 0 || f.WritableByPeople || f.WritableByAgents {
			r.fail(CodeConflict, at("fields", i, "writable_by"), "Remove writable_by",
				"the mirror owns every field: only %s writes it", m.By)
		}
	}
	if len(t.AcceptsReactions) > 0 {
		r.fail(CodeConflict, "accepts_reactions", "Remove the consent",
			"the mirror owns every field and the state: no other Type's reaction writes it")
	}
	for i := range t.Invariants {
		r.fail(CodeReadNotAllowed, at("invariants", i), "Remove the invariant",
			"a mirrored Type has no invariants: the source is the truth, and refusing its write only makes the copy drift")
	}
	// Its own reactions move or set other Items; nothing it holds or
	// creates.
	for i, re := range t.Reactions {
		if re.Kind != ReactionMove && re.Kind != ReactionSet {
			r.fail(CodeConflict, at("reactions", i), "Keep move and set reactions only",
				"a mirrored Type's reaction may move or set another Item, not be a %s reaction", re.Kind)
		}
	}
}
