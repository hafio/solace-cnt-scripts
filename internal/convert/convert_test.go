package convert

import (
	"bytes"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"solace/internal/config"
)

// update regenerates the converter goldens, matching the render and k8s packages.
var update = flag.Bool("update", false, "regenerate the goldens in testdata/")

// checkGolden compares got against testdata/<file>, or rewrites it under -update.
func checkGolden(t *testing.T, file string, got []byte) {
	t.Helper()
	path := filepath.Join("testdata", file)
	if *update {
		if err := os.WriteFile(path, got, 0o644); err != nil {
			t.Fatalf("write golden %s: %v", path, err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read golden %s (regenerate: go test ./internal/convert -update): %v", path, err)
	}
	if !bytes.Equal(got, want) {
		t.Errorf("%s mismatch\n--- got ---\n%s\n--- want ---\n%s", file, got, want)
	}
}

// legacyK8sEnv is this package's own legacy-format fixture. It deliberately does
// not point at bash/env/sample: the bash/ tree is gitignored, so that path does
// not exist on a fresh checkout and CI could never run this test.
const legacyK8sEnv = "testdata/legacy-k8s.env"

// ctrEnv is a container-flavoured legacy env file. There is no committed one --
// the container bootstrap documented its variables inline -- so the fixture is
// written here from the names 000-env.sh reads.
const ctrEnv = `#!/bin/bash
SOLBK_IMAGE="solace-pubsub-standard"
SOLBK_IMG_TAG="10.10.1.128"
SOLBK_ADM_PASS="secret-pass"
SOLBK_REDUNDANCY="yes"
SOLBK_DATA_DIR="/opt/solace/data"
SOLBK_NETWORK_MODE="host"
SOLBK_RUN_USER="1000:1000"
SOLBK_TZ="UTC"
SOLBK_SHM_SIZE="1g"
SOLBK_ULIMIT_NOFILE="2448:1048576"
SOLBK_ULIMIT_MEMLOCK="-1"
SOLBK_ULIMIT_CORE="-1"
SOLBK_SPOOL_MAXUSAGE="100000"
CONTAINER_NAME="solace"
SOLBK_NODE_PRI_NAME="pri-host"
SOLBK_NODE_PRI_IP="10.0.0.1"
SOLBK_NODE_BKP_NAME="bkp-host"
SOLBK_NODE_BKP_IP="10.0.0.2"
SOLBK_NODE_MON_NAME="mon-host"
SOLBK_NODE_MON_IP="10.0.0.3"
SOLBK_REDUNDANCY_PSK="PSKVALUE"
`

// k8sEnv is a minimal but complete k8s-flavoured legacy env file: it carries
// every mandatory value, so a conversion produces no "incomplete" warning and a
// test asserting on KUBE is reading only its own warnings.
const k8sEnv = `#!/bin/bash
SOLBK_NAME="dev-broker"
SOLBK_NS="solace"
SOLBK_IMAGE="solace-pubsub-standard"
SOLBK_IMG_TAG="10.10.1.128"
SOLBK_STORAGE_MSGNODE="30Gi"
SOLBK_ADM_PASS="secret-pass"
`

// k8sEnvNoPass is k8sEnv without the admin password, for the cases where the credentials
// Secret is the one a name points at rather than one this tool builds from material.
var k8sEnvNoPass = strings.Replace(k8sEnv, "SOLBK_ADM_PASS=\"secret-pass\"\n", "", 1)

// strictDecode re-reads generated YAML with config.DecodeStrict, the decoder Load uses,
// so an emitted key that is not in the schema fails the test rather than being
// silently ignored.
func strictDecode(t *testing.T, out []byte) *config.Config {
	t.Helper()
	c, err := config.DecodeStrict(out)
	if err != nil {
		t.Fatalf("generated YAML does not decode against the schema: %v\n%s", err, out)
	}
	return c
}

// checkBlockStyle fails on flow style in generated YAML: outside comments, a '[' anywhere
// and a '{' that is not the empty map `: {}` of an empty platform section.
func checkBlockStyle(t *testing.T, out []byte) {
	t.Helper()
	for _, line := range strings.Split(string(out), "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "#") {
			continue
		}
		if strings.Contains(line, "[") || (strings.Contains(line, "{") && !strings.HasSuffix(line, ": {}")) {
			t.Errorf("flow style in generated YAML: %q", line)
		}
	}
}

func convertOK(t *testing.T, src string, p config.Platform) Result {
	t.Helper()
	res, err := Convert([]byte(src), "fixture", p)
	if err != nil {
		t.Fatalf("Convert: %v", err)
	}
	return res
}

// TestConvertUserPasswordsBecomeAdditionalUsers covers the one legacy variable with
// no like-for-like successor: SOLBK_USR_PASS was a flat "user=password" list, and the
// schema now wants a structured user with an explicit access level. A malformed entry
// is dropped with a warning that must name its POSITION and not its text -- the text
// of a malformed entry is most likely a bare password.
func TestConvertUserPasswordsBecomeAdditionalUsers(t *testing.T) {
	const secret = "UNIQUE-BARE-PASSWORD"
	src := k8sEnv + "declare -a SOLBK_USR_PASS=(\"appuser=app-pass\" \"" + secret + "\" \"=nouser\")\n"
	res := convertOK(t, src, config.K8s)
	c := strictDecode(t, res.YAML)

	if len(c.SEMP.AdditionalUsers) != 1 {
		t.Fatalf("additionalUsers = %+v, want only the one well-formed entry", c.SEMP.AdditionalUsers)
	}
	u := c.SEMP.AdditionalUsers[0]
	if u.Username != "appuser" || u.Password != "app-pass" || u.AccessLevel != "none" {
		t.Errorf("converted user = %+v, want appuser/app-pass with the least-privileged level", u)
	}
	// The list's dash sits at the key's own indent, under semp.
	if want := "\n  additionalUsers:\n  - username: appuser\n    accessLevel: none\n"; !strings.Contains(string(res.YAML), want) {
		t.Errorf("the additional users are not written as a list at the key's indent:\n%s", res.YAML)
	}
	// convertOK succeeding is itself the proof that the emitted level is a valid
	// one: Convert re-reads and validates its own output before returning.
	for _, want := range []string{"entry 1 is not user=password", "entry 2 is not user=password",
		"SOLBK_USR_PASS became semp.additionalUsers with accessLevel: none"} {
		if !hasWarning(res.Warnings, want) {
			t.Errorf("warnings %q should mention %q", res.Warnings, want)
		}
	}
	for _, w := range res.Warnings {
		if strings.Contains(w, secret) {
			t.Errorf("a warning carried the malformed entry verbatim, which is the password: %q", w)
		}
		if strings.Contains(w, "admin.additionalUsers") {
			t.Errorf("the warning names a key that does not exist (admin.additionalUsers): %q", w)
		}
	}
}

// TestConvertLegacyK8sEnv converts this package's own legacy fixture end to end
// and pins the result against a committed golden, so the test owns both halves:
// the legacy input and the YAML it must produce.
func TestConvertLegacyK8sEnv(t *testing.T) {
	raw, err := os.ReadFile(legacyK8sEnv)
	if err != nil {
		t.Fatalf("read %s: %v", legacyK8sEnv, err)
	}
	res, err := Convert(raw, legacyK8sEnv, "")
	if err != nil {
		t.Fatalf("Convert: %v", err)
	}
	checkGolden(t, "legacy-k8s.yaml.golden", res.YAML)
	if res.Platform != config.K8s {
		t.Errorf("detected platform = %q, want k8s", res.Platform)
	}
	c := strictDecode(t, res.YAML)

	// The k8s bootstrap already spelled it true/false, which is now the schema's
	// spelling too -- the container bootstrap's yes/no is what needs translating.
	if c.Redundancy.Enabled != "true" {
		t.Errorf("redundancy.enabled = %q, want true", c.Redundancy.Enabled)
	}
	if c.Image.Name != "solace-pubsub-standard" || c.Image.Tag != "latest" || c.Image.Registry != "localhost" {
		t.Errorf("image = registry %q name %q tag %q", c.Image.Registry, c.Image.Name, c.Image.Tag)
	}
	if c.Image.User != "docker-user" || c.Image.Pass != "docker-pass" {
		t.Error("image.user and image.pass did not carry over")
	}
	// The fixture names all three Secrets and also holds the material each was built from
	// (answer C2): the material is written, no name is, and each old Secret is reported as
	// staying behind in the cluster.
	for _, name := range []string{"credentials", "tls", "imagePull"} {
		if strings.Contains(string(res.YAML), "    "+name+":") {
			t.Errorf("kubernetes.secrets.%s must not be written when the material is:\n%s", name, res.YAML)
		}
	}
	for _, retired := range []string{"adminSecret", "tlsServerSecret", "imagePullSecret", "existing"} {
		if strings.Contains(string(res.YAML), retired) {
			t.Errorf("the YAML names %s, which a material-backed conversion does not write:\n%s", retired, res.YAML)
		}
	}
	for _, old := range []string{"solace-cli-secret", "solace-tls-secret", "registry-pull-secret"} {
		if !hasWarning(res.Warnings, old+`" stays behind`) {
			t.Errorf("warnings %q should say the old Secret %s stays behind", res.Warnings, old)
		}
	}
	for _, w := range res.Warnings {
		for _, secret := range []string{"adminpassword123", "docker-pass", "monitorpassword123"} {
			if strings.Contains(w, secret) {
				t.Errorf("a warning carried a secret value: %q", w)
			}
		}
	}
	if c.K8s.Name != "solace-broker" || c.K8s.Namespace != "solace-namespace" {
		t.Errorf("k8s identity = %q/%q", c.K8s.Name, c.K8s.Namespace)
	}
	if c.K8s.Storage.MsgNodeSize != "16100Mi" || c.K8s.Storage.MonNodeSize != "2300Mi" || c.K8s.Storage.Class != "solace-storage-class" {
		t.Errorf("storage = %+v", c.K8s.Storage)
	}
	if c.SEMP.AdminPass != "adminpassword123" || c.SEMP.MonitorPass != "monitorpassword123" {
		t.Error("admin credentials did not carry over")
	}
	if c.K8s.Resources.Memory != "3410Mi" {
		t.Errorf("kubernetes.resources.memory = %q, want 3410Mi from SOLBK_MSGNODE_MEM", c.K8s.Resources.Memory)
	}
	if c.K8s.Operator.Resources.CPU != "500m" || c.K8s.Operator.Resources.Memory != "512Mi" {
		t.Errorf("operator resources = %+v", c.K8s.Operator.Resources)
	}
	checkBlockStyle(t, res.YAML)
	if c.Scaling.MaxConnections != 100 || c.Scaling.MaxSubscriptions != 50000 {
		t.Errorf("scaling = %+v", c.Scaling)
	}
	// A zero in the source is a real value, not an absent one.
	if c.Scaling.MaxKafkaBridge != 0 || !strings.Contains(string(res.YAML), "maxKafkaBridge: 0") {
		t.Error("maxKafkaBridge: 0 should be written explicitly")
	}
	// Indexed array.
	if len(c.TLS.CAs) != 1 || c.TLS.CAs[0] != "/path/to/ca/cert" {
		t.Errorf("tls.cas = %v", c.TLS.CAs)
	}
	// Associative array. The value is now SOLBK_DOMAINCERT_FOLDER joined onto the
	// filename -- a full host path -- rather than the bare filename alone, since
	// broker.domainCerts.files no longer has a folder to resolve against.
	if want := "/path/to/domain/ca/cert.crt"; c.Broker.DomainCerts.Files["CERT_NAME"] != want {
		t.Errorf("domainCerts.files = %v, want CERT_NAME = %q", c.Broker.DomainCerts.Files, want)
	}
	if len(c.Broker.DomainCerts.Dirs) != 0 {
		t.Errorf("domainCerts.dirs = %v, want unset: convert has no directory walk to offer instead", c.Broker.DomainCerts.Dirs)
	}
	// ${SOLBK_NS} expanded from the earlier assignment.
	if len(c.K8s.Placement.AntiAffinityNS) != 1 || c.K8s.Placement.AntiAffinityNS[0] != "solace-namespace" {
		t.Errorf("antiAffinityNamespaces = %v, want [solace-namespace]", c.K8s.Placement.AntiAffinityNS)
	}
	if c.K8s.Placement.AntiAffinityWeight != 100 {
		t.Errorf("antiAffinityWeight = %d, want 100", c.K8s.Placement.AntiAffinityWeight)
	}
	// The fixture sets REPL_MATE/REPL_CONN_SSL/REPL_PSK, and none of it is carried
	// over: the replication: block now describes BOTH sites of a DR pair -- keyed by
	// virtual-router-name, with endpoints, access and per-VPN active site -- which
	// three variables about one mate cannot populate. Emitting a partial block would
	// produce a file that fails Validate, so it is dropped with the warning below.
	//
	// B5 (a single-quoted `$` surviving expansion) keeps its own coverage in
	// TestParseSingleQuotedDollarSurvives, at the parser level where the bug was; the
	// PSK assertion here was only ever an end-to-end echo of it.
	if c.Replication.Configured() {
		t.Errorf("replication must not be carried over from REPL_*, got %+v", c.Replication)
	}
	// KUBE was expanded unquoted by the bash scripts, so a kubectl profile has to survive
	// the conversion as kubernetes.cli and kubernetes.contextFile (answer 7A).
	if c.K8s.CLI != "kubectl" || c.K8s.ContextFile != "/home/localadmin/.kubeconfig-dev" || c.K8s.Context != "" {
		t.Errorf("kubernetes cli/contextFile/context = %q/%q/%q", c.K8s.CLI, c.K8s.ContextFile, c.K8s.Context)
	}
	// EXDIR is bash plumbing; every other variable in the file is mapped, so the
	// only warning allowed here is the replication advisory -- this fixture does set
	// REPL_MATE/REPL_CONN_SSL/REPL_PSK, and none of them survive into the rebuilt
	// replication: block. Anything else is still a failure.
	// SOLBK_MSGNODE_CPU is the second allowed warning: the fixture sets it, as
	// every real legacy file does, and broker CPU is now fixed by the scaling
	// tier -- so it is dropped with a reason rather than carried over.
	// SOLBK_DOMAINCERT_FOLDER is the third: the fixture sets both it and
	// SOLBK_DOMAINCERT_FILES, so the join warning fires every time this fixture
	// converts. The fourth is "stays behind", once per Secret the fixture names and
	// also holds the material for (asserted above).
	for _, w := range res.Warnings {
		if strings.Contains(w, "REPL_MATE") || strings.Contains(w, "SOLBK_MSGNODE_CPU") ||
			strings.Contains(w, "SOLBK_DOMAINCERT_FOLDER") || strings.Contains(w, "stays behind") {
			continue
		}
		t.Errorf("unexpected warning converting the sample: %s", w)
	}
	if !hasWarning(res.Warnings, "REPL_MATE") {
		t.Error("the sample configures replication, so the not-carried-over advisory should have fired")
	}
	if !hasWarning(res.Warnings, "SOLBK_MSGNODE_CPU") {
		t.Error("the sample sets SOLBK_MSGNODE_CPU, so the removal advisory should have fired")
	}
	if !hasWarning(res.Warnings, "SOLBK_DOMAINCERT_FOLDER") {
		t.Error("the sample sets both SOLBK_DOMAINCERT_FOLDER and _FILES, so the join advisory should have fired")
	}
	// SOLOP_CPU is "500m" in this fixture, so a bare `cpu: "2"` could only be the
	// dropped msgNode one.
	if strings.Contains(string(res.YAML), `cpu: "2"`) {
		t.Errorf("SOLBK_MSGNODE_CPU must not reach the YAML:\n%s", res.YAML)
	}
}

// TestConvertAdminUserIsDroppedOnEveryPlatform covers the one legacy variable with no
// field to land in. SOLBK_ADM_USER named the container's admin user; the schema has no
// username at all now, because the broker's admin user is `admin` everywhere -- Kubernetes
// always required it (the operator reads the fixed username_admin_password key) and the
// container platforms no longer diverge.
//
// Dropped WITH A WARNING rather than silently, on every platform, because it is a real
// behaviour change for the deployment the source file describes: anything logging in as
// the old name stops working. The variable is still READ, so it does not resurface in the
// generic unmapped list, which would say nothing about why.
func TestConvertAdminUserIsDroppedOnEveryPlatform(t *testing.T) {
	for _, tc := range []struct {
		name string
		env  string
		p    config.Platform
	}{
		{"kubernetes", k8sEnv, config.K8s},
		{"docker", ctrEnv, config.Docker},
	} {
		t.Run(tc.name+" drops it and says why", func(t *testing.T) {
			res := convertOK(t, tc.env+"SOLBK_ADM_USER=\"ops\"\n", tc.p)
			if strings.Contains(string(res.YAML), "user:") {
				t.Errorf("no username field exists to emit:\n%s", res.YAML)
			}
			if !hasWarning(res.Warnings, "SOLBK_ADM_USER") {
				t.Errorf("dropping the value must be reported; warnings = %v", res.Warnings)
			}
			// Read, not ignored: an unread variable resurfaces in the generic unmapped
			// list, which says nothing about why the value cannot be carried over.
			if hasWarning(res.Warnings, "no YAML equivalent") {
				t.Errorf("SOLBK_ADM_USER is mapped, not unmapped; warnings = %v", res.Warnings)
			}
			// The whole point of dropping it rather than emitting it: what is written loads.
			if hasWarning(res.Warnings, "will not load as-is") {
				t.Errorf("the converted file must still validate; warnings = %v", res.Warnings)
			}
		})
		t.Run(tc.name+" says nothing when the value was already admin", func(t *testing.T) {
			res := convertOK(t, tc.env+"SOLBK_ADM_USER=\"admin\"\n", tc.p)
			if hasWarning(res.Warnings, "SOLBK_ADM_USER") {
				t.Errorf("admin is what every platform uses, so nothing was lost; warnings = %v", res.Warnings)
			}
		})
	}
}

func TestConvertContainer(t *testing.T) {
	res := convertOK(t, ctrEnv, "")
	if res.Platform != config.Docker {
		t.Errorf("detected platform = %q, want docker (no docker/podman marker)", res.Platform)
	}
	c := strictDecode(t, res.YAML)
	if c.Redundancy.Primary.Name != "pri-host" || c.Redundancy.Primary.Addr != "10.0.0.1" {
		t.Errorf("redundancy.primary = %+v", c.Redundancy.Primary)
	}
	if c.Redundancy.Monitor.Name != "mon-host" || c.Redundancy.PSK != "PSKVALUE" {
		t.Errorf("redundancy = %+v", c.Redundancy)
	}
	if c.Docker.DataDir != "/opt/solace/data" || c.Docker.RunAs != "1000:1000" || c.Docker.Name != "solace" {
		t.Errorf("docker dataDir/runAs/name = %q/%q/%q", c.Docker.DataDir, c.Docker.RunAs, c.Docker.Name)
	}
	// The retired keys must not be EMITTED: a file carrying one no longer loads, so
	// writing it would produce a conversion that fails on the tool's own output.
	// ulimits.core is live, so SOLBK_ULIMIT_CORE carries over as written.
	u := c.Docker.Ulimits
	for _, retired := range []string{"nofile", "memlock", "shmSize"} {
		if strings.Contains(string(res.YAML), retired) {
			t.Errorf("the YAML still names the retired key %s:\n%s", retired, res.YAML)
		}
	}
	if u.Core != "-1" {
		t.Errorf("docker.ulimits.core = %q, want -1 from SOLBK_ULIMIT_CORE", u.Core)
	}
	// Nothing in the bootstraps named a cpuset, so the conversion emits none and the
	// scaling tier supplies it at load. strictDecode stops before ApplyDefaults, so
	// the default has to be asked for explicitly.
	if c.Docker.Resources.CPUSet != "" {
		t.Errorf("convert should emit no cpuset, got %q", c.Docker.Resources.CPUSet)
	}
	// A SEPARATE decode for the defaulted check: ApplyDefaults would also fill
	// maxSpoolUsageMB with the container default of 100000, which is the value the
	// spool assertion below is proving the conversion carried.
	defaulted := strictDecode(t, res.YAML)
	defaulted.ApplyDefaults(config.Docker)
	if defaulted.Docker.Resources.CPUSet != "0-1" {
		t.Errorf("docker.resources.cpuset = %q, want the tier default 0-1", defaulted.Docker.Resources.CPUSet)
	}
	if c.Docker.Network.Mode != "host" {
		t.Errorf("docker.network.mode = %q", c.Docker.Network.Mode)
	}
	if c.Scaling.MaxSpoolUsageMB != 100000 {
		t.Errorf("maxSpoolUsageMB = %d", c.Scaling.MaxSpoolUsageMB)
	}
	// SOLBK_TZ was container-only in bash; the schema has one cross-platform key.
	if c.Timezone != "UTC" {
		t.Errorf("timezone = %q, want UTC (from SOLBK_TZ)", c.Timezone)
	}
	// An ambiguous container file says which section it picked.
	if !hasWarning(res.Warnings, "assumed docker") {
		t.Errorf("warnings = %v, want the assumed-docker note", res.Warnings)
	}
	checkBlockStyle(t, res.YAML)
}

// TestConvertRetiredContainerLimitsAreDropped pins that each retired variable is
// READ (so it counts as mapped and gets a reason) rather than falling through to
// the generic unmapped list, and that the warning names the fixed value.
// SOLBK_ULIMIT_CORE is not among them: it maps to the live ulimits.core
// (TestConvertCarriesTheCoreLimit).
func TestConvertRetiredContainerLimitsAreDropped(t *testing.T) {
	for _, p := range []config.Platform{config.Docker, config.Podman} {
		res := convertOK(t, ctrEnv, p)
		for _, tc := range []struct{ name, key, fixed string }{
			{"SOLBK_SHM_SIZE", "shmSize", "2g"},
			{"SOLBK_ULIMIT_NOFILE", "ulimits.nofile", "2448:1048576"},
			{"SOLBK_ULIMIT_MEMLOCK", "ulimits.memlock", "-1"},
		} {
			if !hasWarning(res.Warnings, tc.name+" is no longer supported") {
				t.Errorf("%s: warnings = %v, want one naming %s", p, res.Warnings, tc.name)
			}
			if !hasWarning(res.Warnings, tc.key+" has no key and is fixed at "+tc.fixed) {
				t.Errorf("%s: the %s warning should say %s has no key and is fixed at %s: %v",
					p, tc.name, tc.key, tc.fixed, res.Warnings)
			}
			if !hasWarning(res.Warnings, tc.fixed) {
				t.Errorf("%s: the %s warning should name the fixed value %s", p, tc.name, tc.fixed)
			}
		}
		// Mapped, not unmapped: a reason beats a bare "dropped" list.
		if hasWarning(res.Warnings, "no YAML equivalent") {
			t.Errorf("%s: a retired limit resurfaced in the unmapped list: %v", p, res.Warnings)
		}
	}
}

// TestConvertCarriesTheCoreLimit: SOLBK_ULIMIT_CORE maps to the live
// <platform>.ulimits.core on both engines, as written, with no warning --
// Load then holds the value to its grammar, naming the key. An unset variable
// writes no ulimits block at all, so the default applies.
func TestConvertCarriesTheCoreLimit(t *testing.T) {
	for _, p := range []config.Platform{config.Docker, config.Podman} {
		res := convertOK(t, strings.Replace(ctrEnv, `SOLBK_ULIMIT_CORE="-1"`, `SOLBK_ULIMIT_CORE="0"`, 1), p)
		c := strictDecode(t, res.YAML)
		core := c.Docker.Ulimits.Core
		if p == config.Podman {
			core = c.Podman.Ulimits.Core
		}
		if core != "0" {
			t.Errorf("%s: ulimits.core = %q, want 0 from SOLBK_ULIMIT_CORE", p, core)
		}
		if hasWarning(res.Warnings, "SOLBK_ULIMIT_CORE") {
			t.Errorf("%s: SOLBK_ULIMIT_CORE maps to a live key and must not be warned about: %v", p, res.Warnings)
		}

		unset := convertOK(t, strings.Replace(ctrEnv, "SOLBK_ULIMIT_CORE=\"-1\"\n", "", 1), p)
		if strings.Contains(string(unset.YAML), "ulimits") {
			t.Errorf("%s: no SOLBK_ULIMIT_CORE should write no ulimits block:\n%s", p, unset.YAML)
		}
	}
}

func TestConvertPlatformDetection(t *testing.T) {
	cases := []struct {
		name  string
		extra string
		want  config.Platform
	}{
		{"podman markers", "PODMAN_ROOTLESS=\"true\"\nQUADLET_DIR=\"/etc/containers/systemd\"\n", config.Podman},
		{"docker markers", "DOCKER_MODE=\"run\"\n", config.Docker},
		{"both container families", "DOCKER_MODE=\"run\"\nPODMAN_ROOTLESS=\"true\"\n", config.Docker},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res := convertOK(t, ctrEnv+tc.extra, "")
			if res.Platform != tc.want {
				t.Errorf("platform = %q, want %q", res.Platform, tc.want)
			}
			strictDecode(t, res.YAML)
		})
	}
}

func TestConvertPodmanSection(t *testing.T) {
	res := convertOK(t, ctrEnv+"PODMAN_ROOTLESS=\"true\"\nQUADLET_DIR=\"/home/u/.config/containers/systemd\"\n", "")
	c := strictDecode(t, res.YAML)
	if c.Podman.Rootful {
		t.Error("PODMAN_ROOTLESS=true is the default now, so podman.rootful must not be set")
	}
	if strings.Contains(string(res.YAML), "rootless") {
		t.Errorf("the retired podman.rootless must never be written:\n%s", res.YAML)
	}
	// podman.quadletDir is no key any more: the directory follows from podman.rootful, so
	// QUADLET_DIR is read, dropped and reported.
	if strings.Contains(string(res.YAML), "quadletDir") || strings.Contains(string(res.YAML), "/home/u/") {
		t.Errorf("QUADLET_DIR must not reach the YAML:\n%s", res.YAML)
	}
	if !hasWarning(res.Warnings, "QUADLET_DIR") || !hasWarning(res.Warnings, "has no key") {
		t.Errorf("warnings = %v, want QUADLET_DIR reported as having no key", res.Warnings)
	}
	if hasWarning(res.Warnings, "no YAML equivalent") {
		t.Errorf("QUADLET_DIR was read, so it must not be reported unmapped: %v", res.Warnings)
	}
	if c.Podman.Name != "solace" {
		t.Errorf("podman.name = %q", c.Podman.Name)
	}
	// The docker section must stay empty when podman was selected.
	if strings.Contains(string(res.YAML), "\ndocker:") {
		t.Errorf("podman conversion emitted a docker section:\n%s", res.YAML)
	}
}

// TestConvertPodmanRootfulKeepsTheLegacyMeaning: the legacy default was rootful, and
// rootless is the schema default now, so a source that meant rootful -- PODMAN_ROOTLESS
// false, or unset -- must come out as `rootful: true` to keep its meaning. An unreadable
// value is read the way the legacy script did, as not true, with a warning.
func TestConvertPodmanRootfulKeepsTheLegacyMeaning(t *testing.T) {
	for _, tc := range []struct {
		name, extra string
		wantWarn    bool
	}{
		{"false", "PODMAN_ROOTLESS=\"false\"\n", false},
		{"unset", "QUADLET_DIR=\"/etc/containers/systemd\"\n", false},
		{"unreadable", "PODMAN_ROOTLESS=\"maybe\"\n", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			res := convertOK(t, ctrEnv+tc.extra, config.Podman)
			c := strictDecode(t, res.YAML)
			if !c.Podman.Rootful {
				t.Errorf("a rootful source must emit podman.rootful: true:\n%s", res.YAML)
			}
			if strings.Contains(string(res.YAML), "rootless") {
				t.Errorf("the retired key must not be written:\n%s", res.YAML)
			}
			if got := hasWarning(res.Warnings, "read as false (rootful)"); got != tc.wantWarn {
				t.Errorf("warning for an unreadable value = %v, want %v: %v", got, tc.wantWarn, res.Warnings)
			}
		})
	}
}

func TestConvertExplicitPlatformWins(t *testing.T) {
	res := convertOK(t, ctrEnv, config.Podman)
	if res.Platform != config.Podman {
		t.Errorf("platform = %q, want podman", res.Platform)
	}
	if hasWarning(res.Warnings, "assumed docker") {
		t.Error("an explicit platform must not emit a detection warning")
	}
	strictDecode(t, res.YAML)
}

func TestConvertUnmappedVariablesWarn(t *testing.T) {
	res := convertOK(t, ctrEnv+"SOMETHING_CUSTOM=\"x\"\nANOTHER_ONE=\"y\"\n", config.Docker)
	if !hasWarning(res.Warnings, "SOMETHING_CUSTOM") || !hasWarning(res.Warnings, "ANOTHER_ONE") {
		t.Errorf("warnings = %v, want both unmapped names", res.Warnings)
	}
}

func TestConvertBashPlumbingIsSilent(t *testing.T) {
	res := convertOK(t, ctrEnv+"EXDIR=\".\"\nGENONLY=true\n", config.Docker)
	for _, name := range []string{"EXDIR", "GENONLY"} {
		if hasWarning(res.Warnings, name) {
			t.Errorf("%s is bash plumbing and should be dropped silently; warnings = %v", name, res.Warnings)
		}
	}
}

// TestConvertKubeMapsToKubernetesClientKeys is the KUBE table of answer 7A. KUBE was
// expanded unquoted by bash, so it could carry a whole profile; the schema now has three
// keys, and only the shapes that fit them convert: any single program the client rules take
// (oc, a path to kubectl), with --kubeconfig and --context in either spelling. A wrapper
// (two words, or sudo) or another flag becomes cli: kubectl with a warning that
// names the KUBE value (a command line from the operator's own file, not a secret).
func TestConvertKubeMapsToKubernetesClientKeys(t *testing.T) {
	cases := []struct {
		name, kube                string
		cli, contextFile, context string
		warn                      bool
	}{
		{"drop-in binary", "oc", "oc", "", "", false},
		{"plain kubectl", "kubectl", "kubectl", "", "", false},
		{"kubeconfig profile", "kubectl --kubeconfig /tmp/kc", "kubectl", "/tmp/kc", "", false},
		{"kubeconfig with equals", "kubectl --kubeconfig=/tmp/kc", "kubectl", "/tmp/kc", "", false},
		{"context", "kubectl --context prod", "kubectl", "", "prod", false},
		{"context with equals", "kubectl --context=prod", "kubectl", "", "prod", false},
		{"both flags", "kubectl --kubeconfig /tmp/kc --context prod", "kubectl", "/tmp/kc", "prod", false},
		{"oc with a kubeconfig", "oc --kubeconfig /tmp/kc", "oc", "/tmp/kc", "", false},
		{"wrapper", "microk8s kubectl", "kubectl", "", "", true},
		{"absolute path", "/usr/local/bin/kubectl", "/usr/local/bin/kubectl", "", "", false},
		{"absolute path with a context", "/opt/bin/oc --context prod", "/opt/bin/oc", "", "prod", false},
		{"a privilege-escalation wrapper", "sudo kubectl", "kubectl", "", "", true},
		{"another flag", "kubectl --namespace x", "kubectl", "", "", true},
		{"flag with no value", "kubectl --kubeconfig", "kubectl", "", "", true},
		{"repeated flag", "kubectl --kubeconfig a --kubeconfig b", "kubectl", "", "", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res := convertOK(t, k8sEnv+"KUBE=\""+tc.kube+"\"\n", config.K8s)
			c := strictDecode(t, res.YAML)
			if c.K8s.CLI != tc.cli || c.K8s.ContextFile != tc.contextFile || c.K8s.Context != tc.context {
				t.Errorf("cli/contextFile/context = %q/%q/%q, want %q/%q/%q", c.K8s.CLI, c.K8s.ContextFile,
					c.K8s.Context, tc.cli, tc.contextFile, tc.context)
			}
			if got := hasWarning(res.Warnings, "KUBE="); got != tc.warn {
				t.Errorf("warned = %v, want %v: %v", got, tc.warn, res.Warnings)
			}
			if tc.warn && !hasWarning(res.Warnings, tc.kube) {
				t.Errorf("the warning should name the KUBE value %q: %v", tc.kube, res.Warnings)
			}
			if hasWarning(res.Warnings, "no YAML equivalent") {
				t.Errorf("KUBE was read, so it must not be reported unmapped: %v", res.Warnings)
			}
		})
	}
}

// TestConvertKubeEchoIsDropped pins the one KUBE value that must not carry over:
// "echo" was the bash trick for previewing commands, and as a real
// kubernetes.cli it would turn every cluster call into a no-op whose stdout the
// parsing steps then misread. The warning has to name what replaced it, which is
// `generate` -- rendering the artifact rather than faking the command away.
func TestConvertKubeEchoIsDropped(t *testing.T) {
	res := convertOK(t, k8sEnv+"KUBE=\"echo\"\n", config.K8s)
	if !hasWarning(res.Warnings, "generate") {
		t.Errorf("KUBE=echo should warn and point at generate; warnings = %v", res.Warnings)
	}
	c := strictDecode(t, res.YAML)
	if c.K8s.CLI != "" || c.K8s.ContextFile != "" || c.K8s.Context != "" {
		t.Errorf("the client keys = %q/%q/%q, want all omitted so the kubectl default applies",
			c.K8s.CLI, c.K8s.ContextFile, c.K8s.Context)
	}
}

// TestConvertKubeSilentOnContainerPlatform: KUBE belongs to the k8s bootstrap, so
// a container conversion consumes it without emitting it and without warning.
func TestConvertKubeSilentOnContainerPlatform(t *testing.T) {
	// The plain CLI, and the values that warn on kubernetes: none of the client keys is
	// written on a container platform, so no warning about them is either.
	for _, kube := range []string{"kubectl", "microk8s kubectl", "echo"} {
		res := convertOK(t, ctrEnv+"KUBE=\""+kube+"\"\n", config.Docker)
		if hasWarning(res.Warnings, "KUBE") {
			t.Errorf("KUBE=%q must be consumed silently on a container platform; warnings = %v", kube, res.Warnings)
		}
		if strings.Contains(string(res.YAML), "kubernetes:") || strings.Contains(string(res.YAML), "kubectl") {
			t.Errorf("a container conversion must not emit the kubernetes client keys:\n%s", res.YAML)
		}
	}
}

func TestConvertRedundancySpellings(t *testing.T) {
	// want is the emitted line, not just the value: the schema spells the switch
	// true/false, both of which are YAML-ambiguous and so are quoted, while a
	// pass-through value like "maybe" is a plain scalar. Both legacy spellings map
	// onto the one the schema accepts -- that translation is the whole job here.
	cases := []struct {
		in, want string
		warn     bool
	}{
		{"true", `enabled: "true"`, false},
		{"yes", `enabled: "true"`, false},
		{"false", `enabled: "false"`, false},
		{"no", `enabled: "false"`, false},
		{"YES", `enabled: "true"`, false},
		{"maybe", "enabled: maybe", true},
	}
	for _, tc := range cases {
		t.Run(tc.in, func(t *testing.T) {
			src := "SOLBK_IMAGE=\"r\"\nSOLBK_IMG_TAG=\"t\"\nSOLBK_ADM_PASS=\"p\"\nSOLBK_NODE_PRI_NAME=\"h\"\nSOLBK_REDUNDANCY=\"" + tc.in + "\"\n"
			res := convertOK(t, src, config.Docker)
			if !strings.Contains(string(res.YAML), tc.want) {
				t.Errorf("missing %q in:\n%s", tc.want, res.YAML)
			}
			if got := hasWarning(res.Warnings, "SOLBK_REDUNDANCY"); got != tc.warn {
				t.Errorf("warned = %v, want %v (warnings %v)", got, tc.warn, res.Warnings)
			}
		})
	}
}

// TestConvertRedundancyOmitted covers the unset case, whose legacy default
// differed by platform: the k8s bootstrap defaulted to standalone -- what this CLI
// now does, so there is nothing to say -- while the container bootstrap defaulted
// to HA. That divergence has to be named rather than quietly turning a
// three-broker group into a single broker. Either way no `enabled` key is emitted, so
// the converter keeps its "only what the source set" contract.
//
// It is `enabled` specifically rather than the whole `redundancy:` section: the node
// table lives under the same key now, and a source that named a node has set something
// worth carrying over even when it left the switch alone.
func TestConvertRedundancyOmitted(t *testing.T) {
	t.Run("container warns about the changed default", func(t *testing.T) {
		src := "SOLBK_IMAGE=\"r\"\nSOLBK_IMG_TAG=\"t\"\nSOLBK_ADM_PASS=\"p\"\nSOLBK_NODE_PRI_NAME=\"h\"\n"
		res := convertOK(t, src, config.Docker)
		if strings.Contains(string(res.YAML), "enabled:") {
			t.Errorf("an unset value must emit no enabled key so the CLI default applies:\n%s", res.YAML)
		}
		if !hasWarning(res.Warnings, "SOLBK_REDUNDANCY") {
			t.Errorf("container conversion should name the changed default, got %v", res.Warnings)
		}
	})
	t.Run("k8s stays silent", func(t *testing.T) {
		src := "SOLBK_NAME=\"b\"\nSOLBK_NS=\"ns\"\nSOLBK_IMAGE=\"r\"\nSOLBK_IMG_TAG=\"t\"\nSOLBK_ADM_PASS=\"p\"\nSOLBK_STORAGE_MSGNODE=\"30Gi\"\n"
		res := convertOK(t, src, config.K8s)
		if hasWarning(res.Warnings, "SOLBK_REDUNDANCY") {
			t.Errorf("the k8s default already matched, so there is nothing to warn about: %v", res.Warnings)
		}
	})
}

// TestConvertDockerRunModeWarns pins the removed run mode: carrying the value over
// would only fail validation later, so it is dropped and the reason named.
func TestConvertDockerRunModeWarns(t *testing.T) {
	src := "SOLBK_IMAGE=\"r\"\nSOLBK_IMG_TAG=\"t\"\nSOLBK_ADM_PASS=\"p\"\nSOLBK_NODE_PRI_NAME=\"h\"\nDOCKER_MODE=\"run\"\n"
	res := convertOK(t, src, config.Docker)
	if strings.Contains(string(res.YAML), "mode: run") {
		t.Errorf("run mode must not be carried over:\n%s", res.YAML)
	}
	if !hasWarning(res.Warnings, "DOCKER_MODE") {
		t.Errorf("warnings should name DOCKER_MODE, got %v", res.Warnings)
	}
}

// TestConvertDockerComposeFileIsDropped pins the retired docker.composeFile: the compose
// file now goes to compose on stdin and is never written, so DOCKER_COMPOSE_FILE has no
// key to carry into. It is read (so it does not resurface as unmapped), dropped from the
// YAML, and named in a warning -- and a file that never set it warns of nothing.
func TestConvertDockerComposeFileIsDropped(t *testing.T) {
	base := "SOLBK_IMAGE=\"r\"\nSOLBK_IMG_TAG=\"t\"\nSOLBK_ADM_PASS=\"p\"\nSOLBK_NODE_PRI_NAME=\"h\"\n"
	res := convertOK(t, base+"DOCKER_COMPOSE_FILE=\"stack/compose.yml\"\n", config.Docker)
	if strings.Contains(string(res.YAML), "composeFile") || strings.Contains(string(res.YAML), "stack/compose.yml") {
		t.Errorf("the retired key must not be carried over:\n%s", res.YAML)
	}
	if !hasWarning(res.Warnings, "DOCKER_COMPOSE_FILE") || !hasWarning(res.Warnings, "no longer used") {
		t.Errorf("warnings should name DOCKER_COMPOSE_FILE as no longer used, got %v", res.Warnings)
	}
	if hasWarning(res.Warnings, "no YAML equivalent") {
		t.Errorf("the variable was read, so it must not be reported unmapped: %v", res.Warnings)
	}
	if res := convertOK(t, base+"DOCKER_COMPOSE_FILE=\"\"\n", config.Docker); hasWarning(res.Warnings, "DOCKER_COMPOSE_FILE") {
		t.Errorf("an empty value is nothing to drop: %v", res.Warnings)
	}
}

// TestConvertOffTierMaxConnWarns covers the legacy value that has no successor:
// SOLBK_SCALING_MAXCONN was any integer, and it is now one of five tiers. The
// value still converts -- rewriting the operator's declared load would be worse
// than reporting it -- and Convert's own re-validation of its output is what
// surfaces the problem, so this needs no dedicated mapping code.
func TestConvertOffTierMaxConnWarns(t *testing.T) {
	src := "SOLBK_IMAGE=\"r\"\nSOLBK_IMG_TAG=\"t\"\nSOLBK_ADM_PASS=\"p\"\nSOLBK_NODE_PRI_NAME=\"h\"\n" +
		"SOLBK_NETWORK_MODE=\"host\"\nSOLBK_DATA_DIR=\"/opt/solace/data\"\nSOLBK_SCALING_MAXCONN=\"5000\"\n"
	res := convertOK(t, src, config.Docker)
	if !strings.Contains(string(res.YAML), "maxConnections: 5000") {
		t.Errorf("the declared load must still be written for the operator to fix:\n%s", res.YAML)
	}
	if !hasWarning(res.Warnings, "will not load as-is") {
		t.Errorf("warnings should flag that the output does not load, got %v", res.Warnings)
	}
	if !hasWarning(res.Warnings, "scaling.maxConnections must be one of") {
		t.Errorf("warnings should carry the tier error, got %v", res.Warnings)
	}
}

// TestConvertSpoolVariablesUnify covers the two legacy names for one key: the k8s
// bootstrap spelled the spool size SOLBK_SCALING_MAXPOOL and the container one
// SOLBK_SPOOL_MAXUSAGE, and scaling.maxSpoolUsageMB is now the only key. Each
// platform's own name wins, and a file carrying both is told which was used
// rather than having one picked in silence.
func TestConvertSpoolVariablesUnify(t *testing.T) {
	const ctrBase = "SOLBK_IMAGE=\"r\"\nSOLBK_IMG_TAG=\"t\"\nSOLBK_ADM_PASS=\"p\"\nSOLBK_NODE_PRI_NAME=\"h\"\n" +
		"SOLBK_NETWORK_MODE=\"host\"\nSOLBK_DATA_DIR=\"/opt/solace/data\"\n"

	// The k8s name alone still converts, on either platform's file.
	res := convertOK(t, ctrBase+"SOLBK_SCALING_MAXPOOL=\"1500\"\n", config.Docker)
	if !strings.Contains(string(res.YAML), "maxSpoolUsageMB: 1500") {
		t.Errorf("the legacy k8s spelling should map to the surviving key:\n%s", res.YAML)
	}
	if strings.Contains(string(res.YAML), "maxPool:") {
		t.Errorf("maxPool was removed and must not be emitted:\n%s", res.YAML)
	}

	// Both set: this platform's own name wins and the other is reported.
	res = convertOK(t, ctrBase+"SOLBK_SPOOL_MAXUSAGE=\"2500\"\nSOLBK_SCALING_MAXPOOL=\"1500\"\n", config.Docker)
	if !strings.Contains(string(res.YAML), "maxSpoolUsageMB: 2500") {
		t.Errorf("the container bootstrap's own variable should win on docker:\n%s", res.YAML)
	}
	if !hasWarning(res.Warnings, "SOLBK_SPOOL_MAXUSAGE was used") {
		t.Errorf("warnings should name which variable won, got %v", res.Warnings)
	}

	// On k8s the preference is the other way round.
	res = convertOK(t, k8sEnv+"SOLBK_SPOOL_MAXUSAGE=\"2500\"\nSOLBK_SCALING_MAXPOOL=\"1500\"\n", config.K8s)
	if !strings.Contains(string(res.YAML), "maxSpoolUsageMB: 1500") {
		t.Errorf("the k8s bootstrap's own variable should win on k8s:\n%s", res.YAML)
	}
	if !hasWarning(res.Warnings, "SOLBK_SCALING_MAXPOOL was used") {
		t.Errorf("warnings should name which variable won, got %v", res.Warnings)
	}
}

func TestConvertBadNumberWarns(t *testing.T) {
	res := convertOK(t, ctrEnv+"SOLBK_SCALING_MAXCONN=\"lots\"\n", config.Docker)
	if !hasWarning(res.Warnings, "is not a number") {
		t.Errorf("warnings = %v, want a not-a-number warning", res.Warnings)
	}
	if strings.Contains(string(res.YAML), "maxConnections") {
		t.Errorf("a non-numeric value must not be written:\n%s", res.YAML)
	}
}

// A bool the bootstraps never enum-checked (SOLOP_WATCH_SOLBK_NS) must not be
// dropped in silence when it carries an unexpected spelling.
func TestConvertBadBooleanWarns(t *testing.T) {
	res := convertOK(t, "SOLBK_NAME=\"b\"\nSOLOP_WATCH_SOLBK_NS=\"sometimes\"\n", config.K8s)
	if !hasWarning(res.Warnings, "SOLOP_WATCH_SOLBK_NS") {
		t.Errorf("warnings = %v, want a bad-boolean warning", res.Warnings)
	}
	if strings.Contains(string(res.YAML), "watchBrokerNamespace") {
		t.Errorf("an unparseable bool must not be written:\n%s", res.YAML)
	}
}

// SOLOP_WATCH_SOLBK_NS lands under kubernetes.operator.watchBrokerNamespace (renamed from
// watchBrokerNs), and the output decodes strictly with the switch off.
func TestConvertWatchBrokerNamespace(t *testing.T) {
	res := convertOK(t, "SOLBK_NAME=\"b\"\nSOLOP_WATCH_SOLBK_NS=\"false\"\n", config.K8s)
	if !strings.Contains(string(res.YAML), "watchBrokerNamespace: false") ||
		strings.Contains(string(res.YAML), "watchBrokerNs") {
		t.Errorf("SOLOP_WATCH_SOLBK_NS must land under watchBrokerNamespace:\n%s", res.YAML)
	}
	if strictDecode(t, res.YAML).K8s.Operator.WatchBrokerNSEnabled() {
		t.Errorf("the switch must read as off:\n%s", res.YAML)
	}
}

// The source name is the one free-form string in the document; a control
// character in it must not be able to end the comment line it sits on.
func TestGeneratedHeaderSanitisesSource(t *testing.T) {
	res, err := Convert([]byte("SOLBK_IMAGE=\"r\"\n"), "evil\nadmin:\n  pass: pwned", config.K8s)
	if err != nil {
		t.Fatalf("Convert: %v", err)
	}
	out := string(res.YAML)
	for _, line := range strings.Split(out, "\n") {
		if strings.HasPrefix(line, "admin:") {
			t.Errorf("source name broke out of the header comment:\n%s", out)
		}
	}
	strictDecode(t, res.YAML)
}

func TestConvertIncompleteEnvWarns(t *testing.T) {
	// No image or admin password: valid to convert, but not yet usable.
	res := convertOK(t, "SOLBK_NAME=\"b\"\nSOLBK_NS=\"ns\"\n", config.K8s)
	if !hasWarning(res.Warnings, "will not load as-is") {
		t.Errorf("warnings = %v, want a will-not-load warning", res.Warnings)
	}
}

func TestConvertUnterminatedArray(t *testing.T) {
	_, err := Convert([]byte("SOLBK_TLS_CERTCAS=(\n  \"/a\"\n"), "fixture", config.K8s)
	if err == nil || !strings.Contains(err.Error(), "unterminated array") {
		t.Fatalf("err = %v, want an unterminated-array error", err)
	}
}

func TestConvertInvalidPlatformSection(t *testing.T) {
	// An unknown platform still converts the shared sections; validation warns.
	res := convertOK(t, ctrEnv, config.Platform("nope"))
	if !hasWarning(res.Warnings, "will not load as-is") {
		t.Errorf("warnings = %v, want the validation warning", res.Warnings)
	}
}

// --- parser ----------------------------------------------------------------

func TestParseAssignmentForms(t *testing.T) {
	src := `#!/bin/bash
# a comment
BARE=value
QUOTED="a value"
SINGLE='single quoted'
EMPTY=""
TRAILING=word   # explanatory comment
export EXPORTED="e"
declare DECLARED="d"
ARRAY=("one" "two" three)
MULTI=(
  "first"
  # a comment inside the array
  "second"
)
declare -A ASSOC=(
	[key1]="v1"
	[key2]="v2"
)
INLINE_ASSOC=([a]="1" [b]="2")
REF="${QUOTED}/suffix"
SHORTREF=$BARE
MISSING="${NOT_SET}x"
notAnAssignment() {
  echo hi
}
`
	v, err := parse(src)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	scalars := map[string]string{
		"BARE":     "value",
		"QUOTED":   "a value",
		"SINGLE":   "single quoted",
		"EMPTY":    "",
		"TRAILING": "word",
		"EXPORTED": "e",
		"DECLARED": "d",
		"REF":      "a value/suffix",
		"SHORTREF": "value",
		"MISSING":  "x",
	}
	for k, want := range scalars {
		if got := v.scalar[k]; got != want {
			t.Errorf("%s = %q, want %q", k, got, want)
		}
	}
	if got := v.array["ARRAY"]; len(got) != 3 || got[0] != "one" || got[2] != "three" {
		t.Errorf("ARRAY = %v", got)
	}
	if got := v.array["MULTI"]; len(got) != 2 || got[0] != "first" || got[1] != "second" {
		t.Errorf("MULTI = %v", got)
	}
	if got := v.assoc["ASSOC"]; got["key1"] != "v1" || got["key2"] != "v2" {
		t.Errorf("ASSOC = %v", got)
	}
	// `[k]=v` entries are an associative array even without `declare -A`.
	if got := v.assoc["INLINE_ASSOC"]; got["a"] != "1" || got["b"] != "2" {
		t.Errorf("INLINE_ASSOC = %v", got)
	}
	if _, ok := v.scalar["notAnAssignment"]; ok {
		t.Error("a function definition must not parse as an assignment")
	}
}

func TestParseScalarListFallback(t *testing.T) {
	// A single-entry list written as a scalar still reads as a one-element list.
	v, err := parse("SOLBK_PRODUCTKEYS=\"only-key\"\n")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if got := v.l("SOLBK_PRODUCTKEYS"); len(got) != 1 || got[0] != "only-key" {
		t.Errorf("l() = %v, want [only-key]", got)
	}
	if got := v.l("SOLBK_TLS_CERTCAS"); got != nil {
		t.Errorf("absent list = %v, want nil", got)
	}
}

func TestParseCRLF(t *testing.T) {
	v, err := parse("A=\"1\"\r\nB=(\r\n  \"x\"\r\n)\r\n")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if v.scalar["A"] != "1" {
		t.Errorf("A = %q", v.scalar["A"])
	}
	if got := v.array["B"]; len(got) != 1 || got[0] != "x" {
		t.Errorf("B = %v", got)
	}
}

func TestParseEscapedQuote(t *testing.T) {
	v, err := parse(`MSG="say \"hi\""` + "\n")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if got, want := v.scalar["MSG"], `say "hi"`; got != want {
		t.Errorf("MSG = %q, want %q", got, want)
	}
}

// TestParseSingleQuotedDollarSurvives is the regression for B5: single quotes
// are bash's idiom for keeping `$` literal, and the old tokenizer stripped
// quoting before expand() ever ran, so a single-quoted PSK containing `$`
// silently truncated to whatever preceded the reference. "s3cret" is not
// assigned anywhere in this fixture, which is exactly the case that used to
// vanish into "" instead of surviving.
func TestParseSingleQuotedDollarSurvives(t *testing.T) {
	v, err := parse(`SOLBK_REDUNDANCY_PSK='p$s3cret'` + "\n")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if got, want := v.scalar["SOLBK_REDUNDANCY_PSK"], "p$s3cret"; got != want {
		t.Errorf("SOLBK_REDUNDANCY_PSK = %q, want %q (single quotes must keep $ literal)", got, want)
	}
}

// TestParseMixedQuotingExpandsOnlyTheExpandableHalf covers a word that
// switches quoting mid-token (`a'$b'"$B"`): the single-quoted half must stay
// literal even though B itself is a known variable, and the double-quoted
// half must still expand, so the fix has to track literalness per segment
// rather than per word.
func TestParseMixedQuotingExpandsOnlyTheExpandableHalf(t *testing.T) {
	src := "B=\"known\"\n" + `MIXED=a'$b'"$B"` + "\n"
	v, err := parse(src)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if got, want := v.scalar["MIXED"], "a$bknown"; got != want {
		t.Errorf("MIXED = %q, want %q (literal '$b' untouched, \"$B\" expanded)", got, want)
	}
}

// TestParseArrayElementsPreserveQuoting covers the array body path (tokenize
// -> per-token expand in parse()), which is a second, separate call site from
// the scalar path above and must apply the same per-segment rule.
func TestParseArrayElementsPreserveQuoting(t *testing.T) {
	src := "KNOWN=\"value\"\n" + `ARR=('p$q' "$KNOWN")` + "\n"
	v, err := parse(src)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	got := v.array["ARR"]
	if len(got) != 2 || got[0] != "p$q" || got[1] != "value" {
		t.Errorf("ARR = %v, want [p$q value]", got)
	}
}

// TestParseDoubleQuotedBackslashEscapes covers the second way the same secret
// loss could happen, which the single-quote fix alone did not close: inside
// double quotes bash honours a backslash before exactly $, `, " and \, and
// leaves it LITERAL before anything else.
//
// Stripping it unconditionally, as the tokenizer used to, broke both halves --
// "\$SECRET" became an expandable $SECRET and truncated the same way B5 did,
// and "C:\Users\me" quietly lost its separators. An escaped character is
// emitted as its own literal segment, so it can never reach the substitution.
func TestParseDoubleQuotedBackslashEscapes(t *testing.T) {
	for _, tc := range []struct{ name, src, key, want string }{
		{"escaped dollar stays literal", `S="\$s3cret"` + "\n", "S", "$s3cret"},
		{"escaped dollar survives even when the name IS assigned",
			"s3cret=\"leaked\"\n" + `S="\$s3cret"` + "\n", "S", "$s3cret"},
		{"a backslash before anything else is kept", `P="C:\Users\me"` + "\n", "P", `C:\Users\me`},
		{"an escaped quote still closes nothing", `Q="a\"b"` + "\n", "Q", `a"b`},
		{"an escaped backslash collapses to one", `B="a\\b"` + "\n", "B", `a\b`},
		{"an unescaped reference still expands", "N=\"v\"\n" + `E="$N"` + "\n", "E", "v"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			v, err := parse(tc.src)
			if err != nil {
				t.Fatalf("parse: %v", err)
			}
			if got := v.scalar[tc.key]; got != tc.want {
				t.Errorf("%s = %q, want %q", tc.key, got, tc.want)
			}
		})
	}
}

func TestUnmappedTracksFileOrder(t *testing.T) {
	v, err := parse("ZED=\"1\"\nALPHA=\"2\"\nSOLBK_IMAGE=\"i\"\n")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	_ = v.s("SOLBK_IMAGE")
	got := v.unmapped()
	if len(got) != 2 || got[0] != "ZED" || got[1] != "ALPHA" {
		t.Errorf("unmapped = %v, want [ZED ALPHA] in file order", got)
	}
}

// --- emitter ---------------------------------------------------------------

func TestScalarQuoting(t *testing.T) {
	cases := []struct{ in, want string }{
		{"plain", "plain"},
		{"with-dash.and.dot", "with-dash.and.dot"},
		{"", `""`},
		{"yes", `"yes"`},
		{"no", `"no"`},
		{"true", `"true"`},
		{"null", `"null"`},
		{"10.10.1.128", `"10.10.1.128"`},
		{"100", `"100"`},
		{"/path/to/x", `"/path/to/x"`},
		{"a: b", `"a: b"`},
		{"has # hash", `"has # hash"`},
		{"1000:1048576", `"1000:1048576"`},
		{`quote"inside`, `"quote\"inside"`},
		{`back\slash`, `"back\\slash"`},
		// Every control character is escaped, not only the three with a short spelling:
		// an ANSI escape inside a bash-file password must not reach the YAML raw.
		{"esc\x1bhere", `"esc\x1bhere"`},
		{"nul\x00del\x7f", `"nul\x00del\x7f"`},
	}
	for _, tc := range cases {
		if got := scalar(tc.in); got != tc.want {
			t.Errorf("scalar(%q) = %s, want %s", tc.in, got, tc.want)
		}
	}
}

func TestEmptyBlocksOmitted(t *testing.T) {
	res := convertOK(t, "SOLBK_IMAGE=\"r\"\nSOLBK_IMG_TAG=\"t\"\nSOLBK_ADM_PASS=\"p\"\nSOLBK_NODE_PRI_NAME=\"h\"\n", config.Docker)
	out := string(res.YAML)
	for _, absent := range []string{"tls:", "replication:", "loadBalancer:", "placement:", "storage:"} {
		if strings.Contains(out, absent) {
			t.Errorf("empty block %q should be omitted:\n%s", absent, out)
		}
	}
	if !strings.Contains(out, "image:") || !strings.Contains(out, "redundancy:") {
		t.Errorf("populated blocks are missing:\n%s", out)
	}
}

func TestGeneratedHeader(t *testing.T) {
	res, err := Convert([]byte("SOLBK_IMAGE=\"r\"\n"), "bash/env/prod", config.K8s)
	if err != nil {
		t.Fatalf("Convert: %v", err)
	}
	if !strings.HasPrefix(string(res.YAML), "# Generated by `solace-util convert` from bash/env/prod.") {
		t.Errorf("missing provenance header:\n%s", res.YAML)
	}
}

// TestConvertAdminSecretAlias covers the SOLBK_ADM_SECRET alias: the repo's own
// bootstraps only ever defined SOLBK_USR_SECRET, but hand-maintained env files
// exist that named the same Secret SOLBK_ADM_SECRET, so both convert to
// kubernetes.secrets.credentials.existing when the file holds no admin password. When the
// two disagree the canonical name wins and the choice is reported rather than made in
// silence.
func TestConvertAdminSecretAlias(t *testing.T) {
	t.Run("alias alone maps", func(t *testing.T) {
		res := convertOK(t, k8sEnvNoPass+"SOLBK_ADM_SECRET=\"alias-secret\"\n", config.K8s)
		if got := strictDecode(t, res.YAML).K8s.Secrets.Credentials.Existing; got != "alias-secret" {
			t.Errorf("kubernetes.secrets.credentials.existing = %q, want the alias value", got)
		}
		if hasWarning(res.Warnings, "SOLBK_ADM_SECRET") {
			t.Errorf("a clean alias mapping should not warn; warnings = %v", res.Warnings)
		}
	})
	t.Run("canonical wins on disagreement", func(t *testing.T) {
		res := convertOK(t, k8sEnvNoPass+"SOLBK_USR_SECRET=\"canonical\"\nSOLBK_ADM_SECRET=\"alias-secret\"\n", config.K8s)
		if got := strictDecode(t, res.YAML).K8s.Secrets.Credentials.Existing; got != "canonical" {
			t.Errorf("kubernetes.secrets.credentials.existing = %q, want the canonical SOLBK_USR_SECRET value", got)
		}
		if !hasWarning(res.Warnings, "disagree") {
			t.Errorf("a conflicting alias must be reported; warnings = %v", res.Warnings)
		}
	})
	t.Run("agreeing alias is silent", func(t *testing.T) {
		res := convertOK(t, k8sEnvNoPass+"SOLBK_USR_SECRET=\"same\"\nSOLBK_ADM_SECRET=\"same\"\n", config.K8s)
		if got := strictDecode(t, res.YAML).K8s.Secrets.Credentials.Existing; got != "same" {
			t.Errorf("kubernetes.secrets.credentials.existing = %q, want %q", got, "same")
		}
		if hasWarning(res.Warnings, "SOLBK_ADM_SECRET") {
			t.Errorf("an agreeing alias should not warn; warnings = %v", res.Warnings)
		}
	})
	t.Run("alias names the old Secret when the password is written", func(t *testing.T) {
		res := convertOK(t, k8sEnv+"SOLBK_ADM_SECRET=\"alias-secret\"\n", config.K8s)
		if !hasWarning(res.Warnings, `"alias-secret" stays behind`) {
			t.Errorf("the alias is the old Secret's name; warnings = %v", res.Warnings)
		}
	})
}

// TestConvertWritesTheLegacyAdminSecretDefault: the bash tool defaulted the admin Secret
// to solace-admin-secret, and this schema derives <kubernetes.name>-admin instead. A legacy
// broker was built under the bash default, so a file that relied on it and holds no admin
// password gets the name written out as kubernetes.secrets.credentials.existing --
// converting must not repoint a running broker at a Secret it never had. With a password in
// the file the material is written instead and the default name is the one reported as
// staying behind.
func TestConvertWritesTheLegacyAdminSecretDefault(t *testing.T) {
	res := convertOK(t, k8sEnvNoPass, config.K8s) // no SOLBK_USR_SECRET, no SOLBK_ADM_SECRET
	if got := strictDecode(t, res.YAML).K8s.Secrets.Credentials.Existing; got != "solace-admin-secret" {
		t.Errorf("kubernetes.secrets.credentials.existing = %q, want the bash default the legacy broker was built under", got)
	}
	if hasWarning(res.Warnings, "stays behind") {
		t.Errorf("no material was written, so no Secret is left behind: %v", res.Warnings)
	}

	res = convertOK(t, k8sEnv, config.K8s) // password present, no name
	c := strictDecode(t, res.YAML)
	if c.K8s.Secrets.Credentials.Existing != "" || c.SEMP.AdminPass != "secret-pass" {
		t.Errorf("material must be written and no name: existing %q", c.K8s.Secrets.Credentials.Existing)
	}
	if !hasWarning(res.Warnings, `"solace-admin-secret" stays behind`) {
		t.Errorf("the default name is the old Secret to report; warnings = %v", res.Warnings)
	}
}

// TestConvertSecretMaterialBeatsTheOldName is answer C2: this tool builds each Secret from
// the material in the file under a derived name, or uses the one named in existing, never
// both. A source with a name and the material it was built from keeps the material, drops
// the name and says the old Secret stays behind; a name with no material is the Secret the
// broker runs with and becomes existing. Either one of the two material variables counts.
// No warning carries a secret value.
func TestConvertSecretMaterialBeatsTheOldName(t *testing.T) {
	for _, tc := range []struct {
		name, env, old string
		behind         bool      // the old Secret is reported as staying behind
		want           [3]string // credentials, tls, imagePull existing
	}{
		{"credentials: password and name", k8sEnv + "SOLBK_USR_SECRET=\"old-admin\"\n", "old-admin", true,
			[3]string{"", "", ""}},
		{"credentials: name alone", k8sEnvNoPass + "SOLBK_USR_SECRET=\"old-admin\"\n", "old-admin", false,
			[3]string{"old-admin", "", ""}},
		{"tls: cert and name", k8sEnv + "SOLBK_SVR_SECRET=\"old-tls\"\nSOLBK_TLS_CERT=\"/t/c.crt\"\n", "old-tls", true,
			[3]string{"", "", ""}},
		{"tls: key and name", k8sEnv + "SOLBK_SVR_SECRET=\"old-tls\"\nSOLBK_TLS_CERTKEY=\"/t/c.key\"\n", "old-tls", true,
			[3]string{"", "", ""}},
		{"tls: name alone", k8sEnv + "SOLBK_SVR_SECRET=\"old-tls\"\n", "old-tls", false,
			[3]string{"", "old-tls", ""}},
		{"image pull: user and name", k8sEnv + "IMAGEREPO_SECRET=\"old-pull\"\nIMAGEREPO_USER=\"u\"\n", "old-pull", true,
			[3]string{"", "", ""}},
		{"image pull: pass and name", k8sEnv + "IMAGEREPO_SECRET=\"old-pull\"\nIMAGEREPO_PASS=\"pw-value\"\n", "old-pull", true,
			[3]string{"", "", ""}},
		{"image pull: name alone", k8sEnv + "IMAGEREPO_SECRET=\"old-pull\"\n", "old-pull", false,
			[3]string{"", "", "old-pull"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			res := convertOK(t, tc.env, config.K8s)
			c := strictDecode(t, res.YAML)
			got := [3]string{c.K8s.Secrets.Credentials.Existing, c.K8s.Secrets.TLS.Existing, c.K8s.Secrets.ImagePull.Existing}
			if got != tc.want {
				t.Errorf("existing credentials/tls/imagePull = %q, want %q", got, tc.want)
			}
			if has := hasWarning(res.Warnings, `"`+tc.old+`" stays behind`); has != tc.behind {
				t.Errorf("%q reported as staying behind = %v, want %v: %v", tc.old, has, tc.behind, res.Warnings)
			}
			for _, w := range res.Warnings {
				if strings.Contains(w, "secret-pass") || strings.Contains(w, "pw-value") {
					t.Errorf("a warning carried a secret value: %q", w)
				}
			}
			checkBlockStyle(t, res.YAML)
		})
	}
}

// TestConvertK8sSecretNamesAreK8sOnly covers the container-platform treatment of
// the two variables that name Kubernetes Secret objects: they cannot land
// anywhere in a docker/podman file, so each is dropped with the reason and its
// kubernetes.* home named -- not resurfaced in the generic unmapped list.
func TestConvertK8sSecretNamesAreK8sOnly(t *testing.T) {
	src := ctrEnv + "IMAGEREPO_SECRET=\"registry-pull-secret\"\nSOLBK_SVR_SECRET=\"solace-tls-secret\"\n"
	res := convertOK(t, src, config.Docker)
	for _, want := range []string{"kubernetes.secrets.imagePull.existing", "kubernetes.secrets.tls.existing"} {
		if !hasWarning(res.Warnings, want) {
			t.Errorf("warnings %v should name %s", res.Warnings, want)
		}
	}
	if hasWarning(res.Warnings, "no YAML equivalent") {
		t.Errorf("the two secrets must not resurface in the unmapped list; warnings = %v", res.Warnings)
	}
	out := string(res.YAML)
	for _, forbidden := range []string{"pullSecret", "tlsServerSecret", "serverSecret", "existing", "kubernetes:"} {
		if strings.Contains(out, forbidden) {
			t.Errorf("container YAML must not carry %s:\n%s", forbidden, out)
		}
	}
}

// TestConvertServicePorts covers SOLBK_PORTS on Kubernetes, "name=containerPort[:servicePort]
// [/proto]", which becomes kubernetes.service.ports: port is the Service's port (the
// servicePort, else the container port), targetPort is written only when it differs, and the
// protocol is upper-cased. An entry of any other shape is dropped by its position, and the
// ports list sits at the dash-at-the-parent-key indent.
func TestConvertServicePorts(t *testing.T) {
	src := k8sEnv + "SOLBK_PORTS=(\"semp=8080\" \"smf=55555:30555\" \"web=8008/tcp\" \"tls=1443:443/udp\" " +
		"\"bad\" \"=80\" \"x=abc\" \"y=80:zz\")\n"
	res := convertOK(t, src, config.K8s)
	c := strictDecode(t, res.YAML)
	want := []struct {
		name         string
		port, target int
		proto        string
	}{
		{"semp", 8080, 0, ""},
		{"smf", 30555, 55555, ""},
		{"web", 8008, 0, "TCP"},
		{"tls", 443, 1443, "UDP"},
	}
	got := c.K8s.Service.Ports
	if len(got) != len(want) {
		t.Fatalf("service.ports = %+v, want the %d well-formed entries", got, len(want))
	}
	for i, w := range want {
		if got[i].Name != w.name || got[i].Port != w.port || got[i].TargetPort != w.target || got[i].Protocol != w.proto {
			t.Errorf("service.ports[%d] = %+v, want %+v", i, got[i], w)
		}
	}
	for _, pos := range []string{"4", "5", "6", "7"} {
		if !hasWarning(res.Warnings, "SOLBK_PORTS entry "+pos+" is not name=containerPort[:servicePort][/proto]") {
			t.Errorf("entry %s should be reported by position: %v", pos, res.Warnings)
		}
	}
	// A targetPort equal to the port is left out, a differing one is written.
	if !strings.Contains(string(res.YAML), "    ports:\n    - name: semp\n      port: 8080\n    - name: smf\n      port: 30555\n"+
		"      targetPort: 55555\n") {
		t.Errorf("service.ports is not laid out as expected:\n%s", res.YAML)
	}
	checkBlockStyle(t, res.YAML)
}

// TestConvertLoadBalancerAnnotations covers SOLBK_LOADBALANCER_ANOTN's "key: value" entries,
// which become the kubernetes.service.annotations map, written in key order; an entry with
// no key (no colon, or nothing before it) is dropped by position. The MetalLB address and
// pool beside them land under kubernetes.service.loadBalancer.
func TestConvertLoadBalancerAnnotations(t *testing.T) {
	src := k8sEnv + "SOLBK_LOADBALANCER_IP=\"10.0.0.5\"\nSOLBK_IPPOOL=\"pool1\"\n" +
		"SOLBK_LOADBALANCER_ANOTN=(\"service.beta/x: a: b\" \"metallb.universe.tf/allow-shared-ip: key1\" " +
		"\"nocolon\" \": v\")\n"
	res := convertOK(t, src, config.K8s)
	c := strictDecode(t, res.YAML)
	wantAnn := map[string]string{"metallb.universe.tf/allow-shared-ip": "key1", "service.beta/x": "a: b"}
	if got := c.K8s.Service.Annotations; len(got) != len(wantAnn) ||
		got["metallb.universe.tf/allow-shared-ip"] != "key1" || got["service.beta/x"] != "a: b" {
		t.Errorf("service.annotations = %v, want %v", got, wantAnn)
	}
	if lb := c.K8s.Service.LoadBalancer; lb.IP != "10.0.0.5" || lb.IPPool != "pool1" {
		t.Errorf("service.loadBalancer = %+v", lb)
	}
	for _, pos := range []string{"2", "3"} {
		if !hasWarning(res.Warnings, "SOLBK_LOADBALANCER_ANOTN entry "+pos+" is not") {
			t.Errorf("entry %s should be reported by position: %v", pos, res.Warnings)
		}
	}
	if !strings.Contains(string(res.YAML), "    annotations:\n      \"metallb.universe.tf/allow-shared-ip\": key1\n"+
		"      \"service.beta/x\": \"a: b\"\n") {
		t.Errorf("annotations should be written in key order:\n%s", res.YAML)
	}
	checkBlockStyle(t, res.YAML)
}

// TestOperatorImageSplit covers SOLOP_IMAGE, one reference string, split into
// a registry, a name and a tag. The first path part is the registry when it holds a '.' or a
// ':' or is localhost, and a registry is reported (the operator has no registry key); a
// digest after '@' becomes the tag; a reference with no tag is reported, and nothing is
// invented for it.
func TestOperatorImageSplit(t *testing.T) {
	for _, tc := range []struct {
		ref  string
		want imageRef
		warn bool
	}{
		{"", imageRef{}, false},
		{"  ", imageRef{}, false},
		{"solace/pubsubplus-eventbroker-operator:1.4.2", imageRef{"", "solace/pubsubplus-eventbroker-operator", "1.4.2"}, false},
		{"ghcr.io/solacedev/op:1.5", imageRef{"ghcr.io", "solacedev/op", "1.5"}, true},
		{"localhost/op:1", imageRef{"localhost", "op", "1"}, true},
		{"reg:5000/op:1", imageRef{"reg:5000", "op", "1"}, true},
		{"op:1", imageRef{"", "op", "1"}, false},
		{" op:1 ", imageRef{"", "op", "1"}, false},
		{"op@sha256:abc", imageRef{"", "op", "sha256:abc"}, false},
		{"ghcr.io/x/op@sha256:abc", imageRef{"ghcr.io", "x/op", "sha256:abc"}, true},
		{"ghcr.io/x/op", imageRef{"ghcr.io", "x/op", ""}, true},
		{"localhost:5000/op", imageRef{"localhost:5000", "op", ""}, true},
		{"op", imageRef{"", "op", ""}, true},
	} {
		got, warns := operatorImage(tc.ref)
		if got != tc.want {
			t.Errorf("operatorImage(%q) = %+v, want %+v", tc.ref, got, tc.want)
		}
		if (len(warns) > 0) != tc.warn {
			t.Errorf("operatorImage(%q) warnings = %v, want a warning = %v", tc.ref, warns, tc.warn)
		}
	}
}

// TestConvertOperatorImage is the same split end to end: the name and the tag land under
// kubernetes.operator.image, SOLOP_CPU and SOLOP_MEM under operator.resources, a registry
// in the reference is dropped with a warning (the key is not in the schema, so the output
// still loads strictly), and a reference with no tag leaves the tag unset with the warning.
func TestConvertOperatorImage(t *testing.T) {
	res := convertOK(t, k8sEnv+"SOLOP_IMAGE=\"ghcr.io/solacedev/op:1.5\"\nSOLOP_CPU=\"250m\"\nSOLOP_MEM=\"1Gi\"\n", config.K8s)
	op := strictDecode(t, res.YAML).K8s.Operator
	if op.Image.Name != "solacedev/op" || op.Image.Tag != "1.5" {
		t.Errorf("operator.image = %+v", op.Image)
	}
	if strings.Contains(string(res.YAML), "ghcr.io") {
		t.Errorf("the registry has no key to land under:\n%s", res.YAML)
	}
	if !hasWarning(res.Warnings, "SOLOP_IMAGE names the registry ghcr.io") {
		t.Errorf("a registry in SOLOP_IMAGE must be reported: %v", res.Warnings)
	}
	if op.Resources.CPU != "250m" || op.Resources.Memory != "1Gi" {
		t.Errorf("operator.resources = %+v", op.Resources)
	}
	res = convertOK(t, k8sEnv+"SOLOP_IMAGE=\"solacedev/op:1.5\"\n", config.K8s)
	if hasWarning(res.Warnings, "SOLOP_IMAGE") {
		t.Errorf("a name and a tag need no warning: %v", res.Warnings)
	}

	res = convertOK(t, k8sEnv+"SOLOP_IMAGE=\"solace/op\"\n", config.K8s)
	op = strictDecode(t, res.YAML).K8s.Operator
	if op.Image.Name != "solace/op" || op.Image.Tag != "" {
		t.Errorf("operator.image = %+v, want a name and no tag", op.Image)
	}
	if !hasWarning(res.Warnings, "SOLOP_IMAGE has no tag") {
		t.Errorf("a missing tag must be reported: %v", res.Warnings)
	}
}

// TestConvertContainerRuntime covers CONTAINER_RUNTIME, which named the engine binary.
// docker.cli and podman.cli take any single program, so a value that is one is written as
// the platform's cli; the other engine's name, a value of two words and a privilege-escalation
// wrapper are dropped with a warning naming the variable, its value and the platform, and an
// unset value says nothing.
func TestConvertContainerRuntime(t *testing.T) {
	for _, tc := range []struct {
		name, runtime string
		p             config.Platform
		cli           string
		warn          bool
	}{
		{"docker on docker", "docker", config.Docker, "docker", false},
		{"podman on docker", "podman", config.Docker, "", true},
		{"other binary on docker", "nerdctl", config.Docker, "nerdctl", false},
		{"absolute path on docker", "/opt/bin/docker", config.Docker, "/opt/bin/docker", false},
		{"two words on docker", "docker --debug", config.Docker, "", true},
		{"a wrapper on docker", "sudo", config.Docker, "", true},
		{"podman on podman", "podman", config.Podman, "podman", false},
		{"docker on podman", "docker", config.Podman, "", true},
		{"unset", "", config.Docker, "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			src := ctrEnv
			if tc.runtime != "" {
				src += "CONTAINER_RUNTIME=\"" + tc.runtime + "\"\n"
			}
			res := convertOK(t, src, tc.p)
			c := strictDecode(t, res.YAML)
			got := c.Docker.CLI
			if tc.p == config.Podman {
				got = c.Podman.CLI
			}
			if got != tc.cli {
				t.Errorf("%s.cli = %q, want %q", tc.p, got, tc.cli)
			}
			if got := hasWarning(res.Warnings, "CONTAINER_RUNTIME="); got != tc.warn {
				t.Errorf("warned = %v, want %v: %v", got, tc.warn, res.Warnings)
			}
			if tc.warn && (!hasWarning(res.Warnings, tc.runtime) || !hasWarning(res.Warnings, string(tc.p))) {
				t.Errorf("the warning should name the value and the platform: %v", res.Warnings)
			}
			if hasWarning(res.Warnings, "no YAML equivalent") {
				t.Errorf("CONTAINER_RUNTIME was read, so it must not be reported unmapped: %v", res.Warnings)
			}
		})
	}
}

// TestConvertListsSitAtTheParentIndent pins the list layout of every emitter path: a list's
// dash is at the same indent as its parent key (tls.cas, a placement list, the container
// network.ports), and the whole document is block style.
func TestConvertListsSitAtTheParentIndent(t *testing.T) {
	k8s := convertOK(t, k8sEnv+"SOLBK_TLS_CERTCAS=(\"/a\" \"/b\")\nSOLBK_NODETOL_PRI=(\"k=v:NoSchedule\")\n", config.K8s)
	for _, want := range []string{
		"  cas:\n  - \"/a\"\n  - \"/b\"\n",
		"    tolerationsPrimary:\n    - \"k=v:NoSchedule\"\n",
	} {
		if !strings.Contains(string(k8s.YAML), want) {
			t.Errorf("missing %q in:\n%s", want, k8s.YAML)
		}
	}
	checkBlockStyle(t, k8s.YAML)

	ctr := convertOK(t, ctrEnv+"SOLBK_PORTS=(\"8080:8080\" \"55555:55555\")\n", config.Docker)
	if want := "    ports:\n    - \"8080:8080\"\n    - \"55555:55555\"\n"; !strings.Contains(string(ctr.YAML), want) {
		t.Errorf("missing %q in:\n%s", want, ctr.YAML)
	}
	if got := strictDecode(t, ctr.YAML).Docker.Network.Ports; len(got) != 2 || got[0] != "8080:8080" {
		t.Errorf("docker.network.ports = %v", got)
	}
	checkBlockStyle(t, ctr.YAML)
}

// TestConvertImageRepoPathWithoutImageWarns covers a legacy IMAGEREPO_HOST that carries a
// path (ghcr.io/solace) while SOLBK_IMAGE is empty: the path has no image.name to move to,
// so it is dropped, and the converter must say so. With SOLBK_IMAGE set the path moves and
// only the moved-path warning fires.
func TestConvertImageRepoPathWithoutImageWarns(t *testing.T) {
	base := "SOLBK_IMG_TAG=\"t\"\nSOLBK_ADM_PASS=\"p\"\nSOLBK_NODE_PRI_NAME=\"h\"\nIMAGEREPO_HOST=\"ghcr.io/solace\"\n"
	const dropped = "SOLBK_IMAGE is empty"

	res := convertOK(t, base, config.Docker)
	if !hasWarning(res.Warnings, dropped) {
		t.Errorf("IMAGEREPO_HOST path with an empty SOLBK_IMAGE gave no dropped-path warning: %q", res.Warnings)
	}

	res = convertOK(t, base+"SOLBK_IMAGE=\"pubsub\"\n", config.Docker)
	if hasWarning(res.Warnings, dropped) {
		t.Errorf("SOLBK_IMAGE is set, but the dropped-path warning fired: %q", res.Warnings)
	}
	if !hasWarning(res.Warnings, "moved to the front of image.name") {
		t.Errorf("SOLBK_IMAGE is set, so the moved-path warning should fire: %q", res.Warnings)
	}
}

func hasWarning(warns []string, substr string) bool {
	for _, w := range warns {
		if strings.Contains(w, substr) {
			return true
		}
	}
	return false
}
