package typedef

import (
	"encoding/json"
	"fmt"
	"maps"
	"regexp"
	"slices"

	"go.yaml.in/yaml/v3"
)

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
// Phase M (mixed): owns may list the fields the mirror owns, the others
// following the Type's rules; and with state: false the state is the
// Type's, the mirror moving it only by the moves whose allowed is mirror.
//
// The load checks (checkMirror) give each field one owner: an owned field
// is written by MirrorItem only (no writable_by, frozen, claim,
// requester_only, consent, move or acting timer writes it, and no
// invariant reads it). With state: true nothing else moves the Item (no
// transitions, timers or claims). Hooks and a migrate block wait.

// Mirror is a Type's mirror block.
type Mirror struct {
	// By is who keeps the Items: agent:<id> (acting for the user each Item
	// is bound to) or service:<id>.
	By string `yaml:"by" json:"by"`
	// State: true, the source sets the state, outside any transition;
	// false (Phase M), the state is the Type's, and the mirror moves it
	// only by the moves whose allowed is mirror.
	State bool `yaml:"state" json:"state"`
	// Owns is what the mirror replaces on every write: the word all
	// (OwnsAll; Owns is then empty), or (Phase M) a list of field IDs.
	Owns MirrorOwns `yaml:"owns" json:"-"`

	// Lower-case fields are private to the package, like Java's
	// package-private ones. ownsAll: owns is the word all. ownsWord: owns
	// is some other word (checkMirror reports it; a stored definition has
	// none). stateSaid: the definition wrote the state key.
	ownsAll   bool
	ownsWord  string
	stateSaid bool
}

// MirrorOwns is mirror.owns as a list of field IDs. The word all is kept
// beside it (Mirror.OwnsAll), so that the key reads as a list everywhere
// the Type format is walked by reflection.
type MirrorOwns []string

// MirrorAll is the word for "the mirror owns every field".
const MirrorAll = "all"

// mirrorDoc is the block as written, with owns kept as a node (the word
// or the list). It has no methods, so decoding into it is the ordinary
// decode: decoding into Mirror would call Mirror.UnmarshalYAML again.
type mirrorDoc struct {
	By    string    `yaml:"by"`
	State *bool     `yaml:"state"`
	Owns  yaml.Node `yaml:"owns"`
}

// UnmarshalYAML reads the block: whether it says state at all, and owns
// as the word or the list. It fails only where yaml itself does: what is
// wrong is kept for checkMirror, which reports it with its path.
func (m *Mirror) UnmarshalYAML(n *yaml.Node) error {
	var doc mirrorDoc
	if err := n.Decode(&doc); err != nil {
		return err
	}
	m.By = doc.By
	if doc.State != nil {
		m.State, m.stateSaid = *doc.State, true
	}
	switch doc.Owns.Kind {
	case yaml.ScalarNode:
		if doc.Owns.Value == MirrorAll {
			m.ownsAll = true
		} else {
			m.ownsWord = doc.Owns.Value
		}
	case yaml.SequenceNode:
		m.Owns = make(MirrorOwns, len(doc.Owns.Content))
		for i, c := range doc.Owns.Content {
			m.Owns[i] = c.Value
		}
	}
	return nil
}

// mirrorStored is the stored form: owns is "all" or the list.
type mirrorStored struct {
	By    string          `json:"by"`
	State *bool           `json:"state"`
	Owns  json.RawMessage `json:"owns,omitempty"`
}

// MarshalJSON stores the block as written. The receiver is a value, so a
// value and a pointer are encoded alike.
func (m Mirror) MarshalJSON() ([]byte, error) {
	st := m.State
	out := mirrorStored{By: m.By, State: &st}
	var err error
	switch {
	case m.ownsAll:
		out.Owns, err = json.Marshal(MirrorAll)
	case m.Owns != nil:
		out.Owns, err = json.Marshal([]string(m.Owns))
	}
	if err != nil {
		return nil, err
	}
	return json.Marshal(out)
}

// UnmarshalJSON reads the stored form.
func (m *Mirror) UnmarshalJSON(data []byte) error {
	var doc mirrorStored
	if err := json.Unmarshal(data, &doc); err != nil {
		return err
	}
	m.By = doc.By
	if doc.State != nil {
		m.State, m.stateSaid = *doc.State, true
	}
	if len(doc.Owns) == 0 {
		return nil
	}
	var word string
	if json.Unmarshal(doc.Owns, &word) == nil {
		if word != MirrorAll {
			return fmt.Errorf("mirror.owns: %q is not all or a list of fields", word)
		}
		m.ownsAll = true
		return nil
	}
	return json.Unmarshal(doc.Owns, &m.Owns)
}

// OwnsAll reports whether the mirror owns every field.
func (m *Mirror) OwnsAll() bool { return m != nil && m.ownsAll }

// Owned reports whether the mirror owns the field: every field with owns:
// all, the listed ones otherwise. False on a Type that is not mirrored.
func (t *Type) Owned(fieldID string) bool {
	if !t.Mirrored() {
		return false
	}
	return t.Mirror.ownsAll || slices.Contains(t.Mirror.Owns, fieldID)
}

// MirrorOwnsState reports whether the mirror sets the Item's state (state:
// true); false on a Type whose state is its own, mirrored or not.
func (t *Type) MirrorOwnsState() bool { return t.Mirrored() && t.Mirror.State }

// Mirrored reports whether Items of the Type are mirrored from a workflow.
// A method may be called on a nil pointer in Go, as here on a nil *Type.
func (t *Type) Mirrored() bool { return t != nil && t.Mirror != nil }

// mirrorWriter is a writer's ID after agent: or service: (the same
// characters a principal ID takes in the dev tokens: letters, digits, _ and -).
var mirrorWriter = regexp.MustCompile(`^(agent|service):[a-z0-9][a-z0-9_-]{0,62}$`)

// checkMirror checks the mirror block on this Type alone, failing closed:
// each field has one owner, and nothing but the source moves a state that
// is the source's (state: true).
func (t *Type) checkMirror(r reporter) {
	t.checkMirrorMoves(r)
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
	if !m.stateSaid && !m.State {
		r.fail(CodeInvalidValue, "mirror.state", "Write state: true (the source sets the state) or state: false (the Type's)",
			"mirror.state must say whose the state is")
	}
	switch {
	case m.ownsAll:
	case m.Owns != nil && len(m.Owns) == 0:
		r.fail(CodeRequired, "mirror.owns", "Name the fields the mirror owns, or write owns: all",
			"mirror.owns is an empty list: the mirror owns no field")
	case m.Owns != nil:
		seen := map[string]bool{}
		for i, id := range m.Owns {
			switch _, ok := t.Field(id); {
			case !ok:
				r.fail(CodeUnknownField, at("mirror.owns", i), "Name a declared field",
					"mirror.owns names %q, which the Type does not declare", id)
			case seen[id]:
				r.fail(CodeDuplicate, at("mirror.owns", i), "Name each field once", "mirror.owns names %s twice", id)
			}
			seen[id] = true
		}
	case m.ownsWord != "":
		r.fail(CodeInvalidValue, "mirror.owns", "Write owns: all, or a list of field IDs",
			"mirror.owns %q is not all or a list of fields", m.ownsWord)
	default:
		r.fail(CodeRequired, "mirror.owns", "Write owns: all, or a list of field IDs", "mirror.owns is required")
	}

	// The state is the source's: nothing else moves the Item.
	if m.State {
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
			if s.Claim != "" {
				r.fail(CodeConflict, at("states", i, "claim"), "Remove the claim", "%s: nobody claims it", why)
			}
		}
	}
	for i := range t.Hooks {
		r.fail(CodeConflict, at("hooks", i), "Remove the hook", "a mirrored Type has no hooks of its own (later)")
	}
	if t.Migrate != nil {
		r.fail(CodeConflict, "migrate", "Remove the migrate block", "a mirrored Item is not migrated (later)")
	}

	// One owner per field: what the mirror owns, nobody else writes.
	two := func(path, how, id string) {
		r.fail(CodeConflict, path, "Leave the field to the mirror, or take it out of mirror.owns",
			"%s: %s is the mirror's (%s writes it): it has one owner", how, id, m.By)
	}
	for i, f := range t.Fields {
		if t.Owned(f.ID) && (f.WritableBy != WritableByAnyone || len(f.WritableByRoles) > 0 || f.WritableByPeople || f.WritableByAgents || len(f.WritableByServices) > 0) {
			two(at("fields", i, "writable_by"), "writable_by", f.ID)
		}
	}
	for i, s := range t.States {
		if id, ok := firstOwned(t, s.Frozen); ok {
			two(at("states", i, "frozen"), "frozen", id)
		}
		if s.Claim != "" && t.Owned(s.Claim) {
			two(at("states", i, "claim"), "the claim", s.Claim)
		}
		if id, ok := firstOwned(t, s.RequesterOnly); ok {
			two(at("states", i, "requester_only"), "requester_only", id)
		}
		for j, a := range s.Acting {
			if id, ok := firstOwned(t, keysOf(a.Sets)); ok {
				two(at("states", i, "acting", j), "an acting timer sets", id)
			}
		}
	}
	for i, tr := range t.Transitions {
		if id, ok := firstOwned(t, tr.Clears); ok {
			two(at("transitions", i, "clears"), "a move clears", id)
		}
		if id, ok := firstOwned(t, tr.Required); ok {
			two(at("transitions", i, "required"), "a move requires", id)
		}
		if id, ok := firstOwned(t, keysOf(tr.Sets)); ok {
			two(at("transitions", i, "sets"), "a move sets", id)
		}
	}
	for _, key := range sortedAccepts(t.AcceptsReactions) {
		a := t.AcceptsReactions[key]
		if m.ownsAll && m.State {
			r.fail(CodeConflict, "accepts_reactions", "Remove the consent",
				"the mirror owns every field and the state: no other Type's reaction writes it")
			break
		}
		if id, ok := firstOwned(t, append(slices.Clone(a.Fields), a.Sets...)); ok {
			two("accepts_reactions", "a consent to "+key, id)
		}
		if m.State && len(a.Moves) > 0 {
			r.fail(CodeConflict, "accepts_reactions", "Remove the moves",
				"the source sets the state: no other Type's reaction moves it")
		}
	}
	// No invariant reads what the mirror owns: the source is the truth, and
	// refusing its write would only make the copy drift.
	env, err := newFieldEnv(t)
	for i, inv := range t.Invariants {
		if m.ownsAll {
			r.fail(CodeReadNotAllowed, at("invariants", i), "Remove the invariant",
				"a Type whose mirror owns every field has no invariants: the source is the truth, and refusing its write only makes the copy drift")
			continue
		}
		if err != nil || inv.Rule == "" {
			continue // checkInvariants reports it
		}
		if _, reads, _, cerr := compileFields(env, inv.Rule); cerr == nil {
			if id, ok := firstOwned(t, reads); ok {
				r.fail(CodeReadNotAllowed, at("invariants", i), "Read only the fields the mirror does not own",
					"invariant %s reads %s, the mirror's: refusing the source's write only makes the copy drift", inv.ID, id)
			}
		}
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

// checkMirrorMoves checks allowed: mirror on every move: only on a
// mirrored Type whose state is its own, and alone.
func (t *Type) checkMirrorMoves(r reporter) {
	for i, tr := range t.Transitions {
		for j, entry := range tr.Allowed {
			if entry != AllowedMirror {
				continue
			}
			p := at("transitions", i, "allowed", j)
			switch {
			case !t.Mirrored():
				r.fail(CodeInvalidValue, p, "Remove mirror: the Type has no mirror block",
					"allowed: mirror names the Type's mirror, and this Type is not mirrored")
			case t.Mirror.State:
				r.fail(CodeInvalidValue, p, "Remove mirror: the source sets the state",
					"allowed: mirror is for a Type whose state is its own (mirror.state: false)")
			case len(tr.Allowed) > 1:
				r.fail(CodeConflict, p, "Leave mirror alone in allowed: a move is the mirror's or the Type's rules'",
					"allowed: mirror stands alone: the mirror's moves are its own")
			}
		}
	}
}

// firstOwned returns the first of ids the mirror owns.
func firstOwned(t *Type, ids []string) (string, bool) {
	for _, id := range ids {
		if t.Owned(id) {
			return id, true
		}
	}
	return "", false
}

// keysOf returns a map's keys, sorted, so the first found is always the same.
func keysOf(m map[string]string) []string {
	return slices.Sorted(maps.Keys(m))
}

// sortedAccepts returns the consents' keys in order: a Go map's order is
// random on purpose.
func sortedAccepts(m map[string]Accepted) []string {
	return slices.Sorted(maps.Keys(m))
}
