package itemservice

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/francoisnyc/work-kernel/internal/item"
	"github.com/francoisnyc/work-kernel/internal/policy"
	"github.com/francoisnyc/work-kernel/internal/typedef"
)

// Filter narrows Search and List. Every part that is set must hold; within a
// list, any entry may match. The zero Filter matches everything.
type Filter struct {
	TypeIDs []string // Items of any version of these Types
	States  []string
	// Categories are read in each Item's own Type version, so a category
	// becomes a set of (type, version, state).
	Categories []string
	// Fields are conditions on field values. A field must have one type
	// across the Types in TypeIDs, or across every registered Type that
	// declares it when TypeIDs is empty (a string and a principal count as
	// one for Eq); else ErrInvalid.
	Fields []FieldFilter
	// Links keeps Items linked to or from given Items (see LinkFilter).
	Links []LinkFilter
	// WaitingOn keeps the open Items that wait on someone ("waiting on
	// me", track 1 item 5; waiting.go): "me", the caller, or
	// "role:<name>", a role's queue. Anything else, or a customer asking,
	// is an *InvalidError at filter.waiting_on.
	// omitempty keeps the page tokens of requests without it as they were.
	WaitingOn string `json:",omitempty"`
	// In keeps the Items below this container, at any depth (track 1 item
	// 5, step 4). Search and Count only; List has its own container.
	In *uuid.UUID `json:",omitempty"`
	// Claimed, with WaitingOn "role:<name>" only, keeps that role's
	// claimed rows instead of its queue: the open Items in a state with a
	// claim whose waiting moves name the role, whoever holds the claim
	// (Inbox PR 2a). Anything else is an *InvalidError at filter.claimed.
	Claimed bool `json:",omitempty"`
	// ExternalID keeps the mirrored Items with this external_id (Phase B),
	// equality only. omitempty: as for WaitingOn.
	ExternalID string `json:",omitempty"`
	// Incident keeps the Items with an incident not yet closed (open or
	// retrying), of its Hook when it names one (the ops list of open
	// incidents). Search and Count only; a customer asking is an
	// *InvalidError at filter.incident. Search then fills Item.Incidents.
	Incident *IncidentFilter `json:",omitempty"`
}

// IncidentFilter narrows Filter.Incident: Hook, an action hook's ID; empty
// means any hook.
type IncidentFilter struct {
	Hook string `json:",omitempty"`
}

// FieldFilter is a condition on one field: Eq, or a range of one or two
// bounds. nil means "no such bound". Values are as Item.Fields holds them
// (an int field takes any whole number, a date field an ISO 8601 date, a
// datetime field an RFC 3339 instant with an offset).
// Ranges are for int, date, datetime and string fields; strings compare byte by
// byte, never by the database's locale.
type FieldFilter struct {
	Field                string
	Eq, Gt, Gte, Lt, Lte any
	// Empty: the field has no value (a multi-value field: no member).
	// Alone, never with Eq or a bound.
	Empty bool
	// NotEmpty: the field has a value (a multi-value field: a member).
	// Alone, never with Empty, Eq or a bound.
	NotEmpty bool
}

// empty reports whether the filter says nothing.
func (f Filter) empty() bool {
	return len(f.TypeIDs) == 0 && len(f.States) == 0 && len(f.Categories) == 0 && len(f.Fields) == 0 &&
		len(f.Links) == 0 && f.WaitingOn == "" && f.In == nil && !f.Claimed && f.ExternalID == "" &&
		f.Incident == nil
}

// sqlFilter is a Filter checked against the registered Types and turned into
// SQL conditions on the Items alias m, with their named arguments.
type sqlFilter struct {
	conds []string
	args  pgx.NamedArgs
}

// resolveFilter checks f against the registered Types and builds its SQL,
// for the principal p ("me" on a principal field; the Items a link
// condition names must be visible to p). A malformed filter is an
// *InvalidError naming where: filter.types, filter.categories,
// filter.fields[i] or filter.links[i].
func (k *Service) resolveFilter(ctx context.Context, p item.Principal, f Filter) (sqlFilter, error) {
	out := sqlFilter{args: pgx.NamedArgs{}}
	all, err := k.typesFor(ctx, p)
	if err != nil {
		return out, err
	}
	versions := func(id string) []*typedef.Type {
		var vs []*typedef.Type
		for _, t := range all {
			if t.ID == id {
				vs = append(vs, t)
			}
		}
		return vs
	}

	if f.In != nil {
		// Read like List reads its container: visible, in the session's
		// scopes, in the namespace; else ErrNotFound.
		if _, err := k.Get(ctx, p, *f.In); err != nil {
			return out, err
		}
		out.args["f_in"] = *f.In
		out.conds = append(out.conds, `m.id in (
			with recursive below (id) as (
			    select id from items where container_id = @f_in
			    union all
			    select i.id from items i join below b on i.container_id = b.id
			) select id from below)`)
	}
	for _, id := range f.TypeIDs {
		if len(versions(id)) == 0 {
			return out, &InvalidError{Path: "filter.types", Reason: "unknown Type"}
		}
	}
	// One value is "=", not "= any(...)": Postgres 17 then walks
	// items_namespace_type_state in (created_at, id) order and stops at the
	// page, instead of sorting every match (Step 0, part 2, EXPLAIN).
	out.conds = append(out.conds, oneOrAny("m.type_id", "f_types", f.TypeIDs, out.args)...)
	out.conds = append(out.conds, oneOrAny("m.state", "f_states", f.States, out.args)...)

	// A category is a set of (type, version, state), read in every version
	// of every Type: the same state may be active in v1 and waiting in v2.
	if len(f.Categories) > 0 {
		var ids, states []string
		var vs []int32
		for _, c := range f.Categories {
			if !typedef.ValidCategory(c) {
				return out, &InvalidError{Path: "filter.categories", Reason: "unknown category"}
			}
		}
		for _, t := range all {
			for _, s := range t.States {
				if slices.Contains(f.Categories, s.Category) {
					ids, vs, states = append(ids, t.ID), append(vs, int32(t.Version)), append(states, s.ID)
				}
			}
		}
		out.conds = append(out.conds, `(m.type_id, m.type_version, m.state) in
		    (select * from unnest(@f_cat_types::text[], @f_cat_versions::int[], @f_cat_states::text[]))`)
		out.args["f_cat_types"], out.args["f_cat_versions"], out.args["f_cat_states"] = ids, vs, states
	}

	for i, ff := range f.Fields {
		path := fmt.Sprintf("filter.fields[%d]", i)
		ft, err := fieldTypeAcross(inPlay(all, f.TypeIDs), ff.Field)
		if err != nil {
			return out, &InvalidError{Path: path, Reason: err.Error()}
		}
		conds, err := fieldConds(ft, ff, i, out.args, p)
		if err != nil {
			return out, &InvalidError{Path: path, Reason: err.Error()}
		}
		out.conds = append(out.conds, conds...)
		// A customer: only rows whose own version shows them the field.
		if policy.CustomerOf(p) != "" {
			out.conds = append(out.conds, rowListing(all, ff.Field, fmt.Sprintf("f_vis_%d", i), out.args))
		}
	}
	// A mirrored Item's external ID (Items mirrored from a workflow):
	// equality, on the row.
	if f.ExternalID != "" {
		out.args["external_id"] = f.ExternalID
		out.conds = append(out.conds, "m.mirror_external_id = @external_id")
	}
	if f.Incident != nil {
		cond, err := incidentCond(p, *f.Incident, out.args)
		if err != nil {
			return out, err
		}
		out.conds = append(out.conds, cond)
	}
	if f.Claimed && f.WaitingOn == "" {
		return out, &InvalidError{Path: "filter.claimed", Reason: "want it with waiting_on role:<name>, a role's claimed rows"}
	}
	if f.WaitingOn != "" {
		conds, err := k.waitingConds(ctx, p, all, f.WaitingOn, f.Claimed, out.args)
		if err != nil {
			return out, err
		}
		out.conds = append(out.conds, conds...)
	}
	for i, lf := range f.Links {
		cond, err := k.linkCond(ctx, p, all, lf, i, out.args)
		if err != nil {
			return out, err
		}
		out.conds = append(out.conds, cond)
	}
	return out, nil
}

// inPlay returns the Type versions a field name is looked up in: every
// version of the selected Types, or every registered version when no Type
// is selected.
func inPlay(all []*typedef.Type, typeIDs []string) []*typedef.Type {
	if len(typeIDs) == 0 {
		return all
	}
	var vs []*typedef.Type
	for _, t := range all {
		if slices.Contains(typeIDs, t.ID) {
			vs = append(vs, t)
		}
	}
	return vs
}

// declarations returns how the Type versions in play declare a field: the
// distinct types, and for an enum every option any of them has (each
// version's own options are valid values). No declaration at all is an
// error: a filter or an order on a field nobody declares is a mistake.
func declarations(versions []*typedef.Type, id string) (types []typedef.FieldType, options []string, err error) {
	for _, t := range versions {
		f, ok := t.Field(id)
		if !ok {
			continue
		}
		if !slices.Contains(types, f.Type) {
			types = append(types, f.Type)
		}
		for _, o := range f.Options {
			if !slices.Contains(options, o) {
				options = append(options, o)
			}
		}
	}
	if len(types) == 0 {
		return nil, nil, fmt.Errorf("no Type in play declares the field")
	}
	return types, options, nil
}

// fieldTypeAcross returns the field's definition for a filter: it must
// have one type in every Type version in play that declares it, and be
// declared by at least one. A string in one and a principal in another is
// one stored type: it filters as a principal (eq only).
func fieldTypeAcross(versions []*typedef.Type, id string) (typedef.Field, error) {
	types, options, err := declarations(versions, id)
	if err != nil {
		return typedef.Field{}, err
	}
	f := typedef.Field{ID: id, Type: types[0], Options: options}
	// One value in some, a set in others: two different things.
	var mixed bool
	if f.Multiple, mixed = multipleAcross(versions, id); mixed {
		return typedef.Field{}, fmt.Errorf("the field holds one value in some Types and several in others")
	}
	if len(types) > 1 {
		if !slices.ContainsFunc(types, func(t typedef.FieldType) bool { return !stringOrPrincipal(t) }) {
			f.Type = typedef.Principal
			return f, nil
		}
		return typedef.Field{}, fmt.Errorf("the field has different types across the Types that declare it")
	}
	return f, nil
}

// multipleAcross reports whether the Type versions in play that declare
// the field declare it multiple, and whether they disagree.
func multipleAcross(versions []*typedef.Type, id string) (multiple, mixed bool) {
	seen := false
	for _, t := range versions {
		f, ok := t.Field(id)
		if !ok {
			continue
		}
		if seen && f.Multiple != multiple {
			return false, true
		}
		multiple, seen = f.Multiple, true
	}
	return multiple, false
}

// fieldConds checks one field filter and returns its SQL conditions, adding
// the values to args under names numbered by the filter's position.
func fieldConds(f typedef.Field, ff FieldFilter, i int, args pgx.NamedArgs, p item.Principal) ([]string, error) {
	type bound struct {
		op string
		v  any
	}
	var bounds []bound
	for _, b := range []bound{{">", ff.Gt}, {">=", ff.Gte}, {"<", ff.Lt}, {"<=", ff.Lte}} {
		if b.v != nil {
			bounds = append(bounds, b)
		}
	}
	// The field's ID is a Type's stable ID, passed as an argument, never
	// spliced into the SQL.
	fieldArg := fmt.Sprintf("f_field_%d", i)
	// empty: the field has no value. An unset field is absent from
	// fields, and an empty set is stored as unset, so one test serves
	// single-value and multi-value fields alike.
	if ff.Empty || ff.NotEmpty {
		if ff.Eq != nil || len(bounds) > 0 || (ff.Empty && ff.NotEmpty) {
			return nil, fmt.Errorf("empty and not_empty stand alone: not together, nor with eq or a bound")
		}
		args[fieldArg] = ff.Field
		// not_empty: the field has a value. An Item whose Type does not
		// declare the field has none.
		if ff.NotEmpty {
			return []string{"jsonb_exists(m.fields, @" + fieldArg + "::text)"}, nil
		}
		return []string{"(not jsonb_exists(m.fields, @" + fieldArg + "::text))"}, nil
	}
	switch {
	case ff.Eq == nil && len(bounds) == 0:
		return nil, fmt.Errorf("a field filter needs eq, a bound, empty or not_empty")
	case f.Multiple && len(bounds) > 0:
		return nil, fmt.Errorf("a multi-value field takes eq (contains) or empty, not a range")
	case ff.Eq != nil && len(bounds) > 0:
		return nil, fmt.Errorf("eq and a bound do not go together")
	case ff.Gt != nil && ff.Gte != nil, ff.Lt != nil && ff.Lte != nil:
		return nil, fmt.Errorf("one lower bound and one upper bound at most")
	case len(bounds) > 0 && f.Type != typedef.Int && f.Type != typedef.Date && f.Type != typedef.DateTime &&
		f.Type != typedef.String:
		return nil, fmt.Errorf("ranges are for int, date, datetime and string fields")
	}
	// On a principal field "me" is the caller: the user an agent acts for,
	// else the actor itself.
	if f.Type == typedef.Principal && ff.Eq == "me" {
		ff.Eq = p.Actor
		if p.OnBehalfOf != "" {
			ff.Eq = p.OnBehalfOf
		}
	}

	args[fieldArg] = ff.Field
	value := func(v any) (any, error) {
		switch f.Type {
		case typedef.Int:
			n, ok := typedef.AsInt(v)
			if !ok {
				return nil, fmt.Errorf("want a whole number")
			}
			return n, nil
		case typedef.Bool:
			b, ok := v.(bool)
			if !ok {
				return nil, fmt.Errorf("want true or false")
			}
			return b, nil
		case typedef.Enum:
			s, ok := v.(string)
			if !ok || !slices.Contains(f.Options, s) {
				return nil, fmt.Errorf("want one of the field's options")
			}
			return s, nil
		case typedef.Principal:
			s, ok := v.(string)
			if !ok || !item.IsKind(s, item.KindUser, item.KindAgent) {
				return nil, fmt.Errorf("want user:<id>, agent:<id> or me")
			}
			return s, nil
		case typedef.Date:
			if _, ok := typedef.ParseDate(v); !ok {
				return nil, fmt.Errorf("want a date, YYYY-MM-DD")
			}
			return v, nil
		case typedef.DateTime:
			// Compared in the stored form (UTC, fixed width), in which
			// byte order is time order: the bound may come in any offset.
			stored, ok := typedef.NormalizeDateTime(v)
			if !ok {
				return nil, fmt.Errorf("want an instant, RFC 3339 with an offset (2026-12-04T17:00:00Z)")
			}
			return stored, nil
		default:
			s, ok := v.(string)
			if !ok {
				return nil, fmt.Errorf("want a string")
			}
			return s, nil
		}
	}
	// How the stored JSON value is read for comparison, and what the
	// argument is cast to. Text compares byte by byte (COLLATE "C"), never
	// by the database's locale: rank keys depend on it, and an ISO 8601
	// date then compares as a date.
	read, cast := fieldRead(f.Type, fieldArg), "::text"
	switch f.Type {
	case typedef.Int:
		cast = "::numeric"
	case typedef.Bool:
		cast = "::boolean"
	}

	// A multi-value field: eq means "contains". Written as containment of
	// {field: [value]} in the whole fields document, the one shape a GIN
	// index on items.fields can serve.
	if f.Multiple {
		v, err := value(ff.Eq)
		if err != nil {
			return nil, err
		}
		arg := fmt.Sprintf("f_value_%d_0", i)
		args[arg] = fmt.Sprint(v)
		return []string{"(m.fields @> jsonb_build_object(@" + fieldArg + "::text, jsonb_build_array(@" + arg + "::text)))"}, nil
	}
	if ff.Eq != nil {
		bounds = []bound{{"=", ff.Eq}}
	}
	var conds []string
	for j, b := range bounds {
		v, err := value(b.v)
		if err != nil {
			return nil, err
		}
		arg := fmt.Sprintf("f_value_%d_%d", i, j)
		args[arg] = v
		conds = append(conds, fmt.Sprintf("%s %s @%s%s", read, b.op, arg, cast))
	}
	return []string{"(" + strings.Join(conds, " and ") + ")"}, nil
}

// fieldRead is the SQL that reads the field named by the argument arg from
// the Items alias m, as the value its type compares by: a number for an
// int, a boolean for a bool, else text under COLLATE "C" (byte order).
func fieldRead(t typedef.FieldType, arg string) string {
	switch t {
	case typedef.Int:
		// CASE, because SQL does not promise to test a guard before a cast.
		return "(case when jsonb_typeof(m.fields -> @" + arg + ") = 'number' " +
			"then (m.fields ->> @" + arg + ")::numeric end)"
	case typedef.Bool:
		return "(case when jsonb_typeof(m.fields -> @" + arg + ") = 'boolean' " +
			"then (m.fields ->> @" + arg + ")::boolean end)"
	}
	return `((m.fields ->> @` + arg + `) collate "C")`
}

// oneOrAny is the condition that column is one of values: "=" for one
// value, "= any" for more, nothing for none.
func oneOrAny(column, arg string, values []string, args pgx.NamedArgs) []string {
	switch len(values) {
	case 0:
		return nil
	case 1:
		args[arg] = values[0]
		return []string{column + " = @" + arg}
	}
	args[arg] = values
	return []string{column + " = any(@" + arg + ")"}
}

func stringOrPrincipal(t typedef.FieldType) bool {
	return t == typedef.String || t == typedef.Principal
}

// linkCond checks one link condition and returns its SQL on the Items alias
// m. Outgoing: m is the source of a link named lf.LinkType to the Item.
// Incoming: m is the target of a link from the Item whose declared name has
// lf.LinkType as its inverse in the Item's Type. A name no registered Type
// declares in that direction is refused: Types only grow, so a refused name
// can only start working later, never stop working. The Item must be one
// the principal sees (else ErrNotFound, like a missing one); naming it in a
// filter records no read.
func (k *Service) linkCond(ctx context.Context, p item.Principal, all []*typedef.Type, lf LinkFilter, i int,
	args pgx.NamedArgs) (string, error) {
	path := fmt.Sprintf("filter.links[%d]", i)
	if lf.LinkType == "" || lf.ItemID == uuid.Nil {
		return "", &InvalidError{Path: path, Reason: "a link condition needs a link type and an Item"}
	}
	known := false
	var declared []string // incoming: the declared names whose inverse is lf.LinkType
	for _, t := range all {
		for _, l := range t.Links {
			switch {
			case lf.Direction == item.LinkOutgoing && l.Name == lf.LinkType:
				known = true
			case lf.Direction == item.LinkIncoming && l.Inverse == lf.LinkType:
				known = true
				if !slices.Contains(declared, t.ID+"\x00"+l.Name) {
					declared = append(declared, t.ID+"\x00"+l.Name)
				}
			}
		}
	}
	if lf.Direction != item.LinkOutgoing && lf.Direction != item.LinkIncoming {
		return "", &InvalidError{Path: path, Reason: "a link condition needs a direction, outgoing or incoming"}
	}
	if !known {
		return "", &InvalidError{Path: path, Reason: "no Type declares that link name in that direction"}
	}
	x, _, err := k.visibleItem(ctx, p, lf.ItemID)
	if err != nil {
		return "", err
	}
	customer := policy.CustomerOf(p) != ""
	itemArg, nameArg := fmt.Sprintf("f_link_item_%d", i), fmt.Sprintf("f_link_name_%d", i)
	args[itemArg] = lf.ItemID
	if lf.Direction == item.LinkOutgoing {
		args[nameArg] = lf.LinkType
		cond := fmt.Sprintf(`m.id in (select l.source_id from links l where l.target_id = @%s and l.link_type = @%s)`,
			itemArg, nameArg)
		// A customer: only sources whose own version lists the name.
		if customer {
			cond += " and " + rowListing(all, lf.LinkType, fmt.Sprintf("f_link_vis_%d", i), args)
		}
		return cond, nil
	}
	// Incoming, for a customer: the source is the condition's Item, whose
	// own version must list the declared name.
	if customer {
		xt, err := k.loadType(ctx, k.pool, x.TypeID, x.TypeVersion)
		if err != nil {
			return "", err
		}
		lists := slices.ContainsFunc(declared, func(d string) bool {
			t, n, _ := strings.Cut(d, "\x00")
			return t == x.TypeID && xt.CustomerSees(n)
		})
		if !lists {
			return "false", nil
		}
	}
	var types, names []string
	for _, d := range declared {
		t, n, _ := strings.Cut(d, "\x00")
		types, names = append(types, t), append(names, n)
	}
	typesArg := fmt.Sprintf("f_link_types_%d", i)
	args[typesArg], args[nameArg] = types, names
	return fmt.Sprintf(`m.id in (select l.target_id from links l where l.source_id = @%s
	    and (l.source_type_id, l.link_type) in (select * from unnest(@%s::text[], @%s::text[])))`,
		itemArg, typesArg, nameArg), nil
}
