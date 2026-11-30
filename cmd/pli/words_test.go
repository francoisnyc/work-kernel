// Words everywhere: the dry run of type migrate warns when an Item's
// queue or waiting-on would change, from MigrateItem's waits_on_before
// and waits_on_after (policy.WaitsOnWhom under each version). Each Item's
// line gains "warnings", the report "queue_changes" (how many Items'
// would change), and stderr one line: "warning: n of m Items would change
// who they wait on". A warning changes no exit code; a migrate that writes
// warns of nothing.
//
// The file's name sorts last: it registers a Type of its own when it
// runs, after the tests that list or count the Types of types/.
package main

import (
	"context"
	"slices"
	"testing"

	"github.com/francoisnyc/work-kernel/internal/itemservice"
	"github.com/francoisnyc/work-kernel/internal/typedef"
)

func TestWaitWarnings(t *testing.T) {
	cases := []struct {
		name          string
		before, after []string
		want          []string
	}{
		{"nothing changes", []string{"role:desk_agent", "user:sam"}, []string{"role:desk_agent", "user:sam"}, nil},
		{"both empty", nil, nil, nil},
		{"joins a queue", nil, []string{"role:desk_agent"}, []string{"would join the desk_agent queue"}},
		{"leaves a queue", []string{"role:desk_agent"}, nil, []string{"would leave the desk_agent queue"}},
		{"waits on a person", []string{"role:desk_agent"}, []string{"role:desk_agent", "user:sam"}, []string{"would wait on user:sam"}},
		{"no longer waits on a person", []string{"user:sam"}, nil, []string{"would no longer wait on user:sam"}},
		{"gains first, then losses, in the lists' order",
			[]string{"role:wait_a", "user:bob"}, []string{"role:wait_b", "user:sam"},
			[]string{"would join the wait_b queue", "would wait on user:sam", "would leave the wait_a queue", "would no longer wait on user:bob"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := waitWarnings(c.before, c.after); !slices.Equal(got, c.want) {
				t.Errorf("waitWarnings(%q, %q) = %q, want %q", c.before, c.after, got, c.want)
			}
		})
	}
}

// pliwait: queue -> review -> done, in namespace brun. Version 1 queues it
// for wait_a; version 2 for wait_b and user:sam. Both then wait on its owner.
func pliwaitSrc(version, queue, rest string) string {
	return "id: pliwait\nversion: " + version + "\ninitial_state: queue\n" +
		"fields:\n  - {id: f_title, type: string}\n  - {id: f_owner, type: principal}\n" +
		"states:\n  - {id: queue, category: waiting}\n  - {id: review, category: active}\n  - {id: done, category: done}\n" +
		"transitions:\n  - {from: queue, to: review, allowed: " + queue + "}\n" +
		"  - {from: review, to: done, allowed: ['field:f_owner']}\n" + rest
}

func registerPliType(t *testing.T, src string) {
	t.Helper()
	ty, err := typedef.Parse([]byte(src))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if err := itemservice.New(bulkPool).RegisterType(context.Background(), ty); err != nil {
		t.Fatalf("register %s v%d: %v", ty.ID, ty.Version, err)
	}
}

func TestPli_TypeMigrate_DryRunWarnsWhenWhoWaitsChanges(t *testing.T) {
	if _, err := bulkPool.Exec(context.Background(), `insert into principal_roles (namespace_id, principal, role)
		values ('brun', 'user:ana', 'wait_a'), ('brun', 'user:hana', 'pliwait_admin') on conflict do nothing`); err != nil {
		t.Fatalf("grant roles: %v", err)
	}
	registerPliType(t, pliwaitSrc("1", "['role:wait_a']", ""))
	create := func(extra ...string) string {
		args := append([]string{"item", "create", "--type", "pliwait@1", "--set", "f_title=" + word()}, extra...)
		name := itemOf(t, ok(t, "brun-ana", args...))["name"].(string)
		deliver(t, name)
		return name
	}
	queued := create()
	reviewed := create("--set", "f_owner=user:bob")
	ok(t, "brun-ana", "item", "transition", reviewed, "--to", "review")
	deliver(t, reviewed)
	registerPliType(t, pliwaitSrc("2", "['role:wait_b', 'principal:user:sam']",
		"migrate:\n  allowed: ['role:pliwait_admin']\nstart: {older_versions: all}\n"))

	r := pli(t, "brun-hr", "type", "migrate", "pliwait@2", "--dry-run")
	if r.code != 0 {
		t.Fatalf("the dry run: exit %d, stderr %q; want 0 (a warning changes no exit code)", r.code, r.stderr)
	}
	if want := "warning: 1 of 2 Items would change who they wait on\n"; r.stderr != want {
		t.Errorf("stderr %q, want %q", r.stderr, want)
	}
	out := r.json(t)
	if got := out["queue_changes"]; got != float64(1) {
		t.Errorf("queue_changes = %v, want 1", got)
	}
	warnings := map[string][]string{}
	for _, x := range out["items"].([]any) {
		line := x.(map[string]any)
		var ws []string
		for _, w := range asList(line["warnings"]) {
			ws = append(ws, w.(string))
		}
		warnings[line["item"].(string)] = ws
	}
	if got, want := warnings[queued], []string{"would join the wait_b queue", "would wait on user:sam", "would leave the wait_a queue"}; !slices.Equal(got, want) {
		t.Errorf("the queued Item's warnings = %q, want %q", got, want)
	}
	if got, listed := warnings[reviewed]; !listed || got != nil {
		t.Errorf("the Item in review (its owner under both): listed %v, warnings %q; want listed, none", listed, got)
	}

	// The migrate that writes warns of nothing.
	r = pli(t, "brun-hr", "type", "migrate", "pliwait@2")
	if r.code != 0 || r.stderr != "" {
		t.Fatalf("the migrate: exit %d, stderr %q; want 0 and nothing", r.code, r.stderr)
	}
	out = r.json(t)
	if got := out["queue_changes"]; got != float64(0) {
		t.Errorf("the migrate: queue_changes = %v, want 0", got)
	}
	for _, x := range out["items"].([]any) {
		if ws, has := x.(map[string]any)["warnings"]; has {
			t.Errorf("the migrate: %v has warnings %v", x.(map[string]any)["item"], ws)
		}
	}
}

func asList(v any) []any {
	l, _ := v.([]any)
	return l
}
