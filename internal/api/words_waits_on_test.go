// Tests for words everywhere, over the wire: a dry run of MigrateItem
// says whom the Item waits on under its own version (waits_on_before)
// and whom it would wait on under the version named (waits_on_after),
// policy.WaitsOnWhom's lists: roles as role:<name>, people by principal
// ID, sorted, each once. A migrate that writes leaves both empty.
//
// The file's name sorts after types_test.go: it registers Types when it
// runs, after TestListTypes_EveryVersionInOrder has listed them.
package api_test

import (
	"slices"
	"testing"

	"connectrpc.com/connect"

	kernelv1 "github.com/francoisnyc/work-kernel/gen/kernel/v1"
)

const (
	apiwaitV1 = "namespaces/acme/types/apiwait/versions/1"
	apiwaitV2 = "namespaces/acme/types/apiwait/versions/2"
)

// apiwait: queue -> review -> done. Version 1 queues it for wait_a, then
// waits on its owner. Version 2 queues it for wait_b and user:sam, then
// still waits on its owner.
func apiwaitSrc(version, queue, rest string) string {
	return "id: apiwait\nversion: " + version + "\ninitial_state: queue\n" +
		"fields:\n  - {id: f_title, type: string}\n  - {id: f_owner, type: principal}\n" +
		"states:\n  - {id: queue, category: waiting}\n  - {id: review, category: active}\n  - {id: done, category: done}\n" +
		"transitions:\n  - {from: queue, to: review, allowed: " + queue + "}\n" +
		"  - {from: review, to: done, allowed: ['field:f_owner']}\n" + rest
}

func TestMigrateItem_DryRunSaysWhomItWaitsOn(t *testing.T) {
	ctx := testCtx(t)
	registerAPIType(t, apiwaitSrc("1", "['role:wait_a']", ""))
	if _, err := pool.Exec(ctx, `insert into principal_roles (namespace_id, principal, role)
		values ('acme', 'user:bob', 'apiwait_admin'), ('acme', 'user:ana', 'wait_a') on conflict do nothing`); err != nil {
		t.Fatalf("grant roles: %v", err)
	}
	queued := create(t, "ana", apiwaitV1, map[string]any{"f_title": "queued " + word()}).Item.Name
	reviewed := create(t, "ana", apiwaitV1, map[string]any{"f_title": "in review " + word(), "f_owner": "user:bob"}).Item.Name
	transition(t, "ana", reviewed, "review")
	registerAPIType(t, apiwaitSrc("2", "['role:wait_b', 'principal:user:sam']",
		"migrate:\n  allowed: ['role:apiwait_admin']\nstart: {older_versions: all}\n"))

	dry := func(name string) *kernelv1.MigrateItemResponse {
		t.Helper()
		res, err := as("bob").MigrateItem(ctx, connect.NewRequest(&kernelv1.MigrateItemRequest{Name: name, Type: apiwaitV2, ValidateOnly: true}))
		if err != nil {
			t.Fatalf("the dry run of %s: %v", name, err)
		}
		if len(res.Msg.Problems) != 0 {
			t.Fatalf("test bug: %s does not fit: %v", name, res.Msg.Problems)
		}
		return res.Msg
	}
	cases := []struct {
		what          string
		name          string
		before, after []string
	}{
		{"in the queue: from wait_a's queue to wait_b's and sam", queued, []string{"role:wait_a"}, []string{"role:wait_b", "user:sam"}},
		{"in review: its owner under both", reviewed, []string{"user:bob"}, []string{"user:bob"}},
	}
	for _, c := range cases {
		got := dry(c.name)
		if !slices.Equal(got.WaitsOnBefore, c.before) || !slices.Equal(got.WaitsOnAfter, c.after) {
			t.Errorf("%s: waits_on_before %q, waits_on_after %q; want %q, %q",
				c.what, got.WaitsOnBefore, got.WaitsOnAfter, c.before, c.after)
		}
	}

	// A migrate that writes says nothing of whom the Item waits on.
	res, err := as("bob").MigrateItem(ctx, connect.NewRequest(&kernelv1.MigrateItemRequest{Name: queued, Type: apiwaitV2, RequestId: newID()}))
	if err != nil {
		t.Fatalf("the migrate: %v", err)
	}
	if len(res.Msg.WaitsOnBefore) != 0 || len(res.Msg.WaitsOnAfter) != 0 {
		t.Errorf("a migrate that writes: waits_on_before %q, waits_on_after %q; want both empty",
			res.Msg.WaitsOnBefore, res.Msg.WaitsOnAfter)
	}
}
