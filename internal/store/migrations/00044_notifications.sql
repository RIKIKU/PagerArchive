-- +goose Up
-- R93 (owner, 2026-12-17; ADR 0069): notifications from the app itself, on
-- the phones and browsers people turn on.
--
-- R91a: every table is new and empty, so this is instant on any archive. No
-- row is made for anyone: everything is off until it's turned on.

-- The key pairs the server signs its notifications with (VAPID). The API
-- makes one when it first starts with INTEGRATION_SECRETS_KEY, and seals the
-- private half with it. A server started with another secrets key makes a new
-- pair and leaves this one, so putting the right key back puts devices back.
CREATE TABLE push_keys (
    id          bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    uid         text NOT NULL UNIQUE,  -- the sealed key's associated data
    public_key  bytea NOT NULL UNIQUE CHECK (octet_length(public_key) = 65),
    private_key bytea NOT NULL,        -- encrypted (ADR 0006 §4)
    created_at  timestamptz NOT NULL DEFAULT now()
);

-- A phone or browser turned on: one for each signed-in session, and it goes
-- with the session, however that ends (signing out, deactivating, deleting
-- the account, expiry), so the next person on the device gets nothing.
CREATE TABLE notification_devices (
    id            bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    uid           text NOT NULL UNIQUE,  -- the sealed subscription's associated data
    session_hash  bytea NOT NULL UNIQUE REFERENCES sessions (token_hash) ON DELETE CASCADE,
    push_key_id   bigint NOT NULL REFERENCES push_keys (id) ON DELETE CASCADE,
    -- SHA-256 of the push address, to know a device again without storing
    -- the address itself in the clear.
    endpoint_hash bytea NOT NULL UNIQUE CHECK (octet_length(endpoint_hash) = 32),
    subscription  bytea NOT NULL,        -- the push address and the browser's keys, encrypted
    -- When the session was to end as the person was last reminded of it
    -- (R93i): once for each time it's left to run down, as using the app
    -- moves its end.
    reminded_for  timestamptz,
    created_at    timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX notification_devices_key_idx ON notification_devices (push_key_id);

-- Large events on or off, for the account. No row: off.
CREATE TABLE notification_settings (
    user_id      bigint PRIMARY KEY REFERENCES users (id) ON DELETE CASCADE,
    large_events boolean NOT NULL DEFAULT false
);

-- The account's list: an alias, or one capcode that only a range alias
-- covers. A renamed alias keeps its entries; a deleted one's go (the
-- catalog, which leaves a row in notification_removals).
CREATE TABLE notification_entries (
    id         bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    user_id    bigint NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    alias_id   bigint REFERENCES aliases (id) ON DELETE CASCADE,
    capcode    text CHECK (capcode ~ '^[0-9]{7}$'),
    paused     boolean NOT NULL DEFAULT false,
    created_at timestamptz NOT NULL DEFAULT now(),
    CHECK (num_nonnulls(alias_id, capcode) = 1),
    UNIQUE (user_id, alias_id),
    UNIQUE (user_id, capcode)
);
CREATE INDEX notification_entries_alias_idx ON notification_entries (alias_id) WHERE alias_id IS NOT NULL;
CREATE INDEX notification_entries_capcode_idx ON notification_entries (capcode) WHERE capcode IS NOT NULL;

-- Entries that went because an admin deleted or changed their alias, until
-- the person has been told on the Notifications page.
CREATE TABLE notification_removals (
    id         bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    user_id    bigint NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    name       text NOT NULL,  -- the alias's name then, or the capcode
    removed_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX notification_removals_user_idx ON notification_removals (user_id);

-- One notification for one person, carried by the page it's about: waiting
-- out the delay (pending), handed to their devices (told) or not sent
-- (skipped). A told row is how a job's later pages know not to tell them
-- again, so it stays for 30 days.
CREATE TABLE notifications (
    message_id bigint NOT NULL REFERENCES messages (id) ON DELETE CASCADE,
    user_id    bigint NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    kind       text NOT NULL CHECK (kind IN ('job', 'large_event')),
    status     text NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'told', 'skipped')),
    due_at     timestamptz NOT NULL,
    PRIMARY KEY (message_id, user_id, kind)
);
CREATE INDEX notifications_pending_idx ON notifications (due_at) WHERE status = 'pending';
CREATE INDEX notifications_due_idx ON notifications (due_at);
CREATE INDEX notifications_user_idx ON notifications (user_id);

-- The deliveries still to make: a told notification's, one for each device,
-- and a device's reminder that its session is about to end, which is about no
-- page. The row is marked 'sending' before the request and deleted after it,
-- so a server that stops in between never sends it twice.
CREATE TABLE notification_sends (
    id              bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    message_id      bigint,
    user_id         bigint NOT NULL,
    kind            text NOT NULL CHECK (kind IN ('job', 'large_event', 'reminder')),
    device_id       bigint NOT NULL REFERENCES notification_devices (id) ON DELETE CASCADE,
    status          text NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'sending')),
    attempts        integer NOT NULL DEFAULT 0,
    next_attempt_at timestamptz NOT NULL,
    send_before     timestamptz NOT NULL,  -- never sent from then on; a reminder's is its session's end
    CHECK ((message_id IS NULL) = (kind = 'reminder')),
    UNIQUE NULLS NOT DISTINCT (message_id, user_id, kind, device_id),
    FOREIGN KEY (message_id, user_id, kind) REFERENCES notifications (message_id, user_id, kind) ON DELETE CASCADE
);
CREATE INDEX notification_sends_due_idx ON notification_sends (next_attempt_at) WHERE status = 'pending';
CREATE INDEX notification_sends_device_idx ON notification_sends (device_id);

-- +goose Down
DROP TABLE IF EXISTS notification_sends;
DROP TABLE IF EXISTS notifications;
DROP TABLE IF EXISTS notification_removals;
DROP TABLE IF EXISTS notification_entries;
DROP TABLE IF EXISTS notification_settings;
DROP TABLE IF EXISTS notification_devices;
DROP TABLE IF EXISTS push_keys;
