package typedef

import (
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/francoisnyc/work-kernel/internal/item"
)

// Starting work, step 2 (docs/plans/starting-work.md, part 1): a Type's
// optional start block says where its Items may be created and by whom.
// This file parses and checks it; package policy judges a create against
// it (MayStart), and the item service applies the latest registered
// version's block to a create of every version.

// Start is a Type's start block. In lists container Type IDs (any version
// of each), or StartTop for no container; absent means anywhere. Allowed
// lists who may create one: role:<name>, principal:user:<id>, field:<id>
// (a principal field of the container), container_creator, or nobody;
// absent or empty means anyone who sees the container. Only the latest
// registered version's block judges a create, of any version.
type Start struct {
	In      []string `yaml:"in" json:"in,omitempty"`
	Allowed []string `yaml:"allowed" json:"allowed,omitempty"`
	// OlderVersions (track 1, item 6, step 1) lists the older versions of
	// the Type that may still be created while this version is the latest:
	// version numbers, or all. Absent: only the latest version is created
	// (fail closed). The item service applies it to every public create.
	OlderVersions *OlderVersions `yaml:"older_versions" json:"older_versions,omitempty"`
}

// OlderVersions is start.older_versions: the word all, or a list of
// version numbers. It is stored as written: "all", or the list.
type OlderVersions struct {
	All      bool
	Versions []int

	// What the YAML held that is neither: a word other than all (or a
	// bare number), and the entries of the list that are not whole
	// numbers, by index. checkStart reports them; a stored definition has
	// none. Lower-case names are private to the package, like Java's
	// package-private fields.
	word string
	bad  map[int]bool
}

// StartAllOlder is the word that keeps every older version open.
const StartAllOlder = "all"

// UnmarshalYAML reads the word or the list. It never fails: what is wrong
// is kept for checkStart, which reports every problem with its path.
func (o *OlderVersions) UnmarshalYAML(n *yaml.Node) error {
	switch n.Kind {
	case yaml.ScalarNode:
		if n.Value == StartAllOlder {
			o.All = true
		} else {
			o.word = n.Value
		}
	case yaml.SequenceNode:
		o.Versions = make([]int, len(n.Content))
		for i, c := range n.Content {
			v, err := strconv.Atoi(c.Value)
			if err != nil || c.Kind != yaml.ScalarNode {
				if o.bad == nil {
					o.bad = map[int]bool{}
				}
				o.bad[i] = true
				continue
			}
			o.Versions[i] = v
		}
	}
	return nil
}

// MarshalJSON stores the key as written. The receiver is a value, not a
// pointer, so that both a value and a pointer are encoded this way.
func (o OlderVersions) MarshalJSON() ([]byte, error) {
	if o.All {
		return json.Marshal(StartAllOlder)
	}
	if o.Versions == nil {
		return json.Marshal([]int{})
	}
	return json.Marshal(o.Versions)
}

// UnmarshalJSON reads the stored form.
func (o *OlderVersions) UnmarshalJSON(data []byte) error {
	var word string
	if json.Unmarshal(data, &word) == nil {
		if word != StartAllOlder {
			return fmt.Errorf("start.older_versions: %q is not all or a list of versions", word)
		}
		o.All = true
		return nil
	}
	return json.Unmarshal(data, &o.Versions)
}

// Creatable reports whether a create may name version, when latest is the
// latest registered version of the Type and s its start block: the latest
// version always; an older one only if the block lists it, or says all.
// A nil block keeps nothing open (a method may be called on a nil pointer).
func (s *Start) Creatable(version, latest int) bool {
	if version == latest {
		return true
	}
	if s == nil || s.OlderVersions == nil || version > latest {
		return false
	}
	return s.OlderVersions.All || slices.Contains(s.OlderVersions.Versions, version)
}

// StartTop in start.in means "at the top level, in no container". A Type
// may not be named top (RESERVED_NAME), so the word means one thing.
const StartTop = "top"

// Admits reports whether start.in lets an Item be created in a container
// of Type containerType; "" is the top level. A nil block, or one without
// in, admits anywhere. A method on a pointer may be called on nil in Go,
// so callers need not check for a block first.
func (s *Start) Admits(containerType string) bool {
	if s == nil || len(s.In) == 0 {
		return true
	}
	switch containerType {
	case "":
		return slices.Contains(s.In, StartTop)
	case StartTop: // no Type is named top: this is no container
		return false
	}
	return slices.Contains(s.In, containerType)
}

// Nobody reports whether the block lets no person, agent or customer
// create one: only a create reaction does, by consent.
func (s *Start) Nobody() bool { return s != nil && slices.Contains(s.Allowed, AllowedNobody) }

// where says where start.in lets Items be created, for messages:
// "room or hall", "room or the top level".
func (s *Start) where() string {
	var out []string
	for _, id := range s.In {
		if id == StartTop {
			id = "the top level"
		}
		out = append(out, id)
	}
	return strings.Join(out, " or ")
}

// checkStart checks the block on this Type alone (stage b). Whether the
// Types in in exist, and declare the fields field: names, is stage c's
// question (CheckStart).
func (t *Type) checkStart(r reporter) {
	if t.ID == StartTop {
		r.fail(CodeReservedName, "id", "Choose another id",
			"%q is a reserved name: start.in uses it for the top level", t.ID)
	}
	s := t.Start
	if s == nil {
		return
	}
	// YAML gives an empty list for in: [], and nil for a key left out.
	if s.In == nil && s.Allowed == nil && s.OlderVersions == nil {
		r.fail(CodeRequired, "start", "Say where (in) or who (allowed), or remove start",
			"start says nothing")
	}
	if s.In != nil && len(s.In) == 0 {
		r.fail(CodeInvalidValue, "start.in", "List the container Types, or top, or leave in out to allow anywhere",
			"start.in lists nothing: no create could pass")
	}
	t.checkOlderVersions(r)
	top := slices.Contains(s.In, StartTop)
	for i, id := range s.In {
		p := at("start", "in", i)
		switch {
		case slices.Contains(s.In[:i], id):
			r.fail(CodeDuplicate, p, "Remove the second one", "start.in names %s twice", id)
		case id != StartTop && !linkName.MatchString(id):
			r.fail(CodeInvalidName, p, "Name a Type by its id (lower case letters, digits and _), or write top",
				"start.in: %q is not a Type ID", id)
		}
	}
	for i, e := range s.Allowed {
		t.checkStartEntry(r, at("start", "allowed", i), s, i, e, top)
	}
}

// checkOlderVersions checks start.older_versions on this Type alone:
// all, or a list of versions older than this one, each once. Whether the
// versions exist is stage c's question (CheckStart).
func (t *Type) checkOlderVersions(r reporter) {
	o := t.Start.OlderVersions
	if o == nil || o.All {
		return
	}
	const key = "start.older_versions"
	if o.word != "" || len(o.Versions) == 0 {
		r.fail(CodeInvalidValue, key, "Write all, or a list of older version numbers such as [1, 2], or leave the key out",
			"start.older_versions is neither all nor a list of version numbers")
		return
	}
	for i, v := range o.Versions {
		p := at("start", "older_versions", i)
		switch {
		case o.bad[i]:
			r.fail(CodeInvalidValue, p, "Write a version number; all stands alone, not in a list",
				"start.older_versions: this entry is not a version number")
		case v < 1 || v >= t.Version:
			r.fail(CodeInvalidValue, p, "List only versions older than this one, from 1 up",
				"start.older_versions names version %d, which is not older than this version (%d)", v, t.Version)
		case slices.Contains(o.Versions[:i], v):
			r.fail(CodeDuplicate, p, "Remove the second one", "start.older_versions names version %d twice", v)
		}
	}
}

// checkStartEntry checks start.allowed[i].
func (t *Type) checkStartEntry(r reporter, p string, s *Start, i int, e string, top bool) {
	readsContainer := func() {
		if len(s.In) == 0 || top {
			r.fail(CodeConflict, p, "List the container Types in start.in, without top",
				"start.allowed entry %s reads the container, but start.in allows creating at the top level, in no container", e)
		}
	}
	if slices.Contains(s.Allowed[:i], e) {
		r.fail(CodeDuplicate, p, "Remove the second one", "start.allowed names %s twice", e)
		return
	}
	switch {
	case e == AllowedNobody:
		if len(s.Allowed) > 1 {
			r.fail(CodeConflict, p, "Leave nobody alone in allowed, or remove it",
				"start.allowed entry %s stands alone: no one else may be named beside it", AllowedNobody)
		}
	case e == AllowedContainerCreator:
		readsContainer()
	case strings.HasPrefix(e, AllowedFieldPrefix):
		if strings.TrimPrefix(e, AllowedFieldPrefix) == "" {
			r.fail(CodeInvalidValue, p, "Name a principal field of the container after field:", "start.allowed entry %q names no field", e)
			return
		}
		readsContainer()
	case strings.HasPrefix(e, AllowedRolePrefix):
		if strings.TrimPrefix(e, AllowedRolePrefix) == "" {
			r.fail(CodeInvalidValue, p, "Name the role after role:", "start.allowed entry %q names no role", e)
		}
	case strings.HasPrefix(e, AllowedPrincipalPrefix):
		if who := strings.TrimPrefix(e, AllowedPrincipalPrefix); !item.IsKind(who, item.KindUser) {
			r.fail(CodeInvalidValue, p, "Write principal:user:<id>; a customer creates what a container's own or shared admits",
				"start.allowed entry %q must name a user", e)
		}
	default:
		r.fail(CodeInvalidValue, p, "Write role:<name>, principal:user:<id>, field:<id>, container_creator or nobody",
			"start.allowed entry %q is none of role:, principal:user:, field:, container_creator or nobody "+
				"(creator has no meaning here: the Item has no creator yet)", e)
	}
}

// CheckStart checks the start blocks across a set of Types (stage c):
//   - start.older_versions names loaded versions of the Type;
//   - start.in names loaded Types; field: names a principal field of every
//     version of each of them;
//   - what creates Items of a Type is let in by its latest version's
//     block: a container's own or shared entry (else START_NOT_IN, or
//     CONFLICT when nobody may start it: fail closed), and a create
//     reaction, whose Items are created inside its source (START_NOT_IN).
func CheckStart(types []*Type) error {
	var c crossCheck
	byID := map[string][]*Type{}
	latest := map[string]*Type{}
	for _, t := range types {
		byID[t.ID] = append(byID[t.ID], t)
		if l, ok := latest[t.ID]; !ok || t.Version > l.Version {
			latest[t.ID] = t
		}
	}
	for _, t := range types {
		if t.Start == nil {
			continue
		}
		if o := t.Start.OlderVersions; o != nil {
			for i, v := range o.Versions {
				loaded := slices.ContainsFunc(byID[t.ID], func(x *Type) bool { return x.Version == v })
				if !loaded {
					c.on(t).fail(CodeUnknownType, at("start", "older_versions", i), "Load that version too, or take it off the list",
						"start.older_versions names %s v%d, which is not loaded", t.ID, v)
				}
			}
		}
		for i, id := range t.Start.In {
			if id != StartTop && len(byID[id]) == 0 {
				c.on(t).fail(CodeUnknownType, at("start", "in", i), "Load that Type too, or name a loaded one",
					"start.in names %s, which is not loaded", id)
			}
		}
		for i, e := range t.Start.Allowed {
			if f, ok := strings.CutPrefix(e, AllowedFieldPrefix); ok {
				checkStartField(c.on(t), at("start", "allowed", i), t.Start, f, byID)
			}
		}
	}
	for _, t := range types {
		for _, list := range []struct {
			key string
			ids []string
		}{{"own", t.Own}, {"shared", t.Shared}} {
			for j, id := range list.ids {
				target, ok := latest[id]
				p := at(list.key, j)
				// Item keys: a customer's create gives no key.
				if ok && target.Keyed {
					c.on(t).fail(CodeConflict, p, "Remove the Type from the list: a keyed container is given its key by whoever creates it",
						"admits customers to %s, whose latest version (v%d) is keyed", id, target.Version)
					continue
				}
				if !ok || target.Start == nil {
					continue
				}
				switch {
				case target.Start.Nobody():
					c.on(t).fail(CodeConflict, p, "Remove the Type from the list, or let someone start it",
						"admits customers to %s, whose latest version (v%d) nobody may start", id, target.Version)
				case !target.Start.Admits(t.ID):
					c.on(t).fail(CodeStartNotIn, p, "Remove the Type from the list, or add this container Type to its start.in",
						"admits customers to %s, whose latest version (v%d) is created only in %s", id, target.Version, target.Start.where())
				}
			}
		}
		for i, r := range t.Reactions {
			if r.Kind != ReactionCreate {
				continue
			}
			// Item keys: a reaction gives no key.
			if made := versionOf(byID[r.Type], r.Version); made != nil && made.Keyed {
				c.on(t).fail(CodeConflict, at("reactions", i), "Create a Type that is not keyed, or remove the reaction",
					"reaction %s creates %s v%d, which is keyed: nothing gives it its key", r.ID, r.Type, made.Version)
				continue
			}
			if target, ok := latest[r.Type]; ok && !target.Start.Admits(t.ID) {
				c.on(t).fail(CodeStartNotIn, at("reactions", i), "Add this Type to the start.in of the Type it creates, or remove the reaction",
					"reaction %s creates %s inside a %s, but its latest version (v%d) is created only in %s",
					r.ID, r.Type, t.ID, target.Version, target.Start.where())
			}
		}
	}
	return c.err()
}

// checkStartField checks that field: names a principal field of every
// version of every Type in start.in. A container without it would match
// no one, silently.
func checkStartField(r reporter, p string, s *Start, field string, byID map[string][]*Type) {
	for _, id := range s.In {
		for _, v := range byID[id] {
			f, ok := v.Field(field)
			switch {
			case !ok:
				r.fail(CodeUnknownField, p, "Name a principal field every version of every Type in start.in declares",
					"start.allowed entry field:%s: %s v%d does not declare %s", field, v.ID, v.Version, field)
				return
			case f.Type != Principal:
				r.fail(CodeWrongFieldType, p, "Name a principal field",
					"start.allowed entry field:%s: %s is a %s field in %s v%d, not a principal field", field, field, f.Type, v.ID, v.Version)
				return
			}
		}
	}
}
