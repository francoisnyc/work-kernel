package typedef

import (
	"regexp"
	"slices"
	"strings"
)

// Services (Ask a person, step 4): a service, service:<id>, is a program
// that runs as a server and acts as itself, for nobody. It is closed by
// default, and a Type names it by name:
//
//	services: [service:ask-worker]   # it may create Items of the Type
//	fields:
//	  - {id: f_q, writable_by: [people, agents, 'service:ask-worker']}
//	transitions:
//	  - {from: open, to: done, allowed: ['principal:service:ask-worker']}
//
// A service creates Items only of a Type whose services lists it, writes
// only the fields whose writable_by names it, and makes only the moves
// whose allowed lets it in (by name, as creator, or by a field: that holds
// it). It reads only the Items it created.

// ServicePrefix starts a service principal's ID: service:<id>.
const ServicePrefix = "service:"

// CodeUnknownService: a writable_by entry service:<id>, or an allowed
// entry principal:service:<id>, names a service the Type's `services`
// does not list. A service reads only the Items it created, so one the
// key does not list could never use the entry.
const CodeUnknownService Code = "UNKNOWN_SERVICE"

// serviceID matches a service principal: service: and a lower-case name.
var serviceID = regexp.MustCompile(`^service:[a-z0-9][a-z0-9_-]{0,62}$`)

// IsServiceID reports whether s is a well-formed service principal.
func IsServiceID(s string) bool { return serviceID.MatchString(s) }

// CreatableBy reports whether the Type's services lists the service.
func (t *Type) CreatableBy(service string) bool { return slices.Contains(t.Services, service) }

// WritableByService reports whether the field's writable_by names the
// service.
func (f Field) WritableByService(service string) bool {
	return slices.Contains(f.WritableByServices, service)
}

// checkServices checks the key and every entry that names a service,
// failing closed: each services entry is service:<id>, once; not on a
// mirrored Type; and a service a field's writable_by or a transition's
// allowed names is one the key lists.
func (t *Type) checkServices(r reporter) {
	if len(t.Services) > 0 && t.Mirrored() {
		r.fail(CodeConflict, "services", "Remove services: a mirrored Type's Items are written by MirrorItem only",
			"services is declared on a mirrored Type")
	}
	for i, s := range t.Services {
		switch {
		case !IsServiceID(s):
			r.fail(CodeInvalidValue, at("services", i), "Write service:<id>, the id in lower case, digits, _ and -",
				"services entry %q is not service:<id>", s)
		case slices.Contains(t.Services[:i], s):
			r.fail(CodeDuplicate, at("services", i), "Remove the second one", "services names %s twice", s)
		}
	}
	named := func(p, where, s string) {
		switch {
		case !IsServiceID(s):
			r.fail(CodeInvalidValue, p, "Write service:<id>, the id in lower case, digits, _ and -",
				"%s: %q is not service:<id>", where, s)
		case !t.CreatableBy(s):
			r.fail(CodeUnknownService, p, "List the service in the Type's services, or remove the entry",
				"%s names %s, which the Type's services does not list", where, s)
		}
	}
	for i, f := range t.Fields {
		where := "field " + f.ID + ": writable_by"
		if f.writers != nil {
			for j, e := range f.writers {
				if strings.HasPrefix(e, ServicePrefix) {
					named(at(at("fields", i), "writable_by", j), where, e)
				}
			}
			continue
		}
		for _, e := range f.WritableByServices {
			named(at(at("fields", i), "writable_by"), where, e)
		}
	}
	for i, tr := range t.Transitions {
		for j, e := range tr.Allowed {
			if who, ok := strings.CutPrefix(e, AllowedPrincipalPrefix); ok && strings.HasPrefix(who, ServicePrefix) && who != ServicePrefix {
				named(at(at("transitions", i), "allowed", j), "transition "+tr.From+" -> "+tr.To+": allowed", who)
			}
		}
	}
}
