package pagerarchive

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// What a deployment runs (SPEC.md R84, R84a, ADR 0019). The stacks themselves
// are A77, A78 and monitoring-checks.sh; these say what's wrong in a second.

type composeFile struct {
	path     string // relative to the repository
	Services map[string]struct {
		Image   string            `yaml:"image"`
		Network string            `yaml:"network_mode"`
		Build   any               `yaml:"build"`
		Labels  map[string]string `yaml:"labels"`
		Volumes []string          `yaml:"volumes"`
	} `yaml:"services"`
	Volumes map[string]any `yaml:"volumes"`
}

func composeFiles(t *testing.T) []composeFile {
	t.Helper()
	var out []composeFile
	for _, path := range []string{"compose.yaml", "deploy/monitoring/compose.yaml"} {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		c := composeFile{path: path}
		if err := yaml.Unmarshal(data, &c); err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		out = append(out, c)
	}
	return out
}

// The upstream images a deployment may pull. Adding one is a decision, not a
// side effect of editing a compose file.
var upstream = []string{
	"postgis/postgis", "ghcr.io/goauthentik/server",
	"grafana/alloy", "grafana/tempo", "grafana/loki", "prom/prometheus", "grafana/grafana",
}

// These publish no major.minor tag or anything else that moves only within a
// minor version, so they name an exact version (R84; listed in ADR 0019).
var noMinorTag = []string{"grafana/alloy", "grafana/tempo", "prom/prometheus"}

const ourImage = "ghcr.io/rikiku/pagerarchive"

var (
	minorTag = regexp.MustCompile(`^v?\d+(\.\d+|-\d+\.\d+)$`)
	exactTag = regexp.MustCompile(`^v?\d+\.\d+\.\d+$`)
)

// R84: every image is PagerArchive's own or a known upstream one, and nothing
// is built where it's deployed.
func TestR84ImagesAreOursOrKnownUpstream(t *testing.T) {
	for _, c := range composeFiles(t) {
		for name, s := range c.Services {
			if s.Build != nil {
				t.Errorf("%s: %s has a build: a deployment has nothing to build from", c.path, name)
			}
			image, _, _ := strings.Cut(s.Image, "@")
			repo, _, _ := strings.Cut(image, ":")
			if repo != ourImage && !slices.Contains(upstream, repo) {
				t.Errorf("%s: %s's image %q isn't ours or a known upstream one", c.path, name, s.Image)
			}
		}
	}
}

// R84, A79: every image is named by a major.minor tag, so `docker compose pull`
// gets patches: no patch number and no digest, and nothing that moves further
// than a minor version. Only images with no such tag may name an exact version.
func TestA79ImagesAreNamedByMajorMinor(t *testing.T) {
	for _, c := range composeFiles(t) {
		for name, s := range c.Services {
			if strings.Contains(s.Image, "@") {
				t.Errorf("%s: %s's image %q has a digest: name it by its major.minor tag", c.path, name, s.Image)
				continue
			}
			repo, tag, _ := strings.Cut(s.Image, ":")
			switch {
			case repo == ourImage && Version == unstampedVersion:
				// The repository's own compose.yaml: a build writes its
				// MAJOR.MINOR there (ADR 0024).
				if tag != "main" {
					t.Errorf("%s: %s's image %q: the repository's own compose.yaml names it :main", c.path, name, s.Image)
				}
			case slices.Contains(noMinorTag, repo):
				if !exactTag.MatchString(tag) {
					t.Errorf("%s: %s's image %q: %s publishes no major.minor tag, so name an exact version", c.path, name, s.Image, repo)
				}
			case !minorTag.MatchString(tag):
				t.Errorf("%s: %s's image %q isn't named by a major.minor tag: no patch number, no latest", c.path, name, s.Image)
			}
		}
	}
}

// R84: compose.yaml names this release's minor version of our image, so its
// patch releases need no new file, and no setting in .env.example pins a version.
// The repository's own compose.yaml names :main, and a build writes its
// version's MAJOR.MINOR there (scripts/ci/stamp-version.sh, ADR 0024).
func TestR84aComposeNamesThisRelease(t *testing.T) {
	want := ourImage + ":main"
	if Version != unstampedVersion {
		v, _, _ := strings.Cut(Version, "-")
		want = ourImage + ":" + v[:strings.LastIndex(v, ".")]
	}
	found := 0
	for _, c := range composeFiles(t) {
		for name, s := range c.Services {
			if strings.HasPrefix(s.Image, ourImage+":") {
				found++
				if s.Image != want {
					t.Errorf("%s: %s's image is %s; set it to %s", c.path, name, s.Image, want)
				}
			}
		}
	}
	if found == 0 {
		t.Errorf("no service runs %s", want)
	}
	env, err := os.ReadFile(".env.example")
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(env, []byte("PAGERARCHIVE_VERSION")) {
		t.Error(".env.example has a setting for the version")
	}
}

// The folders a companion app drops its own files into (R84l, R76a): mounted
// whole and read-only, and in the archive empty, so they're not the
// archive's files and no hash label covers them.
var dropIns = map[string][]string{
	"deploy/authentik/blueprints.d":          {"authentik-server", "authentik-worker"},
	"deploy/monitoring/include/alloy.d":      {"alloy"},
	"deploy/monitoring/include/alerts.d":     {"grafana"},
	"deploy/monitoring/include/dashboards.d": {"grafana"},
}

// mountSource is a mount's source if it's a file from the release's archive
// (relative to the repository), or "" for a named volume or the deployment's
// own data.
func mountSource(t *testing.T, c composeFile, service, volume string) string {
	t.Helper()
	if strings.HasPrefix(volume, "${PROFILES_DIR:-") || strings.HasPrefix(volume, "${MAP_TILES_FILE:-") || strings.HasPrefix(volume, "${BACKUP_DIR:-") ||
		strings.HasPrefix(volume, "${AUTO_UPGRADE_STATUS_DIR:-") {
		return ""
	}
	source, _, _ := strings.Cut(volume, ":")
	_, named := c.Volumes[source]
	switch {
	case named:
		return ""
	case strings.HasPrefix(source, "./"):
		path := filepath.ToSlash(filepath.Join(filepath.Dir(c.path), source))
		if _, ok := dropIns[path]; ok {
			return "" // TestR84lR76aDropInFolders
		}
		return path
	}
	t.Errorf("%s: %s mounts %q, which isn't a named volume, the deployment's data or a file from the archive", c.path, service, volume)
	return ""
}

func releaseAssets(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	out, err := exec.Command("sh", "scripts/ci/release-assets.sh", dir).CombinedOutput()
	if err != nil {
		t.Fatalf("release-assets.sh: %v\n%s", err, out)
	}
	return dir
}

// R84: every file a stack mounts is in the archive, one file at a time (a file
// a later release drops can't stay in use), and the stacks need nothing else
// from the repository.
func TestR84MountsComeFromTheArchive(t *testing.T) {
	dir := releaseAssets(t)
	out, err := exec.Command("tar", "-tzf", filepath.Join(dir, "pagerarchive-config.tar.gz")).Output()
	if err != nil {
		t.Fatal(err)
	}
	inArchive := strings.Split(strings.TrimSpace(string(out)), "\n")
	for _, c := range composeFiles(t) {
		for name, s := range c.Services {
			for _, v := range s.Volumes {
				src := mountSource(t, c, name, v)
				if src == "" {
					continue
				}
				if !slices.Contains(inArchive, src) {
					t.Errorf("%s: %s mounts %s, which isn't in the archive", c.path, name, src)
				}
				if fi, err := os.Stat(src); err != nil || fi.IsDir() {
					t.Errorf("%s: %s mounts %s, which must be a file: %v", c.path, name, src, err)
				}
			}
		}
	}
	for _, f := range inArchive {
		if strings.HasSuffix(f, "compose.yaml") || strings.Contains(f, "/test/") || strings.HasSuffix(f, ".env") || strings.Contains(strings.ToUpper(f), "PRIVATE") {
			t.Errorf("the archive holds %s, which doesn't belong in it", f)
		}
	}
}

// R84l, R76a, A144, A145: each folder a companion app drops its files into is
// mounted read-only by the services that read it, and by no other; the
// archive holds it as an empty folder, so unpacking a release (an install, an
// upgrade by hand or automatic) makes it, and the mount never fails, but
// never writes, replaces or deletes a file in it. In the repository it holds
// only its README.
func TestR84lR76aDropInFolders(t *testing.T) {
	dir := releaseAssets(t)
	out, err := exec.Command("tar", "-tzf", filepath.Join(dir, "pagerarchive-config.tar.gz")).Output()
	if err != nil {
		t.Fatal(err)
	}
	inArchive := strings.Split(strings.TrimSpace(string(out)), "\n")
	for folder, want := range dropIns {
		if !slices.Contains(inArchive, folder+"/") {
			t.Errorf("the archive has no %s/ folder: its mount would make one owned by root", folder)
		}
		for _, f := range inArchive {
			if strings.HasPrefix(f, folder+"/") && f != folder+"/" {
				t.Errorf("the archive holds %s: unpacking a release would write in %s", f, folder)
			}
		}
		entries, err := os.ReadDir(folder)
		if err != nil {
			t.Errorf("%s: %v", folder, err)
		}
		for _, e := range entries {
			if e.Name() != "README.md" {
				t.Errorf("%s holds %s: it's a companion app's folder, with only its README in the repository", folder, e.Name())
			}
		}
		var by []string
		for _, c := range composeFiles(t) {
			for name, s := range c.Services {
				for _, v := range s.Volumes {
					source, rest, _ := strings.Cut(v, ":")
					if !strings.HasPrefix(source, "./") || filepath.ToSlash(filepath.Join(filepath.Dir(c.path), source)) != folder {
						continue
					}
					by = append(by, name)
					if !strings.HasSuffix(rest, ":ro") {
						t.Errorf("%s: %s mounts %s writable: %s", c.path, name, folder, v)
					}
				}
			}
		}
		slices.Sort(by)
		if !slices.Equal(by, want) {
			t.Errorf("%s is mounted by %v, want %v", folder, by, want)
		}
	}
}

// R84a: Compose doesn't notice a mounted file changing, so each service's
// label holds a hash of its files, and a release's change to one recreates the
// service on `docker compose up -d`. The database's first-start script is left
// out, as it means nothing to a database that already exists.
func TestR84aChangedConfigRecreatesItsService(t *testing.T) {
	for _, c := range composeFiles(t) {
		for name, s := range c.Services {
			h := sha256.New()
			files := 0
			for _, v := range s.Volumes {
				src := mountSource(t, c, name, v)
				if src == "" || strings.Contains(v, "/docker-entrypoint-initdb.d/") {
					continue
				}
				data, err := os.ReadFile(src)
				if err != nil {
					t.Fatal(err)
				}
				sum := sha256.Sum256(data)
				h.Write([]byte(src + " " + hex.EncodeToString(sum[:]) + "\n"))
				files++
			}
			label := s.Labels["pagerarchive.config"]
			if files == 0 {
				if label != "" {
					t.Errorf("%s: %s has a config label but mounts no config", c.path, name)
				}
				continue
			}
			if want := hex.EncodeToString(h.Sum(nil))[:16]; label != want {
				t.Errorf("%s: %s's files changed, so the release wouldn't recreate it: set its pagerarchive.config label to \"%s\"", c.path, name, want)
			}
		}
	}
}

// R84: the release attaches every file, unchanged from the repository, and the
// job really uploads them.
func TestR84ReleaseAttachesTheFiles(t *testing.T) {
	dir := releaseAssets(t)
	list, err := exec.Command("sh", "scripts/ci/release-assets.sh", "--list").Output()
	if err != nil {
		t.Fatal(err)
	}
	names := strings.Fields(string(list))
	for name, from := range map[string]string{
		"compose.yaml": "compose.yaml", "env.example": ".env.example",
		"monitoring-compose.yaml": "deploy/monitoring/compose.yaml", "monitoring-env.example": "deploy/monitoring/.env.example",
		// A receiving client on its own host, and its automatic upgrades (R84n).
		"client-compose.yaml": "deploy/client/compose.yaml", "client-env.example": "deploy/client/.env.example",
		"client-auto-upgrade.sh": "deploy/client/auto-upgrade.sh",
	} {
		if !slices.Contains(names, name) {
			t.Errorf("--list doesn't name %s", name)
		}
		got, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Errorf("the release's files have no %s: %v", name, err)
			continue
		}
		want, err := os.ReadFile(from)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got, want) {
			t.Errorf("%s differs from %s", name, from)
		}
	}
	if !slices.Contains(names, "pagerarchive-config.tar.gz") {
		t.Error("--list doesn't name the archive")
	}
	if _, err := os.Stat(filepath.Join(dir, "pagerarchive-config.tar.gz")); err != nil {
		t.Errorf("the release's files have no archive: %v", err)
	}

	type job struct {
		Needs needs `yaml:"needs"`
		Steps []struct {
			Run string `yaml:"run"`
		} `yaml:"steps"`
	}
	var ci struct {
		Jobs map[string]job `yaml:"jobs"`
	}
	data, err := os.ReadFile(".github/workflows/ci.yml")
	if err != nil {
		t.Fatal(err)
	}
	if err := yaml.Unmarshal(data, &ci); err != nil {
		t.Fatal(err)
	}
	runs := func(j job) string {
		var run strings.Builder
		for _, s := range j.Steps {
			run.WriteString(s.Run + "\n")
		}
		return run.String()
	}
	attach := ci.Jobs["attach-release-files"]
	for _, want := range []string{"sh scripts/ci/release-assets.sh dist", `gh release upload "$TAG" dist/*`, "release-assets.sh --list", `gh release edit "$TAG" --latest`} {
		if !strings.Contains(runs(attach), want) {
			t.Errorf("attach-release-files doesn't run %q", want)
		}
	}
	// Only once the images are there, and the release isn't the latest before then.
	for _, need := range []string{"release", "publish-server", "publish-client-manifest"} {
		if !slices.Contains(attach.Needs, need) {
			t.Errorf("attach-release-files doesn't wait for %s: an attached compose.yaml could name an image that isn't on GHCR yet", need)
		}
	}
	release := runs(ci.Jobs["release"])
	if strings.Contains(release, "release-assets.sh") {
		t.Error("the release job attaches the files, before the images are published")
	}
	if !strings.Contains(release, "--latest=false") {
		t.Error("the release is the latest before its files are attached: the docs' download links would find none")
	}
}

// SPEC.md 12.1: a release attests what it publishes (GitHub artifact
// attestations): the client's binaries, the install and upgrade files, and
// both images, the images' attestations pushed to GHCR. Only a real release
// attests (never a dry run, a pull request or main), and only the jobs that
// attest may mint an OIDC token.
func TestReleaseAttestsWhatItPublishes(t *testing.T) {
	type step struct {
		Name string            `yaml:"name"`
		If   string            `yaml:"if"`
		Uses string            `yaml:"uses"`
		With map[string]string `yaml:"with"`
	}
	type job struct {
		Permissions map[string]string `yaml:"permissions"`
		Steps       []step            `yaml:"steps"`
	}
	read := func(file string) map[string]job {
		var w struct {
			Jobs map[string]job `yaml:"jobs"`
		}
		data, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		if err := yaml.Unmarshal(data, &w); err != nil {
			t.Fatal(err)
		}
		return w.Jobs
	}
	pinned := regexp.MustCompile(`^actions/attest-build-provenance@[0-9a-f]{40}$`)
	ci := read(".github/workflows/ci.yml")
	for name, want := range map[string]struct{ subject, guard string }{
		"release":                 {"dist/*", "env.DRY_RUN != 'true'"},
		"attach-release-files":    {"dist/*", "env.DRY_RUN != 'true'"},
		"publish-server":          {"ghcr.io/rikiku/pagerarchive", "needs.stamp.outputs.mode == 'release'"},
		"publish-client-manifest": {"ghcr.io/rikiku/pagerarchive-client", "env.RELEASE == 'true'"},
	} {
		j := ci[name]
		var attest *step
		for i, s := range j.Steps {
			if strings.HasPrefix(s.Uses, "actions/attest-build-provenance@") {
				attest = &j.Steps[i]
			}
		}
		if attest == nil {
			t.Errorf("%s publishes something but attests nothing", name)
			continue
		}
		if !pinned.MatchString(attest.Uses) {
			t.Errorf("%s: %q isn't pinned by its commit", name, attest.Uses)
		}
		if attest.If != want.guard {
			t.Errorf("%s attests when %q, not only when %q", name, attest.If, want.guard)
		}
		if got := attest.With["subject-path"] + attest.With["subject-name"]; got != want.subject {
			t.Errorf("%s attests %q, not %q", name, got, want.subject)
		}
		if attest.With["subject-name"] != "" && (attest.With["push-to-registry"] != "true" || attest.With["subject-digest"] == "") {
			t.Errorf("%s: an image's attestation goes to GHCR, by the image's digest", name)
		}
		for _, p := range []string{"id-token", "attestations"} {
			if j.Permissions[p] != "write" {
				t.Errorf("%s attests, so it needs %s: write", name, p)
			}
		}
	}
	for name, j := range ci {
		if j.Permissions["id-token"] != "" && !slices.ContainsFunc(j.Steps, func(s step) bool { return strings.HasPrefix(s.Uses, "actions/attest-build-provenance@") }) {
			t.Errorf("%s attests nothing, but asks for id-token: %s", name, j.Permissions["id-token"])
		}
	}
	// A called workflow's jobs get no more than the caller's job grants.
	checks := read(".github/workflows/release.yml")["checks"]
	for _, p := range []string{"id-token", "attestations"} {
		if checks.Permissions[p] != "write" {
			t.Errorf("release.yml's checks job doesn't grant %s: write, so ci.yml's release jobs can't attest", p)
		}
	}
}

// A175 (R76): the monitoring stack's .env.example gives each retention the
// value the stack uses when it's unset, so an install from the example and an
// older .env without the setting keep logs and metrics alike. The stack's check
// (monitoring-checks.sh) reads the value back from Loki's /config.
func TestA175RetentionExampleIsTheDefault(t *testing.T) {
	c, err := os.ReadFile("deploy/monitoring/compose.yaml")
	if err != nil {
		t.Fatal(err)
	}
	e, err := os.ReadFile("deploy/monitoring/.env.example")
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"LOGS_RETENTION", "METRICS_RETENTION"} {
		def := regexp.MustCompile(`\$\{` + key + `:-([0-9a-z]+)\}`).FindSubmatch(c)
		if def == nil {
			t.Errorf("deploy/monitoring/compose.yaml doesn't use ${%s:-<default>}", key)
			continue
		}
		ex := regexp.MustCompile(`(?m)^` + key + `=(\S+)$`).FindSubmatch(e)
		if ex == nil {
			t.Errorf("deploy/monitoring/.env.example has no %s", key)
			continue
		}
		if string(ex[1]) != string(def[1]) {
			t.Errorf("%s: .env.example says %s, compose.yaml's default is %s", key, ex[1], def[1])
		}
	}
	if !bytes.Contains(c, []byte("-store.retention=${LOGS_RETENTION:-")) {
		t.Error("compose.yaml doesn't pass LOGS_RETENTION to Loki as -store.retention")
	}
}

// R84b: filling in .env is enough: every setting a stack insists on is in its
// example, and the docs no longer send anyone to a checkout.
func TestR84bInstallIsTheFilesAndEnv(t *testing.T) {
	required := regexp.MustCompile(`\$\{([A-Z_]+):\?`)
	for compose, example := range map[string]string{"compose.yaml": ".env.example", "deploy/monitoring/compose.yaml": "deploy/monitoring/.env.example"} {
		c, err := os.ReadFile(compose)
		if err != nil {
			t.Fatal(err)
		}
		e, err := os.ReadFile(example)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range required.FindAllSubmatch(c, -1) {
			if !regexp.MustCompile(`(?m)^` + string(m[1]) + `=`).Match(e) {
				t.Errorf("%s needs %s, which isn't in %s", compose, m[1], example)
			}
		}
	}
	for _, doc := range []string{"docs/deploy.md", "docs/monitoring.md"} {
		data, err := os.ReadFile(doc)
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(data, []byte("git pull")) {
			t.Errorf("%s still says git pull", doc)
		}
	}
}

// R44c: the example .env mustn't invite one address for the first admin and
// Authentik's administrator, and says why.
func TestR44cExampleAddressesDiffer(t *testing.T) {
	data, err := os.ReadFile(".env.example")
	if err != nil {
		t.Fatal(err)
	}
	value := func(key string) string {
		m := regexp.MustCompile(`(?m)^` + key + `=(.*)$`).FindSubmatch(data)
		if m == nil || len(m[1]) == 0 {
			t.Fatalf(".env.example has no example %s", key)
		}
		return strings.TrimSpace(string(m[1]))
	}
	first, admin := value("INITIAL_ADMIN_EMAIL"), value("AUTHENTIK_ADMIN_EMAIL")
	if strings.EqualFold(first, admin) {
		t.Errorf(".env.example gives INITIAL_ADMIN_EMAIL and AUTHENTIK_ADMIN_EMAIL the same address, %s: they must differ (R44c)", first)
	}
	if !bytes.Contains(bytes.ToLower(data), []byte("must differ")) {
		t.Error(".env.example doesn't say the two addresses must differ")
	}
}

// R86a, R86: the check has no network and no secrets, and only it and the backup
// service see the folder; the API sees the status volume read-only, and writes
// only Back up now's requests, on a volume of their own, so a compromised API
// can't read Authentik's password hashes from a dump or write the status.
func TestR86aBackupServices(t *testing.T) {
	c := composeFiles(t)[0]
	check, ok := c.Services["backup-check"]
	if !ok {
		t.Fatal("no backup-check service")
	}
	if check.Network != "none" {
		t.Errorf("backup-check's network_mode is %q, want none", check.Network)
	}
	data, err := os.ReadFile("compose.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var env struct {
		Services map[string]struct {
			Environment map[string]string `yaml:"environment"`
		} `yaml:"services"`
	}
	if err := yaml.Unmarshal(data, &env); err != nil {
		t.Fatal(err)
	}
	for k := range env.Services["backup-check"].Environment {
		if strings.Contains(k, "PASSWORD") || strings.HasPrefix(k, "PG") {
			t.Errorf("backup-check has %s: it needs no way into the database", k)
		}
	}
	requests := map[string]string{}
	for name, s := range c.Services {
		for _, v := range s.Volumes {
			if strings.HasPrefix(v, "${BACKUP_DIR:-") && name != "backup" && name != "backup-check" {
				t.Errorf("%s mounts the backup folder", name)
			}
			if strings.HasPrefix(v, "backup-status:") && name == "api" && !strings.HasSuffix(v, ":ro") {
				t.Errorf("the API can write the backup status: %s", v)
			}
			// Back up now: the API's requests have a volume of their own, so
			// writing one never lets it write the status.
			if strings.HasPrefix(v, "backup-request:") {
				requests[name] = v
			}
		}
	}
	if requests["api"] != "backup-request:/backup-request" || requests["backup"] != "backup-request:/requests" || len(requests) != 2 {
		t.Errorf("the backup-request volume is mounted %v: want the API's at /backup-request and the backup service's at /requests, and no other", requests)
	}
	if got := env.Services["api"].Environment["BACKUP_REQUEST_FILE"]; got != "/backup-request/request.json" {
		t.Errorf("the API's BACKUP_REQUEST_FILE is %q, not in the volume backup.sh reads", got)
	}
}

// R76: the monitoring stack owns its network, under that name, and PagerArchive
// doesn't appear in its compose file: the override joins them.
func TestR76MonitoringOwnsItsNetwork(t *testing.T) {
	data, err := os.ReadFile("deploy/monitoring/compose.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var c struct {
		Networks map[string]struct {
			Name     string `yaml:"name"`
			External bool   `yaml:"external"`
		} `yaml:"networks"`
	}
	if err := yaml.Unmarshal(data, &c); err != nil {
		t.Fatal(err)
	}
	if n, ok := c.Networks["monitoring"]; !ok || n.Name != "monitoring" || n.External {
		t.Errorf("networks.monitoring is %+v, want name: monitoring, not external", n)
	}
	for key, n := range c.Networks {
		if n.External {
			t.Errorf("network %s is external: this stack joins nobody's network", key)
		}
	}
	if bytes.Contains(data, []byte("PAGERARCHIVE_NETWORK")) {
		t.Error("the stack's compose file still names PagerArchive's network")
	}
}

// needs is a workflow job's needs: one job's name, or a list of them.
type needs []string

func (n *needs) UnmarshalYAML(v *yaml.Node) error {
	if v.Kind == yaml.ScalarNode {
		*n = needs{v.Value}
		return nil
	}
	var list []string
	err := v.Decode(&list)
	*n = list
	return err
}

// R84i: the API connects as its own role once .env names it, and the
// superuser's password reaches it only as the fallback for an install that
// hasn't switched over. The SQL that makes the roles is where the database's
// first-start script and a restore look for it, with the file it includes.
func TestR84iAPIConnectsAsItsOwnRole(t *testing.T) {
	data, err := os.ReadFile("compose.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var env struct {
		Services map[string]struct {
			Environment map[string]string `yaml:"environment"`
		} `yaml:"services"`
	}
	if err := yaml.Unmarshal(data, &env); err != nil {
		t.Fatal(err)
	}
	const want = "postgres://${PAGERARCHIVE_DB_USER:-postgres}:${PAGERARCHIVE_DB_PASSWORD:-${POSTGRES_PASSWORD}}@db:5432/postgres?sslmode=disable"
	if got := env.Services["api"].Environment["DATABASE_URL"]; got != want {
		t.Errorf("the API's DATABASE_URL is %s, want %s", got, want)
	}
	for k, v := range env.Services["api"].Environment {
		if k != "DATABASE_URL" && strings.Contains(v, "POSTGRES_PASSWORD") {
			t.Errorf("the API's %s has the superuser's password", k)
		}
	}
	c := composeFiles(t)[0]
	mounts := func(service string) map[string]string {
		out := map[string]string{}
		for _, v := range c.Services[service].Volumes {
			if parts := strings.Split(v, ":"); len(parts) >= 2 && strings.HasPrefix(parts[0], "./") {
				out[parts[1]] = strings.TrimPrefix(parts[0], "./")
			}
		}
		return out
	}
	for service, dir := range map[string]string{"db": "/docker-entrypoint-initdb.d/pagerarchive", "backup": "/usr/local/share/pagerarchive"} {
		m := mounts(service)
		for _, f := range []string{"api-role.sql", "metrics-role.sql", "locked-accounts.sql"} {
			if m[dir+"/"+f] != "deploy/postgres/"+f {
				t.Errorf("%s doesn't mount deploy/postgres/%s at %s/%s", service, f, dir, f)
			}
		}
	}
	if m := mounts("db"); m["/docker-entrypoint-initdb.d/20-pagerarchive.sh"] != "deploy/postgres/20-pagerarchive.sh" {
		t.Error("db doesn't run deploy/postgres/20-pagerarchive.sh on its first start")
	}
	for _, e := range []string{"PAGERARCHIVE_DB_PASSWORD", "AUTHENTIK_METRICS_DB_PASSWORD"} {
		if env.Services["db"].Environment[e] == "" {
			t.Errorf("db's first-start script needs %s", e)
		}
	}
	example, err := os.ReadFile(".env.example")
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range []string{"PAGERARCHIVE_DB_USER=pagerarchive\n", "PAGERARCHIVE_DB_PASSWORD=\n"} {
		if !strings.Contains(string(example), "\n"+line) {
			t.Errorf(".env.example has no line %q: a new install gets the API's own role from it", strings.TrimSpace(line))
		}
	}
}

// pgSafe is what every superuser session a deployment's scripts open is given
// (R84q, ADR 0063): what it calls is found in pg_catalog only, never in public,
// where the API's role (or Authentik's, or a companion app's) can create, and
// it expands no view and reads no foreign table.
const pgSafe = "-c search_path=pg_catalog,pg_temp -c restrict_nonsystem_relation_kind=view,foreign-table"

// R84q, A186: every psql, pg_dump and pg_restore the deployment's scripts run
// as the superuser gets pgSafe (pg_restore its search path only, as it sets
// its own and a materialised view needs its views), the same text in each
// script, and the docs' and the alert's superuser commands do too.
func TestA186SuperuserSessionsAreSafe(t *testing.T) {
	tool := regexp.MustCompile(`(^|[\s|(;&])(psql|pg_dump|pg_restore)\s`)
	for file, def := range map[string]string{
		"deploy/backup/backup.sh":             "export PGOPTIONS='" + pgSafe + "'",
		"deploy/auto-upgrade/auto-upgrade.sh": "PG_SAFE='" + pgSafe + "'",
		"deploy/postgres/api-role.sh":         "PG_SAFE='" + pgSafe + "'",
		"deploy/postgres/20-pagerarchive.sh":  "PG_SAFE='" + pgSafe + "'",
		"deploy/postgres/10-authentik.sh":     "PG_SAFE='" + pgSafe + "'",
	} {
		data, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		lines := strings.Split(string(data), "\n")
		defAt := slices.Index(lines, def)
		if defAt < 0 {
			t.Errorf("%s has no line %s", file, def)
			continue
		}
		for i, l := range lines {
			code := strings.TrimSpace(l)
			if strings.HasPrefix(code, "#") || !tool.MatchString(l) || strings.Contains(l, "() {") {
				continue
			}
			if i < defAt {
				t.Errorf("%s:%d runs %s before the safe options are set", file, i+1, code)
			}
			prev := ""
			if i > 0 && strings.HasSuffix(strings.TrimSpace(lines[i-1]), `\`) {
				prev = lines[i-1]
			}
			switch {
			case strings.Contains(l, "-U pagerarchive"):
				// The API's own role, over TCP, as the API connects.
			case file == "deploy/backup/backup.sh":
				// PGOPTIONS is exported at the top; only pgr changes it, for pg_restore.
				if strings.Contains(l, "pg_restore") != strings.Contains(l, "PGOPTIONS=$RESTORE_PGOPTIONS") {
					t.Errorf("%s:%d: pg_restore runs only through pgr, with RESTORE_PGOPTIONS: %s", file, i+1, code)
				}
				if strings.Contains(l, "PGOPTIONS=") && !strings.Contains(l, "PGOPTIONS=$RESTORE_PGOPTIONS") {
					t.Errorf("%s:%d changes PGOPTIONS: %s", file, i+1, code)
				}
			case !strings.Contains(l+prev, `PGOPTIONS="$PG_SAFE"`) && !strings.Contains(l+prev, "PGOPTIONS=$PG_SAFE"):
				t.Errorf("%s:%d runs %s without the safe options", file, i+1, code)
			}
		}
	}
	data, err := os.ReadFile("deploy/backup/backup.sh")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "\nRESTORE_PGOPTIONS='-c search_path=pg_catalog,pg_temp'\n") {
		t.Error("backup.sh's RESTORE_PGOPTIONS isn't pg_catalog's search path")
	}
	// What an operator runs by hand as the superuser.
	for _, file := range []string{"docs/deploy.md", "docs/monitoring.md", "deploy/monitoring/grafana/provisioning/alerting/rules.yaml"} {
		data, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		for i, l := range strings.Split(string(data), "\n") {
			if strings.Contains(l, "psql -U postgres") && !strings.Contains(l, "PGOPTIONS='"+pgSafe+"'") {
				t.Errorf("%s:%d: a superuser psql without PGOPTIONS='%s'", file, i+1, pgSafe)
			}
		}
	}
}
