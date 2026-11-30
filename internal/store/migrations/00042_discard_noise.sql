-- +goose NO TRANSACTION
-- +goose Up
-- R35i (owner, 2026-11-25; ADR 0056): pages marked probably noise (R35h)
-- may be discarded, while an admin has turned it on (off by default: the
-- settings below are absent until then). A discarded page is moved out of
-- messages, so it leaves every view at once, into a quarantine admins see
-- for 7 days and can restore from, exactly as it was. Every statement here
-- changes only the catalogue or builds an index without blocking (R91a).

-- The quarantine: one row per discarded page. page, receptions, localities
-- and areas are its rows as they were (to_jsonb), for restore_discarded_page
-- to put back; the columns beside them are what the admin's list shows
-- and sorts by. Nothing references it, so removal is a plain delete.
CREATE TABLE IF NOT EXISTS discarded_pages (
    message_id   bigint PRIMARY KEY,
    client_id    text NOT NULL,          -- the one receiver that heard it
    capcode      text NOT NULL,
    text         text NOT NULL,          -- redacted, as the page's was (P1); R45a keeps it so
    sent_at      timestamptz NOT NULL,
    listening    text[] NOT NULL,        -- the other receivers listening then (R35i 2)
    discarded_at timestamptz NOT NULL,
    remove_after timestamptz NOT NULL,   -- discarded_at + 7 days
    page         jsonb NOT NULL,
    receptions   jsonb NOT NULL,
    localities   jsonb NOT NULL,
    areas        jsonb NOT NULL
);
CREATE INDEX IF NOT EXISTS discarded_pages_remove_idx ON discarded_pages (remove_after);
CREATE INDEX IF NOT EXISTS discarded_pages_discarded_idx ON discarded_pages (discarded_at DESC, message_id DESC);

-- Pages an admin restored (R35i 4): never discarded again. Goes with the page.
CREATE TABLE IF NOT EXISTS noise_kept (
    message_id bigint PRIMARY KEY REFERENCES messages (id) ON DELETE CASCADE,
    kept_at    timestamptz NOT NULL,
    kept_by    bigint
);

-- Inserts the rows in rows (a jsonb array of to_jsonb rows) into tbl,
-- every stored column the array has, including identity columns' values.
-- Generated columns are left to be generated, and a column added since a
-- row was saved takes its default.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION insert_jsonb_rows(tbl regclass, rows jsonb) RETURNS void
    LANGUAGE plpgsql AS $$
DECLARE
    cols text;
BEGIN
    IF rows IS NULL OR jsonb_array_length(rows) = 0 THEN
        RETURN;
    END IF;
    SELECT string_agg(quote_ident(a.attname), ', ' ORDER BY a.attnum) INTO cols
    FROM pg_attribute a
    WHERE a.attrelid = tbl AND a.attnum > 0 AND NOT a.attisdropped AND a.attgenerated = ''
      AND EXISTS (SELECT 1 FROM jsonb_array_elements(rows) e WHERE e ? a.attname);
    EXECUTE format('INSERT INTO %s (%s) OVERRIDING SYSTEM VALUE SELECT %s FROM jsonb_populate_recordset(NULL::%s, $1)',
                   tbl, cols, cols, tbl) USING rows;
END $$;
-- +goose StatementEnd

-- R35i: puts a discarded page back exactly as it was, and out of the
-- quarantine. False when it isn't there.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION restore_discarded_page(p_id bigint) RETURNS boolean
    LANGUAGE plpgsql AS $$
DECLARE
    d discarded_pages;
BEGIN
    DELETE FROM discarded_pages WHERE message_id = p_id RETURNING * INTO d;
    IF NOT FOUND THEN
        RETURN false;
    END IF;
    PERFORM insert_jsonb_rows('messages', jsonb_build_array(d.page));
    PERFORM insert_jsonb_rows('receptions', d.receptions);
    PERFORM insert_jsonb_rows('message_localities', d.localities);
    PERFORM insert_jsonb_rows('message_areas', d.areas);
    RETURN true;
END $$;
-- +goose StatementEnd

-- The marked pages by sent time, for the worker's walk (R35i): few, so it
-- never reads the archive's other pages.
DROP INDEX CONCURRENTLY IF EXISTS messages_noise_sent_idx;
CREATE INDEX CONCURRENTLY messages_noise_sent_idx ON messages (sent_at, id) WHERE probably_noise;

-- +goose Down
DROP INDEX IF EXISTS messages_noise_sent_idx;
DROP FUNCTION IF EXISTS restore_discarded_page(bigint);
DROP FUNCTION IF EXISTS insert_jsonb_rows(regclass, jsonb);
DROP TABLE IF EXISTS noise_kept;
DROP TABLE IF EXISTS discarded_pages;
