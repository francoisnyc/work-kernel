// Tests for the ops list of open incidents in pli (docs/design.md, "Ops
// list of open incidents"):
//
//	incident list [WORDS...] [--hook H] [FILTERS] [--newest] [--count] [--page-size N] [--page-token T]
//	item search|count ... --has-incident [--incident-hook H]
//
// incident list is SearchItems (or with --count, CountItems) with
// filter.incident, oldest incident first (order_by incident_opened; with
// --newest, desc), printed as item search prints.
package main

import (
	"testing"
)

func rowsOf(t *testing.T, out map[string]any) []map[string]any {
	t.Helper()
	items, _ := out["items"].([]any)
	rows := make([]map[string]any, len(items))
	for i, it := range items {
		rows[i] = it.(map[string]any)
	}
	return rows
}

// The ticket whose create_invoice gave up last is the first row with
// --newest, with its incident; bob, who holds no ops, lists too. Pages
// follow by their token.
func TestPli_IncidentList(t *testing.T) {
	pliGaveUp(t)
	name, inc := pliGaveUp(t)

	out := ok(t, "ana", "incident", "list", "--hook", "create_invoice", "--type", "ticket", "--newest", "--page-size", "1")
	rows := rowsOf(t, out)
	if len(rows) != 1 || rows[0]["name"] != name {
		t.Fatalf("incident list --newest = %v, want %s first", out, name)
	}
	incs, _ := rows[0]["incidents"].([]any)
	if len(incs) != 1 || incs[0].(map[string]any)["name"] != inc {
		t.Errorf("the row's incidents = %v, want %s", incs, inc)
	}
	token, _ := out["next_page_token"].(string)
	if token == "" {
		t.Fatalf("incident list --page-size 1 = %v, want a next_page_token (two incidents at least)", out)
	}
	next := rowsOf(t, ok(t, "ana", "incident", "list", "--hook", "create_invoice", "--type", "ticket", "--newest",
		"--page-size", "1", "--page-token", token))
	if len(next) != 1 || next[0]["name"] == name {
		t.Errorf("the second page = %v, want one other ticket", next)
	}

	if rows := rowsOf(t, ok(t, "bob", "incident", "list", "--newest", "--page-size", "1")); len(rows) != 1 || rows[0]["name"] != name {
		t.Errorf("bob's incident list = %v, want %s first", rows, name)
	}
	// Oldest first is the default: the newest ticket is not on page 1 of 1.
	if rows := rowsOf(t, ok(t, "ana", "incident", "list", "--page-size", "1")); len(rows) != 1 || rows[0]["name"] == name {
		t.Errorf("incident list (oldest first) = %v, want an older ticket than %s first", rows, name)
	}
}

// --count answers CountItems, both fields always; a count takes no order
// or page, and the hook alone is a usage error elsewhere.
func TestPli_IncidentList_Count_AndUsage(t *testing.T) {
	pliGaveUp(t)
	out := ok(t, "ana", "incident", "list", "--count", "--hook", "create_invoice")
	if n, _ := out["count"].(float64); n < 1 || out["capped"] == nil {
		t.Errorf("incident list --count = %v, want count >= 1 and capped printed", out)
	}
	for _, args := range [][]string{
		{"incident", "list", "--count", "--newest"},
		{"incident", "list", "--count", "--page-size", "5"},
		{"incident", "list", "--order-by", "f_title"},
		{"item", "search", "--incident-hook", "create_invoice"},
	} {
		if r := pli(t, "ana", args...); r.code != 2 {
			t.Errorf("pli %v: exit %d, stderr %q; want a usage error (2)", args, r.code, r.stderr)
		}
	}
}

// item search and item count take --has-incident and --incident-hook.
func TestPli_ItemSearch_HasIncident(t *testing.T) {
	name, inc := pliGaveUp(t)
	rows := rowsOf(t, ok(t, "ana", "item", "search", "--has-incident", "--incident-hook", "create_invoice",
		"--type", "ticket", "--order-by", "incident_opened desc", "--page-size", "1"))
	if len(rows) != 1 || rows[0]["name"] != name {
		t.Fatalf("item search --has-incident = %v, want %s first", rows, name)
	}
	if incs, _ := rows[0]["incidents"].([]any); len(incs) != 1 || incs[0].(map[string]any)["name"] != inc {
		t.Errorf("the row's incidents = %v, want %s", incs, inc)
	}
	out := ok(t, "ana", "item", "count", "--has-incident")
	if n, _ := out["count"].(float64); n < 1 {
		t.Errorf("item count --has-incident = %v, want at least 1", out)
	}
}
