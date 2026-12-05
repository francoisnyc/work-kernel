-- +goose Up
-- Incidents (docs/design.md, "Incidents for action hooks, as built"): an
-- action hook that gave up for one cause, opened by its hook_failed, for
-- someone to retry or (ops) skip. One row per hook and cause. Opaque IDs
-- and codes only: no field value, no personal data.

create table item_incidents (
    id          uuid primary key,
    item_id     uuid not null references items,
    hook        text not null,   -- the action hook's ID in the Item's Type version
    cause_seq   bigint not null, -- the event the action is bound to
    status      text not null default 'open'
                check (status in ('open', 'retrying', 'resolved', 'skipped')),
    reason      text not null,   -- why it last gave up: budget_exhausted, action_failed
    opened_seq  bigint not null, -- the hook_failed that opened it
    retry_seq   bigint,          -- the incident_retried of the retry running, or of the last one
    closed_seq  bigint,          -- the event that closed it (the write-back, or hook_skipped)
    created_at  timestamptz not null default now(),
    closed_at   timestamptz,
    foreign key (item_id, opened_seq) references item_events,
    unique (item_id, hook, cause_seq)
);

-- The incidents not yet closed: what Get shows, and what refuses a migrate.
create index item_incidents_open on item_incidents (item_id) where status in ('open', 'retrying');

-- +goose Down
drop table item_incidents;
