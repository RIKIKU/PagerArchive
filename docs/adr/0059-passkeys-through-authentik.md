# ADR 0059: Passkeys through Authentik's identification stage

## Status

Status: Proposed (the implementer's calls, 2026-12-09), for the owner's review on the pull request. The owner decided on 2026-12-09 that passkeys are passwordless, optional and added from Profile ("Yep sounds good to me"). SPEC.md R44d; A178, A179. No migration. Blueprint and UI only, so a release with it is a minor version (`feature`).

## Context

PagerArchive signs in through its own Authentik (2026.11), with the blueprint `deploy/authentik/blueprints/pagerarchive.yaml`: an identification stage (email), then its own password stage, guarded by the lock (R44a: the `pagerarchive-not-locked` policy on the password binding and a deny stage after it), then Authentik's administrators' second factor, then the login stage. RadioArchive's client signs in with the same flow, `pagerarchive-authentication`, and so do the PowerShell module's (browser and device code) and the Android app (a Custom Tab).

Authentik 2026.11 offers passkeys three ways:

1. **On the identification stage** (`webauthn_stage`, 2025.x on). The stage sends a WebAuthn challenge with no user (an empty `allowCredentials`), and its page asks the browser for a credential with **conditional mediation**: the browser offers a passkey it holds for the host in the email field's autofill, and shows nothing when it holds none. A passkey answered there sets the pending user to the device's owner, marks the plan's `auth_method` as `auth_webauthn_pwl`, and ends the stage. The stages after it still run.
2. **A separate passwordless flow** (`passwordless_flow` on the identification stage): a "Use a security key" button, shown to everyone, leading to a flow of its own with an authenticator validation stage and no user.
3. **A validation stage after the identification stage** as a second factor, which isn't passwordless.

## Decisions

### 1. The identification stage's passkeys, in the same flow

The identification stage gets `webauthn_stage: pagerarchive-passkey-validate`, an authenticator validation stage bound in no flow, used only for its WebAuthn settings: device class `webauthn`, user verification **required** (so a passkey is something you have and something you are or know, as a fingerprint, face or PIN is).

Why not the separate flow (2): its button is on everyone's sign-in page, so people without a passkey would see a change (the owner: optional, nothing changes for someone without one), and its label ("Use a security key") is Authentik's, not ours. It would also be a second sign-in flow to keep the lock, the administrators' second factor and the login in step with, and every OIDC client names `pagerarchive-authentication` as its flow. In the same flow, everything after identification applies to a passkey exactly as to a password, and RadioArchive, the PowerShell module and the Android app get it with no change of theirs.

What it costs: there's no visible button. The browser offers the passkey when the email field is chosen (all current browsers support conditional mediation: Chrome and Edge, Safari, Firefox, and Chrome Custom Tabs on Android). Profile says so ("On the sign-in page, choose the email field").

### 2. The password page is skipped for a passkey; the lock isn't

The password stage's binding gets a second policy, `pagerarchive-password-needed` (false when `auth_method` is `auth_webauthn_pwl`), with `policy_engine_mode: all`. Authentik evaluates every policy bound to a binding (it doesn't stop at the first failure), so `pagerarchive-not-locked` still runs on every sign-in, passkey or not, and still marks a locked account for the deny stage after it. So:

- password: as before;
- passkey, not locked: the password stage is skipped, the deny stage doesn't apply, and the sign-in goes on;
- passkey, locked: `not-locked` marks the plan and fails, and the deny stage refuses with the lock's message (A178).

Passkey attempts aren't counted towards the lock: there's no secret to guess, and an unknown or wrong passkey is refused by the stage itself. A lock from wrong passwords or codes refuses passkeys too, so an attacker's guesses can keep a passkey user out for 15 minutes as they can a password user, exactly as R44a's lock already allows.

**Deactivated users**: the identification stage doesn't check `is_active`, but the login stage does, and refuses (A178). Deactivating someone in PagerArchive also ends their Authentik sessions (R43b), and a passkey can't start a new one.

### 3. Adding: a small setup flow, coming back to where it was opened from

`pagerarchive-passkey-setup` (`stage_configuration`, `require_authenticated`) has one stage, `pagerarchive-passkey-setup`: an authenticator WebAuthn setup stage making a **discoverable** credential (`resident_key_requirement: required`, needed to sign in with no address typed) with user verification required, on any authenticator (this device, a phone, a security key). Its `configure_flow` is the same flow, so Authentik's own user settings offer it under MFA devices' **Enroll** too.

Coming back: Authentik's own `next` takes only a path on Authentik's host (`is_url_absolute` refuses anything with a host), so it can't return to the app. The flow's stage binding has the policy `pagerarchive-passkey-return`, re-evaluated when the stage is reached, which sets the plan's `redirect` (Authentik follows it when the flow ends) from the flow's `return` query parameter:

- `return` is honoured only when it's a plain `http`/`https` URL with no user name or password, no whitespace, backslash, control or non-ASCII character, at most 2,048 characters, and its site (scheme, host and port) is the app's own (the PagerArchive application's launch URL, `APP_URL`) or that of an **exact** (`strict`) redirect URI of an OAuth2 provider whose authentication flow is `pagerarchive-authentication`.
- Anything else returns to the app's Profile. With no `return` at all, Authentik's own `next` is kept if there is one (its MFA page's Enroll), else Profile.

The allowlist is the set of sites Authentik already sends this browser to with a sign-in code, so it adds no new trust and needs no new setting: a companion app (R92) allows its own site by registering its OIDC client with an exact redirect URI, which its blueprint does anyway. Regex redirect URIs (the PowerShell module's loopback) never count. A179 checks the app, a companion's site, and a dozen tricks (another host, `user@`, a look-alike host, `//host`, `javascript:`, a backslash, a tab, Authentik's own host, a regex client's site).

**Signing in first** (amended 2026-12-10, after v1.35.0). `require_authenticated` needs Authentik's own browser session, and `pagerarchive-login`'s `session_duration` of 0 ends that with the browser (or after 30 days with remember-me), while the app's session lasts 30 days. Someone still signed in to the app but not to Authentik was refused ("Flow does not apply to current user") instead of being asked to sign in, and `next=` can't help: Authentik's denial reads `next` from the flow executor's request, not the flow's address. So Profile's **Add a passkey** goes to the app's `/auth/passkey`, an ordinary OIDC sign-in (state, nonce and PKCE checked; never `prompt=none`, not even beside RadioArchive) through `pagerarchive-authentication`, so its passkey autofill and lock apply. It passes straight through while Authentik's session is live and asks for the sign-in otherwise; the callback then makes the new session (replacing the one it was opened from, so both apps' sessions are the same person's) and sends the browser to the setup flow with `return` fixed by the server to Profile. The flow itself is unchanged: a companion app links to it the same way, and should sign in through its own client first, as RadioArchive does. A181 checks both cases. A flow-side fix (`authentication: none` with a sign-in stage) was passed over: it would duplicate the sign-in flow's stages and lock inside the setup flow.

### 4. Removing: Authentik's user settings

Profile links to `AUTHENTIK_URL/if/user/settings/credentials`, Authentik 2026.11's list of the user's MFA devices, where a passkey is renamed or deleted. Building our own list on Profile would need the API's token to read and delete other users' WebAuthn devices (a permission it doesn't have, and shouldn't need) or a new proxy endpoint; not worth it for a list Authentik already has. Showing the passkeys on Profile is a cheap later addition only if the API's role gains `authentik_stages_authenticator_webauthn.view_webauthndevice` (read only), and a page section that lists names and dates; it isn't done here.

### 5. The relying party is Authentik's host

Authentik uses the request's host name (no port) as the relying party ID. A passkey therefore belongs to Authentik's host, not the app's, and works wherever that Authentik signs people in: the app, its installed app, the PowerShell module's browser sign-in and device code, the Android app's Custom Tab, and RadioArchive. Moving Authentik to another host name leaves passkeys unusable (people sign in with their password and add new ones).

## Consequences

- Nobody is asked to add a passkey, and the sign-in page for someone without one has the same field and button (A178).
- A lost passkey is no lock-out: the emailed-code password reset still works (A178), and the lost one is deleted in Authentik's settings.
- Service accounts sign in with client credentials, with no flow, and are unaffected.
- Authentik's MFA device list also shows the email device enrolment made, which password reset needs. That was already reachable from "Change your name or password"; deleting it breaks the user's password reset until an administrator sees to it. Not changed here.
- A deactivated user's passkey attempt ends on Authentik's generic "Request has been denied" page, not a message of ours: the login stage's refusal has no text.
- An existing install gets all of this from the blueprint on upgrade (the Authentik services' `pagerarchive.config` label changed, so the release recreates them, R84a). No hand steps.
