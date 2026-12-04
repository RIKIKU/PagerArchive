-- +goose Up
-- R77f (owner, 2026-12-05): RadioArchive is generally available, so
-- everyone signed in sees the app switcher, and nothing chooses who does
-- any more. What only that choice read goes:
--
-- switcher_marks_to_move (migration 41): the marks still waiting to move
-- into the Authentik group, which is no longer read or written.
-- The settings row 'switcher_everyone' ("Show the switcher to everyone").
--
-- R91a: dropping a table of a few rows and deleting one row are instant.
DROP TABLE IF EXISTS switcher_marks_to_move;
DELETE FROM settings WHERE key = 'switcher_everyone';

-- +goose Down
-- The table comes back empty, and "everyone" off (no row): the group's
-- members, kept in Authentik, are who see the switcher again.
CREATE TABLE IF NOT EXISTS switcher_marks_to_move (
    user_id bigint PRIMARY KEY REFERENCES users (id) ON DELETE CASCADE
);
