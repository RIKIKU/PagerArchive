-- Moves PagerArchive's tables, functions and types from the public schema to
-- one of their own, pagerarchive, or back (SPEC.md R84r, ADR 0068). Run as the
-- superuser, in PagerArchive's database (postgres), in one transaction that
-- api-role.sql then follows in, by `api-role.sh own-schema`. Never by an
-- upgrade, and never by the API. Plain SQL, so the API's tests run it as it is.
--
-- Only the catalogue changes: no row is read or rewritten, whatever the
-- archive's size. It needs an ACCESS EXCLUSIVE lock on every table for that
-- moment, so whoever runs it sets a lock_timeout. The API can stay up: its
-- search path has both schemas, and its queries find the tables by name again.
--
-- The schema is made here, with the tables, and never on its own: an API that
-- found it empty while the tables are in public would make a new, empty
-- archive in it.
--
-- pagerarchive.move_to: 'pagerarchive' (the default) or 'public', the way back.
--
-- R84q, ADR 0063: nothing here looks in public for what it calls.
SET search_path = pg_catalog, pg_temp;

DO $move$
DECLARE
	dst text := coalesce(nullif(current_setting('pagerarchive.move_to', true), ''), 'pagerarchive');
	src text;
	o record;
	n int;
BEGIN
	IF dst NOT IN ('pagerarchive', 'public') THEN
		RAISE EXCEPTION 'pagerarchive.move_to must be pagerarchive or public';
	END IF;
	src := CASE dst WHEN 'public' THEN 'pagerarchive' ELSE 'public' END;
	IF to_regclass(format('%I.goose_db_version', dst)) IS NOT NULL THEN
		IF to_regclass(format('%I.goose_db_version', src)) IS NOT NULL THEN
			RAISE EXCEPTION 'PagerArchive''s tables are in both schemas';
		END IF;
		RETURN; -- there already
	END IF;
	IF to_regclass(format('%I.goose_db_version', src)) IS NULL THEN
		RAISE EXCEPTION 'PagerArchive''s tables aren''t here';
	END IF;

	IF dst = 'pagerarchive' THEN
		IF to_regnamespace('pagerarchive') IS NULL THEN
			CREATE SCHEMA pagerarchive AUTHORIZATION pagerarchive;
		ELSE
			ALTER SCHEMA pagerarchive OWNER TO pagerarchive;
		END IF;
	END IF;

	-- Every table locked first, in one go, so the moves below wait for nothing.
	FOR o IN
		SELECT c.relname FROM pg_class c
		WHERE c.relnamespace = to_regnamespace(src) AND c.relkind IN ('r', 'p')
		  AND NOT EXISTS (SELECT 1 FROM pg_depend d WHERE d.classid = 'pg_class'::regclass AND d.objid = c.oid AND d.deptype = 'e')
		ORDER BY c.relname
	LOOP
		EXECUTE format('LOCK TABLE %I.%I IN ACCESS EXCLUSIVE MODE', src, o.relname);
	END LOOP;

	-- Tables, with their indexes, constraints, triggers, row types and the
	-- sequences their identity columns own; then views and sequences of their
	-- own. An extension's (PostGIS's spatial_ref_sys) stay.
	FOR o IN
		SELECT c.relname, c.relkind FROM pg_class c
		WHERE c.relnamespace = to_regnamespace(src) AND c.relkind IN ('r', 'p', 'v', 'm', 'f', 'S')
		  AND NOT EXISTS (SELECT 1 FROM pg_depend d WHERE d.classid = 'pg_class'::regclass AND d.objid = c.oid AND d.deptype = 'e')
		  AND NOT (c.relkind = 'S' AND EXISTS (SELECT 1 FROM pg_depend d WHERE d.classid = 'pg_class'::regclass AND d.objid = c.oid AND d.deptype IN ('a', 'i')))
	LOOP
		EXECUTE format('ALTER %s %I.%I SET SCHEMA %I',
			CASE o.relkind WHEN 'v' THEN 'VIEW' WHEN 'm' THEN 'MATERIALIZED VIEW' WHEN 'f' THEN 'FOREIGN TABLE' WHEN 'S' THEN 'SEQUENCE' ELSE 'TABLE' END,
			src, o.relname, dst);
	END LOOP;
	FOR o IN
		SELECT p.oid, p.prokind FROM pg_proc p
		WHERE p.pronamespace = to_regnamespace(src)
		  AND NOT EXISTS (SELECT 1 FROM pg_depend d WHERE d.classid = 'pg_proc'::regclass AND d.objid = p.oid AND d.deptype = 'e')
	LOOP
		EXECUTE format('ALTER %s %s SET SCHEMA %I',
			CASE o.prokind WHEN 'p' THEN 'PROCEDURE' WHEN 'a' THEN 'AGGREGATE' ELSE 'FUNCTION' END,
			o.oid::regprocedure, dst);
	END LOOP;
	FOR o IN
		SELECT t.oid FROM pg_type t
		WHERE t.typnamespace = to_regnamespace(src)
		  AND (t.typtype IN ('e', 'd', 'r') OR (t.typtype = 'c' AND (SELECT relkind FROM pg_class WHERE oid = t.typrelid) = 'c'))
		  AND NOT EXISTS (SELECT 1 FROM pg_depend d WHERE d.classid = 'pg_type'::regclass AND d.objid = t.oid AND d.deptype = 'e')
	LOOP
		EXECUTE format('ALTER TYPE %s SET SCHEMA %I', o.oid::regtype, dst);
	END LOOP;
	FOR o IN SELECT s.stxname FROM pg_statistic_ext s WHERE s.stxnamespace = to_regnamespace(src) LOOP
		EXECUTE format('ALTER STATISTICS %I.%I SET SCHEMA %I', src, o.stxname, dst);
	END LOOP;

	-- Nothing of the role's is left behind: an operator, say, which no
	-- migration makes. unexpected-objects.sql names it.
	SELECT count(*) INTO n FROM pg_shdepend s JOIN pg_depend d ON d.classid = s.classid AND d.objid = s.objid
	WHERE s.dbid = (SELECT oid FROM pg_database WHERE datname = current_database())
	  AND s.refclassid = 'pg_authid'::regclass AND s.refobjid = 'pagerarchive'::regrole AND s.deptype = 'o'
	  AND d.refclassid = 'pg_namespace'::regclass AND d.refobjid = to_regnamespace(src);
	IF n > 0 THEN
		RAISE EXCEPTION '% objects that PagerArchive''s migrations don''t make would be left in the schema %', n, src;
	END IF;
	IF dst = 'public' THEN
		DROP SCHEMA pagerarchive; -- fails if anything is left in it
	END IF;
END
$move$;
