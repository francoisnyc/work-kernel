package typedef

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
