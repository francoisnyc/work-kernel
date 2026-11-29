// Which versions are open to new Items, over the wire (track 1, item 6,
// step 4; the owner's option (b)): kernel.v1's Type grows by one additive
// field, creatable (23), computed when read from the latest registered
// version's start.older_versions. The latest version is always creatable;
// an older one only if the latest keeps it open.
package api_test

import (
	"fmt"
	"testing"

	"connectrpc.com/connect"

	kernelv1 "github.com/francoisnyc/work-kernel/gen/kernel/v1"
)

// Versions of types/ and whether a create of each is allowed now:
// build_step@2 keeps no older version open; approval@3 has no start block
// (only a reaction creates an approval), so 1 and 2 are closed; ticket@10
// keeps all; equipment_request@4 keeps 1 to 3.
var creatable = map[string]bool{
	"build_step/versions/1":        false,
	"build_step/versions/2":        true,
	"approval/versions/1":          false,
	"approval/versions/2":          false,
	"approval/versions/3":          true,
	"ticket/versions/1":            true,
	"ticket/versions/9":            true,
	"ticket/versions/10":           true,
	"equipment_request/versions/1": true,
	"equipment_request/versions/3": true,
	"equipment_request/versions/4": true,
}

func TestListTypes_Creatable(t *testing.T) {
	res, err := as("bea").ListTypes(testCtx(t), connect.NewRequest(&kernelv1.ListTypesRequest{
		Parent: "namespaces/globex",
	}))
	if err != nil {
		t.Fatalf("ListTypes: %v", err)
	}
	latest := map[string]int32{}
	for _, ty := range res.Msg.Types {
		latest[ty.TypeId] = max(latest[ty.TypeId], ty.Version)
	}
	seen := 0
	for _, ty := range res.Msg.Types {
		short := fmt.Sprintf("%s/versions/%d", ty.TypeId, ty.Version)
		if want, listed := creatable[short]; listed {
			seen++
			if ty.Creatable != want {
				t.Errorf("%s: creatable = %v, want %v", ty.Name, ty.Creatable, want)
			}
		}
		// Every Type's latest version is creatable.
		if ty.Version == latest[ty.TypeId] && !ty.Creatable {
			t.Errorf("%s is the latest version of %s: creatable = false, want true", ty.Name, ty.TypeId)
		}
	}
	if seen != len(creatable) {
		t.Errorf("ListTypes listed %d of the %d versions this test names", seen, len(creatable))
	}
}

func TestGetType_Creatable(t *testing.T) {
	for short, want := range creatable {
		res, err := as("bea").GetType(testCtx(t), connect.NewRequest(&kernelv1.GetTypeRequest{
			Name: "namespaces/globex/types/" + short,
		}))
		if err != nil {
			t.Errorf("GetType %s: %v", short, err)
			continue
		}
		if got := res.Msg.Type.GetCreatable(); got != want {
			t.Errorf("GetType %s: creatable = %v, want %v", short, got, want)
		}
	}
}
