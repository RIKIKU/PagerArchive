-- What's in PagerArchive's database that its migrations didn't make (SPEC.md
-- R84q, ADR 0063). Run as the superuser, in PagerArchive's database
-- (postgres), by the backup service before every backup (a warning in its
-- log, which an automatic upgrade's log repeats), by api-role.sh, and by hand
-- with `docker compose exec backup pagerarchive-backup objects`.
--
-- The API's role may create objects beside PagerArchive's tables, which its
-- migrations need: in the schema pagerarchive, or in public on an install whose
-- tables are still there (R84r, ADR 0068). An operator, function, view, cast
-- or conversion that the migrations don't make is something to look into before running anything
-- by hand as the superuser: one line per object, "kind name", sorted, and
-- nothing at all when all is well. A function the migrations make whose body
-- isn't theirs is "changed function". Names only, never a row.
--
-- The functions the migrations make, by signature (without PagerArchive's
-- schema) and definition (the md5 of pg_get_functiondef with "pagerarchive."
-- read as "public.", so it's the same in either schema), are listed below. One
-- of the same name in any other schema isn't theirs. A migration that makes,
-- changes or drops one changes this list: TestA186UnexpectedObjects fails
-- until it's right, and prints what to write.
-- An extension's own objects (PostGIS's, pg_trgm's) are never listed.
SET search_path = pg_catalog, pg_temp;
WITH
home AS (
	SELECT CASE WHEN to_regclass('pagerarchive.goose_db_version') IS NOT NULL THEN 'pagerarchive' ELSE 'public' END AS schema
),
ext AS (SELECT classid, objid FROM pg_depend WHERE deptype = 'e'),
ns AS (
	SELECT oid FROM pg_namespace
	WHERE nspname NOT IN ('pg_catalog', 'information_schema', 'pg_toast') AND nspname !~ '^pg_(temp|toast_temp)_'
),
expected (signature, body) AS (VALUES
	('area_at(text,public.geography)', 'e6e5dd99c89cbc85fc91689ab3088a82'),
	('feature_open(text,text,bigint,text,text)', 'e5aef3ddf90c6f0b7e9a00b614f3ced3'),
	('feature_testers_drop_inactive()', '896604198f0ce01cc51ed241b0798e9d'),
	('insert_jsonb_rows(regclass,jsonb)', '07712150bda46241578514ba71ba69a7'),
	('message_probably_noise(bigint,text,text,timestamp with time zone)', 'e6cd707a2783f4a577fb62c5beb559cd'),
	('message_search_bigrams(text,jsonb)', '4c748785199b3ed5a76bb0774a5ae387'),
	('message_search_text(text,jsonb)', '560b6110f3c614417631a02be91367f9'),
	('report_dirty_alias()', 'e4064e29224f1b94cdc531afe90bb231'),
	('report_dirty_changed()', '7ae648a5fd1e48207c90539899b4d283'),
	('report_dirty_locality_changed()', '83a5479ed38016338816724f5413c003'),
	('report_dirty_locality_new()', '2350cf03761647754599d843137918e8'),
	('report_dirty_locality_old()', '9531854e0e5cd74d1f644d71b9a83f1e'),
	('report_dirty_new()', '68772a63dcacca124bfe3f1d470bd880'),
	('report_dirty_old()', '2e82fcea2e31069683f2ecd2507cc2a7'),
	('report_event_jobs_count(bigint[])', '462d622880d60e82963bee8f44a057a4'),
	('report_event_jobs_moved()', 'c82652e80513c6ccbc5f25cf5c0ae952'),
	('report_event_jobs_new()', 'f632e0b4a7eff3e9b9560429b4f79714'),
	('report_event_jobs_old()', '36df88174b59bdea1193e3c11efc166a'),
	('restore_discarded_page(bigint)', '108a1db10da62455dceb58978e594573'),
	('search_bigrams(text)', '2725f36c8b998e1c2abc49d357e259a4'),
	('search_terms_bigrams(text[])', '2c624d064e96a5186a2315c5f8fac7b9')
),
found AS (
	SELECT CASE WHEN EXISTS (SELECT 1 FROM expected e WHERE format('%s.%s', home.schema, e.signature) = p.oid::regprocedure::text)
		THEN 'changed function' ELSE 'function' END AS kind, p.oid::regprocedure::text AS name
	FROM pg_proc p CROSS JOIN home
	WHERE p.pronamespace IN (SELECT oid FROM ns)
	  AND NOT EXISTS (SELECT 1 FROM ext WHERE ext.classid = 'pg_proc'::regclass AND ext.objid = p.oid)
	  AND NOT EXISTS (SELECT 1 FROM expected e WHERE format('%s.%s', home.schema, e.signature) = p.oid::regprocedure::text
	  AND e.body IS NOT DISTINCT FROM CASE WHEN p.prokind = 'a' THEN NULL ELSE md5(replace(pg_get_functiondef(p.oid), 'pagerarchive.', 'public.')) END)
	UNION ALL
	SELECT 'operator', o.oid::regoperator::text
	FROM pg_operator o
	WHERE o.oprnamespace IN (SELECT oid FROM ns)
	  AND NOT EXISTS (SELECT 1 FROM ext WHERE ext.classid = 'pg_operator'::regclass AND ext.objid = o.oid)
	UNION ALL
	SELECT CASE c.relkind WHEN 'v' THEN 'view' WHEN 'm' THEN 'materialized view' ELSE 'foreign table' END, c.oid::regclass::text
	FROM pg_class c
	WHERE c.relkind IN ('v', 'm', 'f') AND c.relnamespace IN (SELECT oid FROM ns)
	  AND NOT EXISTS (SELECT 1 FROM ext WHERE ext.classid = 'pg_class'::regclass AND ext.objid = c.oid)
	UNION ALL
	SELECT 'cast', format('(%s AS %s)', c.castsource::regtype, c.casttarget::regtype)
	FROM pg_cast c
	WHERE c.oid >= 16384
	  AND NOT EXISTS (SELECT 1 FROM ext WHERE ext.classid = 'pg_cast'::regclass AND ext.objid = c.oid)
	UNION ALL
	SELECT 'conversion', format('%s.%s', c.connamespace::regnamespace, c.conname)
	FROM pg_conversion c
	WHERE c.connamespace IN (SELECT oid FROM ns)
	  AND NOT EXISTS (SELECT 1 FROM ext WHERE ext.classid = 'pg_conversion'::regclass AND ext.objid = c.oid)
)
SELECT format('%s %s', kind, name) FROM found ORDER BY kind, name;
