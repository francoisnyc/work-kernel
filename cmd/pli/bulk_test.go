// Track 1, item 6, step 4: migrating in bulk, and the status of a Type's
// versions, as pli commands over the existing API (the owner's option A,
// no contract change):
//
//	type migrate TYPE@N [--from V,V] [--dry-run] [--limit N] [--request-id ID]
//	type status TYPE
//
// type migrate finds the open Items of TYPE that the caller sees on an
// older version (SearchItems), and sends one MigrateItem per Item, one at
// a time: each its own transaction, with the key <run id>/<item id>. With
// --dry-run each is a validate_only call. It prints one JSON report:
//
//	{"run_id": "...", "type": "namespaces/ns/types/T/versions/N", "dry_run": false,
//	 "items": [{"item": "...", "from": ".../versions/1", "outcome": "MIGRATED",
//	            "item_seq": "3", "commit_seq": "41"},
//	           {"item": "...", "from": "...", "outcome": "REFUSED", "checks": ["EVENTS_UNDELIVERED"]},
//	           {"item": "...", "from": "...", "outcome": "ERROR", "error": "PERMISSION_DENIED NOT_ALLOWED"}],
//	 "migrated": 1, "would_migrate": 0, "refused": 1, "errors": 1, "more": false}
//
// outcome is MIGRATED, WOULD_MIGRATE (dry run), REFUSED (NOT_MIGRATABLE or
// a dry run's problems, with the checks) or ERROR (any other answer). It
// exits 0 when every Item it tried migrated (or would), 1 otherwise, with
// "error: " and how many were not migrated on stderr. --limit (default
// 500) caps how many Items one run tries; more says some were left.
//
// type status prints the Type's versions, the latest, whether each is
// creatable now (kernel.v1.Type.creatable, the owner's option (b)), and how
// many open Items the caller sees on each:
//
//	{"type": "namespaces/ns/types/T", "versions": [
//	   {"name": ".../versions/1", "version": 1, "latest": false, "creatable": true, "open_items": 2}, ...]}
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/francoisnyc/work-kernel/internal/itemservice"
)

// One namespace per test, so the open Items each test counts are its own.
// In each, NS-ana asks for leave, NS-hr holds hr_admin (vacation_request@6
// lets that role migrate), NS-bob holds nothing.
const bulkTokensYAML = `  - {name: bdry-ana, token: dev-bdry-ana, principal: "user:ana", namespace: bdry}
  - {name: bdry-hr, token: dev-bdry-hr, principal: "user:hana", namespace: bdry}
  - {name: bdry-bob, token: dev-bdry-bob, principal: "user:bob", namespace: bdry}
  - {name: brun-ana, token: dev-brun-ana, principal: "user:ana", namespace: brun}
  - {name: brun-hr, token: dev-brun-hr, principal: "user:hana", namespace: brun}
  - {name: blim-ana, token: dev-blim-ana, principal: "user:ana", namespace: blim}
  - {name: blim-hr, token: dev-blim-hr, principal: "user:hana", namespace: blim}
  - {name: bsta-ana, token: dev-bsta-ana, principal: "user:ana", namespace: bsta}
  - {name: bsta-hr, token: dev-bsta-hr, principal: "user:hana", namespace: bsta}
`

var bulkNamespaces = []string{"bdry", "brun", "blim", "bsta"}

// bulkPool is the test database, for what the relay would do (deliver).
var bulkPool *pgxpool.Pool

func setUpBulk(ctx context.Context, k *itemservice.Service, pool *pgxpool.Pool) error {
	bulkPool = pool
	for _, ns := range bulkNamespaces {
		if err := k.EnsureNamespace(ctx, ns); err != nil {
			return err
		}
		if _, err := pool.Exec(ctx,
			`insert into principal_roles (namespace_id, principal, role) values ($1, 'user:hana', 'hr_admin')`, ns); err != nil {
			return err
		}
	}
	return nil
}

// leave creates a draft vacation request of this version as who.
func leave(t *testing.T, who string, version int, extra ...string) string {
	t.Helper()
	args := append([]string{"item", "create", "--type", fmt.Sprintf("vacation_request@%d", version),
		"--set", "f_start=2099-07-01", "--set", "f_end=2099-07-05", "--set", "f_days=5",
		"--set", "f_leave_type=annual", "--set", "f_comment=" + word()}, extra...)
	return itemOf(t, ok(t, who, args...))["name"].(string)
}

// deliver marks the Item's outbox rows delivered, as the relay would (no
// relay runs in these tests).
func deliver(t *testing.T, name string) {
	t.Helper()
	if _, err := bulkPool.Exec(context.Background(),
		`update outbox set delivered_at = now() where item_id = $1 and delivered_at is null`, bareID(name)); err != nil {
		t.Fatalf("deliver: %v", err)
	}
}

// undelivered is how many of the Item's events are still in the outbox.
func undelivered(t *testing.T, name string) int {
	t.Helper()
	var n int
	if err := bulkPool.QueryRow(context.Background(),
		`select count(*) from outbox where item_id = $1 and delivered_at is null`, bareID(name)).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// fits pins what the tests assume: the existing single-Item dry run finds
// the Item fits vacation_request@6.
func fits(t *testing.T, who, name string) {
	t.Helper()
	if ps, _ := ok(t, who, "item", "migrate", name, "--to", "vacation_request@6", "--dry-run")["problems"].([]any); len(ps) != 0 {
		t.Fatalf("test bug: %s does not fit vacation_request@6: %v", name, ps)
	}
}

func versionOf(t *testing.T, who, name string) string {
	t.Helper()
	return itemOf(t, ok(t, who, "item", "get", name))["type"].(string)
}

// report is type migrate's output.
type report struct {
	RunID        string       `json:"run_id"`
	Type         string       `json:"type"`
	DryRun       bool         `json:"dry_run"`
	Items        []itemReport `json:"items"`
	Migrated     int          `json:"migrated"`
	WouldMigrate int          `json:"would_migrate"`
	Refused      int          `json:"refused"`
	Errors       int          `json:"errors"`
	More         bool         `json:"more"`
}

type itemReport struct {
	Item      string   `json:"item"`
	From      string   `json:"from"`
	Outcome   string   `json:"outcome"`
	Checks    []string `json:"checks"`
	Error     string   `json:"error"`
	ItemSeq   string   `json:"item_seq"`
	CommitSeq string   `json:"commit_seq"`
}

func (r report) of(name string) (itemReport, bool) {
	i := slices.IndexFunc(r.Items, func(x itemReport) bool { return x.Item == name })
	if i < 0 {
		return itemReport{}, false
	}
	return r.Items[i], true
}

// bulk runs type migrate and decodes its report; want is the exit code.
func bulk(t *testing.T, who string, want int, args ...string) report {
	t.Helper()
	r := pli(t, who, append([]string{"type", "migrate"}, args...)...)
	if r.code != want {
		t.Fatalf("pli type migrate %v as %s: exit %d, stderr %q, stdout %q; want exit %d", args, who, r.code, r.stderr, r.stdout, want)
	}
	if want == 1 && !strings.HasPrefix(r.stderr, "error: ") {
		t.Errorf("stderr %q; want it to start with \"error: \"", r.stderr)
	}
	var out report
	if err := json.Unmarshal([]byte(r.stdout), &out); err != nil {
		t.Fatalf("stdout is not the report (%v): %q", err, r.stdout)
	}
	return out
}

const v6 = "/types/vacation_request/versions/6"

// A dry run lists every open Item on an older version the caller sees,
// with what a migrate would do, and writes nothing. A closed Item is not
// listed, nor one the caller does not see. One that would be refused says
// why, and makes the run exit 1; so does a caller who may not migrate.
func TestPli_TypeMigrate_DryRun(t *testing.T) {
	a := leave(t, "bdry-ana", 1)
	deliver(t, a)
	fits(t, "bdry-hr", a)
	b := leave(t, "bdry-ana", 3) // its create's event is still in the outbox
	if undelivered(t, b) == 0 {
		t.Fatal("test bug: vacation_request@3's create wrote no outbox row")
	}
	gone := leave(t, "bdry-ana", 1)
	ok(t, "bdry-ana", "item", "transition", gone, "--to", "withdrawn")
	deliver(t, gone)
	hidden := leave(t, "bdry-ana", 1, "--narrow", "user:ana")
	deliver(t, hidden)
	latest := leave(t, "bdry-ana", 6)
	deliver(t, latest)

	r := bulk(t, "bdry-hr", 1, "vacation_request@6", "--dry-run")
	if !r.DryRun || !strings.HasSuffix(r.Type, v6) {
		t.Errorf("report header = %+v", r)
	}
	if len(r.Items) != 2 || r.WouldMigrate != 1 || r.Refused != 1 || r.Migrated != 0 || r.Errors != 0 || r.More {
		t.Errorf("report = %+v; want a would migrate, b refused, nothing else", r)
	}
	if got, _ := r.of(a); got.Outcome != "WOULD_MIGRATE" || !strings.HasSuffix(got.From, "/types/vacation_request/versions/1") {
		t.Errorf("a = %+v; want WOULD_MIGRATE from version 1", got)
	}
	if got, _ := r.of(b); got.Outcome != "REFUSED" || !slices.Equal(got.Checks, []string{"EVENTS_UNDELIVERED"}) ||
		!strings.HasSuffix(got.From, "/types/vacation_request/versions/3") {
		t.Errorf("b = %+v; want REFUSED, [EVENTS_UNDELIVERED], from version 3", got)
	}
	for what, name := range map[string]string{"closed": gone, "not seen": hidden, "already latest": latest} {
		if _, listed := r.of(name); listed {
			t.Errorf("the %s Item is listed", what)
		}
	}
	// Nothing was written.
	if v := versionOf(t, "bdry-ana", a); !strings.HasSuffix(v, "/versions/1") {
		t.Errorf("after the dry run a is %s; want still version 1", v)
	}

	// Who may not migrate gets an ERROR for each Item, and exit 1.
	r = bulk(t, "bdry-bob", 1, "vacation_request@6", "--dry-run")
	if r.Errors != len(r.Items) || len(r.Items) == 0 {
		t.Errorf("as bob: %+v; want every Item an ERROR", r)
	}
	if got, _ := r.of(a); got.Outcome != "ERROR" || !strings.HasPrefix(got.Error, "PERMISSION_DENIED NOT_ALLOWED") {
		t.Errorf("as bob, a = %+v; want ERROR PERMISSION_DENIED NOT_ALLOWED", got)
	}
}

// A real run migrates each Item that fits, in its own write (item_seq and
// commit_seq in the report), goes on past a refusal, and exits 1 because
// one was refused. Each Item's key is <run id>/<item id>: the same call
// by hand with that key answers with the first result. A retry with the
// same run id lists afresh: the migrated Item is no longer on an older
// version, and the one refused before migrates once it fits.
func TestPli_TypeMigrate_ARunARefusalAndARetry(t *testing.T) {
	a := leave(t, "brun-ana", 1)
	deliver(t, a)
	fits(t, "brun-hr", a)
	b := leave(t, "brun-ana", 3)
	if undelivered(t, b) == 0 {
		t.Fatal("test bug: vacation_request@3's create wrote no outbox row")
	}
	c := leave(t, "brun-ana", 2)
	deliver(t, c)
	fits(t, "brun-hr", c)

	r := bulk(t, "brun-hr", 1, "vacation_request@6", "--request-id", "run-1")
	if r.RunID != "run-1" || r.DryRun || r.Migrated != 2 || r.Refused != 1 || r.Errors != 0 || len(r.Items) != 3 {
		t.Fatalf("report = %+v; want run-1: a and c migrated, b refused", r)
	}
	ga, _ := r.of(a)
	if ga.Outcome != "MIGRATED" || ga.ItemSeq == "" || ga.CommitSeq == "" {
		t.Errorf("a = %+v; want MIGRATED with item_seq and commit_seq", ga)
	}
	if gc, _ := r.of(c); gc.Outcome != "MIGRATED" {
		t.Errorf("c = %+v; want MIGRATED (after b's refusal, whatever the order)", gc)
	}
	if gb, _ := r.of(b); gb.Outcome != "REFUSED" || !slices.Equal(gb.Checks, []string{"EVENTS_UNDELIVERED"}) {
		t.Errorf("b = %+v; want REFUSED [EVENTS_UNDELIVERED]", gb)
	}
	for _, name := range []string{a, c} {
		if v := versionOf(t, "brun-ana", name); !strings.HasSuffix(v, v6) {
			t.Errorf("%s is %s; want version 6", name, v)
		}
	}
	if v := versionOf(t, "brun-ana", b); !strings.HasSuffix(v, "/versions/3") {
		t.Errorf("b is %s; want still version 3", v)
	}

	// The key of a's migrate is run-1/<a's id>: the same call answers
	// with the first result.
	again := ok(t, "brun-hr", "item", "migrate", a, "--to", "vacation_request@6", "--request-id", "run-1/"+bareID(a))
	if again["commit_seq"] != ga.CommitSeq || again["item_seq"] != ga.ItemSeq {
		t.Errorf("the migrate again with key run-1/<id> = %v; want the first result (item_seq %s, commit_seq %s)",
			again, ga.ItemSeq, ga.CommitSeq)
	}

	// A retry with the same run id, once b fits: only b is listed, and
	// it migrates; exit 0.
	deliver(t, b)
	r = bulk(t, "brun-hr", 0, "vacation_request@6", "--request-id", "run-1")
	if len(r.Items) != 1 || r.Items[0].Item != b || r.Items[0].Outcome != "MIGRATED" || r.Migrated != 1 || r.Refused != 0 {
		t.Errorf("the retry = %+v; want b alone, MIGRATED", r)
	}
	// A run with nothing left to do lists nothing and exits 0; with no
	// --request-id it makes up a run id and prints it.
	r = bulk(t, "brun-hr", 0, "vacation_request@6")
	if len(r.Items) != 0 || r.RunID == "" {
		t.Errorf("a run with nothing to do = %+v; want no Items and a run id", r)
	}
}

// --limit caps how many Items one run tries, and more says some were
// left; --from keeps the versions named.
func TestPli_TypeMigrate_LimitAndFrom(t *testing.T) {
	var ones []string
	for range 2 {
		n := leave(t, "blim-ana", 1)
		deliver(t, n)
		ones = append(ones, n)
	}
	three := leave(t, "blim-ana", 3)
	deliver(t, three)
	fits(t, "blim-hr", three)

	r := bulk(t, "blim-hr", 0, "vacation_request@6", "--dry-run", "--limit", "1")
	if len(r.Items) != 1 || r.WouldMigrate != 1 || !r.More {
		t.Errorf("--limit 1 dry run = %+v; want one Item and more", r)
	}

	r = bulk(t, "blim-hr", 0, "vacation_request@6", "--from", "3")
	if len(r.Items) != 1 || r.Items[0].Item != three || r.Migrated != 1 || r.More {
		t.Errorf("--from 3 = %+v; want the version 3 Item alone, migrated", r)
	}

	r = bulk(t, "blim-hr", 0, "vacation_request@6", "--limit", "1")
	if len(r.Items) != 1 || r.Migrated != 1 || !r.More {
		t.Errorf("--limit 1 = %+v; want one migrated and more", r)
	}
	r = bulk(t, "blim-hr", 0, "vacation_request@6", "--limit", "1")
	if len(r.Items) != 1 || r.Migrated != 1 || r.More {
		t.Errorf("--limit 1 again = %+v; want the last one migrated and no more", r)
	}
	for _, n := range ones {
		if v := versionOf(t, "blim-ana", n); !strings.HasSuffix(v, v6) {
			t.Errorf("%s is %s; want version 6", n, v)
		}
	}
}

// Usage errors exit 2 and nothing is sent.
func TestPli_TypeMigrate_UsageErrors(t *testing.T) {
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"type", "migrate"}, "TYPE@VERSION"},
		{[]string{"type", "migrate", "vacation_request"}, "TYPE@VERSION"},
		{[]string{"type", "migrate", "vacation_request@6", "--limit", "0"}, "--limit"},
		{[]string{"type", "migrate", "vacation_request@6", "--from", "x"}, "--from"},
		{[]string{"type", "status"}, "TYPE"},
		{[]string{"type", "status", "vacation_request@6"}, "TYPE"},
	} {
		r := pli(t, "blim-hr", c.args...)
		if r.code != 2 || !strings.Contains(r.stderr, c.want) {
			t.Errorf("pli %v: exit %d, stderr %q; want exit 2 naming %s", c.args, r.code, r.stderr, c.want)
		}
	}
}

// type status: every version of the Type, the latest marked, and how many
// open Items the caller sees on each. A closed Item is not counted, nor
// one the caller does not see; a migrate moves the count.
func TestPli_TypeStatus(t *testing.T) {
	type version struct {
		Name      string `json:"name"`
		Version   int    `json:"version"`
		Latest    bool   `json:"latest"`
		Creatable bool   `json:"creatable"`
		OpenItems int    `json:"open_items"`
	}
	type status struct {
		Type     string    `json:"type"`
		Versions []version `json:"versions"`
	}
	read := func(who string, typeID ...string) status {
		t.Helper()
		id := "vacation_request"
		if len(typeID) > 0 {
			id = typeID[0]
		}
		r := pli(t, who, "type", "status", id)
		if r.code != 0 {
			t.Fatalf("type status as %s: exit %d, stderr %q", who, r.code, r.stderr)
		}
		var s status
		if err := json.Unmarshal([]byte(r.stdout), &s); err != nil {
			t.Fatalf("stdout is not the status (%v): %q", err, r.stdout)
		}
		return s
	}
	counts := func(s status) []int {
		var out []int
		for _, v := range s.Versions {
			out = append(out, v.OpenItems)
		}
		return out
	}

	for range 2 {
		deliver(t, leave(t, "bsta-ana", 1))
	}
	three := leave(t, "bsta-ana", 3)
	deliver(t, three)
	gone := leave(t, "bsta-ana", 3)
	ok(t, "bsta-ana", "item", "transition", gone, "--to", "withdrawn")
	deliver(t, leave(t, "bsta-ana", 1, "--narrow", "user:ana"))

	s := read("bsta-hr")
	if s.Type != "namespaces/bsta/types/vacation_request" || len(s.Versions) != 6 {
		t.Fatalf("status = %+v; want vacation_request's six versions", s)
	}
	for i, v := range s.Versions {
		want := fmt.Sprintf("namespaces/bsta/types/vacation_request/versions/%d", i+1)
		// vacation_request@6 keeps every older version open.
		if v.Name != want || v.Version != i+1 || v.Latest != (i == 5) || !v.Creatable {
			t.Errorf("versions[%d] = %+v; want %s, creatable, latest only for 6", i, v, want)
		}
	}
	if got := counts(s); !slices.Equal(got, []int{2, 0, 1, 0, 0, 0}) {
		t.Errorf("hr's open Items per version = %v; want [2 0 1 0 0 0] (not the closed one, not the one hr does not see)", got)
	}
	// build_step@2 keeps no older version open: version 1 is not creatable.
	bs := read("bsta-hr", "build_step")
	if len(bs.Versions) != 2 || bs.Versions[0].Creatable || !bs.Versions[1].Creatable || !bs.Versions[1].Latest {
		t.Errorf("build_step's status = %+v; want version 1 not creatable, version 2 latest and creatable", bs)
	}
	// ana sees her narrowed request too.
	if got := counts(read("bsta-ana")); !slices.Equal(got, []int{3, 0, 1, 0, 0, 0}) {
		t.Errorf("ana's open Items per version = %v; want [3 0 1 0 0 0]", got)
	}
	// A migrate moves the count.
	ok(t, "bsta-hr", "item", "migrate", three, "--to", "vacation_request@6")
	if got := counts(read("bsta-hr")); !slices.Equal(got, []int{2, 0, 0, 0, 0, 1}) {
		t.Errorf("after the migrate, hr's open Items per version = %v; want [2 0 0 0 0 1]", got)
	}
}
