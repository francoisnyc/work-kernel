// Tests for "Ask a person", step 4 (the owner's answers at Phase A,
// 2026-12-03): a service, service:<id>, is closed by default, and a Type
// names it by name (option A):
//
//	services: [service:ask-worker]              # it may create Items of the Type
//	fields:
//	  - {id: f_q, writable_by: [people, agents, 'service:ask-worker']}
//	transitions:
//	  - {from: open, to: done, allowed: ['principal:service:ask-worker']}
//
// The load checks, failing closed:
//
//   - each services entry is service:<id> (INVALID_VALUE), once (DUPLICATE);
//   - not on a mirrored Type (CONFLICT): its Items are MirrorItem's;
//   - a service in a field's writable_by, or in principal:service:<id> in
//     allowed, is one the Type's services lists (UNKNOWN_SERVICE, a new
//     code): a service reads only the Items it created, so one the key does
//     not list could never use the entry.
//
// The repository's question@3 and action_approval@3 are @2 plus the key,
// the service on the asker's fields and start.older_versions: [1, 2].
package typedef_test

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/francoisnyc/work-kernel/internal/typedef"
)

const codeUnknownService = typedef.Code("UNKNOWN_SERVICE")

// tsAsk is a sound Type a service may ask with; each case changes it.
const tsAsk = `id: tsask
version: 1
initial_state: asked
fields:
  - {id: f_q, type: string, writable_by: [people, agents, 'service:ask-worker']}
  - {id: f_owner, type: principal, writable_by: [people, 'service:ask-worker']}
  - {id: f_a, type: string}
states:
  - {id: asked, category: waiting}
  - {id: checked, category: active}
  - {id: answered, category: done}
  - {id: withdrawn, category: canceled}
transitions:
  - {from: asked, to: checked, allowed: ['role:checker']}
  - {from: checked, to: answered, required: [f_a], given: [f_a], allowed: ['field:f_owner']}
  - {from: asked, to: withdrawn, allowed: [creator]}
`

const tsKey = "services: ['service:ask-worker']\n"

// tsByName makes the first move the service's, by name.
func tsByName(src, service string) string {
	return strings.Replace(src, "allowed: ['role:checker']", "allowed: ['principal:"+service+"']", 1)
}

func TestServices_ParsesTheKeyAndTheEntries(t *testing.T) {
	ty, err := typedef.Parse([]byte(tsAsk + tsKey))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if !slices.Equal(ty.Services, []string{"service:ask-worker"}) {
		t.Errorf("Services = %v, want [service:ask-worker]", ty.Services)
	}
	f, _ := ty.Field("f_q")
	if !slices.Equal(f.WritableByServices, []string{"service:ask-worker"}) || !f.WritableByPeople || !f.WritableByAgents {
		t.Errorf("f_q: services %v, people %v, agents %v; want [service:ask-worker], true, true",
			f.WritableByServices, f.WritableByPeople, f.WritableByAgents)
	}
	data, err := json.Marshal(ty)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"services":["service:ask-worker"]`, `"writable_by_services":["service:ask-worker"]`} {
		if !strings.Contains(string(data), want) {
			t.Errorf("stored definition = %s, want %s", data, want)
		}
	}
	back, err := typedef.FromJSON(data)
	if err != nil {
		t.Fatalf("FromJSON: %v", err)
	}
	if bf, _ := back.Field("f_q"); !slices.Equal(back.Services, ty.Services) || !slices.Equal(bf.WritableByServices, f.WritableByServices) {
		t.Errorf("read back: Services %v, f_q services %v", back.Services, bf.WritableByServices)
	}
}

// A field that names only a service is not people's: naming a writer
// closes the field to the others, as for agents.
func TestServices_AFieldNamingOnlyAServiceIsNotPeoples(t *testing.T) {
	ty, err := typedef.Parse([]byte(strings.Replace(tsAsk, "writable_by: [people, 'service:ask-worker']",
		"writable_by: ['service:ask-worker']", 1) + tsKey))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if f, _ := ty.Field("f_owner"); f.PeopleWrite() {
		t.Errorf("f_owner (writable_by: [service:ask-worker]): PeopleWrite = true, want false")
	}
}

// servicesRefusals: each source must be refused with a problem of this
// code at this path (other problems the change causes may come with it).
var servicesRefusals = []struct {
	name, src string
	code      typedef.Code
	path      string
}{
	// The key.
	{"a user in services", tsAsk + "services: ['service:ask-worker', 'user:ana']\n", typedef.CodeInvalidValue, "services[1]"},
	{"an agent in services", tsAsk + "services: ['service:ask-worker', 'agent:triage-bot']\n", typedef.CodeInvalidValue, "services[1]"},
	{"service: with no ID", tsAsk + "services: ['service:ask-worker', 'service:']\n", typedef.CodeInvalidValue, "services[1]"},
	{"a service ID that is no name", tsAsk + "services: ['service:ask-worker', 'service:Ask Worker']\n", typedef.CodeInvalidValue, "services[1]"},
	{"a service twice", tsAsk + "services: ['service:ask-worker', 'service:ask-worker']\n", typedef.CodeDuplicate, "services[1]"},
	{"on a mirrored Type", tmOrder + "mirror: {by: 'service:orders', state: true, owns: all}\nservices: ['service:orders']\n",
		typedef.CodeConflict, "services"},
	// The entries name a service the key lists.
	{"writable_by names a service the key does not list", tsAsk + "services: ['service:other-worker']\n",
		codeUnknownService, "fields[0].writable_by[2]"},
	{"writable_by names a service, and there is no key", tsAsk, codeUnknownService, "fields[0].writable_by[2]"},
	{"allowed names a service the key does not list", tsByName(tsAsk, "service:other-worker") + tsKey,
		codeUnknownService, "transitions[0].allowed[0]"},
	{"a malformed service in writable_by", strings.Replace(tsAsk, "[people, agents, 'service:ask-worker']",
		"[people, agents, 'service:']", 1) + tsKey, typedef.CodeInvalidValue, "fields[0].writable_by[2]"},
	{"a malformed service in allowed", tsByName(tsAsk, "service:") + tsKey, typedef.CodeInvalidValue, "transitions[0].allowed[0]"},
	// start.allowed takes no service: services is how a Type lets one create.
	{"start.allowed names a service", tsAsk + tsKey + "start: {allowed: ['principal:service:ask-worker']}\n",
		typedef.CodeInvalidValue, "start.allowed[0]"},
}

func TestServices_Refusals(t *testing.T) {
	for _, c := range servicesRefusals {
		t.Run(c.name, func(t *testing.T) {
			_, err := typedef.Parse([]byte(c.src))
			ps := problemsOf(t, err)
			for _, p := range ps {
				if p.Code == c.code && p.Path == c.path {
					return
				}
			}
			t.Errorf("want %s at %s; got %v", c.code, c.path, ps)
		})
	}
}

// servicesLoads: forms the key and the entries allow.
var servicesLoads = []struct{ name, src string }{
	{"the key, writable_by and field:", tsAsk + tsKey},
	{"principal:service: in allowed", tsByName(tsAsk, "service:ask-worker") + tsKey},
	{"two services", strings.Replace(tsAsk, "[people, 'service:ask-worker']", "[people, 'service:ask-worker', 'service:other-worker']", 1) +
		"services: ['service:ask-worker', 'service:other-worker']\n"},
	{"a field only a service writes", strings.Replace(tsAsk, "[people, 'service:ask-worker']", "['service:ask-worker']", 1) + tsKey},
	{"the key alone: it creates, and writes no field", strings.ReplaceAll(tsAsk, ", 'service:ask-worker']", "]") + tsKey},
	{"a mirror kept by a service, with no key", tmOrder + "mirror: {by: 'service:orders', state: true, owns: all}\n"},
}

func TestServices_Loads(t *testing.T) {
	for _, c := range servicesLoads {
		t.Run(c.name, func(t *testing.T) {
			if _, err := typedef.Parse([]byte(c.src)); err != nil {
				t.Errorf("want it to load; got %v", err)
			}
		})
	}
}

// The repository's Types: question@3 and action_approval@3 are @2 plus
// services: [service:ask-worker], the service on every field @2 opens to
// agents, and start.older_versions: [1, 2]; no other Type in types/ names
// a service.
func TestServices_TheRepositorysTypes(t *testing.T) {
	stored := map[string]map[string]any{}
	types, err := typedef.ParseDir("../../types")
	if err != nil {
		t.Fatalf("ParseDir: %v", err)
	}
	for _, ty := range types {
		key := fmt.Sprintf("%s@%d", ty.ID, ty.Version)
		data, err := json.Marshal(ty)
		if err != nil {
			t.Fatal(err)
		}
		var m map[string]any
		if err := json.Unmarshal(data, &m); err != nil {
			t.Fatal(err)
		}
		stored[key] = m
		isNew := (ty.ID == "question" || ty.ID == "action_approval") && ty.Version >= 3
		if isNew != (len(ty.Services) > 0) {
			t.Errorf("%s: Services = %v; only question and action_approval, from @3, have the key", key, ty.Services)
		}
	}
	for _, id := range []string{"question", "action_approval"} {
		was, now := stored[id+"@2"], stored[id+"@3"]
		if was == nil || now == nil {
			t.Errorf("%s: want versions 2 and 3 in types/", id)
			continue
		}
		if got, _ := json.Marshal(now["services"]); string(got) != `["service:ask-worker"]` {
			t.Errorf("%s@3 services = %s, want [service:ask-worker]", id, got)
		}
		start, _ := now["start"].(map[string]any)
		if got, _ := json.Marshal(start["older_versions"]); string(got) != "[1,2]" {
			t.Errorf("%s@3 start.older_versions = %s, want [1, 2]", id, got)
		}
		wasStart, _ := was["start"].(map[string]any)
		start["older_versions"] = wasStart["older_versions"]
		delete(now, "services")
		named := 0
		for _, f := range now["fields"].([]any) {
			fm := f.(map[string]any)
			got, _ := json.Marshal(fm["writable_by_services"])
			if fm["writable_by_agents"] == true {
				named++
				if string(got) != `["service:ask-worker"]` {
					t.Errorf("%s@3 %s: writable_by_services = %s, want [service:ask-worker] (a field @2 opens to agents)", id, fm["id"], got)
				}
			} else if fm["writable_by_services"] != nil {
				t.Errorf("%s@3 %s: writable_by_services = %s, want none (a field @2 keeps from agents)", id, fm["id"], got)
			}
			delete(fm, "writable_by_services")
		}
		if named == 0 {
			t.Errorf("%s@3: no field names the service", id)
		}
		delete(now, "version")
		delete(was, "version")
		a, _ := json.Marshal(was)
		b, _ := json.Marshal(now)
		if string(a) != string(b) {
			t.Errorf("%s@3 differs from @2 in more than services, writable_by and start.older_versions:\n@2 %s\n@3 %s", id, a, b)
		}
	}
}
