// Tests for track 1, item 6, step 2: the Type key migrate.allowed and its
// load checks.
//
//   - migrate: {allowed: [role:<name>, principal:user:<id>]}: who may
//     migrate an open Item of an older version to this one, while it is the
//     latest. Absent: nobody. The item service applies it
//     (internal/itemservice, migrate_test.go).
//   - Stage 2, the Type alone: a block that says nothing (REQUIRED); a list
//     that names nobody, and an entry that is not a role or a user:
//     creator, field:, nobody, container_creator, people, agents, an agent,
//     a customer, the timer, a role with no name (INVALID_VALUE); an entry
//     twice (DUPLICATE, on the second); a key the block does not have
//     (UNKNOWN_KEY).
//   - The stored form keeps the block, and a Type without one stores no
//     key for it.
package typedef_test

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/francoisnyc/work-kernel/internal/typedef"
)

func TestMigrateKey_Parses(t *testing.T) {
	ty, err := typedef.Parse([]byte(stAsk(2, "migrate:\n  allowed: ['role:ask_admin', 'principal:user:ana']\n")))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if ty.Migrate == nil || !slices.Equal(ty.Migrate.Allowed, []string{"role:ask_admin", "principal:user:ana"}) {
		t.Errorf("Migrate = %+v, want allowed [role:ask_admin principal:user:ana]", ty.Migrate)
	}
	// On a first version too: there is no older Item yet, and the key is
	// still a valid thing to say.
	if _, err := typedef.Parse([]byte(stAsk(1, "migrate:\n  allowed: ['role:ask_admin']\n"))); err != nil {
		t.Errorf("the key on a first version: %v", err)
	}
	plain, err := typedef.Parse([]byte(stAsk(2, "")))
	if err != nil || plain.Migrate != nil {
		t.Errorf("a Type without the block: Migrate = %+v, %v; want nil", plain.Migrate, err)
	}
}

func TestMigrateKey_TheTypeAlone(t *testing.T) {
	cases := []struct {
		name, block string
		code        typedef.Code
		path        string
	}{
		{"a block that says nothing", "migrate: {}\n", typedef.CodeRequired, "migrate"},
		{"a list that names nobody", "migrate:\n  allowed: []\n", typedef.CodeInvalidValue, "migrate.allowed"},
		{"creator: an administrator's act, not the requester's", "migrate:\n  allowed: [creator]\n", typedef.CodeInvalidValue, "migrate.allowed[0]"},
		{"a field of the Item", "migrate:\n  allowed: ['field:f_title']\n", typedef.CodeInvalidValue, "migrate.allowed[0]"},
		{"nobody: leave the key out", "migrate:\n  allowed: [nobody]\n", typedef.CodeInvalidValue, "migrate.allowed[0]"},
		{"container_creator", "migrate:\n  allowed: [container_creator]\n", typedef.CodeInvalidValue, "migrate.allowed[0]"},
		{"people", "migrate:\n  allowed: [people]\n", typedef.CodeInvalidValue, "migrate.allowed[0]"},
		{"agents", "migrate:\n  allowed: ['role:ask_admin', agents]\n", typedef.CodeInvalidValue, "migrate.allowed[1]"},
		{"an agent principal", "migrate:\n  allowed: ['principal:agent:bot']\n", typedef.CodeInvalidValue, "migrate.allowed[0]"},
		{"a customer", "migrate:\n  allowed: ['principal:customer:kim']\n", typedef.CodeInvalidValue, "migrate.allowed[0]"},
		{"the timer", "migrate:\n  allowed: ['principal:system:timer']\n", typedef.CodeInvalidValue, "migrate.allowed[0]"},
		{"a role with no name", "migrate:\n  allowed: ['role:']\n", typedef.CodeInvalidValue, "migrate.allowed[0]"},
		{"an entry twice", "migrate:\n  allowed: ['role:ask_admin', 'principal:user:ana', 'role:ask_admin']\n", typedef.CodeDuplicate, "migrate.allowed[2]"},
		{"a key the block does not have", "migrate:\n  allowed: ['role:ask_admin']\n  except: [creator]\n", typedef.CodeUnknownKey, "migrate.except"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ty, err := typedef.Parse([]byte(stAsk(2, c.block)))
			if err == nil {
				t.Fatalf("Parse loaded it (Migrate = %+v); want %s at %s", ty.Migrate, c.code, c.path)
			}
			wantOne(t, problemsOf(t, err), c.code, c.path, "ask", 2)
		})
	}
}

func TestMigrateKey_StoredForm(t *testing.T) {
	with := storedJSON(t, stAsk(2, "migrate:\n  allowed: ['role:ask_admin']\n"))
	if !strings.Contains(string(with), `"migrate":{"allowed":["role:ask_admin"]}`) {
		t.Errorf("stored as %s; want it to hold the migrate block", with)
	}
	back, err := typedef.FromJSON(with)
	if err != nil || back.Migrate == nil || !slices.Equal(back.Migrate.Allowed, []string{"role:ask_admin"}) {
		t.Errorf("read back: Migrate = %+v, %v", back.Migrate, err)
	}
	if without := storedJSON(t, stAsk(2, "")); strings.Contains(string(without), "migrate") {
		t.Errorf("a Type without the block stores %s; want no migrate key", without)
	}
}

// The Types of the repository with the key: ticket@9, for the role
// ticket_admin (the scenario migrates a ticket to it); since track 1, item
// 6, step 4, ticket@10 keeps it, vacation_request@6 names hr_admin, and
// incident@10 and equipment_request@4 name desk_admin.
func TestMigrateKey_TheRepositoryTypes(t *testing.T) {
	types, err := typedef.ParseDir("../../types")
	if err != nil {
		t.Fatalf("ParseDir: %v", err)
	}
	want := map[string]string{
		"ticket@9":            "role:ticket_admin",
		"ticket@10":           "role:ticket_admin",
		"vacation_request@6":  "role:hr_admin",
		"incident@10":         "role:desk_admin",
		"equipment_request@4": "role:desk_admin",
		// Words everywhere.
		"fulfilment_task@2": "role:desk_admin",
		"leave_balance@2":   "role:hr_admin",
		"access_request@5":  "role:access_admin",
	}
	found := map[string]bool{}
	for _, ty := range types {
		at := fmt.Sprintf("%s@%d", ty.ID, ty.Version)
		if role, ok := want[at]; ok {
			found[at] = ty.Migrate != nil && slices.Equal(ty.Migrate.Allowed, []string{role})
			continue
		}
		if ty.Migrate != nil {
			t.Errorf("%s has a migrate block %+v; only %v should", at, ty.Migrate, want)
		}
	}
	for at, role := range want {
		if !found[at] {
			t.Errorf("%s should let %s migrate to it, and no one else", at, role)
		}
	}
}
