package render

import (
	"bytes"
	"flag"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/hafio/go-deploy-utility/containerart/artifacttest"
	"github.com/hafio/go-deploy-utility/envblock"
	"github.com/hafio/go-deploy-utility/podman"
	"gopkg.in/yaml.v3"

	"solace/internal/config"
)

// -update regenerates the testdata goldens from the current renderers. Run it
// only after eyeballing the diff -- the committed goldens are the reviewed
// expected output, so `go test ./internal/render` guards against regressions.
var update = flag.Bool("update", false, "regenerate golden files in testdata/")

// sampleFixture is the shared env file every golden renders from: the user
// template doubles as the golden fixture (one fixture, all three platforms).
const sampleFixture = "../../env/sample.yaml"

// goldenCertPath and goldenCertKeyPath replace whatever config.Load resolved
// tls.cert and tls.certKey to.
//
// They exist because Load now rebases a relative host path onto the env file's own
// directory, so the real values are <checkout>/env/certs/tls.crt -- machine-specific
// AND OS-specific, which a byte-compared golden can never hold. Without this the
// same test writes C:\Users\...\env\certs\tls.crt here and /home/runner/... in CI.
//
// Absolute and posix-shaped on purpose: absolute is what the rebase produces for
// every real deployment, and posix is the only shape that means anything in these
// artifacts, which are read by a container engine on Linux.
//
// Set UNCONDITIONALLY. They used to be applied only when the fixture already set them,
// which stopped being safe once the sample shipped with TLS commented out: the goldens
// would then have quietly stopped covering the server certificate at all -- the quadlet
// and compose secrets, the CR tls block -- and a golden that covers less still passes.
//
// The fixture supplying TLS is the right way round anyway. What these goldens exist to pin
// is what the RENDERERS emit for a TLS-configured broker, which should not depend on
// whether the shipped starter file happens to opt into it.
//
// The pair makes this tool build the TLS Secret, so the CR golden's tls block carries the
// derived <kubernetes.name>-tls (TestTLSBlockFollowsTheStates pins the other states).
const (
	goldenCertPath    = "/etc/solace/certs/tls.crt"
	goldenCertKeyPath = "/etc/solace/certs/tls.key"

	// goldenCertBundle stands in for the bytes broker.ServerCertBundle would read.
	// render is pure and cannot open a file, so the secret-script golden needs a
	// fixed fake -- and a fixed one is also what keeps that golden machine-independent
	// and free of a real private key.
	goldenCertBundle = "-----BEGIN PRIVATE KEY-----\nGOLDENKEY\n-----END PRIVATE KEY-----\n" +
		"-----BEGIN CERTIFICATE-----\nGOLDENCERT\n-----END CERTIFICATE-----\n"
)

// assertNoCheckoutPath fails when a rendered artifact carries the directory this
// repository is checked out into, under either separator spelling.
//
// It is the guard for a whole class of mistake rather than one field: a golden that
// held such a path would pass for whoever generated it and fail for everyone else,
// including CI, and the failure would name a line rather than the cause.
func assertNoCheckoutPath(t *testing.T, baseDir string, got []byte) {
	t.Helper()
	if baseDir == "" {
		t.Fatal("the render fixture has no base directory: config.Load should have derived one, so either " +
			"the rebase stopped running or the fixture stopped going through Load")
	}
	body := string(got)
	for _, spelling := range []string{baseDir, filepath.ToSlash(baseDir)} {
		if strings.Contains(body, spelling) {
			t.Errorf("the rendered artifact carries this checkout's own directory %q.\n"+
				"A golden cannot hold a machine-specific path. Pin the offending fixture field to a fixed "+
				"absolute value, the way goldenCertPath pins tls.cert.", spelling)
			return
		}
	}
}

func load(t *testing.T, p config.Platform) *config.Config {
	t.Helper()
	c, err := config.Load(sampleFixture, p)
	if err != nil {
		t.Fatalf("load %s under %s: %v", sampleFixture, p, err)
	}
	c.TLS.Cert = goldenCertPath
	c.TLS.CertKey = goldenCertKeyPath
	return c
}

// loadRootful is the podman sample under the rootful engine. The sample deploys
// rootless, the default, so the flag is set and the two setDefault fields that
// follow from it are cleared for the second ApplyDefaults pass to derive: RunAs
// would otherwise keep the rootless 1000:0 in a rootful unit, and QuadletDir the
// account's own XDG directory. WantedBy and SystemctlUser are assigned
// unconditionally and need no clearing.
func loadRootful(t *testing.T) *config.Config {
	t.Helper()
	c := load(t, config.Podman)
	c.Podman.Rootful = true
	c.Podman.RunAs = ""
	c.Podman.QuadletDir = ""
	c.ApplyDefaults(config.Podman)
	return c
}

// healthCheckFixture enables the health check with no cmd, so the goldens show the
// built-in readiness probe, and with the timings ApplyDefaults fills. Shared by the
// quadlet and compose cases so the two goldens differ only in framing.
func healthCheckFixture() config.HealthCheck {
	return config.HealthCheck{
		Enabled:     true,
		Interval:    "5s",
		Timeout:     "5s",
		Retries:     3,
		StartPeriod: "60s",
	}
}

// modernTag is a broker release new enough for the built-in readiness probe, which
// config.Validate requires before the probe can be enabled. The health-check cases
// pin it rather than relying on the sample's tag: env/sample.yaml is a template
// whose tag is meant to be edited, and these two cases would render a config
// Validate rejects if it were ever set below 10.26. It is why those goldens carry a
// different image tag from every other one.
const modernTag = "10.26.0.5"

// goldenBridgePorts is what the two primary goldens publish: SEMP, SMF and the HA
// redundancy ports, since a bridge-networked HA member reaches its mates through
// nothing else. An entry with both sides is passed through, so the list mixes the forms
// such an entry takes -- a range, an address-bound entry, a protocol suffix -- to pin
// that each one reaches the artifact exactly as written (a bare entry gains its host
// side: TestBridgePublishesABarePortOnBothSides).
var goldenBridgePorts = []string{
	"8080:8080", "1943:1943", "55555:55555", "55443:55443",
	"8300-8302:8300-8302", "8741:8741", "127.0.0.1:2222:2222/tcp",
}

func envLines(pairs []EnvPair) []byte {
	var b strings.Builder
	for _, p := range pairs {
		b.WriteString(p.Assignment())
		b.WriteByte('\n')
	}
	return []byte(b.String())
}

// mustCR, mustCompose and mustQuadlet render one artifact and fail the test on the module's
// problems: every case that reads the text holds a Config the module accepts. The error
// path has its own tests (TestRenderersReturnTheModulesProblemsAsOneList).
func mustCR(t *testing.T, c *config.Config) []byte {
	t.Helper()
	b, err := BrokerCR(c)
	if err != nil {
		t.Fatalf("BrokerCR: %v", err)
	}
	return b
}

func mustCompose(t *testing.T, c *config.Config, id config.NodeIdentity) []byte {
	t.Helper()
	b, err := Compose(c, id)
	if err != nil {
		t.Fatalf("Compose: %v", err)
	}
	return b
}

func mustQuadlet(t *testing.T, c *config.Config, id config.NodeIdentity) []byte {
	t.Helper()
	b, err := Quadlet(c, id)
	if err != nil {
		t.Fatalf("Quadlet: %v", err)
	}
	return b
}

func TestGolden(t *testing.T) {
	cases := []struct {
		name string
		file string
		gen  func(t *testing.T) []byte
	}{
		{
			name: "k8s broker CR",
			file: "k8s_broker_cr.golden",
			gen:  func(t *testing.T) []byte { return mustCR(t, load(t, config.K8s)) },
		},
		{
			// The sample leaves kubernetes.service.ports commented, so the case above renders no
			// ports at all -- the operator's own default applies. An explicit list here
			// covers the other branch of BrokerCR's port handling, and with it the two
			// forms only a custom list uses: a container port differing from the service
			// port, and an explicit protocol.
			name: "k8s broker CR with custom ports",
			file: "k8s_broker_cr_ports.golden",
			gen: func(t *testing.T) []byte {
				c := load(t, config.K8s)
				c.K8s.Service.Ports = []envblock.ServicePort{
					{Name: "tcp-semp", Port: 8080},
					{Name: "tcp-smf", Port: 55556, TargetPort: 55555},
					{Name: "tls-smf", Port: 55443, Protocol: "TCP"},
				}
				return mustCR(t, c)
			},
		},
		{
			// Timezone and both security blocks are optional and omitted by
			// default, so the cases above prove they stay out of the CR. This one
			// proves they land correctly when set.
			name: "k8s broker CR with timezone and security context",
			file: "k8s_broker_cr_security.golden",
			gen: func(t *testing.T) []byte {
				c := load(t, config.K8s)
				c.Timezone = "Asia/Singapore"
				c.K8s.SecurityContext = config.PodSecurity{
					SecurityContext: envblock.SecurityContext{RunAsUser: "1000001", FSGroup: "1000002"},
				}
				c.K8s.ContainerSecurity = config.ContainerSecurity{
					ContainerSecurity: envblock.ContainerSecurity{RunAsUser: "1000001", RunAsGroup: "1000002"},
				}
				return mustCR(t, c)
			},
		},
		{
			// The CR knobs that used to be hardcoded or inexpressible. pullPolicy
			// replaces a literal; podAnnotations/podLabels are new optional blocks,
			// so the cases above prove they stay out when unset. The values here
			// carry a colon and a quote to exercise the escaping.
			name: "k8s broker CR with pull policy and pod metadata",
			file: "k8s_broker_cr_podmeta.golden",
			gen: func(t *testing.T) []byte {
				c := load(t, config.K8s)
				c.K8s.ImagePullPolicy = "Always"
				c.K8s.PodAnnotations = map[string]string{
					"prometheus.io/scrape": "true",
					"example.com/note":     `a: "quoted" value`,
				}
				c.K8s.PodLabels = map[string]string{"example.com/tier": "messaging"}
				return mustCR(t, c)
			},
		},
		{
			// The additive affinity blocks alongside the legacy anti-affinity term:
			// the fixed broker-spread term must still come first, unchanged, with the
			// configured terms after it.
			name: "k8s broker CR with node and pod affinity",
			file: "k8s_broker_cr_affinity.golden",
			gen: func(t *testing.T) []byte {
				c := load(t, config.K8s)
				c.K8s.Placement.NodeAffinity = config.NodeAffinity{
					Preferred: []config.WeightedNodeTerm{{
						Weight: 80,
						Match: []config.NodeMatchExpr{
							{Key: "topology.kubernetes.io/zone", Operator: "In", Values: []string{"az-1", "az-2"}},
						},
					}},
					Required: []config.NodeMatchExpr{
						{Key: "solace.com/broker", Operator: "Exists"},
						{Key: "kubernetes.io/arch", Operator: "NotIn", Values: []string{"arm64"}},
					},
				}
				c.K8s.Placement.PodAffinity = []config.PodAffinityTerm{{
					Weight:      20,
					TopologyKey: "topology.kubernetes.io/zone",
					MatchLabels: map[string]string{"app": "gateway"},
					Namespaces:  []string{"edge"},
				}}
				c.K8s.Placement.PodAntiAffinity = []config.PodAffinityTerm{{
					TopologyKey: "topology.kubernetes.io/zone",
					MatchLabels: map[string]string{"app.kubernetes.io/name": "pubsubpluseventbroker"},
				}}
				return mustCR(t, c)
			},
		},
		{
			// service.annotations (a map, emitted in key order) and placement.labels*
			// ("key: value" fragments) are user-supplied text that used to be pasted
			// into the manifest verbatim. The values here carry a colon, a slash and a
			// URL, which only stay intact because both halves are quoted. The map is
			// given out of order: the golden shows it sorted. This is also the only
			// case covering nodeSelector and tolerations at all.
			name: "k8s broker CR with annotations and node labels",
			file: "k8s_broker_cr_labels.golden",
			gen: func(t *testing.T) []byte {
				c := load(t, config.K8s)
				c.K8s.Service.Annotations = map[string]string{
					"service.beta.kubernetes.io/target":         "https://lb.example.com:8443",
					"external-dns.alpha.kubernetes.io/hostname": "broker.example.com",
				}
				c.K8s.Placement.LabelsPrimary = []string{"nodetype: solace"}
				c.K8s.Placement.LabelsBackup = []string{"nodetype: solace"}
				c.K8s.Placement.LabelsMonitor = []string{"nodetype: solace"}
				c.K8s.Placement.TolerationsPrimary = []string{"dedicated=solace:NoSchedule"}
				c.K8s.Placement.TolerationsMonitor = []string{"dedicated:NoExecute"}
				return mustCR(t, c)
			},
		},
		{
			// The sample leaves network commented, so every other container case
			// renders the default: bridge with nothing published. The two primaries
			// list ports, so bridge publishing is pinned on both engines as well.
			name: "podman quadlet primary",
			file: "podman_quadlet_primary.golden",
			gen: func(t *testing.T) []byte {
				c := load(t, config.Podman)
				c.Podman.Network.Ports = goldenBridgePorts
				return mustQuadlet(t, c, c.ResolveNode(config.Primary))
			},
		},
		{
			// The rootful framing of the same unit: the run user and install target
			// that follow from podman.rootful: true. The sample leaves it unset, so
			// every other podman golden is rootless, the default.
			name: "podman quadlet rootful",
			file: "podman_quadlet_rootful.golden",
			gen: func(t *testing.T) []byte {
				c := loadRootful(t)
				return mustQuadlet(t, c, c.ResolveNode(config.Primary))
			},
		},
		{
			// The monitor's own footprint. No monitor-role container golden existed
			// before this, so the whole artifact is pinned rather than only the two
			// lines that differ. It also carries podman's host-networking opt-in.
			name: "podman quadlet monitor",
			file: "podman_quadlet_monitor.golden",
			gen: func(t *testing.T) []byte {
				c := load(t, config.Podman)
				c.Podman.Network.Mode = "host"
				return mustQuadlet(t, c, c.ResolveNode(config.Monitor))
			},
		},
		{
			name: "docker compose primary",
			file: "docker_compose_primary.golden",
			gen: func(t *testing.T) []byte {
				c := load(t, config.Docker)
				c.Docker.Network.Ports = goldenBridgePorts
				return mustCompose(t, c, c.ResolveNode(config.Primary))
			},
		},
		{
			// The health check is opt-in, so every other container case proves the
			// artifacts stay unchanged without it; this one proves both framings.
			name: "podman quadlet with health check",
			file: "podman_quadlet_healthcheck.golden",
			gen: func(t *testing.T) []byte {
				c := load(t, config.Podman)
				c.Image.Tag = modernTag
				c.Podman.HealthCheck = healthCheckFixture()
				return mustQuadlet(t, c, c.ResolveNode(config.Primary))
			},
		},
		{
			name: "docker compose with health check",
			file: "docker_compose_healthcheck.golden",
			gen: func(t *testing.T) []byte {
				c := load(t, config.Docker)
				c.Image.Tag = modernTag
				c.Docker.HealthCheck = healthCheckFixture()
				return mustCompose(t, c, c.ResolveNode(config.Primary))
			},
		},
		{
			// Standalone drops the whole redundancy block from the compose file,
			// including its secret reference -- one secret instead of two. It also
			// carries docker's host-networking opt-in.
			name: "docker compose standalone",
			file: "docker_compose_standalone.golden",
			gen: func(t *testing.T) []byte {
				c := load(t, config.Docker)
				c.Redundancy.Enabled = "false"
				c.Docker.Network.Mode = "host"
				return mustCompose(t, c, c.ResolveNode(config.Primary))
			},
		},
		{
			// The sample sets no tz, so this covers the omitted-TZ branch; the
			// standalone case below sets one and covers the other.
			name: "container env-pairs primary HA",
			file: "container_envpairs_primary.golden",
			gen: func(t *testing.T) []byte {
				c := load(t, config.Podman)
				return envLines(EnvPairs(c, c.ResolveNode(config.Primary)))
			},
		},
		{
			name: "container env-pairs standalone",
			file: "container_envpairs_standalone.golden",
			gen: func(t *testing.T) []byte {
				c := load(t, config.Podman)
				// Exercise the standalone and TZ-present branches without a second fixture.
				c.Redundancy.Enabled = "false"
				c.Timezone = "Asia/Singapore"
				return envLines(EnvPairs(c, c.ResolveNode(config.Primary)))
			},
		},
		// The two secret-script goldens are gone with SecretScript. No container
		// artifact carries a secret VALUE now: `broker generate` renders the compose
		// file or the quadlet and stops there, and `broker deploy` is the only thing
		// that materialises the values -- podman into its secret store, docker into
		// the compose child's environment. There is no longer a rendering to pin.
	}

	// The directory config.Load rebased this fixture's relative paths onto, resolved
	// once rather than per case.
	fixtureBase := load(t, config.Docker).BaseDir()

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := tc.gen(t)
			// Before it can be written OR compared: no artifact may carry the
			// directory this checkout happens to live in. config.Load rebases every
			// relative host path onto the env file's own directory, so any fixture
			// field that reaches an artifact and is not pinned to a fixed absolute
			// value (goldenCertPath and its sibling) leaks a machine-specific path
			// into a byte-compared file. Checked here rather than in one case,
			// because the next such field will arrive in a different one.
			assertNoCheckoutPath(t, fixtureBase, got)
			golden := filepath.Join("testdata", tc.file)
			if *update {
				if err := os.WriteFile(golden, got, 0o644); err != nil {
					t.Fatalf("write golden %s: %v", golden, err)
				}
				return
			}
			want, err := os.ReadFile(golden)
			if err != nil {
				t.Fatalf("read golden %s (regenerate: go test ./internal/render -update): %v", golden, err)
			}
			if !bytes.Equal(got, want) {
				t.Errorf("%s mismatch\n--- got ---\n%s\n--- want ---\n%s", tc.file, got, want)
			}
		})
	}
}

// TestArtifactsCarryNoSecrets is the regression guard behind the secret
// externalization: every deployment artifact must reference the admin password
// and the redundancy pre-shared key by name and never carry their values, so
// `--gen-only` output is safe to share. Distinctive values make a leak
// unmistakable -- the goldens alone would not catch one reintroduced together
// with a regenerated golden.
func TestArtifactsCarryNoSecrets(t *testing.T) {
	const (
		pass     = "UNIQUE-ADMIN-PASSWORD-VALUE"
		psk      = "UNIQUE-PRESHARED-KEY-VALUE"
		userPass = "UNIQUE-EXTRA-USER-PASSWORD"
	)
	secrets := []string{pass, psk, userPass}

	for _, p := range []config.Platform{config.K8s, config.Docker, config.Podman} {
		c := load(t, p)
		c.SEMP.AdminPass = pass
		c.Redundancy.PSK = psk
		c.SEMP.AdditionalUsers = []config.AdditionalUser{
			{Username: "appuser", AccessLevel: "read-only", Password: userPass},
		}
		id := c.ResolveNode(config.Primary)

		artifacts := map[string][]byte{}
		switch p {
		case config.K8s:
			artifacts["broker CR"] = mustCR(t, c)
		case config.Podman:
			artifacts["quadlet"] = mustQuadlet(t, c, id)
		default:
			artifacts["compose"] = mustCompose(t, c, id)
		}
		for name, body := range artifacts {
			for _, secret := range secrets {
				if bytes.Contains(body, []byte(secret)) {
					t.Errorf("%s %s artifact carries the secret %q; it must reference it by name instead", p, name, secret)
				}
			}
		}
	}
}

// TestContainerSecretsRedundancy pins which secrets exist per mode: standalone has
// no mate link, so the PSK secret must not be referenced at all there.
func TestContainerSecretsRedundancy(t *testing.T) {
	c := load(t, config.Podman)

	// The fixture configures TLS, so the server certificate rides last on every
	// count below (TestServerCertIsASecretOnBothEngines pins it).
	ha := ContainerSecrets(c, config.Podman)
	if len(ha) != 3 {
		t.Fatalf("HA secrets = %d, want 3 (admin password + PSK + server certificate)", len(ha))
	}
	if ha[0].EnvKey != "username_admin_password" || ha[1].EnvKey != "redundancy_authentication_presharedkey_key" {
		t.Errorf("HA secret env keys = %q, %q", ha[0].EnvKey, ha[1].EnvKey)
	}
	if got := ha[0].FilePathKey(); got != "username_admin_passwordfilepath" {
		t.Errorf("FilePathKey = %q", got)
	}
	// The mount is named after the setting, not the host-side secret, so the layout
	// inside the container matches the k8s Secret's data keys.
	if got := ha[0].MountPath(); got != "/mnt/secrets/username_admin_password" {
		t.Errorf("MountPath = %q", got)
	}

	c.Redundancy.Enabled = "false"
	if standalone := ContainerSecrets(c, config.Podman); len(standalone) != 2 {
		t.Errorf("standalone secrets = %d, want 2 (admin password + server certificate, no PSK)", len(standalone))
	}

	// An encrypted server-certificate key adds one more secret, and only then: an
	// empty passphrase must not produce one the broker would use to unlock a plain
	// key. The broker reads it from the mounted file via the *filepath variant.
	c.TLS.CertPassphrase = "cert-pass"
	withPass := ContainerSecrets(c, config.Podman)
	if len(withPass) != 3 {
		t.Fatalf("standalone + passphrase = %d secrets, want 3", len(withPass))
	}
	pass := withPass[1]
	if pass.EnvKey != "tls_servercertificate_passphrase" {
		t.Errorf("passphrase env key = %q", pass.EnvKey)
	}
	if got := pass.FilePathKey(); got != "tls_servercertificate_passphrasefilepath" {
		t.Errorf("passphrase file-path key = %q", got)
	}
}

// TestContainerSecretsNameAnUnresolvedPassphrase: a tls.certPassphraseEnv states the
// passphrase as semp.adminPassEnv states the admin password, so a light load whose shell
// does not hold the variable (the value is empty) still lists the secret by name, and
// remove deletes the one deploy created. With neither key there is no such secret.
func TestContainerSecretsNameAnUnresolvedPassphrase(t *testing.T) {
	c := load(t, config.Podman)
	c.TLS.CertPassphrase, c.TLS.CertPassphraseEnv = "", "SOLACE_UTIL_TEST_UNSET_PASSPHRASE"
	found := false
	for _, s := range ContainerSecrets(c, config.Podman) {
		if s.Name == c.Podman.Name+certPassSuffix {
			found = true
			if s.EnvKey != "tls_servercertificate_passphrase" || s.Value != "" {
				t.Errorf("passphrase secret = %q with a value of %d bytes, want the passphrase key and no value",
					s.EnvKey, len(s.Value))
			}
		}
	}
	if !found {
		t.Errorf("tls.certPassphraseEnv alone must still list %s%s", c.Podman.Name, certPassSuffix)
	}
	c.TLS.CertPassphraseEnv = ""
	for _, s := range ContainerSecrets(c, config.Podman) {
		if s.EnvKey == "tls_servercertificate_passphrase" {
			t.Errorf("no passphrase key: want no passphrase secret, got %s", s.Name)
		}
	}
}

// TestContainerSecretNamesAreHostScoped pins the de-confliction: the engine-side
// name carries the container name, so two brokers on one host never share a podman
// store entry or a compose variable -- while the in-container filename stays the
// same everywhere. The default name keeps the historical names byte-for-byte.
func TestContainerSecretNamesAreHostScoped(t *testing.T) {
	c := load(t, config.Docker)
	if got := ContainerSecrets(c, config.Docker)[0].Name; got != "solace-admin-password" {
		t.Errorf("with the default container name the secret must stay %q, got %q", "solace-admin-password", got)
	}

	c.Docker.Name = "edge-2.broker"
	s := ContainerSecrets(c, config.Docker)[0]
	if s.Name != "edge-2.broker-admin-password" {
		t.Errorf("secret name = %q, want it prefixed with the container name", s.Name)
	}
	// The in-container path must not carry the host-side prefix, and target must be
	// the absolute path rather than a bare filename -- a bare one is resolved under
	// the engine's own /run/secrets, where the broker never looks.
	if s.Target() != "/mnt/secrets/username_admin_password" ||
		s.MountPath() != "/mnt/secrets/username_admin_password" {
		t.Errorf("the in-container name must not carry the host prefix, and target must be absolute: "+
			"target=%q path=%q", s.Target(), s.MountPath())
	}
	// '.' and '-' cannot appear in a variable name; a leading digit cannot start one.
	if got := s.EnvVar(); got != "EDGE_2_BROKER_ADMIN_PASSWORD" {
		t.Errorf("EnvVar = %q", got)
	}
	c.Docker.Name = "9lives"
	if got := ContainerSecrets(c, config.Docker)[0].EnvVar(); got != "_9LIVES_ADMIN_PASSWORD" {
		t.Errorf("a name starting with a digit must be prefixed to stay exportable, got %q", got)
	}

	// Podman's certificate secret, which holds the private key, follows the same
	// scheme: stable across renders of one file, and distinct for two deployments on
	// one host.
	cert := func(name string) string {
		pc := load(t, config.Podman)
		pc.Podman.Name = name
		for _, s := range ContainerSecrets(pc, config.Podman) {
			if len(s.SourceFiles) > 0 {
				return s.Name
			}
		}
		t.Fatalf("container.name %q: podman has no certificate secret", name)
		return ""
	}
	if a, b := cert("broker-a"), cert("broker-a"); a != b || a != "broker-a-tls-servercertificate" {
		t.Errorf("one env file must give one certificate secret name on every render: %q, %q", a, b)
	}
	if cert("broker-a") == cert("broker-b") {
		t.Error("two container names on one host must not share a certificate secret")
	}
}

// TestAdditionalUsersReachBothHalves pins the extra-user wiring: the password is a
// secret named per host and mounted under the setting it feeds, while the access
// level is not a secret and rides the artifact as an ordinary pair.
func TestAdditionalUsersReachBothHalves(t *testing.T) {
	c := load(t, config.Docker)
	c.Redundancy.Enabled = "false"
	c.SEMP.AdditionalUsers = []config.AdditionalUser{
		{Username: "appuser", AccessLevel: "read-write", Password: "app-secret"},
	}

	// Three on docker, not two: the sample sets tls.cert/certKey, so the
	// server-certificate bundle is appended LAST. That ordering is what keeps
	// secrets[1] the additional user rather than shifting every index.
	secrets := ContainerSecrets(c, config.Docker)
	if len(secrets) != 3 {
		t.Fatalf("secrets = %d, want 3 (admin + appuser + server certificate)", len(secrets))
	}
	u := secrets[1]
	if u.Name != "solace-user-appuser-password" || u.EnvKey != "username_appuser_password" {
		t.Errorf("additional-user secret = %+v", u)
	}
	if u.ConfigKey != "semp.additionalUsers.appuser.password" {
		t.Errorf("ConfigKey = %q; it must name the env-file key for an actionable error", u.ConfigKey)
	}

	pairs := envLines(EnvPairs(c, c.ResolveNode(config.Primary)))
	for _, want := range []string{
		"username_appuser_globalaccesslevel=read-write",
		"username_appuser_passwordfilepath=/mnt/secrets/username_appuser_password",
	} {
		if !strings.Contains(string(pairs), want) {
			t.Errorf("env pairs should contain %q:\n%s", want, pairs)
		}
	}
	if strings.Contains(string(pairs), "app-secret") {
		t.Errorf("env pairs must not carry the password:\n%s", pairs)
	}
}

// TestQuadletHealthCmdEscapesPercent covers the specifier trap: systemd expands
// %-specifiers in every assignment in a unit file, not only the quoted
// Environment= ones, so a percent-encoded character in a probe URL has to be
// doubled or systemd fails to resolve it and drops the line -- silently disabling
// the health check. '%' is not a shell character, so a token holding it passes the
// module's quadlet rule (Q6, TestQuadletHealthCmdRefusesAShellToken).
func TestQuadletHealthCmdEscapesPercent(t *testing.T) {
	c := load(t, config.Podman)
	hc := healthCheckFixture()
	// An explicit probe, which is also what an older broker would have to use.
	hc.Cmd = []string{"curl", "-fs", "http://localhost:5550/a%20b"}
	c.Image.Tag = modernTag
	c.Podman.HealthCheck = hc
	got := string(mustQuadlet(t, c, c.ResolveNode(config.Primary)))

	if !strings.Contains(got, "HealthCmd=curl -fs http://localhost:5550/a%%20b\n") {
		t.Errorf("HealthCmd must double %%:\n%s", got)
	}
	// Compose has no specifier expansion, so the same probe must stay literal there:
	// doubling the percent would change the URL the broker is actually polled with.
	d := load(t, config.Docker)
	d.Image.Tag = modernTag
	d.Docker.HealthCheck = hc
	compose := string(mustCompose(t, d, d.ResolveNode(config.Primary)))
	if !strings.Contains(compose, `a%20b`) {
		t.Errorf("compose must keep the percent single:\n%s", compose)
	}
	if strings.Contains(compose, `%%`) {
		t.Errorf("compose must not apply systemd's percent doubling:\n%s", compose)
	}
}

// TestQuadletHealthCmdRefusesAShellToken: a quadlet probe is one unit line that podman may
// run through a shell, so the module refuses a token holding whitespace or a shell
// character, and the load check (PodmanEnv) names the key before anything renders. Docker
// takes the same probe as a list and is not held to it.
func TestQuadletHealthCmdRefusesAShellToken(t *testing.T) {
	for _, tok := range []string{"http://localhost:5550/h?q=1&s=2", "a b"} {
		c := load(t, config.Podman)
		c.Image.Tag = modernTag
		hc := healthCheckFixture()
		hc.Cmd = []string{"curl", "-fs", tok}
		c.Podman.HealthCheck = hc
		err := c.Validate(config.Podman)
		if err == nil || !strings.Contains(err.Error(), "podman.healthCheck") {
			t.Errorf("a probe token %q must be refused at load, naming podman.healthCheck: %v", tok, err)
		}
		if _, err := Quadlet(c, c.ResolveNode(config.Primary)); err == nil {
			t.Errorf("a probe token %q must stop the quadlet render too", tok)
		}
	}
}

// TestCustomVolumeMountRendersTheCRArray pins the translation at the boundary: the env
// file keys on this tool's lowercase role word, the CRD constrains
// customVolumeMount[].name to a capitalised enum, and the order is fixed rather than map
// order -- a Go map iterates randomly, and this renders into a CR that is diffed and
// re-applied, so an unstable order would look like a change on every deploy.
func TestCustomVolumeMountRendersTheCRArray(t *testing.T) {
	c := load(t, config.K8s)
	c.K8s.Storage.Class = ""
	c.K8s.Storage.CustomVolumeMount = map[string]string{
		"monitor": "pvc-m", "primary": "pvc-p", "backup": "pvc-b",
	}
	got := string(mustCR(t, c))

	want := "    customVolumeMount:\n" +
		"    - name: \"Primary\"\n      persistentVolumeClaim:\n        claimName: \"pvc-p\"\n" +
		"    - name: \"Backup\"\n      persistentVolumeClaim:\n        claimName: \"pvc-b\"\n" +
		"    - name: \"Monitor\"\n      persistentVolumeClaim:\n        claimName: \"pvc-m\"\n"
	if !strings.Contains(got, want) {
		t.Errorf("CR storage block missing the custom mounts in redundancy order:\n%s", got)
	}
	if strings.Contains(got, "useStorageClass") {
		t.Error("a custom-mounted deployment must not also name a StorageClass")
	}
}

// TestUnsetPortsLeaveTheServicePortsToTheOperator: with kubernetes.service.ports unset the CR
// carries no ports key at all -- not an empty one, which is a null -- so the CRD's own
// default list applies, while the service block itself stays (the default only fires
// inside it). A list that is set is rendered whole, and replaces that default.
func TestUnsetPortsLeaveTheServicePortsToTheOperator(t *testing.T) {
	c := load(t, config.K8s) // the sample leaves kubernetes.service.ports commented out
	got := string(mustCR(t, c))
	if strings.Contains(got, "ports:") {
		t.Errorf("an unset kubernetes.service.ports must leave the key out of the CR:\n%s", got)
	}
	if !strings.Contains(got, "  service:\n    type: \"LoadBalancer\"\n") {
		t.Errorf("the service block must stay, since the operator's port default lives inside it:\n%s", got)
	}

	c.K8s.Service.Ports = []envblock.ServicePort{{Name: "tcp-semp", Port: 8080}}
	want := "    ports:\n    - containerPort: 8080\n      name: \"tcp-semp\"\n      protocol: \"TCP\"\n      servicePort: 8080\n"
	if got := string(mustCR(t, c)); !strings.Contains(got, want) {
		t.Errorf("a set kubernetes.service.ports must render as written:\n%s", got)
	}
}

// TestNoCustomVolumeMountEmitsNothing: the block is absent, not empty. An empty array is a
// different statement from an unset field, and the operator reads them differently.
func TestNoCustomVolumeMountEmitsNothing(t *testing.T) {
	c := load(t, config.K8s)
	if got := string(mustCR(t, c)); strings.Contains(got, "customVolumeMount") {
		t.Errorf("no custom mounts configured, so the key must not appear:\n%s", got)
	}
}

// TestPreSharedAuthKeySecretFollowsTheKey pins the k8s half of the PSK asymmetry. The
// field names a Secret, not a value, so emitting it unconditionally would point the
// operator at a Secret carrying no `preshared_auth_key` entry -- breaking a deployment
// the operator would otherwise have keyed itself. Absent means "generate your own".
func TestPreSharedAuthKeySecretFollowsTheKey(t *testing.T) {
	// The sample's semp.adminPass derives the admin Secret's name from kubernetes.name.
	const field = "preSharedAuthKeySecret: \"dev-broker-admin\""

	c := load(t, config.K8s) // the sample carries a literal psk
	if got := string(mustCR(t, c)); !strings.Contains(got, field) {
		t.Errorf("a configured psk must point the CR at the admin Secret:\n%s", got)
	}

	// The reference form is equally "a key was configured": Load resolves pskEnv into
	// PSK, but a config built by hand may carry only the variable name.
	c.Redundancy.PSK = ""
	c.Redundancy.PSKEnv = "SOLACE_REDUNDANCY_PSK"
	if got := string(mustCR(t, c)); !strings.Contains(got, field) {
		t.Errorf("pskEnv names a key too, so the field must still be emitted:\n%s", got)
	}

	c.Redundancy.PSKEnv = ""
	if got := string(mustCR(t, c)); strings.Contains(got, "preSharedAuthKeySecret") {
		t.Errorf("with no key configured the field must be absent, not empty:\n%s", got)
	}
}

// TestExtraEnvVarsSecretFollowsTheUsers pins the CR half of admin.additionalUsers on
// Kubernetes. The field names a Secret, so emitting it with no users would point the
// operator at an object that does not exist and fail the pod on a mount the deployment
// never needed -- the same rule preSharedAuthKeySecret follows.
func TestExtraEnvVarsSecretFollowsTheUsers(t *testing.T) {
	c := load(t, config.K8s)
	if got := string(mustCR(t, c)); strings.Contains(got, "extraEnvVarsSecret") {
		t.Errorf("no additional users configured, so the field must be absent:\n%s", got)
	}

	c.SEMP.AdditionalUsers = []config.AdditionalUser{
		{Username: "appuser", AccessLevel: "read-only", Password: "app-pass"},
	}
	got := string(mustCR(t, c))
	if !strings.Contains(got, "extraEnvVarsSecret: \"dev-broker-additional-users\"") {
		t.Errorf("the CR must name the additional-users Secret:\n%s", got)
	}
	// The CR is not where a secret value belongs, whatever else changes.
	if strings.Contains(got, "app-pass") {
		t.Errorf("the CR carries a password:\n%s", got)
	}
}

// TestImagePullSecretBlockFollowsTheStates pins the CR's own half of the three states
// config.Config.ImagePullSecretName documents (config.go). The renderer asks only "is
// there a name to reference" -- it never re-derives ManagesImagePullSecret itself -- and
// the middle state below is the one a future reader would otherwise "fix" into requiring
// credentials: a configured name with none behind it is a Secret the operator created by
// hand or with external-secrets, and the CR must still reference it by name even though
// this tool builds, applies and deletes nothing for it.
func TestImagePullSecretBlockFollowsTheStates(t *testing.T) {
	// State 1: credentials present (the sample's image.user/pass) -- the CR must carry the
	// DERIVED name, kubernetes.name + "-image-pull", which is the exact name
	// GenSecrets/DockerRegistrySecret build the Secret under. A name is derived whenever
	// there is material; kubernetes.secrets.imagePull.existing is the no-material form.
	c := load(t, config.K8s) // the sample sets image.user/pass and no existing pull Secret
	got := string(mustCR(t, c))
	want := "    pullSecrets:\n    - name: \"dev-broker-image-pull\"\n"
	if !strings.Contains(got, want) {
		t.Errorf("CR must carry the derived pull-secret name when credentials are present and no name is "+
			"configured:\n%s", got)
	}

	// State 2: an existing name and NO credentials -- this tool never built the Secret
	// behind it, yet the CR must still reference it by name. Refusing would break a
	// pre-created pull secret, a legitimate and common setup this tool does not own.
	c.K8s.Secrets.ImagePull.Existing = "operator-provided-secret"
	c.Image.User = ""
	c.Image.Pass = ""
	got = string(mustCR(t, c))
	want = "    pullSecrets:\n    - name: \"operator-provided-secret\"\n"
	if !strings.Contains(got, want) {
		t.Errorf("CR must reference a pre-existing named pull secret even with no credentials configured:\n%s", got)
	}

	// State 3: neither an existing name nor credentials -- no block at all, the same
	// "absent, not empty" rule preSharedAuthKeySecret and extraEnvVarsSecret follow.
	c.K8s.Secrets.ImagePull.Existing = ""
	got = string(mustCR(t, c))
	if strings.Contains(got, "pullSecrets") {
		t.Errorf("no name and no credentials configured, so the field must be absent:\n%s", got)
	}
}

// TestTLSBlockFollowsTheStates pins the CR's half of config.Config.TLSServerSecretName,
// the same three states TestImagePullSecretBlockFollowsTheStates pins for the pull
// secret. The renderer asks only "is there a name to reference", so the derived state is
// the one that matters most here: before the resolver, a supplied cert/key pair with no
// name configured was refused at load, and a renderer still reading the raw field would
// quietly drop the tls block the Secret was built for.
func TestTLSBlockFollowsTheStates(t *testing.T) {
	c := load(t, config.K8s) // load pins tls.cert/certKey

	// Files supplied: the CR references the DERIVED name, the exact name
	// internal/k8s.TLSSecret builds the Secret under.
	got := string(mustCR(t, c))
	if !strings.Contains(got, "  tls:\n    serverTlsConfigSecret: \"dev-broker-tls\"\n    enabled: true\n") {
		t.Errorf("CR must carry the derived TLS Secret name when files are supplied:\n%s", got)
	}

	// An existing name and no files: a Secret made by hand or by cert-manager, referenced as-is.
	c.K8s.Secrets.TLS.Existing = "byo-tls-secret"
	c.TLS.Cert, c.TLS.CertKey = "", ""
	got = string(mustCR(t, c))
	if !strings.Contains(got, "    serverTlsConfigSecret: \"byo-tls-secret\"\n") {
		t.Errorf("CR must reference a pre-existing named TLS Secret with no files configured:\n%s", got)
	}

	// Neither files nor a name: no tls block at all, rather than one the CRD would
	// complete with its own
	// example-tls-secret default and a pod that cannot mount it.
	c.K8s.Secrets.TLS.Existing = ""
	got = string(mustCR(t, c))
	if strings.Contains(got, "serverTlsConfigSecret") || strings.Contains(got, "\n  tls:\n") {
		t.Errorf("no name and no files, so the tls block must be absent:\n%s", got)
	}
}

// TestMonitoringCredentialsSecretFollowsThePassword: the admin Secret carries
// username_monitor_password only when semp.monitorPass is set (internal/k8s.AdminSecret),
// and the operator checks that a named Secret exists but never which keys it holds. So
// the CR may name it for the monitor user only when that key is there; absent, the
// operator generates the monitor credential itself. The admin reference is unaffected.
func TestMonitoringCredentialsSecretFollowsThePassword(t *testing.T) {
	c := load(t, config.K8s) // the sample sets semp.monitorPass
	got := string(mustCR(t, c))
	if !strings.Contains(got, "  monitoringCredentialsSecret: \"dev-broker-admin\"\n") {
		t.Errorf("with a monitor password the CR must point the monitor user at the admin Secret:\n%s", got)
	}

	c.SEMP.MonitorPass = ""
	got = string(mustCR(t, c))
	if strings.Contains(got, "monitoringCredentialsSecret") {
		t.Errorf("with no monitor password the field must be absent, not pointed at a Secret without the key:\n%s", got)
	}
	if !strings.Contains(got, "  adminCredentialsSecret: \"dev-broker-admin\"\n") {
		t.Errorf("dropping the monitor field must leave the admin reference in place:\n%s", got)
	}
}

// TestAdminCredentialsSecretFollowsTheStates pins the CR's half of
// config.Config.AdminSecretName. The monitor and pre-shared-key fields ride on the admin
// Secret only when this tool BUILDS it, since only then does it carry those entries: a
// Secret it merely references may lack them, and the operator never checks. The
// neither state writes no admin field at all, which is what makes the operator
// generate its own.
func TestAdminCredentialsSecretFollowsTheStates(t *testing.T) {
	c := load(t, config.K8s) // the sample sets adminPass, monitorPass and a psk

	// Password: the DERIVED name, on all three fields.
	got := string(mustCR(t, c))
	for _, want := range []string{
		"  adminCredentialsSecret: \"dev-broker-admin\"\n",
		"  monitoringCredentialsSecret: \"dev-broker-admin\"\n",
		"  preSharedAuthKeySecret: \"dev-broker-admin\"\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("CR missing %q under the derived admin Secret name:\n%s", want, got)
		}
	}

	// An existing name and no password: referenced only. Config refuses a monitor password or key
	// here; a Config built in code that still carries them must not point the CR at a
	// Secret this tool never wrote them into.
	c.K8s.Secrets.Credentials.Existing = "byo-admin"
	c.SEMP.AdminPass = ""
	got = string(mustCR(t, c))
	if !strings.Contains(got, "  adminCredentialsSecret: \"byo-admin\"\n") {
		t.Errorf("CR must reference the named admin Secret with no password configured:\n%s", got)
	}
	for _, field := range []string{"monitoringCredentialsSecret", "preSharedAuthKeySecret"} {
		if strings.Contains(got, field) {
			t.Errorf("%s must be absent when this tool does not build the admin Secret:\n%s", field, got)
		}
	}

	// Neither: no admin field, so the operator generates <name>-pubsubplus-admin-creds.
	c.K8s.Secrets.Credentials.Existing = ""
	got = string(mustCR(t, c))
	for _, field := range []string{"adminCredentialsSecret", "monitoringCredentialsSecret", "preSharedAuthKeySecret"} {
		if strings.Contains(got, field) {
			t.Errorf("with neither a password nor a name, %s must be absent:\n%s", field, got)
		}
	}
}

// TestSecretPreflight pins the precondition `broker deploy` and `broker generate`
// share: creating a secret with an empty value leaves the broker with a blank
// password or mate-link key that only fails later, so it is refused up front.
func TestSecretPreflight(t *testing.T) {
	c := load(t, config.Podman) // HA sample: admin password and PSK both set
	if err := SecretPreflight(c, config.Podman); err != nil {
		t.Fatalf("a fully configured deployment must pass preflight: %v", err)
	}

	c.Redundancy.PSK = ""
	err := SecretPreflight(c, config.Podman)
	if err == nil {
		t.Fatal("an empty PSK must be refused before a secret is created from it")
	}
	if !strings.Contains(err.Error(), "redundancy.psk") || !strings.Contains(err.Error(), "env file") {
		t.Errorf("the error should name the field and the fix, got: %v", err)
	}

	// Standalone has no mate link, so an empty PSK is not a secret at all there.
	c.Redundancy.Enabled = "false"
	if err := SecretPreflight(c, config.Podman); err != nil {
		t.Errorf("standalone does not need a PSK: %v", err)
	}

	c.SEMP.AdminPass = ""
	if err := SecretPreflight(c, config.Podman); err == nil || !strings.Contains(err.Error(), "semp.adminPass") {
		t.Errorf("an empty admin password must be refused, got: %v", err)
	}
}

// TestServicePortsRenderAsTheCRWritesThem covers the ServicePort -> CR entry rules
// independently of the golden: containerPort is the targetPort when set and the port
// otherwise, servicePort is always the port, and an empty protocol is TCP.
func TestServicePortsRenderAsTheCRWritesThem(t *testing.T) {
	cases := []struct {
		in   envblock.ServicePort
		want string
	}{
		{
			envblock.ServicePort{Name: "tcp-semp", Port: 8080},
			"    - containerPort: 8080\n      name: \"tcp-semp\"\n      protocol: \"TCP\"\n      servicePort: 8080\n",
		},
		{
			envblock.ServicePort{Name: "tcp-smf", Port: 55556, TargetPort: 55555},
			"    - containerPort: 55555\n      name: \"tcp-smf\"\n      protocol: \"TCP\"\n      servicePort: 55556\n",
		},
		{
			envblock.ServicePort{Name: "tls-smf", Port: 55443, Protocol: "TCP"},
			"    - containerPort: 55443\n      name: \"tls-smf\"\n      protocol: \"TCP\"\n      servicePort: 55443\n",
		},
		{
			envblock.ServicePort{Name: "udp-x", Port: 5678, TargetPort: 1234, Protocol: "UDP"},
			"    - containerPort: 1234\n      name: \"udp-x\"\n      protocol: \"UDP\"\n      servicePort: 5678\n",
		},
	}
	for _, tc := range cases {
		c := load(t, config.K8s)
		c.K8s.Service.Ports = []envblock.ServicePort{tc.in}
		want := "    ports:\n" + tc.want
		if got := string(mustCR(t, c)); !strings.Contains(got, want) {
			t.Errorf("port %+v: CR should carry\n%s\nin:\n%s", tc.in, want, got)
		}
	}
}

// TestServiceTypeDefaultsToLoadBalancer: service.type is written as the closed enum it
// is -- ClusterIP and NodePort reach the CR as stated -- and a Config built in code
// without ApplyDefaults (an empty type) gets the LoadBalancer this renderer always wrote.
func TestServiceTypeDefaultsToLoadBalancer(t *testing.T) {
	for _, tc := range []struct{ set, want string }{
		{"", "LoadBalancer"},
		{"LoadBalancer", "LoadBalancer"},
		{"NodePort", "NodePort"},
		{"ClusterIP", "ClusterIP"},
	} {
		c := load(t, config.K8s)
		c.K8s.Service.Type = tc.set
		if got := string(mustCR(t, c)); !strings.Contains(got, "  service:\n    type: \""+tc.want+"\"\n") {
			t.Errorf("service.type %q: the CR should carry `type: %s`:\n%s", tc.set, tc.want, got)
		}
	}
}

// TestServiceAnnotationsAreSortedAndQuotedAfterTheMetalLBKeys: the MetalLB keys of
// service.loadBalancer come first, then service.annotations in key order with both halves
// quoted. With neither, there is no annotations key at all; with only annotations, it
// holds just them.
func TestServiceAnnotationsAreSortedAndQuotedAfterTheMetalLBKeys(t *testing.T) {
	c := load(t, config.K8s)
	c.K8s.Service.LoadBalancer = config.LoadBalancer{IP: "10.0.0.50", IPPool: "pool-a"}
	c.K8s.Service.Annotations = map[string]string{
		"b.example.com/two": `v: "2"`,
		"a.example.com/one": "1",
	}
	got := string(mustCR(t, c))
	want := "    annotations:\n" +
		"      \"metallb.universe.tf/loadBalancerIPs\": \"10.0.0.50\"\n" +
		"      \"metallb.io/loadBalancerIPs\": \"10.0.0.50\"\n" +
		"      \"metallb.universe.tf/address-pool\": \"pool-a\"\n" +
		"      \"metallb.io/address-pool\": \"pool-a\"\n" +
		"      \"a.example.com/one\": \"1\"\n" +
		"      \"b.example.com/two\": \"v: \\\"2\\\"\"\n"
	if !strings.Contains(got, want) {
		t.Errorf("service annotations should be the MetalLB keys, then the map sorted and quoted:\n%s", got)
	}

	c.K8s.Service.LoadBalancer = config.LoadBalancer{}
	got = string(mustCR(t, c))
	if !strings.Contains(got, "    annotations:\n      \"a.example.com/one\": \"1\"\n") ||
		strings.Contains(got, "metallb") {
		t.Errorf("annotations alone should carry no MetalLB key:\n%s", got)
	}

	c.K8s.Service.Annotations = nil
	if got := string(mustCR(t, c)); strings.Contains(got, "    annotations:") {
		t.Errorf("no loadBalancer keys and no annotations, so no annotations key:\n%s", got)
	}
}

// TestParseToleration covers Equal (key=value) vs Exists (bare key) forms.
func TestParseToleration(t *testing.T) {
	key, val, eff, equal := parseToleration("dedicated=solace:NoSchedule")
	if key != "dedicated" || val != "solace" || eff != "NoSchedule" || !equal {
		t.Errorf("Equal form: got (%q,%q,%q,%v)", key, val, eff, equal)
	}
	key, val, eff, equal = parseToleration("dedicated:NoExecute")
	if key != "dedicated" || val != "" || eff != "NoExecute" || equal {
		t.Errorf("Exists form: got (%q,%q,%q,%v)", key, val, eff, equal)
	}
}

// TestScalingTierReachesEveryArtifact pins the point of the change: one tier
// value in the env file decides the CPU cap in all three artifacts, and the
// goldens only ever show the default tier. 100000 is not the default on any
// platform, so this also proves the value is read rather than hardcoded.
func TestScalingTierReachesEveryArtifact(t *testing.T) {
	k := load(t, config.K8s)
	k.Scaling.MaxConnections = 100000
	k.K8s.Resources.Memory = "" // clear the tier-100 default so the new tier can fill it
	k.ApplyDefaults(config.K8s)
	cr := string(mustCR(t, k))
	if !strings.Contains(cr, `messagingNodeCpu: "8"`) {
		t.Errorf("broker CR missing the 100000-tier CPU:\n%s", cr)
	}
	if !strings.Contains(cr, "messagingNodeMemory: \"30925Mi\"") {
		t.Errorf("broker CR missing the 100000-tier memory:\n%s", cr)
	}

	// Both tier-derived container fields are cleared, for the same reason: they are
	// setDefault fields, so the tier-1000 values load() produced would otherwise
	// survive and the failure would read like a renderer bug.
	d := load(t, config.Docker)
	d.Scaling.MaxConnections = 100000
	d.Docker.Resources.Memory = ""
	d.Docker.Resources.CPUSet = ""
	d.ApplyDefaults(config.Docker)
	compose := string(mustCompose(t, d, d.ResolveNode(config.Primary)))
	if !strings.Contains(compose, `    cpuset: "0-7"`) || !strings.Contains(compose, "    mem_limit: \"30925m\"") {
		t.Errorf("compose missing the 100000-tier limits:\n%s", compose)
	}

	// Rootless, the sample's default, but only incidentally: a rootful unit carries
	// the same cpuset (TestRootlessQuadletCarriesTheSameCaps).
	p := load(t, config.Podman)
	p.Scaling.MaxConnections = 100000
	p.Podman.Resources.Memory = ""
	p.Podman.Resources.CPUSet = ""
	p.ApplyDefaults(config.Podman)
	unit := string(mustQuadlet(t, p, p.ResolveNode(config.Primary)))
	if !strings.Contains(unit, "PodmanArgs=--cpuset-cpus=0-7") || !strings.Contains(unit, "PodmanArgs=--memory=30925m") {
		t.Errorf("quadlet missing the 100000-tier limits:\n%s", unit)
	}
}

// scalingSettings is every broker scaling setting whose destination name is
// IDENTICAL on every platform: k8s writes them into spec.systemScaling and the
// containers pass them as environment variables, under the same name.
// // TestScalingReachesContainersAsEnv each check it under its own
// platform-specific name instead of through this shared list.
var scalingSettings = []string{
	"system_scaling_maxconnectioncount",
	"system_scaling_maxqueuemessagecount",
	"system_scaling_maxkafkabridgecount",
	"system_scaling_maxkafkabrokerconnectioncount",
	"system_scaling_maxbridgecount",
	"system_scaling_maxsubscriptioncount",
	"system_scaling_maxguaranteedmessagesize",
	"messagespool_maxspoolusage",
}

// TestScalingReachesContainersAsEnv pins the delivery split. Every scaling knob
// must reach docker and podman as a container environment variable -- five of
// them used to be rendered on k8s only -- with the values the env file gave,
// including an explicit 0, which is a real setting and not an absent one.
func TestScalingReachesContainersAsEnv(t *testing.T) {
	for _, p := range []config.Platform{config.Docker, config.Podman} {
		c := load(t, p)
		c.Scaling.MaxQueueMessages = 240
		c.Scaling.MaxKafkaBridge = 0
		c.Scaling.MaxKafkaConnections = 0
		c.Scaling.MaxBridges = 500
		c.Scaling.MaxSubscriptions = 5000000
		c.Scaling.MaxGuaranteedMsgMB = 30
		c.Scaling.MaxSpoolUsageMB = 1500

		got := map[string]string{}
		for _, pair := range EnvPairs(c, c.ResolveNode(config.Primary)) {
			got[pair.Key] = pair.Value
		}
		for _, want := range scalingSettings {
			if _, ok := got[want]; !ok {
				t.Errorf("%s: %s is not passed to the container", p, want)
			}
		}
		for k, want := range map[string]string{
			"system_scaling_maxqueuemessagecount":          "240",
			"system_scaling_maxkafkabridgecount":           "0",
			"system_scaling_maxkafkabrokerconnectioncount": "0",
			"system_scaling_maxbridgecount":                "500",
			"system_scaling_maxsubscriptioncount":          "5000000",
			"system_scaling_maxguaranteedmessagesize":      "30",
			"messagespool_maxspoolusage":                   "1500",
		} {
			if got[k] != want {
				t.Errorf("%s: %s = %q, want %q", p, k, got[k], want)
			}
		}
	}
}

// TestScalingReachesK8sAsSpecOnly is the other half: on k8s these are CR fields
// under spec.systemScaling, never container environment variables. The operator
// owns the pod, so an env-var delivery there would be both wrong and invisible.
func TestScalingReachesK8sAsSpecOnly(t *testing.T) {
	c := load(t, config.K8s)
	// A value no default or tier would produce, so the spool assertion below proves
	// the renderer READ this field rather than happening to match the fixture.
	c.Scaling.MaxSpoolUsageMB = 1507
	cr := string(mustCR(t, c))
	if !strings.Contains(cr, "  systemScaling:\n") {
		t.Fatalf("broker CR has no systemScaling block:\n%s", cr)
	}
	for _, want := range scalingSettings {
		if !strings.Contains(cr, "    \""+want+"\": ") {
			t.Errorf("broker CR does not carry %s under systemScaling:\n%s", want, cr)
		}
	}
	// The spool key is the RENAME this change makes, so it gets a value check of
	// its own rather than resting on the presence check above: a renderer that
	// emitted the new name against the wrong field would pass presence and be
	// wrong in exactly the way a rename goes wrong.
	if !strings.Contains(cr, "    \"messagespool_maxspoolusage\": 1507\n") {
		t.Errorf("broker CR should carry the spool size under its new name, from "+
			"scaling.maxSpoolUsageMB:\n%s", cr)
	}
	// maxSpoolUsage was the CR's OWN spelling until this change; now the CR uses
	// the same messagespool_maxspoolusage name the containers always have, so the
	// old camelCase form must no longer appear anywhere.
	if strings.Contains(cr, "maxSpoolUsage:") {
		t.Errorf("the retired camelCase spool spelling must not appear in the CR:\n%s", cr)
	}
	// env: is how a pod would take variables; the CR must not grow one for these.
	if strings.Contains(cr, "\n  env:\n") {
		t.Errorf("scaling must reach k8s as spec fields, not pod env vars:\n%s", cr)
	}
}

// TestContainerOverridesReachArtifact proves both container overrides survive to
// the artifact. The remaining asymmetry is on Kubernetes, where the CPU is a
// tier-fixed count with no key under any spelling; here the tier decides how many
// cores and the operator may say which.
func TestContainerOverridesReachArtifact(t *testing.T) {
	d := load(t, config.Docker)
	d.Docker.Resources.Memory = "24g"
	d.Docker.Resources.CPUSet = "2-5"
	compose := string(mustCompose(t, d, d.ResolveNode(config.Primary)))
	if !strings.Contains(compose, "    mem_limit: \"24g\"") {
		t.Errorf("compose did not carry the mem override:\n%s", compose)
	}
	if !strings.Contains(compose, `    cpuset: "2-5"`) {
		t.Errorf("compose did not carry the cpuset override:\n%s", compose)
	}
}

// TestComposeQuotesTheCpuset guards a rule no golden can: compose types cpuset as
// a string and rejects a bare `cpuset: 0`. Every tier value is 0-N, which parses
// as a string anyway, so only a single-cpu override reaches this.
func TestComposeQuotesTheCpuset(t *testing.T) {
	d := load(t, config.Docker)
	d.Docker.Resources.CPUSet = "0"
	compose := string(mustCompose(t, d, d.ResolveNode(config.Primary)))
	if !strings.Contains(compose, `    cpuset: "0"`) {
		t.Errorf("a single-cpu cpuset must be quoted or compose rejects the file:\n%s", compose)
	}
}

// TestRootlessQuadletCarriesTheSameCaps renders one fixture twice with only the
// flag flipped. Rootless used to omit the cpuset, because the cpuset controller is
// not delegated to a user slice by default -- but the user@<uid>.service drop-in
// this tool requires for the rlimits now sets Delegate=cpu cpuset io memory pids,
// and container.checkLimits refuses a host without it. So the two units carry the
// same caps and differ only in the run user and the install target.
func TestRootlessQuadletCarriesTheSameCaps(t *testing.T) {
	rootful := loadRootful(t)
	unit := string(mustQuadlet(t, rootful, rootful.ResolveNode(config.Primary)))

	rootless := load(t, config.Podman)
	ru := string(mustQuadlet(t, rootless, rootless.ResolveNode(config.Primary)))

	for _, want := range []string{
		"PodmanArgs=--cpuset-cpus=0-1", "PodmanArgs=--memory=6898m", "ShmSize=2g",
		"Ulimit=nofile=2448:1048576", "Ulimit=memlock=-1", "Ulimit=core=-1",
		"LimitNOFILE=2448:1048576", "LimitMEMLOCK=infinity", "LimitCORE=infinity",
	} {
		if !strings.Contains(unit, want) {
			t.Errorf("rootful unit missing %q:\n%s", want, unit)
		}
		if !strings.Contains(ru, want) {
			t.Errorf("rootless unit missing %q -- the delegation drop-in is what makes it safe:\n%s", want, ru)
		}
	}
	// What the flag DOES still change.
	if !strings.Contains(ru, "User=1000\n") || !strings.Contains(ru, "WantedBy=default.target") {
		t.Errorf("rootless should change the run user and the install target:\n%s", ru)
	}
	if !strings.Contains(unit, "User=1000001\n") || !strings.Contains(unit, "WantedBy=multi-user.target") {
		t.Errorf("rootful should take the image's own user and the system install target:\n%s", unit)
	}
}

// renderedArtifact is one compose file or quadlet unit, named by the shape that
// produced it.
type renderedArtifact struct {
	name string
	body string
}

// containerArtifacts renders every compose and quadlet shape the renderers produce
// from the sample: each role, standalone, the opt-in health check, bridge networking
// with ports published, the host-networking opt-in, and on podman rootful too. The
// sample sets no network, so every shape but those two renders the default: bridge,
// nothing published. The privilege tests run over all of them, so a line emitted on
// one branch and lost on another -- or a widening token added behind a conditional
// -- cannot pass on the primary alone.
func containerArtifacts(t *testing.T) (compose, quadlet []renderedArtifact) {
	t.Helper()
	shapes := []struct {
		name  string
		role  config.Role
		tweak func(c *config.Config, p config.Platform)
	}{
		{"primary", config.Primary, nil},
		{"backup", config.Backup, nil},
		{"monitor", config.Monitor, nil},
		{"standalone", config.Primary, func(c *config.Config, _ config.Platform) { c.Redundancy.Enabled = "false" }},
		{"health check", config.Primary, func(c *config.Config, p config.Platform) {
			c.Image.Tag = modernTag
			if p == config.Docker {
				c.Docker.HealthCheck = healthCheckFixture()
			} else {
				c.Podman.HealthCheck = healthCheckFixture()
			}
		}},
		{"bridge", config.Primary, func(c *config.Config, p config.Platform) {
			n := &c.Podman.Network
			if p == config.Docker {
				n = &c.Docker.Network
			}
			n.Mode = "bridge"
			n.Ports = []string{"8080:8080", "1943:1943", "55555:55555"}
		}},
		{"host network", config.Primary, func(c *config.Config, p config.Platform) {
			if p == config.Docker {
				c.Docker.Network.Mode = "host"
			} else {
				c.Podman.Network.Mode = "host"
			}
		}},
	}
	for _, s := range shapes {
		for _, p := range []config.Platform{config.Docker, config.Podman} {
			c := load(t, p)
			if s.tweak != nil {
				s.tweak(c, p)
			}
			if p == config.Docker {
				compose = append(compose, renderedArtifact{s.name, string(mustCompose(t, c, c.ResolveNode(s.role)))})
			} else {
				quadlet = append(quadlet, renderedArtifact{s.name, string(mustQuadlet(t, c, c.ResolveNode(s.role)))})
			}
		}
	}
	rootful := loadRootful(t)
	quadlet = append(quadlet, renderedArtifact{"rootful", string(mustQuadlet(t, rootful, rootful.ResolveNode(config.Primary)))})
	return compose, quadlet
}

// TestArtifactsStateTheirPrivilegePosture: rules 1 and 2 of docs/container-security.md,
// emitted rather than inherited (rule 7). Docker's privileged default is already
// false and is stated anyway so the artifact shows it; no_new_privs is OFF by default
// on both engines, and neither engine drops a single capability unless told to, so
// these lines are what actually set them.
//
// The checks are artifacttest's, shared with solmq-conn-util. The quadlet one is
// positional, not a substring: NoNewPrivileges= is ALSO a systemd [Service] key,
// where it would bind the podman process rather than the container and break
// rootless podman's setuid id-mapping helpers, and DropCapability= means nothing
// outside [Container]. A unit carrying a line in the wrong section would satisfy a
// plain Contains.
func TestArtifactsStateTheirPrivilegePosture(t *testing.T) {
	compose, quadlet := containerArtifacts(t)
	for _, a := range compose {
		artifacttest.AssertComposePosture(t, a.name+" compose file", a.body)
	}
	for _, a := range quadlet {
		artifacttest.AssertQuadletPosture(t, a.name+" quadlet", a.body)
	}
}

// TestArtifactsCarryNoWideningTokens is the negative half of rule 7, and the half
// that survives a refactor: the privileged posture above is only as good as the
// absence of anything that undoes it. It runs over every rendered shape, so a token
// smuggled in behind a conditional -- a PodmanArgs= for one role, a key only bridge
// mode writes -- still fails here. The list is artifacttest.Widening(): rule 1 of
// docs/container-security.md names it as its home. Host networking is the one
// widening NOT in it, because it is not forbidden: it is an explicit opt-in
// (network.mode: host), which TestHostNetworkingIsOptIn pins.
func TestArtifactsCarryNoWideningTokens(t *testing.T) {
	compose, quadlet := containerArtifacts(t)
	// Guards the guard: an empty render list would make every loop below pass.
	if len(compose) < 7 || len(quadlet) < 8 {
		t.Fatalf("expected every shape rendered, got %d compose files and %d quadlet units", len(compose), len(quadlet))
	}
	for kind, set := range map[string][]renderedArtifact{"compose file": compose, "quadlet": quadlet} {
		for _, a := range set {
			artifacttest.AssertAbsent(t, a.name+" "+kind, a.body, artifacttest.Widening())
		}
	}
}

// TestHostNetworkingIsOptIn: host networking hands the broker the host's network
// namespace -- every interface, loopback included -- so it is rule 1's one PERMITTED
// widening, and only when asked for. Every shape that does not set network.mode states the
// sink's default network (the project network on compose, private on quadlet); the shape
// that sets host states host, and the shape that sets bridge states bridge. Each artifact
// states exactly one network (artifacttest.AssertNetwork). That is the rule a changed default
// would break without failing any golden that happened to pin host.
func TestHostNetworkingIsOptIn(t *testing.T) {
	compose, quadlet := containerArtifacts(t)
	want := func(name string) string {
		switch name {
		case "host network":
			return "host"
		case "bridge":
			return "bridge"
		}
		return ""
	}
	for kind, set := range map[string][]renderedArtifact{"compose file": compose, "quadlet": quadlet} {
		for _, a := range set {
			artifacttest.AssertNetwork(t, a.name+" "+kind, a.body, want(a.name))
		}
	}
}

// TestBridgePublishesOnlyTheListedPorts: network.ports is passed through, never
// defaulted. With no list, bridge publishes nothing -- no PublishPort= line, and no
// bare `ports:` key, which compose would read as a null -- and a listed entry with both
// sides reaches the artifact exactly as written, range, address and protocol included.
func TestBridgePublishesOnlyTheListedPorts(t *testing.T) {
	d := load(t, config.Docker)
	p := load(t, config.Podman)
	compose := string(mustCompose(t, d, d.ResolveNode(config.Primary)))
	unit := string(mustQuadlet(t, p, p.ResolveNode(config.Primary)))
	if strings.Contains(compose, "    ports:") || strings.Contains(unit, "PublishPort=") {
		t.Errorf("bridge with no network.ports must publish nothing:\n%s\n%s", compose, unit)
	}

	entries := []string{"8300-8302:8300-8302", "127.0.0.1:2222:2222/tcp"}
	d.Docker.Network.Ports = entries
	p.Podman.Network.Ports = entries
	compose = string(mustCompose(t, d, d.ResolveNode(config.Primary)))
	unit = string(mustQuadlet(t, p, p.ResolveNode(config.Primary)))
	if want := "    ports:\n    - \"8300-8302:8300-8302\"\n    - \"127.0.0.1:2222:2222/tcp\"\n"; !strings.Contains(compose, want) {
		t.Errorf("compose should publish the two entries as written, want %q in:\n%s", want, compose)
	}
	if want := "PublishPort=8300-8302:8300-8302\nPublishPort=127.0.0.1:2222:2222/tcp\n"; !strings.Contains(unit, want) {
		t.Errorf("quadlet should publish the two entries as written, want %q in:\n%s", want, unit)
	}
}

// TestBridgePublishesABarePortOnBothSides: the module reads a bare entry as the same port
// on both sides (workload.ParsePort), and an engine handed it bare publishes it on a
// random host port. So the compose file and the quadlet unit write a bare port, a bare
// range and a bare port with a protocol with both sides, the protocol as given, while an
// entry with both sides -- an IPv6 address in brackets included -- stays as written.
func TestBridgePublishesABarePortOnBothSides(t *testing.T) {
	d := load(t, config.Docker)
	p := load(t, config.Podman)
	entries := []string{"8080", "8300-8302", "55555/udp", "[::1]:1943:1943/tcp"}
	d.Docker.Network.Ports = entries
	p.Podman.Network.Ports = entries
	compose := string(mustCompose(t, d, d.ResolveNode(config.Primary)))
	unit := string(mustQuadlet(t, p, p.ResolveNode(config.Primary)))
	if want := "    ports:\n    - \"8080:8080\"\n    - \"8300-8302:8300-8302\"\n    - \"55555:55555/udp\"\n" +
		"    - \"[::1]:1943:1943/tcp\"\n"; !strings.Contains(compose, want) {
		t.Errorf("compose should publish each bare entry with both sides, want %q in:\n%s", want, compose)
	}
	if want := "PublishPort=8080:8080\nPublishPort=8300-8302:8300-8302\nPublishPort=55555:55555/udp\n" +
		"PublishPort=[::1]:1943:1943/tcp\n"; !strings.Contains(unit, want) {
		t.Errorf("quadlet should publish each bare entry with both sides, want %q in:\n%s", want, unit)
	}
}

// TestReadOnlyRootFilesystemIsNeverRendered: this tool does not support a read-only
// root filesystem (docs/container-security.md, rule 6). On Kubernetes the key is not one
// the tool reads at all (it is an unknown key at load, which the config tests cover), so
// the CR carries a brokerContainerSecurity block with ids only -- the pair as stated here, or
// the operator's own pair when none is stated. No compose file or quadlet unit asks for a
// read-only root in any spelling.
func TestReadOnlyRootFilesystemIsNeverRendered(t *testing.T) {
	c := load(t, config.K8s)
	c.K8s.ContainerSecurity = config.ContainerSecurity{
		ContainerSecurity: envblock.ContainerSecurity{RunAsUser: "1000001", RunAsGroup: "1000002"},
	}
	if cr := string(mustCR(t, c)); strings.Contains(cr, "readOnlyRootFilesystem") ||
		!strings.Contains(cr, "  brokerContainerSecurity:\n    runAsUser: 1000001\n    runAsGroup: 1000002\n") {
		t.Errorf("the CR must carry the ids and never readOnlyRootFilesystem:\n%s", cr)
	}

	compose, quadlet := containerArtifacts(t)
	for _, a := range append(compose, quadlet...) {
		for _, tok := range []string{"read_only:", "ReadOnly=", "--read-only"} {
			if strings.Contains(a.body, tok) {
				t.Errorf("%s artifact carries %q: a read-only root is not supported:\n%s", a.name, tok, a.body)
			}
		}
	}
}

// TestSecurityIdsWrittenAsDefaultAreOmitted: an id of the word default asks for none (the
// cluster assigns the ids, as OpenShift does), so it never reaches the CR (config.StatedID),
// and a block whose ids are default is not opened at all. A pair with one id stated and the
// other default also writes no block: the module refuses a half pair, so none is written.
// A pair of stated ids is written as stated.
func TestSecurityIdsWrittenAsDefaultAreOmitted(t *testing.T) {
	c := load(t, config.K8s)
	c.K8s.SecurityContext = config.PodSecurity{
		SecurityContext: envblock.SecurityContext{RunAsUser: "default", FSGroup: "default"},
	}
	c.K8s.ContainerSecurity = config.ContainerSecurity{
		ContainerSecurity: envblock.ContainerSecurity{RunAsUser: "default", RunAsGroup: "default"},
	}
	cr := string(mustCR(t, c))
	for _, unwanted := range []string{"securityContext", "brokerContainerSecurity", "runAsUser", "fsGroup", "runAsGroup"} {
		if strings.Contains(cr, unwanted) {
			t.Errorf("ids written as default must leave %q out of the CR:\n%s", unwanted, cr)
		}
	}

	c.K8s.SecurityContext = config.PodSecurity{
		SecurityContext: envblock.SecurityContext{RunAsUser: "default", FSGroup: "1000002"},
	}
	c.K8s.ContainerSecurity = config.ContainerSecurity{
		ContainerSecurity: envblock.ContainerSecurity{RunAsUser: "1000001", RunAsGroup: "default"},
	}
	cr = string(mustCR(t, c))
	if strings.Contains(cr, "securityContext") || strings.Contains(cr, "brokerContainerSecurity") {
		t.Errorf("a pair with a default id must write no block:\n%s", cr)
	}

	c.K8s.SecurityContext = config.PodSecurity{
		SecurityContext: envblock.SecurityContext{RunAsUser: "2000", FSGroup: "3000"},
	}
	c.K8s.ContainerSecurity = config.ContainerSecurity{
		ContainerSecurity: envblock.ContainerSecurity{RunAsUser: "2001", RunAsGroup: "3001"},
	}
	cr = string(mustCR(t, c))
	if !strings.Contains(cr, "  securityContext:\n    runAsUser: 2000\n    fsGroup: 3000\n") ||
		!strings.Contains(cr, "  brokerContainerSecurity:\n    runAsUser: 2001\n    runAsGroup: 3001\n") {
		t.Errorf("stated ids are written as stated:\n%s", cr)
	}
}

// TestEmptyNetworkModeRendersTheDefaultNetwork: network.mode is not defaulted, and an empty
// one is the sink's own default -- the project network on compose, private on quadlet --
// never host. Host networking is only ever the word host.
func TestEmptyNetworkModeRendersTheDefaultNetwork(t *testing.T) {
	d := load(t, config.Docker)
	d.Docker.Network.Mode = ""
	p := load(t, config.Podman)
	p.Podman.Network.Mode = ""
	compose := string(mustCompose(t, d, d.ResolveNode(config.Primary)))
	unit := string(mustQuadlet(t, p, p.ResolveNode(config.Primary)))
	artifacttest.AssertNetwork(t, "compose with an empty network.mode", compose, "")
	artifacttest.AssertNetwork(t, "quadlet with an empty network.mode", unit, "")
	artifacttest.AssertAbsent(t, "compose with an empty network.mode", compose, artifacttest.HostNetwork())
	artifacttest.AssertAbsent(t, "quadlet with an empty network.mode", unit, artifacttest.HostNetwork())
}

// TestMonitorIsSizedForQuorumNotForTheTier: the monitor arbitrates quorum, carries
// no spool and routes no traffic, so it takes a fixed one cpu and 2g instead of the
// tier the two messaging nodes take. One fixture rendered at both roles, so the
// difference is attributable to the role and nothing else -- and the lines that must
// NOT differ are asserted too: shm and the ulimits are broker requirements, not
// sizing.
func TestMonitorIsSizedForQuorumNotForTheTier(t *testing.T) {
	c := load(t, config.Podman)
	unit := string(mustQuadlet(t, c, c.ResolveNode(config.Primary)))
	mon := string(mustQuadlet(t, c, c.ResolveNode(config.Monitor)))

	if !strings.Contains(unit, "PodmanArgs=--cpuset-cpus=0-1") || !strings.Contains(unit, "PodmanArgs=--memory=6898m") {
		t.Errorf("a messaging node keeps the tier's caps:\n%s", unit)
	}
	if !strings.Contains(mon, "PodmanArgs=--cpuset-cpus=0") || !strings.Contains(mon, "PodmanArgs=--memory=2g") {
		t.Errorf("the monitor should take one cpu and 2g:\n%s", mon)
	}
	// Not the tier's, which is the whole point.
	if strings.Contains(mon, "cpuset-cpus=0-1") || strings.Contains(mon, "memory=6898m") {
		t.Errorf("the monitor must not carry the messaging tier's caps:\n%s", mon)
	}
	for _, same := range []string{
		"ShmSize=2g", "Ulimit=nofile=2448:1048576", "Ulimit=memlock=-1", "Ulimit=core=-1",
		"LimitNOFILE=2448:1048576", "LimitMEMLOCK=infinity", "LimitCORE=infinity",
	} {
		if !strings.Contains(mon, same) {
			t.Errorf("the monitor keeps %q -- a broker requirement, not sizing:\n%s", same, mon)
		}
	}

	// Same rule in the compose artifact.
	d := load(t, config.Docker)
	comp := string(mustCompose(t, d, d.ResolveNode(config.Monitor)))
	if !strings.Contains(comp, `    cpuset: "0"`) || !strings.Contains(comp, "    mem_limit: \"2g\"") {
		t.Errorf("compose should size the monitor the same way:\n%s", comp)
	}
	if !strings.Contains(comp, "    shm_size: \"2g\"") || !strings.Contains(comp, "        hard: 1048576") {
		t.Errorf("compose monitor keeps the shared requirements:\n%s", comp)
	}
}

// TestMonitorCPUSetOverrideReachesArtifact: which cpu is the operator's, the same
// way container.cpuset is -- the count is what stays fixed.
func TestMonitorCPUSetOverrideReachesArtifact(t *testing.T) {
	c := load(t, config.Podman)
	c.Podman.Resources.MonitorCPUSet = "7"
	if unit := string(mustQuadlet(t, c, c.ResolveNode(config.Monitor))); !strings.Contains(unit, "cpuset-cpus=7") {
		t.Errorf("the monitor cpuset override did not reach the unit:\n%s", unit)
	}
}

// TestQuadletAsksTheServiceAndTheContainerForTheSameLimits pins the two-layer
// mechanism: Ulimit= is what podman asks for the container, Limit*= is what
// systemd gives the podman process, and a rootless podman cannot exceed the
// second. Two numbers that disagree would be a unit asking for what it cannot have.
func TestQuadletAsksTheServiceAndTheContainerForTheSameLimits(t *testing.T) {
	c := load(t, config.Podman)
	unit := string(mustQuadlet(t, c, c.ResolveNode(config.Primary)))
	for _, want := range []string{
		"Ulimit=nofile=" + config.ContainerNoFile(),
		"LimitNOFILE=" + config.ContainerNoFile(),
	} {
		if !strings.Contains(unit, want) {
			t.Errorf("quadlet missing %q:\n%s", want, unit)
		}
	}
}

// TestCoreLimitReachesBothArtifacts: ulimits.core is the one limit the operator may
// lower, so both engines render the configured value -- and a quadlet asks systemd
// for the same number it asks podman for, since the service's LimitCORE= bounds the
// container's Ulimit=core= when rootless. The default renders -1, which systemd
// spells infinity, and so does a Config built in code whose value is still empty.
func TestCoreLimitReachesBothArtifacts(t *testing.T) {
	for _, tc := range []struct{ core, engine, systemd string }{
		{"0", "0", "0"},
		{"1073741824", "1073741824", "1073741824"},
		{"-1", "-1", "infinity"},
		{"", "-1", "infinity"},
	} {
		d := load(t, config.Docker)
		d.Docker.Ulimits.Core = tc.core
		if compose := string(mustCompose(t, d, d.ResolveNode(config.Primary))); !strings.Contains(compose, "      core: "+tc.engine+"\n") {
			t.Errorf("core %q: compose should ask for core %s:\n%s", tc.core, tc.engine, compose)
		}
		p := load(t, config.Podman)
		p.Podman.Ulimits.Core = tc.core
		unit := string(mustQuadlet(t, p, p.ResolveNode(config.Primary)))
		for _, want := range []string{"Ulimit=core=" + tc.engine + "\n", "LimitCORE=" + tc.systemd + "\n"} {
			if !strings.Contains(unit, want) {
				t.Errorf("core %q: quadlet missing %q:\n%s", tc.core, want, unit)
			}
		}
	}
}

// TestUnresolvedTierOmitsLimits covers the renderers' fail-safe branch. A Config
// built in code -- which is what the executors are handed, and what several
// container tests construct -- carries maxConnections 0, which is no tier. The
// TIER-DERIVED caps must then be omitted rather than emitted empty, which the
// engines would reject. The hardcoded limits are not tier-derived and must still
// be there, which is the other half of the claim.
func TestUnresolvedTierOmitsLimits(t *testing.T) {
	d := load(t, config.Docker)
	d.Docker.Resources.Memory = ""
	d.Docker.Resources.CPUSet = ""
	compose := string(mustCompose(t, d, d.ResolveNode(config.Primary)))
	for _, unwanted := range []string{"cpuset:", "mem_limit:"} {
		if strings.Contains(compose, unwanted) {
			t.Errorf("compose emitted %q with no tier resolved:\n%s", unwanted, compose)
		}
	}
	for _, want := range []string{"shm_size: \"2g\"", "soft: 2448", "hard: 1048576", "memlock: -1", "core: -1"} {
		if !strings.Contains(compose, want) {
			t.Errorf("compose dropped the hardcoded %q with no tier resolved:\n%s", want, compose)
		}
	}

	p := load(t, config.Podman)
	p.Podman.Resources.Memory = ""
	p.Podman.Resources.CPUSet = ""
	unit := string(mustQuadlet(t, p, p.ResolveNode(config.Primary)))
	for _, unwanted := range []string{"PodmanArgs=", "Memory="} {
		if strings.Contains(unit, unwanted) {
			t.Errorf("quadlet emitted %q with no tier resolved:\n%s", unwanted, unit)
		}
	}
	for _, want := range []string{"ShmSize=2g", "Ulimit=nofile=2448:1048576", "LimitNOFILE=2448:1048576"} {
		if !strings.Contains(unit, want) {
			t.Errorf("quadlet dropped the hardcoded %q with no tier resolved:\n%s", want, unit)
		}
	}

	k := load(t, config.K8s)
	k.Scaling.CPU = ""
	if cr := string(mustCR(t, k)); strings.Contains(cr, "messagingNodeCpu:") {
		t.Errorf("broker CR emitted messagingNodeCpu with no tier resolved:\n%s", cr)
	}
}

// TestSecretTargetsAreAbsolutePaths is the guard for the silent half of the
// secrets-directory move.
//
// Both engines resolve a BARE `target=`/`target:` under their own /run/secrets. So
// if Target ever went back to returning just the setting name, the file would be
// created, the container would start, and the broker would look for it under
// secretMount and find nothing -- with no error from the engine, the tool, or the
// broker's own startup. Authentication would simply fail later, somewhere else.
// Nothing about that failure points here, which is why it gets its own test rather
// than relying on the goldens.
func TestSecretTargetsAreAbsolutePaths(t *testing.T) {
	c := load(t, config.Podman)
	c.Redundancy.Enabled = "true"
	c.TLS.CertPassphrase = "cert-pass"
	c.SEMP.AdditionalUsers = []config.AdditionalUser{
		{Username: "appuser", AccessLevel: "read-only", Password: "pw"},
	}
	secrets := ContainerSecrets(c, config.Podman)
	if len(secrets) < 4 {
		t.Fatalf("expected the admin password, an extra user, the PSK and the passphrase; got %d", len(secrets))
	}
	for _, s := range secrets {
		if !strings.HasPrefix(s.Target(), "/") {
			t.Errorf("secret %q target %q must be an absolute path: a bare name is resolved under the "+
				"engine's own /run/secrets, where the broker never looks", s.Name, s.Target())
		}
		if s.Target() != s.MountPath() {
			t.Errorf("secret %q target %q and mount path %q must be the same expression, or the engine "+
				"mounts one path while the broker reads another", s.Name, s.Target(), s.MountPath())
		}
		// The server certificate is mounted outside secretMount on purpose
		// (TestSecretsAndCertDoNotNest); every credential sits under it.
		if len(s.SourceFiles) > 0 {
			if s.MountPath() != certMount {
				t.Errorf("the certificate secret %q must mount at %q, got %q", s.Name, certMount, s.MountPath())
			}
			continue
		}
		if !strings.HasPrefix(s.MountPath(), secretMount+"/") {
			t.Errorf("secret %q mount path %q must sit under %q", s.Name, s.MountPath(), secretMount)
		}
		// The *filepath setting the broker reads has to name that same file.
		if want := s.MountPath(); !strings.HasSuffix(s.FilePathKey(), "filepath") {
			t.Errorf("secret %q setting %q must be the *filepath variant naming %q", s.Name, s.FilePathKey(), want)
		}
	}
	// What the struct promises has to be what the writers emit, in every shape.
	compose, quadlet := containerArtifacts(t)
	for _, a := range compose {
		artifacttest.AssertSecretTargets(t, a.name+" compose file", a.body)
	}
	for _, a := range quadlet {
		artifacttest.AssertSecretTargets(t, a.name+" quadlet", a.body)
	}
}

// TestSecretsAndCertDoNotNest pins that no secret's file can collide with the
// server certificate's mount, which is the hazard the old layout carried: the cert
// lived INSIDE the secrets directory (/run/secrets/tls.crt beside
// /run/secrets/<setting>), so a setting named tls.crt would have been the same path.
// They are now separate trees, and this asserts it rather than trusting it.
func TestSecretsAndCertDoNotNest(t *testing.T) {
	c := load(t, config.Podman)
	c.Redundancy.Enabled = "true"
	c.TLS.CertPassphrase = "cert-pass"
	seen := map[string]string{}
	for _, s := range ContainerSecrets(c, config.Podman) {
		// The certificate is itself a secret on podman now; it is the one this test
		// holds every OTHER secret apart from.
		if len(s.SourceFiles) > 0 {
			continue
		}
		if other, dup := seen[s.MountPath()]; dup {
			t.Errorf("secrets %q and %q mount at the same path %q", other, s.Name, s.MountPath())
		}
		seen[s.MountPath()] = s.Name
		if s.MountPath() == certMount {
			t.Errorf("secret %q mounts at the server certificate's path %q", s.Name, certMount)
		}
		if strings.HasPrefix(certMount, s.MountPath()+"/") || strings.HasPrefix(s.MountPath(), certMount+"/") {
			t.Errorf("secret %q at %q nests with the certificate mount %q; a directory mount shadows "+
				"anything under it", s.Name, s.MountPath(), certMount)
		}
	}
}

// TestComposeProjectIsDeclaredNotDerived. With no top-level `name:`, compose takes
// the project name from the basename of the directory holding the file -- so it
// changes when the artifact is generated somewhere else or the directory is renamed,
// and the previous project's containers, network and volumes become orphans that
// `down` no longer finds. The file declares docker.projectName (solace-event-brokers
// unless the env file names another), which is the same for every container name on the
// host and so no longer follows docker.name.
func TestComposeProjectIsDeclaredNotDerived(t *testing.T) {
	cfg := load(t, config.Docker)
	got := string(mustCompose(t, cfg, cfg.ResolveNode(config.Primary)))

	want := "name: " + strconv.Quote(config.DefaultProjectName)
	if first := strings.SplitN(got, "\n", 2)[0]; first != want {
		t.Errorf("the project name should be the first line, %q, got %q", want, first)
	}

	cfg.Docker.ProjectName = "edge-brokers"
	got = string(mustCompose(t, cfg, cfg.ResolveNode(config.Primary)))
	if first := strings.SplitN(got, "\n", 2)[0]; first != `name: "edge-brokers"` {
		t.Errorf("docker.projectName should be the file's name, got %q", first)
	}
}

// quadletFloor is the podman floor docs/operations.md documents.
const quadletFloor = "4.7"

// TestQuadletKeysAreWithinTheFloor: quadlet REFUSES a unit carrying a key it does
// not know, so every [Container] key is a version floor, and a key newer than the
// documented one fails a deploy on every older host -- the way Memory= (5.5) did
// on 4.7-5.4. Every key the renderer emits, across the shapes that add keys
// (health check, bridge ports, host networking, TLS, HA, rootful, the monitor), must
// be in artifacttest's release table at or below quadletFloor. A key missing from the
// table fails too: add it there with the release that introduced it, and raise the
// documented floor if that is newer.
func TestQuadletKeysAreWithinTheFloor(t *testing.T) {
	full := load(t, config.Podman)
	full.Image.Tag = modernTag
	full.Podman.HealthCheck = healthCheckFixture()
	full.Podman.Resources.CPUSet = "0-1"
	full.Podman.Resources.MonitorCPUSet = "0"
	full.Podman.Network.Mode = "bridge"
	full.Podman.Network.Ports = []string{"8080:8080"}
	full.TLS.CertPassphrase = "cert-pass"
	rootful := loadRootful(t)
	// Host networking is no longer the default, so it needs a unit of its own for
	// Network= to be checked at all.
	hostNet := load(t, config.Podman)
	hostNet.Podman.Network.Mode = "host"
	// extraHosts writes AddHost=, which podman 5.3 introduced: it is held to that release
	// (podman.Floor) rather than to quadletFloor, which is checked on every other unit.
	hosts := load(t, config.Podman)
	hosts.ExtraHosts = []envblock.ExtraHost{{IP: "10.0.0.5", Hostnames: []string{"mq1.internal"}}}

	seen := map[string]bool{}
	for i, unit := range [][]byte{
		mustQuadlet(t, full, full.ResolveNode(config.Primary)),
		mustQuadlet(t, full, full.ResolveNode(config.Monitor)),
		mustQuadlet(t, rootful, rootful.ResolveNode(config.Primary)),
		mustQuadlet(t, hostNet, hostNet.ResolveNode(config.Primary)),
		mustQuadlet(t, hosts, hosts.ResolveNode(config.Primary)),
	} {
		floor := quadletFloor
		if i == 4 {
			floor = podman.Floor
		}
		artifacttest.AssertQuadletKeys(t, "fixture unit "+strconv.Itoa(i), string(unit), floor)
		section := ""
		for _, line := range strings.Split(string(unit), "\n") {
			if strings.HasPrefix(line, "[") {
				section = line
				continue
			}
			if key, _, ok := strings.Cut(line, "="); ok && section == "[Container]" {
				seen[key] = true
			}
		}
	}
	// The fixture must actually reach the keys it exists to cover.
	for _, key := range []string{"HostName", "ShmSize", "Ulimit", "Secret", "HealthCmd", "PublishPort", "PodmanArgs",
		"Network", "DropCapability", "AddHost", "Label"} {
		if !seen[key] {
			t.Errorf("fixture problem: no rendered unit carried %s=, so its floor went unchecked", key)
		}
	}
}

// TestBrokerCRQuotesTheImageReference: a tag such as 10.10 is a legal tag and, bare,
// a YAML float, which kubectl would send as 10.1 and the CRD would refuse as not a
// string. The CR quotes both halves of the reference, so what the operator reads
// back is exactly what the env file says.
func TestBrokerCRQuotesTheImageReference(t *testing.T) {
	c := load(t, config.K8s)
	c.Image.Registry = "registry.example.com:5000"
	c.Image.Name = "solace/solace-pubsub-standard"
	c.Image.Tag = "10.10"
	var cr struct {
		Spec struct {
			Image struct {
				Repository any `yaml:"repository"`
				Tag        any `yaml:"tag"`
			} `yaml:"image"`
		} `yaml:"spec"`
	}
	if err := yaml.Unmarshal(mustCR(t, c), &cr); err != nil {
		t.Fatalf("the CR must parse: %v", err)
	}
	if got, ok := cr.Spec.Image.Tag.(string); !ok || got != "10.10" {
		t.Errorf("spec.image.tag = %#v, want the string \"10.10\"", cr.Spec.Image.Tag)
	}
	if got, ok := cr.Spec.Image.Repository.(string); !ok || got != "registry.example.com:5000/solace/solace-pubsub-standard" {
		t.Errorf("spec.image.repository = %#v, want the registry-prefixed string", cr.Spec.Image.Repository)
	}
}

// TestBrokerCRStatesRedundancyEitherWay: spec.redundancy is written on every CR, as a
// bare YAML boolean, so a standalone broker says false rather than leaving the operator
// to default it. The sample is HA, so every CR golden shows true; this is the only
// rendering of a standalone CR.
func TestBrokerCRStatesRedundancyEitherWay(t *testing.T) {
	for _, tc := range []struct{ enabled, want string }{{"true", "true"}, {"false", "false"}} {
		c := load(t, config.K8s)
		c.Redundancy.Enabled = tc.enabled
		cr := string(mustCR(t, c))
		if !strings.Contains(cr, "  redundancy: "+tc.want+"\n") {
			t.Errorf("redundancy.enabled %s: the CR should carry `redundancy: %s`:\n%s", tc.enabled, tc.want, cr)
		}
	}
}
