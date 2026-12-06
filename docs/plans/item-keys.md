# Plan: Item keys (PAY-123)

A brief for the orchestrator. Proposed 2026-12-05. It changes
`docs/design.md` (a new part of an Item, a counter, a lookup rule), so it
is built only after the owner's OK on the design note it produces.

## Why

People and agents quote Items in chat, commits, emails and meetings. Today
an Item is a UUIDv7, and the apps show a stand-in: the Jira app shows the
space's key and the last 8 characters of the ID (`docs/design.md`, "Issue
keys are a stand-in"), which nobody can type or search for (`docs/design.md`,
"PoC apps as built: what the API lacked", item 7). The journal noted the
missing piece (Jira part 1): the kernel has no counter per container, and
an app keeping one itself serializes creates through an etag loop. Theme 5
lists issue keys among the basics for real use.

## Decisions

1. **The format: 2 to 16 characters, a capital letter first, then capitals
   and digits** (`^[A-Z][A-Z0-9]{1,15}$`). Input in lower case is taken as
   upper case. A digit first is refused: `2024-15` reads as a date or a
   number. Jira's rules agree (a letter first, upper-case Roman letters,
   digits); Jira also allows `_`, which this leaves out, and caps the length
   at 10 by default.
2. **A key is a name, never the identity.** The UUID stays the identity
   everywhere: events, links, causation IDs, workflows, the mirror,
   idempotency. A key is for showing and finding. Events never carry a key
   (a key is chosen by people and may spell a name).
3. **A container's Type says it is keyed** (`keyed: true`), and each keyed
   container is given its key when it is created (`key: PAY`), unique in
   the namespace. An Item anywhere below a keyed container takes its number
   from the **nearest** keyed container above it: a story in an epic in PAY
   is `PAY-…`. A keyed container's own key is its key; it has no number
   unless it sits below another keyed container. Items outside any keyed
   container have no key.
4. **Numbers come from one counter per keyed container,** raised in the
   create transaction, so a number is never given twice. Numbers are not
   reused; a gap (an Item archived, a rolled-back create) stays a gap.
5. **A move gives a new key, and the old one still finds the Item** (the
   owner's choice, 2026-12-05, as Jira does). An Item moved below another
   keyed container gets that container's next number in the move's
   transaction; its former keys go to a table of former keys and resolve to
   it for good. An Item moved out of every keyed container keeps its former
   keys and has no current one.
6. **A key resolves under the same rules as a UUID.** `GetItem` and every
   operation that names an Item accept `PAY-123` or a former key as well as
   the UUID; `pli item get PAY-123`. A key the caller cannot see (or that
   does not exist) is `NOT_FOUND`, never "exists but hidden". An agent
   resolving a key from untrusted text gets no more than it could read by
   UUID.

## Open questions for the owner

**Answered 2026-12-06** (the owner's "Ok" to Phase A's recommendations;
the decisions are in `docs/design.md`, "Item keys"): renaming is
allowed, by whoever may update the container, and rewrites no number;
a moved subtree is renumbered in the move's transaction up to 1,000
Items, else `RENUMBER_LIMIT`; the size leak is accepted. Phase A's own
questions, answered the same day: a keyed container takes no number;
customers and services see keys; `KEY_TAKEN` is a named exception to
"hidden and missing look the same"; keys live in tables of their own,
not on the Item row; resource names take keys in upper case only; until
step 3, a move that changes a nearest keyed container is refused;
migrate never gives a key (a first key comes with the rename call);
keys must not name people; a create locks its container chain FOR KEY
SHARE up to the nearest keyed container. The questions as first asked:

- **Renaming a container's key** (PAY becomes PAYM). Proposed: allowed, by
  whoever may update the container; every key of every Item below changes
  in the same transaction, and every old key stays a former key. A key once
  used is never given to another container.
- **Moving a subtree.** Moving an unkeyed epic from PAY to OPS changes the
  nearest keyed container of everything below it, so every descendant gets a
  new number. Proposed: renumber the whole subtree in the move's
  transaction, in containment order, and refuse a move above a limit
  (1,000 Items, say) with a clear error, until a background renumbering
  exists.
- **Size leaks.** `PAY-5000` tells anyone who sees it that PAY has held
  about 5,000 Items. Jira accepts this. Proposed: accept it; a Type whose
  size is sensitive simply isn't keyed.

## Steps

1. **The design note** in `docs/design.md`, from the decisions above,
   with its refusals: a malformed key (`INVALID_ARGUMENT`), a key taken or
   formerly used (`ALREADY_EXISTS`), a key for a Type that is not keyed.
2. **Keys on create, and lookup by key.** The counter, the Item's key in
   tables of its own (not on its row: see `docs/design.md`, "Item keys"),
   `GetItem` by key, the CLI, the web apps showing it, the Jira
   app's stand-in removed. Tests: a digit first is refused; two creates at
   once get different numbers; a key the caller cannot see is `NOT_FOUND`;
   no event payload holds a key.
3. **Moves:** a new number on a move, former keys, a moved subtree
   renumbered within the limit.
4. **Search by key** (an exact match, and a prefix `PAY-` within the
   container), then a rename if the owner agrees.

Scaling: creates in one keyed container queue on its counter row. That is
one row update per create, far below the bench's write rate, and is added
to the roadmap's known limits.
