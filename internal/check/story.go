package check

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/francoisnyc/work-kernel/internal/contracts"
	"github.com/francoisnyc/work-kernel/internal/policy"
	"github.com/francoisnyc/work-kernel/internal/typedef"
)

// Witness runs (PR 3): a finding's witness written as a story in
// internal/story's grammar, so that it can be run against the real
// kernel. A witness run is generated, so it is not a story in V5's sense
// (written or approved by people): it expects no timeline, and is never
// saved under stories/. The abstract witness becomes concrete by fixed
// rules (internal/check/story_test.go names them): each class is one
// person, each value the first sample of its type. This file writes the
// text and decides nothing: who may move or write is what the search
// already asked policy.

// act is one step of a witness as the search took it.
type act struct {
	kind string // a Step kind
	m    mover
	w    world
	ti   int // the transition; -1 for none
	// before is the Item the step started from (zero for a create), after
	// where it left it.
	before, after node
	// named and name: the field: entry's field that had to name the mover
	// (or the requester) for the move to be allowed, and whom.
	named, name string
	fields      []string // a write: the fields written
}

// The people of a witness run.
const (
	personRequester = "ana"
	personColleague = "dee"
	personAgent     = "bot"
	personContainer = "kai"
)

// personOf is the person a field names when the kernel chose them:
// called after the field (f_manager: manager).
func personOf(field string) string { return strings.TrimPrefix(field, "f_") }

// person is one of the people of a witness run.
type person struct {
	agent bool
	roles []string
}

type storyWriter struct {
	c       *typeCheck
	people  map[string]*person
	written map[string]bool
	// kernelNames are the people a kernel-only principal field must name,
	// by field: the hooks' fakes answer with them.
	kernelNames map[string]string
	// names is whom each principal field the story wrote names.
	names map[string]string
	at    time.Duration // since day 1 00:00
	steps []string
}

func (s *storyWriter) add(name string, agent bool, roles ...string) string {
	p := s.people[name]
	if p == nil {
		p = &person{}
		s.people[name] = p
	}
	p.agent = p.agent || agent
	for _, r := range roles {
		if !slices.Contains(p.roles, r) {
			p.roles = append(p.roles, r)
		}
	}
	return name
}

// nameOf is the person a stand-in principal is.
func (s *storyWriter) nameOf(id string) string {
	switch {
	case id == requesterID:
		return s.add(personRequester, false)
	case id == colleagueID:
		return s.add(personColleague, false)
	case id == agentID:
		return s.add(personAgent, true)
	case id == containerID:
		return s.add(personContainer, false)
	case strings.HasPrefix(id, namedPrefix):
		return s.add(personOf(strings.TrimPrefix(id, namedPrefix)), false)
	}
	return s.add(personRequester, false)
}

// actor is who makes a step, as the story names them ("bot for ana"),
// and the person they act as.
func (s *storyWriter) actor(a act) (who, as string) {
	w := a.w
	switch a.m.kind {
	case mRequester:
		n := s.add(personRequester, false, w.roles(w.req)...)
		return n, n
	case mColleague:
		n := s.add(personColleague, false, w.roles(w.col)...)
		return n, n
	case mNamed:
		n := s.add(personOf(a.m.field), false, w.every...)
		return n, n
	case mAgent:
		bot := s.add(personAgent, true, w.roles(w.agent)...)
		switch w.agentFor {
		case forRequester:
			n := s.add(personRequester, false, w.roles(w.req)...)
			return bot + " for " + n, n
		case forColleague:
			n := s.add(personColleague, false, w.roles(w.col)...)
			return bot + " for " + n, n
		}
		return bot, bot
	}
	return "", ""
}

// sample is a field's first sample, as a story writes it; a principal
// field is the person given.
func sample(t typedef.FieldType, options []string, multiple bool, who string) string {
	var v string
	switch t {
	case typedef.Int:
		v = "0"
	case typedef.Bool:
		v = "true"
	case typedef.Enum:
		v = options[0]
	case typedef.Date:
		v = "day 1"
	case typedef.DateTime:
		v = "day 1 09:00"
	case typedef.Principal:
		v = who
	default:
		v = `"x"`
	}
	if multiple {
		return "[" + v + "]"
	}
	return v
}

// value is what a step writes into a field, as a story writes it: the
// person a principal field names, else the first sample.
func (s *storyWriter) value(f typedef.Field, v val, writer string) string {
	who := writer
	switch v {
	case vRequester:
		who = s.nameOf(requesterID)
	case vColleague:
		who = s.nameOf(colleagueID)
	case vAgent:
		who = s.nameOf(agentID)
	case vNamed:
		who = s.nameOf(namedPrefix + f.ID)
	}
	return sample(f.Type, f.Options, f.Multiple, who)
}

func (s *storyWriter) step(text string) {
	s.at += time.Minute
	day := int(s.at/(24*time.Hour)) + 1
	clock := s.at % (24 * time.Hour)
	s.steps = append(s.steps, fmt.Sprintf("day %d %02d:%02d %s", day, int(clock/time.Hour), int(clock%time.Hour/time.Minute), text))
}

func withValues(vals []string) string {
	if len(vals) == 0 {
		return ""
	}
	return " with " + strings.Join(vals, ", ")
}

// latest is the latest version of a Type among those checked together.
func (c *typeCheck) latest(id string) *typedef.Type {
	var out *typedef.Type
	for _, t := range c.all {
		if t.ID == id && (out == nil || t.Version > out.Version) {
			out = t
		}
	}
	return out
}

// containerType is what a witness run makes its Item in: the first Type
// the start block names (the latest version's judges every version's
// create), else a Type that owns it; nil: the top level.
func (c *typeCheck) containerType() *typedef.Type {
	starts := []*typedef.Start{c.ty.Start}
	if l := c.latest(c.ty.ID); l != nil {
		starts = append([]*typedef.Start{l.Start}, starts...)
	}
	for _, s := range starts {
		if s == nil {
			continue
		}
		for _, t := range s.In {
			if t != typedef.StartTop {
				if ct := c.latest(t); ct != nil {
					return ct
				}
			}
		}
	}
	for _, t := range c.all {
		if slices.Contains(t.Own, c.ty.ID) {
			return c.latest(t.ID)
		}
	}
	return nil
}

// readBy are the fields of t an expression reads, by name.
func readBy(t *typedef.Type, expr string) []string {
	var out []string
	for _, f := range t.Fields {
		if regexp.MustCompile(`\b` + regexp.QuoteMeta(f.ID) + `\b`).MatchString(expr) {
			out = append(out, f.ID)
		}
	}
	return out
}

// story writes a witness as a witness run; "" when it has no witness, or
// one a witness run cannot follow (an Item only a reaction makes).
func (c *typeCheck) story(f Finding, cd cand) string {
	if len(cd.acts) == 0 || len(cd.acts) != len(cd.steps) {
		return ""
	}
	s := &storyWriter{c: c, people: map[string]*person{}, written: map[string]bool{}, kernelNames: map[string]string{}, names: map[string]string{}, at: 9*time.Hour - time.Minute}

	// The fields a move of the path gives, those its guards read, and the
	// person a field must name for a move to be allowed.
	movesGive, guards, names := map[string]bool{}, map[string]bool{}, map[string]string{}
	for _, a := range cd.acts {
		if a.named != "" && names[a.named] == "" {
			names[a.named] = a.name
		}
		if a.kind != StepMove || a.ti < 0 {
			continue
		}
		tr := c.ty.Transitions[a.ti]
		for _, id := range append(slices.Clone(tr.Required), tr.Given...) {
			movesGive[id] = true
		}
		for _, id := range readBy(c.ty, tr.Guard) {
			guards[id] = true
		}
	}

	var given []string
	var container *typedef.Type
	for _, a := range cd.acts {
		switch a.kind {
		case StepCreate:
			if a.after.made {
				return ""
			}
			who, as := s.actor(a)
			line := who + " creates item as " + fmt.Sprintf("%s@%d", c.ty.ID, c.ty.Version)
			if a.after.inside {
				if container = c.containerType(); container != nil {
					line += " in container"
				}
			}
			var vals []string
			for i, fd := range c.ty.Fields {
				if a.after.vals[i] == vAny && (c.invFields[fd.ID] || (guards[fd.ID] && !movesGive[fd.ID])) {
					writer := as
					if n, ok := names[fd.ID]; ok {
						writer = s.nameOf(n)
					}
					vals = append(vals, fd.ID+" = "+s.value(fd, a.after.vals[i], writer))
					s.written[fd.ID] = true
					if fd.Type == typedef.Principal {
						s.names[fd.ID] = writer
					}
				}
			}
			s.step(line + withValues(vals))
		case StepMove:
			if a.m.kind == mKernel {
				continue
			}
			tr := c.ty.Transitions[a.ti]
			who, as := s.actor(a)
			mw := a.m.who(a.w)
			facts := c.facts(a.before)
			// The field the move needs naming someone names them: the
			// requester writes it where they may, else the mover.
			if name := s.nameOf(a.name); a.named != "" && s.names[a.named] != name {
				fd, _, _ := c.field(a.named)
				if kernelOnly(fd) {
					if _, ok := s.kernelNames[a.named]; !ok {
						s.kernelNames[a.named] = name
					}
				} else {
					writer := who
					req := mover{kind: mRequester}
					if c.mayWrite(a.before, fd, req.who(a.w), facts) {
						writer = s.add(personRequester, false, a.w.roles(a.w.req)...)
					}
					s.step(writer + " updates item with " + a.named + " = " + sample(fd.Type, fd.Options, fd.Multiple, name))
				}
				s.written[a.named] = true
				s.names[a.named] = name
			}
			var vals []string
			for i, fd := range c.ty.Fields {
				// A field the move must give is in its patch even when an
				// earlier step wrote it: only the move's own patch gives it.
				given := slices.Contains(tr.Given, fd.ID)
				if (s.written[fd.ID] && !given) || !(slices.Contains(tr.Required, fd.ID) || given) {
					continue
				}
				if !c.mayWrite(a.before, fd, mw, facts) {
					continue
				}
				v := s.value(fd, a.after.vals[i], as)
				vals = append(vals, fd.ID+" = "+v)
				s.written[fd.ID] = true
				if fd.Type == typedef.Principal {
					s.names[fd.ID] = v
				}
			}
			s.step(who + " moves item to " + tr.To + withValues(vals))
		case StepWrite:
			who, as := s.actor(a)
			var vals []string
			for _, id := range a.fields {
				fd, i, _ := c.field(id)
				vals = append(vals, id+" = "+s.value(fd, a.after.vals[i], as))
				s.written[id] = true
			}
			s.step(who + " updates item" + withValues(vals))
		case StepTimer:
			// The kernel moves it once the timer is due.
			if st, ok := c.ty.State(a.before.state); ok && st.Timer != nil {
				s.at += st.Timer.Duration
			}
		}
		// A reaction's step, and an at-timer's, is the kernel's: no step.
	}
	if container != nil {
		kai := s.nameOf(containerID)
		var vals []string
		for _, fd := range container.Fields {
			if fd.WritableBy == typedef.WritableByKernel || !policy.MayWriteField(fd, policy.Who{Actor: containerID}) {
				continue
			}
			for _, inv := range container.Invariants {
				if slices.Contains(readBy(container, inv.Rule), fd.ID) {
					vals = append(vals, fd.ID+" = "+sample(fd.Type, fd.Options, fd.Multiple, kai))
					break
				}
			}
		}
		given = append(given, fmt.Sprintf("%s creates container as %s@%d%s", kai, container.ID, container.Version, withValues(vals)))
	}
	fakes := c.fakes(s, container)

	var b strings.Builder
	fmt.Fprintf(&b, "story: \"witness run: %s@%d %s %s\"\n", f.Type, f.Version, f.Code, f.Path)
	b.WriteString("author: generated by pli check from its witness; no person wrote or approved it\n")
	b.WriteString("day1: 2026-12-07\n")
	// A Type that declares readers (private asks) is read by its
	// requester, not by the story's default observer, who is nobody to it:
	// the requester observes.
	if c.ty.Private() && s.people[personRequester] != nil {
		fmt.Fprintf(&b, "observer: %s\n", personRequester)
	}
	b.WriteString("people:\n")
	for _, name := range sortedKeys(s.people) {
		p := s.people[name]
		var attrs []string
		if p.agent {
			attrs = append(attrs, "agent: true")
		}
		if len(p.roles) > 0 {
			roles := slices.Clone(p.roles)
			slices.Sort(roles)
			attrs = append(attrs, "roles: ["+strings.Join(roles, ", ")+"]")
		}
		fmt.Fprintf(&b, "  %s: {%s}\n", name, strings.Join(attrs, ", "))
	}
	if len(fakes) > 0 {
		b.WriteString("fakes:\n")
		for _, fk := range fakes {
			fmt.Fprintf(&b, "  %s:\n    - %s\n", fk[0], fk[1])
		}
	}
	if len(given) > 0 {
		b.WriteString("given:\n")
		for _, g := range given {
			b.WriteString("  - " + g + "\n")
		}
	}
	b.WriteString("steps:\n")
	for _, st := range s.steps {
		b.WriteString("  - " + st + "\n")
	}
	b.WriteString("expect: []\n")
	return b.String()
}

// fakes are a witness run's fakes, by action: one for every action the
// hooks of the Types it makes call, and of the Types their reactions make.
// A check answers with each output corrected to a sample (allow with
// none); an enrich or an action answers ok with each output a sample.
func (c *typeCheck) fakes(s *storyWriter, container *typedef.Type) [][2]string {
	types := []*typedef.Type{c.ty}
	if container != nil {
		types = append(types, container)
	}
	seen := map[string]bool{}
	type use struct {
		ct     contracts.Contract
		check  bool
		writes []string // by output, the field a hook writes it to
	}
	uses := map[string]*use{}
	for len(types) > 0 {
		t := types[0]
		types = types[1:]
		name := fmt.Sprintf("%s@%d", t.ID, t.Version)
		if seen[name] {
			continue
		}
		seen[name] = true
		for _, h := range t.Hooks {
			ct, ok := c.cat.Lookup(h.Action)
			if !ok {
				continue
			}
			u := uses[ct.Action()]
			if u == nil {
				u = &use{ct: ct}
				uses[ct.Action()] = u
			}
			u.check = u.check || h.Kind == typedef.HookCheck
			if t == c.ty {
				for j, id := range h.Writes {
					for len(u.writes) <= j {
						u.writes = append(u.writes, "")
					}
					if u.writes[j] == "" {
						u.writes[j] = id
					}
				}
			}
		}
		for _, r := range t.Reactions {
			if r.Kind != typedef.ReactionCreate {
				continue
			}
			for _, u := range c.all {
				if u.ID == r.Type && u.Version == r.Version {
					types = append(types, u)
				}
			}
		}
	}
	var out [][2]string
	for _, action := range sortedKeys(uses) {
		u := uses[action]
		var vals []string
		for j, o := range u.ct.OutputValues() {
			var v string
			switch o.Type {
			case contracts.TypeInt:
				v = "0"
			case contracts.TypeBool:
				v = "true"
			case contracts.TypeEnum:
				v = o.Options[0]
			case contracts.TypeDate:
				v = "day 1"
			case contracts.TypeDateTime:
				v = "day 1 09:00"
			case contracts.TypePrincipal:
				// The person the field it is written to names.
				v = s.nameOf(requesterID)
				if j < len(u.writes) && u.writes[j] != "" {
					if n, ok := s.kernelNames[u.writes[j]]; ok {
						v = n
					} else {
						v = s.nameOf(namedPrefix + u.writes[j])
					}
				}
			default:
				v = `"x"`
			}
			vals = append(vals, o.Name+" = "+v)
		}
		answer := "ok"
		if u.check {
			answer = "allow"
			if len(vals) > 0 {
				answer = "correct"
			}
		}
		if len(vals) > 0 {
			answer += " " + strings.Join(vals, ", ")
		}
		out = append(out, [2]string{action, answer})
	}
	return out
}
