-- name: CreateClient :exec
INSERT INTO clients (id, name, key_hash) VALUES ($1, $2, $3);

-- name: RevokeClient :execrows
UPDATE clients SET revoked_at = now() WHERE id = $1 AND revoked_at IS NULL;

-- name: ListClients :many
SELECT id, name, created_at, revoked_at, last_seen_at, clock_ahead_since,
       version, behind_since, auto_upgrade, auto_upgrade_at
FROM clients ORDER BY id;

-- name: SetClientVersion :exec
-- R14c: the version a client says it runs, and whether it's behind the
-- server's (R14b), which the API works out: since when is kept while it
-- stays behind, even when the client's version changes.
UPDATE clients
SET version = sqlc.arg(version)::text,
    behind_since = CASE WHEN sqlc.arg(behind)::boolean THEN COALESCE(behind_since, now()) END
WHERE id = sqlc.arg(id);

-- name: SetClientAutoUpgrade :exec
-- R84p: the client host's automatic upgrades' last report, as the API keeps it.
UPDATE clients SET auto_upgrade = sqlc.arg(report)::jsonb, auto_upgrade_at = now()
WHERE id = sqlc.arg(id);

-- name: MarkClockAhead :exec
UPDATE clients SET clock_ahead_since = COALESCE(clock_ahead_since, now()) WHERE id = $1;

-- name: ActiveClientByKeyHash :one
SELECT id FROM clients WHERE key_hash = $1 AND revoked_at IS NULL;

-- name: TouchClient :exec
UPDATE clients
SET last_seen_at = GREATEST(COALESCE(last_seen_at, sqlc.arg(seen_at)::timestamptz), sqlc.arg(seen_at)::timestamptz),
    clock_ahead_since = NULL
WHERE id = sqlc.arg(id);

-- name: CreateTemplate :one
INSERT INTO templates (name, agency, colour, agency_profile)
VALUES ($1, $2, $3, $4)
RETURNING id;

-- name: CreateAlias :one
INSERT INTO aliases (pattern, name, template_id, ignored) VALUES ($1, $2, $3, $4) RETURNING id;

-- name: AliasesMatching :many
SELECT a.id, a.pattern, a.name, a.ignored, t.agency_profile
FROM aliases a
LEFT JOIN templates t ON t.id = a.template_id
WHERE sqlc.arg(capcode)::text LIKE a.pattern;

-- name: AliasIDsNamed :many
-- The aliases a search's alias: values name (SearchMessages' aliases and
-- alias_likes), so the search can use the index on messages.alias_id.
SELECT id FROM aliases
WHERE (cardinality(sqlc.arg(aliases)::text[]) = 0 OR name ILIKE ANY(sqlc.arg(aliases)::text[]))
  AND (cardinality(sqlc.arg(alias_likes)::text[]) = 0 OR name ILIKE ANY(sqlc.arg(alias_likes)::text[]));

-- name: LockCapcode :exec
-- R19, R19a: copies of pages to one capcode wait for each other, so two
-- copies of one page, exact or near, can't both be stored as messages.
SELECT pg_advisory_xact_lock(hashtextextended('dedup ' || sqlc.arg(capcode)::text, 0));

-- name: NearCandidates :many
-- R19a: the messages to a capcode sent within 10 s of a copy's receive
-- time, either side, nearest first, with what a near duplicate's choice and
-- the swap need (ADR 0050). heard says the copy's client has a copy of it
-- already ('' for an import: never). fresh says the server stored the
-- message within swap_secs by its own clock (ADR 0064): only then may a
-- client's copy replace its text, as the copy's receive time is the
-- client's to choose.
SELECT m.id, m.text, m.priority, m.heartbeat, m.sent_at, m.job_number,
       EXISTS (SELECT 1 FROM large_event_messages lem WHERE lem.message_id = m.id) AS in_event,
       EXISTS (SELECT 1 FROM receptions r WHERE r.message_id = m.id AND r.client_id = sqlc.arg(client_id)::text) AS heard,
       m.created_at >= now() - make_interval(secs => sqlc.arg(swap_secs)::float8) AS fresh
FROM messages m
WHERE m.capcode = sqlc.arg(capcode)::text
  AND m.sent_at BETWEEN sqlc.arg(received_at)::timestamptz - interval '10 seconds'
                    AND sqlc.arg(received_at)::timestamptz + interval '10 seconds'
ORDER BY abs(extract(epoch FROM m.sent_at - sqlc.arg(received_at)::timestamptz)), m.id
LIMIT 20;

-- name: SwapMessageText :exec
-- R19a (ADR 0050): a better copy of a page came in after the first was
-- stored: the message takes its text (redacted, P1), dedup hash, priority
-- and what it parsed to, and its sent time stays the earliest (R21). Where
-- it's placed is written after, as a re-parse writes it.
UPDATE messages SET
    text = sqlc.arg(text), dedup_key = sqlc.arg(dedup_key), priority = sqlc.narg(priority),
    alias_id = sqlc.narg(alias_id), format = sqlc.narg(format), job_number = sqlc.narg(job_number),
    event_type = sqlc.narg(event_type), description = sqlc.narg(description), address = sqlc.narg(address),
    locality = sqlc.narg(locality), grid_ref = sqlc.narg(grid_ref), call_sign = sqlc.narg(call_sign),
    units = sqlc.arg(units), call_signs = sqlc.arg(call_signs), extra = sqlc.arg(extra),
    fireground_channels = sqlc.arg(fireground_channels),
    parse_failed = sqlc.arg(parse_failed), address_unsplit = sqlc.arg(address_unsplit),
    large_event_field = sqlc.arg(large_event_field),
    sent_at = LEAST(sent_at, sqlc.arg(received_at)::timestamptz)
WHERE id = sqlc.arg(id);

-- name: SwapReceptionTexts :many
-- R19a: when a message takes a better copy's text, the copies that had its
-- old text keep that as their own, and a copy whose text is the new one's
-- needs none. variant says which a row became.
UPDATE receptions SET text = CASE WHEN text IS NULL THEN sqlc.arg(old_text)::text END
WHERE message_id = sqlc.arg(id) AND (text IS NULL OR text = sqlc.arg(new_text)::text)
RETURNING client_id, (text IS NOT NULL)::boolean AS variant;

-- name: SwapImportReceptionTexts :exec
-- As SwapReceptionTexts, for the copies from import files (R83a).
UPDATE import_receptions SET text = CASE WHEN text IS NULL THEN sqlc.arg(old_text)::text END
WHERE message_id = sqlc.arg(id) AND (text IS NULL OR text = sqlc.arg(new_text)::text);

-- name: LockNoise :exec
-- R35h: a client's copy can change "probably noise" on pages to other
-- capcodes (leg b), so live copies work it out one at a time, each seeing
-- the copies committed before it. Taken after the capcode's lock and before
-- any write, so it holds no row another live copy waits for.
SELECT pg_advisory_xact_lock(hashtextextended('probably noise', 0));

-- name: RefreshNoise :exec
-- R35h: after client's copy received at received_at was saved as message
-- id: works out again the pages it can change, and writes only those that
-- did. They're the message itself (legs a and c), the marked pages to its
-- capcode, which it clears once it was really heard (d; by the partial
-- index), and the pages with no format sent within 10 minutes of the copy
-- (b). The rule is worked out on the row as UPDATE finds it, so a
-- re-parse's format written meanwhile wins.
UPDATE messages m
SET probably_noise = message_probably_noise(m.id, m.capcode, m.format, m.sent_at)
WHERE m.id IN (
        SELECT sqlc.arg(id)::bigint
        UNION ALL
        SELECT o.id FROM messages o
        WHERE o.capcode = sqlc.arg(capcode)::text AND o.probably_noise
        UNION ALL
        SELECT w.id FROM messages w
        WHERE w.sent_at BETWEEN sqlc.arg(received_at)::timestamptz - interval '10 minutes'
                            AND sqlc.arg(received_at)::timestamptz + interval '10 minutes'
          AND w.format IS NULL)
  AND m.probably_noise IS DISTINCT FROM message_probably_noise(m.id, m.capcode, m.format, m.sent_at);

-- name: ClearCapcodeNoise :exec
-- R35h (d): a page to the capcode really heard (an import's copy, or a
-- format a re-parse found) means none of its pages is probably noise. The
-- marked ones are read by the partial index, never every page to a busy
-- capcode. It only clears, so it takes no lock.
UPDATE messages SET probably_noise = false
WHERE capcode = sqlc.arg(capcode)::text AND probably_noise;

-- name: BackfillNoise :execrows
-- R35h: the background pass over pages stored before (internal/noise): the
-- pages with no format sent in [sent_from, sent_to) that are probably noise
-- and aren't marked. It only marks: a page stored since is worked out live.
UPDATE messages m SET probably_noise = true
WHERE m.sent_at >= sqlc.arg(sent_from)::timestamptz AND m.sent_at < sqlc.arg(sent_to)::timestamptz
  AND m.format IS NULL AND NOT m.probably_noise
  AND message_probably_noise(m.id, m.capcode, m.format, m.sent_at);

-- name: FirstReceptions :many
-- R35h: each client's first copy, earliest first, for clients with any.
SELECT f.first_at::timestamptz AS first_at
FROM (SELECT (SELECT min(r.received_at) FROM receptions r WHERE r.client_id = c.id) AS first_at FROM clients c) f
WHERE f.first_at IS NOT NULL
ORDER BY f.first_at;

-- name: FindDuplicate :one
-- A copy within 10 s of the message's sent time, either side (R19, section 14).
SELECT id, sent_at
FROM messages
WHERE dedup_key = sqlc.arg(dedup_key)
  AND sent_at BETWEEN sqlc.arg(received_at)::timestamptz - interval '10 seconds'
                  AND sqlc.arg(received_at)::timestamptz + interval '10 seconds'
ORDER BY abs(extract(epoch FROM sent_at - sqlc.arg(received_at)::timestamptz)), id
LIMIT 1;

-- name: InsertMessage :one
INSERT INTO messages (
    capcode, text, priority, heartbeat, sent_at, dedup_key, format,
    job_number, event_type, description, address, locality, grid_ref,
    call_sign, units, call_signs, extra, parse_failed, address_unsplit, function, baud, alias_id, large_event_field,
    fireground_channels, location, location_source, location_mismatch
) VALUES (
    $1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19, $20, $21, $22, $23, $24,
    CASE WHEN sqlc.narg(lon)::float8 IS NULL THEN NULL
         ELSE ST_SetSRID(ST_MakePoint(sqlc.narg(lon)::float8, sqlc.narg(lat)::float8), 4326)::geography END,
    sqlc.narg(location_source)::text,
    sqlc.arg(location_mismatch)::bool
)
RETURNING id;

-- name: KeepEarliestSentAt :exec
UPDATE messages SET sent_at = LEAST(sent_at, sqlc.arg(received_at)::timestamptz) WHERE id = sqlc.arg(id);

-- name: InsertReception :exec
-- text is the copy's own, redacted (P1), when it's a near duplicate whose
-- text isn't its message's (R19a); NULL otherwise.
INSERT INTO receptions (message_id, client_id, received_at, text)
VALUES ($1, $2, $3, sqlc.narg(text))
ON CONFLICT DO NOTHING;

-- name: ListTemplates :many
SELECT t.id, t.name, t.agency, t.icon_sha256, t.colour, t.agency_profile, t.dont_store,
       (SELECT count(*) FROM aliases a WHERE a.template_id = t.id) AS alias_count
FROM templates t
ORDER BY t.name;

-- name: TemplateByName :one
SELECT id, name, agency, icon_sha256, colour, agency_profile FROM templates WHERE name = $1;

-- name: TemplatesNamedIgnoringCase :many
-- R64: templates whose names differ from $1 only in letter case, or match it.
SELECT id, name FROM templates WHERE lower(name) = lower($1) ORDER BY id;

-- name: CaseDuplicateTemplates :many
-- R64: templates whose names differ only in letter case from another's, from
-- before names were unique ignoring case (migration 00022), in groups.
SELECT id, name, lower(name) AS name_key FROM templates t
WHERE EXISTS (SELECT 1 FROM templates o WHERE o.id <> t.id AND lower(o.name) = lower(t.name))
ORDER BY lower(name), id;

-- name: SettleCaseDuplicates :exec
-- R64: after a template is renamed or deleted, a group left with no template
-- under the unique index (all marked case_duplicate) puts its oldest back
-- under it.
UPDATE templates t SET case_duplicate = false
WHERE t.case_duplicate
  AND t.id = (SELECT min(o.id) FROM templates o WHERE lower(o.name) = lower(t.name))
  AND NOT EXISTS (SELECT 1 FROM templates o WHERE lower(o.name) = lower(t.name) AND NOT o.case_duplicate);

-- name: UpdateTemplate :exec
-- A renamed template is no longer a case duplicate (R64, migration 00022).
UPDATE templates SET name = $2, agency = $3, colour = $4, agency_profile = $5,
    case_duplicate = case_duplicate AND name = $2
WHERE id = $1;

-- name: SetTemplateIcon :execrows
-- R65: a 64×64 PNG the API encoded and its SHA-256, or NULL for none.
UPDATE templates SET icon_png = sqlc.narg(png), icon_sha256 = sqlc.narg(sha256) WHERE id = sqlc.arg(id);

-- name: IconBySHA256 :one
SELECT icon_png FROM templates WHERE icon_sha256 = $1 LIMIT 1;

-- name: DeleteTemplate :execrows
DELETE FROM templates WHERE id = $1;

-- name: ListAliases :many
SELECT a.id, a.pattern, a.name, a.ignored, t.name AS template_name
FROM aliases a
LEFT JOIN templates t ON t.id = a.template_id
ORDER BY a.pattern;

-- name: AliasByPattern :one
SELECT id, pattern, name, template_id, ignored FROM aliases WHERE pattern = $1;

-- name: AliasPatternsForTemplate :many
SELECT pattern FROM aliases WHERE template_id = $1;

-- name: UpdateAlias :exec
UPDATE aliases SET name = $2, template_id = $3, ignored = $4 WHERE id = $1;

-- name: DeleteAlias :execrows
DELETE FROM aliases WHERE id = $1;

-- name: AllAliases :many
SELECT a.id, a.pattern, a.name, a.ignored, t.agency_profile
FROM aliases a
LEFT JOIN templates t ON t.id = a.template_id;

-- name: RequestReparse :exec
-- R23a: queue a re-parse and wake the API's worker.
WITH r AS (
    INSERT INTO reparse_requests (capcode_pattern, reason) VALUES ($1, $2)
)
SELECT pg_notify('pagerarchive_reparse', '');

-- name: ClaimReparseRequests :many
DELETE FROM reparse_requests RETURNING capcode_pattern, reason;

-- name: CountMessagesToReparse :one
-- R23b: how many messages a re-parse of one pattern has to do, counted once
-- when it starts, for its progress.
SELECT count(*) FROM messages WHERE capcode LIKE sqlc.arg(pattern)::text;

-- name: MessagesToReparse :many
-- R23a. in_event and live tell the re-parse which pages large events are
-- rebuilt around (ADR 0027 §9): a page in an event, or a live page (one a
-- client heard, not only an import: R83b) that may now count.
SELECT m.id, m.capcode, m.text, m.priority, m.heartbeat, m.sent_at,
       EXISTS (SELECT 1 FROM large_event_messages lem WHERE lem.message_id = m.id) AS in_event,
       EXISTS (SELECT 1 FROM receptions r WHERE r.message_id = m.id) AS live
FROM messages m
WHERE m.capcode LIKE sqlc.arg(pattern)::text AND m.id > sqlc.arg(after_id)::bigint
ORDER BY m.id
LIMIT sqlc.arg(batch)::int;

-- name: GetReparseRun :one
-- R23c (ADR 0043): the re-parse's run, the latest; there's at most one.
SELECT id, state, reasons, requests, total, done, epoch, started_at, changed_at, finished_at FROM reparse_runs;

-- name: LockReparseRun :one
-- As GetReparseRun, locked until the transaction ends: a batch's end, an
-- admin's change or the start-up check, one at a time.
SELECT id, state, reasons, requests, total, done, epoch, started_at, changed_at, finished_at FROM reparse_runs FOR UPDATE;

-- name: DeleteReparseRuns :exec
-- Before a new run: the last one, with its patterns and days, goes.
DELETE FROM reparse_runs;

-- name: CreateReparseRun :one
INSERT INTO reparse_runs (state, reasons, requests, total) VALUES ('running', $1, $2, $3) RETURNING id;

-- name: RestartReparseRun :exec
-- From the beginning again (Start again, or the profiles changed): its
-- patterns are put back by the caller, and its days go.
UPDATE reparse_runs SET state = sqlc.arg(state)::text, reasons = sqlc.arg(reasons)::text, requests = sqlc.arg(requests)::int,
    total = sqlc.arg(total)::bigint, done = 0, epoch = epoch + 1, started_at = now(), changed_at = now(), finished_at = NULL
WHERE id = sqlc.arg(id)::bigint;

-- name: SetReparseRunState :exec
UPDATE reparse_runs SET state = sqlc.arg(state)::text, changed_at = now() WHERE id = sqlc.arg(id)::bigint;

-- name: FinishReparseRun :exec
-- Pages stored while it ran are re-parsed by it too, so its total is then
-- what it did (R23b).
UPDATE reparse_runs SET state = 'finished', changed_at = now(), finished_at = now(), total = GREATEST(total, done)
WHERE id = $1;

-- name: AddReparseRunDone :exec
UPDATE reparse_runs SET done = done + sqlc.arg(n)::bigint WHERE id = sqlc.arg(id)::bigint;

-- name: DeleteReparseRunPatterns :exec
DELETE FROM reparse_run_patterns WHERE run_id = $1;

-- name: AddReparseRunPattern :exec
INSERT INTO reparse_run_patterns (run_id, capcode_pattern) VALUES ($1, $2) ON CONFLICT DO NOTHING;

-- name: ReparseRunPatterns :many
SELECT capcode_pattern, after_id, done FROM reparse_run_patterns WHERE run_id = $1 ORDER BY capcode_pattern;

-- name: SetReparseRunPattern :exec
-- Where a pattern's walk has got: written with the batch it ends.
UPDATE reparse_run_patterns SET after_id = sqlc.arg(after_id)::bigint, done = sqlc.arg(done)::bool
WHERE run_id = sqlc.arg(run_id)::bigint AND capcode_pattern = sqlc.arg(pattern)::text;

-- name: AddReparseRunDay :exec
INSERT INTO reparse_run_days (run_id, day, from_at, to_at) VALUES ($1, $2, $3, $4)
ON CONFLICT (run_id, day) DO UPDATE SET from_at = LEAST(reparse_run_days.from_at, EXCLUDED.from_at),
    to_at = GREATEST(reparse_run_days.to_at, EXCLUDED.to_at);

-- name: ReparseRunDays :many
SELECT from_at, to_at FROM reparse_run_days WHERE run_id = $1 ORDER BY day;

-- name: DeleteReparseRunDays :exec
DELETE FROM reparse_run_days WHERE run_id = $1;

-- name: CountReparseRequests :one
-- Requests waiting for the next run (R23c).
SELECT count(*) FROM reparse_requests;

-- name: NotifyReparse :exec
-- Wakes the API's re-parse worker (R23a).
SELECT pg_notify('pagerarchive_reparse', '');

-- name: UpdateParsed :execrows
-- A page's parsed fields, written only beside the text they were parsed
-- from (P1): 0 rows when its text changed meanwhile (retroactive redaction,
-- in its own transaction), and the caller parses it again.
UPDATE messages SET
    alias_id = $2, format = $3, job_number = $4, event_type = $5, description = $6,
    address = $7, locality = $8, grid_ref = $9, call_sign = $10, units = $11,
    extra = $12, parse_failed = $13, address_unsplit = $14, large_event_field = $15, call_signs = $17,
    fireground_channels = $18,
    -- R35h: a format found clears "probably noise"; one taken away marks
    -- nothing (no lock is taken for the rule's other legs here).
    probably_noise = probably_noise AND $3::text IS NULL
WHERE id = $1 AND text = $16;

-- name: SetLocation :exec
-- R24-R26: where a message is placed, set after parsing (ingest and re-parse).
UPDATE messages SET
    location = CASE WHEN sqlc.narg(lon)::float8 IS NULL THEN NULL
                    ELSE ST_SetSRID(ST_MakePoint(sqlc.narg(lon)::float8, sqlc.narg(lat)::float8), 4326)::geography END,
    location_source = sqlc.narg(source)::text,
    location_mismatch = sqlc.arg(mismatch)::bool
WHERE id = sqlc.arg(id)::bigint;

-- name: AddressPoint :one
SELECT ST_X(geom::geometry)::float8 AS lon, ST_Y(geom::geometry)::float8 AS lat
FROM address_points
WHERE locality = sqlc.arg(locality)::text AND street = sqlc.arg(street)::text AND number = sqlc.arg(number)::text
LIMIT 1;

-- name: StreetPoint :one
SELECT ST_X(geom::geometry)::float8 AS lon, ST_Y(geom::geometry)::float8 AS lat
FROM street_points
WHERE locality = sqlc.arg(locality)::text AND street = sqlc.arg(street)::text;

-- name: SetMessageLocality :exec
-- R24, ADR 0034: a page's derived locality, for a page whose profile gives
-- none. Unchanged rows aren't written, so its job isn't counted again.
INSERT INTO message_localities (message_id, locality) VALUES (sqlc.arg(id)::bigint, sqlc.arg(locality)::text)
ON CONFLICT (message_id) DO UPDATE SET locality = EXCLUDED.locality
WHERE message_localities.locality IS DISTINCT FROM EXCLUDED.locality;

-- name: DeleteMessageLocality :exec
DELETE FROM message_localities WHERE message_id = $1;

-- name: SetMessageArea :exec
-- R88a, ADR 0035: the area of each layer a page is in, from where it's
-- placed now; a layer it's in none of (no location, or in no area) loses its
-- row. Unchanged rows aren't written.
WITH found AS (
    SELECT f.layer, f.area FROM (
        SELECT l.layer, area_at(l.layer, m.location) AS area
        FROM messages m CROSS JOIN (SELECT DISTINCT layer FROM areas) l WHERE m.id = sqlc.arg(id)::bigint
    ) f WHERE f.area IS NOT NULL
),
gone AS (
    DELETE FROM message_areas ma
    WHERE ma.message_id = sqlc.arg(id)::bigint AND NOT EXISTS (SELECT 1 FROM found WHERE found.layer = ma.layer)
)
INSERT INTO message_areas (message_id, layer, area)
SELECT sqlc.arg(id)::bigint, found.layer, found.area FROM found
ON CONFLICT (message_id, layer) DO UPDATE SET area = EXCLUDED.area
WHERE message_areas.area IS DISTINCT FROM EXCLUDED.area;

-- name: MessageAreas :many
-- R88b: the areas of the messages a page of results shows, each layer's.
SELECT message_id, layer, area FROM message_areas WHERE message_id = ANY(sqlc.arg(ids)::bigint[]);

-- name: JobAreas :many
-- R88b: the areas a job's pages are in, each layer's, by name.
SELECT DISTINCT ma.layer, ma.area FROM messages m JOIN message_areas ma ON ma.message_id = m.id
WHERE m.job_number = sqlc.arg(job)::text
ORDER BY ma.layer, ma.area;

-- name: LocalityExtent :one
SELECT min_lon, min_lat, max_lon, max_lat FROM localities WHERE name = $1;

-- name: DistanceToStreet :one
-- R26 for a street-only address: metres from a point to the nearest address
-- point on the street (or to the street's own point if it has no addresses).
SELECT COALESCE(
    (SELECT min(ST_Distance(a.geom, p.g)) FROM address_points a
     WHERE a.locality = sqlc.arg(locality)::text AND a.street = sqlc.arg(street)::text),
    (SELECT ST_Distance(s.geom, p.g) FROM street_points s
     WHERE s.locality = sqlc.arg(locality)::text AND s.street = sqlc.arg(street)::text),
    -1)::float8 AS metres
FROM (SELECT ST_SetSRID(ST_MakePoint(sqlc.arg(lon)::float8, sqlc.arg(lat)::float8), 4326)::geography AS g) p;

-- name: GetSetting :one
SELECT value FROM settings WHERE key = $1;

-- name: SetSetting :exec
INSERT INTO settings (key, value) VALUES ($1, $2)
ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value;

-- name: SearchMessages :many
-- R33. Every filter is optional (NULL or an empty array = any). An array
-- matches any of its values (R63a). Keyset pagination on (sent_at, id),
-- newest first. cat_filter keeps messages whose event_type is in the chosen
-- categories' codes, or (cat_other) in no category's codes. only_ids, when
-- not empty, keeps just those messages (a live update, a catch-up batch).
SELECT m.id, m.capcode, m.alias_id, m.text, m.priority, m.heartbeat, m.sent_at, m.format,
       m.job_number, m.event_type, m.description, m.address, m.locality, m.grid_ref,
       m.call_sign, m.units, m.call_signs, m.fireground_channels, m.extra, m.parse_failed, m.address_unsplit,
       m.location_mismatch, a.name AS alias_name, COALESCE(a.ignored, false)::bool AS alias_ignored,
       t.agency, t.icon_sha256, t.colour, t.agency_profile,
       m.lon, m.lat, m.location_source, m.probably_noise
FROM messages m
LEFT JOIN aliases a ON a.id = m.alias_id
LEFT JOIN templates t ON t.id = a.template_id
WHERE (cardinality(sqlc.arg(only_ids)::bigint[]) = 0 OR m.id = ANY(sqlc.arg(only_ids)::bigint[]))
  -- R33a's text terms, each an ILIKE pattern found in the text or an extra
  -- field: every one of q_all, or any one of q_any (the or: terms). The
  -- trigram index on message_search_text() finds the candidates (R33b, ADR
  -- 0017): q_index1 to 4 are up to four of q_all it can serve, one condition
  -- each, and with q_any_index it serves the or: terms. Each term is then
  -- matched in the text or one extra field, as before. When a term is too
  -- short for a trigram, q_short are the terms the index on
  -- message_search_bigrams() serves instead, and q_index1 to 4 are unset
  -- (ADR 0017).
  AND ((cardinality(sqlc.arg(q_all)::text[]) = 0 AND cardinality(sqlc.arg(q_any)::text[]) = 0)
       OR (cardinality(sqlc.arg(q_all)::text[]) > 0
           AND (cardinality(sqlc.arg(q_short)::text[]) = 0
                OR message_search_bigrams(m.text, m.extra) @> search_terms_bigrams(sqlc.arg(q_short)::text[]))
           AND (sqlc.narg(q_index1)::text IS NULL OR message_search_text(m.text, m.extra) ILIKE sqlc.narg(q_index1)::text)
           AND (sqlc.narg(q_index2)::text IS NULL OR message_search_text(m.text, m.extra) ILIKE sqlc.narg(q_index2)::text)
           AND (sqlc.narg(q_index3)::text IS NULL OR message_search_text(m.text, m.extra) ILIKE sqlc.narg(q_index3)::text)
           AND (sqlc.narg(q_index4)::text IS NULL OR message_search_text(m.text, m.extra) ILIKE sqlc.narg(q_index4)::text)
           AND NOT EXISTS (SELECT 1 FROM unnest(sqlc.arg(q_all)::text[]) AS term (p)
                           WHERE NOT (m.text ILIKE term.p
                                      OR EXISTS (SELECT 1 FROM jsonb_each_text(m.extra) e WHERE e.value ILIKE term.p))))
       OR (cardinality(sqlc.arg(q_any)::text[]) > 0
           AND (NOT sqlc.arg(q_any_index)::bool OR message_search_text(m.text, m.extra) ILIKE ANY(sqlc.arg(q_any)::text[]))
           AND EXISTS (SELECT 1 FROM unnest(sqlc.arg(q_any)::text[]) AS term (p)
                       WHERE m.text ILIKE term.p
                          OR EXISTS (SELECT 1 FROM jsonb_each_text(m.extra) e WHERE e.value ILIKE term.p))))
  AND (cardinality(sqlc.arg(capcodes)::text[]) = 0 OR m.capcode = ANY(sqlc.arg(capcodes)::text[]))
  -- alias_names_by_id: the aliases those names match were looked up in this
  -- query's own snapshot (alias_name_ids), so they stand for the names. Then
  -- the planner can't start from the aliases the names match, guessing each
  -- holds few pages, and read every page of all of them (R33b, ADR 0017).
  AND (sqlc.arg(alias_names_by_id)::bool OR cardinality(sqlc.arg(aliases)::text[]) = 0 OR a.name ILIKE ANY(sqlc.arg(aliases)::text[]))
  AND (sqlc.arg(alias_names_by_id)::bool OR cardinality(sqlc.arg(alias_likes)::text[]) = 0 OR a.name ILIKE ANY(sqlc.arg(alias_likes)::text[]))
  -- The aliases those names match, looked up first (AliasIDsNamed; R33b,
  -- ADR 0017), so the planner can find their pages by alias_id.
  AND (NOT sqlc.arg(alias_names_resolved)::bool OR m.alias_id = ANY(sqlc.arg(alias_name_ids)::bigint[]))
  -- The one alias they name, or the one alias_ids holds, so the planner can
  -- read its newest pages in order (messages_alias_sent_idx).
  AND (sqlc.narg(only_alias_id)::bigint IS NULL OR m.alias_id = sqlc.narg(only_alias_id)::bigint)
  AND (cardinality(sqlc.arg(alias_ids)::bigint[]) = 0 OR m.alias_id = ANY(sqlc.arg(alias_ids)::bigint[]))
  AND (cardinality(sqlc.arg(agencies)::text[]) = 0 OR t.agency ILIKE ANY(sqlc.arg(agencies)::text[]))
  AND (cardinality(sqlc.arg(agency_likes)::text[]) = 0 OR t.agency ILIKE ANY(sqlc.arg(agency_likes)::text[]))
  AND (cardinality(sqlc.arg(call_signs)::text[]) = 0 OR upper(m.call_sign) = ANY(sqlc.arg(call_signs)::text[]))
  AND (cardinality(sqlc.arg(call_sign_likes)::text[]) = 0 OR m.call_sign ILIKE ANY(sqlc.arg(call_sign_likes)::text[]))
  AND (cardinality(sqlc.arg(priorities)::text[]) = 0
       OR ('none' = ANY(sqlc.arg(priorities)::text[]) AND m.priority IS NULL)
       OR m.priority = ANY(sqlc.arg(priorities)::text[]))
  AND (NOT sqlc.arg(cat_filter)::bool
       OR COALESCE(m.event_type = ANY(sqlc.arg(cat_codes)::text[])
                   OR m.event_type LIKE ANY(sqlc.arg(cat_prefixes)::text[]), false)
       OR (sqlc.arg(cat_other)::bool
           AND NOT COALESCE(m.event_type = ANY(sqlc.arg(all_cat_codes)::text[])
                            OR m.event_type LIKE ANY(sqlc.arg(all_cat_prefixes)::text[]), false)))
  AND (cardinality(sqlc.arg(job_numbers)::text[]) = 0 OR m.job_number = ANY(sqlc.arg(job_numbers)::text[]))
  AND (sqlc.narg(sent_from)::timestamptz IS NULL OR m.sent_at >= sqlc.narg(sent_from))
  AND (sqlc.narg(sent_to)::timestamptz IS NULL OR m.sent_at < sqlc.narg(sent_to))
  AND (NOT sqlc.arg(unaliased)::bool OR m.alias_id IS NULL)
  AND (sqlc.arg(include_ignored)::bool OR a.ignored IS NOT TRUE)
  AND (NOT sqlc.arg(parse_failed)::bool OR m.parse_failed)
  AND (NOT sqlc.arg(address_unsplit)::bool OR m.address_unsplit)
  AND (NOT sqlc.arg(location_mismatch)::bool OR m.location_mismatch)
  AND (cardinality(sqlc.arg(flags)::text[]) = 0
       OR ('parse_failed' = ANY(sqlc.arg(flags)::text[]) AND m.parse_failed)
       OR ('address_unsplit' = ANY(sqlc.arg(flags)::text[]) AND m.address_unsplit)
       OR ('location_mismatch' = ANY(sqlc.arg(flags)::text[]) AND m.location_mismatch))
  -- R35j: with located, a page that isn't placed is kept too when its alias
  -- names a station (located_alias_ids, matched by the API; ADR 0061).
  AND (NOT sqlc.arg(located)::bool OR m.location IS NOT NULL
       OR m.alias_id = ANY(sqlc.arg(located_alias_ids)::bigint[]))
  -- R82, R87c: an album's or a large event's pages, looked up first in this
  -- query's own snapshot (Store.searchWith; ADR 0027), so the planner finds
  -- them by id (messages_pkey) and sorts them. From album_id or event_id
  -- alone, an EXISTS behind an OR that it can't make a join, it read every
  -- newer page in order until it had a page of results: for an event or album
  -- with fewer pages, the whole table.
  AND (NOT sqlc.arg(in_ids_resolved)::bool OR m.id = ANY(sqlc.arg(in_ids)::bigint[]))
  -- R82: one album's messages. Only the album's owner is given it (ADR 0026).
  AND (sqlc.narg(album_id)::bigint IS NULL
       OR EXISTS (SELECT 1 FROM album_messages am WHERE am.album_id = sqlc.narg(album_id)::bigint AND am.message_id = m.id))
  -- R87c: one large event's pages (ADR 0027).
  AND (sqlc.narg(event_id)::bigint IS NULL
       OR EXISTS (SELECT 1 FROM large_event_messages lem WHERE lem.event_id = sqlc.narg(event_id)::bigint AND lem.message_id = m.id))
  AND (sqlc.narg(before_sent)::timestamptz IS NULL
       OR (m.sent_at, m.id) < (sqlc.narg(before_sent), sqlc.narg(before_id)::bigint))
  -- R81b: after a jump, the messages newer than the list's first, which
  -- Store.SearchNewer reads oldest first (ADR 0026).
  AND (sqlc.narg(after_sent)::timestamptz IS NULL
       OR (m.sent_at, m.id) > (sqlc.narg(after_sent), sqlc.narg(after_id)::bigint))
ORDER BY m.sent_at DESC, m.id DESC
LIMIT sqlc.arg(max_rows)::int;

-- name: LastMessageID :one
-- Where a live connection without after_id starts (ADR 0010 §2): the newest
-- message a client sent. An imported page isn't a live update (R83b, ADR 0018).
SELECT COALESCE(max(message_id), 0)::bigint FROM receptions;

-- name: MessageIDsAfter :many
-- A live connection's catch-up (ADR 0010 §3): messages clients sent after one,
-- oldest first. IDs are assigned in the order pages are stored. An imported
-- page has no reception until a client also hears it (R83b, ADR 0018).
SELECT DISTINCT message_id FROM receptions WHERE message_id > sqlc.arg(id) ORDER BY message_id LIMIT sqlc.arg(max_rows)::int;

-- name: InsertImportReception :exec
-- R83b: a copy read from an import file. Running a file again adds nothing.
INSERT INTO import_receptions (message_id, received_at, source_id, text) VALUES ($1, $2, $3, sqlc.narg(text))
ON CONFLICT DO NOTHING;

-- name: ImportedSourceIDs :many
-- R83c: which of these source IDs an earlier import stored.
SELECT source_id::text FROM import_receptions WHERE source_id = ANY(sqlc.arg(ids)::text[]);

-- name: ImportSourceIDsAfter :many
-- P1: the source IDs, in turn, for the nightly run to check against changed rules.
SELECT i.source_id::text FROM import_receptions i WHERE i.source_id > sqlc.narg(after)::text ORDER BY i.source_id LIMIT sqlc.arg(batch)::int;

-- name: ForgetImportSourceID :exec
-- P1: a source ID the rules now match. The copy stays, with no ID.
WITH gone AS (
    DELETE FROM import_receptions i WHERE i.source_id = sqlc.arg(source_id)::text RETURNING i.message_id, i.received_at
)
INSERT INTO import_receptions (message_id, received_at)
SELECT message_id, received_at FROM gone
ON CONFLICT DO NOTHING;

-- name: ImportedCopyExists :one
-- R83c: whether an earlier import stored this copy of a page with no source
-- ID, by its dedup key and receive time. A message's sent time is its earliest
-- copy's (R21), and copies are seconds apart (R19): a day bounds the search.
-- A near duplicate (R19a) is a copy kept with its own text: it was merged
-- within seconds of its message's sent time, so a minute bounds that search.
SELECT (EXISTS (
    SELECT 1
    FROM messages m
    JOIN import_receptions i ON i.message_id = m.id
    WHERE m.dedup_key = sqlc.arg(dedup_key)
      AND m.sent_at BETWEEN sqlc.arg(received_at)::timestamptz - interval '1 day' AND sqlc.arg(received_at)::timestamptz
      AND i.received_at = sqlc.arg(received_at)::timestamptz
      AND i.source_id IS NULL
      AND i.text IS NULL
) OR EXISTS (
    SELECT 1
    FROM messages m
    JOIN import_receptions i ON i.message_id = m.id
    WHERE m.capcode = sqlc.arg(capcode)::text
      AND m.sent_at BETWEEN sqlc.arg(received_at)::timestamptz - interval '1 minute' AND sqlc.arg(received_at)::timestamptz
      AND i.received_at = sqlc.arg(received_at)::timestamptz
      AND i.source_id IS NULL
      AND i.text = sqlc.arg(text)::text
))::boolean AS found;

-- name: UnaliasedCapcodes :many
-- R33, R78: capcodes with no alias, with message count (all time) and first-
-- and last-seen times; the most messages first, then the latest seen.
SELECT capcode, count(*) AS messages, min(sent_at)::timestamptz AS first_seen,
       max(sent_at)::timestamptz AS last_seen
FROM messages
WHERE alias_id IS NULL
GROUP BY capcode
ORDER BY count(*) DESC, max(sent_at) DESC, capcode;

-- name: MessageReceptions :many
-- An empty client_id is a copy from an import file (R83b, ADR 0018). text
-- is the copy's own when it isn't the message's (R19a).
SELECT r.client_id, c.name AS client_name, r.received_at, r.text
FROM receptions r
JOIN clients c ON c.id = r.client_id
WHERE r.message_id = $1
UNION ALL
SELECT DISTINCT '', 'import', i.received_at, i.text
FROM import_receptions i
WHERE i.message_id = $1
ORDER BY received_at, client_id;

-- name: AliasByKey :one
-- R27a: the alias for a normalised capcode or pattern, if any.
SELECT id, pattern, name FROM aliases WHERE pattern_key = sqlc.arg(pattern_key)::text;

-- name: AliasDetailByKey :one
-- Import: an existing alias with its template's name, to compare with a CSV row.
SELECT a.id, a.name, a.ignored, t.name AS template_name
FROM aliases a
LEFT JOIN templates t ON t.id = a.template_id
WHERE a.pattern_key = sqlc.arg(pattern_key)::text;

-- name: AliasView :one
-- R35e: an alias with its template's presentation.
SELECT a.id, a.pattern, a.pattern_key, a.name, a.ignored, a.template_id, t.name AS template_name, t.agency, t.icon_sha256, t.colour
FROM aliases a
LEFT JOIN templates t ON t.id = a.template_id
WHERE a.id = $1;

-- name: UnaliasedCapcode :many
-- R35e: one capcode's pages with no alias (no rows if it has none).
SELECT count(*) AS messages, min(sent_at)::timestamptz AS first_seen,
       max(sent_at)::timestamptz AS last_seen
FROM messages
WHERE capcode = $1 AND alias_id IS NULL
GROUP BY capcode;

-- Accounts (R40-R44, ADR 0004).

-- name: UserBySubject :one
SELECT * FROM users WHERE subject = $1;

-- name: UserByID :one
SELECT * FROM users WHERE id = $1;

-- name: UserByEmailKey :one
SELECT * FROM users WHERE email_key = $1;

-- name: CreateUser :one
INSERT INTO users (subject, email, email_key, name, role, invited_by)
VALUES ($1, $2, $3, $4, $5, $6)
RETURNING *;

-- name: RelinkUser :exec
-- An admin's re-invitation was used: the same account, active again, with a
-- new Authentik user and the admin as its inviter (owner, 2026-10-13).
UPDATE users SET subject = $2, name = $3, invited_by = $4, status = 'active', deactivated_at = NULL
WHERE id = $1;

-- name: SetUserName :exec
UPDATE users SET name = $2 WHERE id = $1 AND status <> 'deleted';

-- name: SetUserLook :execrows
-- R82d: the look the user chose in the account menu.
UPDATE users SET look = $2 WHERE id = $1 AND status <> 'deleted';

-- name: SeeRelease :one
-- R77b: records the version as the last release the user was told of, and
-- answers with the one before (NULL: none was recorded yet). No row when it
-- was already recorded: they were told, here or in another tab or browser.
-- The row lock makes two asks at once take turns, so only one gets a row.
UPDATE users u SET seen_release = sqlc.arg(version)::text
FROM (SELECT id, seen_release FROM users WHERE id = sqlc.arg(id)::bigint FOR UPDATE) AS before
WHERE u.id = before.id AND u.status <> 'deleted' AND u.seen_release IS DISTINCT FROM sqlc.arg(version)::text
RETURNING before.seen_release;

-- name: SeeLargeEvents :exec
-- R77c: the user opened the Large events page at at. Never moved back.
UPDATE users SET seen_large_events = GREATEST(seen_large_events, sqlc.arg(at)::timestamptz)
WHERE id = sqlc.arg(id)::bigint AND status <> 'deleted';

-- name: NewLargeEventStart :one
-- R77c: the start of the newest event new to the user: it started after
-- since (4 hours ago), and opened after they last opened the Large events
-- page. No row: none is new. Read on large_events_first_idx, newest first.
SELECT e.first_at FROM large_events e
WHERE e.first_at > sqlc.arg(since)::timestamptz
  AND COALESCE(e.opened_at, e.created_at) > COALESCE(
      (SELECT u.seen_large_events FROM users u WHERE u.id = sqlc.arg(user_id)::bigint), '-infinity'::timestamptz)
ORDER BY e.first_at DESC, e.id DESC
LIMIT 1;

-- name: ClearUserSubject :exec
UPDATE users SET subject = NULL WHERE id = $1;

-- name: ListUsers :many
SELECT u.id, u.subject, u.email, u.name, u.role, u.status, u.created_at, u.deactivated_at, u.kind,
       u.invited_by, i.status AS inviter_status, i.email AS inviter_email, i.name AS inviter_name,
       -- R44b: how many integrations, and how many paused for failing.
       (SELECT count(*) FROM integrations g WHERE g.owner_id = u.id) AS integrations,
       (SELECT count(*) FROM integrations g WHERE g.owner_id = u.id AND g.paused_by = 'failing') AS integrations_failing,
       -- R42c: the trusted mark, who set it and when.
       u.trusted_at, t.status AS trusted_by_status, t.email AS trusted_by_email, t.name AS trusted_by_name
FROM users u
LEFT JOIN users i ON i.id = u.invited_by
LEFT JOIN users t ON t.id = u.trusted_by
WHERE u.status <> 'deleted'
ORDER BY u.created_at, u.id;

-- name: LockActiveAdmins :many
-- Taken before any change that could remove the last active admin (R44).
SELECT id FROM users WHERE role = 'admin' AND status = 'active' ORDER BY id FOR UPDATE;

-- name: CountActiveAdmins :one
SELECT count(*) FROM users WHERE role = 'admin' AND status = 'active';

-- name: ActiveAdminIDs :many
-- Read only, for a preview; changes lock them with LockActiveAdmins.
SELECT id FROM users WHERE role = 'admin' AND status = 'active' ORDER BY id;

-- name: InviteTree :many
-- A user and everyone they invited, recursively, through deactivated people
-- and deleted placeholders (R42, R42a). Each user has one inviter, so the
-- only cycle (an admin re-inviting the person who invited them) runs through
-- the root, which the recursion skips (ADR 0008 §1). Parents come before
-- their children; siblings by date joined.
WITH RECURSIVE tree AS (
    SELECT u.id, ARRAY[u.created_at] AS sort_path, ARRAY[u.id] AS id_path
    FROM users u WHERE u.id = sqlc.arg(root)::bigint
    UNION ALL
    SELECT c.id, t.sort_path || c.created_at, t.id_path || c.id
    FROM users c JOIN tree t ON c.invited_by = t.id
    WHERE c.id <> sqlc.arg(root)::bigint
)
SELECT u.id, u.invited_by, u.subject, u.email, u.name, u.role, u.status, u.kind,
       u.created_at, u.trusted_at,
       -- Unused invitations that still work (ADR 0008 §3).
       (SELECT count(*) FROM invitations i
        WHERE i.invited_by = u.id AND i.status = 'pending' AND i.expires_at > sqlc.arg(now)::timestamptz) AS invitations
FROM tree t JOIN users u ON u.id = t.id
ORDER BY t.sort_path, t.id_path;

-- name: LockUsers :exec
-- An invite tree's rows, before it's checked and changed (ADR 0008 §5).
-- Inserting a user or invitation that points at a locked row waits.
SELECT id FROM users WHERE id = ANY(sqlc.arg(ids)::bigint[]) ORDER BY id FOR UPDATE;

-- name: CountLiveInvitationsBy :one
SELECT count(*) FROM invitations
WHERE invited_by = ANY(sqlc.arg(ids)::bigint[]) AND status = 'pending' AND expires_at > sqlc.arg(now)::timestamptz;

-- name: SetUserTrusted :execrows
-- R42c: marks or unmarks a user, recording who marked them and when.
UPDATE users SET trusted_at = CASE WHEN sqlc.narg(by)::bigint IS NULL THEN NULL ELSE now() END,
    trusted_by = sqlc.narg(by)::bigint
WHERE id = sqlc.arg(id) AND status <> 'deleted';

-- name: CreateTreeDeactivation :one
INSERT INTO tree_deactivations (root_id, actor_id, reason, invitations_cancelled)
VALUES ($1, $2, $3, $4)
RETURNING id;

-- name: AddTreeDeactivationPeople :exec
INSERT INTO tree_deactivation_people (deactivation_id, user_id, outcome)
SELECT sqlc.arg(deactivation_id)::bigint, unnest(sqlc.arg(user_ids)::bigint[]), unnest(sqlc.arg(outcomes)::text[]);

-- name: TreeDeactivationsOf :many
-- R42d: the records that name a user (root, deactivated or spared), newest
-- first, with everyone named as they are now.
SELECT d.id, d.reason, d.invitations_cancelled, d.created_at,
       d.root_id, r.name AS root_name, r.email AS root_email, r.status AS root_status,
       a.name AS actor_name, a.email AS actor_email, a.status AS actor_status
FROM tree_deactivations d
JOIN users r ON r.id = d.root_id
JOIN users a ON a.id = d.actor_id
WHERE d.root_id = sqlc.arg(user_id)
   OR EXISTS (SELECT 1 FROM tree_deactivation_people p WHERE p.deactivation_id = d.id AND p.user_id = sqlc.arg(user_id))
ORDER BY d.created_at DESC, d.id DESC;

-- name: TreeDeactivationPeople :many
SELECT p.deactivation_id, p.user_id, p.outcome, u.name, u.email, u.status
FROM tree_deactivation_people p JOIN users u ON u.id = p.user_id
WHERE p.deactivation_id = ANY(sqlc.arg(ids)::bigint[])
ORDER BY p.deactivation_id, u.created_at, u.id;

-- name: DeactivateUsers :many
UPDATE users SET status = 'deactivated', deactivated_at = now()
WHERE id = ANY(sqlc.arg(ids)::bigint[]) AND status = 'active'
RETURNING id, subject;

-- name: ReactivateUser :execrows
UPDATE users SET status = 'active', deactivated_at = NULL WHERE id = $1 AND status = 'deactivated';

-- name: SetUserRole :execrows
UPDATE users SET role = $2 WHERE id = $1 AND status <> 'deleted';

-- name: DeleteUserAccount :exec
-- R43c: only an anonymous placeholder stays, so the invite tree stays
-- connected (owner, 2026-10-13).
UPDATE users SET status = 'deleted', deleted_at = now(), subject = NULL, email = NULL,
    email_key = NULL, name = NULL, role = 'user', deactivated_at = NULL, trusted_at = NULL, trusted_by = NULL,
    look = 'harbour'
WHERE id = $1;

-- Service accounts (R62a, ADR 0048).

-- name: CreateServiceAccount :one
INSERT INTO users (kind, subject, name, role, invited_by, credential_expires_at)
VALUES ('service', sqlc.arg(subject), sqlc.arg(name)::text, 'user', sqlc.arg(owner)::bigint, sqlc.arg(expires_at))
RETURNING *;

-- name: ServiceAccountByName :one
-- The live one (active or deactivated) with that name.
SELECT * FROM users WHERE kind = 'service' AND name = sqlc.arg(name)::text AND status <> 'deleted';

-- name: ListServiceAccounts :many
-- Every service account, revoked ones too, with its owning admin.
SELECT u.id, u.name, u.status, u.created_at, u.credential_expires_at, u.deactivated_at, u.deleted_at,
       o.id AS owner_id, o.email AS owner_email, o.status AS owner_status
FROM users u JOIN users o ON o.id = u.invited_by
WHERE u.kind = 'service'
ORDER BY u.created_at, u.id;

-- name: RekeyServiceAccount :execrows
-- A new credential: a new Authentik user (so a new subject) and expiry.
UPDATE users SET subject = sqlc.arg(subject), credential_expires_at = sqlc.arg(expires_at)
WHERE id = sqlc.arg(id) AND kind = 'service' AND status = 'active';

-- name: RevokeServiceAccount :execrows
UPDATE users SET status = 'deleted', deleted_at = now(), subject = NULL, deactivated_at = NULL
WHERE id = sqlc.arg(id) AND kind = 'service' AND status <> 'deleted';

-- name: RevokeServiceAccountsOf :many
-- An owner deleting their account takes their service accounts with it.
UPDATE users s SET status = 'deleted', deleted_at = now(), deactivated_at = NULL, subject = NULL
FROM (SELECT id, subject FROM users WHERE kind = 'service' AND invited_by = sqlc.arg(owner)::bigint AND status <> 'deleted' FOR UPDATE) old
WHERE s.id = old.id
RETURNING s.id, old.subject;

-- name: ServiceAccountIDsOf :many
-- The live service accounts the given admins own (ADR 0064): their live
-- streams close with their owner's deactivation or demotion.
SELECT id FROM users
WHERE kind = 'service' AND invited_by = ANY(sqlc.arg(owners)::bigint[]) AND status <> 'deleted'
ORDER BY id;

-- name: ScrubInvitationsTo :exec
-- The invitation that enrolled a deleted user names them: forget the address.
UPDATE invitations SET email = NULL, email_key = NULL WHERE used_by = $1;

-- name: CreateSession :exec
INSERT INTO sessions (token_hash, user_id, expires_at, id_token) VALUES ($1, $2, $3, $4);

-- name: SessionUser :one
SELECT u.*, s.last_used_at AS session_used_at
FROM sessions s JOIN users u ON u.id = s.user_id
WHERE s.token_hash = $1 AND s.expires_at > now() AND u.status = 'active';

-- name: TouchSession :exec
UPDATE sessions SET last_used_at = now(), expires_at = $2 WHERE token_hash = $1;

-- name: DeleteSession :many
-- Signing out (R40b): the session's ID token, for Authentik's end-session
-- endpoint. No row when the session had already gone.
DELETE FROM sessions WHERE token_hash = $1 RETURNING id_token;

-- name: DeleteUserSessions :exec
DELETE FROM sessions WHERE user_id = ANY(sqlc.arg(ids)::bigint[]);

-- name: DeleteExpiredSessions :exec
DELETE FROM sessions WHERE expires_at <= now();

-- name: UserSessionIDTokens :many
-- R92d: a user's browser sessions with the ID token each signed in with,
-- whose sid says which Authentik session it came from.
SELECT token_hash, id_token FROM sessions WHERE user_id = $1;

-- name: DeleteSessionsByHash :execrows
DELETE FROM sessions WHERE token_hash = ANY(sqlc.arg(hashes)::bytea[]);

-- name: DirectoryPeople :many
-- R92e: the Authentik users of everyone with an account (not service
-- accounts), who belong in the pagerarchive-users group.
SELECT subject::text FROM users
WHERE subject IS NOT NULL AND status <> 'deleted' AND kind = 'person'
ORDER BY id;

-- name: CreateInvitation :one
INSERT INTO invitations (email, email_key, invited_by, first_admin, reactivates, expires_at)
VALUES ($1, $2, $3, $4, $5, $6)
RETURNING *;

-- name: SetInvitationAuthentikID :exec
UPDATE invitations SET authentik_id = $2 WHERE id = $1;

-- name: InvitationByID :one
SELECT * FROM invitations WHERE id = $1;

-- name: LockInvitation :one
SELECT * FROM invitations WHERE id = $1 FOR UPDATE;

-- name: ResendInvitation :exec
-- R43d: the same invitation, with a new link and a new 7 days.
UPDATE invitations SET authentik_id = $2, expires_at = $3, resent_at = now(), link_lost_at = NULL, cleared_at = NULL
WHERE id = $1 AND status = 'pending';

-- name: InvitationsToCheck :many
-- Waiting invitations whose links the app checks against Authentik (ADR 0021).
SELECT id, email_key, authentik_id FROM invitations
WHERE status = 'pending' AND expires_at > now() AND authentik_id IS NOT NULL AND link_lost_at IS NULL AND email_key IS NOT NULL
ORDER BY id;

-- name: MarkInvitationLinkLost :execrows
-- Only if nothing changed it since it was checked (a resend gives a new link).
UPDATE invitations SET link_lost_at = now()
WHERE id = $1 AND authentik_id = $2 AND status = 'pending' AND link_lost_at IS NULL;

-- name: InvitationsToClear :many
-- Used, cancelled or expired invitations whose unfinished Authentik user,
-- if an enrolment left one, the app hasn't yet removed (ADR 0021).
SELECT id, email_key FROM invitations
WHERE cleared_at IS NULL AND email_key IS NOT NULL AND NOT first_admin
  AND (status <> 'pending' OR expires_at <= now())
ORDER BY id;

-- name: MarkInvitationCleared :exec
-- Only while it still can't be enrolled with: a resend makes it waiting again.
UPDATE invitations SET cleared_at = now()
WHERE id = $1 AND (status <> 'pending' OR expires_at <= now());

-- name: PendingInvitationTo :one
SELECT i.*, u.email AS inviter_email, u.name AS inviter_name
FROM invitations i LEFT JOIN users u ON u.id = i.invited_by
WHERE i.email_key = $1 AND i.status = 'pending' AND i.expires_at > now()
LIMIT 1;

-- name: UseInvitation :execrows
UPDATE invitations SET status = 'used', used_by = $2, used_at = now()
WHERE id = $1 AND status = 'pending';

-- name: CancelInvitation :one
UPDATE invitations SET status = 'cancelled', cancelled_at = now()
WHERE id = $1 AND status = 'pending'
RETURNING authentik_id;

-- name: CancelInvitationsBy :many
-- R43b, R43c: a deactivated or deleted user's unused invitations.
UPDATE invitations SET status = 'cancelled', cancelled_at = now()
WHERE invited_by = ANY(sqlc.arg(ids)::bigint[]) AND status = 'pending'
RETURNING authentik_id;

-- name: CancelPendingInvitationsTo :many
-- Expired or replaced invitations to one address.
UPDATE invitations SET status = 'cancelled', cancelled_at = now()
WHERE email_key = $1 AND status = 'pending'
RETURNING authentik_id;

-- name: CancelFirstAdminInvitations :many
UPDATE invitations SET status = 'cancelled', cancelled_at = now()
WHERE first_admin AND status = 'pending'
RETURNING authentik_id;

-- name: ListInvitations :many
-- One inviter's invitations, or every one (inviter NULL), newest first.
SELECT i.id, i.email, i.status, i.created_at, i.expires_at, i.used_at, i.cancelled_at, i.resent_at, i.link_lost_at,
       i.first_admin, i.reactivates, i.invited_by, u.email AS inviter_email, u.name AS inviter_name, u.status AS inviter_status
FROM invitations i LEFT JOIN users u ON u.id = i.invited_by
WHERE (sqlc.narg(inviter)::bigint IS NULL OR i.invited_by = sqlc.narg(inviter)::bigint)
  AND i.email IS NOT NULL
ORDER BY i.created_at DESC, i.id DESC
LIMIT 200;

-- name: DeleteMessagesBefore :one
-- R45: one batch of messages older than the cut-off. Receptions go with them
-- (cascade); jobs and locations are columns of the message (section 14).
-- R82a: so do their places in albums, with their notes; the albums they
-- leave are marked, for FinishRetentionAlbums. The statement sees the album
-- rows as they were before it, so it finds them though the cascade removes them.
WITH gone AS (
    DELETE FROM messages
    WHERE id IN (SELECT id FROM messages WHERE sent_at < sqlc.arg(cutoff)::timestamptz LIMIT sqlc.arg(batch)::int)
    RETURNING id
), touched AS (
    UPDATE albums SET retention_touched = true
    WHERE NOT retention_touched AND id IN (SELECT am.album_id FROM album_messages am JOIN gone ON gone.id = am.message_id)
)
SELECT count(*)::bigint FROM gone;

-- name: DeleteEmptiedAlbums :execrows
-- R82a: an album retention left with no messages goes, unless it has a description.
DELETE FROM albums a
WHERE a.retention_touched AND a.description IS NULL
  AND NOT EXISTS (SELECT 1 FROM album_messages am WHERE am.album_id = a.id);

-- name: FinishRetentionAlbums :one
-- R82a: one kept, empty, for its description says its messages passed the
-- retention period (emptied_at). Returns how many were kept that way.
WITH done AS (
    UPDATE albums a SET retention_touched = false,
        emptied_at = CASE WHEN NOT EXISTS (SELECT 1 FROM album_messages am WHERE am.album_id = a.id)
                          THEN COALESCE(a.emptied_at, sqlc.arg(now)::timestamptz) ELSE a.emptied_at END
    WHERE a.retention_touched
    RETURNING NOT EXISTS (SELECT 1 FROM album_messages am WHERE am.album_id = a.id) AS kept
)
SELECT count(*)::bigint FROM done WHERE kept;

-- name: MessagesForRedaction :many
SELECT id, capcode, text FROM messages
WHERE id > sqlc.arg(after_id)::bigint
ORDER BY id
LIMIT sqlc.arg(batch)::int;

-- name: UpdateRedactedText :exec
-- P1: retroactive redaction replaces the text and its dedup hash, and
-- re-parses the message in the same transaction, so parsed fields follow (R45a).
UPDATE messages SET text = $2, dedup_key = $3 WHERE id = $1;

-- name: ReceptionVariantsBetween :many
-- P1, R19a: the copies with their own text (near duplicates) of the
-- messages a retroactive redaction batch checked, after after_id up to
-- last_id. An empty client_id is a copy from an import file.
SELECT r.message_id, r.client_id, r.received_at, r.text::text AS text
FROM receptions r
WHERE r.message_id > sqlc.arg(after_id)::bigint AND r.message_id <= sqlc.arg(last_id)::bigint AND r.text IS NOT NULL
UNION ALL
SELECT i.message_id, '', i.received_at, i.text::text
FROM import_receptions i
WHERE i.message_id > sqlc.arg(after_id)::bigint AND i.message_id <= sqlc.arg(last_id)::bigint AND i.text IS NOT NULL
ORDER BY message_id;

-- name: RedactReceptionVariant :exec
-- P1, R45a: a copy's own text, as the rules now redact it; none when that's
-- now its message's text.
UPDATE receptions r SET text = NULLIF(sqlc.arg(new_text)::text, (SELECT m.text FROM messages m WHERE m.id = r.message_id))
WHERE r.message_id = sqlc.arg(message_id) AND r.client_id = sqlc.arg(client_id) AND r.received_at = sqlc.arg(received_at)
  AND r.text = sqlc.arg(old_text)::text;

-- name: RedactImportVariant :exec
-- As RedactReceptionVariant, for a copy from an import file.
UPDATE import_receptions i SET text = NULLIF(sqlc.arg(new_text)::text, (SELECT m.text FROM messages m WHERE m.id = i.message_id))
WHERE i.message_id = sqlc.arg(message_id) AND i.received_at = sqlc.arg(received_at) AND i.text = sqlc.arg(old_text)::text;

-- name: DedupReportVariants :many
-- R19b: the near duplicates kept as copies with their own text, of the
-- messages sent since a time, with their messages' text, for the
-- dedup-report to count. Neither text leaves the command (P1).
SELECT m.capcode, m.text AS message_text, m.priority, m.heartbeat, r.text::text AS variant_text
FROM receptions r
JOIN messages m ON m.id = r.message_id
WHERE m.sent_at >= sqlc.arg(since)::timestamptz AND r.text IS NOT NULL
UNION ALL
SELECT m.capcode, m.text, m.priority, m.heartbeat, i.text::text
FROM import_receptions i
JOIN messages m ON m.id = i.message_id
WHERE m.sent_at >= sqlc.arg(since)::timestamptz AND i.text IS NOT NULL;

-- name: DedupReportCloseMessages :many
-- R19b: pairs of messages to one capcode sent within 10 s of each other
-- since a time: pages R19a kept apart, for the dedup-report to measure how
-- far apart they were. one_receiver says a client has a copy of both: by
-- R19a its second copy is another transmission, never merged as near.
-- Neither text leaves the command (P1).
SELECT a.text AS first_text, b.text AS second_text, a.job_number AS first_job, b.job_number AS second_job,
       EXISTS (SELECT 1 FROM receptions ra JOIN receptions rb ON rb.client_id = ra.client_id
               WHERE ra.message_id = a.id AND rb.message_id = b.id) AS one_receiver
FROM messages a
JOIN messages b ON b.capcode = a.capcode AND b.id <> a.id
 AND b.sent_at BETWEEN a.sent_at AND a.sent_at + interval '10 seconds'
 AND (b.sent_at > a.sent_at OR b.id > a.id)
WHERE a.sent_at >= sqlc.arg(since)::timestamptz;

-- name: DedupReportHeardBy :many
-- R19b, measuring voting (ADR 0050): how many messages sent since a time
-- each number of clients heard. Counts only.
SELECT h.clients::int AS clients, count(*)::int AS messages
FROM (
  SELECT count(DISTINCT r.client_id) AS clients
  FROM messages m
  JOIN receptions r ON r.message_id = m.id
  WHERE m.sent_at >= sqlc.arg(since)::timestamptz
  GROUP BY m.id
) h
GROUP BY h.clients
ORDER BY h.clients;

-- name: DedupReportClientCopies :many
-- R19b: how many of the messages sent since a time each client heard, to
-- number the receivers by it. Client IDs never leave the command.
SELECT r.client_id, count(DISTINCT r.message_id)::int AS copies
FROM receptions r
JOIN messages m ON m.id = r.message_id
WHERE m.sent_at >= sqlc.arg(since)::timestamptz
GROUP BY r.client_id;

-- name: DedupReportCopies :many
-- R19b: the messages sent since a time that three or more clients heard,
-- a batch at a time after (after_sent, after_id), with each reception's
-- own text (NULL: the message's). Neither text leaves the command (P1).
WITH batch AS (
  SELECT m.id
  FROM messages m
  WHERE m.sent_at >= sqlc.arg(since)::timestamptz
    AND (m.sent_at, m.id) > (sqlc.arg(after_sent)::timestamptz, sqlc.arg(after_id)::bigint)
    AND (SELECT count(DISTINCT r.client_id) FROM receptions r WHERE r.message_id = m.id) >= 3
  ORDER BY m.sent_at, m.id
  LIMIT sqlc.arg(batch)::int
)
SELECT m.id, m.sent_at, m.capcode, m.text AS message_text, m.heartbeat, r.client_id, r.text AS copy_text
FROM batch b
JOIN messages m ON m.id = b.id
JOIN receptions r ON r.message_id = m.id
ORDER BY m.sent_at, m.id, r.client_id, r.received_at;

-- name: MessagesByIDs :many
-- As MessagesToReparse, for the given messages: one whose text changed while it was re-parsed.
SELECT m.id, m.capcode, m.text, m.priority, m.heartbeat, m.sent_at,
       EXISTS (SELECT 1 FROM large_event_messages lem WHERE lem.message_id = m.id) AS in_event,
       EXISTS (SELECT 1 FROM receptions r WHERE r.message_id = m.id) AS live
FROM messages m
WHERE m.id = ANY(sqlc.arg(ids)::bigint[])
ORDER BY m.id;

-- name: MessagesToRedactLocked :many
-- P1, R45a: the pages of a batch whose text the rules change, locked until
-- the batch commits, with what their re-parse needs (as MessagesByIDs).
SELECT m.id, m.capcode, m.text, m.priority, m.heartbeat, m.sent_at,
       EXISTS (SELECT 1 FROM large_event_messages lem WHERE lem.message_id = m.id) AS in_event,
       EXISTS (SELECT 1 FROM receptions r WHERE r.message_id = m.id) AS live
FROM messages m
WHERE m.id = ANY(sqlc.arg(ids)::bigint[])
ORDER BY m.id
FOR NO KEY UPDATE OF m;

-- name: CountMessagesToRedact :one
-- R45a: the pages a retroactive redaction run checks, counted when it starts.
SELECT count(*) FROM messages;

-- name: GetRedactionRun :one
-- R45a (ADR 0044): retroactive redaction's run, the latest; there's at most one.
SELECT id, state, reason, rules_hash, total, done, redacted, after_id, pages_done, source_after, sources_done, epoch,
       started_at, changed_at, finished_at FROM redaction_runs;

-- name: LockRedactionRun :one
-- As GetRedactionRun, locked until the transaction ends: a batch's end, an
-- admin's change or the nightly run's start, one at a time.
SELECT id, state, reason, rules_hash, total, done, redacted, after_id, pages_done, source_after, sources_done, epoch,
       started_at, changed_at, finished_at FROM redaction_runs FOR UPDATE;

-- name: DeleteRedactionRuns :exec
-- Before a new run: the last one, with its days, goes.
DELETE FROM redaction_runs;

-- name: CreateRedactionRun :one
INSERT INTO redaction_runs (state, reason, rules_hash, total) VALUES ('running', $1, $2, $3) RETURNING id;

-- name: RestartRedactionRun :exec
-- From the beginning again (Start again, the rules changed, or the nightly
-- run starting a stopped one): its days go with it.
UPDATE redaction_runs SET state = sqlc.arg(state)::text, reason = sqlc.arg(reason)::text, rules_hash = sqlc.arg(rules_hash)::text,
    total = sqlc.arg(total)::bigint, done = 0, redacted = 0, after_id = 0, pages_done = false, source_after = '', sources_done = false,
    epoch = epoch + 1, started_at = now(), changed_at = now(), finished_at = NULL
WHERE id = sqlc.arg(id)::bigint;

-- name: SetRedactionRunState :exec
UPDATE redaction_runs SET state = sqlc.arg(state)::text, changed_at = now() WHERE id = sqlc.arg(id)::bigint;

-- name: AdvanceRedactionRun :exec
-- Where the walk over the pages has got: written with the batch it ends.
UPDATE redaction_runs SET after_id = sqlc.arg(after_id)::bigint, done = done + sqlc.arg(checked)::bigint,
    redacted = redacted + sqlc.arg(changed)::bigint, pages_done = sqlc.arg(pages_done)::bool
WHERE id = sqlc.arg(id)::bigint;

-- name: AdvanceRedactionRunSources :exec
-- Where the walk over the imported source IDs has got: written with the batch it ends.
UPDATE redaction_runs SET source_after = sqlc.arg(source_after)::text, sources_done = sqlc.arg(sources_done)::bool
WHERE id = sqlc.arg(id)::bigint;

-- name: FinishRedactionRun :exec
-- Pages stored while it ran are checked by it too, so its total is then
-- what it did.
UPDATE redaction_runs SET state = 'finished', changed_at = now(), finished_at = now(), total = GREATEST(total, done)
WHERE id = $1;

-- name: AddRedactionRunDay :exec
INSERT INTO redaction_run_days (run_id, day, from_at, to_at) VALUES ($1, $2, $3, $4)
ON CONFLICT (run_id, day) DO UPDATE SET from_at = LEAST(redaction_run_days.from_at, EXCLUDED.from_at),
    to_at = GREATEST(redaction_run_days.to_at, EXCLUDED.to_at);

-- name: RedactionRunDays :many
SELECT from_at, to_at FROM redaction_run_days WHERE run_id = $1 ORDER BY day;

-- name: DeleteRedactionRunDays :exec
DELETE FROM redaction_run_days WHERE run_id = $1;

-- name: NotifyRedaction :exec
-- Wakes the API's retroactive redaction worker (R45a).
SELECT pg_notify('pagerarchive_redaction', '');

-- name: CapcodeReport :many
-- R38: Emergency messages to one capcode in a date range, by event type.
-- Heartbeats are excluded (R35b).
SELECT event_type, count(*) AS messages
FROM messages
WHERE capcode = sqlc.arg(capcode)::text
  AND priority = 'Emergency'
  AND NOT heartbeat
  AND sent_at >= sqlc.arg(sent_from)::timestamptz
  AND sent_at < sqlc.arg(sent_to)::timestamptz
GROUP BY event_type
ORDER BY event_type NULLS LAST;

-- name: AliasReport :many
-- R38 for an alias: Emergency messages to every capcode the aliases cover
-- (the pages that resolved to them, R27; for a pattern, each capcode it
-- matches), in a date range, by event type. Heartbeats are excluded (R35b).
SELECT event_type, count(*) AS messages
FROM messages
WHERE alias_id = ANY(sqlc.arg(alias_ids)::bigint[])
  AND priority = 'Emergency'
  AND NOT heartbeat
  AND sent_at >= sqlc.arg(sent_from)::timestamptz
  AND sent_at < sqlc.arg(sent_to)::timestamptz
GROUP BY event_type
ORDER BY event_type NULLS LAST;

-- name: AliasesNamed :many
-- R38, R27b: the aliases with this name, ignoring case (names shared from
-- before names were unique, migration 00024, are all reported).
SELECT id, name, pattern FROM aliases
WHERE lower(name) = lower(sqlc.arg(name)::text)
ORDER BY pattern;

-- Integrations (R47-R51c, ADR 0006).

-- name: CreateIntegration :one
INSERT INTO integrations (uid, owner_id, name, kind, content, config, secrets, filter, large_events)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
RETURNING *;

-- name: UpdateIntegration :exec
UPDATE integrations SET name = $2, content = $3, config = $4, secrets = $5, filter = $6, large_events = $7, updated_at = now()
WHERE id = $1;

-- name: IntegrationByID :one
SELECT i.*, u.role AS owner_role, u.status AS owner_status
FROM integrations i JOIN users u ON u.id = i.owner_id
WHERE i.id = $1;

-- name: IntegrationsByOwner :many
SELECT * FROM integrations WHERE owner_id = $1 ORDER BY created_at, id;

-- name: CountIntegrationsByOwner :one
SELECT count(*) FROM integrations WHERE owner_id = $1;

-- name: AdminIntegrationsOfUser :many
-- R44b: one user's integrations as admins see them: that they exist,
-- never what they send or where (R47).
SELECT id, name, kind, status, paused_by, last_delivered_at, created_at
FROM integrations WHERE owner_id = $1 ORDER BY created_at, id;

-- name: DeleteIntegrationsByOwner :exec
-- R43c: a deleted account's integrations go with it.
DELETE FROM integrations WHERE owner_id = $1;

-- name: DeleteIntegration :exec
DELETE FROM integrations WHERE id = $1;

-- name: IntegrationIDsByOwner :many
SELECT id FROM integrations WHERE owner_id = $1;

-- name: AllIntegrationSecrets :many
-- Key rotation: every encrypted blob.
SELECT id, uid, secrets FROM integrations WHERE secrets IS NOT NULL;

-- name: SetIntegrationSecrets :exec
UPDATE integrations SET secrets = $2 WHERE id = $1;

-- name: ClearIntegrationCapcodes :exec
DELETE FROM integration_capcodes WHERE integration_id = $1;

-- name: AddIntegrationCapcodes :exec
INSERT INTO integration_capcodes (integration_id, capcode)
SELECT sqlc.arg(id)::bigint, unnest(sqlc.arg(capcodes)::text[]);

-- name: ClearIntegrationAliases :exec
DELETE FROM integration_aliases WHERE integration_id = $1;

-- name: AddIntegrationAliases :exec
INSERT INTO integration_aliases (integration_id, alias_id)
SELECT sqlc.arg(id)::bigint, unnest(sqlc.arg(alias_ids)::bigint[]);

-- name: IntegrationCapcodes :many
SELECT capcode FROM integration_capcodes WHERE integration_id = $1 ORDER BY capcode;

-- name: IntegrationAliases :many
SELECT a.id, a.pattern, a.name
FROM integration_aliases ia JOIN aliases a ON a.id = ia.alias_id
WHERE ia.integration_id = $1
ORDER BY a.name, a.pattern;

-- name: ExistingAliasIDs :many
SELECT id FROM aliases WHERE id = ANY(sqlc.arg(ids)::bigint[]);

-- name: SearchAliases :many
-- R48: aliases whose name or capcode/pattern contains what was typed.
SELECT id, pattern, name FROM aliases
WHERE strpos(lower(name), lower(sqlc.arg(q)::text)) > 0 OR strpos(pattern, sqlc.arg(q)::text) > 0
ORDER BY lower(name), pattern
LIMIT 20;

-- name: SearchAliasNames :many
-- R33a: every alias name, for the search box's suggestions. The browser asks
-- once and matches what's typed itself, so no keystroke reaches the database.
SELECT DISTINCT name FROM aliases ORDER BY name;

-- name: SearchAgencies :many
-- R33a: every template agency, for the search box's suggestions.
SELECT DISTINCT agency FROM templates ORDER BY agency;

-- name: SearchCallSigns :many
-- R33a: every call sign, for the search box's suggestions. The call signs
-- are few and the messages many, so each distinct one is found with one
-- step down messages_call_sign_idx (a loose index scan), not by reading
-- every message.
WITH RECURSIVE c AS (
    (SELECT m.call_sign AS cs FROM messages m WHERE m.call_sign IS NOT NULL ORDER BY m.call_sign LIMIT 1)
    UNION ALL
    SELECT (SELECT m.call_sign FROM messages m WHERE m.call_sign > c.cs ORDER BY m.call_sign LIMIT 1)
    FROM c WHERE c.cs IS NOT NULL
)
SELECT cs::text AS call_sign FROM c
WHERE cs IS NOT NULL
ORDER BY cs;

-- name: ExactAliases :many
-- R48: the aliases of exact capcodes (zero-padded), which select them.
SELECT id, pattern_key FROM aliases WHERE pattern_key = ANY(sqlc.arg(capcodes)::text[]);

-- name: CapcodeAliasCandidates :many
-- R48: every alias covering each capcode, to name the one its pages show.
SELECT c.capcode::text AS capcode, a.id, a.pattern, a.name
FROM unnest(sqlc.arg(capcodes)::text[]) AS c(capcode)
JOIN aliases a ON c.capcode LIKE a.pattern;

-- name: MatchingIntegrations :many
-- Active integrations of active owners whose selection covers a stored page.
SELECT i.id, i.uid, i.kind, i.filter, u.role AS owner_role
FROM integrations i JOIN users u ON u.id = i.owner_id
WHERE i.status = 'active' AND u.status = 'active' AND NOT i.large_events
  AND (EXISTS (SELECT 1 FROM integration_capcodes c WHERE c.integration_id = i.id AND c.capcode = sqlc.arg(capcode)::text)
       OR (sqlc.narg(alias_id)::bigint IS NOT NULL
           AND EXISTS (SELECT 1 FROM integration_aliases a WHERE a.integration_id = i.id AND a.alias_id = sqlc.narg(alias_id)::bigint)));

-- name: InsertDelivery :exec
-- R51b: at most one row per page per integration, whatever the code path.
INSERT INTO deliveries (integration_id, message_id, status, next_attempt_at)
VALUES ($1, $2, $3, $4)
ON CONFLICT DO NOTHING;

-- name: DueDeliveries :many
SELECT integration_id, message_id, attempts, event_id
FROM deliveries
WHERE status = 'pending' AND next_attempt_at <= sqlc.arg(now)::timestamptz
ORDER BY next_attempt_at, message_id
LIMIT 500;

-- name: NextDeliveryDue :one
SELECT min(next_attempt_at)::timestamptz FROM deliveries WHERE status = 'pending';

-- name: DeliveryByKey :one
SELECT * FROM deliveries WHERE integration_id = $1 AND message_id = $2;

-- name: FinishDelivery :exec
-- A delivery leaves the queue: delivered, failed, too_old or cancelled.
UPDATE deliveries SET status = sqlc.arg(status)::text, attempts = sqlc.arg(attempts)::int,
    next_attempt_at = NULL, last_result = sqlc.narg(last_result), last_error = sqlc.narg(last_error),
    delivered_at = CASE WHEN sqlc.arg(status)::text = 'delivered' THEN sqlc.arg(at)::timestamptz END,
    updated_at = sqlc.arg(at)::timestamptz
WHERE integration_id = sqlc.arg(integration_id) AND message_id = sqlc.arg(message_id) AND status = 'pending';

-- name: RetryDelivery :exec
UPDATE deliveries SET attempts = sqlc.arg(attempts)::int, next_attempt_at = sqlc.arg(next_attempt_at)::timestamptz,
    last_result = sqlc.narg(last_result), last_error = sqlc.narg(last_error), updated_at = sqlc.arg(at)::timestamptz
WHERE integration_id = sqlc.arg(integration_id) AND message_id = sqlc.arg(message_id) AND status = 'pending';

-- name: CancelPendingDeliveries :execrows
UPDATE deliveries SET status = 'cancelled', next_attempt_at = NULL, updated_at = now()
WHERE integration_id = ANY(sqlc.arg(ids)::bigint[]) AND status = 'pending';

-- name: CancelPendingDeliveriesOfOwners :execrows
-- R51: deactivating a user stops their integrations.
UPDATE deliveries d SET status = 'cancelled', next_attempt_at = NULL, updated_at = now()
FROM integrations i
WHERE i.id = d.integration_id AND i.owner_id = ANY(sqlc.arg(owner_ids)::bigint[]) AND d.status = 'pending';

-- name: IntegrationDelivered :exec
UPDATE integrations SET failed_pages = 0, last_delivered_at = sqlc.arg(at)::timestamptz WHERE id = sqlc.arg(id);

-- name: IntegrationPageFailed :one
-- One more page in a row that wasn't delivered (ADR 0006 §3).
UPDATE integrations SET failed_pages = failed_pages + 1, last_error = sqlc.arg(error)::text, last_error_at = sqlc.arg(at)::timestamptz
WHERE id = sqlc.arg(id)
RETURNING failed_pages, status;

-- name: IntegrationAttemptFailed :exec
UPDATE integrations SET last_error = sqlc.arg(error)::text, last_error_at = sqlc.arg(at)::timestamptz WHERE id = sqlc.arg(id);

-- name: PauseIntegration :execrows
UPDATE integrations SET status = 'paused', paused_by = sqlc.arg(paused_by)::text, paused_at = sqlc.arg(at)::timestamptz
WHERE id = sqlc.arg(id) AND status = 'active';

-- name: ResumeIntegration :execrows
UPDATE integrations SET status = 'active', paused_by = NULL, paused_at = NULL, failed_pages = 0
WHERE id = $1 AND status = 'paused';

-- name: RecentDeliveries :many
SELECT d.message_id, d.status, d.attempts, d.last_result, d.last_error, d.delivered_at, d.created_at, d.updated_at,
       m.sent_at, m.capcode, d.event_id
FROM deliveries d JOIN messages m ON m.id = d.message_id
WHERE d.integration_id = $1
ORDER BY d.created_at DESC, d.message_id DESC
LIMIT 100;

-- name: PruneDeliveries :execrows
-- Delivery records are kept for 30 days (ADR 0006 §1).
DELETE FROM deliveries WHERE status <> 'pending' AND created_at < sqlc.arg(before)::timestamptz;

-- Metrics (R52).

-- name: CountFlagged :one
SELECT (SELECT count(*) FROM messages WHERE parse_failed)::bigint AS parse_failed,
       (SELECT count(*) FROM messages WHERE address_unsplit)::bigint AS address_unsplit,
       (SELECT count(*) FROM messages WHERE location_mismatch)::bigint AS location_mismatch;

-- name: CountIntegrationsByStatus :many
SELECT status, count(*) AS n FROM integrations GROUP BY status;

-- Aliases in the browser: history and requests (R53-R58, ADR 0007).

-- name: AliasForUpdate :one
-- Locks an alias for a change, with its template's name for history.
SELECT a.id, a.pattern, a.pattern_key, a.name, a.template_id, a.ignored, t.name AS template_name
FROM aliases a
LEFT JOIN templates t ON t.id = a.template_id
WHERE a.id = $1
FOR UPDATE OF a;

-- name: AliasIDByKey :one
SELECT id FROM aliases WHERE pattern_key = sqlc.arg(pattern_key)::text;

-- name: SetAlias :exec
-- A renamed alias is no longer a name duplicate (R27b, migration 00024).
UPDATE aliases SET pattern = $2, name = $3, template_id = $4, ignored = $5,
    name_duplicate = name_duplicate AND name = $3
WHERE id = $1;

-- name: NameDuplicateAliases :many
-- R27b: aliases whose names match another's, ignoring letter case, from
-- before names were unique (migration 00024), in groups, oldest first.
SELECT id, pattern, name, lower(name) AS name_key FROM aliases a
WHERE EXISTS (SELECT 1 FROM aliases o WHERE o.id <> a.id AND lower(o.name) = lower(a.name))
ORDER BY lower(name), id;

-- name: SettleNameDuplicates :exec
-- R27b: after an alias is renamed or deleted, a group left with no alias
-- under the unique index (all marked name_duplicate) puts its oldest back
-- under it.
UPDATE aliases a SET name_duplicate = false
WHERE a.name_duplicate
  AND a.id = (SELECT min(o.id) FROM aliases o WHERE lower(o.name) = lower(a.name))
  AND NOT EXISTS (SELECT 1 FROM aliases o WHERE lower(o.name) = lower(a.name) AND NOT o.name_duplicate);

-- name: AliasNamesIgnoringCase :many
-- R27b, the import: every alias whose name is one of these, ignoring letter
-- case.
SELECT id, pattern, name, lower(name)::text AS name_key FROM aliases
WHERE lower(name) = ANY(SELECT lower(n) FROM unnest(sqlc.arg(names)::text[]) AS n)
ORDER BY id;

-- name: TemplateByID :one
SELECT id, name, agency, icon_sha256, colour, agency_profile FROM templates WHERE id = $1;

-- name: InsertAliasChange :one
INSERT INTO alias_changes (alias_id, pattern_key, alias_name, action, changes, source, made_by, requested_by, request_id)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
RETURNING id;

-- name: LatestAliasChange :one
SELECT coalesce(max(id), 0)::bigint FROM alias_changes WHERE alias_id = $1;

-- name: AliasHistory :many
-- R57: an alias's changes, and those of deleted aliases that had its
-- capcode or pattern (owner, 2026-10-16), newest first. For a capcode with
-- no alias, alias_id is NULL. Admins only (owner, 2026-10-16).
SELECT c.id, c.alias_id, c.pattern_key, c.alias_name, c.action, c.changes, c.source, c.at, c.request_id,
       m.name AS made_by_name, m.email AS made_by_email, m.status AS made_by_status,
       r.name AS requested_by_name, r.email AS requested_by_email, r.status AS requested_by_status
FROM alias_changes c
LEFT JOIN users m ON m.id = c.made_by
LEFT JOIN users r ON r.id = c.requested_by
WHERE c.alias_id = sqlc.narg(alias_id)::bigint
   OR c.alias_id IN (SELECT d.alias_id FROM alias_changes d
                     WHERE d.action = 'deleted' AND d.pattern_key = sqlc.arg(pattern_key)::text)
ORDER BY c.id DESC
LIMIT 200;

-- name: CloseRequestsOfAlias :execrows
-- R55: deleting an alias closes its waiting requests.
UPDATE alias_requests SET status = 'alias_deleted', closed_at = now(), updated_at = now()
WHERE alias_id = $1 AND status = 'waiting';

-- name: CountIntegrationsSelectingAlias :one
SELECT count(*) FROM integration_aliases WHERE alias_id = $1;

-- name: SelectCapcodeInsteadOfAlias :exec
-- Q4 (owner, 2026-10-16): integrations that selected a deleted one-capcode
-- alias select its capcode instead. The alias's rows then go by cascade.
INSERT INTO integration_capcodes (integration_id, capcode)
SELECT integration_id, sqlc.arg(capcode)::text FROM integration_aliases WHERE alias_id = sqlc.arg(alias_id)
ON CONFLICT DO NOTHING;

-- name: CreateAliasRequest :one
INSERT INTO alias_requests (kind, requested_by, alias_id, pattern, alias_name, name, set_template, template_id, template_name, ignored, note, base_change)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)
RETURNING id;

-- name: EditAliasRequest :execrows
UPDATE alias_requests
SET name = $2, set_template = $3, template_id = $4, template_name = $5, ignored = $6, note = $7, base_change = $8, updated_at = now()
WHERE id = $1 AND status = 'waiting';

-- name: AliasRequestForUpdate :one
SELECT * FROM alias_requests WHERE id = $1 FOR UPDATE;

-- name: CloseAliasRequest :exec
UPDATE alias_requests
SET status = sqlc.arg(status)::text, reviewed_by = sqlc.narg(reviewed_by)::bigint, feedback = sqlc.narg(feedback)::text,
    alias_id = coalesce(sqlc.narg(alias_id)::bigint, alias_id), closed_at = now(), updated_at = now()
WHERE id = sqlc.arg(id) AND status = 'waiting';

-- name: WaitingRequestOf :one
-- A user's other waiting request for the same alias, or for the same
-- capcode or pattern if it asks for a new one (ADR 0007 §2).
SELECT id FROM alias_requests
WHERE requested_by = sqlc.arg(requested_by) AND status = 'waiting' AND id <> sqlc.arg(not_id)::bigint
  AND ((sqlc.narg(alias_id)::bigint IS NOT NULL AND alias_id = sqlc.narg(alias_id)::bigint)
       OR (kind = 'add' AND sqlc.narg(alias_id)::bigint IS NULL AND pattern = sqlc.arg(pattern)::text))
LIMIT 1;

-- name: CountWaitingRequestsOf :one
SELECT count(*) FROM alias_requests WHERE requested_by = $1 AND status = 'waiting';

-- name: CountWaitingRequests :one
SELECT count(*) FROM alias_requests WHERE status = 'waiting';

-- name: CountWaitingRequestsForTemplate :one
SELECT count(*) FROM alias_requests WHERE status = 'waiting' AND set_template AND template_id = $1;

-- name: WithdrawRequestsOf :execrows
-- R56: deactivating or deleting a user withdraws their waiting requests.
UPDATE alias_requests SET status = 'withdrawn', closed_at = now(), updated_at = now()
WHERE requested_by = ANY(sqlc.arg(user_ids)::bigint[]) AND status = 'waiting';

-- name: ClearRequestNotesOf :exec
-- R43c: a deleted account's notes go; its requests stay, as "deleted user".
UPDATE alias_requests SET note = NULL WHERE requested_by = $1;

-- name: ListAliasRequests :many
-- Requests with the people involved, the alias as it is now, and what's
-- needed for the marks in ADR 0007 §3. Newest first.
SELECT r.id, r.kind, r.requested_by, r.alias_id, r.pattern, r.alias_name, r.name, r.set_template, r.template_id,
       r.template_name, r.ignored, r.note, r.base_change, r.status, r.feedback, r.created_at, r.updated_at, r.closed_at,
       u.name AS requester_name, u.email AS requester_email, u.status AS requester_status,
       v.name AS reviewer_name, v.email AS reviewer_email, v.status AS reviewer_status,
       a.pattern AS cur_pattern, a.name AS cur_name, a.ignored AS cur_ignored, a.template_id AS cur_template_id,
       ct.name AS cur_template_name,
       (SELECT coalesce(max(c.id), 0) FROM alias_changes c WHERE c.alias_id = r.alias_id)::bigint AS latest_change,
       occ.id AS occupant_id, occ.name AS occupant_name
FROM alias_requests r
JOIN users u ON u.id = r.requested_by
LEFT JOIN users v ON v.id = r.reviewed_by
LEFT JOIN aliases a ON a.id = r.alias_id
LEFT JOIN templates ct ON ct.id = a.template_id
LEFT JOIN aliases occ ON r.kind = 'add' AND r.status = 'waiting' AND occ.pattern_key = r.pattern
WHERE (sqlc.narg(requested_by)::bigint IS NULL OR r.requested_by = sqlc.narg(requested_by)::bigint)
  AND (sqlc.narg(id)::bigint IS NULL OR r.id = sqlc.narg(id)::bigint)
  AND (sqlc.narg(alias_id)::bigint IS NULL OR r.alias_id = sqlc.narg(alias_id)::bigint)
  AND (sqlc.arg(which)::text = 'all' OR (sqlc.arg(which)::text = 'waiting') = (r.status = 'waiting'))
ORDER BY r.id DESC
LIMIT sqlc.arg(max_rows)::int;

-- name: AdminAliases :many
-- R53: aliases for Administration, filtered by name, capcode or pattern,
-- a page at a time after a pattern (the PowerShell module lists them all).
SELECT a.id, a.pattern, a.name, a.ignored, a.template_id, t.name AS template_name, t.colour,
       (SELECT count(*) FROM alias_requests r WHERE r.alias_id = a.id AND r.status = 'waiting')::bigint AS waiting
FROM aliases a
LEFT JOIN templates t ON t.id = a.template_id
WHERE (sqlc.arg(q)::text = '' OR strpos(lower(a.name), lower(sqlc.arg(q)::text)) > 0 OR strpos(a.pattern, sqlc.arg(q)::text) > 0)
  AND (sqlc.arg(after)::text = '' OR a.pattern COLLATE "C" > sqlc.arg(after)::text COLLATE "C")
ORDER BY a.pattern COLLATE "C"
LIMIT sqlc.arg(max_rows)::int;

-- name: ExportAliases :many
-- R58: every alias in the import format.
SELECT a.id, a.pattern, a.name, a.ignored, t.name AS template_name, t.colour
FROM aliases a
LEFT JOIN templates t ON t.id = a.template_id
ORDER BY a.pattern;

-- name: ReceptionsForMessages :many
-- R63a: each message's receive times, for a page of messages at once. An
-- empty client_id is a copy from an import file (R83b, ADR 0018). text is
-- the copy's own when it isn't the message's (R19a).
SELECT r.message_id, r.client_id, c.name AS client_name, r.received_at, r.text
FROM receptions r
JOIN clients c ON c.id = r.client_id
WHERE r.message_id = ANY(sqlc.arg(ids)::bigint[])
UNION ALL
SELECT DISTINCT i.message_id, '', 'import', i.received_at, i.text
FROM import_receptions i
WHERE i.message_id = ANY(sqlc.arg(ids)::bigint[])
ORDER BY message_id, received_at, client_id;

-- Albums (R82-R82b, R82f; ADR 0026). Every query names the album's owner,
-- so nobody else reaches an album, admins included.

-- name: CreateAlbum :one
INSERT INTO albums (owner_id, name, description) VALUES ($1, $2, $3)
RETURNING id;

-- name: MyAlbums :many
-- The signed-in user's albums, by name, with how many messages each holds.
SELECT a.id, a.name, a.description, a.created_at, a.updated_at, a.emptied_at,
       (SELECT count(*) FROM album_messages am WHERE am.album_id = a.id)::bigint AS messages
FROM albums a
WHERE a.owner_id = $1
ORDER BY lower(a.name), a.id;

-- name: MyAlbum :one
SELECT a.id, a.name, a.description, a.created_at, a.updated_at, a.emptied_at,
       (SELECT count(*) FROM album_messages am WHERE am.album_id = a.id)::bigint AS messages
FROM albums a
WHERE a.id = sqlc.arg(id) AND a.owner_id = sqlc.arg(owner_id);

-- name: UpdateAlbum :execrows
UPDATE albums SET name = sqlc.arg(name), description = sqlc.narg(description), updated_at = now()
WHERE id = sqlc.arg(id) AND owner_id = sqlc.arg(owner_id);

-- name: DeleteAlbum :execrows
DELETE FROM albums WHERE id = sqlc.arg(id) AND owner_id = sqlc.arg(owner_id);

-- name: AddToAlbum :execrows
-- A message added again keeps its place and its note. Adding one clears the
-- line that its messages had passed the retention period (R82a).
WITH album AS (
    UPDATE albums al SET emptied_at = NULL, updated_at = now()
    WHERE al.id = sqlc.arg(album_id) AND al.owner_id = sqlc.arg(owner_id)
    RETURNING al.id AS album_id
)
INSERT INTO album_messages (album_id, message_id)
SELECT album.album_id, m.id FROM album, messages m WHERE m.id = sqlc.arg(message_id)
ON CONFLICT (album_id, message_id) DO NOTHING;

-- name: SetAlbumNote :execrows
-- R82f: a message's note in one album; NULL for none.
UPDATE album_messages am SET note = sqlc.narg(note)
FROM albums a
WHERE a.id = am.album_id AND a.id = sqlc.arg(album_id) AND a.owner_id = sqlc.arg(owner_id)
  AND am.message_id = sqlc.arg(message_id);

-- name: RemoveFromAlbum :execrows
DELETE FROM album_messages am
USING albums a
WHERE a.id = am.album_id AND a.id = sqlc.arg(album_id) AND a.owner_id = sqlc.arg(owner_id)
  AND am.message_id = sqlc.arg(message_id);

-- name: AlbumNotes :many
-- The notes of these messages in one album (its owner's, checked by the caller).
SELECT message_id, note::text AS note FROM album_messages
WHERE album_id = sqlc.arg(album_id) AND message_id = ANY(sqlc.arg(ids)::bigint[]) AND note IS NOT NULL;

-- name: AlbumMessageIDs :many
-- R82: an album's pages, which a search keeps to (Store.searchWith; its
-- owner's, checked by the caller).
SELECT message_id FROM album_messages WHERE album_id = sqlc.arg(album_id);

-- name: LargeEventMessageIDs :many
-- R87c: a large event's pages, which a search keeps to (Store.searchWith).
SELECT message_id FROM large_event_messages WHERE event_id = sqlc.arg(event_id);

-- name: AlbumsHolding :many
-- Which of the signed-in user's albums hold a message, for "Add to album".
SELECT am.album_id FROM album_messages am JOIN albums a ON a.id = am.album_id
WHERE a.owner_id = sqlc.arg(owner_id) AND am.message_id = sqlc.arg(message_id)
ORDER BY am.album_id;

-- name: DeleteAlbumsOf :exec
-- R82b: deleting an account deletes its albums, notes and all.
DELETE FROM albums WHERE owner_id = $1;

-- Large events (R87-R87e; ADR 0027).

-- name: LockLargeEvents :exec
-- One page's event work at a time, to its transaction's end: two pages can't
-- both open an event, or join one as it's merged.
SELECT pg_advisory_xact_lock(4242008700);

-- name: JobEventPages :many
-- The pages of a job that count (R87: Emergency, to a capcode whose alias
-- isn't ignored (R27; owner, 2026-11-14), not a heartbeat, and heard by a
-- client: an imported page never counts, R83b), oldest first, with the event
-- each is in, if any. One row per stored message, so a copy from another
-- receiver (R19) counts once towards the job's number of Emergency pages.
-- RegroupPages counts the same pages.
SELECT m.id, m.sent_at, lem.event_id
FROM messages m
JOIN aliases a ON a.id = m.alias_id AND NOT a.ignored
LEFT JOIN large_event_messages lem ON lem.message_id = m.id
WHERE m.job_number = sqlc.arg(job_number)::text AND m.priority = 'Emergency' AND NOT m.heartbeat
  AND EXISTS (SELECT 1 FROM receptions r WHERE r.message_id = m.id)
ORDER BY m.sent_at, m.id
LIMIT 5000;

-- name: LargeEventsNear :many
-- R87a: the events a page sent at t is within 12 hours of: from 12 hours
-- before the event's first page (a page that arrived late) to 12 hours
-- after its last. Oldest first.
SELECT * FROM large_events
WHERE last_at >= sqlc.arg(t)::timestamptz - interval '12 hours'
  AND first_at <= sqlc.arg(t)::timestamptz + interval '12 hours'
ORDER BY id;

-- name: CreateLargeEvent :one
-- R87d: the only place an event begins, so the only time its integrations
-- are told. opened_at is when it opened in the archive (R77c).
INSERT INTO large_events (first_at, last_at, opened_at)
VALUES (sqlc.arg(at)::timestamptz, sqlc.arg(at)::timestamptz, sqlc.arg(opened_at)::timestamptz)
RETURNING *;

-- name: MergeLargeEvents :exec
-- R87a: a page within 12 hours of two events joins them into one, the
-- oldest. Their pages and deliveries move to it. Nothing is sent for the
-- merge: each was told of when it opened (R87d).
WITH others AS (
    SELECT * FROM large_events WHERE id = ANY(sqlc.arg(others)::bigint[]) AND id <> sqlc.arg(id)::bigint
), pages AS (
    UPDATE large_event_messages SET event_id = sqlc.arg(id)::bigint WHERE event_id IN (SELECT id FROM others)
), sent AS (
    UPDATE deliveries SET event_id = sqlc.arg(id)::bigint WHERE event_id IN (SELECT id FROM others)
), kept AS (
    UPDATE large_events e SET
        first_at = LEAST(e.first_at, (SELECT min(first_at) FROM others)),
        last_at = GREATEST(e.last_at, (SELECT max(last_at) FROM others)),
        -- R77c: the newer opening, so a merge of events a user saw shows
        -- them nothing new, and one with an event they hadn't seen still does.
        opened_at = GREATEST(COALESCE(e.opened_at, e.created_at), (SELECT max(COALESCE(opened_at, created_at)) FROM others))
    WHERE e.id = sqlc.arg(id)::bigint
)
SELECT 1;

-- name: DeleteLargeEvents :exec
-- The events merged into another, once their pages and deliveries moved.
DELETE FROM large_events WHERE id = ANY(sqlc.arg(ids)::bigint[]);

-- name: AddLargeEventPage :exec
INSERT INTO large_event_messages (message_id, event_id)
VALUES (sqlc.arg(message_id)::bigint, sqlc.arg(event_id)::bigint)
ON CONFLICT (message_id) DO NOTHING;

-- name: LargeEventByID :one
SELECT * FROM large_events WHERE id = $1;

-- name: SetLargeEventSpan :exec
-- An event's first and last pages' times after pages joined it.
UPDATE large_events SET
    first_at = LEAST(first_at, sqlc.arg(first_at)::timestamptz),
    last_at = GREATEST(last_at, sqlc.arg(last_at)::timestamptz)
WHERE id = sqlc.arg(id)::bigint;

-- name: LargeEventJobs :many
-- R87c, R87d: an event's jobs, from the pages it holds, by their first page.
SELECT m.job_number::text AS job_number, min(m.sent_at)::timestamptz AS first_at
FROM large_event_messages lem JOIN messages m ON m.id = lem.message_id
WHERE lem.event_id = $1 AND m.job_number IS NOT NULL
GROUP BY m.job_number
ORDER BY 2, 1;

-- name: ListLargeEvents :many
-- R87c: events, newest first, with their numbers counted from the pages they
-- still hold (R87e). Every page an event holds is an Emergency page that
-- counts (R87), so pages is its number of Emergency pages. before_* is the
-- page cursor.
SELECT e.*,
       (SELECT count(*) FROM large_event_messages lem WHERE lem.event_id = e.id)::bigint AS pages,
       (SELECT count(DISTINCT m.job_number) FROM large_event_messages lem JOIN messages m ON m.id = lem.message_id
        WHERE lem.event_id = e.id)::bigint AS jobs
FROM large_events e
WHERE sqlc.narg(before_first)::timestamptz IS NULL
   OR (e.first_at, e.id) < (sqlc.narg(before_first)::timestamptz, sqlc.narg(before_id)::bigint)
ORDER BY e.first_at DESC, e.id DESC
LIMIT sqlc.arg(max_rows)::int;

-- name: LargeEventIntegrations :many
-- R87d: active integrations of active owners that select large events.
SELECT i.id, i.kind, u.role AS owner_role
FROM integrations i JOIN users u ON u.id = i.owner_id
WHERE i.status = 'active' AND u.status = 'active' AND i.large_events;

-- name: InsertEventDelivery :exec
-- R87d: an event's delivery, carried by the page that opened it.
INSERT INTO deliveries (integration_id, message_id, status, next_attempt_at, event_id)
VALUES (sqlc.arg(integration_id), sqlc.arg(message_id), sqlc.arg(status), sqlc.narg(next_attempt_at), sqlc.arg(event_id)::bigint)
ON CONFLICT DO NOTHING;

-- name: DeleteEmptyLargeEvents :execrows
-- R87e: an event goes with its last page.
DELETE FROM large_events e
WHERE NOT EXISTS (SELECT 1 FROM large_event_messages lem WHERE lem.event_id = e.id);

-- name: RefreshLargeEventSpans :execrows
-- R87e: after retention, each event's start and end follow the pages it still holds.
UPDATE large_events e SET first_at = s.first_at, last_at = s.last_at
FROM (SELECT lem.event_id, min(m.sent_at) AS first_at, max(m.sent_at) AS last_at
      FROM large_event_messages lem JOIN messages m ON m.id = lem.message_id
      GROUP BY lem.event_id) s
WHERE s.event_id = e.id AND (e.first_at <> s.first_at OR e.last_at <> s.last_at);

-- name: LargeEventsAreas :many
-- R87c, R88b: the areas the pages of these events are in, each layer's: one
-- query for a whole page of the Large events list, or for one event's view.
SELECT DISTINCT lem.event_id, ma.layer, ma.area
FROM large_event_messages lem JOIN message_areas ma ON ma.message_id = lem.message_id
WHERE lem.event_id = ANY(sqlc.arg(event_ids)::bigint[])
ORDER BY lem.event_id, ma.layer, ma.area;

-- name: LargeEventPages :one
-- R87c, R87d: how many Emergency pages an event holds (all its pages count, R87).
SELECT count(*)::bigint FROM large_event_messages WHERE event_id = $1;

-- Rebuilding large events after a re-parse (R23a, R87; owner, 2026-11-14;
-- ADR 0027 §9). Each runs in a rebuild's transaction, under LockLargeEvents.
-- The pages that count are those JobEventPages counts.

-- name: RegroupEventsNear :many
-- The events pages sent between lo and hi could join (R87a): from 12 hours
-- before an event's first page to 12 hours after its last. Oldest first,
-- with when each opened (R77c).
SELECT id, first_at, last_at, COALESCE(opened_at, created_at)::timestamptz AS opened_at FROM large_events
WHERE last_at >= sqlc.arg(lo)::timestamptz - interval '12 hours'
  AND first_at <= sqlc.arg(hi)::timestamptz + interval '12 hours'
ORDER BY id;

-- name: RegroupJobsExtent :one
-- The first and last counting pages of every job with a counting page sent
-- between lo and hi: a job's pages join its event whenever they were sent,
-- so a rebuild takes them all. lo and hi themselves when there's none.
WITH jobs AS (
    SELECT DISTINCT m.job_number
    FROM messages m JOIN aliases a ON a.id = m.alias_id AND NOT a.ignored
    WHERE m.sent_at BETWEEN sqlc.arg(lo)::timestamptz AND sqlc.arg(hi)::timestamptz
      AND m.job_number IS NOT NULL AND m.priority = 'Emergency' AND NOT m.heartbeat
      AND EXISTS (SELECT 1 FROM receptions r WHERE r.message_id = m.id)
)
SELECT COALESCE(min(m.sent_at), sqlc.arg(lo)::timestamptz)::timestamptz AS first_at,
       COALESCE(max(m.sent_at), sqlc.arg(hi)::timestamptz)::timestamptz AS last_at
FROM messages m JOIN aliases a ON a.id = m.alias_id AND NOT a.ignored
WHERE m.job_number IN (SELECT job_number FROM jobs)
  AND m.priority = 'Emergency' AND NOT m.heartbeat
  AND EXISTS (SELECT 1 FROM receptions r WHERE r.message_id = m.id);

-- name: RegroupPages :many
-- The pages sent between lo and hi that count: the pages a rebuild groups.
-- text is read for codes (R5), never logged; large_event_field is a field
-- value its agency profile lists (R7), which opens an event as a code does.
SELECT m.id, m.sent_at, m.job_number, m.text, m.large_event_field
FROM messages m JOIN aliases a ON a.id = m.alias_id AND NOT a.ignored
WHERE m.sent_at BETWEEN sqlc.arg(lo)::timestamptz AND sqlc.arg(hi)::timestamptz
  AND m.priority = 'Emergency' AND NOT m.heartbeat
  AND EXISTS (SELECT 1 FROM receptions r WHERE r.message_id = m.id)
ORDER BY m.sent_at, m.id;

-- name: RegroupMembers :many
-- The pages that the events a rebuild replaces hold now.
SELECT message_id, event_id FROM large_event_messages
WHERE event_id = ANY(sqlc.arg(event_ids)::bigint[])
ORDER BY event_id, message_id;

-- name: PutLargeEventPages :exec
-- A rebuild's pages, each into its event, moved from any other.
INSERT INTO large_event_messages (message_id, event_id)
SELECT unnest(sqlc.arg(message_ids)::bigint[]), unnest(sqlc.arg(event_ids)::bigint[])
ON CONFLICT (message_id) DO UPDATE SET event_id = EXCLUDED.event_id;

-- name: RemoveLargeEventPages :exec
-- The pages a rebuild leaves in no event.
DELETE FROM large_event_messages WHERE message_id = ANY(sqlc.arg(message_ids)::bigint[]);

-- name: PutLargeEventSpan :exec
-- A rebuilt event's first and last pages' times, and when it opened (R77c).
UPDATE large_events SET first_at = sqlc.arg(first_at)::timestamptz, last_at = sqlc.arg(last_at)::timestamptz,
    opened_at = sqlc.arg(opened_at)::timestamptz
WHERE id = sqlc.arg(id)::bigint;

-- name: RehomeEventDeliveries :execrows
-- R87d after a rebuild, before the replaced events go: a large-event
-- delivery stays with whatever event now holds the page that carried it.
-- That is one about a replaced event, or one about no event whose page the
-- rebuild put back into one (pages: those it put into events). If no event
-- holds the page, the delivery is kept, about no event, and one not yet
-- sent is cancelled: a rebuild never sends anything.
UPDATE deliveries d SET
    event_id = h.event_id,
    status = CASE WHEN h.event_id IS NULL AND d.status = 'pending' THEN 'cancelled' ELSE d.status END,
    next_attempt_at = CASE WHEN h.event_id IS NULL THEN NULL ELSE d.next_attempt_at END,
    updated_at = now()
FROM (SELECT d2.integration_id, d2.message_id, lem.event_id
      FROM deliveries d2 LEFT JOIN large_event_messages lem ON lem.message_id = d2.message_id
      JOIN integrations i ON i.id = d2.integration_id
      WHERE d2.event_id = ANY(sqlc.arg(event_ids)::bigint[])
         OR (d2.event_id IS NULL AND i.large_events AND d2.message_id = ANY(sqlc.arg(pages)::bigint[]))) h
WHERE d.integration_id = h.integration_id AND d.message_id = h.message_id
  AND d.event_id IS DISTINCT FROM h.event_id;

-- name: NoiseCandidates :many
-- R35i: the marked pages sent after the walk's place (from_at, from_id) and
-- before settled (10 minutes ago), oldest first, with what the decision
-- reads: the receiver that heard it, how many did, the other receivers
-- listening then (each has a copy of some page within 10 minutes either
-- side of its sent time), and whether anything has used it. By the partial
-- index: the archive's other pages are never read.
SELECT m.id, m.capcode, m.sent_at, m.probably_noise,
       COALESCE((SELECT min(r.client_id) FROM receptions r WHERE r.message_id = m.id), '')::text AS client_id,
       (SELECT count(DISTINCT r.client_id) FROM receptions r WHERE r.message_id = m.id)::int AS clients,
       ARRAY(SELECT c.id FROM clients c
             WHERE NOT EXISTS (SELECT 1 FROM receptions r WHERE r.message_id = m.id AND r.client_id = c.id)
               AND EXISTS (SELECT 1 FROM receptions r2
                           WHERE r2.client_id = c.id
                             AND r2.received_at BETWEEN m.sent_at - interval '10 minutes' AND m.sent_at + interval '10 minutes')
             ORDER BY c.id)::text[] AS listening,
       EXISTS (SELECT 1 FROM deliveries d WHERE d.message_id = m.id) AS delivered,
       EXISTS (SELECT 1 FROM large_event_messages e WHERE e.message_id = m.id) AS in_event,
       EXISTS (SELECT 1 FROM album_messages a WHERE a.message_id = m.id) AS in_album,
       EXISTS (SELECT 1 FROM noise_kept k WHERE k.message_id = m.id) AS kept
FROM messages m
WHERE m.probably_noise
  AND (m.sent_at, m.id) > (sqlc.arg(from_at)::timestamptz, sqlc.arg(from_id)::bigint)
  AND m.sent_at < sqlc.arg(settled)::timestamptz
ORDER BY m.sent_at, m.id
LIMIT sqlc.arg(batch)::int;

-- name: DiscardPage :execrows
-- R35i: moves page id into the quarantine, with its copies, derived
-- locality and areas, as they are, and deletes it. Taken under its
-- capcode's lock (LockCapcode), so no copy joins it meanwhile, and it
-- checks again what the decision read: still marked, heard by one client
-- only and no import, and nothing has used it.
WITH m AS (
    SELECT * FROM messages
    WHERE messages.id = sqlc.arg(id)::bigint AND messages.probably_noise
      AND (SELECT count(DISTINCT r.client_id) FROM receptions r WHERE r.message_id = messages.id) = 1
      AND NOT EXISTS (SELECT 1 FROM import_receptions i WHERE i.message_id = messages.id)
      AND NOT EXISTS (SELECT 1 FROM deliveries d WHERE d.message_id = messages.id)
      AND NOT EXISTS (SELECT 1 FROM large_event_messages e WHERE e.message_id = messages.id)
      AND NOT EXISTS (SELECT 1 FROM album_messages a WHERE a.message_id = messages.id)
      AND NOT EXISTS (SELECT 1 FROM noise_kept k WHERE k.message_id = messages.id)
    FOR UPDATE
), saved AS (
    INSERT INTO discarded_pages (message_id, client_id, capcode, text, sent_at, listening,
                                 discarded_at, remove_after, page, receptions, localities, areas)
    SELECT m.id, (SELECT min(r.client_id) FROM receptions r WHERE r.message_id = m.id), m.capcode, m.text, m.sent_at,
           sqlc.arg(listening)::text[], sqlc.arg(discarded_at)::timestamptz, sqlc.arg(remove_after)::timestamptz,
           to_jsonb(m),
           COALESCE((SELECT jsonb_agg(to_jsonb(r)) FROM receptions r WHERE r.message_id = m.id), '[]'::jsonb),
           COALESCE((SELECT jsonb_agg(to_jsonb(l)) FROM message_localities l WHERE l.message_id = m.id), '[]'::jsonb),
           COALESCE((SELECT jsonb_agg(to_jsonb(a)) FROM message_areas a WHERE a.message_id = m.id), '[]'::jsonb)
    FROM m
    RETURNING message_id
)
DELETE FROM messages WHERE messages.id IN (SELECT message_id FROM saved);

-- name: ListDiscarded :many
-- R35i: the quarantine, newest first, as Administration lists it.
SELECT d.message_id, d.client_id, COALESCE(c.name, d.client_id)::text AS client_name, d.capcode, d.text,
       d.sent_at, d.listening, d.discarded_at, d.remove_after
FROM discarded_pages d LEFT JOIN clients c ON c.id = d.client_id
ORDER BY d.discarded_at DESC, d.message_id DESC
LIMIT sqlc.arg(max)::int;

-- name: CountDiscarded :one
SELECT count(*)::bigint FROM discarded_pages;

-- name: RemoveExpiredDiscarded :execrows
-- R35i: a batch of the quarantine's pages past their 7 days, removed for good.
DELETE FROM discarded_pages
WHERE message_id IN (SELECT message_id FROM discarded_pages
                     WHERE remove_after <= sqlc.arg(now)::timestamptz
                     ORDER BY remove_after LIMIT sqlc.arg(batch)::int);

-- name: RestoreDiscarded :one
-- R35i: puts page id back exactly as it was; false when it isn't in quarantine.
SELECT restore_discarded_page(sqlc.arg(id)::bigint)::boolean AS restored;

-- name: KeepNoise :exec
-- R35i (4): a page an admin restored is never discarded again.
INSERT INTO noise_kept (message_id, kept_at, kept_by) VALUES (sqlc.arg(id), sqlc.arg(kept_at), sqlc.narg(kept_by))
ON CONFLICT (message_id) DO NOTHING;

-- name: DiscardedForRedaction :many
-- P1, R45a: the quarantine's texts, for changed redaction rules.
SELECT message_id, capcode, text, receptions FROM discarded_pages ORDER BY message_id FOR UPDATE;

-- name: DiscardedOneForRedaction :many
-- P1: one quarantined page's texts, locked, before it's restored.
-- fields_dropped says retroactive redaction changed its text in the
-- quarantine and dropped what was parsed from the old one (RedactDiscarded),
-- so restoring it parses it again (ADR 0064).
SELECT message_id, capcode, text, receptions, NOT (page ? 'job_number') AS fields_dropped
FROM discarded_pages WHERE message_id = sqlc.arg(id)::bigint FOR UPDATE;

-- name: RedactDiscarded :exec
-- P1, R45a: a quarantined page's new text and dedup hash, in the list's
-- column and in the row restore puts back, and its copies' own texts.
-- When its own text changes, what was parsed and placed from the old text
-- goes with it (ADR 0064): its parsed fields and location are dropped from
-- the row (restore then takes each column's default and parses it again),
-- and its derived locality and areas are emptied, as a re-parse would
-- write them again. Its alias, sent time, copies and badge stay.
UPDATE discarded_pages
SET text = sqlc.arg(text)::text,
    page = CASE WHEN page->>'text' = sqlc.arg(text)::text THEN page
           ELSE jsonb_set(jsonb_set(page, '{text}', to_jsonb(sqlc.arg(text)::text)), '{dedup_key}', to_jsonb(sqlc.arg(dedup_key)::bytea))
                - ARRAY['format', 'job_number', 'event_type', 'description', 'address', 'locality', 'grid_ref', 'call_sign',
                        'units', 'call_signs', 'extra', 'parse_failed', 'address_unsplit', 'large_event_field',
                        'fireground_channels', 'location', 'location_source', 'location_mismatch', 'lon', 'lat']
           END,
    localities = CASE WHEN page->>'text' = sqlc.arg(text)::text THEN localities ELSE '[]'::jsonb END,
    areas = CASE WHEN page->>'text' = sqlc.arg(text)::text THEN areas ELSE '[]'::jsonb END,
    receptions = sqlc.arg(receptions)::jsonb
WHERE message_id = sqlc.arg(id)::bigint;

-- Notifications (R93-R93i, ADR 0069).

-- name: PushKeys :many
-- The server's key pairs, newest first. Few: one for each secrets key.
SELECT * FROM push_keys ORDER BY id DESC;

-- name: InsertPushKey :one
INSERT INTO push_keys (uid, public_key, private_key) VALUES ($1, $2, $3) RETURNING *;

-- name: LockPushKeys :exec
-- One server makes the key pair, however many start at once.
SELECT pg_advisory_xact_lock(4242006900);

-- name: SealPushKey :exec
UPDATE push_keys SET private_key = $2 WHERE id = $1;

-- name: NotificationSubscriptions :many
-- Every device's sealed subscription, to seal again with a new secrets key.
SELECT id, uid, subscription FROM notification_devices ORDER BY id;

-- name: SealNotificationDevice :exec
UPDATE notification_devices SET subscription = $2 WHERE id = $1;

-- name: ReleaseNotificationEndpoint :exec
-- A push address belongs to one session: the last to turn it on. Also
-- clears this session's earlier address.
DELETE FROM notification_devices
WHERE endpoint_hash = sqlc.arg(endpoint_hash)::bytea OR session_hash = sqlc.arg(session_hash)::bytea;

-- name: InsertNotificationDevice :execrows
-- Nothing when the session ended meanwhile.
INSERT INTO notification_devices (uid, session_hash, push_key_id, endpoint_hash, subscription)
SELECT sqlc.arg(uid)::text, s.token_hash, sqlc.arg(push_key_id)::bigint, sqlc.arg(endpoint_hash)::bytea, sqlc.arg(subscription)::bytea
FROM sessions s WHERE s.token_hash = sqlc.arg(session_hash)::bytea AND s.user_id = sqlc.arg(user_id)::bigint
FOR UPDATE;

-- name: TrimNotificationDevices :exec
-- The newest keep devices of a person's; the oldest go.
DELETE FROM notification_devices WHERE id IN (
    SELECT d.id FROM notification_devices d JOIN sessions s ON s.token_hash = d.session_hash
    WHERE s.user_id = sqlc.arg(user_id)::bigint
    ORDER BY d.id DESC OFFSET sqlc.arg(keep)::int);

-- name: NotificationDeviceOf :one
SELECT * FROM notification_devices WHERE session_hash = $1;

-- name: DeleteNotificationDeviceOf :execrows
DELETE FROM notification_devices WHERE session_hash = $1;

-- name: DeleteNotificationDevice :exec
-- The push service said the address is gone, but only that address: not one
-- turned on again meanwhile, which is a new row.
DELETE FROM notification_devices WHERE id = $1;

-- name: MoveNotificationDevice :exec
-- Signing in again as the same person on a device already turned on: the
-- device goes with the new session.
UPDATE notification_devices d SET session_hash = n.token_hash
FROM sessions o, sessions n
WHERE d.session_hash = o.token_hash AND o.token_hash = sqlc.arg(old_hash)::bytea
  AND n.token_hash = sqlc.arg(new_hash)::bytea AND n.user_id = o.user_id;

-- name: CountNotificationDevices :one
-- Devices turned on by people who can still sign in and whom notifications
-- are for (R93h), for the metrics.
SELECT count(*)::bigint FROM notification_devices d
JOIN sessions s ON s.token_hash = d.session_hash AND s.expires_at > now()
JOIN users u ON u.id = s.user_id AND u.status = 'active' AND feature_open(sqlc.arg(access)::text, 'notifications', u.id, u.role, u.kind);

-- name: LargeEventNotifications :one
SELECT COALESCE((SELECT large_events FROM notification_settings WHERE user_id = sqlc.arg(user_id)::bigint), false)::bool;

-- name: SetLargeEventNotifications :exec
INSERT INTO notification_settings (user_id, large_events) VALUES ($1, $2)
ON CONFLICT (user_id) DO UPDATE SET large_events = EXCLUDED.large_events;

-- name: NotificationEntries :many
-- A person's list, with each entry's alias and its template's agency. A
-- capcode's alias is the range that covers it, found by the caller.
SELECT e.id, e.alias_id, e.capcode, e.paused, e.categories_off, a.name, a.pattern, t.agency
FROM notification_entries e
LEFT JOIN aliases a ON a.id = e.alias_id
LEFT JOIN templates t ON t.id = a.template_id
WHERE e.user_id = $1
ORDER BY e.id;

-- name: CountNotificationEntries :one
SELECT count(*)::bigint FROM notification_entries WHERE user_id = $1;

-- name: AddNotificationAlias :one
-- Adding what's there already changes nothing (its pause and its filter
-- included). Undo puts an entry back with both.
INSERT INTO notification_entries (user_id, alias_id, paused, categories_off)
VALUES (sqlc.arg(user_id)::bigint, sqlc.arg(alias_id)::bigint, sqlc.arg(paused), sqlc.arg(categories_off)::text[])
ON CONFLICT (user_id, alias_id) DO UPDATE SET alias_id = EXCLUDED.alias_id
RETURNING id;

-- name: AddNotificationCapcode :one
INSERT INTO notification_entries (user_id, capcode, paused, categories_off)
VALUES (sqlc.arg(user_id)::bigint, sqlc.arg(capcode)::text, sqlc.arg(paused), sqlc.arg(categories_off)::text[])
ON CONFLICT (user_id, capcode) DO UPDATE SET capcode = EXCLUDED.capcode
RETURNING id;

-- name: LockNotificationUser :exec
-- One change to a person's list or devices at a time, so its limits hold.
SELECT id FROM users WHERE id = $1 FOR NO KEY UPDATE;

-- name: PauseNotificationEntry :execrows
UPDATE notification_entries SET paused = sqlc.arg(paused) WHERE id = sqlc.arg(id) AND user_id = sqlc.arg(user_id);

-- name: FilterNotificationEntry :execrows
-- An entry's filter (R93j): the event categories unticked.
UPDATE notification_entries SET categories_off = sqlc.arg(categories_off)::text[] WHERE id = sqlc.arg(id) AND user_id = sqlc.arg(user_id);

-- name: RemoveNotificationEntry :execrows
DELETE FROM notification_entries WHERE id = sqlc.arg(id) AND user_id = sqlc.arg(user_id);

-- name: NotificationRemovals :many
SELECT name FROM notification_removals WHERE user_id = $1 ORDER BY id;

-- name: ClearNotificationRemovals :exec
DELETE FROM notification_removals WHERE user_id = $1;

-- name: DeleteNotificationsOf :exec
-- R43c: deleting an account deletes its list and everything waiting for it.
-- Its devices went with its sessions.
WITH s AS (DELETE FROM notification_settings WHERE user_id = sqlc.arg(user_id)::bigint),
     e AS (DELETE FROM notification_entries WHERE user_id = sqlc.arg(user_id)::bigint),
     r AS (DELETE FROM notification_removals WHERE user_id = sqlc.arg(user_id)::bigint)
DELETE FROM notifications WHERE user_id = sqlc.arg(user_id)::bigint;

-- name: CapcodeEntriesOfAlias :exec
-- An alias's capcode became a range (R27): nobody is moved to a whole range,
-- so its entries become the one capcode it was for.
WITH gone AS (
    DELETE FROM notification_entries WHERE alias_id = sqlc.arg(alias_id)::bigint RETURNING user_id, paused, categories_off
)
INSERT INTO notification_entries (user_id, capcode, paused, categories_off)
SELECT user_id, sqlc.arg(capcode)::text, paused, categories_off FROM gone
ON CONFLICT (user_id, capcode) DO NOTHING;

-- name: RemoveNotificationAlias :exec
-- A deleted alias's entries go, and each person is told (R93b).
WITH gone AS (
    DELETE FROM notification_entries WHERE alias_id = sqlc.arg(alias_id)::bigint RETURNING user_id
)
INSERT INTO notification_removals (user_id, name)
SELECT user_id, sqlc.arg(name)::text FROM gone;

-- name: RemoveUncoveredNotificationCapcodes :exec
-- Capcodes on lists that no alias covers any more: a range alias was
-- deleted or changed. They go, and each person is told (R93b).
WITH gone AS (
    DELETE FROM notification_entries e
    WHERE e.capcode IS NOT NULL AND NOT EXISTS (SELECT 1 FROM aliases a WHERE e.capcode LIKE a.pattern)
    RETURNING e.user_id, e.capcode
)
INSERT INTO notification_removals (user_id, name)
SELECT user_id, capcode FROM gone;

-- name: FindNotificationAliases :many
-- Aliases of one capcode whose name, capcode or agency contains what was
-- typed; never a range. The exact capcode first, then by name.
SELECT a.id, a.pattern, a.name, t.agency, count(*) OVER ()::bigint AS total
FROM aliases a LEFT JOIN templates t ON t.id = a.template_id
WHERE a.pattern !~ '[%_]'
  AND (strpos(lower(a.name), lower(sqlc.arg(q)::text)) > 0 OR strpos(a.pattern, sqlc.arg(q)::text) > 0
       OR strpos(lower(COALESCE(t.agency, '')), lower(sqlc.arg(q)::text)) > 0)
ORDER BY (a.pattern = sqlc.arg(capcode)::text) DESC, lower(a.name), a.pattern
LIMIT sqlc.arg(max_rows)::int;

-- name: NotificationAlias :one
SELECT a.id, a.pattern, a.name, t.agency FROM aliases a LEFT JOIN templates t ON t.id = a.template_id WHERE a.id = $1;

-- name: NotificationCapcodeAliases :many
-- The aliases covering each capcode on a list, for the one that names it.
SELECT c.capcode::text AS capcode, a.id, a.pattern, a.name, t.agency
FROM unnest(sqlc.arg(capcodes)::text[]) AS c(capcode)
JOIN aliases a ON c.capcode LIKE a.pattern
LEFT JOIN templates t ON t.id = a.template_id;

-- name: JobsOfAliases :many
-- About how many notifications each alias would have sent since a time: its
-- jobs with an Emergency page, and its Emergency pages with no job number.
SELECT w.alias_id::bigint AS alias_id, n.jobs
FROM unnest(sqlc.arg(alias_ids)::bigint[]) AS w(alias_id)
CROSS JOIN LATERAL (
    SELECT count(DISTINCT COALESCE(m.job_number, 'page ' || m.id))::bigint AS jobs FROM messages m
    WHERE m.alias_id = w.alias_id AND m.sent_at >= sqlc.arg(since)::timestamptz AND m.priority = 'Emergency' AND NOT m.heartbeat
) n;

-- name: JobsOfCapcodes :many
SELECT w.capcode::text AS capcode, n.jobs
FROM unnest(sqlc.arg(capcodes)::text[]) AS w(capcode)
CROSS JOIN LATERAL (
    SELECT count(DISTINCT COALESCE(m.job_number, 'page ' || m.id))::bigint AS jobs FROM messages m
    WHERE m.capcode = w.capcode AND m.sent_at >= sqlc.arg(since)::timestamptz AND m.priority = 'Emergency' AND NOT m.heartbeat
) n;

-- name: JobsOfNotificationList :one
-- The same for a person's whole list, each job once, leaving out what's
-- paused.
SELECT count(DISTINCT p.job)::bigint FROM (
    SELECT COALESCE(m.job_number, 'page ' || m.id) AS job
    FROM notification_entries e
    CROSS JOIN LATERAL (
        SELECT m1.id, m1.job_number FROM messages m1
        WHERE m1.alias_id = e.alias_id AND m1.sent_at >= sqlc.arg(since)::timestamptz AND m1.priority = 'Emergency' AND NOT m1.heartbeat
    ) m
    WHERE e.user_id = sqlc.arg(user_id)::bigint AND NOT e.paused AND e.alias_id IS NOT NULL
    UNION ALL
    SELECT COALESCE(m.job_number, 'page ' || m.id) AS job
    FROM notification_entries e
    CROSS JOIN LATERAL (
        SELECT m2.id, m2.job_number FROM messages m2
        WHERE m2.capcode = e.capcode AND m2.sent_at >= sqlc.arg(since)::timestamptz AND m2.priority = 'Emergency' AND NOT m2.heartbeat
    ) m
    WHERE e.user_id = sqlc.arg(user_id)::bigint AND NOT e.paused AND e.capcode IS NOT NULL
) p;

-- name: LargeEventsSince :one
-- Events opened in the last week, for the page's "3 last week".
SELECT count(*)::bigint FROM large_events WHERE first_at >= sqlc.arg(since)::timestamptz;

-- name: QueueJobNotifications :execrows
-- A newly stored page's notifications, in its ingest transaction: one for
-- each person with a device turned on whose list has the page's alias or
-- capcode, unpaused, and who hasn't been told of its job. Emergency pages
-- only, to a capcode with an alias. Only those the notifications feature is open to
-- (R93h, R94), here and in each query below that calls feature_open: access
-- is the feature's, as features.Gate.Access read it.
-- The entry's filter (R93j): category is the page's event category, worked
-- out by the caller as integrations and reports do (pipeline.Category), or
-- NULL for a page with no event type or one in no category, which every
-- filter passes. A job is told of once, at its first page that passes: a
-- page that doesn't writes no row, so a later page of the job still can.
INSERT INTO notifications (message_id, user_id, kind, due_at)
SELECT DISTINCT m.id, e.user_id, 'job', sqlc.arg(due_at)::timestamptz
FROM messages m
JOIN notification_entries e ON (e.alias_id = m.alias_id OR e.capcode = m.capcode) AND NOT e.paused
  AND (sqlc.narg(category)::text IS NULL OR NOT sqlc.narg(category)::text = ANY (e.categories_off))
WHERE m.id = sqlc.arg(message_id)::bigint AND m.priority = 'Emergency' AND NOT m.heartbeat AND m.alias_id IS NOT NULL
  AND m.sent_at > sqlc.arg(after)::timestamptz
  AND EXISTS (SELECT 1 FROM sessions s JOIN notification_devices d ON d.session_hash = s.token_hash
              JOIN users u ON u.id = s.user_id
              WHERE s.user_id = e.user_id AND s.expires_at > now() AND u.status = 'active' AND feature_open(sqlc.arg(access)::text, 'notifications', u.id, u.role, u.kind))
  AND NOT EXISTS (SELECT 1 FROM messages o JOIN notifications n ON n.message_id = o.id
                  WHERE o.job_number = m.job_number AND n.user_id = e.user_id AND n.kind = 'job' AND n.status = 'told')
ON CONFLICT DO NOTHING;

-- name: QueueLargeEventNotifications :execrows
-- A large event that has just opened, carried by the page that opened it.
INSERT INTO notifications (message_id, user_id, kind, due_at)
SELECT DISTINCT sqlc.arg(message_id)::bigint, p.user_id, 'large_event', sqlc.arg(due_at)::timestamptz
FROM notification_settings p
JOIN users u ON u.id = p.user_id AND u.status = 'active' AND feature_open(sqlc.arg(access)::text, 'notifications', u.id, u.role, u.kind)
JOIN sessions s ON s.user_id = p.user_id AND s.expires_at > now()
JOIN notification_devices d ON d.session_hash = s.token_hash
WHERE p.large_events
ON CONFLICT DO NOTHING;

-- name: TryLockNotifications :one
-- One server settles what's due at a time.
SELECT pg_try_advisory_xact_lock(4242006901);

-- name: DueNotifications :many
-- Oldest first, so a job is named after the first alias paged.
SELECT message_id, user_id, kind, due_at FROM notifications
WHERE status = 'pending' AND due_at <= sqlc.arg(now)::timestamptz
ORDER BY due_at, message_id, user_id LIMIT sqlc.arg(max_rows)::int
FOR UPDATE;

-- name: NotificationDue :one
-- When there's next something to do; an error (NULL) when there's nothing.
SELECT min(t)::timestamptz FROM (
    (SELECT due_at AS t FROM notifications WHERE status = 'pending' ORDER BY due_at LIMIT 1)
    UNION ALL
    (SELECT next_attempt_at FROM notification_sends WHERE status = 'pending' ORDER BY next_attempt_at LIMIT 1)
    UNION ALL
    (SELECT next_attempt_at FROM notification_sends WHERE status = 'delivered' ORDER BY next_attempt_at LIMIT 1)
) d;

-- name: NotificationEventType :one
-- A page's event type, for its category (R93j).
SELECT event_type FROM messages WHERE id = $1;

-- name: StillWanted :one
-- Whether a due job notification is still for this person: the page is
-- still an Emergency page to something unpaused on their list whose filter
-- it passes (R93j; category as for QueueJobNotifications), and they haven't
-- been told of its job by another page meanwhile.
SELECT (COALESCE(m.priority, '') = 'Emergency' AND NOT m.heartbeat AND m.alias_id IS NOT NULL
        AND EXISTS (SELECT 1 FROM notification_entries e WHERE e.user_id = sqlc.arg(user_id)::bigint AND NOT e.paused
                    AND (e.alias_id = m.alias_id OR e.capcode = m.capcode)
                    AND (sqlc.narg(category)::text IS NULL OR NOT sqlc.narg(category)::text = ANY (e.categories_off)))
        AND NOT EXISTS (SELECT 1 FROM messages o JOIN notifications n ON n.message_id = o.id
                        WHERE o.job_number = m.job_number AND n.user_id = sqlc.arg(user_id)::bigint
                          AND n.kind = 'job' AND n.status = 'told'))::bool
FROM messages m WHERE m.id = sqlc.arg(message_id)::bigint;

-- name: SettleNotification :exec
UPDATE notifications SET status = sqlc.arg(status)::text
WHERE message_id = sqlc.arg(message_id) AND user_id = sqlc.arg(user_id) AND kind = sqlc.arg(kind);

-- name: SendNotification :execrows
-- One delivery for each of the person's devices, checked now: an active
-- account, a session that hasn't expired.
INSERT INTO notification_sends (message_id, user_id, kind, device_id, next_attempt_at, send_before)
SELECT sqlc.arg(message_id)::bigint, u.id, sqlc.arg(kind)::text, d.id, sqlc.arg(at)::timestamptz, sqlc.arg(send_before)::timestamptz
FROM users u
JOIN sessions s ON s.user_id = u.id AND s.expires_at > now()
JOIN notification_devices d ON d.session_hash = s.token_hash
WHERE u.id = sqlc.arg(user_id)::bigint AND u.status = 'active' AND u.kind = 'person' AND feature_open(sqlc.arg(access)::text, 'notifications', u.id, u.role, u.kind)
ON CONFLICT DO NOTHING;

-- name: QueueNotificationReminders :execrows
-- R93i: one reminder for each device whose session ends by a time, unless
-- it's had one for that end. Only for someone who'd miss something: large
-- events, or an unpaused entry.
WITH ending AS (
    UPDATE notification_devices d SET reminded_for = s.expires_at
    FROM sessions s JOIN users u ON u.id = s.user_id
    WHERE s.token_hash = d.session_hash AND s.expires_at > sqlc.arg(now)::timestamptz AND s.expires_at <= sqlc.arg(ending_by)::timestamptz
      AND d.reminded_for IS DISTINCT FROM s.expires_at
      AND u.status = 'active' AND u.kind = 'person' AND feature_open(sqlc.arg(access)::text, 'notifications', u.id, u.role, u.kind)
      AND (EXISTS (SELECT 1 FROM notification_settings p WHERE p.user_id = u.id AND p.large_events)
           OR EXISTS (SELECT 1 FROM notification_entries e WHERE e.user_id = u.id AND NOT e.paused))
    RETURNING d.id, s.user_id, s.expires_at
)
INSERT INTO notification_sends (user_id, kind, device_id, next_attempt_at, send_before)
SELECT user_id, 'reminder', id, sqlc.arg(now)::timestamptz, expires_at FROM ending
ON CONFLICT DO NOTHING;

-- name: ClaimNotificationSends :many
-- The deliveries due, marked as being sent. Checked again: the person's
-- session may have ended since they were queued. A reminder is still wanted
-- only if the app hasn't been opened since (the session ends when it did)
-- and something is still turned on.
UPDATE notification_sends n SET status = 'sending', attempts = n.attempts + 1, next_attempt_at = sqlc.arg(now)::timestamptz
FROM notification_devices d, sessions s, users u
WHERE n.id IN (
        SELECT c.id FROM notification_sends c
        WHERE c.status = 'pending' AND c.next_attempt_at <= sqlc.arg(now)::timestamptz
        ORDER BY c.next_attempt_at LIMIT sqlc.arg(max_rows)::int FOR UPDATE SKIP LOCKED)
  AND d.id = n.device_id AND s.token_hash = d.session_hash AND u.id = s.user_id
RETURNING n.id, n.message_id, n.user_id, n.kind, n.device_id, n.attempts, n.send_before, d.uid, d.subscription, d.push_key_id,
          (s.user_id = n.user_id AND s.expires_at > now() AND u.status = 'active' AND feature_open(sqlc.arg(access)::text, 'notifications', u.id, u.role, u.kind)
           AND (n.kind <> 'reminder' OR s.expires_at = n.send_before
                AND (EXISTS (SELECT 1 FROM notification_settings p WHERE p.user_id = u.id AND p.large_events)
                     OR EXISTS (SELECT 1 FROM notification_entries e WHERE e.user_id = u.id AND NOT e.paused))))::bool AS allowed;

-- name: RetryNotificationSend :exec
UPDATE notification_sends SET status = 'pending', next_attempt_at = sqlc.arg(at)::timestamptz WHERE id = sqlc.arg(id);

-- name: FinishNotificationSend :exec
DELETE FROM notification_sends WHERE id = $1;

-- name: ForgetInterruptedSends :execrows
-- A delivery still being sent long after its time-out: the server stopped
-- meanwhile. It may have been sent, so it isn't sent again.
DELETE FROM notification_sends WHERE status = 'sending' AND next_attempt_at < sqlc.arg(before)::timestamptz;

-- name: ForgetOldNotifications :execrows
DELETE FROM notifications WHERE due_at < sqlc.arg(before)::timestamptz;

-- name: NotificationPage :one
-- What a job's notification may say, and nothing else is read: never the
-- page's text, its description or its address.
SELECT m.id, m.capcode, m.sent_at, m.job_number, m.event_type, a.name AS alias_name, t.agency_profile,
       COALESCE(m.locality, l.locality, '')::text AS locality
FROM messages m
LEFT JOIN aliases a ON a.id = m.alias_id
LEFT JOIN templates t ON t.id = a.template_id
LEFT JOIN message_localities l ON l.message_id = m.id
WHERE m.id = $1;

-- name: NotificationEvent :one
-- The large event a notification is about, as it is now; no row if a
-- rebuild took it away.
SELECT e.id, e.first_at,
       (SELECT count(DISTINCT m.job_number) FROM large_event_messages x JOIN messages m ON m.id = x.message_id WHERE x.event_id = e.id)::bigint AS jobs
FROM large_event_messages lem JOIN large_events e ON e.id = lem.event_id
WHERE lem.message_id = $1;

-- name: NameNotificationCapcode :exec
-- A capcode on lists got an alias of its own: its entries follow it.
WITH gone AS (
    DELETE FROM notification_entries WHERE capcode = sqlc.arg(capcode)::text RETURNING user_id, paused, categories_off
)
INSERT INTO notification_entries (user_id, alias_id, paused, categories_off)
SELECT user_id, sqlc.arg(alias_id)::bigint, paused, categories_off FROM gone
ON CONFLICT (user_id, alias_id) DO NOTHING;

-- Features being tried out (R94, ADR 0070): who can see each.

-- name: FeatureAccess :one
SELECT access FROM feature_access WHERE feature = $1;

-- name: FeatureAccesses :many
SELECT feature, access FROM feature_access;

-- name: LockFeatureAccess :one
-- The feature's row, made with its starting choice if it has none, locked
-- until the change is made: two admins changing it at once each see what
-- the other left.
INSERT INTO feature_access (feature, access) VALUES (sqlc.arg(feature)::text, sqlc.arg(start)::text)
ON CONFLICT (feature) DO UPDATE SET feature = EXCLUDED.feature
RETURNING access;

-- name: SetFeatureAccess :exec
UPDATE feature_access SET access = sqlc.arg(access)::text, changed_by = sqlc.arg(changed_by)::bigint, changed_at = now()
WHERE feature = sqlc.arg(feature)::text;

-- name: IsFeatureTester :one
-- Whether an active person was chosen to try a feature.
SELECT EXISTS (SELECT 1 FROM feature_testers t JOIN users u ON u.id = t.user_id
               WHERE t.feature = sqlc.arg(feature)::text AND t.user_id = sqlc.arg(user_id)::bigint
                 AND u.status = 'active' AND u.kind = 'person')::bool;

-- name: FeatureTesters :many
-- Each feature's chosen testers, by name. The trigger on users takes out
-- anyone deactivated or deleted; the join checks again.
SELECT t.feature, u.id, u.name, u.email FROM feature_testers t
JOIN users u ON u.id = t.user_id AND u.status = 'active' AND u.kind = 'person'
ORDER BY t.feature, lower(COALESCE(u.name, u.email, '')), u.id;

-- name: AddFeatureTester :execrows
-- Only an active person can be chosen: never a service account.
INSERT INTO feature_testers (feature, user_id, added_by)
SELECT sqlc.arg(feature)::text, u.id, sqlc.arg(added_by)::bigint FROM users u
WHERE u.id = sqlc.arg(user_id)::bigint AND u.status = 'active' AND u.kind = 'person'
ON CONFLICT DO NOTHING;

-- name: FeatureTesterExists :one
SELECT EXISTS (SELECT 1 FROM feature_testers WHERE feature = sqlc.arg(feature)::text AND user_id = sqlc.arg(user_id)::bigint)::bool;

-- name: RemoveFeatureTester :execrows
DELETE FROM feature_testers WHERE feature = sqlc.arg(feature)::text AND user_id = sqlc.arg(user_id)::bigint;

-- name: PruneFeatureAccess :execrows
-- What's left of features no longer declared: open for good, their
-- declaration and checks taken out.
DELETE FROM feature_access WHERE NOT (feature = ANY (sqlc.arg(declared)::text[]));

-- name: PruneFeatureTesters :execrows
DELETE FROM feature_testers WHERE NOT (feature = ANY (sqlc.arg(declared)::text[]));

-- A reminder's receipt (R93i): the push service keeps a reminder only until
-- 20:00, and its phone hands its receipt back as it shows it. One the phone
-- never showed is sent again the next day.

-- name: SetNotificationReceipt :exec
UPDATE notification_sends SET receipt = sqlc.arg(receipt)::bytea WHERE id = sqlc.arg(id);

-- name: AwaitNotificationReceipt :exec
-- The push service took it, and keeps it until then.
UPDATE notification_sends SET status = 'delivered', next_attempt_at = sqlc.arg(until)::timestamptz
WHERE id = sqlc.arg(id) AND status = 'sending';

-- name: NotificationReceived :execrows
DELETE FROM notification_sends WHERE receipt = sqlc.arg(receipt)::bytea AND kind = 'reminder';

-- name: ForgetExpiredReminders :execrows
-- Expired with no time left to send it again before its session ends.
DELETE FROM notification_sends
WHERE status = 'delivered' AND next_attempt_at <= sqlc.arg(now)::timestamptz AND send_before <= sqlc.arg(at)::timestamptz;

-- name: RequeueExpiredReminders :execrows
UPDATE notification_sends SET status = 'pending', receipt = NULL, next_attempt_at = sqlc.arg(at)::timestamptz
WHERE status = 'delivered' AND next_attempt_at <= sqlc.arg(now)::timestamptz;

-- name: TemplateDontStoreForUpdate :one
-- R96: a template's "Don't store pages" setting, locked for an admin's change.
SELECT id, name, dont_store FROM templates WHERE id = $1 FOR UPDATE;

-- name: SetTemplateDontStore :exec
UPDATE templates SET dont_store = sqlc.arg(dont_store)::bool WHERE id = sqlc.arg(id)::bigint;

-- name: DontStorePatterns :many
-- R96: the capcodes and patterns of every alias on a "Don't store pages"
-- template: a page to a capcode one of them covers is never stored.
SELECT a.pattern FROM aliases a JOIN templates t ON t.id = a.template_id WHERE t.dont_store ORDER BY a.pattern;

-- name: LockDontStoreShared :exec
-- R96: a page being stored holds this until its transaction ends, and an
-- admin's change that covers more capcodes waits for it (LockDontStore), so
-- no page decided on before the change is committed after it unseen.
SELECT pg_advisory_xact_lock_shared(hashtextextended('dont store', 0));

-- name: LockDontStore :exec
-- R96: an admin's change that covers more capcodes, until it commits.
SELECT pg_advisory_xact_lock(hashtextextended('dont store', 0));

-- name: CapcodeNotStored :one
-- R96: whether an alias on a "Don't store pages" template covers a capcode,
-- read as the page is stored (no cache).
SELECT EXISTS (
    SELECT 1 FROM aliases a JOIN templates t ON t.id = a.template_id
    WHERE t.dont_store AND sqlc.arg(capcode)::text LIKE a.pattern
)::bool;

-- name: CountMessagesMatching :one
-- R96: the stored pages to the capcodes these patterns cover.
SELECT count(*)::bigint FROM messages WHERE capcode LIKE ANY(sqlc.arg(patterns)::text[]);

-- name: ForgetNotificationsMatching :execrows
-- R96: the notifications of the pages to the capcodes these patterns cover,
-- waiting or told, and with them their sends (cascade): none is sent for a
-- page that's to be deleted.
DELETE FROM notifications n USING messages m
WHERE m.id = n.message_id AND m.capcode LIKE ANY(sqlc.arg(patterns)::text[]);

-- name: CancelDeliveriesMatching :execrows
-- R96: integrations' waiting deliveries of those pages are cancelled.
UPDATE deliveries d SET status = 'cancelled', next_attempt_at = NULL, updated_at = now()
FROM messages m
WHERE d.status = 'pending' AND m.id = d.message_id AND m.capcode LIKE ANY(sqlc.arg(patterns)::text[]);

-- name: DeleteNotStoredBatch :one
-- R96: one batch of the deletion's walk: the next pages after after_id whose
-- capcode an alias on a "Don't store pages" template covers now, deleted.
-- Receptions, copies, deliveries, notifications, album and large-event
-- membership, areas and localities go with them (cascade); the search
-- indexes are the table's own. picked is how many were found, last the
-- walk's new place.
WITH picked AS (
    SELECT m.id FROM messages m
    WHERE m.id > sqlc.arg(after_id)::bigint
      AND EXISTS (SELECT 1 FROM aliases a JOIN templates t ON t.id = a.template_id
                  WHERE t.dont_store AND m.capcode LIKE a.pattern)
    ORDER BY m.id
    LIMIT sqlc.arg(batch)::int
), gone AS (
    DELETE FROM messages WHERE id IN (SELECT id FROM picked) RETURNING id
)
SELECT (SELECT count(*) FROM picked)::bigint AS picked,
       (SELECT count(*) FROM gone)::bigint AS deleted,
       COALESCE((SELECT max(id) FROM picked), sqlc.arg(after_id)::bigint)::bigint AS last;

-- name: DeleteNotStoredDiscarded :execrows
-- R96: pages in the probably-noise quarantine (R35i) to those capcodes go too.
DELETE FROM discarded_pages d
WHERE EXISTS (SELECT 1 FROM aliases a JOIN templates t ON t.id = a.template_id
              WHERE t.dont_store AND d.capcode LIKE a.pattern);

-- name: GetDontStoreRun :one
-- R96: the deletion's run, the latest; there's at most one.
SELECT id, state, total, done, after_id, epoch, started_by, started_at, changed_at, finished_at FROM dont_store_runs;

-- name: LockDontStoreRun :one
-- As GetDontStoreRun, locked until the transaction ends.
SELECT id, state, total, done, after_id, epoch, started_by, started_at, changed_at, finished_at FROM dont_store_runs FOR UPDATE;

-- name: CreateDontStoreRun :exec
INSERT INTO dont_store_runs (state, total, started_by) VALUES ('running', sqlc.arg(total)::bigint, sqlc.narg(started_by));

-- name: RestartDontStoreRun :exec
-- From the beginning of the pages again, keeping what it has deleted so
-- far when it hadn't finished (keep_done).
UPDATE dont_store_runs SET state = 'running', total = sqlc.arg(total)::bigint,
    done = CASE WHEN sqlc.arg(keep_done)::bool THEN done ELSE 0 END, after_id = 0, epoch = epoch + 1,
    started_by = sqlc.narg(started_by),
    started_at = CASE WHEN sqlc.arg(keep_done)::bool THEN started_at ELSE now() END,
    changed_at = now(), finished_at = NULL
WHERE id = sqlc.arg(id)::bigint;

-- name: SetDontStoreRunState :exec
UPDATE dont_store_runs SET state = sqlc.arg(state)::text, changed_at = now() WHERE id = sqlc.arg(id)::bigint;

-- name: AdvanceDontStoreRun :exec
-- Where the walk has got: written with the batch it ends.
UPDATE dont_store_runs SET after_id = sqlc.arg(after_id)::bigint, done = done + sqlc.arg(deleted)::bigint
WHERE id = sqlc.arg(id)::bigint;

-- name: FinishDontStoreRun :exec
UPDATE dont_store_runs SET state = 'finished', changed_at = now(), finished_at = now(), total = done
WHERE id = $1;
