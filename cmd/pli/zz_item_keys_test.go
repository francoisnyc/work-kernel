// Tests for item keys, step 2b, in pli (docs/design.md, "Item keys"):
// `item create --key` gives a keyed container its key; a bare key names
// an Item wherever ITEM goes (upper-cased, so `pli item get pay-1` works);
// the answers carry Item.key.
//
// The file is named zz_ so that its tests, which register Types of their
// own in the shared database, run after main_test.go (TestPli_Types), which
// expects exactly the repository's Types (go test runs files in name order,
// as versions_migrate_test.go already relies on).
package main

import (
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"

	"github.com/francoisnyc/work-kernel/internal/typedef"
)

const plikSpaceSrc = `
id: plikspace
version: 1
fields:
  - {id: f_name, type: string}
keyed: true
`

const plikStorySrc = `
id: plikstory
version: 1
fields:
  - {id: f_title, type: string}
`

var plikOnce sync.Once

func plikTypes(t *testing.T) {
	t.Helper()
	plikOnce.Do(func() {
		for _, src := range []string{plikSpaceSrc, plikStorySrc} {
			ty, err := typedef.Parse([]byte(src))
			if err != nil {
				t.Fatalf("parse: %v", err)
			}
			if err := pliKernel.RegisterType(t.Context(), ty); err != nil {
				t.Fatalf("register %s: %v", ty.ID, err)
			}
		}
	})
}

// plikKey is a key no other test uses.
func plikKey() string {
	return "P" + strings.ToUpper(strings.ReplaceAll(uuid.NewString(), "-", "")[:8])
}

func TestPli_ItemKeys(t *testing.T) {
	plikTypes(t)
	key := plikKey()
	space := itemOf(t, ok(t, "ana", "item", "create", "--type", "plikspace@1", "--key", strings.ToLower(key)))
	if space["key"] != key {
		t.Fatalf("the space's key = %v, want %s", space["key"], key)
	}
	// --in takes a bare key.
	story := itemOf(t, ok(t, "ana", "item", "create", "--type", "plikstory@1", "--in", key, "--set", "f_title=hello"))
	if story["key"] != key+"-1" || story["container"] != space["name"] {
		t.Fatalf("the story = %v; want key %s-1 in %v", story, key, space["name"])
	}
	// item get by a bare key, in any case; the answer names the UUID.
	for _, ref := range []string{key + "-1", strings.ToLower(key) + "-1"} {
		got := itemOf(t, ok(t, "bob", "item", "get", ref))
		if got["name"] != story["name"] || got["key"] != key+"-1" {
			t.Errorf("item get %s = %v, %v; want %v", ref, got["name"], got["key"], story["name"])
		}
	}
	if got := itemOf(t, ok(t, "bob", "item", "get", key)); got["name"] != space["name"] {
		t.Errorf("item get %s = %v, want the space", key, got["name"])
	}
	// A write by key.
	up := itemOf(t, ok(t, "ana", "item", "update", key+"-1", "--set", "f_title=by key"))
	if up["name"] != story["name"] || up["fields"].(map[string]any)["f_title"] != "by key" {
		t.Errorf("item update by key = %v", up)
	}
	fails(t, "ana", "NOT_FOUND", "item", "get", key+"-99")
	fails(t, "ana", "ALREADY_EXISTS KEY_TAKEN", "item", "create", "--type", "plikspace@1", "--key", key)
	fails(t, "ana", "INVALID_ARGUMENT INVALID_REQUEST", "item", "create", "--type", "plikspace@1")
}
