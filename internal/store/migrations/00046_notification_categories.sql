-- +goose Up
-- R93j (owner, 2026-12-22; ADR 0069, addition of 2026-12-22): each entry on
-- a person's notification list has its own filter by event category (R5).
-- What's kept is the categories unticked, so an entry with none unticked
-- sends everything, as every entry did before, and a category the network
-- profile adds later is ticked for every entry without anything written.
--
-- R91a: a new column with a constant default is a change to the catalog
-- only (PostgreSQL 11 and later): no row is rewritten, whatever the table's
-- size, and the lock it takes is held for an instant.
ALTER TABLE notification_entries ADD COLUMN categories_off text[] NOT NULL DEFAULT '{}';

-- +goose Down
ALTER TABLE notification_entries DROP COLUMN IF EXISTS categories_off;
