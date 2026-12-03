package check

import (
	"fmt"
	"slices"
	"strings"

	"github.com/francoisnyc/work-kernel/internal/lifecycle"
	"github.com/francoisnyc/work-kernel/internal/policy"
	"github.com/francoisnyc/work-kernel/internal/typedef"
)

// Services (Ask a person, step 4): SERVICE_DECIDES, AGENT_DECIDES's twin
// for a service (service:<id>). A service is closed by default: it
// creates a Type only where services names it, writes only the fields
// that name it, holds no role, and moves only where allowed lets it in.
// So the question is narrow, and asked apart from the search over people
// and agents: from the Item the service creates, along the moves it may
// make itself, can it make a move into a decision state? A move whose
// allowed names the service (principal:service:<id>) or creator is the
// Type's intent, not a finding. What people do to the Item in between is
// not followed (Later): a finding is a path the service walks alone.

// serviceVisit is where the service's own path has taken the Item: its
// state, the steps there and what they rest on.
type serviceVisit struct {
	state string
	steps []Step
	deps  []string
}

// serviceDecides returns the SERVICE_DECIDES findings of the Type.
func (c *typeCheck) serviceDecides() []Finding {
	var out []Finding
	seen := map[string]bool{} // transitions[i], once per Type
	for _, svc := range c.ty.Services {
		words := "the service `" + svc + "`"
		start := serviceVisit{state: c.ty.InitialState, steps: []Step{{Who: words, Kind: StepCreate, To: c.ty.InitialState,
			Words: capitalize(words) + " creates it in " + c.ty.InitialState + "."}}}
		visited := map[string]bool{start.state: true}
		queue := []serviceVisit{start}
		for len(queue) > 0 {
			v := queue[0]
			queue = queue[1:]
			for ti, tr := range c.ty.Transitions {
				if tr.From != v.state {
					continue
				}
				ok, intent, dep := c.serviceMay(svc, tr)
				if !ok {
					continue
				}
				step := Step{Who: words, Kind: StepMove, From: tr.From, To: tr.To, Words: c.moveWords(words, tr)}
				deps := addDeps(slices.Clone(v.deps), guardDep(tr), dep)
				steps := append(slices.Clone(v.steps), step)
				path := fmt.Sprintf("transitions[%d]", ti)
				if c.decision[tr.To] && !intent && !seen[path] {
					seen[path] = true
					f := Finding{Type: c.ty.ID, Version: c.ty.Version, Code: CodeServiceDecides, Path: path,
						Severity: SeverityWarning, DependsOn: deps, Witness: steps,
						Message: capitalize(words) + " may move it from " + tr.From + " to " + tr.To + ", a decision."}
					out = append(out, f)
				}
				if !visited[tr.To] {
					visited[tr.To] = true
					queue = append(queue, serviceVisit{state: tr.To, steps: steps, deps: deps})
				}
			}
		}
	}
	return out
}

// serviceMay answers whether the service may make the move on an Item it
// created, its principal fields naming it wherever it may write them;
// whether that is the Type's intent (allowed names it, or creator); and
// the field: entry the move rests on, if any. The fields the move gives
// or requires must be ones it writes.
func (c *typeCheck) serviceMay(svc string, tr typedef.Transition) (ok, intent bool, dep string) {
	who := policy.Who{Actor: svc}
	writes := func(id string) bool {
		f, _, ok := c.field(id)
		return ok && !kernelOnly(f) && lifecycle.CheckFrozen(c.ty, tr.From, []string{id}) == nil && policy.MayWriteField(f, who)
	}
	for _, id := range append(slices.Clone(tr.Given), tr.Required...) {
		if !writes(id) {
			return false, false, ""
		}
	}
	facts := policy.ItemFacts{CreatedBy: svc, Fields: map[string]any{}}
	if policy.MayTransition(tr, who, facts) {
		return true, true, ""
	}
	for _, e := range tr.Allowed {
		id, isField := strings.CutPrefix(e, typedef.AllowedFieldPrefix)
		if !isField || !writes(id) {
			continue
		}
		f, _, _ := c.field(id)
		alt := policy.ItemFacts{CreatedBy: svc, Fields: map[string]any{id: svc}}
		if f.Multiple {
			alt.Fields[id] = []any{svc}
		}
		if policy.MayTransition(tr, who, alt) {
			return true, false, e
		}
	}
	return false, false, ""
}
