// Tests for the ops list of open incidents through the public API
// (docs/design.md, "Ops list of open incidents"), on ticket v4's
// create_invoice (gaveUpOrder): ItemFilter.incident on SearchItems and
// CountItems, Item.incidents in the answer, the incident_opened order, and
// the refusals (a customer; ListItems).
package api_test

import (
	"slices"
	"testing"

	"connectrpc.com/connect"

	kernelv1 "github.com/francoisnyc/work-kernel/gen/kernel/v1"
)

func opsSearch(t *testing.T, who string, f *kernelv1.ItemFilter, order string, size int32) (*kernelv1.SearchItemsResponse, error) {
	t.Helper()
	res, err := as(who).SearchItems(testCtx(t), connect.NewRequest(&kernelv1.SearchItemsRequest{
		Parent: "namespaces/acme", Filter: f, OrderBy: order, PageSize: size,
	}))
	if err != nil {
		return nil, err
	}
	return res.Msg, nil
}

// The ticket whose create_invoice gave up last is the first row of
// "newest incident first", with its incident filled; a ticket whose
// incident was skipped is in no page of the list.
func TestOpsIncidents_API_SearchItems(t *testing.T) {
	skippedName, skippedInc := gaveUpOrder(t)
	if _, err := skipIncident(t, "sam-acme", skippedInc, kernelv1.SkipReason_SKIP_REASON_NOT_NEEDED); err != nil {
		t.Fatalf("skip: %v", err)
	}
	name, inc := gaveUpOrder(t)
	f := &kernelv1.ItemFilter{Types: []string{"namespaces/acme/types/ticket"},
		Incident: &kernelv1.IncidentFilter{Hook: "create_invoice"}}

	res, err := opsSearch(t, "sam-acme", f, "incident_opened desc", 1)
	if err != nil {
		t.Fatalf("SearchItems: %v", err)
	}
	if len(res.Items) != 1 || res.Items[0].Name != name {
		t.Fatalf("first row = %v, want %s", res.Items, name)
	}
	got := res.Items[0].Incidents
	if len(got) != 1 || got[0].Name != inc || got[0].Hook != "create_invoice" ||
		got[0].Status != kernelv1.IncidentStatus_INCIDENT_STATUS_OPEN || got[0].Reason != "BUDGET_EXHAUSTED" || got[0].OpenTime == nil {
		t.Errorf("row incidents = %v; want %s, create_invoice, OPEN, BUDGET_EXHAUSTED, an open time", got, inc)
	}

	// bob, staff without ops, lists too: each sees what they can read.
	if res, err := opsSearch(t, "bob", f, "incident_opened desc", 1); err != nil || len(res.Items) != 1 || res.Items[0].Name != name {
		t.Errorf("as bob: %v, %v; want %s first", res, err, name)
	}

	// Every page, oldest first: the skipped ticket is in none.
	token := ""
	for range 100 {
		res, err := as("sam-acme").SearchItems(testCtx(t), connect.NewRequest(&kernelv1.SearchItemsRequest{
			Parent: "namespaces/acme", Filter: f, OrderBy: "incident_opened", PageSize: 50, PageToken: token,
		}))
		if err != nil {
			t.Fatalf("SearchItems page: %v", err)
		}
		if slices.ContainsFunc(res.Msg.Items, func(it *kernelv1.Item) bool { return it.Name == skippedName }) {
			t.Errorf("the ticket whose incident was skipped is listed")
		}
		if token = res.Msg.NextPageToken; token == "" {
			break
		}
	}

	// Without the filter the same ticket carries no incidents in a search.
	plain, err := opsSearch(t, "sam-acme", &kernelv1.ItemFilter{Types: []string{"namespaces/acme/types/ticket"}}, "", 1)
	if err != nil {
		t.Fatalf("SearchItems without the filter: %v", err)
	}
	if len(plain.Items) != 1 || plain.Items[0].Name != name || len(plain.Items[0].Incidents) != 0 {
		t.Errorf("without the filter: %v; want %s, no incidents filled", plain.Items, name)
	}
}

// CountItems answers the filter: at least the ticket just given up.
func TestOpsIncidents_API_CountItems(t *testing.T) {
	gaveUpOrder(t)
	res, err := as("sam-acme").CountItems(testCtx(t), connect.NewRequest(&kernelv1.CountItemsRequest{
		Parent: "namespaces/acme", Filter: &kernelv1.ItemFilter{Incident: &kernelv1.IncidentFilter{}},
	}))
	if err != nil {
		t.Fatalf("CountItems: %v", err)
	}
	if res.Msg.Count < 1 {
		t.Errorf("CountItems = %v, want at least 1", res.Msg)
	}
}

// Refused: a customer's search or count with the filter; ListItems with
// it; incident_opened without it.
func TestOpsIncidents_API_Refusals(t *testing.T) {
	gaveUpOrder(t)
	f := &kernelv1.ItemFilter{Incident: &kernelv1.IncidentFilter{}}
	_, err := asCustomer("kim", "").SearchItems(testCtx(t), connect.NewRequest(&kernelv1.SearchItemsRequest{
		Parent: "namespaces/acme", Filter: f,
	}))
	invalid(t, "a customer's SearchItems with filter.incident", err, "filter.incident")
	_, err = asCustomer("kim", "").CountItems(testCtx(t), connect.NewRequest(&kernelv1.CountItemsRequest{
		Parent: "namespaces/acme", Filter: f,
	}))
	invalid(t, "a customer's CountItems with filter.incident", err, "filter.incident")
	_, err = as("sam-acme").ListItems(testCtx(t), connect.NewRequest(&kernelv1.ListItemsRequest{
		Parent: "namespaces/acme", Filter: f,
	}))
	invalid(t, "ListItems with filter.incident", err, "filter.incident")
	_, err = opsSearch(t, "sam-acme", &kernelv1.ItemFilter{Types: []string{"namespaces/acme/types/ticket"}}, "incident_opened", 1)
	invalid(t, "incident_opened without filter.incident", err, "order_by")
}
