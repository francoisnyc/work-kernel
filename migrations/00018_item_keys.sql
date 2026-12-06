-- +goose Up
-- Item keys (docs/design.md, "Item keys"): a keyed container's key (PAY),
-- and the numbers of the Items below it (PAY-123). Keys are names, never
-- the identity, and never in an event; each row records the event that
-- gave it (given_seq). Rows are never deleted: a key or a number, once
-- given, is never given again and resolves for good.

-- One counter per keyed container.
create table keyed_containers (
    container_id uuid primary key references items,
    namespace_id text not null,
    last_number  bigint not null default 0
);
-- A create asks first whether its namespace has any keyed container.
create index keyed_containers_namespace on keyed_containers (namespace_id);

-- Every key a container has had; one current.
create table container_keys (
    namespace_id text not null,
    key          text not null check (key ~ '^[A-Z][A-Z0-9]{1,15}$'),
    container_id uuid not null references keyed_containers,
    current      boolean not null,
    given_seq    bigint not null,
    primary key (namespace_id, key)
);
create unique index container_keys_current on container_keys (container_id) where current;

-- Every number an Item has had; one current.
create table item_numbers (
    container_id uuid not null references keyed_containers,
    number       bigint not null check (number > 0),
    item_id      uuid not null references items,
    current      boolean not null,
    given_seq    bigint not null,
    primary key (container_id, number)
);
create unique index item_numbers_current on item_numbers (item_id) where current;

-- +goose Down
drop table item_numbers;
drop table container_keys;
drop table keyed_containers;
