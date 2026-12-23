-- +goose Up
-- R96 (owner, 2026-12-22; ADR 0072): a template whose pages the operator
-- must not keep. An admin turns "Don't store pages" on for a template; from
-- then on a page to a capcode any of its aliases covers (range aliases
-- included) is dropped at ingest, as one to an ignored capcode is (R16), and
-- the pages already stored for those capcodes are deleted in the background,
-- by a long job (R91) whose run is kept here.
--
-- R91a: a new column with a constant default is a change to the catalog
-- only (PostgreSQL 11 and later): no row is rewritten, and the lock it takes
-- is held for an instant. The run table is new and empty. Nothing here reads
-- or writes messages.
ALTER TABLE templates ADD COLUMN dont_store boolean NOT NULL DEFAULT false;

-- The deletion's run: one at most, kept after it finishes so its numbers can
-- still be shown. It walks the stored pages by ID and deletes each one whose
-- capcode an alias on a "Don't store pages" template covers at that moment,
-- a batch at a time, writing its place in the same transaction as each
-- batch. Counts only (P1-P3): never a page, its text or a capcode.
CREATE TABLE dont_store_runs (
    id          bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    state       text NOT NULL CHECK (state IN ('running', 'paused', 'stopped', 'finished')),
    total       bigint NOT NULL,           -- pages to delete, counted when it (last) started
    done        bigint NOT NULL DEFAULT 0, -- pages deleted
    after_id    bigint NOT NULL DEFAULT 0, -- the last page it has walked past
    -- Raised each time it starts again from the beginning, so a batch
    -- finishing as it does doesn't write its place over the new start.
    epoch       integer NOT NULL DEFAULT 0,
    started_by  bigint REFERENCES users (id) ON DELETE SET NULL, -- the admin who confirmed it
    started_at  timestamptz NOT NULL DEFAULT now(),
    changed_at  timestamptz NOT NULL DEFAULT now(), -- its last change of state
    finished_at timestamptz
);
CREATE UNIQUE INDEX dont_store_runs_one ON dont_store_runs ((true));

-- +goose Down
DROP TABLE IF EXISTS dont_store_runs;
ALTER TABLE templates DROP COLUMN IF EXISTS dont_store;
