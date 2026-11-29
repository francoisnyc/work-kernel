-- +goose Up
-- Items mirrored from a workflow, Phase B (docs/plans/mirror-from-a-workflow.md).
--
-- 1. A mirrored Item carries the source's own ID and the last source_seq
--    applied. The Item is bound to the user its first write acted for,
--    which the row already holds (created_by is the writer,
--    created_on_behalf_of the user). The mirror key names one Item per
--    Type, writer, user and external ID: two first writes for one ID
--    create one Item. NULLS NOT DISTINCT, so a service writer (no user)
--    keeps one Item per ID too. The external ID is never in an event's
--    payload: it may be personal data, and lives on the row only.
alter table items add column mirror_external_id text,
                  add column mirror_source_seq bigint;
create unique index items_mirror on items
    (namespace_id, type_id, created_by, created_on_behalf_of, mirror_external_id)
    nulls not distinct where mirror_external_id is not null;

-- 2. What started an agent session: the agent's own token ('agent'), or
--    the user's own credential through the token exchange ('user'), whose
--    bearer token is stored only as its SHA-256.
alter table agent_sessions add column started_by text not null default 'agent',
                           add column token_hash bytea unique;

-- 3. ListChanges reads the events of a window of transaction IDs.
create index item_events_xid on item_events (xid);

-- +goose Down
drop index item_events_xid;
alter table agent_sessions drop column token_hash, drop column started_by;
drop index items_mirror;
alter table items drop column mirror_source_seq, drop column mirror_external_id;
