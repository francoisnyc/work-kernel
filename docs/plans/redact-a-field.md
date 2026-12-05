# Plan: redact a field, keep the events

A brief for the orchestrator. Proposed 2026-12-05. The owner needs it for a
similar system at work: someone puts what should never have been written
into a field (a password, a health detail, the wrong customer's data), and
the value must go, from the Item and from its history, while the record of
what happened stays.

This plan covers **one field on one Item**. Erasing everything about one
person across many Items (a GDPR request) is a different need, with
per-subject keys (crypto-shredding), noted at the end and not built here.

## What the design already gives

`docs/design.md`, "Events and personal data": `item_events.payload` holds the
operation's shape (type, state, field IDs, links), never field values; the
values of each event sit in `item_event_values`, keyed by
`(item_id, item_seq)`; "to erase personal data, delete or redact rows in
`item_event_values`; the event log itself stays append-only and intact".
What is missing is the operation, its rules, and the other copies.

## The rules

1. **A redaction is a write.** A new item service operation,
   `RedactField(item, field, reason)`, judged and committed like any other:
   one transaction (Item row, event, outbox row), an idempotency key, an
   `etag` if-match, and it returns `commit_seq`. It raises `item_seq`, so
   `ListChanges`, pollers and caches see it.
2. **It leaves a trace of who performed it, which cannot be redacted.**
   The redaction appends its own event, `op = redact`, with the actor, the
   principal it acted for, the field ID, a reason code from a fixed list
   (`secret`, `personal_data`, `wrong_subject`, `legal_request`, `other`),
   the range of `item_seq` whose values it blanked, and, when an approval
   was required, the approval Item's ID. No value, and no free-text note in
   the event (a note could repeat what is being removed); an optional note
   goes in the redaction event's own value row, as any value does. A
   redaction event can never itself be redacted, and the redaction's note
   field is the only part of it that can.
3. **It blanks, it does not delete.** On the Item row and in every
   `item_event_values` row for that field up to the redaction, the value is
   replaced by a marker, `{"redacted": true, "by_seq": <seq>}`. History then
   reads "changed on 3 May by Alice; value redacted on 4 Dec by Bob
   (personal data)". Who changed what and when stays; only the content
   goes.
4. **The Type decides who may redact what.** A field is redactable only if
   its Type says so (`redactable_by: [role:privacy]`). People only: no agent
   and no service redacts, and nothing is redactable by default. A Type can
   require an approval first (an `approval@1` Item, "ask a person"); a
   redaction cannot be undone, so a second person is the expected setting
   for anything but a secret that must go at once.
5. **A blank never decides.** A guard, a rollup or a reaction that reads a
   redacted value is an error, never "empty" or "false" (fail closed). A
   `required` field already satisfied stays satisfied for moves made; the
   next move that requires it asks for a new value. `pli check` warns when
   a guard reads a redactable field.
6. **Every copy the kernel holds is blanked in the same transaction, or
   named as out of reach.**
   - **The idempotency table** stores results: a retried request must not
     return the old value. Results that carry field values are blanked
     with the same marker (or, simpler, results stop carrying values and
     the caller reads the Item).
   - **Mirrored fields:** the source owns them, so the next `MirrorItem`
     would write the value back. A redacted owned field stays blank until
     the source sends a different value; the same value again is refused
     (`REDACTED`), so the source has to fix its side.
   - **Records of what an agent was given** (planned context packs) blank
     the same way.
7. **Outside the transaction, each with its own answer.**
   - **Temporal history** keeps activity inputs and results until its
     retention runs out. Rule: workflows and activities carry Item IDs and
     field IDs, never field values; a hook that needs a value reads it
     from the item service. A test asserts no field value appears in a
     workflow's history.
   - **The reporting copy** (fed by change data capture, "held to the same
     erasure rule") applies the redaction event as it arrives.
   - **Copies already sent** (webhooks, mail, Slack cards) cannot be
     recalled. The redaction event lists the deliveries of that field's
     values it could not reach, so a person can follow up.
   - **Backups** keep the value until they expire. The docs say so plainly.

## Steps

1. **The operation and the trace:** `RedactField` on the Item row and
   `item_event_values`, the `redact` event, `redactable_by`, history
   showing the marker and who redacted. Tests: a redaction by someone the
   Type does not name is refused; an agent is refused; a redaction of the
   redaction event is refused; history keeps every event and shows no
   value; a guard reading the field errors.
2. **The other copies in the kernel:** idempotency results, mirrored
   fields (`REDACTED`), the approval option.
3. **Values out of Temporal:** the rule in rule 7, with its test across
   the workflow end-to-end tests.
4. **Later:** per-subject keys for erasure across Items, which also reach
   Temporal and backups by deleting the key; the event shape does not
   change (`docs/design.md` already plans it).

## Open questions for the owner

- Should a redacted Item show the field as redacted to everyone who can
  read the Item, or only to those who could have seen the value?
  (Proposed: everyone who can read the Item sees that a redaction
  happened; that is the trace.)
- Is a reason code list enough at work, or does a legal request need a
  reference number (an opaque ID, kept in the event)?
