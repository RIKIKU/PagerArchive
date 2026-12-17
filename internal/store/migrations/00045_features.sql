-- +goose Up
-- R94 (owner, 2026-12-17; ADR 0070): one "Who can see this?" setting for
-- each feature being tried out. The features themselves are declared in the
-- code (internal/features); these tables hold only what an admin chose.
--
-- R91a: both tables are new and empty, so this is instant on any archive.

-- Who can see a feature: Off, Admins, Chosen testers or Everyone. No row:
-- the feature's starting choice, from its declaration. A row whose feature
-- isn't declared any more is deleted when the API starts.
CREATE TABLE feature_access (
    feature    text PRIMARY KEY,
    access     text NOT NULL CHECK (access IN ('off', 'admins', 'testers', 'everyone')),
    changed_by bigint REFERENCES users (id) ON DELETE SET NULL,
    changed_at timestamptz NOT NULL DEFAULT now()
);

-- The people chosen to try each feature. Admins always count among them, and
-- aren't listed here unless chosen. Kept whatever the choice above, so going
-- from Chosen testers to Admins and back keeps them.
CREATE TABLE feature_testers (
    feature  text NOT NULL,
    user_id  bigint NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    added_by bigint REFERENCES users (id) ON DELETE SET NULL,
    added_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (feature, user_id)
);
CREATE INDEX feature_testers_user_idx ON feature_testers (user_id);

-- Someone deactivated or deleted drops out, however that happened (one
-- person, an invite tree, deleting their own account), and isn't a tester
-- again if they're reactivated.
-- +goose StatementBegin
CREATE FUNCTION feature_testers_drop_inactive() RETURNS trigger
    LANGUAGE plpgsql AS $$
BEGIN
    DELETE FROM feature_testers WHERE user_id = NEW.id;
    RETURN NULL;
END
$$;
-- +goose StatementEnd
CREATE TRIGGER feature_testers_drop_inactive AFTER UPDATE OF status ON users
    FOR EACH ROW WHEN (NEW.status <> 'active') EXECUTE FUNCTION feature_testers_drop_inactive();

-- Whether a feature is open to an account, given the feature's access as the
-- API read it (internal/features: Off when it can't be read). For queries
-- that decide for many people at once, such as background work; a request
-- asks the Go side. A service account is never an admin or a tester here: it
-- has a feature only once it's for everyone.
CREATE FUNCTION feature_open(p_access text, p_feature text, p_user bigint, p_role text, p_kind text) RETURNS boolean
    LANGUAGE sql STABLE PARALLEL SAFE
    RETURN CASE p_access
        WHEN 'everyone' THEN true
        WHEN 'admins' THEN p_kind = 'person' AND p_role = 'admin'
        WHEN 'testers' THEN p_kind = 'person' AND (p_role = 'admin'
            OR EXISTS (SELECT 1 FROM feature_testers t WHERE t.feature = p_feature AND t.user_id = p_user))
        ELSE false
    END;

-- Notifications' own "Admins only / Everyone" (never released) gave way to
-- this: they start at Admins, their declaration's choice.
DELETE FROM settings WHERE key = 'notification_audience';

-- R93i: the push service keeps a reminder only until 20:00 (or the session's
-- end), so a phone that's off until the night doesn't show it then. Once
-- the push service has it, it's 'delivered' until its phone hands back its
-- receipt (the SHA-256 of it is kept here), or until it expires there, when
-- it's sent again the next day. notification_sends is new in this release
-- (00044), so this is instant.
ALTER TABLE notification_sends DROP CONSTRAINT notification_sends_status_check,
    ADD CONSTRAINT notification_sends_status_check CHECK (status IN ('pending', 'sending', 'delivered')),
    ADD COLUMN receipt bytea UNIQUE CHECK (octet_length(receipt) = 32),
    ADD CONSTRAINT notification_sends_delivered_check CHECK (status <> 'delivered' OR kind = 'reminder');

-- +goose Down
ALTER TABLE notification_sends DROP COLUMN IF EXISTS receipt;
DELETE FROM notification_sends WHERE status = 'delivered';
ALTER TABLE notification_sends DROP CONSTRAINT IF EXISTS notification_sends_delivered_check;
ALTER TABLE notification_sends DROP CONSTRAINT notification_sends_status_check,
    ADD CONSTRAINT notification_sends_status_check CHECK (status IN ('pending', 'sending'));
DROP FUNCTION IF EXISTS feature_open(text, text, bigint, text, text);
DROP TRIGGER IF EXISTS feature_testers_drop_inactive ON users;
DROP FUNCTION IF EXISTS feature_testers_drop_inactive();
DROP TABLE IF EXISTS feature_testers;
DROP TABLE IF EXISTS feature_access;
