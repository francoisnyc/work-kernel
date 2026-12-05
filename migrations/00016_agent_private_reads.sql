-- +goose Up
-- The agent write rule knows a Type's readers (docs/design.md, Policy, "The
-- agent write rule"): every Item an agent read whose Type version declares
-- readers, and that held a write by another actor or session. A later write
-- by the session that lands at any other Item needs approval.
--
-- No foreign key on item_id, as for agent_session_reads.scope_id. The
-- session's reads go with the session (on delete cascade).
create table agent_session_private_reads (
    session text references agent_sessions on delete cascade,
    item_id uuid,
    primary key (session, item_id)
);

-- +goose Down
drop table agent_session_private_reads;
