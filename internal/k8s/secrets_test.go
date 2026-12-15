package k8s

import (
	"bytes"
	"encoding/base64"
	"encoding/pem"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hafio/go-deploy-utility/containerart/kubernetes"

	"solace/internal/config"
	"solace/internal/render"
)

// update regenerates the testdata goldens for the whole k8s package (secrets,
// operator, ...). Run `go test ./internal/k8s -update` only after eyeballing the
// diff; the committed goldens are the reviewed expected output.
var update = flag.Bool("update", false, "regenerate golden files in testdata/")

// sampleFixture is the shared env template, reused as the golden fixture so one file
// drives every renderer (matches internal/render's approach).
const sampleFixture = "../../env/sample.yaml"

func loadK8s(t *testing.T) *config.Config {
	t.Helper()
	c, err := config.Load(sampleFixture, config.K8s)
	if err != nil {
		t.Fatalf("load %s under k8s: %v", sampleFixture, err)
	}
	return c
}

// checkGolden compares got against testdata/<file>, or rewrites it under -update.
func checkGolden(t *testing.T, file string, got []byte) {
	t.Helper()
	golden := filepath.Join("testdata", file)
	if *update {
		if err := os.WriteFile(golden, got, 0o644); err != nil {
			t.Fatalf("write golden %s: %v", golden, err)
		}
		return
	}
	want, err := os.ReadFile(golden)
	if err != nil {
		t.Fatalf("read golden %s (regenerate: go test ./internal/k8s -update): %v", golden, err)
	}
	if !bytes.Equal(got, want) {
		t.Errorf("%s mismatch\n--- got ---\n%s\n--- want ---\n%s", file, got, want)
	}
}

func TestSecretGoldens(t *testing.T) {
	cases := []struct {
		name string
		file string
		gen  func(t *testing.T) []byte
	}{
		{
			name: "admin secret",
			file: "admin_secret.golden",
			gen: func(t *testing.T) []byte {
				cfg := loadK8s(t)
				// additionalUsers are configured but must NOT reach this Secret: the
				// operator only reads the admin and monitor keys, so extra ones were
				// passwords written where nothing would ever read them. The golden is
				// what pins that -- see TestAdminSecretExcludesAdditionalUsers.
				cfg.SEMP.AdditionalUsers = []config.AdditionalUser{
					{Username: "appuser", AccessLevel: "read-only", Password: "apppass"},
				}
				b, err := AdminSecret(cfg)
				if err != nil {
					t.Fatalf("AdminSecret: %v", err)
				}
				return b
			},
		},
		{
			name: "tls secret",
			file: "tls_secret.golden",
			gen: func(t *testing.T) []byte {
				cfg := loadK8s(t)
				dir := t.TempDir()
				crt := filepath.Join(dir, "tls.crt")
				ca := filepath.Join(dir, "ca.crt")
				key := filepath.Join(dir, "tls.key")
				writeFile(t, crt, "CERTDATA\n")
				writeFile(t, ca, "CADATA\n")
				writeFile(t, key, "KEYDATA\n")
				cfg.TLS.Cert = crt
				cfg.TLS.CAs = []string{ca}
				cfg.TLS.CertKey = key
				// The sample does not opt into TLS: the pair above is what builds the Secret,
				// under the derived <kubernetes.name>-tls.
				b, err := TLSSecret(cfg)
				if err != nil {
					t.Fatalf("TLSSecret: %v", err)
				}
				return b
			},
		},
		{
			name: "docker registry secret",
			file: "docker_registry_secret.golden",
			gen: func(t *testing.T) []byte {
				b, err := DockerRegistrySecret(loadK8s(t))
				if err != nil {
					t.Fatalf("DockerRegistrySecret: %v", err)
				}
				return b
			},
		},
		{
			name: "operator regcred",
			file: "operator_regcred.golden",
			gen: func(t *testing.T) []byte {
				b, err := operatorRegcred(loadK8s(t), "pubsubplus-operator-system")
				if err != nil {
					t.Fatalf("operatorRegcred: %v", err)
				}
				return b
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			checkGolden(t, tc.file, tc.gen(t))
		})
	}
}

// TestAdminSecretDecodes proves the base64 data round-trips to the plaintext
// secrets (the golden guards format; this guards semantics).
func TestAdminSecretDecodes(t *testing.T) {
	cfg := loadK8s(t)
	got, err := AdminSecret(cfg)
	if err != nil {
		t.Fatalf("AdminSecret: %v", err)
	}
	if dec := decodeDataValue(t, got, "username_admin_password"); dec != "CHANGE-ME-admin" {
		t.Errorf("admin password decodes to %q", dec)
	}
	if dec := decodeDataValue(t, got, "username_monitor_password"); dec != "CHANGE-ME-monitor" {
		t.Errorf("monitor password decodes to %q", dec)
	}
}

// TestAdminSecretExcludesAdditionalUsers pins the finding that shaped the k8s user
// path: the operator reads only the admin and monitor keys out of this Secret, so
// writing a third user's password into it achieved nothing except putting a secret
// somewhere nobody reads. Those users are created over the CLI instead
// (`config additional-users`).
func TestAdminSecretExcludesAdditionalUsers(t *testing.T) {
	cfg := loadK8s(t)
	cfg.SEMP.AdditionalUsers = []config.AdditionalUser{
		{Username: "appuser", AccessLevel: "read-only", Password: "UNIQUE-APPUSER-PASSWORD"},
	}
	got, err := AdminSecret(cfg)
	if err != nil {
		t.Fatalf("AdminSecret: %v", err)
	}
	for _, absent := range []string{"username_appuser_password", "UNIQUE-APPUSER-PASSWORD"} {
		if bytes.Contains(got, []byte(absent)) {
			t.Errorf("the admin Secret must not carry %q; the operator ignores it:\n%s", absent, got)
		}
	}
	// The base64 of the password must not appear either -- the data values are encoded.
	enc := base64.StdEncoding.EncodeToString([]byte("UNIQUE-APPUSER-PASSWORD"))
	if bytes.Contains(got, []byte(enc)) {
		t.Errorf("the admin Secret carries the additional user's password base64-encoded:\n%s", got)
	}
}

func TestAdminSecretErrors(t *testing.T) {
	base := loadK8s(t)
	cases := []struct {
		name   string
		mutate func(c *config.Config)
	}{
		{"empty admin pass", func(c *config.Config) { c.SEMP.AdminPass = "" }},
		// The password derives <kubernetes.name>-admin, so the name is missing only with
		// no kubernetes.name to derive it from.
		{"no name and nothing to derive one from", func(c *config.Config) { c.K8s.Name = "" }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := *base
			tc.mutate(&cfg)
			if _, err := AdminSecret(&cfg); err == nil {
				t.Errorf("AdminSecret(%s) expected error", tc.name)
			}
		})
	}
}

// TestAdminSecretUnderTheDerivedName: with a password the Secret is built as
// <kubernetes.name>-admin, the name the CR's adminCredentialsSecret references
// (render.TestAdminCredentialsSecretFollowsTheStates), whatever the old adminSecret key
// says: it is read and ignored.
func TestAdminSecretUnderTheDerivedName(t *testing.T) {
	cfg := loadK8s(t)
	cfg.K8s.AdminSecret = "stale-admin"
	got, err := AdminSecret(cfg)
	if err != nil {
		t.Fatalf("AdminSecret: %v", err)
	}
	if !bytes.Contains(got, []byte("name: \"dev-broker-admin\"\n")) {
		t.Errorf("the admin Secret must be built under the derived name:\n%s", got)
	}
	if bytes.Contains(got, []byte("stale-admin")) {
		t.Errorf("the old kubernetes.adminSecret key must be ignored:\n%s", got)
	}
}

func TestTLSSecretErrors(t *testing.T) {
	t.Run("missing cert fields", func(t *testing.T) {
		cfg := loadK8s(t)
		cfg.TLS.Cert = ""
		if _, err := TLSSecret(cfg); err == nil {
			t.Error("TLSSecret should fail when tls.cert is unset")
		}
	})
	// The pair derives <kubernetes.name>-tls, so a missing name is an error only when
	// there is no kubernetes.name to derive it from -- a Config built in code, since Load
	// requires the name.
	t.Run("no name and nothing to derive one from", func(t *testing.T) {
		cfg := loadK8s(t)
		dir := t.TempDir()
		cfg.TLS.Cert = writeTempPEM(t, dir, "tls.crt", "CERTIFICATE")
		cfg.TLS.CertKey = writeTempPEM(t, dir, "tls.key", "PRIVATE KEY")
		cfg.K8s.Name = ""
		if _, err := TLSSecret(cfg); err == nil {
			t.Error("TLSSecret should fail when there is no kubernetes.name to derive the name from")
		}
	})
	t.Run("cert file missing", func(t *testing.T) {
		cfg := loadK8s(t)
		cfg.TLS.Cert = filepath.Join(t.TempDir(), "nope.crt")
		if _, err := TLSSecret(cfg); err == nil {
			t.Error("TLSSecret should fail when the cert file does not exist")
		}
	})
	t.Run("CA file missing", func(t *testing.T) {
		cfg := loadK8s(t)
		dir := t.TempDir()
		crt := filepath.Join(dir, "tls.crt")
		key := filepath.Join(dir, "tls.key")
		writeFile(t, crt, "C\n")
		writeFile(t, key, "K\n")
		cfg.TLS.Cert = crt
		cfg.TLS.CertKey = key
		cfg.TLS.CAs = []string{filepath.Join(dir, "missing-ca.crt")}
		if _, err := TLSSecret(cfg); err == nil {
			t.Error("TLSSecret should fail when a CA file does not exist")
		}
	})
	t.Run("key file missing", func(t *testing.T) {
		cfg := loadK8s(t)
		dir := t.TempDir()
		crt := filepath.Join(dir, "tls.crt")
		writeFile(t, crt, "C\n")
		cfg.TLS.Cert = crt
		cfg.TLS.CertKey = filepath.Join(dir, "missing.key")
		cfg.TLS.CAs = nil
		if _, err := TLSSecret(cfg); err == nil {
			t.Error("TLSSecret should fail when the key file does not exist")
		}
	})
}

// TestDockerRegistrySecretEmptyName pins the defence-in-depth guard inside
// dockerRegistrySecret. With the sample's image.user/image.pass ImagePullSecretName always
// derives a name (see TestDockerRegistrySecretDerivesTheDefaultName). DockerRegistrySecret's
// own doc comment says it is "called only when ManagesImagePullSecret is true, so the
// derived name is always a real name here" -- this proves the other half of that claim by
// breaking the assumption on purpose: with neither an existing name nor credentials,
// ImagePullSecretName itself returns "", and the guard is what turns that into a build
// error instead of a Secret manifest with an empty name.
func TestDockerRegistrySecretEmptyName(t *testing.T) {
	cfg := loadK8s(t)
	cfg.Image.User, cfg.Image.Pass = "", ""
	if _, err := DockerRegistrySecret(cfg); err == nil {
		t.Error("DockerRegistrySecret should fail when ImagePullSecretName has nothing to give it")
	}
}

// TestDockerRegistrySecretDerivesTheDefaultName is the state this function had no
// coverage for before ImagePullSecretName existed: credentials present, the Secret is
// built under <kubernetes.name>-image-pull rather than failing or silently naming nothing,
// whatever the old imagePullSecret key says: it is read and ignored.
func TestDockerRegistrySecretDerivesTheDefaultName(t *testing.T) {
	cfg := loadK8s(t)
	cfg.K8s.ImagePullSecret = "stale-pull"
	got, err := DockerRegistrySecret(cfg)
	if err != nil {
		t.Fatalf("DockerRegistrySecret: %v", err)
	}
	if !bytes.Contains(got, []byte("name: \"dev-broker-image-pull\"")) {
		t.Errorf("the Secret must carry the derived name:\n%s", got)
	}
	if bytes.Contains(got, []byte("stale-pull")) {
		t.Errorf("the old kubernetes.imagePullSecret key must be ignored:\n%s", got)
	}
}

// TestOperatorRegcredIsKeyedByTheImageRegistry: the operator's regcred carries the image.*
// account under the auths key image.registry names, or Docker Hub's key when the image names
// no registry (an empty key would match no registry at all), and it is unowned -- no label and
// no annotation -- because the operator install is shared by every env file in the cluster.
func TestOperatorRegcredIsKeyedByTheImageRegistry(t *testing.T) {
	for _, tc := range []struct{ registry, key string }{
		{"registry.example.com", "registry.example.com"},
		{"", kubernetes.DockerHubKey},
	} {
		cfg := loadK8s(t)
		cfg.Image.Registry = tc.registry
		cfg.Image.User, cfg.Image.Pass = "op-user", "UNIQUE-OP-PASS"
		got, err := operatorRegcred(cfg, "op-ns")
		if err != nil {
			t.Fatalf("operatorRegcred(%q): %v", tc.registry, err)
		}
		cj := decodeDataValue(t, got, ".dockerconfigjson")
		if !strings.Contains(cj, `"`+tc.key+`"`) || !strings.Contains(cj, `"username":"op-user"`) {
			t.Errorf("registry %q: auths should be keyed %q with the image.* account:\n%s", tc.registry, tc.key, cj)
		}
		for _, want := range []string{"name: \"regcred\"\n", "namespace: \"op-ns\"\n"} {
			if !bytes.Contains(got, []byte(want)) {
				t.Errorf("registry %q: the regcred should carry %q:\n%s", tc.registry, want, got)
			}
		}
		for _, owned := range []string{"labels:", "annotations:", "managed-by", "deploy.solace.com"} {
			if bytes.Contains(got, []byte(owned)) {
				t.Errorf("registry %q: the regcred is unowned and must carry no %q:\n%s", tc.registry, owned, got)
			}
		}
		if bytes.Contains(got, []byte("UNIQUE-OP-PASS")) {
			t.Errorf("registry %q: the password must be encoded:\n%s", tc.registry, got)
		}
	}
}

// --- test helpers ----------------------------------------------------------

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

// decodeDataValue finds `  "<key>": "<base64>"` in a rendered secret (the module quotes every
// data key and value) and returns the decoded plaintext. Fails the test if the key is absent or not valid base64.
func decodeDataValue(t *testing.T, manifest []byte, key string) string {
	t.Helper()
	prefix := []byte("  \"" + key + "\": \"")
	for _, line := range bytes.Split(manifest, []byte("\n")) {
		if bytes.HasPrefix(line, prefix) {
			raw := bytes.TrimSuffix(bytes.TrimPrefix(line, prefix), []byte("\""))
			dec, err := base64.StdEncoding.DecodeString(string(raw))
			if err != nil {
				t.Fatalf("data[%s] is not valid base64: %v", key, err)
			}
			return string(dec)
		}
	}
	t.Fatalf("data key %q not found in manifest:\n%s", key, manifest)
	return ""
}

// TestAdminSecretCarriesThePSKOnlyWhenSet pins the k8s half of the PSK asymmetry from the
// Secret's side. The key rides in the SAME Secret as the credentials -- the CR points at it
// through a separate field, so one object serves both -- and under the CRD's own spelling,
// not ours. An unset key must add no entry at all: an empty preshared_auth_key would be a
// key the operator honours and the group then fails to form on.
func TestAdminSecretCarriesThePSKOnlyWhenSet(t *testing.T) {
	cfg := loadK8s(t)
	cfg.Redundancy.PSK = "UNIQUE-PSK-VALUE"
	got, err := AdminSecret(cfg)
	if err != nil {
		t.Fatalf("AdminSecret: %v", err)
	}
	if dec := decodeDataValue(t, got, pskSecretKey); dec != "UNIQUE-PSK-VALUE" {
		t.Errorf("%s decodes to %q, want the configured key", pskSecretKey, dec)
	}

	cfg.Redundancy.PSK = ""
	got, err = AdminSecret(cfg)
	if err != nil {
		t.Fatalf("AdminSecret without a psk: %v", err)
	}
	if bytes.Contains(got, []byte(pskSecretKey)) {
		t.Errorf("no psk configured, so the entry must be absent rather than empty: %s", got)
	}
	// The credentials are unaffected either way -- the psk is additive.
	if dec := decodeDataValue(t, got, "username_admin_password"); dec != "CHANGE-ME-admin" {
		t.Errorf("admin password decodes to %q", dec)
	}
}

// Naming a TLS Secret and supplying the files it is built from are separate decisions.
// These pin what follows from the second one being absent: the CR still references the
// Secret by name, but nothing here builds it, reads a certificate, or removes it.

// TestGenSecretsSkipsATLSSecretItDoesNotOwn is the fix for a real failure: an env file
// naming an existing Secret and supplying no cert/key made `broker generate` read
// certs/tls.crt -- an invented path -- and fail on a file the operator never mentioned.
func TestGenSecretsSkipsATLSSecretItDoesNotOwn(t *testing.T) {
	cfg := loadK8s(t)
	cfg.K8s.Secrets.TLS.Existing = "byo-tls-secret"
	cfg.TLS.Cert, cfg.TLS.CertKey = "", ""

	got, err := GenSecrets(cfg)
	if err != nil {
		t.Fatalf("an existing Secret needs no files, so this must not fail: %v", err)
	}
	if bytes.Contains(got, []byte("kubernetes.io/tls")) {
		t.Errorf("no TLS Secret may be built when the env file supplies no cert/key:\n%s", got)
	}
	// The credentials Secret is unaffected -- this narrows one document, not the stream.
	if !bytes.Contains(got, []byte("username_admin_password")) {
		t.Errorf("the admin Secret must still be rendered:\n%s", got)
	}
}

// TestGenSecretsBuildsATLSSecretItOwns is the other arm: with the pair supplied the
// Secret is rendered, under the derived name, and the old tlsServerSecret key is read and
// ignored.
func TestGenSecretsBuildsATLSSecretItOwns(t *testing.T) {
	cfg := loadK8s(t)
	dir := t.TempDir()
	cfg.K8s.TLSServerSecret = "stale-tls"
	cfg.TLS.Cert = writeTempPEM(t, dir, "tls.crt", "CERTIFICATE")
	cfg.TLS.CertKey = writeTempPEM(t, dir, "tls.key", "PRIVATE KEY")

	got, err := GenSecrets(cfg)
	if err != nil {
		t.Fatalf("GenSecrets: %v", err)
	}
	for _, want := range []string{"kubernetes.io/tls", "name: \"dev-broker-tls\"\n"} {
		if !bytes.Contains(got, []byte(want)) {
			t.Errorf("the built TLS Secret is missing %q:\n%s", want, got)
		}
	}
	if bytes.Contains(got, []byte("stale-tls")) {
		t.Errorf("the old kubernetes.tlsServerSecret key must be ignored:\n%s", got)
	}
}

// TestGenSecretsBuildsATLSSecretUnderTheDerivedName: with the pair supplied the Secret is
// built under <kubernetes.name>-tls -- the same name the CR's tls block references
// (render.TestTLSBlockFollowsTheStates), which is the whole point of both reading
// config.Config.TLSServerSecretName.
func TestGenSecretsBuildsATLSSecretUnderTheDerivedName(t *testing.T) {
	cfg := loadK8s(t)
	dir := t.TempDir()
	cfg.TLS.Cert = writeTempPEM(t, dir, "tls.crt", "CERTIFICATE")
	cfg.TLS.CertKey = writeTempPEM(t, dir, "tls.key", "PRIVATE KEY")

	got, err := GenSecrets(cfg)
	if err != nil {
		t.Fatalf("GenSecrets: %v", err)
	}
	for _, want := range []string{"kubernetes.io/tls", "name: \"dev-broker-tls\"\n"} {
		if !bytes.Contains(got, []byte(want)) {
			t.Errorf("the TLS Secret built under the derived name is missing %q:\n%s", want, got)
		}
	}
}

// A pull secret follows the identical rule the TLS Secret above does: keyed on the
// MATERIAL (image.user/image.pass), never on an existing NAME
// (kubernetes.secrets.imagePull.existing).

// TestGenSecretsSkipsAnImagePullSecretItDoesNotOwn is the pull-secret analogue of
// TestGenSecretsSkipsATLSSecretItDoesNotOwn: a configured name with no credentials behind
// it is a Secret the operator created themselves, and GenSecrets must not invent
// credentials to rebuild it -- there are none to invent.
func TestGenSecretsSkipsAnImagePullSecretItDoesNotOwn(t *testing.T) {
	cfg := loadK8s(t) // sample sets image.user/image.pass
	cfg.K8s.Secrets.ImagePull.Existing = "byo-pull"
	cfg.Image.User, cfg.Image.Pass = "", ""

	got, err := GenSecrets(cfg)
	if err != nil {
		t.Fatalf("no credentials needed, so this must not fail: %v", err)
	}
	if bytes.Contains(got, []byte(".dockerconfigjson")) {
		t.Errorf("no pull secret may be built when the env file supplies no credentials:\n%s", got)
	}
	// The credentials Secret is unaffected -- this narrows one document, not the stream.
	if !bytes.Contains(got, []byte("username_admin_password")) {
		t.Errorf("the admin Secret must still be rendered:\n%s", got)
	}
}

// TestGenSecretsBuildsAnImagePullSecretUnderTheDerivedName is the other arm: credentials
// present -- the Secret is rendered under the derived name
// rather than being silently dropped.
func TestGenSecretsBuildsAnImagePullSecretUnderTheDerivedName(t *testing.T) {
	cfg := loadK8s(t)

	got, err := GenSecrets(cfg)
	if err != nil {
		t.Fatalf("GenSecrets: %v", err)
	}
	for _, want := range []string{".dockerconfigjson", "name: \"dev-broker-image-pull\""} {
		if !bytes.Contains(got, []byte(want)) {
			t.Errorf("the built pull Secret is missing %q:\n%s", want, got)
		}
	}
}

// writeTempPEM writes a stub PEM file and returns its path -- enough for the renderers,
// which copy the bytes rather than parsing them.
func writeTempPEM(t *testing.T, dir, name, label string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	body := "-----BEGIN " + label + "-----\nc3R1Yg==\n-----END " + label + "-----\n"
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
	return path
}

// admin.additionalUsers is applied on Kubernetes through a Secret of its own that the CR
// names in spec.extraEnvVarsSecret. These pin the three things that makes true: the Secret
// carries both halves of each user, the credentials Secret does NOT, and the CR references
// it only when there is something to reference.

// TestAdditionalUsersSecretCarriesBothHalves: the access level has to ride the Secret too,
// even though it is not sensitive. extraEnvVarsSecret is the only channel the CRD gives us
// for an environment variable, so a setting that must reach the broker as one has nowhere
// else to go -- unlike the container platforms, which put it in the artifact.
func TestAdditionalUsersSecretCarriesBothHalves(t *testing.T) {
	cfg := loadK8s(t)
	cfg.SEMP.AdditionalUsers = []config.AdditionalUser{
		{Username: "appuser", AccessLevel: "read-only", Password: "UNIQUE-APP-PASSWORD"},
		{Username: "ops_user", AccessLevel: "admin", Password: "UNIQUE-OPS-PASSWORD"},
	}
	got, err := AdditionalUsersSecret(cfg)
	if err != nil {
		t.Fatalf("AdditionalUsersSecret: %v", err)
	}
	for key, want := range map[string]string{
		"username_appuser_globalaccesslevel":  "read-only",
		"username_appuser_password":           "UNIQUE-APP-PASSWORD",
		"username_ops_user_globalaccesslevel": "admin",
		"username_ops_user_password":          "UNIQUE-OPS-PASSWORD",
	} {
		if dec := decodeDataValue(t, got, key); dec != want {
			t.Errorf("%s decodes to %q, want %q", key, dec, want)
		}
	}
	if !bytes.Contains(got, []byte("name: \"dev-broker-additional-users\"")) {
		t.Errorf("the Secret must carry the derived name:\n%s", got)
	}
	// Values are base64 in the data block, so the plaintext must not appear anywhere.
	for _, secret := range []string{"UNIQUE-APP-PASSWORD", "UNIQUE-OPS-PASSWORD"} {
		if bytes.Contains(got, []byte(secret)) {
			t.Errorf("the Secret carries %q in plaintext:\n%s", secret, got)
		}
	}
}

// TestAdditionalUsersSecretIsAbsentWithNoUsers: nil, not an empty Secret. An empty one
// would be an object to create, name and clean up for nothing, and the CR omits
// extraEnvVarsSecret in the same case -- naming a Secret that does not exist fails the pod.
func TestAdditionalUsersSecretIsAbsentWithNoUsers(t *testing.T) {
	got, err := AdditionalUsersSecret(loadK8s(t))
	if err != nil {
		t.Fatalf("AdditionalUsersSecret: %v", err)
	}
	if got != nil {
		t.Errorf("no users configured, so there is no Secret to build:\n%s", got)
	}
}

// TestAdditionalUsersStayOutOfTheCredentialsSecret is the property the split exists for,
// and it is not tidiness. extraEnvVarsSecret is projected with envFrom, which turns EVERY
// key of the named Secret into an environment variable: if these users lived in the
// credentials Secret, pointing the CR at it would put the ADMIN and MONITOR passwords in the
// pod environment to get the extra users in.
func TestAdditionalUsersStayOutOfTheCredentialsSecret(t *testing.T) {
	cfg := loadK8s(t)
	cfg.SEMP.AdditionalUsers = []config.AdditionalUser{
		{Username: "appuser", AccessLevel: "read-only", Password: "UNIQUE-APP-PASSWORD"},
	}
	admin, err := AdminSecret(cfg)
	if err != nil {
		t.Fatalf("AdminSecret: %v", err)
	}
	for _, absent := range []string{"username_appuser_password", "username_appuser_globalaccesslevel", "UNIQUE-APP-PASSWORD"} {
		if bytes.Contains(admin, []byte(absent)) {
			t.Errorf("the credentials Secret must not carry %q -- envFrom would export it:\n%s", absent, admin)
		}
	}
	users, err := AdditionalUsersSecret(cfg)
	if err != nil {
		t.Fatalf("AdditionalUsersSecret: %v", err)
	}
	for _, absent := range []string{"username_admin_password", "username_monitor_password"} {
		if bytes.Contains(users, []byte(absent)) {
			t.Errorf("the additional-users Secret must not carry %q -- envFrom would export it:\n%s", absent, users)
		}
	}
}

// TestGenSecretsIncludesTheAdditionalUsers: the stream `broker deploy` applies and
// `broker generate` prints carries the Secret, and omits it when there are no users.
func TestGenSecretsIncludesTheAdditionalUsers(t *testing.T) {
	cfg := loadK8s(t)
	cfg.SEMP.AdditionalUsers = []config.AdditionalUser{
		{Username: "appuser", AccessLevel: "read-only", Password: "app-pass"},
	}
	with, err := GenSecrets(cfg)
	if err != nil {
		t.Fatalf("GenSecrets: %v", err)
	}
	if !bytes.Contains(with, []byte("dev-broker-additional-users")) {
		t.Errorf("the apply stream is missing the additional-users Secret:\n%s", with)
	}

	cfg.SEMP.AdditionalUsers = nil
	without, err := GenSecrets(cfg)
	if err != nil {
		t.Fatalf("GenSecrets: %v", err)
	}
	if bytes.Contains(without, []byte("additional-users")) {
		t.Errorf("no users configured, so no Secret in the stream:\n%s", without)
	}
}

// TestAdditionalUsersSecretRefusesAnEmptyPassword covers the guard's own branch. It is
// defensive rather than everyday: config.Validate already refuses an empty
// additionalUsers password at load, so reaching this needs a Config built in code -- which
// is exactly what the executors are handed, and the same reason AdminSecret keeps its own
// empty-password check.
func TestAdditionalUsersSecretRefusesAnEmptyPassword(t *testing.T) {
	cfg := loadK8s(t)
	cfg.SEMP.AdditionalUsers = []config.AdditionalUser{
		{Username: "appuser", AccessLevel: "read-only", Password: ""},
	}
	_, err := AdditionalUsersSecret(cfg)
	if err == nil {
		t.Fatal("a user with no password must not become a Secret entry")
	}
	if !strings.Contains(err.Error(), "appuser") {
		t.Errorf("error %q should name the user, so the fix is readable off it", err)
	}
}

// TestTLSSecretStartsEachCAOnANewLine: tls.crt chains the certificate and every tls.cas
// file, and a file whose last line had no trailing newline used to glue the next file's
// -----BEGIN onto its own -----END, so the chain stopped decoding at that point. Each
// file now starts on a line of its own (broker.JoinPEM): both blocks decode, and the key
// is carried exactly as it was read.
func TestTLSSecretStartsEachCAOnANewLine(t *testing.T) {
	dir := t.TempDir()
	crt, key, ca := filepath.Join(dir, "tls.crt"), filepath.Join(dir, "tls.key"), filepath.Join(dir, "ca.crt")
	const keyBody = "-----BEGIN PRIVATE KEY-----\nc3R1Yg==\n-----END PRIVATE KEY-----"
	writeFile(t, crt, "-----BEGIN CERTIFICATE-----\nc3R1Yg==\n-----END CERTIFICATE-----")
	writeFile(t, key, keyBody)
	writeFile(t, ca, "-----BEGIN CERTIFICATE-----\nc3R1Yg==\n-----END CERTIFICATE-----")
	cfg := haCfg()
	cfg.TLS.Cert, cfg.TLS.CertKey, cfg.TLS.CAs = crt, key, []string{ca}

	gotKey, gotCrt, err := readTLSMaterial(cfg)
	if err != nil {
		t.Fatalf("readTLSMaterial: %v", err)
	}
	if string(gotKey) != keyBody {
		t.Errorf("tls.key must be the key file unchanged, got %q", gotKey)
	}
	blocks := 0
	for rest := gotCrt; ; {
		b, r := pem.Decode(rest)
		if b == nil {
			break
		}
		blocks++
		rest = r
	}
	if blocks != 2 {
		t.Errorf("tls.crt decodes to %d PEM block(s), want 2 (the certificate, then the CA):\n%s", blocks, gotCrt)
	}
}

// TestTLSSecretCarriesItsDigest pins what a redeploy compares against: the TLS Secret
// carries render.CertDigestLabel as a quoted ANNOTATION (a label value stops at 63
// characters, and the hex digest is 64) holding the sha256 of the key and the chain
// tls.crt holds -- so a renewed CA changes it as surely as a renewed certificate.
func TestTLSSecretCarriesItsDigest(t *testing.T) {
	dir := t.TempDir()
	crt, key, ca := filepath.Join(dir, "tls.crt"), filepath.Join(dir, "tls.key"), filepath.Join(dir, "ca.crt")
	writeFile(t, crt, "CERT\n")
	writeFile(t, key, "KEY\n")
	writeFile(t, ca, "CA\n")
	cfg := haCfg()
	cfg.TLS.Cert, cfg.TLS.CertKey = crt, key

	manifest, err := TLSSecret(cfg)
	if err != nil {
		t.Fatalf("TLSSecret: %v", err)
	}
	digest := tlsDigest([]byte("KEY\n"), []byte("CERT\n"))
	if len(digest) != 64 {
		t.Fatalf("digest %q is not a hex sha256", digest)
	}
	want := "\n    \"" + render.CertDigestLabel + "\": \"" + digest + "\"\n"
	if !strings.Contains(string(manifest), want) {
		t.Errorf("the TLS Secret must carry its digest annotation (%q):\n%s", want, manifest)
	}

	cfg.TLS.CAs = []string{ca}
	withCA, err := TLSSecret(cfg)
	if err != nil {
		t.Fatalf("TLSSecret: %v", err)
	}
	if strings.Contains(string(withCA), digest) {
		t.Error("adding a CA to the chain must change the digest")
	}
}

// TestSecretBuildersReturnTheModulesProblems: a Secret the shared module refuses (here a
// missing namespace) is an error that names the Secret and carries no secret value.
func TestSecretBuildersReturnTheModulesProblems(t *testing.T) {
	cfg := adminCfg()
	cfg.SEMP.AdminPass = "UNIQUE-REFUSED-PASS"
	cfg.K8s.Namespace = ""
	got, err := AdminSecret(cfg)
	if err == nil || got != nil || !strings.Contains(err.Error(), "admin Secret cannot be written") {
		t.Fatalf("want the module's problems for the admin Secret, got %q, %v", got, err)
	}
	if strings.Contains(err.Error(), "UNIQUE-REFUSED-PASS") {
		t.Errorf("the error must not carry the password: %v", err)
	}
}
