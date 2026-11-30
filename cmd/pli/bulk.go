package main

// Track 1, item 6, step 4: migrating in bulk, and the status of a Type's
// versions, over the existing API (no contract change beyond
// Type.creatable). Every write is one MigrateItem call: the item service's
// own write path, one transaction per Item.
//
// Words everywhere: a dry run also warns when whom an Item waits on would
// change (MigrateItem's waits_on_before and waits_on_after). The Item's
// line gains "warnings", queue_changes counts those Items, and stderr says
// "warning: n of m Items would change who they wait on". A warning changes
// no exit status.

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"connectrpc.com/connect"
	"google.golang.org/genproto/googleapis/rpc/errdetails"

	kernelv1 "github.com/francoisnyc/work-kernel/gen/kernel/v1"
)

// openCategories are the state categories of an open Item: every one but
// done and canceled (a migrate refuses those as closed).
var openCategories = []kernelv1.StateCategory{
	kernelv1.StateCategory_STATE_CATEGORY_TRIAGE,
	kernelv1.StateCategory_STATE_CATEGORY_BACKLOG,
	kernelv1.StateCategory_STATE_CATEGORY_TODO,
	kernelv1.StateCategory_STATE_CATEGORY_ACTIVE,
	kernelv1.StateCategory_STATE_CATEGORY_WAITING,
	kernelv1.StateCategory_STATE_CATEGORY_NONE,
}

// openItems lists every open Item of the Type (a name without a version)
// that the caller sees, page by page. It is a snapshot: an Item created
// after it was read is left for the next run.
func (c *cli) openItems(ctx context.Context, typeName string) ([]*kernelv1.Item, error) {
	var out []*kernelv1.Item
	token := ""
	for {
		res, err := c.c.SearchItems(ctx, connect.NewRequest(&kernelv1.SearchItemsRequest{
			Parent:    "namespaces/" + c.ns,
			Filter:    &kernelv1.ItemFilter{Types: []string{typeName}, Categories: openCategories},
			PageSize:  500,
			PageToken: token,
		}))
		if err != nil {
			return nil, err
		}
		out = append(out, res.Msg.Items...)
		if token = res.Msg.NextPageToken; token == "" {
			return out, nil
		}
	}
}

// versionNumber is the version number at the end of a Type version's name.
func versionNumber(name string) int {
	n, _ := strconv.Atoi(name[strings.LastIndex(name, "/")+1:])
	return n
}

// bulkItem is one Item's line in type migrate's report.
type bulkItem struct {
	Item      string   `json:"item"`
	From      string   `json:"from"`
	Outcome   string   `json:"outcome"` // MIGRATED, WOULD_MIGRATE, REFUSED, ERROR
	Checks    []string `json:"checks,omitempty"`
	Error     string   `json:"error,omitempty"`
	ItemSeq   string   `json:"item_seq,omitempty"`
	CommitSeq string   `json:"commit_seq,omitempty"`
	// A dry run's words for a change of whom the Item waits on (waitWarnings).
	Warnings []string `json:"warnings,omitempty"`
}

type bulkReport struct {
	RunID        string     `json:"run_id"`
	Type         string     `json:"type"`
	DryRun       bool       `json:"dry_run"`
	Items        []bulkItem `json:"items"`
	Migrated     int        `json:"migrated"`
	WouldMigrate int        `json:"would_migrate"`
	Refused      int        `json:"refused"`
	Errors       int        `json:"errors"`
	More         bool       `json:"more"`
	// How many Items' warnings say whom they wait on would change.
	QueueChanges int `json:"queue_changes"`
}

// waitWarnings words what a migrate would change in whom an Item waits
// on, from the dry run's waits_on_before and waits_on_after: first what
// it gains, then what it loses, each in the lists' order. A role reads
// "would join the desk_agent queue" or "would leave the desk_agent
// queue"; a person "would wait on user:sam" or "would no longer wait on
// user:sam". Nil when nothing changes.
func waitWarnings(before, after []string) []string {
	var out []string
	for _, w := range after {
		if !slices.Contains(before, w) {
			if role, ok := strings.CutPrefix(w, "role:"); ok {
				out = append(out, "would join the "+role+" queue")
			} else {
				out = append(out, "would wait on "+w)
			}
		}
	}
	for _, w := range before {
		if !slices.Contains(after, w) {
			if role, ok := strings.CutPrefix(w, "role:"); ok {
				out = append(out, "would leave the "+role+" queue")
			} else {
				out = append(out, "would no longer wait on "+w)
			}
		}
	}
	return out
}

// typeMigrate migrates every open Item of a Type the caller sees from an
// older version to TYPE@N, one MigrateItem at a time, and prints a report.
// Each Item's idempotency key is <run id>/<item id>, so a run repeated with
// its --request-id answers an Item already done with the first result. A
// refusal or an error does not stop the run; the exit status is 1 if any
// Item was not migrated.
func (c *cli) typeMigrate(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("type migrate", flag.ContinueOnError)
	from := fs.String("from", "", "only Items on these versions, comma-separated (1,3)")
	dryRun := fs.Bool("dry-run", false, "check only: write nothing, report what each migrate would do")
	limit := fs.Int("limit", 500, "the most Items one run tries")
	runID := fs.String("request-id", newRequestID(), "the run's ID: each Item's key is <run id>/<item id>")
	pos, err := parse(fs, args)
	if err != nil {
		return err
	}
	if len(pos) != 1 || !strings.Contains(pos[0], "@") {
		return usagef("want TYPE@VERSION, the latest version of the Type (vacation_request@6)")
	}
	target, err := c.typeRef(pos[0])
	if err != nil {
		return usagef("want TYPE@VERSION, the latest version of the Type (vacation_request@6), not %q", pos[0])
	}
	if *limit < 1 {
		return usagef("--limit wants a number of Items, 1 or more")
	}
	// Go has no set type: a map to struct{} is the idiom.
	only := map[int]struct{}{}
	if *from != "" {
		for _, v := range strings.Split(*from, ",") {
			n, err := strconv.Atoi(strings.TrimSpace(v))
			if err != nil || n < 1 {
				return usagef("--from wants version numbers, comma-separated (1,3), not %q", *from)
			}
			only[n] = struct{}{}
		}
	}
	to := versionNumber(target)
	items, err := c.openItems(ctx, target[:strings.LastIndex(target, "/versions/")])
	if err != nil {
		return err
	}
	var todo []*kernelv1.Item
	for _, it := range items {
		v := versionNumber(it.Type)
		if _, wanted := only[v]; v >= to || len(only) > 0 && !wanted {
			continue
		}
		todo = append(todo, it)
	}
	rep := bulkReport{RunID: *runID, Type: target, DryRun: *dryRun, Items: []bulkItem{}}
	if len(todo) > *limit {
		todo, rep.More = todo[:*limit], true
	}
	for _, it := range todo {
		line := bulkItem{Item: it.Name, From: it.Type}
		req := &kernelv1.MigrateItemRequest{Name: it.Name, Type: target, ValidateOnly: *dryRun}
		if !*dryRun {
			req.RequestId = *runID + "/" + it.Name[strings.LastIndex(it.Name, "/")+1:]
		}
		res, err := c.c.MigrateItem(ctx, connect.NewRequest(req))
		switch {
		case err != nil:
			// Errors are values in Go: a refusal is an error to look into,
			// not an exception that ends the run.
			reason, meta := errorInfo(err)
			var ce *connect.Error
			if reason == "NOT_MIGRATABLE" {
				line.Outcome, line.Checks = "REFUSED", strings.Split(meta["checks"], ",")
			} else if errors.As(err, &ce) {
				line.Outcome, line.Error = "ERROR", strings.ToUpper(ce.Code().String())+" "+reason
			} else {
				line.Outcome, line.Error = "ERROR", err.Error()
			}
		case *dryRun && len(res.Msg.Problems) > 0:
			line.Outcome = "REFUSED"
			for _, p := range res.Msg.Problems {
				line.Checks = append(line.Checks, p.Check)
			}
		case *dryRun:
			line.Outcome = "WOULD_MIGRATE"
		default:
			line.Outcome = "MIGRATED"
			line.ItemSeq = strconv.FormatInt(res.Msg.ItemSeq, 10)
			line.CommitSeq = strconv.FormatInt(res.Msg.CommitSeq, 10)
		}
		// A dry run warns when whom the Item waits on would change, refused
		// or not, so the owner sees it before the real run.
		if *dryRun && err == nil {
			if line.Warnings = waitWarnings(res.Msg.WaitsOnBefore, res.Msg.WaitsOnAfter); len(line.Warnings) > 0 {
				rep.QueueChanges++
			}
		}
		switch line.Outcome {
		case "MIGRATED":
			rep.Migrated++
		case "WOULD_MIGRATE":
			rep.WouldMigrate++
		case "REFUSED":
			rep.Refused++
		default:
			rep.Errors++
		}
		rep.Items = append(rep.Items, line)
	}
	if err := c.printJSON(rep); err != nil {
		return err
	}
	if rep.QueueChanges > 0 {
		fmt.Fprintf(c.stderr, "warning: %d of %d Items would change who they wait on\n", rep.QueueChanges, len(rep.Items))
	}
	if n := rep.Refused + rep.Errors; n > 0 {
		return fmt.Errorf("NOT_MIGRATED: %d of %d Items were not migrated (refused %d, errors %d)", n, len(rep.Items), rep.Refused, rep.Errors)
	}
	return nil
}

// errorInfo is an API error's reason and metadata (google.rpc.ErrorInfo),
// if it has one.
func errorInfo(err error) (string, map[string]string) {
	var ce *connect.Error
	if !errors.As(err, &ce) {
		return "", nil
	}
	for _, d := range ce.Details() {
		if v, derr := d.Value(); derr == nil {
			if info, ok := v.(*errdetails.ErrorInfo); ok {
				return info.Reason, info.Metadata
			}
		}
	}
	return "UNKNOWN", nil
}

// statusVersion is one version in type status's answer.
type statusVersion struct {
	Name      string `json:"name"`
	Version   int    `json:"version"`
	Latest    bool   `json:"latest"`
	Creatable bool   `json:"creatable"`
	OpenItems int    `json:"open_items"`
}

// typeStatus prints every version of a Type: which is the latest, which
// are creatable now, and how many open Items the caller sees on each. The
// counts are of what the caller sees, never more.
func (c *cli) typeStatus(ctx context.Context, args []string) error {
	pos, err := parse(flag.NewFlagSet("type status", flag.ContinueOnError), args)
	if err != nil {
		return err
	}
	if len(pos) != 1 || strings.ContainsAny(pos[0], "@/") || pos[0] == "" {
		return usagef("want one TYPE, a Type ID without a version (vacation_request)")
	}
	id := pos[0]
	types, err := c.c.ListTypes(ctx, connect.NewRequest(&kernelv1.ListTypesRequest{Parent: "namespaces/" + c.ns}))
	if err != nil {
		return err
	}
	var versions []statusVersion
	at := map[int]int{} // version -> index in versions
	for _, t := range types.Msg.Types {
		if t.TypeId == id {
			at[int(t.Version)] = len(versions)
			versions = append(versions, statusVersion{Name: t.Name, Version: int(t.Version), Creatable: t.Creatable})
		}
	}
	if len(versions) == 0 {
		return fmt.Errorf("NOT_FOUND: no Type %q is registered", id)
	}
	versions[len(versions)-1].Latest = true // ListTypes orders by version
	typeName := fmt.Sprintf("namespaces/%s/types/%s", c.ns, id)
	items, err := c.openItems(ctx, typeName)
	if err != nil {
		return err
	}
	for _, it := range items {
		if i, ok := at[versionNumber(it.Type)]; ok {
			versions[i].OpenItems++
		}
	}
	return c.printJSON(struct {
		Type     string          `json:"type"`
		Versions []statusVersion `json:"versions"`
	}{typeName, versions})
}

// printJSON writes a value as indented JSON (for pli's own answers, which
// are not API messages).
func (c *cli) printJSON(v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(c.stdout, "%s\n", b)
	return err
}
