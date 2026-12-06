package typedef

// Item keys (docs/design.md, "Item keys"): a Type version may say
// `keyed: true`. An Item of it is a keyed container, given its key (PAY)
// when it is created; the Items below it are numbered from it (PAY-123).

// checkKeyed refuses keyed where nothing could give the key, or nothing
// would ever be numbered (stage b): on a mirrored Type (MirrorItem gives
// no key) and with readers (nothing is created inside such an Item).
// What creates a keyed Type (a create reaction, an own or shared entry) is
// checked with the Types together, in CheckStart.
func (t *Type) checkKeyed(r reporter) {
	if !t.Keyed {
		return
	}
	if t.Mirrored() {
		r.fail(CodeConflict, "keyed", "Remove keyed: MirrorItem gives no key",
			"keyed is declared on a mirrored Type")
	}
	if len(t.Readers) > 0 {
		r.fail(CodeConflict, "keyed", "Remove keyed, or readers: nothing is created inside an Item whose Type declares readers",
			"keyed is declared with readers")
	}
}

// versionOf is the version v of a Type among its loaded versions, or nil.
func versionOf(versions []*Type, v int) *Type {
	for _, t := range versions {
		if t.Version == v {
			return t
		}
	}
	return nil
}
