package container

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/hafio/go-deploy-utility/containercli"
	"github.com/hafio/go-deploy-utility/runner/runnertest"

	"github.com/hafio/go-deploy-utility/output"
	"solace/internal/config"
	"solace/internal/render"
)

// The server certificate is the one secret whose bytes are not in the env file, so
// it is the only one this package has to READ. These tests cover that read, the
// preview that keeps a dry-run possible before the files exist, podman's store entry
// and its change label, and the clean-up of the host file earlier builds wrote.

// certFixture points cfg at a real key and certificate on disk and returns the bundle
// the tool should produce: the key first, then the certificate.
func certFixture(t *testing.T, cfg *config.Config) string {
	t.Helper()
	dir := t.TempDir()
	key := filepath.Join(dir, "tls.key")
	crt := filepath.Join(dir, "tls.crt")
	const keyPEM = "-----BEGIN PRIVATE KEY-----\nKEYBYTES\n-----END PRIVATE KEY-----\n"
	const crtPEM = "-----BEGIN CERTIFICATE-----\nCERTBYTES\n-----END CERTIFICATE-----\n"
	if err := os.WriteFile(key, []byte(keyPEM), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(crt, []byte(crtPEM), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg.TLS.CertKey, cfg.TLS.Cert = key, crt
	return keyPEM + crtPEM
}

// TestResolveSecretValuesBuildsTheBundle covers the read itself: the value the
// resolver produces must be exactly what broker.ServerCertBundle would build, key
// before certificate, and every credential secret must be left alone.
func TestResolveSecretValuesBuildsTheBundle(t *testing.T) {
	cfg := ctrCfg(config.Docker, "true")
	want := certFixture(t, cfg)

	secrets, err := ResolveSecretValues(cfg, config.Docker, false)
	if err != nil {
		t.Fatalf("ResolveSecretValues: %v", err)
	}
	var found bool
	for _, s := range secrets {
		if len(s.SourceFiles) == 0 {
			continue
		}
		found = true
		if s.Value != want {
			t.Errorf("bundle = %q, want the key then the certificate (%q)", s.Value, want)
		}
	}
	if !found {
		t.Fatal("no file-backed secret was resolved; the certificate should be one on docker")
	}
	// Credential values must be exactly what the config holds -- unchanged, not
	// merely non-empty. An empty pre-shared key is legitimate before
	// `prepare host` has generated one, so "non-empty" would be the wrong assertion
	// and would fail for a reason that has nothing to do with the certificate.
	before := render.ContainerSecrets(cfg, config.Docker)
	for i, s := range secrets {
		if len(s.SourceFiles) > 0 {
			continue
		}
		if s.Value != before[i].Value {
			t.Errorf("credential secret %q value changed from %q to %q", s.Name, before[i].Value, s.Value)
		}
	}
}

// TestResolveSecretValuesPreviewReadsNothing is the property that keeps a dry-run
// usable before the certificate exists on this host. compose() runs on six verbs, so
// without it a preview of any of them would fail on a missing file -- exactly the
// previewability prepareSecrets already protects for the pre-shared key.
func TestResolveSecretValuesPreviewReadsNothing(t *testing.T) {
	cfg := ctrCfg(config.Docker, "false")
	// Paths that do not exist: a read would fail, a preview must not attempt one.
	cfg.TLS.CertKey = filepath.Join(t.TempDir(), "absent.key")
	cfg.TLS.Cert = filepath.Join(t.TempDir(), "absent.crt")

	secrets, err := ResolveSecretValues(cfg, config.Docker, true)
	if err != nil {
		t.Fatalf("a preview must not read the certificate: %v", err)
	}
	var checked bool
	for _, s := range secrets {
		if len(s.SourceFiles) == 0 {
			continue
		}
		checked = true
		// Non-empty on purpose: the entry must survive so the child environment keeps
		// one variable per secret, which is a deliberate invariant elsewhere.
		if s.Value == "" {
			t.Error("a previewed file-backed secret must keep a placeholder value, not an empty one")
		}
		if strings.Contains(s.Value, "PRIVATE KEY") {
			t.Error("a preview must not contain real key material")
		}
	}
	if !checked {
		t.Fatal("no file-backed secret present to preview")
	}
}

// TestResolveSecretValuesNamesTheUnreadableFile pins the error's usefulness: it has
// to name the file, the secret and the env-file key, because this failure now reaches
// the operator from six different verbs.
func TestResolveSecretValuesNamesTheUnreadableFile(t *testing.T) {
	cfg := ctrCfg(config.Docker, "false")
	certFixture(t, cfg)
	missing := filepath.Join(t.TempDir(), "gone.crt")
	cfg.TLS.Cert = missing

	_, err := ResolveSecretValues(cfg, config.Docker, false)
	if err == nil {
		t.Fatal("an unreadable certificate must fail loud")
	}
	for _, want := range []string{"gone.crt", "tls.cert"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q must mention %q", err, want)
		}
	}
}

// TestResolveSecretValuesRefusesAKeyBearingCert covers the already-built refusal from
// its NEW call sites. A tls.cert that already contains its private key would produce
// a bundle carrying the key twice, and after this change that refusal fires from
// inside compose() on docker and from the bundle write on podman.
func TestResolveSecretValuesRefusesAKeyBearingCert(t *testing.T) {
	cfg := ctrCfg(config.Docker, "false")
	certFixture(t, cfg)
	chained := filepath.Join(t.TempDir(), "chained.pem")
	body := "-----BEGIN PRIVATE KEY-----\nK\n-----END PRIVATE KEY-----\n" +
		"-----BEGIN CERTIFICATE-----\nC\n-----END CERTIFICATE-----\n"
	if err := os.WriteFile(chained, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg.TLS.Cert = chained
	if _, err := ResolveSecretValues(cfg, config.Docker, false); err == nil {
		t.Error("a cert file that already carries its key must be refused: the bundle would hold the key twice")
	}
}

// TestPodmanResolvesTheBundle: podman resolves the certificate exactly like docker
// does -- one file-backed secret whose value is the key then the certificate -- since
// both engines now deliver it as a secret. A podman list without it would leave the
// broker with no certificate.
func TestPodmanResolvesTheBundle(t *testing.T) {
	cfg := ctrCfg(config.Podman, "true")
	want := certFixture(t, cfg)
	secrets, err := ResolveSecretValues(cfg, config.Podman, false)
	if err != nil {
		t.Fatalf("ResolveSecretValues: %v", err)
	}
	var certs int
	for _, s := range secrets {
		if len(s.SourceFiles) == 0 {
			continue
		}
		certs++
		if s.Name != "sol-pod-tls-servercertificate" {
			t.Errorf("cert secret name = %q, want <container.name>-tls-servercertificate", s.Name)
		}
		if s.Value != want {
			t.Errorf("bundle = %q, want the key then the certificate (%q)", s.Value, want)
		}
	}
	if certs != 1 {
		t.Errorf("podman resolved %d file-backed secrets, want exactly 1", certs)
	}
}

// TestDeployDockerPassesTheBundleAsEnvNotArgv covers the docker delivery end to end:
// the bundle reaches the compose child through its environment, and never through an
// argument vector or the compose file on stdin.
func TestDeployDockerPassesTheBundleAsEnvNotArgv(t *testing.T) {
	cfg := ctrCfg(config.Docker, "false")
	want := certFixture(t, cfg)

	m, rr, _ := newCapMgr(cfg, config.Docker)
	if err := m.Deploy(context.Background(), config.Primary); err != nil {
		t.Fatalf("Deploy: %v", err)
	}
	var sawBundle bool
	for _, c := range rr.Calls() {
		for _, e := range c.Env {
			if strings.Contains(e, want) {
				sawBundle = true
			}
		}
		for _, a := range c.Args() {
			if strings.Contains(a, "PRIVATE KEY") {
				t.Errorf("the bundle reached an argv: %v", c.Args())
			}
		}
	}
	if !sawBundle {
		t.Error("the compose child's environment must carry the bundle")
	}
	up := composeUp(t, rr)
	// Nothing of it is on stdin beside the compose file, which is the property the
	// secret channel buys on docker.
	if strings.Contains(string(up.Stdin), "PRIVATE KEY") {
		t.Error("the compose file must reference the secret, not carry the key")
	}
	// The digest covers the bundle, so a renewed certificate changes it: that is the
	// whole of docker's certificate change detection now.
	if !slices.Contains(up.Env, render.DeployDigestEnvVar+"="+deployDigest(t, cfg)) {
		t.Errorf("the deploy digest must cover the certificate and be in the child's environment:\n%v", maskedKeys(up.Env))
	}
	renewed := ctrCfg(config.Docker, "false")
	certFixture(t, renewed)
	if err := os.WriteFile(renewed.TLS.Cert, []byte("-----BEGIN CERTIFICATE-----\nRENEWED\n-----END CERTIFICATE-----\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if deployDigest(t, renewed) == deployDigest(t, cfg) {
		t.Error("a renewed certificate must change the deploy digest")
	}
}

// TestTeardownVerbsDoNotReadTheCertificate covers the operator's decision that a
// moved certificate must not block recovery. compose needs every declared secret to
// be DEFINED for down, but never reads it -- only `up` does -- and stop and restart
// act on the container by name, so those verbs must keep working when the file is gone.
func TestTeardownVerbsDoNotReadTheCertificate(t *testing.T) {
	cfg := ctrCfg(config.Docker, "false")
	certFixture(t, cfg)
	// The certificate moves away after deploy, which is the real-world case.
	cfg.TLS.Cert = filepath.Join(t.TempDir(), "moved.crt")

	for _, tc := range []struct {
		name string
		run  func(*Manager) error
	}{
		{"delete", func(m *Manager) error { return m.Delete(context.Background(), false) }},
		{"stop", func(m *Manager) error { return m.Stop(context.Background()) }},
		{"restart", func(m *Manager) error { return m.Restart(context.Background()) }},
	} {
		m, _, _ := newCapMgr(cfg, config.Docker)
		if err := tc.run(m); err != nil {
			t.Errorf("%s must not need the certificate's contents (only `up` does), got: %v", tc.name, err)
		}
	}

	// Deploy, which does need them, must still fail loud and name the file.
	m, _, _ := newCapMgr(cfg, config.Docker)
	err := m.Deploy(context.Background(), config.Primary)
	if err == nil {
		t.Fatal("deploy must fail on an unreadable certificate")
	}
	if !strings.Contains(err.Error(), "moved.crt") {
		t.Errorf("deploy error %q must name the file", err)
	}
}

// TestDeployDockerFailsBeforeAskingOrRunningAnything pins "nothing happened" on the
// docker side. The certificate is read in prepareSecrets, before anything is asked or
// compose is run, so a bad certificate leaves no container touched.
func TestDeployDockerFailsBeforeAskingOrRunningAnything(t *testing.T) {
	cfg := ctrCfg(config.Docker, "false")
	certFixture(t, cfg)
	cfg.TLS.Cert = filepath.Join(t.TempDir(), "absent.crt")

	m, rr, _ := newCapMgr(cfg, config.Docker)
	m.Confirm = neverAsk(t)
	if err := m.Deploy(context.Background(), config.Primary); err == nil {
		t.Fatal("Deploy must fail on an unreadable certificate")
	}
	for _, c := range rr.Calls() {
		if slices.Contains(c.Args(), "compose") || slices.Contains(c.Args(), "ps") {
			t.Errorf("nothing may be probed or run once the certificate cannot be read: %s %v", c.Name(), c.Args())
		}
	}
}

// TestDeployDockerReReadsTheCertificate: the child environment is built from a second
// read of the bundle, and a certificate that goes missing between the two is an error
// naming the file, not an empty value. prepareSecrets cannot see it, so this reaches
// deployDocker directly.
func TestDeployDockerReReadsTheCertificate(t *testing.T) {
	cfg := ctrCfg(config.Docker, "false")
	certFixture(t, cfg)
	cfg.TLS.Cert = filepath.Join(t.TempDir(), "gone.crt")
	m, rr, _ := newCapMgr(cfg, config.Docker)
	err := m.deployDocker(context.Background(), cfg.ResolveNode(config.Primary))
	if err == nil || !strings.Contains(err.Error(), "gone.crt") {
		t.Fatalf("err = %v, want a failure naming the unreadable file", err)
	}
	if len(rr.Calls()) != 0 {
		t.Errorf("nothing may run once the certificate cannot be read: %+v", rr.Calls())
	}
}

// certCreate returns the captured `secret create` call for the certificate secret.
func certCreate(rr *runnertest.Fake, name string) (runnertest.Call, bool) {
	for _, c := range rr.Calls() {
		if viaRunInput(c) && slices.Contains(c.Args(), "create") && slices.Contains(c.Args(), name) {
			return c, true
		}
	}
	return runnertest.Call{}, false
}

// TestDeployPodmanLoadsTheBundleIntoTheStore covers podman's whole delivery: the
// bundle goes into podman's secret store on stdin with no label, the
// unit mounts it from there, and nothing lands on the host beside the unit.
func TestDeployPodmanLoadsTheBundleIntoTheStore(t *testing.T) {
	cfg := ctrCfg(config.Podman, "false")
	want := certFixture(t, cfg)
	cfg.Podman.QuadletDir = t.TempDir()

	m, rr, _ := newCapMgr(cfg, config.Podman)
	m.Geteuid = func() int { return -1 }
	if err := m.Deploy(context.Background(), config.Primary); err != nil {
		t.Fatalf("Deploy: %v", err)
	}

	const name = "sol-pod-tls-servercertificate"
	c, ok := certCreate(rr, name)
	if !ok {
		t.Fatalf("no `secret create` for %s:\n%+v", name, rr.Calls())
	}
	if string(c.Stdin) != want {
		t.Errorf("the secret's stdin = %q, want the key then the certificate", string(c.Stdin))
	}
	wantArgs := secretCreateArgs(name, false)
	if !slices.Equal(c.Args(), wantArgs) {
		t.Errorf("create argv = %v, want %v", c.Args(), wantArgs)
	}
	// Below 4.7 (no version answer here) nothing is read back, so nothing is compared:
	// the rm that makes the pair idempotent comes before the create.
	rm := callIndex(rr, "podman", []string{"secret", "rm", "--ignore", name})
	create := callIndex(rr, "podman", wantArgs)
	if rm < 0 || create < rm {
		t.Errorf("want the rm (%d) before the create (%d):\n%+v", rm, create, rr.Calls())
	}
	if hasCall(rr, "podman", secretDataArgs(name)) {
		t.Errorf("a podman below 4.7 has no --showsecret, so it must not be asked:\n%+v", rr.Calls())
	}
	for _, call := range rr.Calls() {
		for _, a := range call.Args() {
			if strings.Contains(a, "PRIVATE KEY") {
				t.Errorf("the bundle reached an argv: %v", call.Args())
			}
		}
	}

	unit, err := os.ReadFile(filepath.Join(cfg.Podman.QuadletDir, cfg.Podman.Name+".container"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(unit), "Secret="+name+",type=mount,target=/mnt/certs/server/tls.pem\n") {
		t.Errorf("the unit must mount the certificate from the store:\n%s", unit)
	}
	if strings.Contains(string(unit), "PRIVATE KEY") {
		t.Error("the unit must reference the secret, not carry it")
	}
	if entries, err := os.ReadDir(cfg.Podman.QuadletDir); err != nil || len(entries) != 1 {
		t.Errorf("the unit is the one file a deploy writes to the host: %v %v", entries, err)
	}
}

// TestDeployPodmanReplacesTheBundleOnPodman47: with `secret create --replace` available
// the bundle is written by one create alone, with no rm and no label, and the stored value
// is read back first so an unchanged certificate is left in place.
func TestDeployPodmanReplacesTheBundleOnPodman47(t *testing.T) {
	cfg := ctrCfg(config.Podman, "false")
	want := certFixture(t, cfg)
	cfg.Podman.QuadletDir = t.TempDir()

	m, rr, _ := newCapMgr(cfg, config.Podman)
	m.Geteuid = func() int { return -1 }
	versionAnswer(rr, "5.2.0\n")
	if err := m.Deploy(context.Background(), config.Primary); err != nil {
		t.Fatalf("Deploy: %v", err)
	}

	const name = "sol-pod-tls-servercertificate"
	c, ok := certCreate(rr, name)
	if !ok {
		t.Fatalf("no `secret create` for %s:\n%+v", name, rr.Calls())
	}
	wantArgs := secretCreateArgs(name, true)
	if !slices.Equal(c.Args(), wantArgs) {
		t.Errorf("create argv = %v, want %v", c.Args(), wantArgs)
	}
	if string(c.Stdin) != want {
		t.Errorf("the secret's stdin = %q, want the key then the certificate", string(c.Stdin))
	}
	for _, other := range []string{name, "sol-pod-admin-password"} {
		if hasCall(rr, "podman", []string{"secret", "rm", "--ignore", other}) {
			t.Errorf("--replace makes the rm unnecessary, but %s was removed:\n%+v", other, rr.Calls())
		}
	}
}

// TestDeployPodmanFailsBeforeWritingAnythingOnABadCert is podman's half of the
// "nothing happened" property: the bundle is read before the store is touched, so a
// failure loads no secret, leaves no unit and issues no systemctl call.
func TestDeployPodmanFailsBeforeWritingAnythingOnABadCert(t *testing.T) {
	cfg := ctrCfg(config.Podman, "false")
	certFixture(t, cfg)
	cfg.TLS.Cert = filepath.Join(t.TempDir(), "absent.crt")
	cfg.Podman.QuadletDir = t.TempDir()

	m, rr, _ := newCapMgr(cfg, config.Podman)
	m.Geteuid = func() int { return -1 }
	if err := m.Deploy(context.Background(), config.Primary); err == nil {
		t.Fatal("Deploy must fail when the certificate cannot be read")
	}
	unit := filepath.Join(cfg.Podman.QuadletDir, cfg.Podman.Name+".container")
	if _, err := os.Stat(unit); !os.IsNotExist(err) {
		t.Error("no quadlet unit may be written when the certificate cannot be read")
	}
	for _, c := range rr.Calls() {
		joined := strings.Join(c.Args(), " ")
		if c.Name() == "systemctl" || strings.Contains(joined, "systemctl") || strings.Contains(joined, "start") {
			t.Errorf("nothing should have been started: %v", c.Args())
		}
		if strings.Contains(joined, "secret create") || strings.Contains(joined, "secret rm") {
			t.Errorf("the store must not be touched before the certificate is read: %v", c.Args())
		}
	}
}

// TestCertSecretLabelDrivesTheRestart is why the store is read back. The unit names the
// secret rather than its value, so a renewed certificate leaves the unit byte-identical;
// comparing the stored bundle with the configured one is the only thing that tells a
// redeploy the running broker is serving a stale certificate. An equal one leaves the
// secret in place and is "unchanged"; a different or absent one, or one that cannot be
// read back, overwrites it and asks to restart. The credentials are compared the same way,
// and an equal one is left alone too.
func TestCertSecretLabelDrivesTheRestart(t *testing.T) {
	const certName = "sol-pod-tls-servercertificate"
	for _, tc := range []struct {
		name      string
		label     func(want string) string
		fail      bool
		wantAsked bool
	}{
		{"same certificate", func(want string) string { return want }, false, false},
		{"renewed certificate", func(string) string { return "an older bundle" }, false, true},
		{"nothing stored yet", func(string) string { return "" }, false, true},
		{"read-back fails", func(want string) string { return want }, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := ctrCfg(config.Podman, "false")
			want := certFixture(t, cfg)
			cfg.Podman.QuadletDir = t.TempDir()
			// The unit is already current, so the label is the only possible trigger.
			unit := filepath.Join(cfg.Podman.QuadletDir, cfg.Podman.Name+".container")
			if err := os.WriteFile(unit, mustQuadlet(t, cfg, cfg.ResolveNode(config.Primary)), 0o600); err != nil {
				t.Fatal(err)
			}
			m, rr, _ := newCapMgr(cfg, config.Podman)
			m.Geteuid = func() int { return -1 }
			podmanHostFrom(rr, mustQuadletDigest(t, cfg, cfg.ResolveNode(config.Primary)), "active", map[string]string{
				certName:                 tc.label(want),
				"sol-pod-admin-password": "secret-pass",
			})
			if tc.fail {
				failOnCall(rr, func(_ string, args []string) bool {
					return slices.Contains(args, "--showsecret") && slices.Contains(args, certName)
				})
			}
			var asked bool
			m.Confirm = func(string) (bool, error) { asked = true; return true, nil }
			if err := m.Deploy(context.Background(), config.Primary); err != nil {
				t.Fatalf("Deploy: %v", err)
			}
			restarted := hasCall(rr, "systemctl", withUser(cfg, "restart", cfg.Podman.Name+".service"))
			if asked != tc.wantAsked || restarted != tc.wantAsked {
				t.Errorf("asked=%t restarted=%t, want both %t:\n%+v", asked, restarted, tc.wantAsked, rr.Calls())
			}
			_, created := certCreate(rr, certName)
			if created != tc.wantAsked {
				t.Errorf("overwrote the certificate secret = %t, want %t:\n%+v", created, tc.wantAsked, rr.Calls())
			}
			// The password's stored value matched, so it is left in the store whatever the
			// certificate did.
			if wroteSecret(rr, "sol-pod-admin-password") {
				t.Errorf("an unchanged credential must not be reloaded:\n%+v", rr.Calls())
			}
		})
	}
}

// TestDockerCertRenewalDrivesTheRecreate is the docker counterpart. Compose keeps no
// secret object to label, so the deploy digest (the file and every value, the bundle
// included) rides the container as a label, filled from the compose child's environment;
// a redeploy reads it back from the running container. An equal label is "unchanged" and
// asks nothing; a different or missing one -- a renewed certificate, a container an
// earlier build created -- or an inspect that cannot answer asks before `up -d` recreates.
func TestDockerCertRenewalDrivesTheRecreate(t *testing.T) {
	for _, tc := range []struct {
		name      string
		label     func(t *testing.T, cfg *config.Config) string
		fail      bool
		wantAsked bool
	}{
		{"same certificate", func(t *testing.T, cfg *config.Config) string { return deployDigest(t, cfg) }, false, false},
		{"renewed certificate", func(t *testing.T, cfg *config.Config) string {
			// The container was created from the certificate as it WAS: take the digest,
			// then renew the files the deploy now reads.
			label := deployDigest(t, cfg)
			if err := os.WriteFile(cfg.TLS.Cert,
				[]byte("-----BEGIN CERTIFICATE-----\nRENEWED\n-----END CERTIFICATE-----\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			return label
		}, false, true},
		{"no label yet", func(*testing.T, *config.Config) string { return "" }, false, true},
		{"inspect fails", func(*testing.T, *config.Config) string { return "" }, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := ctrCfg(config.Docker, "false")
			certFixture(t, cfg)
			label := tc.label(t, cfg)
			m, rr, _ := newCapMgr(cfg, config.Docker)
			dockerHost(rr, true, label)
			if tc.fail {
				failOnCall(rr, func(_ string, args []string) bool { return slices.Contains(args, "inspect") })
			}
			var asked bool
			m.Confirm = func(string) (bool, error) { asked = true; return true, nil }
			if err := m.Deploy(context.Background(), config.Primary); err != nil {
				t.Fatalf("Deploy: %v", err)
			}
			if asked != tc.wantAsked {
				t.Errorf("asked=%t, want %t:\n%+v", asked, tc.wantAsked, rr.Calls())
			}
			// Either way compose is left to decide: a plain `up -d`.
			if up := composeUp(t, rr); !slices.Equal(up.Args(), composeUpArgs()) {
				t.Errorf("up argv = %v, want a plain `up -d`", up.Args())
			}
		})
	}
}

// TestUpdateServerCertSecretPersistsWithoutRestarting is the store half of `broker
// configure server-certs`, which never restarts anything. Podman overwrites only the
// certificate secret, under the deploy rule (a matching stored value leaves it, a different
// or missing one replaces it), so the next start mounts it; docker keeps no secret
// object and says so; no certificate configured touches nothing.
func TestUpdateServerCertSecretPersistsWithoutRestarting(t *testing.T) {
	const name = "sol-pod-tls-servercertificate"
	for _, tc := range []struct {
		name      string
		label     func(want string) string
		wantWrite bool
	}{
		{"same certificate", func(want string) string { return want }, false},
		{"renewed certificate", func(string) string { return "an older bundle" }, true},
		{"nothing stored yet", func(string) string { return "" }, true},
	} {
		t.Run("podman/"+tc.name, func(t *testing.T) {
			cfg := ctrCfg(config.Podman, "false")
			want := certFixture(t, cfg)
			m, rr, _ := newCapMgr(cfg, config.Podman)
			podmanHost(rr, "active", map[string]string{name: tc.label(want)})
			if err := m.UpdateServerCertSecret(context.Background()); err != nil {
				t.Fatalf("UpdateServerCertSecret: %v", err)
			}
			if _, created := certCreate(rr, name); created != tc.wantWrite {
				t.Errorf("certificate secret written = %t, want %t:\n%+v", created, tc.wantWrite, rr.Calls())
			}
			for _, c := range rr.Calls() {
				joined := strings.Join(c.Args(), " ")
				if strings.Contains(joined, "admin-password") {
					t.Errorf("only the certificate secret may be touched: %v", c.Args())
				}
				if strings.Contains(joined, "restart") || strings.Contains(joined, "start ") {
					t.Errorf("a hot-swap must never restart the broker: %v", c.Args())
				}
			}
		})
	}
	t.Run("docker keeps no store", func(t *testing.T) {
		cfg := ctrCfg(config.Docker, "false")
		certFixture(t, cfg)
		m, rr, buf := newCapMgr(cfg, config.Docker)
		if err := m.UpdateServerCertSecret(context.Background()); err != nil {
			t.Fatalf("UpdateServerCertSecret: %v", err)
		}
		if len(rr.Calls()) != 0 {
			t.Errorf("docker has nothing to update, got %+v", rr.Calls())
		}
		if !strings.Contains(buf.String(), "docker keeps no secret store") {
			t.Errorf("docker should say where its copy lives:\n%s", buf.String())
		}
	})
	t.Run("no certificate configured", func(t *testing.T) {
		m, rr, _ := newCapMgr(ctrCfg(config.Podman, "false"), config.Podman)
		if err := m.UpdateServerCertSecret(context.Background()); err != nil || len(rr.Calls()) != 0 {
			t.Errorf("err=%v calls=%+v, want nothing done", err, rr.Calls())
		}
	})
	// Both failures stop before the store is touched, so the running broker and the
	// stored copy still agree.
	for _, tc := range []struct {
		name, want string
		setup      func(*config.Config, *runnertest.Fake)
	}{
		{"engine unreachable", "info", func(_ *config.Config, rr *runnertest.Fake) {
			failOnCall(rr, func(_ string, args []string) bool { return slices.Contains(args, "info") })
		}},
		{"certificate unreadable", "gone.crt", func(cfg *config.Config, _ *runnertest.Fake) {
			cfg.TLS.Cert = filepath.Join(filepath.Dir(cfg.TLS.Cert), "gone.crt")
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := ctrCfg(config.Podman, "false")
			certFixture(t, cfg)
			m, rr, _ := newCapMgr(cfg, config.Podman)
			tc.setup(cfg, rr)
			err := m.UpdateServerCertSecret(context.Background())
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want a failure naming %q", err, tc.want)
			}
			for _, c := range rr.Calls() {
				if slices.Contains(c.Args(), "secret") {
					t.Errorf("the store must not be touched after a failure: %v", c.Args())
				}
			}
		})
	}
}

// TestCertSecretRemovalFailureIsFatal: the certificate secret holds the private key,
// so failing to remove it fails the teardown instead of warning like any other
// leftover secret -- and every other secret is still attempted first.
func TestCertSecretRemovalFailureIsFatal(t *testing.T) {
	cfg := ctrCfg(config.Podman, "false")
	certFixture(t, cfg)
	cfg.Podman.QuadletDir = t.TempDir()
	const name = "sol-pod-tls-servercertificate"

	m, rr, _ := newCapMgr(cfg, config.Podman)
	m.Geteuid = func() int { return -1 }
	podmanUnit(rr, "loaded")
	capFail(rr, failOn(name))
	err := m.Delete(context.Background(), false)
	if err == nil {
		t.Fatal("a certificate secret that could not be removed must fail the teardown")
	}
	for _, want := range []string{name, "PRIVATE KEY", "podman secret rm " + name} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q must say %q", err, want)
		}
	}
	if !hasCall(rr, "podman", []string{"secret", "rm", "--ignore", "sol-pod-admin-password"}) {
		t.Errorf("the other secrets must still be removed:\n%+v", rr.Calls())
	}
}

// TestDryRunNeedsNoCertificateOnDisk is the previewability guarantee, one level up
// from the pre-shared key's: a preview must work before any certificate exists, show
// the store write, probe nothing and write nothing.
func TestDryRunNeedsNoCertificateOnDisk(t *testing.T) {
	cfg := ctrCfg(config.Podman, "false")
	cfg.Podman.QuadletDir = t.TempDir()
	cfg.TLS.CertKey = filepath.Join(t.TempDir(), "absent.key")
	cfg.TLS.Cert = filepath.Join(t.TempDir(), "absent.crt")

	m, buf := newEchoMgr(cfg, config.Podman)
	if err := m.Deploy(context.Background(), config.Primary); err != nil {
		t.Fatalf("a dry-run must not need the certificate on disk: %v", err)
	}
	out := buf.String()
	if !strings.Contains(out, "sol-pod-tls-servercertificate -  <<<") {
		t.Errorf("the preview should show the certificate's store write:\n%s", out)
	}
	if strings.Contains(out, "PRIVATE KEY") || strings.Contains(out, "secret inspect") {
		t.Errorf("a preview must not print key material or probe the store:\n%s", out)
	}
	if entries, err := os.ReadDir(cfg.Podman.QuadletDir); err != nil || len(entries) != 0 {
		t.Errorf("a dry-run must write nothing: %v %v", entries, err)
	}
}

// TestSecretSummaryNamesTheCertificateSource: the report reads no file, so the
// certificate's value is always empty there and set/MISSING would say MISSING for a
// perfectly good certificate. It names the source keys instead, on both engines --
// tls.cas too once a chain is configured.
func TestSecretSummaryNamesTheCertificateSource(t *testing.T) {
	for _, p := range []config.Platform{config.Docker, config.Podman} {
		cfg := ctrCfg(p, "false")
		certFixture(t, cfg)
		got := secretSummary(p, render.ContainerSecrets(cfg, p))
		name := cfg.ContainerBlock(p).Name + "-tls-servercertificate"
		if !strings.Contains(got, name+"=(from tls.certKey + tls.cert)") {
			t.Errorf("%s: summary %q must name the certificate's sources", p, got)
		}
		if strings.Contains(got, name+"=MISSING") {
			t.Errorf("%s: summary %q reports a configured certificate as MISSING", p, got)
		}
		if !strings.Contains(got, cfg.ContainerBlock(p).Name+"-admin-password=set") {
			t.Errorf("%s: credentials keep set/MISSING: %q", p, got)
		}
		cfg.TLS.CAs = []string{"certs/ca.crt"}
		if got := secretSummary(p, render.ContainerSecrets(cfg, p)); !strings.Contains(got,
			name+"=(from tls.certKey + tls.cert + tls.cas)") {
			t.Errorf("%s: with a chain configured the summary must name tls.cas: %q", p, got)
		}
	}
}

// TestContainerBundleCarriesTheChain: the bundle `broker deploy` hands docker and
// podman is the same one `configure server-certs` loads -- key, certificate, then the
// tls.cas chain -- so both present the same chain, and a renewed CA changes the digest
// label a redeploy compares.
func TestContainerBundleCarriesTheChain(t *testing.T) {
	for _, p := range []config.Platform{config.Docker, config.Podman} {
		cfg := ctrCfg(p, "false")
		want := certFixture(t, cfg)
		ca := filepath.Join(t.TempDir(), "intermediate.crt")
		const caPEM = "-----BEGIN CERTIFICATE-----\nINTERMEDIATE\n-----END CERTIFICATE-----\n"
		if err := os.WriteFile(ca, []byte(caPEM), 0o600); err != nil {
			t.Fatal(err)
		}
		cfg.TLS.CAs = []string{ca}
		secrets, err := ResolveSecretValues(cfg, p, false)
		if err != nil {
			t.Fatalf("%s: ResolveSecretValues: %v", p, err)
		}
		for _, s := range secrets {
			if len(s.SourceFiles) > 0 && s.Value != want+caPEM {
				t.Errorf("%s: bundle = %q, want the key, the certificate, then the chain", p, s.Value)
			}
		}
	}
}

// TestSolaceRowsRefusesAnEngineReturnedNameBackIntoArgv closes the round trip that had
// no check: the names come out of `<runtime> ps` on this host, not from the env file,
// and StatusAll puts each one straight back into an `inspect` argument vector.
//
// The row is still SHOWN -- it is a real container and hiding it would be worse -- but
// its name is not returned, so nothing further runs against it, and the skip is stated
// rather than silent. A missing row would read as "no such container".
func TestSolaceRowsRefusesAnEngineReturnedNameBackIntoArgv(t *testing.T) {
	buf := &bytes.Buffer{}
	sink := output.New(buf)

	const img = "solace/solace-pubsub-standard:latest"
	listed := []containercli.Row{
		{Name: "good-broker", Image: img, Status: "Up 2 hours"},
		{Name: "also.good_1", Image: img, Status: "Up 1 hour"},
		{Name: "bad;name", Image: img, Status: "Up 3 hours"},
		{Name: "-leading-dash", Image: img, Status: "Up 4 hours"},
		{Name: "has space", Image: img, Status: "Up 5 hours"},
		{Name: "$(whoami)", Image: img, Status: "Up 6 hours"},
	}

	got := solaceRows(sink, listed)

	want := []string{"good-broker", "also.good_1"}
	if len(got) != len(want) {
		t.Fatalf("returned names = %v, want only the engine-grammar ones %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("returned name[%d] = %q, want %q", i, got[i], want[i])
		}
	}

	out := buf.String()
	// Every refused row is still visible, and each refusal is stated.
	for _, bad := range []string{"bad;name", "-leading-dash", "has space", "$(whoami)"} {
		if !strings.Contains(out, bad) {
			t.Errorf("the row for %q must still be shown; hiding a real container is worse:\n%s", bad, out)
		}
		if !strings.Contains(out, "not inspected") {
			t.Errorf("the skip must be stated, not silent:\n%s", out)
		}
	}
}

// TestUpdateServerCertSecretFailsWhenTheStoreWriteFails: `configure server-certs` stops, naming
// the config key behind the secret, when podman cannot store it.
func TestUpdateServerCertSecretFailsWhenTheStoreWriteFails(t *testing.T) {
	cfg := ctrCfg(config.Podman, "false")
	certFixture(t, cfg)
	m, rr, _ := newCapMgr(cfg, config.Podman)
	capFail(rr, failOn("create"))
	err := m.UpdateServerCertSecret(context.Background())
	if err == nil || !strings.Contains(err.Error(), "tls.cert") {
		t.Fatalf("err = %v, want a failure naming tls.cert", err)
	}
}

// stalePreviousUnit writes the unit the last deploy left in dir: the one this config
// renders now, with one more Secret= line, so that secret is stale against the new unit.
func stalePreviousUnit(t *testing.T, cfg *config.Config, extra string) {
	t.Helper()
	body := string(mustQuadlet(t, cfg, cfg.ResolveNode(config.Primary)))
	body = strings.Replace(body, "[Container]\n",
		"[Container]\nSecret="+extra+",type=mount,target=/mnt/secrets/gone\n", 1)
	if err := os.WriteFile(filepath.Join(cfg.Podman.QuadletDir, "sol-pod.container"),
		[]byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestDeployPodmanRemovesTheSecretsThePreviousUnitDropped(t *testing.T) {
	cfg := ctrCfg(config.Podman, "false")
	cfg.Podman.QuadletDir = t.TempDir()
	stalePreviousUnit(t, cfg, "sol-pod-old-secret")
	m, rr, buf := newCapMgr(cfg, config.Podman)
	m.Geteuid = func() int { return -1 }
	podmanHost(rr, "inactive", nil)
	if err := m.Deploy(context.Background(), config.Primary); err != nil {
		t.Fatalf("Deploy: %v", err)
	}
	rm := callIndex(rr, "podman", []string{"secret", "rm", "--ignore", "sol-pod-old-secret"})
	create := callIndex(rr, "podman", secretCreateArgs("sol-pod-admin-password", true))
	start := callIndex(rr, "systemctl", withUser(cfg, "start", "sol-pod.service"))
	if rm < 0 || create < 0 || start < 0 || !(create < rm && rm < start) {
		t.Errorf("want create (%d) < stale rm (%d) < start (%d):\n%+v", create, rm, start, rr.Calls())
	}
	if !strings.Contains(buf.String(), "removed stale podman secrets") ||
		!strings.Contains(buf.String(), "sol-pod-old-secret") {
		t.Errorf("progress should name the removed secret:\n%s", buf.String())
	}
}

func TestDeployPodmanRemovesNoSecretOnAFirstDeployOrAnUnchangedSet(t *testing.T) {
	for _, tc := range []string{"first deploy", "unchanged set"} {
		t.Run(tc, func(t *testing.T) {
			cfg := ctrCfg(config.Podman, "false")
			cfg.Podman.QuadletDir = t.TempDir()
			if tc == "unchanged set" {
				if err := os.WriteFile(filepath.Join(cfg.Podman.QuadletDir, "sol-pod.container"),
					mustQuadlet(t, cfg, cfg.ResolveNode(config.Primary)), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			m, rr, buf := newCapMgr(cfg, config.Podman)
			m.Geteuid = func() int { return -1 }
			podmanHost(rr, "inactive", nil)
			if err := m.Deploy(context.Background(), config.Primary); err != nil {
				t.Fatalf("Deploy: %v", err)
			}
			for _, c := range rr.Calls() {
				if c.Name() == "podman" && slices.Contains(c.Args(), "rm") && slices.Contains(c.Args(), "secret") &&
					slices.Contains(c.Args(), "--ignore") && !slices.Contains(c.Args(), "sol-pod-admin-password") {
					t.Errorf("no stale secret to remove, yet ran %v", c.Args())
				}
			}
			if strings.Contains(buf.String(), "removed stale") {
				t.Errorf("nothing was removed, yet progress says so:\n%s", buf.String())
			}
		})
	}
}

func TestDeployPodmanFailsWhenTheStaleSecretCannotBeRemoved(t *testing.T) {
	cfg := ctrCfg(config.Podman, "false")
	cfg.Podman.QuadletDir = t.TempDir()
	stalePreviousUnit(t, cfg, "sol-pod-old-secret")
	m, rr, _ := newCapMgr(cfg, config.Podman)
	m.Geteuid = func() int { return -1 }
	podmanHost(rr, "inactive", nil)
	capFail(rr, failOn("sol-pod-old-secret"))
	err := m.Deploy(context.Background(), config.Primary)
	if err == nil || !strings.Contains(err.Error(), "remove stale podman secrets") ||
		!strings.Contains(err.Error(), "sol-pod-old-secret") {
		t.Fatalf("want an error naming the step and the secret, got %v", err)
	}
	if hasCall(rr, "systemctl", withUser(cfg, "start", "sol-pod.service")) {
		t.Errorf("nothing should be started after the failure:\n%+v", rr.Calls())
	}
}
