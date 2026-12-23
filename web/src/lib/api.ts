// Types and calls for the PagerArchive API (internal/server).

import { veil } from './backForward.ts';
import { forget } from './forgetPush.ts';

export type Priority = 'Emergency' | 'Non-emergency' | 'Admin';

export interface Flags {
	parse_failed: boolean;
	address_unsplit: boolean;
	location_mismatch: boolean;
}

export interface Reception {
	client: string;
	received_at: string;
	/** R19a: this copy's own text, when it was a near duplicate whose text
	 * differs from the message's (redacted as the message's is, P1). */
	text?: string;
}

export interface Message {
	id: number;
	capcode: string;
	text: string;
	display_text: string;
	priority: Priority | null;
	heartbeat: boolean;
	sent_at: string;
	alias_id: number | null;
	alias: string | null;
	agency: string | null;
	/** Its template's icon URL (R66). */
	icon: string | null;
	colour: string | null;
	ignored: boolean;
	/** R35h: heard by one receiver only while another was receiving,
	 * matched no format, nothing else to its capcode was really heard. */
	probably_noise: boolean;
	category: string | null;
	format: string | null;
	job_number: string | null;
	event_type: string | null;
	description: string | null;
	address: string | null;
	locality: string | null;
	grid_ref: string | null;
	call_sign: string | null;
	units: string[] | null;
	// R8, ADR 0047: the call signs and roles a page names, apart from its appliances.
	call_signs: string[] | null;
	/** R92a: the fireground channel numbers it names, in text order; null for none. */
	fireground_channels: number[] | null;
	extra: Record<string, string | string[]>;
	labels: Record<string, string>;
	/** R9: what its agency profile calls some of its extra fields, shown in place of their machine names. */
	field_names?: Record<string, string>;
	location: Location | null;
	/** The areas it's in, one of each layer at most, in the profile's order (R88b), derived from where it's placed: left out when it's in none. */
	areas?: AreaRef[];
	/** R35j: where a page that isn't placed (location null) is shown on the map, because its alias names that station; left out otherwise. */
	station?: StationRef;
	flags?: Flags;
	/** Its note in the album listed, if it has one (R82f). */
	note?: string;
	receptions?: Reception[];
}

/** Where a message is placed (R24-R25). "street": no house number, or one not
 * in the dataset, so the street's centroid: approximate (section 14). */
export interface Location {
	lon: number;
	lat: number;
	source: 'address' | 'street' | 'grid';
	approximate: boolean;
}

/** R35j: the station a page that isn't placed is shown at on the map. */
export interface StationRef {
	name: string;
	lon: number;
	lat: number;
}

export interface MapPage {
	messages: Message[];
	truncated: boolean;
	from: string | null;
	to: string | null;
}

export interface Report {
	/** The capcode asked for, or the alias (by name) and the aliases of that name. */
	capcode?: string;
	alias?: string;
	aliases?: { id: number; pattern: string }[];
	from: string;
	to: string;
	categories: { category: string; count: number; codes?: { code: string | null; count: number }[] }[];
	total: number;
}

export interface NightlyResult {
	at: string;
	cutoff: string;
	deleted: number;
	redacted: number;
	ok: boolean;
	error?: string;
}

/** R86a: the nightly backups. "off" is a stack with no backup service. */
export interface BackupStatus {
	state: 'ok' | 'waiting' | 'failed' | 'overdue' | 'off';
	last_run_at: string | null;
	last_good_at: string | null;
	last_good_night?: string;
	last_good_bytes: number;
	nights: number;
	error?: string;
	/** Back up now: what the backup service is doing. "off": it can't be asked here. */
	run: 'idle' | 'queued' | 'running' | 'off';
	requested_at: string | null;
	running_since: string | null;
}

/** R23c: the re-parse, its state and how far it has got (counts and codes only). */
export interface ReparseStatus {
	state: 'idle' | 'running' | 'paused' | 'stopped';
	total: number;
	done: number;
	percent: number;
	/** While it runs: messages a minute, and the seconds left at that rate (null until some are done). */
	per_minute: number;
	eta_seconds: number | null;
	started_at: string | null;
	changed_at: string | null;
	finished_at: string | null;
	/** R23b's reason codes, such as profiles_changed. */
	reasons: string[];
	requests: number;
	patterns: number;
	/** Requests waiting for the next run. */
	waiting: number;
}

/** R35i: a page discarded as probably noise, in quarantine (admins only). */
export interface QuarantinedPage {
	id: number;
	client_id: string;
	client_name: string;
	capcode: string;
	text: string;
	sent_at: string;
	listening: { id: string; name: string }[];
	discarded_at: string;
	remove_after: string;
	why: string;
}

/** R35i: the setting, the rule's numbers and the quarantine, newest first. */
export interface NoiseDiscard {
	discard: boolean;
	since: string | null;
	earlier: boolean;
	hold_minutes: number;
	keep_days: number;
	min_listening: number;
	total: number;
	pages: QuarantinedPage[];
}

/** R96d: the deletion of the stored pages a "Don't store pages" template covers (counts only). */
export interface DontStoreStatus {
	state: 'idle' | 'running' | 'paused' | 'stopped';
	/** Pages to delete, and deleted so far (the last run's while idle). */
	total: number;
	done: number;
	percent: number;
	per_minute: number;
	eta_seconds: number | null;
	started_at: string | null;
	changed_at: string | null;
	finished_at: string | null;
}

/** R96c, R96e: a change that would delete stored pages, refused until confirmed. */
export interface ConfirmDelete {
	error: string;
	code: 'confirm_delete_pages';
	pages: number;
}

/** The confirmation a change needs, if the error is one (R96c, R96e). */
export const confirmDeleteOf = (e: unknown): ConfirmDelete | undefined =>
	e instanceof ApiError && e.body?.code === 'confirm_delete_pages' ? (e.body as unknown as ConfirmDelete) : undefined;

/** R45a: retroactive redaction, its state and how far it has got (counts and codes only). */
export interface RedactionStatus {
	state: 'idle' | 'running' | 'paused' | 'stopped';
	/** Messages to check, and checked so far (the last run's while idle). */
	total: number;
	done: number;
	percent: number;
	/** Messages whose text the run changed. */
	redacted: number;
	/** While it runs: messages checked a minute, and the seconds left at that rate (null until some are done). */
	per_minute: number;
	eta_seconds: number | null;
	started_at: string | null;
	changed_at: string | null;
	finished_at: string | null;
	/** Why it started: rules_changed or started_again ('' before any run). */
	reason: string;
	/** The rules in use aren't yet applied to every stored message. */
	pending: boolean;
}

export interface Upgrade {
	at: string;
	from: string;
	to: string;
}

/** R84h: automatic upgrades, which run on the host; the API only reads their status. */
export interface AutoUpgradeStatus {
	state: 'off' | 'ok' | 'failed' | 'stale' | 'stopped';
	/** What a run is doing now. */
	run: 'idle' | 'checking' | 'verifying' | 'backing-up' | 'upgrading' | 'health-check' | 'rolling-back';
	running_since: string | null;
	enabled_at: string | null;
	disabled_at: string | null;
	last_check_at: string | null;
	last_check_result?: string;
	last_check_note?: string;
	running_version?: string;
	latest_version?: string;
	last_upgrade: Upgrade | null;
	last_failure: (Upgrade & { step: string; reason: string; rolled_back: boolean; restored: boolean; rollback_error?: string; cleared: boolean }) | null;
	failures: number;
	rollbacks: number;
	failed_versions: string[];
	history: (Upgrade & { result: 'upgraded' | 'rolled-back' | 'rollback-failed' | '' })[];
}

export interface Retention {
	days: number;
	default_days: number;
	min_days: number;
	max_days: number;
	next_run: string;
	cutoff: string;
	last_run: NightlyResult | null;
}

/** 409 reply to shortening retention without confirming (R46). */
export interface RetentionConfirm {
	error: string;
	code: 'confirm_cutoff';
	cutoff: string;
	message: string;
}

export interface Meta {
	role: 'admin' | 'user';
	account_url: string;
	/** Authentik's page for adding a passkey, back to Profile after (R44d). */
	passkey_url?: string;
	/** Authentik's user settings, where passkeys are listed and removed. */
	passkeys_url?: string;
	allowed_email_domains: string[];
	time_zone: string;
	categories: string[];
	attribution: string;
	map_tiles: boolean;
	map_attribution: string;
	/** The days of the first and last pages (none when there are none), for the calendar's years. */
	first_page?: string;
	last_page?: string;
	/** Admins only: alias requests waiting for review (R55). */
	waiting_requests?: number;
	/** The build's version, such as "1.9.0" or "1.9.1-dev+abc1234" (12.1): the foot of the menu (R77, R81). */
	version: string;
	/** R88: the network profile's layers of areas with some to show, in its order. */
	areas?: MetaAreas[];
	/** R35j: the network profile's stations, left out when it names none: how many, their credit for the map's credits, and the version of the map's Stations layer (R35k). */
	stations?: { count: number; attribution?: string; version: string };
	/** R92: the radio beside PagerArchive, without a trailing slash; left out when it stands alone. The fireground chips (R92a) and the app switcher read it. */
	radioarchive_url?: string;
	/** R77e: the name the app switcher shows (RADIOARCHIVE_NAME, "Radio" by default), with radioarchive_url only. */
	radioarchive_name?: string;
}

/** One layer of the network's areas (R88): its id, what's shown before each name ("District", making "District 08"), whose data they are, how the map outlines it, how many, and the version of its outlines. */
export interface MetaAreas {
	id: string;
	label: string;
	attribution: string;
	outline: 'solid' | 'dashed' | 'dotted';
	version: string;
	count: number;
}

/** One area a message or a job is in (R88b): its layer's id and its name. */
export interface AreaRef {
	layer: string;
	name: string;
	/** R92f: its dispatch channel, when its layer in the network profile gives it one. */
	dispatch_channel?: number;
}

/** Administration's view of one layer of areas (R88e). */
export interface AdminAreaLayer {
	id: string;
	label: string;
	attribution: string;
	outline: string;
	/** The file's name. */
	source: string;
	/** It has areas to show. */
	loaded: boolean;
	names: string[];
	/** Stored pages' areas of it are still being worked out. */
	pending: boolean;
	/** Why its file didn't load at the last start (R88d). */
	error?: string;
	/** The areas loaded before are shown meanwhile. */
	stale?: boolean;
}

/** "District 08": an area as people see it, with its layer's label (R88b). */
export function areaName(meta: Meta | undefined, a: AreaRef): string {
	const l = meta?.areas?.find((x) => x.id === a.layer);
	return l ? `${l.label} ${a.name}` : a.name;
}


export interface MessagePage {
	messages: Message[];
	next?: string;
	/** After a jump or a page of newer ones: the cursor for newer messages, if there may be any (R81b). */
	newer?: string;
}

/** One of the scrubber's marks (R81b-R81d): a span of time, newest first, and how many messages of the search it holds. */
export interface Mark {
	start: string;
	end: string;
	kind: 'hour' | 'day' | 'week' | 'month' | 'block';
	count: number;
}

export interface Counts {
	marks: Mark[];
	/** false: counting would have taken too long; the marks have no dots. */
	counted: boolean;
}

/** An album (R82, R82f): its creator's alone. */
export interface Album {
	id: number;
	name: string;
	description: string | null;
	messages: number;
	created_at: string;
	updated_at: string;
	/** Retention took its last message and it was kept for its description (R82a). */
	emptied_at: string | null;
}

/** A large event (R87c): no levels or codes (owner, 2026-11-13); its numbers are counted from the pages it still holds. */
export interface LargeEvent {
	id: number;
	start: string;
	/** Its last page's sent time. */
	end: string;
	/** How many pages it holds, all Emergency pages (R87). No appliance count (owner, 2026-11-13). */
	emergency_pages: number;
	jobs: number;
	/** The event's own view only: its job numbers, by first page. */
	job_list?: string[];
	/** R87c, R88b: every area of every layer its pages are in, in the profile's order; none when in none. */
	areas: AreaRef[];
}

export interface UnaliasedCapcode {
	capcode: string;
	messages: number;
	first_seen: string;
	last_seen: string;
}

export interface AliasView {
	id: number;
	pattern: string;
	name: string;
	template_id: number | null;
	template: string | null;
	agency: string | null;
	icon: string | null;
	colour: string | null;
	ignored: boolean;
	/** Admins only (owner, 2026-10-16). */
	history?: HistoryEntry[];
	/** The signed-in user's waiting request for this alias (R56). */
	my_request?: AliasRequest;
}

export interface CapcodeView {
	capcode: string;
	alias_id: number | null;
	messages: number;
	first_seen: string | null;
	last_seen: string | null;
	/** Admins only: entries of deleted aliases for this capcode. */
	history?: HistoryEntry[];
}

/** One change to an alias (R57). Changes map a field to [before, after]. */
export interface HistoryEntry {
	id: number;
	alias_id: number;
	alias_name: string;
	pattern: string;
	action: 'added' | 'changed' | 'deleted';
	changes: Record<string, [unknown, unknown]>;
	source: 'admin' | 'request' | 'cli' | 'import';
	made_by: string;
	requested_by: string | null;
	request_id: number | null;
	at: string;
	/** An entry of a deleted alias that had this capcode or pattern. */
	earlier: boolean;
}

export interface TemplateChoice {
	id: number;
	name: string;
	agency: string;
	icon: string | null;
	colour: string | null;
}

/** A template as admins manage it (R64). */
export interface AdminTemplate {
	id: number;
	name: string;
	agency: string;
	colour: string | null;
	agency_profile: string | null;
	icon: string | null;
	aliases: number;
	/** R64: other templates whose names differ from this one's only in letter case (from before the rule). */
	same_name_as?: string[];
	/** R96: its pages aren't stored (admins only). */
	dont_store: boolean;
}

export interface TemplateInput {
	name: string;
	agency: string;
	colour: string;
	agency_profile: string;
}

export type RequestKind = 'add' | 'change' | 'delete';
export type RequestStatus = 'waiting' | 'approved' | 'rejected' | 'withdrawn' | 'alias_deleted';

export interface AliasSettings {
	pattern: string;
	name: string;
	template_id: number | null;
	template: string | null;
	ignored: boolean;
}

/** A request for a new alias, a change or a deletion (R54-R56). */
export interface AliasRequest {
	id: number;
	kind: RequestKind;
	status: RequestStatus;
	alias_id: number | null;
	pattern: string;
	alias_name: string | null;
	current: AliasSettings | null;
	proposed: {
		name: string | null;
		set_template: boolean;
		template_id: number | null;
		template: string | null;
		ignored: boolean | null;
	};
	note: string | null;
	feedback: string | null;
	changed_since_requested: boolean;
	now_aliased_as: string | null;
	/** Admins only. */
	requested_by?: string;
	reviewed_by?: string;
	created_at: string;
	updated_at: string;
	closed_at: string | null;
}

export interface RequestInput {
	kind?: RequestKind;
	alias_id?: number;
	pattern?: string;
	name?: string | null;
	set_template?: boolean;
	template_id?: number | null;
	ignored?: boolean | null;
	note?: string;
}

export interface AliasInput {
	pattern: string;
	name: string;
	template_id: number | null;
	ignored: boolean;
	/** R96e: the admin has seen how many stored pages this deletes, and goes ahead. */
	confirm_delete?: boolean;
}

export interface AdminAliasRow {
	id: number;
	pattern: string;
	name: string;
	template_id: number | null;
	template: string | null;
	ignored: boolean;
	waiting_requests: number;
}

export interface AdminAlias extends AliasView {
	requests: AliasRequest[];
	integrations: number;
	/** R27b: other aliases with its name, ignoring letter case (from before names were unique). */
	same_name_as?: AliasRef[];
}

/** An alias by its Id, capcode or pattern and name. */
export interface AliasRef {
	id: number;
	pattern: string;
	name: string;
}

/** R27b: a name several aliases share, ignoring letter case, from before names were unique: oldest first. */
export interface SharedName {
	aliases: AliasRef[];
}

export interface AliasDeleted {
	integrations: number;
	requests: number;
}

export interface ClientStatus {
	id: string;
	name: string;
	clock_ahead: boolean;
	last_seen: string | null;
	receiving: boolean;
}

/** The looks a user can choose (R82d): Harbour, the default, and Console. */
export type Look = 'harbour' | 'console';

export interface Me {
	id: number;
	email: string;
	name: string | null;
	role: 'admin' | 'user';
	invited_by: string | null;
	/** The look they chose (R82d), saved on the account. */
	look: Look;
	/** R77f: whether the frame shows them the app switcher (worked out by the server: RadioArchive set, and they're a person, not a service account). */
	show_switcher: boolean;
	/** R94: the features being tried out that are open to them, by key. Absent when none are. */
	features?: string[];
}

/** R77b: the version running, and whether to tell the user of it now (the server records it as told). */
export interface ReleaseSeen {
	version: string;
	show: boolean;
}

/** R77c: whether the side menu shows the new-large-event dot, and when it goes by itself (by the server's clock, now). */
export interface NewLargeEvent {
	new: boolean;
	until?: string;
	now: string;
}

export interface Invitation {
	id: number;
	email: string;
	// link_lost: Authentik no longer has its link, though nobody used or
	// cancelled it (ADR 0021). Pending, expired and link_lost can be resent.
	status: 'pending' | 'expired' | 'link_lost' | 'used' | 'cancelled';
	created_at: string;
	resent_at: string | null;
	expires_at: string;
	used_at: string | null;
	invited_by: string;
	reinvite: boolean;
}

export interface UserRow {
	id: number;
	email: string;
	name: string | null;
	role: 'admin' | 'user';
	status: 'active' | 'deactivated';
	created_at: string;
	deactivated_at: string | null;
	invited_by_id: number | null;
	invited_by: string | null;
	// R44b: their integrations, and how many are paused for failing.
	integrations: number;
	integrations_failing: number;
	// R42c: null unless trusted.
	trusted: TrustedMark | null;
	// R62a: a read-only service account, a tool rather than a person.
	service_account: boolean;
}

// Invite trees (R42a-R42d, ADR 0008). Admins only.

export interface TrustedMark {
	by: string;
	at: string;
}

/** A person's checkbox in a deactivation preview. */
export interface Tick {
	can: boolean;
	why?: 'last admin' | 'you' | 'already deactivated' | 'deleted';
	start: boolean;
}

export interface TreeNode {
	id: number;
	label: string; // "name (email)", or "deleted user"
	name: string | null;
	email: string | null;
	role: 'admin' | 'user';
	status: 'active' | 'deactivated' | 'deleted';
	joined: string;
	trusted: boolean;
	invitations: number; // unused invitations that still work
	service_account: boolean; // R62a
	tick?: Tick; // previews only
	children: TreeNode[];
}

export interface PersonRef {
	id: number;
	label: string;
	deleted: boolean;
}

export interface InviteTree {
	inviter: PersonRef | null;
	root: TreeNode;
}

export interface DeactivationPreview extends InviteTree {
	version: string;
}

export interface TreeDeactivateResult {
	record: number;
	deactivated: number;
	spared: number;
	invitations_cancelled: number;
}

export interface DeactivationRecord {
	id: number;
	at: string;
	by: string;
	root: PersonRef;
	reason: string | null;
	deactivated: PersonRef[];
	spared: PersonRef[];
	invitations_cancelled: number;
}

// Integrations (R47-R51c, ADR 0006).

export type IntegrationKind = 'webhook' | 'mqtt' | 'discord' | 'telegram' | 'pushover' | 'ntfy';
export type Content = 'full' | 'summary';

export interface IntegrationFilter {
	categories?: string[];
	codes?: string[];
	priorities?: string[];
	text?: string;
	call_sign?: string;
	agency?: string;
	job?: string;
	/** R49a: pages at or above one level of an agency profile's level field. */
	level?: LevelFilter | null;
	parse_failed?: boolean;
	address_unsplit?: boolean;
	location_mismatch?: boolean;
}

/** R49a: "<field> at or above <level>" for one agency profile. */
export interface LevelFilter {
	profile: string;
	field: string;
	at_least: string;
}

/** One agency profile's level field, as the integration form offers it (R49a): its levels lowest first. */
export interface LevelChoice {
	profile: string;
	agency: string;
	field: string;
	label: string;
	levels: { value: string; label: string }[];
}

export interface IntegrationConfig {
	target?: string;
	auth_header?: string;
	broker?: string;
	username?: string;
	topic?: string;
	ca_cert?: string;
	ha_discovery?: boolean;
	ha_prefix?: string;
	chat_id?: string;
	server?: string;
	priority?: number | null;
}

/** Secrets are sent, never returned: an empty one keeps the saved value. */
export interface IntegrationSecrets {
	url?: string;
	auth_value?: string;
	password?: string;
	bot_token?: string;
	app_token?: string;
	user_key?: string;
	topic?: string;
	access_token?: string;
}

export interface IntegrationRequest {
	name: string;
	kind: IntegrationKind;
	content: Content | '';
	capcodes: string[];
	alias_ids: number[];
	/** R87d: large events, instead of capcodes and aliases: told of each once, when it opens. */
	large_events?: boolean;
	filter: IntegrationFilter;
	config: IntegrationConfig;
	secrets: IntegrationSecrets;
}

export interface Integration {
	id: number;
	uid: string;
	name: string;
	kind: IntegrationKind;
	content: Content;
	capcodes: string[];
	// The range alias covering each capcode that one covers (R48).
	covered_by: Record<string, string>;
	aliases: { id: number; pattern: string; name: string }[];
	large_events: boolean;
	filter: IntegrationFilter;
	config: IntegrationConfig;
	secrets_set: Record<string, boolean>;
	secrets_error?: string;
	status: 'active' | 'paused';
	paused_by: 'failing' | 'owner' | 'admin' | null;
	paused_at: string | null;
	failed_pages: number;
	last_error: string | null;
	last_error_at: string | null;
	last_delivered_at: string | null;
	created_at: string;
	updated_at: string;
	discovery?: { ok: boolean; message: string };
}

export interface Delivery {
	message_id: number;
	/** A large event's delivery (R87d). */
	event_id?: number;
	capcode: string;
	sent_at: string;
	status: 'pending' | 'delivered' | 'failed' | 'too_old' | 'cancelled';
	attempts: number;
	last_result: string | null;
	last_error: string | null;
	delivered_at: string | null;
	created_at: string;
	updated_at: string;
}

export interface TestResult {
	ok: boolean;
	result: string;
	error?: string;
	took_ms: number;
}

export interface AdminIntegration {
	id: number;
	name: string;
	kind: IntegrationKind;
	status: 'active' | 'paused';
	paused_by: 'failing' | 'owner' | 'admin' | null;
	last_delivered_at: string | null;
	created_at: string;
}

// What the selection field offers (R48): an alias, or a capcode with the
// range alias covering it.
export interface Suggestion {
	kind: 'alias' | 'capcode';
	alias_id?: number;
	name?: string;
	pattern?: string;
	range?: boolean;
	capcode?: string;
	covered_by?: string;
}

// One user's page in Administration (R44b).
export interface AdminUser {
	user: UserRow;
	integrations: AdminIntegration[];
	tree: InviteTree;
	deactivations: DeactivationRecord[];
}

export class ApiError extends Error {
	constructor(
		public status: number,
		message: string,
		public body?: { error?: string; code?: string; [k: string]: unknown }
	) {
		super(message);
	}
}

/**
 * Sends the browser to sign in, and back here afterwards. While the first
 * admin can still be set up, it goes to /signin instead, so a new install's
 * "Set up the first admin" button is seen (R44). Only the first call acts:
 * several requests can fail at once, and a later one's status check, cut
 * off by the first one's navigation, mustn't send the browser elsewhere.
 */
let signingIn: Promise<void> | undefined;
export function signIn() {
	if (location.pathname.startsWith('/signin')) return;
	signingIn ??= goSignIn();
}

async function goSignIn() {
	const firstAdmin = await fetch('/auth/status', { headers: { Accept: 'application/json' } })
		.then((r) => (r.ok ? (r.json() as Promise<{ first_admin_setup: boolean }>) : undefined))
		.then((s) => s?.first_admin_setup === true)
		.catch(() => false);
	if (firstAdmin) location.assign('/signin');
	else location.assign(`/auth/login?return=${encodeURIComponent(location.pathname + location.search)}`);
}

// A Blob (a file) is sent as it is; anything else as JSON.
async function request<T>(method: string, path: string, body?: unknown, signal?: AbortSignal): Promise<T> {
	const file = body instanceof Blob;
	const res = await fetch(path, {
		method,
		headers:
			body === undefined
				? { Accept: 'application/json' }
				: { Accept: 'application/json', 'Content-Type': file ? 'application/octet-stream' : 'application/json' },
		body: body === undefined ? undefined : file ? body : JSON.stringify(body),
		signal
	});
	if (res.status === 401 && path.startsWith('/api/')) signIn();
	if (!res.ok) {
		let msg = `${res.status} ${res.statusText}`;
		let b;
		try {
			b = await res.json();
			if (b?.error) msg = b.error;
		} catch {
			// not JSON
		}
		throw new ApiError(res.status, msg, b);
	}
	if (res.status === 204) return undefined as T;
	return res.json() as Promise<T>;
}

const get = <T>(path: string, signal?: AbortSignal) => request<T>('GET', path, undefined, signal);

/** R33c: a search stopped for taking too long, or refused with several already running: worth trying again. */
export const searchStopped = (e: unknown) => e instanceof ApiError && (e.body?.code === 'search_too_slow' || e.body?.code === 'too_many_searches');

/** R92g: the radio's live channels; channels null: no good list yet (every channel is linked). */
export type LiveChannels = { channels: number[] | null; as_of?: string };

/** One thing on a person's notification list (R93a): an alias, or a capcode inside a range (alias_id is null). */
export interface NotificationEntry {
	id: number;
	alias_id: number | null;
	name: string;
	capcode: string;
	agency: string | null;
	/** The range alias a capcode on its own is inside. */
	range?: string;
	per_day: number;
	paused: boolean;
	/** Its filter (R93j): the event categories unticked, of those offered. None: every page is sent. */
	categories_off: string[];
}

export interface Notifications {
	enabled: boolean;
	public_key?: string;
	delay_minutes: number;
	/** This browser's: endpoint is its push address's SHA-256. */
	device: { on: boolean; endpoint?: string };
	large_events: boolean;
	large_events_last_week: number;
	entries: NotificationEntry[];
	/** The network profile's event categories, which each entry's filter offers as ticks (R93j). */
	categories: string[];
	per_day: number;
	/** Taken off because their alias was deleted. */
	removed: string[];
}

/** The admins' notification settings (R93c). Who can see notifications is on the Features page (R94). */
export interface NotificationSettings {
	delay_minutes: number;
}

/** R94: who can see a feature being tried out. */
export type FeatureAccess = 'off' | 'admins' | 'testers' | 'everyone';

/** R94: a feature being tried out, on the Features page. testers is null for a service account, which isn't told who they are. */
export interface FeatureState {
	key: string;
	name: string;
	description: string;
	access: FeatureAccess;
	testers: { id: number; name: string }[] | null;
}

export interface FoundNotification {
	alias_id: number | null;
	name: string;
	capcode: string;
	agency: string | null;
	range?: string;
	per_day: number;
	/** Its entry, if it's on the list already. */
	entry_id: number | null;
}

export interface NotificationSearch {
	results: FoundNotification[];
	total: number;
	/** The capcode asked for, if no alias covers it. */
	no_alias?: string;
}

let metaPromise: Promise<Meta> | undefined;
let mePromise: Promise<Me> | undefined;

export const api = {
	meta: () => (metaPromise ??= get<Meta>('/api/v1/meta')),
	// R92g: the radio's last good list of live channels (null before one), for those who see the Listen link.
	liveChannels: () => get<LiveChannels>('/api/v1/radio/live-channels'),
	// Meta again, e.g. after a live connection reconnects (a role change ends it).
	refreshMeta: () => {
		metaPromise = undefined;
		return api.meta();
	},
	// R33c: a search takes a signal, so one nobody waits for any more is
	// dropped, and the server stops it.
	messages: (query: URLSearchParams, before?: string, signal?: AbortSignal) => {
		const q = new URLSearchParams(query);
		if (before) q.set('before', before);
		return get<MessagePage>(`/api/v1/messages?${q}`, signal);
	},
	/** R81b: the messages sent before a time (a jump), or the page just newer
	 * than a cursor. */
	messagesAt: (query: URLSearchParams, at: string, signal?: AbortSignal) => {
		const q = new URLSearchParams(query);
		q.set('at', at);
		return get<MessagePage>(`/api/v1/messages?${q}`, signal);
	},
	messagesAfter: (query: URLSearchParams, after: string, signal?: AbortSignal) => {
		const q = new URLSearchParams(query);
		q.set('after', after);
		return get<MessagePage>(`/api/v1/messages?${q}`, signal);
	},
	/** R81b-R81d: the scrubber's marks for a search; hour zooms into one. */
	counts: (query: URLSearchParams, hour?: string, signal?: AbortSignal) => {
		const q = new URLSearchParams(query);
		if (hour) q.set('hour', hour);
		return get<Counts>(`/api/v1/messages/counts?${q}`, signal);
	},
	message: (id: string | number) => get<Message>(`/api/v1/messages/${encodeURIComponent(id)}`),
	// Large events (R87c).
	largeEvents: (before?: string) => get<{ events: LargeEvent[]; next?: string }>(`/api/v1/large-events${before ? `?before=${encodeURIComponent(before)}` : ''}`),
	largeEvent: (id: string | number) => get<LargeEvent>(`/api/v1/large-events/${encodeURIComponent(id)}`),
	largeEventAreas: (id: string | number) => get<{ areas: AreaRef[] }>(`/api/v1/large-events/${encodeURIComponent(id)}/areas`),
	largeEventSettings: () => get<{ job_pages: number }>('/api/v1/admin/large-events'),
	setLargeEventSettings: (pages: number) =>
		request<{ job_pages: number }>('PUT', '/api/v1/admin/large-events', { job_pages: pages }),
	// Notifications (R93-R93i).
	notifications: () => get<Notifications>('/api/v1/notifications'),
	findNotifications: (q: string) => get<NotificationSearch>(`/api/v1/notifications/search?q=${encodeURIComponent(q)}`),
	addNotification: (e: { alias_id?: number; capcode?: string; paused?: boolean; categories_off?: string[] }) => request<{ id: number }>('POST', '/api/v1/notifications/entries', e),
	pauseNotification: (id: number, paused: boolean) => request<void>('PATCH', `/api/v1/notifications/entries/${id}`, { paused }),
	filterNotification: (id: number, categories_off: string[]) => request<void>('PATCH', `/api/v1/notifications/entries/${id}`, { categories_off }),
	removeNotification: (id: number) => request<void>('DELETE', `/api/v1/notifications/entries/${id}`),
	clearRemovedNotifications: () => request<void>('DELETE', '/api/v1/notifications/removed'),
	setLargeEventNotifications: (on: boolean) => request<void>('PUT', '/api/v1/notifications/large-events', { on }),
	turnOnDevice: (public_key: string, { endpoint, keys }: PushSubscriptionJSON) =>
		request<void>('PUT', '/api/v1/notifications/device', { public_key, subscription: { endpoint, keys } }),
	turnOffDevice: () => request<void>('DELETE', '/api/v1/notifications/device'),
	notificationSettings: () => get<NotificationSettings>('/api/v1/admin/notifications'),
	setNotificationSettings: (s: NotificationSettings) => request<NotificationSettings>('PUT', '/api/v1/admin/notifications', s),
	// R94: features being tried out.
	features: () => get<{ features: FeatureState[] }>('/api/v1/admin/features').then((p) => p.features),
	setFeatureAccess: (key: string, access: FeatureAccess) => request<FeatureState>('PUT', `/api/v1/admin/features/${encodeURIComponent(key)}`, { access }),
	addFeatureTester: (key: string, id: number) => request<FeatureState>('PUT', `/api/v1/admin/features/${encodeURIComponent(key)}/testers/${id}`),
	removeFeatureTester: (key: string, id: number) => request<FeatureState>('DELETE', `/api/v1/admin/features/${encodeURIComponent(key)}/testers/${id}`),
	// Albums (R82-R82f).
	albums: () => get<Album[]>('/api/v1/albums'),
	album: (id: string | number) => get<Album>(`/api/v1/albums/${encodeURIComponent(id)}`),
	createAlbum: (name: string, description: string) => request<Album>('POST', '/api/v1/albums', { name, description }),
	updateAlbum: (id: number, change: { name?: string; description?: string }) => request<Album>('PATCH', `/api/v1/albums/${id}`, change),
	deleteAlbum: (id: number) => request<void>('DELETE', `/api/v1/albums/${id}`),
	addToAlbum: (album: number, message: number) => request<void>('PUT', `/api/v1/albums/${album}/messages/${message}`),
	removeFromAlbum: (album: number, message: number) => request<void>('DELETE', `/api/v1/albums/${album}/messages/${message}`),
	setNote: (album: number, message: number, note: string) =>
		request<{ note: string | null }>('PUT', `/api/v1/albums/${album}/messages/${message}/note`, { note }),
	messageAlbums: (message: number | string) => get<{ albums: number[] }>(`/api/v1/messages/${encodeURIComponent(message)}/albums`),
	/** The print sheet's messages (R67): in the order asked, and the IDs of
	 * those that no longer exist. At most MAX_SHEET IDs. */
	messagesById: (ids: number[]) =>
		get<{ messages: Message[]; missing: number[] }>(
			`/api/v1/messages/by-id?${new URLSearchParams(ids.map((id) => ['id', String(id)]))}`
		),
	job: (job: string) =>
		get<{ job_number: string; messages: Message[] }>(`/api/v1/jobs/${encodeURIComponent(job)}`),
	/** R88b: the areas a job's pages are in, each layer's, in the profile's order. */
	jobAreas: (job: string) => get<{ areas: AreaRef[] }>(`/api/v1/jobs/${encodeURIComponent(job)}/areas`),
	/** R88e: each layer of areas, for Administration. */
	adminAreas: () => get<{ layers: AdminAreaLayer[] }>('/api/v1/admin/areas'),
	unaliased: () => get<UnaliasedCapcode[]>('/api/v1/capcodes/unaliased'),
	/** R33a: every alias name, agency and call sign, which the search box
	 *  suggests from (asked for once: searchValues.ts). */
	searchValues: () => get<{ alias: string[]; agency: string[]; call_sign: string[] }>('/api/v1/search/values'),
	capcode: (capcode: string) => get<CapcodeView>(`/api/v1/capcodes/${encodeURIComponent(capcode)}`),
	alias: (id: string | number) => get<AliasView>(`/api/v1/aliases/${encodeURIComponent(id)}`),
	clients: () => get<ClientStatus[]>('/api/v1/admin/clients'),
	map: (query: URLSearchParams, signal?: AbortSignal) => get<MapPage>(`/api/v1/map?${query}`, signal),
	/** R38: for one capcode, or one alias (by name) and every capcode it covers. */
	report: (what: { capcode: string } | { alias: string }, from: string, to: string) =>
		get<Report>(`/api/v1/reports/capcode?${new URLSearchParams({ ...what, from, to })}`),
	retention: () => get<Retention>('/api/v1/admin/retention'),
	backup: () => get<BackupStatus>('/api/v1/admin/backup'),
	/** Back up now (R86a): the backup service starts it within a minute. */
	backUpNow: () => request<BackupStatus>('POST', '/api/v1/admin/backup'),
	/** R84h: what the host's automatic upgrades last did. */
	autoUpgrade: () => get<AutoUpgradeStatus>('/api/v1/admin/auto-upgrade'),
	/** R23c: the re-parse, and an admin's pause, resume, stop and start again. */
	reparse: () => get<ReparseStatus>('/api/v1/admin/reparse'),
	reparseAction: (action: 'pause' | 'resume' | 'stop' | 'start') => request<ReparseStatus>('POST', `/api/v1/admin/reparse/${action}`),
	/** R45a: retroactive redaction, and an admin's pause, resume, stop and start again. */
	redaction: () => get<RedactionStatus>('/api/v1/admin/redaction'),
	redactionAction: (action: 'pause' | 'resume' | 'stop' | 'start') => request<RedactionStatus>('POST', `/api/v1/admin/redaction/${action}`),
	/** R35i: discarding probably noise, and its quarantine. */
	noise: () => get<NoiseDiscard>('/api/v1/admin/noise'),
	setNoise: (discard: boolean, earlier: boolean) => request<NoiseDiscard>('PUT', '/api/v1/admin/noise', { discard, earlier }),
	restoreNoise: (id: number) => request<{ id: number }>('POST', `/api/v1/admin/noise/${id}/restore`),
	/** Saves a retention period; a shorter one needs the shown cut-off date
	 * confirmed, else the reply is the RetentionConfirm to show (R46). */
	setRetention: async (days: number, confirm_cutoff?: string): Promise<Retention | RetentionConfirm> => {
		try {
			return await request<Retention>('PUT', '/api/v1/admin/retention', { days, confirm_cutoff });
		} catch (e) {
			if (e instanceof ApiError && e.body?.code === 'confirm_cutoff') return e.body as unknown as RetentionConfirm;
			throw e;
		}
	},

	// Accounts (R40-R44).
	me: (fresh = false) => (fresh || !mePromise ? (mePromise = get<Me>('/api/v1/me')) : mePromise),
	deleteMe: () => request<void>('DELETE', '/api/v1/me'),
	/** R82d: saves the user's look on their account. */
	setLook: (look: Look) => request<Me>('PATCH', '/api/v1/me', { look }).then((m) => ((mePromise = Promise.resolve(m)), m)),
	/** R77b: whether to show the "New release" notice; asking records it as told. */
	releaseSeen: () => request<ReleaseSeen>('POST', '/api/v1/me/release-seen'),
	largeEventsSeen: () => request<NewLargeEvent>('POST', '/api/v1/me/large-events-seen'),
	newLargeEvent: () => get<NewLargeEvent>('/api/v1/me/new-large-event'),
	invitations: () => get<Invitation[]>('/api/v1/invitations'),
	invite: (email: string) => request<Invitation>('POST', '/api/v1/invitations', { email }),
	cancelInvitation: (id: number) => request<void>('DELETE', `/api/v1/invitations/${id}`),
	/** R43d: a new link and a new 7 days; the old link stops working. */
	resendInvitation: (id: number) => request<Invitation>('POST', `/api/v1/invitations/${id}/resend`, {}),
	users: () => get<UserRow[]>('/api/v1/admin/users'),
	allInvitations: () => get<Invitation[]>('/api/v1/admin/invitations'),
	userInvitations: (id: number | string) => get<Invitation[]>(`/api/v1/admin/users/${encodeURIComponent(id)}/invitations`),
	deactivate: (id: number) => request<{ deactivated: number }>('POST', `/api/v1/admin/users/${id}/deactivate`, {}),
	deactivationPreview: (id: number | string) =>
		get<DeactivationPreview>(`/api/v1/admin/users/${encodeURIComponent(id)}/deactivation-preview`),
	/** Confirms a preview (R42b). A tree that changed since is refused with
	 * code "tree_changed" and the updated preview in the ApiError's body. */
	deactivateTree: (id: number, version: string, ticked: number[], reason: string) =>
		request<TreeDeactivateResult>('POST', `/api/v1/admin/users/${id}/deactivate-tree`, { version, ticked, reason }),
	setTrusted: (id: number, trusted: boolean) => request<void>('PUT', `/api/v1/admin/users/${id}/trusted`, { trusted }),
	reactivate: (id: number) => request<void>('POST', `/api/v1/admin/users/${id}/reactivate`),
	setRole: (id: number, role: 'admin' | 'user') => request<void>('PUT', `/api/v1/admin/users/${id}/role`, { role }),
	// Integrations (R47-R51c).
	selection: (q: string) => get<Suggestion[]>(`/api/v1/integrations/selection?q=${encodeURIComponent(q)}`),
	integrationLevels: () => get<LevelChoice[]>('/api/v1/integrations/levels'),
	integrations: () => get<{ enabled: boolean; integrations: Integration[] }>('/api/v1/integrations'),
	createIntegration: (r: IntegrationRequest) => request<Integration>('POST', '/api/v1/integrations', r),
	updateIntegration: (id: number, r: IntegrationRequest) => request<Integration>('PUT', `/api/v1/integrations/${id}`, r),
	deleteIntegration: (id: number) => request<void>('DELETE', `/api/v1/integrations/${id}`),
	testIntegration: (id: number) => request<TestResult>('POST', `/api/v1/integrations/${id}/test`),
	pauseIntegration: (id: number) => request<void>('POST', `/api/v1/integrations/${id}/pause`),
	resumeIntegration: (id: number) => request<void>('POST', `/api/v1/integrations/${id}/resume`),
	deliveries: (id: number) => get<Delivery[]>(`/api/v1/integrations/${id}/deliveries`),
	adminUser: (id: number | string) => get<AdminUser>(`/api/v1/admin/users/${encodeURIComponent(id)}`),
	adminPauseIntegration: (id: number) => request<void>('POST', `/api/v1/admin/integrations/${id}/pause`),
	adminResumeIntegration: (id: number) => request<void>('POST', `/api/v1/admin/integrations/${id}/resume`),
	allowList: () => get<{ entries: string[] }>('/api/v1/admin/integration-hosts'),
	setAllowList: (entries: string[]) => request<{ entries: string[] }>('PUT', '/api/v1/admin/integration-hosts', { entries }),
	// Aliases in the browser (R53-R58).
	/** Fresh, not cached: the count on the Admin link (R55). */
	waitingRequests: () => get<Meta>('/api/v1/meta').then((m) => m.waiting_requests ?? 0),
	templates: () => get<TemplateChoice[]>('/api/v1/templates'),
	myRequests: () => get<AliasRequest[]>('/api/v1/alias-requests'),
	submitRequest: (r: RequestInput) => request<{ id: number }>('POST', '/api/v1/alias-requests', r),
	editRequest: (id: number, r: RequestInput) => request<void>('PUT', `/api/v1/alias-requests/${id}`, r),
	withdrawRequest: (id: number) => request<void>('POST', `/api/v1/alias-requests/${id}/withdraw`),
	adminRequests: (status: 'waiting' | 'closed') => get<AliasRequest[]>(`/api/v1/admin/alias-requests?status=${status}`),
	approveRequest: (id: number, confirm_delete = false) =>
		request<void>('POST', `/api/v1/admin/alias-requests/${id}/approve`, confirm_delete ? { confirm_delete } : undefined),
	rejectRequest: (id: number, feedback: string) =>
		request<void>('POST', `/api/v1/admin/alias-requests/${id}/reject`, { feedback }),
	adminAliases: (q: string) =>
		get<{ aliases: AdminAliasRow[]; more: boolean }>(`/api/v1/admin/aliases?q=${encodeURIComponent(q)}`),
	sharedNames: () => get<SharedName[]>('/api/v1/admin/aliases/shared-names'),
	adminAlias: (id: number | string) => get<AdminAlias>(`/api/v1/admin/aliases/${encodeURIComponent(id)}`),
	createAlias: (a: AliasInput) => request<{ id: number }>('POST', '/api/v1/admin/aliases', a),
	editAlias: (id: number, a: AliasInput) => request<void>('PUT', `/api/v1/admin/aliases/${id}`, a),
	deleteAlias: (id: number) => request<AliasDeleted>('DELETE', `/api/v1/admin/aliases/${id}`),
	// Templates and their icons (R64-R66).
	adminTemplates: () => get<AdminTemplate[]>('/api/v1/admin/templates'),
	/** R96: turns a template's "Don't store pages" on or off; turning it on is refused (ConfirmDelete) until confirmed. */
	setDontStore: (id: number, dont_store: boolean, confirm: boolean) =>
		request<{ changed: boolean; pages: number }>('PUT', `/api/v1/admin/templates/${id}/dont-store`, { dont_store, confirm }),
	/** R96d: the deletion, and an admin's pause, resume, stop and start again. */
	dontStore: () => get<DontStoreStatus>('/api/v1/admin/dont-store'),
	dontStoreAction: (action: 'pause' | 'resume' | 'stop' | 'start') => request<DontStoreStatus>('POST', `/api/v1/admin/dont-store/${action}`),
	agencyProfiles: () => get<string[]>('/api/v1/admin/agency-profiles'),
	createTemplate: (t: TemplateInput) => request<{ id: number }>('POST', '/api/v1/admin/templates', t),
	editTemplate: (id: number, t: TemplateInput) => request<void>('PATCH', `/api/v1/admin/templates/${id}`, t),
	deleteTemplate: (id: number) => request<void>('DELETE', `/api/v1/admin/templates/${id}`),
	/** Uploads an icon file; the server checks and converts it (R65). */
	setIcon: (id: number, file: File) => request<{ icon: string }>('PUT', `/api/v1/admin/templates/${id}/icon`, file),
	removeIcon: (id: number) => request<void>('DELETE', `/api/v1/admin/templates/${id}/icon`),
	authStatus: () => get<{ first_admin_setup: boolean }>('/auth/status'),
	firstAdmin: async () => {
		const r = await request<{ redirect: string }>('POST', '/auth/first-admin');
		location.assign(r.redirect);
	},
	signOut: async () => {
		const r = await request<{ redirect: string }>('POST', '/auth/logout');
		// R93f: nor are this person's notifications left for the next one.
		await forget();
		// R40c: the page leaves blank, so Back can't bring it back as it was.
		veil();
		location.assign(r.redirect);
	}
};
