package api

// Item keys, step 2b: the two new reasons. KEY_TAKEN is ALREADY_EXISTS
// with no metadata (a named exception to "hidden and missing look the
// same": its message says nothing of which container holds the key);
// RENUMBER_LIMIT is FAILED_PRECONDITION with the limit and the count.

import (
	"fmt"
	"testing"

	"connectrpc.com/connect"

	"github.com/francoisnyc/work-kernel/internal/itemservice"
)

func TestErrorFor_KeyTaken(t *testing.T) {
	ce := errorFor(fmt.Errorf("create: %w", itemservice.ErrKeyTaken), "")
	if ce.Code() != connect.CodeAlreadyExists {
		t.Errorf("code = %v, want ALREADY_EXISTS", ce.Code())
	}
	ei, _ := info(t, ce)
	if ei.GetReason() != "KEY_TAKEN" || len(ei.GetMetadata()) != 0 {
		t.Errorf("ErrorInfo = %s %v, want KEY_TAKEN and no metadata", ei.GetReason(), ei.GetMetadata())
	}
	if msg, _ := ReasonMessage("KEY_TAKEN"); ce.Message() != msg {
		t.Errorf("message = %q, want the fixed %q", ce.Message(), msg)
	}
}

func TestErrorFor_RenumberLimit(t *testing.T) {
	ce := errorFor(&itemservice.RejectedError{Code: itemservice.CodeRenumberLimit, Reason: "this move would give 3 Items new keys",
		Metadata: map[string]string{"limit": "0", "count": "3"}}, "")
	if ce.Code() != connect.CodeFailedPrecondition {
		t.Errorf("code = %v, want FAILED_PRECONDITION", ce.Code())
	}
	ei, _ := info(t, ce)
	if ei.GetReason() != "RENUMBER_LIMIT" || ei.GetMetadata()["limit"] != "0" || ei.GetMetadata()["count"] != "3" {
		t.Errorf("ErrorInfo = %s %v, want RENUMBER_LIMIT, limit 0, count 3", ei.GetReason(), ei.GetMetadata())
	}
}

// Both have one fixed message, free of IDs and of keys.
func TestReasonMessage_KeyReasons(t *testing.T) {
	for _, r := range []string{"KEY_TAKEN", "RENUMBER_LIMIT"} {
		msg, ok := ReasonMessage(r)
		if !ok || msg == "" {
			t.Errorf("%s has no fixed message", r)
			continue
		}
		if idLike.MatchString(msg) {
			t.Errorf("%s's message %q contains something like an ID", r, msg)
		}
	}
}
