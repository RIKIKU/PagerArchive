#!/bin/sh
# Mutation proof for the security checks (M8, M9, M10), the print sheet
# (M11), the favicon (R82e), telemetry (M12), search (M13a), the import (M16), installing and
# upgrading (M17), backups (M19) and service accounts (R62a): break one check
# at a time in a throwaway copy of the repository, run the test that guards it, and show
# the test failing. Every mutation must fail its test; the unmutated copy
# must pass.
#
# usage: scripts/mutation-checks.sh
# needs: Go and PAGERARCHIVE_TEST_DATABASE_URL (as for go test), with
# PAGERARCHIVE_A75_CONTAINER naming that database's container, and sudo with no
# password, for A75's cold starts (they drop the host's page cache); for the
# print sheet's browser checks, what scripts/e2e.sh needs (Docker, Node with
# web/ dependencies installed, Playwright's Chromium), and no other e2e.sh
# running; for the module's checks pwsh (PA_PWSH, default: pwsh on PATH)
# with Pester 5.9.1 on PSModulePath; for the alert rule's, what
# scripts/monitoring-checks.sh needs. Linux only: the module's checks are
# the off-Windows ones.
#
# PA_MUT_ONLY, if set, runs only the mutations whose name matches it (grep -E),
# and then none of the unmutated runs at the end.
set -u
src=$(cd "$(dirname "$0")/.." && pwd)
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
(cd "$src" && tar -cf - --exclude=.git --exclude=web/node_modules --exclude=web/test-results --exclude=web/playwright-report .) | (cd "$work" && tar -xf -)
cd "$work" || exit 1
PA_PWSH=${PA_PWSH:-$(command -v pwsh || true)}
survived=0

# mutate <name> <file> <test> <old> <new>: replace exact text, run the test,
# and restore. <test> is "go:<regexp>" (the acceptance checks),
# "telemetry:<regexp>" (internal/telemetry's tests), "unit:<package
# dir>:<regexp>" (another package's tests), "pester:<file>", "e2e:<grep>"
# "mon:<regexp>" (the example stack's checks: TestA65, TestA67, TestA90, TestA119),
# "a75:<regexp>" (an acceptance check with A75's 4,562,500 pages),
# "a76:<regexp>" (A76's checks through the command, scripts/a76-checks.sh) or
# "stack:<regexp>" (the account checks against Authentik, through
# scripts/stack-checks.sh with A23's first admin) or "a77:" (the upgrade,
# through scripts/a77.sh) or "a80:" (backups, through scripts/a80.sh).
#
# mutate <name> <file> <test> <old> <new> <file2> <old2> <new2>: two
# replacements, in two files, as one mutation (M12).
#
# With must set, the test must fail with that text in its output, not just
# fail (ADR 0014: a broken lock must fail A33 as a security failure).
must=""
mutate() {
	name=$1 file=$2 test=$3 old=$4 new=$5 file2=${6:-} old2=${7:-} new2=${8:-}
	if [ -n "${PA_MUT_ONLY:-}" ] && ! printf '%s\n' "$name" | grep -qE "$PA_MUT_ONLY"; then
		return
	fi
	cp "$file" "$work/.orig"
	[ -z "$file2" ] || cp "$file2" "$work/.orig2"
	OLD=$old NEW=$new perl -0pi -e '$n = s/\Q$ENV{OLD}\E/$ENV{NEW}/g; END { exit($n ? 0 : 1) }' "$file" &&
		{ [ -z "$file2" ] || OLD=$old2 NEW=$new2 perl -0pi -e '$n = s/\Q$ENV{OLD}\E/$ENV{NEW}/g; END { exit($n ? 0 : 1) }' "$file2"; } || {
		echo "=== NOT APPLIED: $name"
		survived=1
		cp "$work/.orig" "$file"
		[ -z "$file2" ] || cp "$work/.orig2" "$file2"
		return
	}
	echo "=== mutation: $name ($file${file2:+, $file2})"
	diff "$work/.orig" "$file" | sed 's/^/    /'
	[ -z "$file2" ] || diff "$work/.orig2" "$file2" | sed 's/^/    /'
	case $test in
	go:*)
		out=$(go test -p 1 -count=1 -timeout 10m -v -run "${test#go:}" ./internal/acceptance/ 2>&1)
		printf '%s\n' "$out" | grep -E '^\s+[a-z0-9_]+_test.go:[0-9]+: ' | grep -vE ': 401 invalid_token$|^\s+[a-z0-9_]+_test.go:[0-9]+: (A53: user B|ADR 0010)' | head -4
		;;
	telemetry:*)
		out=$(go test -count=1 -v -run "${test#telemetry:}" ./internal/telemetry/ 2>&1)
		printf '%s\n' "$out" | grep -E '^\s+[a-z0-9_]+_test.go:[0-9]+: ' | head -4
		;;
	unit:*)
		spec=${test#unit:}
		out=$(go test -count=1 -v -run "${spec#*:}" "./${spec%%:*}/" 2>&1)
		printf '%s\n' "$out" | grep -E '^\s+[a-z0-9_]+_test.go:[0-9]+: ' | head -4
		;;
	mon:*)
		out=$(PA_MON_RUN="${test#mon:}" sh scripts/monitoring-checks.sh -o "$work/mon-results" 2>&1)
		# What failed, not the steps that passed before it (their lines say "A65:", "A67:" or "A119:").
		printf '%s\n' "$out" | grep -E '^\s+a(6[57]|80|119|24[23])_test.go:[0-9]+: ' | grep -vE ': A(6[57]|80|119|24[23]): ' | head -4
		;;
	stack:*)
		out=$(PA_STACK_PART=accounts sh scripts/stack-checks.sh -run "TestA23FirstAdmin|${test#stack:}" 2>&1)
		printf '%s\n' "$out" | grep -E '^\s+[a-z0-9_]+_test.go:[0-9]+: (SECURITY FAILURE|FAILED|TEST ERROR)' | head -4
		;;
	pester:*)
		out=$(POWERSHELL_TELEMETRY_OPTOUT=1 "$PA_PWSH" -NoProfile -NonInteractive -File powershell/tests/Invoke-Tests.ps1 -Path "${test#pester:}" 2>&1)
		printf '%s\n' "$out" | grep -E '\[-\]|Expected|Timed out' | head -4
		;;
	a75:*)
		# A75 seeds 4,562,500 pages: longer than the other checks' limit.
		out=$(PAGERARCHIVE_A75=1 go test -p 1 -count=1 -timeout 60m -v -run "${test#a75:}" ./internal/acceptance/ 2>&1)
		printf '%s\n' "$out" | grep -E '^\s+[a-z0-9_]+_test.go:[0-9]+: ' | head -24
		;;
	a76:*)
		out=$(sh scripts/a76-checks.sh -run "${test#a76:}" 2>&1)
		printf '%s\n' "$out" | grep -E '^\s+[a-z0-9_]+_test.go:[0-9]+: ' | grep -vE ': map\[|: killed part-way|: telemetry exported' | head -6
		;;
	a77:*)
		out=$(sh scripts/a77.sh -o "$work/a77-results" 2>&1)
		printf '%s\n' "$out" | grep -E '^FAIL: |^\s+a77_test.go:[0-9]+: ' | grep -vE ': A77: ' | head -6
		;;
	a80:*)
		out=$(sh scripts/a80.sh -o "$work/a80-results" --project=chromium 2>&1)
		printf '%s\n' "$out" | grep -E '^FAIL: |^\s+a77_test.go:[0-9]+: ' | grep -vE ': A77: ' | head -6
		;;
	e2e:*)
		out=$(sh scripts/e2e.sh --project=chromium -g "${test#e2e:}" 2>&1)
		printf '%s\n' "$out" | grep -E '^\s+Error: |^\s+(Expected|Received)|^\s+[0-9]+ (passed|failed)' | head -5
		;;
	esac
	if ! printf '%s\n' "$out" | grep -qE '^(--- FAIL|FAIL)|failed [1-9]|Passed [0-9]+, failed [1-9]|^\s+[0-9]+ failed$'; then
		echo "    -> SURVIVED: no test failed. The run ended with:"
		printf '%s\n' "$out" | tail -n 5 | sed 's/^/       /'
		survived=1
	elif [ -n "$must" ] && ! printf '%s\n' "$out" | grep -qF "$must"; then
		echo "    -> SURVIVED: the test fails, but not with \"$must\""
		survived=1
	else
		echo "    -> the test fails: the check is guarded"
	fi
	cp "$work/.orig" "$file"
	[ -z "$file2" ] || cp "$work/.orig2" "$file2"
}

S=internal/server/powershell.go
mutate "audience check off" $S go:TestA53PowerShellTokens \
	'config := &oidc.Config{ClientID: p.ClientID}' 'config := &oidc.Config{ClientID: p.ClientID, SkipClientIDCheck: true}'
mutate "issuer check off" $S go:TestA53PowerShellTokens \
	'config := &oidc.Config{ClientID: p.ClientID}' 'config := &oidc.Config{ClientID: p.ClientID, SkipIssuerCheck: true}'
mutate "expiry check off" $S go:TestA53PowerShellTokens \
	'config := &oidc.Config{ClientID: p.ClientID}' 'config := &oidc.Config{ClientID: p.ClientID, SkipExpiryCheck: true}'
mutate "access-token check off (azp and scope)" $S go:TestA53PowerShellTokens \
	' || c.Azp != s.PowerShell.ClientID || c.Scope == ""' ''
mutate "admins-only check off (R62)" $S go:TestA53PowerShellTokens \
	'if u.Role != accounts.RoleAdmin {' 'if false && u.Role != accounts.RoleAdmin {'
mutate "status check off" $S go:TestA53PowerShellTokens \
	'if u.Status != "active" {' 'if false && u.Status != "active" {'
mutate "token and cookie together allowed" internal/server/auth.go go:TestA53PowerShellTokens \
	'if err == nil {
				writeJSON(w, http.StatusBadRequest' 'if false {
				writeJSON(w, http.StatusBadRequest'

# M9 (ADR 0010 §4): live streams follow account changes and token expiry.
mutate "a role change doesn't close live streams" internal/accounts/accounts.go go:TestM9RoleChangeClosesStreams \
	'if err == nil && changed {' 'if false && err == nil && changed {'
mutate "a bearer stream outlives its token" internal/server/browse.go go:TestM9BearerStreamEndsAtTokenExpiry \
	'if exp, ok := tokenExpiry(r); ok {' 'if exp, ok := tokenExpiry(r); false && ok {'

# M10 (ADR 0011): template icons, and admins only on the template endpoints.
I=internal/server/icons.go
C=internal/icon/icon.go
mutate "the icon's size is checked after reading the whole body" $I go:TestIconSizeLimitBeforeReading \
	'	if r.ContentLength > icon.MaxBytes {
		s.iconRefused(w, r, id, http.StatusRequestEntityTooLarge, icon.TooLarge())
		return
	}
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, icon.MaxBytes))' '	data, err := io.ReadAll(r.Body)'
mutate "the icon's type is taken from its Content-Type when its bytes aren't an image" $I go:TestA57IconsShown \
	'	png, err := icon.Convert(data)
' '	png, err := icon.Convert(data)
	if err != nil && r.Header.Get("Content-Type") == "image/png" {
		png, err = data, nil
	}
'
mutate "SVG isn't refused with its own reason" $C go:TestA57IconsShown \
	'case strings.Contains(head, "<svg"):' 'case false && strings.Contains(head, "<svg"):'
mutate "the declared size isn't checked before decoding" $C go:TestA57IconsShown \
	'if r := checkSize(c.Width, c.Height); r != nil {' 'if r := checkSize(c.Width, c.Height); false && r != nil {'
mutate "the uploaded file is stored as it came, not encoded afresh" $C go:TestA58StoredNotLinked \
	'	return buf.Bytes(), nil' '	return data, nil'
S=internal/server/server.go
for h in createTemplate editTemplate deleteTemplate putTemplateIcon deleteTemplateIcon; do
	mutate "admins only off: $h" $S go:TestA56AdminManagesTemplates "s.adminOnly(s.$h)," "s.$h,"
done
mutate "the server fetches an icon sent as a URL" $I go:TestA58StoredNotLinked \
	'	png, err := icon.Convert(data)
' '	if len(data) > 4 && string(data[:4]) == "http" {
		if resp, err := http.Get(string(data)); err == nil {
			data, _ = io.ReadAll(resp.Body)
			resp.Body.Close()
		}
	}
	png, err := icon.Convert(data)
'

# M11 (ADR 0012): the print sheet. The API's admin-only details, then the
# browser's checks, through scripts/e2e.sh in Chromium (each run starts its
# own database and API).
mutate "admin-only details sent to a user from the print sheet's endpoint" internal/server/browse.go go:TestM11MessagesByID \
	'found[m.ID] = s.toMessage(m, admin)' 'found[m.ID] = s.toMessage(m, true)'
if [ -d "$src/web/node_modules" ] && command -v docker >/dev/null; then
	ln -s "$src/web/node_modules" web/node_modules
	mutate "message text stored in localStorage" web/src/lib/PrintTick.svelte 'e2e:A60 print sheet$' \
		'		if (!tick(id, e.currentTarget.checked))' '		localStorage.setItem("pagerarchive:print-sheet-text:" + id, e.currentTarget.closest("article")?.querySelector(".text")?.textContent ?? "");
		if (!tick(id, e.currentTarget.checked))'
	# Ticking only on the print page (owner, 2026-10-30).
	mutate "a tick box back in the message list" web/src/routes/+page.svelte 'e2e:A60 print sheet$' \
		'<MessageList {query} />' '<MessageList {query} pick />'
	mutate "a tick box back in the job view" 'web/src/routes/jobs/[job]/+page.svelte' 'e2e:A60 print sheet$' \
		"<MessageRow {m} tz={meta?.time_zone ?? 'UTC'} />" "<MessageRow {m} tz={meta?.time_zone ?? 'UTC'} pick />"
	mutate "the print page's search offers flag filters to a non-admin" web/src/lib/Filters.svelte 'e2e:print page search matches' \
		"{#if meta.role === 'admin'}" "{#if meta.role === 'admin' || page.url.pathname === '/sheet'}"
	mutate "the storage key not per user" web/src/lib/sheet.svelte.ts 'e2e:print sheet is per user' \
		'const storageKey = (userId: number) => `pagerarchive:print-sheet:${userId}`;' 'const storageKey = (userId: number) => "pagerarchive:print-sheet";'
	mutate "the sheet sorted by time, newest first, not in the order added" web/src/routes/sheet/+page.svelte 'e2e:A60 print sheet$' \
		'(id in fetched ? [fetched[id]] : [])));' '(id in fetched ? [fetched[id]] : [])).toSorted((x, y) => y.sent_at.localeCompare(x.sent_at)));'
	mutate "break-inside removed, so a message splits" web/src/routes/sheet/+page.svelte 'e2e:A60 thirty messages' \
		'			break-inside: avoid;
			page-break-inside: avoid;
' ''
	mutate "the header and navigation shown in the printout" web/src/routes/+layout.svelte 'e2e:A60 print sheet$' \
		'		.skip,
		.top,
' '		.skip,
'
	# R82e: the favicon, before sign-in.
	mutate "the favicon needs a session" internal/server/server.go 'e2e:R82e' \
		'handle("/", s.UI)' 'handle("/", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if _, err := r.Cookie("pa_session"); err != nil && strings.Contains(r.URL.Path, "favicon") {
				http.Error(w, "sign in", http.StatusUnauthorized)
				return
			}
			s.UI.ServeHTTP(w, r)
		}))'
	mutate "the favicon link names a file that isn't there, so the app's page answers 200" web/src/app.html 'e2e:R82e' \
		'href="/favicon.svg"' 'href="/favicon-gone.svg"'
	mutate "the favicon link is relative, so it breaks on a deep page" web/src/app.html 'e2e:R82e' \
		'href="/favicon.svg"' 'href="favicon.svg"'
	# Who notifications are for (R93h), and features being tried out (R94).
	mutate "features: the menu shows a feature to anybody" web/src/lib/nav.ts 'e2e:A215|A220 who' \
		'!x.feature || features.includes(x.feature)' 'true'
	mutate "features: a hidden feature's page says it's there" web/src/lib/features.ts 'e2e:A215|A220 who' \
		"if (e instanceof ApiError && e.status === 404) error(404, 'Not Found');" ''
	mutate "features: Administration lists a hidden feature's settings" web/src/routes/admin/+page.svelte 'e2e:A220 who' \
		'visible(true, features)' 'visible(true, ["notifications"])'
	mutate "features: the chosen one is told by colour alone" web/src/routes/admin/features/+page.svelte 'e2e:A220 the Features page' \
		'{#if f.access === c.access}<Icon name="check" />{/if}' ''
	mutate "features: the testers' box shows whatever the choice" web/src/routes/admin/features/+page.svelte 'e2e:A220 who' \
		"{#if f.access === 'testers'}" '{#if true}'
	mutate "features: admins are offered as testers" web/src/routes/admin/features/+page.svelte 'e2e:A220 who' \
		"u.role !== 'admin' &&" ''
	mutate "notify: the service worker hands back no receipt" web/src/service-worker/index.ts 'e2e:A212 the service worker' \
		'.then(() => received(n.receipt))' ''
	mutate "notify: the receipt is handed back with the cookie" web/src/service-worker/index.ts 'e2e:A212 the service worker' \
		"credentials: 'omit'" "credentials: 'include'"
	# Administration in fewer pages, and on phones (R95, ADR 0071).
	mutate "admin: saving one section sends another's too" web/src/lib/admin/LargeEventSettings.svelte 'e2e:A222 each section' \
		'const s = await api.setLargeEventSettings(pages);' 'const s = await api.setLargeEventSettings(pages);
			await api.setNotificationSettings({ delay_minutes: 1 }).catch(() => {});'
	mutate "admin: the notification settings section shown while it's closed to them" web/src/routes/admin/notifications-and-events/+page.ts 'e2e:A224 notification settings' \
		'return { notifications: null };' 'return { notifications: { failed: (e as Error).message } };'
	mutate "admin: More's folding groups start open" web/src/lib/frame.ts 'e2e:A225 More folds' \
		'(g.folds ? { ...g, closed: true } : g)' 'g'
	mutate "admin: More doesn't open the current page's group" web/src/routes/+layout.svelte 'e2e:A225 More folds' \
		'current={bottomCurrent(path, home, mapHref)}' 'current={home}'
	mutate "admin: More forgets what was opened" web/src/lib/menu.svelte.ts 'e2e:A225 More folds' \
		'localStorage.setItem(MORE_KEY, JSON.stringify(moreOpen));' ''
	mutate "admin: an old address doesn't go to its section" web/src/lib/nav.ts 'e2e:A223 old admin' \
		'`${page.href}#${s.id}`' 'page.href'
else
	echo "=== the browser mutations skipped: no web/node_modules or no Docker"
fi

if [ -n "$PA_PWSH" ]; then
	P=powershell/PagerArchive/Private
	mutate "DPAPI save allowed off Windows" $P/SignInStore.ps1 pester:powershell/tests/SignIn.Tests.ps1 \
		'    if (-not $IsWindows) {
        throw (New-PaErrorRecord -ErrorId '"'"'dpapi_windows_only'"'"' -Message '"'"'Saving' '    if ($false) {
        throw (New-PaErrorRecord -ErrorId '"'"'dpapi_windows_only'"'"' -Message '"'"'Saving'
	mutate "no vault saves to the DPAPI file off Windows" $P/SignInStore.ps1 pester:powershell/tests/SignIn.Tests.ps1 \
		'    if ($IsWindows) {
        return @{ Store = '"'"'dpapi'"'"'' '    if ($true) {
        return @{ Store = '"'"'dpapi'"'"''
	mutate "plain HTTP allowed without -AllowUnencryptedAuthentication" $P/Connection.ps1 pester:powershell/tests/Module.Tests.ps1 \
		'if ($Uri.Scheme -eq '"'"'http'"'"' -and -not $AllowUnencryptedAuthentication) {' 'if ($false) {'
	mutate "the watch retries after deactivation instead of stopping" powershell/PagerArchive/Public/Watch-PagerArchiveMessage.ps1 pester:powershell/tests/Watch.Tests.ps1 \
		"-in @('ConnectionError', 'LimitsExceeded')" "-in @('ConnectionError', 'LimitsExceeded', 'AuthenticationError')"
	mutate "the watch sends its token over plain HTTP without -AllowUnencryptedAuthentication" $P/EventStream.ps1 pester:powershell/tests/Watch.Tests.ps1 \
		'-AllowUnencryptedAuthentication:([bool]$Connection.AllowUnencrypted)' '-AllowUnencryptedAuthentication'
	mutate "the watch accepts any certificate" $P/EventStream.ps1 pester:powershell/tests/Watch.Tests.ps1 \
		'$state.Client = [System.Net.Http.HttpClient]::new()' '$state.Client = [System.Net.Http.HttpClient]::new([System.Net.Http.HttpClientHandler]@{ ServerCertificateCustomValidationCallback = [System.Net.Http.HttpClientHandler]::DangerousAcceptAnyServerCertificateValidator })'
	# M11 (ADR 0012): a Ctrl+C that PowerShell loses still ends the watch.
	mutate "the watch closes its stream in a finally block, where PowerShell loses a Ctrl+C" powershell/PagerArchive/Public/Watch-PagerArchiveMessage.ps1 pester:powershell/tests/Watch.Tests.ps1 \
		'                Close-PaEventStream -State $stream
                $stream = $null
                if (-not $failure) {' '                try { $null = $failure } finally { Close-PaEventStream -State $stream }
                $stream = $null
                if (-not $failure) {'
	mutate "the watch's waits ignore its stop token" $P/EventStream.ps1 pester:powershell/tests/Watch.Tests.ps1 \
		'        if ($Stop.IsCancellationRequested) {' '        if ($false) {'
	mutate "the wait before reconnecting ignores the stop token" $P/EventStream.ps1 pester:powershell/tests/Watch.Tests.ps1 \
		'    if (-not $Stop.CanBeCanceled) {' '    if ($true) {'
	W=powershell/PagerArchive/Public/Watch-PagerArchiveMessage.ps1
	mutate "the watch doesn't pass its stop token when connecting" $W pester:powershell/tests/Watch.Tests.ps1 \
		'(ConvertTo-PaQueryString -Query $query)) -Stop $stop' '(ConvertTo-PaQueryString -Query $query))'
	mutate "the watch doesn't pass its stop token when waiting to reconnect" $W pester:powershell/tests/Watch.Tests.ps1 \
		'Wait-PaRetry -Seconds $delay -Stop $stop' 'Wait-PaRetry -Seconds $delay'
	mutate "the watch passes its stop token to no wait (both calls)" $W pester:powershell/tests/Watch.Tests.ps1 \
		' -Stop $stop' ''
	# The casing check that replaces PSUseCorrectCasing's command check.
	mutate "a command and a parameter written in the wrong case" $P/SignInStore.ps1 pester:powershell/tests/Meta.Tests.ps1 \
		'Test-Path -LiteralPath' 'test-path -literalPath'
	mutate "an icon download has no size limit while downloading" $P/Icon.ps1 pester:powershell/tests/Icon.Tests.ps1 \
		'            if ($bytes.Length -gt $script:PaIconMaxBytes) {' '            if ($false) {'
	mutate "an icon download has no time limit" $P/Icon.ps1 pester:powershell/tests/Icon.Tests.ps1 \
		'[System.Threading.CancellationTokenSource]::new($script:PaIconDownloadTimeout)' '[System.Threading.CancellationTokenSource]::new()'
else
	echo "=== the module's mutations skipped: no pwsh (set PA_PWSH)"
fi

# M12 (ADR 0013): telemetry holds nothing private, never blocks a page, and
# the example stack tells when a client stops. Each is checked where it's
# made (TestM12SourceSpans, before the export allowlist), as exported (A63)
# or end to end (A62, A64, A65).
T=internal/telemetry
mutate "the real path and query as a request span's name" $T/http.go go:'TestA63NothingPrivate|TestM12SourceSpans' \
	'span.SetName(route)' 'span.SetName(method(r) + " " + r.URL.RequestURI())'
mutate "SQL arguments recorded on database spans" internal/store/trace.go go:TestM12SourceSpans \
	'attribute.String("db.operation.name", name)))' \
	'attribute.String("db.operation.name", name), attribute.StringSlice("db.query.parameters", func() (out []string) {
			for _, a := range data.Args {
				if s, ok := a.(string); ok {
					out = append(out, s)
				}
			}
			return out
		}())))'
mutate "an email address on a signed-in request's span" internal/server/auth.go go:TestM12SourceSpans \
	'telemetry.SetUser(r.Context(), u.ID, u.Role)' 'telemetry.SetUser(r.Context(), u.ID, u.Role+" "+*u.Email)'
mutate "the allowlist removed, and a new attribute carrying page text" $T/filter.go go:TestA63NothingPrivate \
	'		if kv, ok := keep(keys, kv); ok {
			out = append(out, kv)' '		if true {
			out = append(out, kv)' \
	internal/server/server.go \
	'span.SetAttributes(attribute.String("pagerarchive.ingest.outcome", string(outcome)))' \
	'span.SetAttributes(attribute.String("pagerarchive.ingest.outcome", string(outcome)), attribute.String("page.text", req.Text))'
mutate "a browser request's traceparent continued" $T/http.go go:TestM12SourceSpans \
	'ctx, st.span = tracer.Start(ctx, "HTTP "+method(r), trace.WithNewRoot(), trace.WithSpanKind(trace.SpanKindServer), trace.WithTimestamp(st.start))' \
	'ctx, st.span = tracer.Start(TraceContext.Extract(ctx, propagation.HeaderCarrier(r.Header)), "HTTP "+method(r), trace.WithSpanKind(trace.SpanKindServer), trace.WithTimestamp(st.start))'
mutate "the span exporter made synchronous, so a hung collector blocks ingest" $T/telemetry.go go:'TestA64CollectorDown/hung' \
	'sdktrace.WithBatcher(&spanExporter{' 'sdktrace.WithSyncer(&spanExporter{'
mutate "PRINT_PAGES output sent to OTLP" internal/client/client.go go:TestA63NothingPrivate \
	'			fmt.Fprintf(rd.Stdout, "%s %s %s\n", now.Format(time.RFC3339), rec.Capcode, rec.Text)' \
	'			fmt.Fprintf(rd.Stdout, "%s %s %s\n", now.Format(time.RFC3339), rec.Capcode, rec.Text)
			rd.Log.InfoContext(ctx, rec.Text)'
mutate "the client doesn't send traceparent" internal/client/client.go go:TestA62PageTrace \
	'	telemetry.TraceContext.Inject(ctx, propagation.HeaderCarrier(req.Header))' \
	'	_ = propagation.HeaderCarrier(req.Header)'
mutate "a span key added to the app's allowlist but not to Alloy's" $T/filter.go telemetry:TestAlloyAllowlistMatches \
	'	"pagerarchive.reparse.messages": intKind,' \
	'	"pagerarchive.reparse.messages": intKind,
	"pagerarchive.reparse.batches":  intKind,'
# R73a, A129: an abandoned request is INFO and 499, counted once; our own
# time limits and cancellations stay errors.
mutate "an abandoned request logged as an ERROR" internal/server/server.go go:TestA129AbandonedRequests \
	's.Log.InfoContext(r.Context(), "request abandoned"' 's.Log.ErrorContext(r.Context(), "request abandoned"'
mutate "any cancellation taken as abandoned, the request's own context not checked" $T/http.go telemetry:TestAbandoned \
	'return errors.Is(err, context.Canceled) && ctx.Err() != nil' 'return errors.Is(err, context.Canceled)'
mutate "a database error's cancellation dropped from its chain" internal/store/store.go go:TestA129AbandonedRequests \
	'		e.ctx = context.Canceled' '		e.ctx = nil'
mutate "an abandoned request counted with the status it wrote" $T/http.go telemetry:TestAbandonCountsOnce \
	'	if st.abandoned {
		status = StatusClientClosedRequest
	}' ''
if command -v docker >/dev/null; then
	mutate "the \"client not receiving\" alert rule's query broken" deploy/monitoring/grafana/provisioning/alerting/rules.yaml mon:TestA65 \
		'(pagerarchive_client_last_seen_timestamp_seconds{job="pagerarchive"})' '(pagerarchive_client_last_seen_seconds{job="pagerarchive"})'
fi

# R76b, ADR 0066 (A193): pushed metrics are the clients', never the scrape's.
mutate "a client metric the collector drops" deploy/monitoring/alloy/config.alloy unit:internal/telemetry:TestA193 \
	'|radio_restarts_total)' ')'
mutate "the API's last-seen metric taken from a push" deploy/monitoring/alloy/config.alloy unit:internal/telemetry:TestA193 \
	'|radio_restarts_total)' '|radio_restarts_total|last_seen_timestamp_seconds)'
if command -v docker >/dev/null; then
	mutate "pushed metrics under the job the sender gives, whatever their name" deploy/monitoring/alloy/config.alloy mon:TestA193 \
		'metrics = [otelcol.exporter.prometheus.clients.input]' 'metrics = [otelcol.exporter.prometheus.default.input]' \
		deploy/monitoring/alloy/config.alloy 'regex         = "pagerarchive|pagerarchive-client|authentik"' 'regex         = "none"'
fi

# R84c, ADR 0033 (owner, 2026-11-19): a PostGIS update the API can't run is
# a hand step, alerted. The gauge follows the catalogue, the check is made
# again while the API runs, and the alert fires on it.
mutate "an extension update never pending" internal/store/postgis.go go:TestA83 \
	'a.default_version IS DISTINCT FROM e.extversion' 'false'
mutate "the extensions checked only once" internal/server/extensions.go go:TestA83UpdatePendingMetric \
	'		case <-t.C:
		}
	}
}

func (c *ExtensionChecks) check' '		case <-t.C:
			<-ctx.Done()
		}
	}
}

func (c *ExtensionChecks) check'
if command -v docker >/dev/null; then
	mutate "the \"database extension update pending\" alert rule's query broken" deploy/monitoring/grafana/provisioning/alerting/rules.yaml mon:TestA83 \
		'(pagerarchive_db_extension_update_pending{job="pagerarchive"})' '(pagerarchive_db_extension_update_pending{job="pagerarchive"} * 0)'
fi

# M12 addition (owner, 2026-10-31): radio health (R74a), the "radio stalled"
# alert and stopped clients on the dashboard (R76, A67), and a failed
# delivery's cause on its span (R71).
mutate "a failed delivery's cause dropped from its span" internal/integrations/trace.go unit:internal/integrations:'TestFailureCauses|TestTooOldCause' \
	'	cause := res.cause
' '	cause := ""
'
R=internal/radio
mutate "squelch added to rtl_fm's arguments" $R/radio.go unit:internal/radio:TestNoSquelch \
	'"-s", fmt.Sprint(SampleRate), "-p", s.PPM}' '"-s", fmt.Sprint(SampleRate), "-l", "70", "-p", s.PPM}'
mutate "rtl_fm's message text exported as the kind label" $R/health.go unit:internal/client:TestRadioExportsKindsOnly \
	'			h.count(k)' '			h.count(line)'
mutate "measuring made blocking: each chunk handed to the metrics side on an unbuffered channel" $R/health.go unit:internal/client:TestRadioMeasuringNeverBlocks \
	'func (h *Health) measure(b []byte) {' '// Measured hands each chunk to the metrics side, which takes it when it collects.
var Measured = make(chan []byte)

func (h *Health) measure(b []byte) { Measured <- b }

// Measure is what measure did.
func (h *Health) Measure(b []byte) {' \
	internal/client/metrics.go \
	'			o.ObserveInt64(audio, health.Bytes())' '			select {
			case b := <-radio.Measured:
				health.Measure(b)
			default:
			}
			o.ObserveInt64(audio, health.Bytes())'
if command -v docker >/dev/null; then
	mutate "the \"radio stalled\" alert rule's query broken" deploy/monitoring/grafana/provisioning/alerting/rules.yaml mon:TestA67 \
		'(label_replace(pagerarchive_client_radio_silent_seconds,' '(label_replace(pagerarchive_client_radio_silence_seconds,'
	mutate "the clients panel back on instant queries only" deploy/monitoring/grafana/dashboards/clients.json mon:TestA67 \
		'last_over_time(' '(' \
		deploy/monitoring/grafana/dashboards/clients.json '[$__range:1m])' ')'
	# R84h (owner, 2026-11-20): the run going now, at the top of the backups dashboard, names its target release.
	mutate "the upgrade run going now shown without the release it's upgrading to" deploy/monitoring/grafana/dashboards/backups.json mon:TestA90 \
		'group_left (to) max by (instance, to)' 'group_left () max by (instance)'
	# R74b: "Radio not decoding" (A119): its query, its audio check, its floor and the busiest day left out of its usual.
	mutate "the \"radio not decoding\" alert rule's query broken" deploy/monitoring/grafana/provisioning/alerting/rules.yaml mon:TestA119 \
		'(label_replace(increase(pagerarchive_client_pages_decoded_total[30m]), "client"' '(label_replace(increase(pagerarchive_client_pages_decode_total[30m]), "client"'
	mutate "the \"radio not decoding\" alert rule without its audio check" deploy/monitoring/grafana/provisioning/alerting/rules.yaml mon:TestA119 \
		'"(.*)")) > 40000)' '"(.*)")) >= 0)'
	mutate "the \"radio not decoding\" alert rule without its floor" deploy/monitoring/grafana/provisioning/alerting/rules.yaml mon:TestA119 \
		'                >= 20' '                >= 0'
	mutate "the \"radio not decoding\" alert rule back on the plain average (the busiest day counted)" deploy/monitoring/grafana/provisioning/alerting/rules.yaml mon:TestA119 \
		'- max by (client) (label_replace(' '- 0 * max by (client) (label_replace(' \
		deploy/monitoring/grafana/provisioning/alerting/rules.yaml '"(.*)")) - 1)' '"(.*)")) - 0)'
	# 2027-01-01 (A242, A243): compared with the other receivers, except with one receiver only, and its 30-minute wait.
	mutate "the \"radio not decoding\" alert rule not compared with the other receivers" deploy/monitoring/grafana/provisioning/alerting/rules.yaml mon:TestA242NotTold \
		'expression: (($decoded / $usual) * 4 + $peer * 3 + abs(($decoded / $usual) * 4 - $peer * 3)) / 2' 'expression: ($decoded / $usual) * 4'
	mutate "the \"radio not decoding\" alert rule comparing a single receiver with itself" deploy/monitoring/grafana/provisioning/alerting/rules.yaml mon:TestA242NotTold \
		'"(.*)")) > 40000)) > 1)' '"(.*)")) > 40000)) > 0)'
	mutate "the \"radio not decoding\" alert rule back on a 5-minute wait" deploy/monitoring/grafana/provisioning/alerting/rules.yaml unit:internal/monitortest:TestA242ShippedRuleWaitsHalfAnHour \
		'        for: 30m' '        for: 5m'
else
	echo "=== the alert rules' and dashboard's mutations skipped: no Docker"
fi

# ADR 0014: the account checks decide on Authentik's real answer, and the
# client exports its last line, which says why it stopped (R73).
mutate "the flow executor's reply to a 500 is an empty challenge, its status and body dropped (as before)" internal/stacktest/flow_test.go unit:internal/stacktest:TestRepliesThatAreNotAnswers \
	'	_ = json.Unmarshal(data, &c)' '	if resp.StatusCode == http.StatusInternalServerError {
		return challenge{}, false
	}
	_ = json.Unmarshal(data, &c)'
mutate "the executor retries any reply, not only transient ones" internal/stacktest/flow_test.go unit:internal/stacktest:TestOnlyTransientRepliesAreRetried \
	'	return c.err != nil || c.status >= 500' '	return true'
mutate "the executor resends a password or code without asking whether Authentik counted it" internal/stacktest/flow_test.go unit:internal/stacktest:TestOnlyTransientRepliesAreRetried \
	'			if n := b.failures(); n != before {' '			if n := b.failures(); false {'
mutate "the executor sends one request up to 10 times, not 3" internal/stacktest/flow_test.go unit:internal/stacktest:TestOnlyTransientRepliesAreRetried \
	'const transientTries = 3' 'const transientTries = 10'
mutate "any access-denied counts as the lock's refusal, whatever its message" internal/stacktest/outcome_test.go unit:internal/stacktest:TestRepliesThatAreNotAnswers \
	'case c.Component == "ak-stage-access-denied" && strings.Contains(text, tooManyAttempts):' 'case c.Component == "ak-stage-access-denied":'
# R33a's text terms (owner, 2026-11-02; ADR 0015): every term required, or:
# an alternative, a quoted phrase one term.
mutate "text terms: any one term is enough (AND made OR)" internal/search/search.go go:TestSearchTextTerms \
	'	p.QAll = likeContains(terms.All)
	p.QAny = likeContains(terms.Any)' '	p.QAll = []string{}
	p.QAny = likeContains(append(terms.All, terms.Any...))'
mutate "text terms: or: is ignored (an or: term is one more required term)" internal/search/text.go unit:internal/search:TestParseText \
	'		if or {' '		if false && or {'
mutate "text terms: quotes are ignored (a phrase is split into words)" internal/search/text.go unit:internal/search:TestParseText \
	"		if i < len(s) && s[i] == '\"' {" '		if false {'
# R33b's search speed (ADR 0017): each term is matched field by field,
# whatever the index found; the index is what makes A75 fast, and the second
# try with it is what makes terms that are never together fast.
mutate "search: a term matches across two extra fields (the values joined)" internal/store/db/queries.sql.go go:TestSearchFieldBoundary \
	'EXISTS (SELECT 1 FROM jsonb_each_text(m.extra) e WHERE e.value ILIKE term.p)' "(SELECT string_agg(e.value, '') FROM jsonb_each_text(m.extra) e) ILIKE term.p"
mutate "search: the search index isn't built" internal/store/migrations/00013_search_speed.sql a75:TestA75SearchSpeed \
	'CREATE INDEX CONCURRENTLY messages_search_trgm_idx ON messages USING gin (message_search_text(text, extra) gin_trgm_ops);' ''
mutate "search: no other try in time (the first try runs for an hour)" internal/store/search.go a75:TestA75SearchSpeed \
	'SearchFirstTry = 100 * time.Millisecond' 'SearchFirstTry = time.Hour'
# A first run after a cold start (A75): a first try the disk has held up isn't
# given up for a try that reads a third of the table.
must="the first run after a cold start took"
mutate "search: a first try is given up at 250 ms for the second try, as before" internal/store/search.go a75:TestA75SearchSpeed \
	'	if !s.SecondTryOnly {
		rows, complete, err := s.searchBoundedTry(ctx, p)
		if err != nil || complete {
			return rows, err
		}
	}
	if !s.SecondTryOnly && !s.BoundedTryOnly {
		rows, err := s.searchFirstTry(ctx, first, searchFirstTryAgain)
		if !searchTimedOut(ctx, err) {
			return rows, err
		}
	}
' '' internal/store/search.go '		return searchFirstTryOr
	}
	return SearchFirstTry' '		return 250 * time.Millisecond
	}
	return 250 * time.Millisecond'
mutate "search: the bounded try keeps its order, so it reads every match" internal/store/search.go a75:TestA75SearchSpeed \
	'strings.Replace(sql, searchOrderBy, "", 1)' 'strings.Replace(sql, searchOrderBy, searchOrderBy, 1)'
mutate "search: alias: values that name most of the pages still go to the bounded and second tries" internal/store/search.go a75:TestA75SearchSpeed \
	'	if most {
		p.AliasNamesResolved, p.AliasNameIds = false, []int64{}
	}
' ''
mutate "search: the first try matches alias: values that name most of the pages by name" internal/store/search.go a75:TestA75SearchSpeed \
	'first.AliasNamesByID = most && len(p.AliasNameIds) > 1' 'first.AliasNamesByID = false'
must="the busy alias"
mutate "search: one alias isn't given to the first try, so it reads all its pages" internal/store/search.go a75:TestA75SearchSpeed \
	'	case p.AliasNamesResolved && len(p.AliasNameIds) == 1:
		first.OnlyAliasID = &p.AliasNameIds[0]
' ''
must="a map reference typed without quotes"
mutate "search: terms too short for a trigram aren't given to the bigram index" internal/search/search.go a75:TestA75SearchSpeed \
	'p.QShort = shortTerms(terms.All)' 'p.QShort = []string{}'
mutate "search: the bigram index isn't built" internal/store/migrations/00015_search_alias_short_terms.sql a75:TestA75SearchSpeed \
	'CREATE INDEX CONCURRENTLY messages_search_bigrams_idx ON messages USING gin (message_search_bigrams(text, extra));' ''
must="the same, with a 3-digit page"
mutate "search: with a term the trigram index finds, short terms aren't given to the bigram index" internal/search/search.go a75:TestA75SearchSpeed \
	'	if !slices.ContainsFunc(all, func(s string) bool { return bigrams(s) && !indexable(s) }) {' '	if slices.ContainsFunc(all, indexable) || !slices.ContainsFunc(all, func(s string) bool { return bigrams(s) && !indexable(s) }) {'
mutate "search: both indexes find candidates, so each one's bigrams are worked out again" internal/search/search.go a75:TestA75SearchSpeed \
	'		p.QIndex1, p.QIndex2, p.QIndex3, p.QIndex4 = nil, nil, nil, nil
' ''
mutate "search: only the terms too short for a trigram go to the bigram index" internal/search/search.go a75:TestA75SearchSpeed \
	'		if bigrams(s) {' '		if bigrams(s) && !indexable(s) {'
must=""
mutate "search: every bigram goes to the bigram index, the common ones too" internal/store/search.go go:TestSearchRarestBigrams \
	'LIMIT CASE WHEN EXISTS (SELECT FROM s) THEN $2::int END' 'LIMIT NULL'
mutate "search: the commonest bigrams go to the bigram index" internal/store/search.go go:TestSearchRarestBigrams \
	'NULLS FIRST, b' 'DESC NULLS LAST, b'
must=""
mutate "search: the bigrams keep their case, so a term in other case isn't found" internal/store/migrations/00015_search_alias_short_terms.sql go:TestSearchShortTerms \
	'FROM lower(s) AS l,' 'FROM (SELECT s) AS x (l),'
mutate "search: a short term goes to the bigram index as its ILIKE pattern" internal/search/search.go go:TestSearchShortTerms \
	'p.QShort = shortTerms(terms.All)' 'p.QShort = likeContains(shortTerms(terms.All))'
must=""
mutate "search: the bounded try's answer isn't in the search's order" internal/store/search.go go:TestSearchBoundedTry \
	'if c := b.SentAt.Compare(a.SentAt); c != 0 {' 'if c := a.SentAt.Compare(b.SentAt); c != 0 {'
mutate "search: the bounded try's stopped short answer counts as all of them" internal/store/search.go go:TestSearchBoundedTry \
	'if err != nil || len(rows) >= searchBoundedRows {' 'if err != nil {'
mutate "search: the second try looks up alias: values with case" internal/store/db/queries.sql.go go:TestSearchSecondTryAliases \
	'WHERE (cardinality($1::text[]) = 0 OR name ILIKE ANY($1::text[]))' 'WHERE (cardinality($1::text[]) = 0 OR name LIKE ANY($1::text[]))'
# R83-R83e, the import (ADR 0018): quiet, redacted, safe to repeat, and no
# line's text in anything it reports. The tests run with the live path's service
# (TestM16*), and through the command (TestA76FileChecks).
mutate "import: imported pages queue integration deliveries" internal/importer/importer.go go:TestM16Quiet \
	'	quiet.OnStored = nil
' ''
mutate "import: redaction is skipped" internal/importer/importer.go go:TestM16SamePathAsALivePage \
	'		if prep.Dropped {
			s.rep.Ignored++' '		prep.Text = page.text
		if prep.Dropped {
			s.rep.Ignored++'
mutate "import: source_id is ignored" internal/importer/importer.go go:TestM16SafeToRepeat \
	'	for _, id := range found {
		seen[id] = true
	}
' '	_ = found
'
mutate "import: a refused line's text is logged" internal/importer/importer.go go:TestM16RefusedLines \
	'fmt.Fprintf(s.im.Report, "line %d: %s\n", s.rep.Lines, reason)' 'fmt.Fprintf(s.im.Report, "line %d: %s: %s\n", s.rep.Lines, reason, line)'
mutate "import: a refused line's reason is the decoder's error, which quotes the line" internal/importer/importer.go go:TestM16RefusedLines \
	'	at, err := time.Parse(time.RFC3339, *rec.ReceivedAt)
	if err != nil {
		return checked{}, reasonTime
	}' '	at, err := time.Parse(time.RFC3339, *rec.ReceivedAt)
	if err != nil {
		return checked{}, err.Error()
	}'
mutate "import: the file's order decides (no sort)" internal/importer/importer.go go:TestM16OrderOfTheFile \
	'ORDER BY received_at, capcode COLLATE "C", text COLLATE "C", source_id COLLATE "C"`, after, upto)' 'ORDER BY ctid`, after, upto)'
mutate "import: a watch's catch-up sends imported pages" internal/store/db/queries.sql.go go:TestM16Quiet \
	'SELECT DISTINCT message_id FROM receptions WHERE message_id > $1 ORDER BY message_id LIMIT $2::int' 'SELECT id FROM messages WHERE id > $1 ORDER BY id LIMIT $2::int'
if command -v docker >/dev/null; then
	mutate "import, through the command: imported pages queue integration deliveries" internal/importer/importer.go a76:TestA76FileChecks \
		'	quiet.OnStored = nil
' '	quiet.OnStored = func(ctx context.Context, q *db.Queries, id int64) error {
		now := time.Now()
		return q.InsertDelivery(ctx, db.InsertDeliveryParams{IntegrationID: 1, MessageID: id, Status: "pending", NextAttemptAt: &now})
	}
'
	mutate "import, through the command: redaction is skipped" internal/importer/importer.go a76:TestA76FileChecks \
		'		if prep.Dropped {
			s.rep.Ignored++' '		prep.Text = page.text
		if prep.Dropped {
			s.rep.Ignored++'
	mutate "import, through the command: source_id is ignored" internal/importer/importer.go a76:TestA76FileChecks \
		'	for _, id := range found {
		seen[id] = true
	}
' '	_ = found
'
	mutate "import, through the command: a refused line's text is logged" internal/importer/importer.go a76:TestA76FileChecks \
		'fmt.Fprintf(s.im.Report, "line %d: %s\n", s.rep.Lines, reason)' 'fmt.Fprintf(s.im.Report, "line %d: %s: %s\n", s.rep.Lines, reason, line)'
else
	echo "=== the import's mutations through the command skipped: no Docker"
fi
mutate "the client logs why it stopped after telemetry has shut down" cmd/pagerarchive-client/main.go go:TestR73EveryClientLineExported \
	'			log.Error("client stopped", "error", err.Error())
			err = stopped{err}
' ''
if command -v docker >/dev/null; then
	must="SECURITY FAILURE"
	mutate "the lock allows a 6th attempt (LIMIT 6)" deploy/authentik/blueprints/pagerarchive.yaml stack:TestA33WithinOneFlow \
		'LIMIT, WINDOW = 5, timedelta(minutes=15)' 'LIMIT, WINDOW = 6, timedelta(minutes=15)'
	must=""
else
	echo "=== the lock's mutation skipped: no Docker"
fi

# M17 (ADR 0019): installing and upgrading with no checkout.
# Our image's tag in compose.yaml: main, or a stamped build's MAJOR.MINOR (ADR 0024).
V=$(tr -d '\r' <compose.yaml | sed -n 's|^ *image: ghcr\.io/rikiku/pagerarchive:||p')
mutate "compose.yaml pulls an image that isn't ours or known upstream" compose.yaml unit:.:TestR84ImagesAreOursOrKnownUpstream \
	'image: postgis/postgis:18-3.6' 'image: example.org/someone/postgis:18-3.6'
mutate "the monitoring stack pulls a project-built image instead of upstream's" deploy/monitoring/compose.yaml unit:.:TestR84ImagesAreOursOrKnownUpstream \
	'image: grafana/grafana:13.2' 'image: ghcr.io/rikiku/pagerarchive-grafana:13.2'
mutate "an upstream image has a patch number" compose.yaml unit:.:TestA79ImagesAreNamedByMajorMinor \
	'ghcr.io/goauthentik/server:2026.5' 'ghcr.io/goauthentik/server:2026.5.5'
mutate "our image has a patch number" compose.yaml unit:.:TestA79ImagesAreNamedByMajorMinor \
	"ghcr.io/rikiku/pagerarchive:$V" "ghcr.io/rikiku/pagerarchive:$V.0"
mutate "an image has a digest" compose.yaml unit:.:TestA79ImagesAreNamedByMajorMinor \
	'postgis/postgis:18-3.6' 'postgis/postgis:18-3.6@sha256:4a43e3c3e5d55b9208240fc71db543b79c638766280c625a425bd0a2390989c4'
mutate "an image moves further than a minor version" deploy/monitoring/compose.yaml unit:.:TestA79ImagesAreNamedByMajorMinor \
	'grafana/grafana:13.2' 'grafana/grafana:latest'
mutate "the release doesn't attach compose.yaml (the script)" scripts/ci/release-assets.sh unit:.:TestR84ReleaseAttachesTheFiles \
	'cp compose.yaml "$out/compose.yaml"' ':'
mutate "the release doesn't attach compose.yaml (the job)" .github/workflows/ci.yml unit:.:TestR84ReleaseAttachesTheFiles \
	'gh release upload "$TAG" dist/* --clobber' 'gh release upload "$TAG" dist/pagerarchive-client-* --clobber'
mutate "the files are attached before the images are on GHCR" .github/workflows/ci.yml unit:.:TestR84ReleaseAttachesTheFiles \
	'needs: [release, publish-server, publish-client-manifest]' 'needs: [release]'
mutate "the release is the latest before its files are attached" .github/workflows/ci.yml unit:.:TestR84ReleaseAttachesTheFiles \
	'--verify-tag --latest=false --title' '--verify-tag --title'
mutate "the attached compose.yaml takes the image from latest" compose.yaml unit:.:TestR84aComposeNamesThisRelease \
	"ghcr.io/rikiku/pagerarchive:$V" 'ghcr.io/rikiku/pagerarchive:latest'
mutate "a file the stack mounts isn't in the archive" scripts/ci/release-assets.sh unit:.:TestR84MountsComeFromTheArchive \
	'deploy/authentik deploy/postgres deploy/monitoring/alloy' 'deploy/postgres deploy/monitoring/alloy'
mutate "a changed Authentik file doesn't recreate Authentik" deploy/authentik/blueprints/pagerarchive.yaml unit:.:TestR84aChangedConfigRecreatesItsService \
	'LIMIT, WINDOW = 5, timedelta(minutes=15)' 'LIMIT, WINDOW = 4, timedelta(minutes=15)'
mutate "a changed alert rule doesn't recreate Grafana" deploy/monitoring/grafana/provisioning/alerting/rules.yaml unit:.:TestR84aChangedConfigRecreatesItsService \
	'[1800]' '[1801]'
mutate "the example built into the image is used without the warning" cmd/pagerarchive/main.go a77: \
	'	if example {
		log.Warn(' '	if example && false {
		log.Warn('
mutate "the metrics role is left for a hand step (the function)" internal/authentik/locks.go go:TestM17MetricsRoleOnStart \
	'	if !exists {
		if _, err := conn.Exec(ctx, `CREATE ROLE pagerarchive_metrics`); err != nil {
			return err
		}
	}' '	if !exists {
		return nil
	}'
mutate "the metrics role is left for a hand step (the API doesn't call it)" cmd/pagerarchive/main.go a77: \
	'if err := authentik.EnsureLocksRole(ctx, dbURL, pw); err != nil {' 'if err := error(nil); err != nil {'

# R44c: the first admin's address and Authentik's administrator's differ.
mutate "env.example gives both accounts one address" .env.example unit:.:TestR44cExampleAddressesDiffer \
	'AUTHENTIK_ADMIN_EMAIL=authentik-admin@example.org' 'AUTHENTIK_ADMIN_EMAIL=you@example.org'
mutate "the warning is removed (the check)" internal/accounts/first_admin_address.go unit:internal/accounts:TestR44cFirstAdminAddressWarning \
	's.Log.Warn("first' '_ = ("first'
mutate "the warning is removed (the API doesn't call it)" cmd/pagerarchive/main.go stack:TestA23FirstAdmin \
	'go acc.CheckFirstAdminAddress(ctx, adminAddressCheckEvery, adminAddressCheckTries)' '_, _ = adminAddressCheckEvery, adminAddressCheckTries'
mutate "the check matches an address's case exactly" internal/authentik/authentik.go unit:internal/authentik:TestEmailHolders \
	'strings.EqualFold(u.Email, address)' 'u.Email == address'
mutate "an error quotes the address" internal/authentik/authentik.go unit:internal/authentik:TestErrorsLeaveOutTheQuery \
	'			err = ue.Err' '			_ = ue.Err'
mutate "enrolment makes the duplicate" internal/accounts/accounts.go go:TestR44cFirstAdminAddressAlreadyHeld \
	'if holders.Count > 0' 'if false && holders.Count > 0'

# R62a, A130 (ADR 0048): a service account reads, changes nothing, never
# sees people's details, and ends at once when expired, rotated or revoked.
mutate "a service account may write" internal/server/service_accounts.go unit:internal/server:TestServiceAccountGate \
	'if !readMethod(r.Method) {' 'if false && !readMethod(r.Method) {'
mutate "a service account may write (A130)" internal/server/service_accounts.go go:TestA130ServiceAccounts \
	'if !readMethod(r.Method) {' 'if false && !readMethod(r.Method) {'
mutate "a service account reads the user list" internal/server/service_accounts.go go:TestA130ServiceAccounts \
	'"GET /api/v1/admin/users":                           servicePersonal,' '"GET /api/v1/admin/users":                           serviceAllowed,'
mutate "an unclassified read is open to service accounts" internal/server/service_accounts.go unit:internal/server:TestServiceAccountReadsClassified \
	'if serviceReads[pattern] != serviceAllowed {' 'if serviceReads[pattern] == servicePersonal {'
mutate "a service account sees who asked for an alias change" internal/server/aliases.go go:TestA130ServiceAccounts \
	'	hideRequestPeople(r, out.Requests)' ''
mutate "a service account sees its owner on /me" internal/server/accounts.go go:TestA130ServiceAccounts \
	'} else if accounts.IsServiceAccount(u) {' '} else if false {'
mutate "a service account sees who changed an alias" internal/server/service_accounts.go unit:internal/server:TestHidePeople \
	'		history[i].MadeBy = hiddenPerson' ''
mutate "an expired credential still works" internal/server/powershell.go go:TestA130ServiceAccounts \
	'if u.CredentialExpiresAt == nil || !s.Now().Before(*u.CredentialExpiresAt) {' 'if false {'
mutate "the service client admits people" internal/server/powershell.go go:TestA130ServiceAccounts \
	'if service != accounts.IsServiceAccount(u) {' 'if false {'
mutate "a service account signs in with a browser" internal/accounts/accounts.go go:TestA130ServiceAccounts \
	'case err == nil && IsServiceAccount(u):' 'case false:'

# M19: backups (R86-R86c, A80).
mutate "a dump is written straight to its final name" deploy/backup/backup.sh a80: \
	'_db=$1 _partial=$DIR/$3.$2.dump.partial' '_db=$1 _partial=$DIR/$3.$2.dump'
mutate "the check is skipped" deploy/backup/backup.sh a80: \
	'_r=$(check_night "$_n")' '_r=ok'
mutate "old dumps aren't deleted" deploy/backup/backup.sh a80: \
	'prune "$_night"' ':'
mutate "the restore leaves out Authentik's database" deploy/backup/backup.sh a80: \
	'	for _pair in $DATABASES; do
		_db=${_pair%%:*} _name=${_pair##*:}
		# Each pass' '	for _pair in postgres:pagerarchive; do
		_db=${_pair%%:*} _name=${_pair##*:}
		# Each pass'

# R84q, A186 (ADR 0063): the superuser runs nothing the API's role made.
mutate "the backup's sessions look in public" deploy/backup/backup.sh go:TestA186SuperuserRunsNothingTheRoleMade \
	"export PGOPTIONS='-c search_path=pg_catalog,pg_temp -c restrict_nonsystem_relation_kind=view,foreign-table'" "export PGOPTIONS=''"
mutate "the upgrades read PagerArchive's tables as the superuser" deploy/auto-upgrade/auto-upgrade.sh go:TestA186SuperuserRunsNothingTheRoleMade \
	'WHERE is_applied" "$s.goose_db_version")' 'WHERE is_applied")'
# R84r, A196, A197 (ADR 0068): PagerArchive's own schema.
mutate "the role can still create in public" deploy/postgres/api-role.sql go:TestA196NewInstallOwnSchema \
	'REVOKE CREATE ON SCHEMA public FROM pagerarchive, PUBLIC;' 'GRANT CREATE ON SCHEMA public TO pagerarchive;'
mutate "the API starts beside an empty schema" internal/store/store.go go:TestA197Refusals \
	'	if both {' '	if false {'
mutate "a restore runs the role's entries as the superuser" deploy/backup/backup.sh a80: \
	'--role="$_role" "$@"' '"$@"'

# Notifications (R93-R93i, A201-A214; ADR 0069).
mutate "notify: sent at once" internal/notify/send.go go:TestA203 \
	'time.Duration(n) * time.Minute), err' 'time.Duration(n) * 0), err'
mutate "notify: a delay of 0 is allowed" internal/notify/service.go go:TestA203 \
	'n < MinDelay ||' 'n < 0 ||'
mutate "notify: the capcode in what's sent" internal/notify/text.go go:TestA202 \
	'body := "Paged " +' 'body := m.Capcode + " paged " +'
mutate "notify: one for each page of a job" internal/store/db/queries.sql.go go:TestA202 \
	'WHERE o.job_number = m.job_number AND n.user_id' 'WHERE false AND o.job_number = m.job_number AND n.user_id'
mutate "notify: pages that aren't Emergency" internal/store/db/queries.sql.go 'go:TestA20[12]' \
	"m.priority = 'Emergency' AND NOT m.heartbeat AND m.alias_id IS NOT NULL
  AND m.sent_at" "NOT m.heartbeat AND m.alias_id IS NOT NULL
  AND m.sent_at" internal/store/db/queries.sql.go "COALESCE(m.priority, '') = 'Emergency' AND" "true AND"
# Each entry's filter by event category (R93j, A228-A232).
mutate "notify: an entry's unticked categories ignored" internal/store/db/queries.sql.go go:TestA228 \
	'NOT $2::text = ANY (e.categories_off)' 'true'
mutate "notify: a page with no event type filtered out" internal/store/db/queries.sql.go go:TestA230 \
	'($2::text IS NULL OR NOT $2::text' '(NOT $2::text'
mutate "notify: a job filtered by its first page's type" internal/store/db/queries.sql.go go:TestA229 \
	'SELECT event_type FROM messages WHERE id = $1' 'SELECT event_type FROM messages WHERE job_number = (SELECT job_number FROM messages WHERE id = $1) ORDER BY id LIMIT 1'
mutate "notify: a filter checked only as the page is stored" internal/notify/send.go go:TestA228 \
	'MessageID: d.MessageID, Category: category})' 'MessageID: d.MessageID, Category: nil})'
mutate "notify: bodies of their own length" internal/notify/webpush.go 'unit:internal/notify:.' \
	'padStep    = 1024' 'padStep    = 1'
mutate "notify: the push address and keys stored in the clear" internal/notify/service.go go:TestA202 \
	'sealed, err := s.Box.Seal(deviceAAD(id), plain)' 'sealed, err := plain, error(nil)'
mutate "notify: old pages" internal/notify/send.go go:TestA205 \
	's.now().Add(-MaxAge), Access' 's.now().Add(-24 * time.Hour), Access'
mutate "notify: overdue ones are still sent" internal/notify/send.go go:TestA205 \
	'case !now.Before(d.DueAt.Add(Late)):' 'case false:' internal/notify/send.go \
	'if left <= 0 {' 'if false {'
mutate "notify: a cut-off send is sent again" internal/store/db/queries.sql.go go:TestA205 \
	"DELETE FROM notification_sends WHERE status = 'sending' AND" "UPDATE notification_sends SET status = 'pending' WHERE status = 'sending' AND"
mutate "notify: paused or removed entries" internal/notify/send.go go:TestA207 \
	'return ok, err
}

// start' 'return ok || true, err
}

// start'
mutate "notify: people whose account isn't active" internal/store/db/queries.sql.go go:TestA206 \
	"WHERE u.id = \$5::bigint AND u.status = 'active' AND" "WHERE u.id = \$5::bigint AND" internal/store/db/queries.sql.go \
	"(s.user_id = n.user_id AND s.expires_at > now() AND u.status = 'active' AND" "(s.user_id = n.user_id AND s.expires_at > now() AND"
mutate "notify: the next person on the device" internal/server/auth.go go:TestA206 \
	's.replaceSession(r, token)' ''
mutate "notify: a gone device is kept" internal/notify/send.go go:TestA206 \
	'return resultGone, code, 0' 'return resultRefused, code, 0'
mutate "notify: redirects are followed" internal/notify/send.go go:TestA208 \
	'return http.ErrUseLastResponse }' 'return nil }'
mutate "notify: addresses that aren't public when turned on" internal/notify/service.go go:TestA208 \
	'_, err = s.Guard.Resolve(ctx, u.Hostname())' '_ = u'
mutate "notify: a new key pair at each start" internal/notify/service.go go:TestA205 \
	'if current == nil {
			private' 'if true {
			private'
mutate "notify: a deleted alias goes unsaid" internal/catalog/catalog.go go:TestA207 \
	'q.RemoveNotificationAlias(ctx, db.RemoveNotificationAliasParams{AliasID: id, Name: cur.name})' 'error(nil)'
# Who they're for (R93h, A213), features being tried out (R94, A216-A219),
# and the reminder (R93i, A214).
mutate "features: a new install opens them to everyone" internal/features/features.go go:TestA213 \
	'case errors.Is(err, pgx.ErrNoRows):
		return f.Start' 'case errors.Is(err, pgx.ErrNoRows):
		return Everyone'
mutate "features: an unreadable setting opens them to everyone" internal/features/features.go go:TestA219 \
	'store.SafeError(err))
		}
		return Off
	}
	if a := Access(v)' 'store.SafeError(err))
		}
		return Everyone
	}
	if a := Access(v)'
mutate "features: a feature no longer declared is still read" internal/features/features.go go:TestA219 \
	'f, ok := g.Find(key)
	if !ok {
		return Off
	}' 'f, _ := g.Find(key)'
mutate "features: a deactivated account still has them" internal/features/features.go go:TestA217 \
	'if u.Status != "active" {
		return false
	}' ''
mutate "features: admins aren't testers" internal/features/features.go go:TestA217 \
	'if admin {
			return true
		}
		if !person' 'if !person'
mutate "features: Off is open to admins" internal/features/features.go go:TestA217 \
	'case Admins:
		return admin' 'case Admins, Off:
		return admin'
mutate "features: the routes answer anybody" internal/server/features.go go:TestA213 \
	'if !s.Features.Open(r.Context(), key, currentUser(r)) {' 'if false {'
mutate "features: a feature's settings refuse a user, and so say they're there" internal/server/features.go go:TestA213 \
	'		default:
			noSuchRoute(w, r)' '		default:
			problem(w, http.StatusForbidden, "admins only")'
mutate "features: a feature's settings are there while it's off" internal/server/features.go go:TestA217 \
	'case a == features.Off:' 'case false:'
mutate "features: a service account reads who the testers are" internal/server/features.go go:TestA216 \
	'list[i].Testers = nil' '_ = i'
mutate "features: a change isn't logged" internal/server/features.go go:TestA216 \
	'"feature access changed"' '"feature changed"'
mutate "features: a service account can be chosen" internal/store/db/queries.sql.go go:TestA216 \
	"WHERE u.id = \$3::bigint AND u.status = 'active' AND u.kind = 'person'" "WHERE u.id = \$3::bigint"
mutate "features: a deactivated tester stays a tester" internal/store/migrations/00045_features.sql go:TestA217 \
	"DELETE FROM feature_testers WHERE user_id = NEW.id;" "SELECT 1;"
mutate "features: a feature's setting is read on the caller's connections" internal/features/features.go go:TestA219ReadsOfTheirOwn \
	'return g.Reads
	}' 'return g.Store.Queries
	}'
mutate "features: an undeclared feature's leftovers are kept" internal/features/features.go go:TestA219 \
	'if settings, err = q.PruneFeatureAccess(ctx, keys); err != nil {' 'if settings, err = 0, error(nil); err != nil {'
mutate "features: the account says what's hidden" internal/server/accounts.go go:TestA219 \
	'json:"features,omitempty"' 'json:"features"'
mutate "features: background work is for admins whatever the choice" internal/store/migrations/00045_features.sql go:TestA218 \
	'OR EXISTS (SELECT 1 FROM feature_testers t' 'OR false AND EXISTS (SELECT 1 FROM feature_testers t'
mutate "features: Off sends to admins" internal/store/migrations/00045_features.sql go:TestA218 \
	"ELSE false" "ELSE p_role = 'admin'"
mutate "notify: jobs are queued for anybody" internal/store/db/queries.sql.go go:TestA213 \
	"feature_open(\$4::text, 'notifications'" "true OR feature_open(\$4::text, 'notifications'"
mutate "notify: closed before they're sent, they're still sent" internal/notify/send.go go:TestA213 \
	'MaxRows: int32(room), Access: s.access(ctx)' 'MaxRows: int32(room), Access: "everyone"'
mutate "notify: a reminder for somebody they aren't for" internal/notify/send.go go:TestA214 \
	'Add(remindBefore), Access: access' 'Add(remindBefore), Access: "everyone"'
mutate "notify: a reminder is kept into the night" internal/notify/send.go go:TestA214 \
	'	return end
}' '	return r.SendBefore
}'
mutate "notify: a reminder that wasn't shown isn't sent again" internal/notify/send.go go:TestA214 \
	'_, err = q.RequeueExpiredReminders' '_, err = 0, err; _ = q.RequeueExpiredReminders'
mutate "notify: a reminder that was shown is sent again" internal/store/db/queries.sql.go go:TestA214 \
	"DELETE FROM notification_sends WHERE receipt = \$1::bytea AND kind = 'reminder'" "DELETE FROM notification_sends WHERE receipt = \$1::bytea AND false"
mutate "notify: any receipt is taken" internal/server/notifications.go go:TestA214 \
	's.signedIn(noSuchRoute)(w, r)' 'w.WriteHeader(http.StatusNoContent)'
mutate "notify: reminded too early" internal/notify/send.go go:TestA214 \
	'remindBefore = 3 * 24' 'remindBefore = 20 * 24'
mutate "notify: reminded again and again" internal/store/db/queries.sql.go go:TestA214 \
	'd.reminded_for IS DISTINCT FROM s.expires_at' 'true'
mutate "notify: reminded with nothing turned on" internal/store/db/queries.sql.go go:TestA214 \
	'p.user_id = u.id AND p.large_events' 'true OR p.user_id = u.id'
mutate "notify: reminded at night" internal/notify/send.go go:TestA214 \
	'if s.daytime(now).Equal(now) {' 'if true {' internal/notify/send.go \
	'day := s.daytime(now); day.After(now)' 'day := now; day.After(now)'
mutate "notify: a reminder is tried again at night" internal/notify/send.go go:TestA214 \
	'day := s.daytime(now); day.After(now)' 'day := now; day.After(now)'
mutate "notify: reminded after opening the app" internal/store/db/queries.sql.go go:TestA214 \
	"n.kind <> 'reminder' OR s.expires_at = n.send_before" "n.kind <> 'reminder' OR true"

# A template's "Don't store pages" (R96, A234-A238; ADR 0072): the drop at
# ingest, and range aliases covered.
mutate "dont store: pages to a covered capcode are stored" internal/ingest/ingest.go go:TestA234 \
	'} else if drop {' '} else if drop && false {'
mutate "dont store: a range alias doesn't cover its capcodes" internal/store/db/queries.sql.go go:TestA234 \
	'WHERE t.dont_store AND $1::text LIKE a.pattern' 'WHERE t.dont_store AND $1::text = a.pattern'
mutate "dont store: the deletion leaves the pages" internal/store/db/queries.sql.go go:TestA235 \
	'DELETE FROM messages WHERE id IN (SELECT id FROM picked) RETURNING id' 'SELECT id FROM picked'
mutate "dont store: confirmed without asking" internal/dontstore/dontstore.go go:TestA238 \
	'	if !confirm {
		return n, &ConfirmError{Pages: n}
	}' ''

if [ -n "${PA_MUT_ONLY:-}" ]; then
	exit $survived
fi

echo "=== unmutated"
go test -count=1 -run 'TestR84|TestR44c|TestA79|TestVersion' . 2>&1 | tail -3
go test -p 1 -count=1 -run 'TestA53PowerShellTokens|TestA83|TestA130|TestA20[1-9]|TestA21[3-9]|TestM9|TestA56|TestA57|TestA58|TestIconSize|TestM11|TestA62|TestA63|TestA64|TestM12|TestM16|TestM17|TestR73|TestSearchFieldBoundary|TestSearchSecondTryAliases|TestR44c|TestSearchBoundedTry|TestSearchShortTerms' ./internal/acceptance/ 2>&1 | tail -20
go test -count=1 -run 'TestR44c|TestEmailHolders|TestErrorsLeaveOutTheQuery|TestServiceAccountGate|TestServiceAccountReadsClassified|TestHidePeople|TestHideRequestPeople' ./internal/accounts/ ./internal/authentik/ ./internal/server/ 2>&1 | tail -4
! command -v docker >/dev/null || sh scripts/a76-checks.sh 2>&1 | grep -E '^(ok|FAIL|--- (PASS|FAIL)|API log lines)'
! command -v docker >/dev/null || sh scripts/a77.sh -o "$work/a77-results" 2>&1 | grep -E '^(ok|FAIL|=== A77|--- (PASS|FAIL))'
! command -v docker >/dev/null || sh scripts/a80.sh -o "$work/a80-results" --project=chromium 2>&1 | grep -E '^(ok|FAIL|=== A80 (passed|FAILED)|--- (PASS|FAIL))'
go test -count=1 ./internal/telemetry/ ./internal/integrations/ ./internal/radio/... ./internal/client/ ./internal/stacktest/ 2>&1 | tail -5
PAGERARCHIVE_A75=1 go test -p 1 -count=1 -timeout 60m -v -run TestA75SearchSpeed ./internal/acceptance/ 2>&1 | grep -E '^(--- |ok|FAIL)|m13a_test.go'
! command -v docker >/dev/null || PA_STACK_PART=accounts sh scripts/stack-checks.sh -run 'TestA23FirstAdmin|TestA33' 2>&1 | grep -E '^(ok|FAIL|--- (PASS|FAIL))'
! command -v docker >/dev/null || sh scripts/monitoring-checks.sh -o "$work/mon-results" 2>&1 | grep -E '^(ok|FAIL|--- (PASS|FAIL))'
[ ! -L web/node_modules ] || sh scripts/e2e.sh --project=chromium -g 'A60|print sheet|print page' 2>&1 | grep -E '^\s+[0-9]+ (passed|failed)'
[ -z "$PA_PWSH" ] || "$PA_PWSH" -NoProfile -NonInteractive -File powershell/tests/Invoke-Tests.ps1 2>&1 | tail -1
exit $survived
