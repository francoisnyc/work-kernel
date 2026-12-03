package policy

import (
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/francoisnyc/work-kernel/internal/item"
)

// Services (Ask a person, step 4). A service, service:<id>, acts as itself
// and is closed by default. It reads only the Items it created (it is
// their creator, for nobody): never in a namespace's general audience,
// never another's Item, whatever scope it is in. The rule has two forms
// of one meaning, as the customers' has: ServiceCondition, a predicate
// over an Item row for the item service's SQL, and Project, the one gate
// every outbound path goes through.

// ServiceOf returns the service the principal is; "" for anyone else.
func ServiceOf(p item.Principal) string {
	if item.IsKind(p.Actor, item.KindService) {
		return p.Actor
	}
	return ""
}

// ServiceArgs adds the named argument ServiceCondition reads: @svc, empty
// for anyone who is not a service (which makes the condition true).
func ServiceArgs(p item.Principal, args pgx.NamedArgs) {
	args["svc"] = ServiceOf(p)
}

// ServiceCondition is the rule as a predicate over the Item row alias m
// (true for anyone who is not a service). Use it beside VisibleCondition.
func ServiceCondition(m string) string {
	return fmt.Sprintf(`(@svc = '' or (%[1]s.created_by = @svc and %[1]s.created_on_behalf_of is null))`, m)
}

// serviceSees reports whether a service may read the Item: it created it,
// for nobody. Anyone else: true.
func serviceSees(p item.Principal, it item.Item) bool {
	svc := ServiceOf(p)
	return svc == "" || (it.CreatedBy == svc && it.CreatedOnBehalfOf == "")
}
