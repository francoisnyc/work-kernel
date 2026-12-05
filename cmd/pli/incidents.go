package main

// Incidents: an action hook that gave up, on its Item (item get prints
// them), the list of the Items with one, and the two moves that close one.
//
//	incident list [WORDS...] [--hook H] [FILTERS] [PAGING] [--newest] [--count]
//	incident retry INCIDENT | ITEM ID [--etag E] [--request-id ID]
//	incident skip  INCIDENT | ITEM ID --reason done_by_hand|not_needed [--etag E] [--request-id ID]
//
// INCIDENT is an incident's name, as item get prints it; or ITEM (a name or
// a bare ID) and the incident's bare ID.

import (
	"context"
	"flag"

	"connectrpc.com/connect"

	kernelv1 "github.com/francoisnyc/work-kernel/gen/kernel/v1"
)

var skipReasonsIn = map[string]kernelv1.SkipReason{
	"done_by_hand": kernelv1.SkipReason_SKIP_REASON_DONE_BY_HAND,
	"not_needed":   kernelv1.SkipReason_SKIP_REASON_NOT_NEEDED,
}

// incidentList is item search --has-incident [--incident-hook H], oldest
// incident first (order_by incident_opened; --newest, desc), printed the
// same way; with --count, item count's answer.
func (c *cli) incidentList(ctx context.Context, args []string) error {
	return c.search(ctx, "incident list", args)
}

// incidentRef turns INCIDENT, or ITEM ID, into an incident's name.
func (c *cli) incidentRef(name string, pos []string) (string, error) {
	switch len(pos) {
	case 1:
		return pos[0], nil
	case 2:
		return c.itemRef(pos[0]) + "/incidents/" + pos[1], nil
	}
	return "", usagef("%s wants INCIDENT, or ITEM ID, got %d arguments", name, len(pos))
}

func (c *cli) incidentRetry(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("incident retry", flag.ContinueOnError)
	etag := fs.String("etag", "", "write only if the Item is still at this etag")
	requestID := fs.String("request-id", newRequestID(), "idempotency key")
	pos, err := parse(fs, args)
	if err != nil {
		return err
	}
	name, err := c.incidentRef("incident retry", pos)
	if err != nil {
		return err
	}
	res, err := c.c.RetryIncident(ctx, connect.NewRequest(&kernelv1.RetryIncidentRequest{
		Name: name, RequestId: *requestID, Etag: *etag,
	}))
	if err != nil {
		return err
	}
	return c.print(res.Msg)
}

func (c *cli) incidentSkip(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("incident skip", flag.ContinueOnError)
	reason := fs.String("reason", "", "why the effect is given up: done_by_hand or not_needed")
	etag := fs.String("etag", "", "write only if the Item is still at this etag")
	requestID := fs.String("request-id", newRequestID(), "idempotency key")
	pos, err := parse(fs, args)
	if err != nil {
		return err
	}
	name, err := c.incidentRef("incident skip", pos)
	if err != nil {
		return err
	}
	r, ok := skipReasonsIn[*reason]
	if !ok {
		return usagef("--reason is required: done_by_hand or not_needed, not %q", *reason)
	}
	res, err := c.c.SkipIncident(ctx, connect.NewRequest(&kernelv1.SkipIncidentRequest{
		Name: name, RequestId: *requestID, Etag: *etag, Reason: r,
	}))
	if err != nil {
		return err
	}
	return c.print(res.Msg)
}
