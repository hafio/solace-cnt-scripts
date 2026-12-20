package k8s

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/hafio/go-deploy-utility/filetest"
	"github.com/hafio/go-deploy-utility/kube/rbac"
	"github.com/hafio/go-deploy-utility/runner"

	"solace/internal/config"
)

// TestKubeHelpersGuardTheCommand: every helper that builds a kubectl command takes its
// argv from the execution guard, so a refused kubernetes.cli is refused before
// anything runs, whichever helper a step goes through -- including the refusal hint a
// missing namespace gets, which names the command to run.
func TestKubeHelpersGuardTheCommand(t *testing.T) {
	ctx := context.Background()
	refusal := &rbac.RefusedError{Probe: rbac.Probe{Verb: "create", Resource: "namespaces"}, Answer: "no"}
	for _, tc := range []struct {
		name string
		call func(c *Cluster) error
	}{
		{"runKube", func(c *Cluster) error { return c.runKube(ctx, "get", "namespace", "solace") }},
		{"getRaw", func(c *Cluster) error { _, err := c.getRaw(ctx, getRead{what: []string{"pods"}}); return err }},
		{"getJSON", func(c *Cluster) error {
			var v any
			return c.getJSON(ctx, &v, getRead{what: []string{"pods"}})
		}},
		{"apply", func(c *Cluster) error { return c.apply(ctx, []byte("kind: Namespace\n")) }},
		{"deleteManifest", func(c *Cluster) error { return c.deleteManifest(ctx, []byte("kind: Namespace\n"), false) }},
		{"preflight", func(c *Cluster) error { return c.PreflightAll(ctx, rbac.Probe{Verb: "create", Resource: "secrets"}) }},
		{"missingNamespace", func(c *Cluster) error { return c.missingNamespace("solace", refusal) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rr := fakeFrom(replies{})
			c := newCluster(rr)
			c.Cfg.K8s.CLI = "sudo"
			err := tc.call(c)
			var refused *rbac.RefusedError
			if err == nil || errors.As(err, &refused) {
				t.Fatalf("err = %v, want the guard's refusal of the command", err)
			}
			if len(rr.Calls()) != 0 {
				t.Errorf("the guard must stop before anything runs, but %d call(s) ran: %+v", len(rr.Calls()), rr.Calls())
			}
		})
	}
}

// TestCreateNamespaceRefusesANamespaceThatIsNotALabel: Load refuses such a namespace
// first; a Config that skipped Load still gets no manifest, since the Namespace
// document refuses the name before any apply (and the client's namespace read refuses it before it runs).
func TestCreateNamespaceRefusesANamespaceThatIsNotALabel(t *testing.T) {
	rr := fakeFrom(replies{})
	c := newCluster(rr)
	c.Cfg.K8s.Namespace = "Bad_NS"
	if err := c.CreateNamespace(context.Background()); err == nil || !strings.Contains(err.Error(), "Namespace: name: must be a DNS label") {
		t.Fatalf("CreateNamespace = %v, want the module's problem with the namespace name", err)
	}
	// The client refuses the name before the read runs, so the probe is the one call.
	if len(rr.Calls()) != 1 || !isCanI((rr.Calls()[0]).Args()) {
		t.Errorf("calls = %+v, want the probe alone, and no read or apply", rr.Calls())
	}
}

// TestGenBrokerRefusesANamespaceThatIsNotALabel: the generated stream leads with the
// Namespace document, so a name the module refuses for a Namespace yields no stream at all.
func TestGenBrokerRefusesANamespaceThatIsNotALabel(t *testing.T) {
	cfg := haCfg()
	cfg.K8s.Namespace = "Bad_NS"
	if got, err := GenBroker(cfg); err == nil || got != nil || !strings.Contains(err.Error(), "Namespace: name: must be a DNS label") {
		t.Fatalf("GenBroker = %q, %v, want no stream and the module's problem with the namespace name", got, err)
	}
}

// adminCfg is haCfg with the minimum admin field AdminSecret requires (the password,
// which builds dev-broker-admin under the derived name), so
// CreateSecrets/DeleteSecrets tests are hermetic (no dependency on env/sample.yaml).
func adminCfg() *config.Config {
	c := haCfg()
	c.SEMP.AdminPass = "pw"
	return c
}

func TestCreateNamespace(t *testing.T) {
	rr := fakeFrom(replies{})
	c := newCluster(rr)
	if err := c.CreateNamespace(context.Background()); err != nil {
		t.Fatalf("CreateNamespace: %v", err)
	}
	got := rr.Last()
	if !viaRunInput(got) || got.Argv[0] != "kubectl" || !slices.Equal(got.Args(), []string{"apply", "-f", "-"}) {
		t.Fatalf("CreateNamespace argv = %+v, want RunInput kubectl [apply -f -]", got)
	}
	for _, want := range []string{"kind: Namespace", `name: "solace"`, `"app.kubernetes.io/managed-by": "solace-util"`,
		`"deploy.solace.com/instance": "dev-broker"`} {
		if !strings.Contains(string(got.Stdin), want) {
			t.Errorf("CreateNamespace manifest on stdin lacks %q:\n%s", want, string(got.Stdin))
		}
	}
}

// TestCreateNamespaceApplyFails proves a failing apply (RBAC denial, etc.) surfaces
// instead of being silently swallowed. This branch was untestable before replies
// grew runInputErr: RunInput unconditionally returned nil, so no RunInput-backed
// call (apply/deleteStdin) anywhere in the suite could ever be made to fail.
func TestCreateNamespaceApplyFails(t *testing.T) {
	rr := fakeFrom(replies{runInputErr: errFake})
	c := newCluster(rr)
	if err := c.CreateNamespace(context.Background()); err == nil {
		t.Error("CreateNamespace should fail when the apply fails")
	}
}

// TestDeleteNamespace exercises the ordinary path: the delete is issued directly through
// kube.DeleteNamespace, with no probe and no enumeration of the namespace's contents here --
// the gate in internal/cli ran both (NamespaceOccupants, then the delete probe) before the
// question that precedes this call.
func TestDeleteNamespace(t *testing.T) {
	rr := fakeFrom(replies{})
	c := newCluster(rr)
	if err := c.DeleteNamespace(context.Background()); err != nil {
		t.Fatalf("DeleteNamespace: %v", err)
	}
	if len(rr.Calls()) != 1 {
		t.Fatalf("DeleteNamespace made %d calls, want 1 delete and nothing else: %+v", len(rr.Calls()), rr.Calls())
	}
	got := rr.Calls()[0]
	want := []string{"delete", "namespace", "solace", "--ignore-not-found", "--timeout=300s"}
	if !viaRun(got) || got.Argv[0] != "kubectl" || !slices.Equal(got.Args(), want) {
		t.Errorf("DeleteNamespace argv = %+v, want Run kubectl %v", got, want)
	}
}

// TestDeleteNamespaceReturnsAFailedDelete: the delete's failure is returned as it is, for
// the gate to word as a warning -- it is not swallowed here.
func TestDeleteNamespaceReturnsAFailedDelete(t *testing.T) {
	c := newCluster(fakeFrom(replies{runErr: errFake}))
	if err := c.DeleteNamespace(context.Background()); !errors.Is(err, errFake) {
		t.Errorf("DeleteNamespace err = %v, want the runner's failure", err)
	}
}

// TestCreateSecretsAdminOnly: with no TLS and no pull secret, only the admin secret
// is applied, as a single (unseparated) manifest.
func TestCreateSecretsAdminOnly(t *testing.T) {
	rr := fakeFrom(replies{})
	c := NewCluster(rr, adminCfg(), nil, nil)
	if err := c.CreateSecrets(context.Background()); err != nil {
		t.Fatalf("CreateSecrets: %v", err)
	}
	if calls := afterPreflight(t, rr, "create", "secrets"); len(calls) != 1 {
		t.Fatalf("CreateSecrets made %d calls after the probe, want 1 apply", len(calls))
	}
	got := rr.Last()
	if !viaRunInput(got) || !slices.Equal(got.Args(), []string{"apply", "-f", "-"}) {
		t.Fatalf("CreateSecrets argv = %+v, want RunInput kubectl [apply -f -]", got)
	}
	if !strings.Contains(string(got.Stdin), "name: \"dev-broker-admin\"") || !strings.Contains(string(got.Stdin), "type: Opaque") {
		t.Errorf("admin secret missing from stdin:\n%s", string(got.Stdin))
	}
	if strings.Contains(string(got.Stdin), "kubernetes.io/tls") || strings.Contains(string(got.Stdin), ".dockerconfigjson") {
		t.Error("admin-only CreateSecrets should not emit a TLS or pull secret")
	}
	if strings.Contains(string(got.Stdin), "---") {
		t.Error("a single secret must not carry a document separator")
	}
}

// TestCreateSecretsAllThree: admin + TLS + pull secret join into one multi-doc
// manifest applied on stdin, and no secret value ever reaches the argv.
func TestCreateSecretsAllThree(t *testing.T) {
	dir := t.TempDir()
	crt := filepath.Join(dir, "tls.crt")
	key := filepath.Join(dir, "tls.key")
	filetest.WriteFile(t, crt, "CERT\n", 0o600)
	filetest.WriteFile(t, key, "KEY\n", 0o600)

	cfg := adminCfg()
	cfg.TLS.Cert = crt
	cfg.TLS.CertKey = key
	cfg.Image.User = "u"
	cfg.Image.Pass = "SECRET-REG-PASS"
	cfg.Image.Registry = "registry.example.com"

	rr := fakeFrom(replies{})
	c := NewCluster(rr, cfg, nil, nil)
	if err := c.CreateSecrets(context.Background()); err != nil {
		t.Fatalf("CreateSecrets: %v", err)
	}
	if calls := afterPreflight(t, rr, "create", "secrets"); len(calls) != 1 {
		t.Fatalf("CreateSecrets made %d calls after the probe, want 1 apply", len(calls))
	}
	got := rr.Last()
	if !viaRunInput(got) || !slices.Equal(got.Args(), []string{"apply", "-f", "-"}) {
		t.Fatalf("CreateSecrets argv = %+v", got)
	}
	if strings.Count(string(got.Stdin), "---") != 2 {
		t.Errorf("expected 3 joined docs (2 separators):\n%s", string(got.Stdin))
	}
	for _, want := range []string{"name: \"dev-broker-admin\"", "name: \"dev-broker-tls\"", "name: \"dev-broker-image-pull\""} {
		if !strings.Contains(string(got.Stdin), want) {
			t.Errorf("stdin missing %q", want)
		}
	}
	if strings.Contains(strings.Join(got.Args(), " "), "SECRET-REG-PASS") {
		t.Error("registry password leaked into the argv")
	}
	if strings.Contains(string(got.Stdin), "SECRET-REG-PASS") {
		t.Error("registry password appears in plaintext on stdin (must be base64 in the secret data)")
	}
}

// TestCreateSecretsPreflight fails loud when this tool is about to build the TLS secret
// and cannot -- before any apply runs (012:19-24).
//
// "Cannot" no longer includes "no cert/key configured at all": that is the bring-your-own
// case, covered by the subtest below, where the Secret already exists and there is nothing
// to preflight. What is still refused is a half-supplied pair and a file that will not read.
func TestCreateSecretsPreflight(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(c *config.Config)
	}{
		{"key unset", func(c *config.Config) { c.TLS.Cert = "certs/tls.crt"; c.TLS.CertKey = "" }},
		{"cert unset", func(c *config.Config) { c.TLS.Cert = ""; c.TLS.CertKey = "certs/tls.key" }},
		{"cert file missing", func(c *config.Config) {
			c.TLS.Cert = filepath.Join(t.TempDir(), "nope.crt")
			c.TLS.CertKey = filepath.Join(t.TempDir(), "nope.key")
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := adminCfg()
			tc.mutate(cfg)
			rr := fakeFrom(replies{})
			c := NewCluster(rr, cfg, nil, nil)
			if err := c.CreateSecrets(context.Background()); err == nil {
				t.Error("CreateSecrets should fail the preflight")
			}
			if len(rr.Calls()) != 0 {
				t.Errorf("no apply must run when the preflight fails; got %d calls", len(rr.Calls()))
			}
		})
	}

	// Naming a Secret with no files behind it (kubernetes.secrets.tls.existing) is a
	// deployment, not a gap: the operator created it and the CR references it.
	t.Run("a named secret with no files is not preflighted", func(t *testing.T) {
		cfg := adminCfg()
		cfg.K8s.Secrets.TLS.Existing = "byo-tls-secret"
		rr := fakeFrom(replies{})
		c := NewCluster(rr, cfg, nil, nil)
		if err := c.CreateSecrets(context.Background()); err != nil {
			t.Fatalf("an existing Secret needs no certificate on this host: %v", err)
		}
		if strings.Contains(string(rr.Last().Stdin), "kubernetes.io/tls") {
			t.Errorf("no TLS Secret may be applied when none was built:\n%s", string(rr.Last().Stdin))
		}
	})
}

// TestCreateSecretsWithNothingToBuildDoesNothing: with no admin password, no TLS files, no
// registry credentials and no additional users there is no Secret of this tool's to
// create -- the CR references one that exists, or none and the operator generates it. So
// nothing runs at all: `kubectl apply` of an empty stream fails, and a permission probe
// for a create that will not happen demands a right the deploy never uses.
func TestCreateSecretsWithNothingToBuildDoesNothing(t *testing.T) {
	for _, adminSecret := range []string{"", "byo-admin"} {
		cfg := haCfg() // no semp.adminPass
		cfg.K8s.Secrets.Credentials.Existing = adminSecret
		rr := fakeFrom(replies{})
		if err := NewCluster(rr, cfg, nil, nil).CreateSecrets(context.Background()); err != nil {
			t.Errorf("credentials.existing=%q: nothing to build must not be an error: %v", adminSecret, err)
		}
		if len(rr.Calls()) != 0 {
			t.Errorf("credentials.existing=%q: no call may run with nothing to create; got %+v", adminSecret, rr.Calls())
		}
	}
}

// TestCreateSecretsStopsOnPreflightFailure: a refused permission stops CreateSecrets
// before GenSecrets reads the TLS private key off disk. Loading key material into
// this process for a cluster that will not accept it is work worth not doing.
func TestCreateSecretsStopsOnPreflightFailure(t *testing.T) {
	rr := fakeFrom(replies{canI: "no"})
	c := NewCluster(rr, adminCfg(), nil, nil)
	err := c.CreateSecrets(context.Background())
	if err == nil {
		t.Fatal("CreateSecrets must fail when the permission probe answers no")
	}
	if !strings.Contains(err.Error(), "not allowed to create secrets") {
		t.Errorf("error = %v, want it to name the refused permission", err)
	}
	if len(rr.Calls()) != 1 {
		t.Errorf("%d calls made after a failed probe, want only the probe itself: %+v", len(rr.Calls()), rr.Calls())
	}
}

// TestGenSecretsTLSError covers GenSecrets' own guard on the render-only path
// (`broker generate`), which calls GenSecrets directly and bypasses
// Cluster.secretPreflight entirely: a configured tls.cert/tls.certKey pair with unreadable
// files must fail the render rather than emit a broken manifest. Every other
// exercise of GenSecrets goes through CreateSecrets, which pre-empts this via
// preflight, so GenSecrets itself had zero direct tests.
func TestGenSecretsTLSError(t *testing.T) {
	cfg := adminCfg()
	cfg.TLS.Cert = filepath.Join(t.TempDir(), "nope.crt")
	cfg.TLS.CertKey = filepath.Join(t.TempDir(), "nope.key")
	if _, err := GenSecrets(cfg); err == nil {
		t.Error("GenSecrets should fail when the TLS cert files are not readable")
	}
}

func TestDeleteSecrets(t *testing.T) {
	t.Run("all three", func(t *testing.T) {
		cfg := adminCfg()
		// The cert/key pair is what makes the TLS Secret ours, and so what puts it in
		// the delete set under <kubernetes.name>-tls -- see the bring-your-own subtest
		// below.
		cfg.TLS.Cert, cfg.TLS.CertKey = "certs/tls.crt", "certs/tls.key"
		// Same rule for the pull secret as the comment above states for TLS: an existing
		// NAME never makes it ours to delete (ManagesImagePullSecret). The credentials are
		// what put it in the delete set, under <kubernetes.name>-image-pull -- see the
		// bring-your-own subtest below.
		cfg.Image.User, cfg.Image.Pass = "u", "SECRET-REG-PASS"
		rr := fakeFrom(replies{})
		c := NewCluster(rr, cfg, nil, nil)
		if err := c.DeleteSecrets(context.Background()); err != nil {
			t.Fatalf("DeleteSecrets: %v", err)
		}
		wantNames := []string{"dev-broker-admin", "dev-broker-tls", "dev-broker-image-pull"}
		calls := afterPreflight(t, rr, "delete", "secrets")
		if len(calls) != len(wantNames) {
			t.Fatalf("DeleteSecrets made %d calls after the probe, want %d", len(calls), len(wantNames))
		}
		for i, name := range wantNames {
			want := []string{"delete", "secret", name, "-n", "solace", "--ignore-not-found", "--timeout=300s"}
			if got := calls[i]; !viaRun(got) || !slices.Equal(got.Args(), want) {
				t.Errorf("delete[%d] = %+v, want Run kubectl %v", i, got, want)
			}
		}
	})
	t.Run("admin only", func(t *testing.T) {
		rr := fakeFrom(replies{})
		c := NewCluster(rr, adminCfg(), nil, nil)
		if err := c.DeleteSecrets(context.Background()); err != nil {
			t.Fatalf("DeleteSecrets: %v", err)
		}
		if calls := afterPreflight(t, rr, "delete", "secrets"); len(calls) != 1 {
			t.Fatalf("DeleteSecrets (admin only) made %d calls after the probe, want 1", len(calls))
		}
	})
	// A TLS Secret this env file only NAMES is not ours to remove. It may be shared with
	// another workload, and nothing about naming it here made it this deployment's --
	// deleting it would take TLS down for whoever does own it.
	t.Run("a TLS secret we did not create survives", func(t *testing.T) {
		cfg := adminCfg()
		cfg.K8s.Secrets.TLS.Existing = "byo-tls-secret"
		cfg.TLS.Cert, cfg.TLS.CertKey = "", ""
		rr := fakeFrom(replies{})
		c := NewCluster(rr, cfg, nil, nil)
		if err := c.DeleteSecrets(context.Background()); err != nil {
			t.Fatalf("DeleteSecrets: %v", err)
		}
		for _, call := range afterPreflight(t, rr, "delete", "secrets") {
			for _, a := range call.Args() {
				if a == "byo-tls-secret" {
					t.Fatalf("a Secret this tool did not build must not be deleted: %+v", call)
				}
			}
		}
	})
	// The pull-secret analogue of the TLS subtest just above: a Secret this env
	// file only NAMES, with no credentials behind it, is the operator's own --
	// nothing here built it, so nothing here removes it.
	t.Run("an image-pull secret we did not create survives", func(t *testing.T) {
		cfg := adminCfg()
		cfg.K8s.Secrets.ImagePull.Existing = "byo-image-pull"
		rr := fakeFrom(replies{})
		c := NewCluster(rr, cfg, nil, nil)
		if err := c.DeleteSecrets(context.Background()); err != nil {
			t.Fatalf("DeleteSecrets: %v", err)
		}
		for _, call := range afterPreflight(t, rr, "delete", "secrets") {
			for _, a := range call.Args() {
				if a == "byo-image-pull" {
					t.Fatalf("a Secret this tool did not build must not be deleted: %+v", call)
				}
			}
		}
	})
	// The TLS analogue of the derived pull-secret case below: files supplied, so the
	// Secret GenSecrets built is <kubernetes.name>-tls and that is the name the teardown
	// must delete.
	t.Run("derived TLS name when files are supplied", func(t *testing.T) {
		cfg := adminCfg()
		cfg.TLS.Cert, cfg.TLS.CertKey = "certs/tls.crt", "certs/tls.key"
		rr := fakeFrom(replies{})
		c := NewCluster(rr, cfg, nil, nil)
		if err := c.DeleteSecrets(context.Background()); err != nil {
			t.Fatalf("DeleteSecrets: %v", err)
		}
		want := []string{"delete", "secret", "dev-broker-tls", "-n", "solace", "--ignore-not-found", "--timeout=300s"}
		var saw bool
		for _, call := range afterPreflight(t, rr, "delete", "secrets") {
			if slices.Equal(call.Args(), want) {
				saw = true
			}
		}
		if !saw {
			t.Errorf("DeleteSecrets calls = %+v, want one deleting the derived TLS name %v", rr.Calls(), want)
		}
	})
	// With credentials present, DeleteSecrets must name the same DERIVED name
	// GenSecrets built the Secret under -- not skip it, and not invent a different name.
	t.Run("derived name when credentials are present", func(t *testing.T) {
		cfg := adminCfg()
		cfg.Image.User, cfg.Image.Pass = "u", "SECRET-REG-PASS"
		rr := fakeFrom(replies{})
		c := NewCluster(rr, cfg, nil, nil)
		if err := c.DeleteSecrets(context.Background()); err != nil {
			t.Fatalf("DeleteSecrets: %v", err)
		}
		calls := afterPreflight(t, rr, "delete", "secrets")
		want := []string{"delete", "secret", "dev-broker-image-pull", "-n", "solace", "--ignore-not-found", "--timeout=300s"}
		var saw bool
		for _, call := range calls {
			if slices.Equal(call.Args(), want) {
				saw = true
			}
		}
		if !saw {
			t.Errorf("DeleteSecrets calls = %+v, want one deleting the derived name %v", calls, want)
		}
	})
}

// TestDeleteSecretsStopsOnPreflightFailure proves a refused permission stops
// DeleteSecrets before any `kubectl delete secret` is issued -- the same shape as
// TestCreateSecretsStopsOnPreflightFailure, but for the secret teardown.
func TestDeleteSecretsStopsOnPreflightFailure(t *testing.T) {
	rr := fakeFrom(replies{canI: "no"})
	c := NewCluster(rr, adminCfg(), nil, nil)
	err := c.DeleteSecrets(context.Background())
	if err == nil {
		t.Fatal("DeleteSecrets must fail when the permission probe answers no")
	}
	if !strings.Contains(err.Error(), "not allowed to delete secrets") {
		t.Errorf("error = %v, want it to name the refused permission", err)
	}
	if len(rr.Calls()) != 1 {
		t.Errorf("%d calls made after a failed probe, want only the probe itself: %+v", len(rr.Calls()), rr.Calls())
	}
}

// TestDeleteSecretsSkipsUnconfiguredAdminSecret: with no Secret this tool built there is
// nothing to delete and no permission to probe. The operator's generated admin Secret is
// owned by the broker CR and goes with it.
func TestDeleteSecretsSkipsUnconfiguredAdminSecret(t *testing.T) {
	cfg := haCfg() // no semp.adminPass, no existing credentials Secret, no TLS/pull secret
	rr := fakeFrom(replies{})
	c := NewCluster(rr, cfg, nil, nil)
	if err := c.DeleteSecrets(context.Background()); err != nil {
		t.Fatalf("DeleteSecrets: %v", err)
	}
	if len(rr.Calls()) != 0 {
		t.Errorf("DeleteSecrets with nothing to delete must run nothing; got %+v", rr.Calls())
	}
}

// TestDeleteSecretsLeavesAReferencedAdminSecret is the data-loss case: a named admin
// Secret with no password behind it is someone else's, and `broker remove` must never
// delete it -- while a Secret the same env file DID build is still removed.
func TestDeleteSecretsLeavesAReferencedAdminSecret(t *testing.T) {
	cfg := haCfg()
	// Referenced only: no semp.adminPass behind the name.
	cfg.K8s.Secrets.Credentials.Existing = "byo-admin"
	// Built by this env file: TLS files derive dev-broker-tls.
	cfg.TLS.Cert, cfg.TLS.CertKey = "certs/tls.crt", "certs/tls.key"
	rr := fakeFrom(replies{})
	if err := NewCluster(rr, cfg, nil, nil).DeleteSecrets(context.Background()); err != nil {
		t.Fatalf("DeleteSecrets: %v", err)
	}
	var sawTLS bool
	for _, call := range afterPreflight(t, rr, "delete", "secrets") {
		if strings.Contains(strings.Join(call.Args(), " "), "byo-admin") {
			t.Fatalf("a referenced admin Secret must never be deleted: %+v", call)
		}
		if slices.Equal(call.Args(), []string{"delete", "secret", "dev-broker-tls", "-n", "solace", "--ignore-not-found", "--timeout=300s"}) {
			sawTLS = true
		}
	}
	if !sawTLS {
		t.Errorf("the TLS Secret this env file built must still be deleted: %+v", rr.Calls())
	}
}

// TestDeleteSecretsNeverTouchesSecretsTheFileOnlyNames: all four kubernetes.secrets.<kind>.existing
// names set and no material behind any of them is a delete set of nothing -- no `can-i delete
// secrets` probe is asked and no delete runs, since every one of those Secrets is someone
// else's. The derived names are the only ones this tool ever deletes.
func TestDeleteSecretsNeverTouchesSecretsTheFileOnlyNames(t *testing.T) {
	cfg := haCfg()
	cfg.K8s.Secrets.Credentials.Existing = "byo-admin"
	cfg.K8s.Secrets.TLS.Existing = "byo-tls"
	cfg.K8s.Secrets.ImagePull.Existing = "byo-pull"
	cfg.K8s.Secrets.AdditionalUsers.Existing = "byo-users"
	if names := ownedSecretNames(cfg); len(names) != 0 {
		t.Fatalf("ownedSecretNames = %v, want none: the file builds no Secret", names)
	}
	rr := fakeFrom(replies{})
	if err := NewCluster(rr, cfg, nil, nil).DeleteSecrets(context.Background()); err != nil {
		t.Fatalf("DeleteSecrets: %v", err)
	}
	if len(rr.Calls()) != 0 {
		t.Errorf("no probe and no delete may run for Secrets the file only names; got %+v", rr.Calls())
	}
}

// TestDeleteSecretsStopsOnError proves a genuine delete failure (RBAC denial, beyond
// --ignore-not-found's usual no-op) stops the teardown loop and surfaces, instead of
// silently continuing to the remaining secrets. DeleteSecrets had no failure test.
func TestDeleteSecretsStopsOnError(t *testing.T) {
	cfg := adminCfg()
	// Supplied, so the TLS secret really is in the delete set and "stopped before it"
	// means something -- without the pair it would not be queued at all.
	cfg.TLS.Cert, cfg.TLS.CertKey = "certs/tls.crt", "certs/tls.key"
	rr := fakeFrom(replies{runErr: errFake})
	c := NewCluster(rr, cfg, nil, nil)
	if err := c.DeleteSecrets(context.Background()); err == nil {
		t.Error("DeleteSecrets should fail loud when a delete errors")
	}
	if calls := afterPreflight(t, rr, "delete", "secrets"); len(calls) != 1 {
		t.Errorf("DeleteSecrets should stop before the TLS secret; got %d calls after the probe", len(calls))
	}
}

func TestUpdateServerCertSecret(t *testing.T) {
	t.Run("applies TLS secret on stdin", func(t *testing.T) {
		dir := t.TempDir()
		crt := filepath.Join(dir, "tls.crt")
		key := filepath.Join(dir, "tls.key")
		filetest.WriteFile(t, crt, "CERT\n", 0o600)
		filetest.WriteFile(t, key, "KEY\n", 0o600)
		cfg := haCfg()
		cfg.TLS.Cert = crt
		cfg.TLS.CertKey = key
		rr := fakeFrom(replies{})
		c := NewCluster(rr, cfg, nil, nil)
		if err := c.UpdateServerCertSecret(context.Background()); err != nil {
			t.Fatalf("UpdateServerCertSecret: %v", err)
		}
		got := rr.Last()
		if !viaRunInput(got) || !slices.Equal(got.Args(), []string{"apply", "-f", "-"}) {
			t.Fatalf("UpdateServerCertSecret argv = %+v", got)
		}
		if !strings.Contains(string(got.Stdin), "kubernetes.io/tls") || !strings.Contains(string(got.Stdin), "name: \"dev-broker-tls\"") {
			t.Errorf("stdin is not the TLS secret:\n%s", string(got.Stdin))
		}
	})
	t.Run("errors with no TLS Secret at all", func(t *testing.T) {
		rr := fakeFrom(replies{})
		c := NewCluster(rr, haCfg(), nil, nil) // no existing name and no files: nothing to update
		if err := c.UpdateServerCertSecret(context.Background()); err == nil {
			t.Error("UpdateServerCertSecret should fail when there is neither a TLS Secret name nor files")
		}
		if len(rr.Calls()) != 0 {
			t.Errorf("no call may run with nothing to update; got %+v", rr.Calls())
		}
	})
	t.Run("rotates the derived name", func(t *testing.T) {
		dir := t.TempDir()
		crt := filepath.Join(dir, "tls.crt")
		key := filepath.Join(dir, "tls.key")
		filetest.WriteFile(t, crt, "CERT\n", 0o600)
		filetest.WriteFile(t, key, "KEY\n", 0o600)
		cfg := haCfg()
		cfg.TLS.Cert, cfg.TLS.CertKey = crt, key
		rr := fakeFrom(replies{})
		c := NewCluster(rr, cfg, nil, nil)
		if err := c.UpdateServerCertSecret(context.Background()); err != nil {
			t.Fatalf("UpdateServerCertSecret: %v", err)
		}
		if got := rr.Last(); !strings.Contains(string(got.Stdin), "name: \"dev-broker-tls\"") {
			t.Errorf("the rotation must apply the Secret under the derived name the CR references:\n%s", string(got.Stdin))
		}
	})
	// A named Secret with no files behind it cannot be rebuilt here -- there is nothing
	// to rebuild it FROM. It is a refusal rather than a silent no-op because the operator
	// asked for a rotation and would otherwise believe one happened; the message has to
	// send them where the Secret actually is managed.
	t.Run("a secret we did not build cannot be rotated here", func(t *testing.T) {
		cfg := haCfg()
		cfg.K8s.Secrets.TLS.Existing = "byo-tls-secret" // Cert/CertKey left unset
		rr := fakeFrom(replies{})
		c := NewCluster(rr, cfg, nil, nil)
		err := c.UpdateServerCertSecret(context.Background())
		if err == nil {
			t.Fatal("rotating a Secret this env file supplies no files for must fail loud")
		}
		for _, want := range []string{"byo-tls-secret", "kubernetes.secrets.tls.existing", "tls.cert", "cert-manager"} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("error %q should mention %q", err, want)
			}
		}
		// It refuses BEFORE the permission probe: nothing about the cluster is asked,
		// because nothing was ever going to be written.
		if len(rr.Calls()) != 0 {
			t.Errorf("no call may run at all; got %+v", rr.Calls())
		}
	})
	// The half-supplied pair still fails, and still after the probe -- that one is a
	// genuine misconfiguration rather than a different deployment shape.
	t.Run("a half-supplied pair fails before any apply", func(t *testing.T) {
		cfg := haCfg()
		cfg.TLS.Cert = filepath.Join(t.TempDir(), "tls.crt") // no certKey
		rr := fakeFrom(replies{})
		c := NewCluster(rr, cfg, nil, nil)
		if err := c.UpdateServerCertSecret(context.Background()); err == nil {
			t.Error("UpdateServerCertSecret should fail when tls.certKey is not configured")
		}
		if calls := afterPreflights(t, rr, rbac.Probe{Verb: "patch", Resource: "secrets"}); len(calls) != 0 {
			t.Errorf("no apply should run when TLSSecret fails to build; got %d calls after the probe", len(calls))
		}
	})
}

// --- node labelling: removed ----------------------------------------------
//
// The whole labelling surface is gone -- LabelNodes, promptNode, nodeNames, customLabels,
// splitLabel, isBuiltinLabel -- and so are the labelCluster helper and
// TestPromptsGoToErrNotOut, which drove it.
//
// This tool never labels cluster worker nodes. kubernetes.placement.labels are SELECTORS:
// internal/render emits them as the CR nodeSelector and affinity terms, and
// internal/render/render_test.go is where that is pinned. Nothing here parsed or applied
// them any more.
//
// It was also the one prerequisite that could not fold into an idempotent `broker deploy`:
// the picker needed a human at a terminal and recorded its choice nowhere, so a re-run
// could label a different node than the first run did.
//
// TestPromptsGoToErrNotOut pinned a real property -- a prompt belongs on stderr so that
// redirecting stdout captures results and not questions -- but this package no longer
// prompts at all. Its one remaining question, the operator downgrade, goes through the
// Confirm func seam, and every other confirmation lives in internal/cli. The Err/In pair
// this helper wired went with the picker.

// `broker generate` is only worth reading if what it prints is what `broker deploy`
// applies. These pin that equivalence from both ends: the stream carries every document
// the deploy applies, in the order it applies them.

// TestGenBrokerLeadsWithTheNamespace is the gap this closed. The stream used to start at
// the Secrets, so piping it at an empty cluster failed -- the Secrets and the CR are
// namespaced and the namespace was not there yet. `operator generate` had carried its own
// Namespace document from the start; this half had not.
func TestGenBrokerLeadsWithTheNamespace(t *testing.T) {
	cfg := adminCfg()
	got, err := GenBroker(cfg)
	if err != nil {
		t.Fatalf("GenBroker: %v", err)
	}
	docs := strings.Split(string(got), "---")
	if len(docs) < 3 {
		t.Fatalf("want at least namespace + secrets + CR, got %d documents:\n%s", len(docs), got)
	}
	if !strings.Contains(docs[0], "kind: Namespace") || !strings.Contains(docs[0], cfg.K8s.Namespace) {
		t.Errorf("the first document must be the broker namespace:\n%s", docs[0])
	}
	// Order is the whole point: a namespaced object ahead of its namespace does not apply.
	nsAt := strings.Index(string(got), "kind: Namespace")
	secretAt := strings.Index(string(got), "kind: Secret")
	crAt := strings.Index(string(got), "kind: \"PubSubPlusEventBroker\"")
	if !(nsAt < secretAt && secretAt < crAt) {
		t.Errorf("documents out of apply order (ns=%d secret=%d cr=%d):\n%s", nsAt, secretAt, crAt, got)
	}
}

// TestGenBrokerMatchesWhatDeployApplies walks the deploy for real over the echo seam and
// asserts every manifest it applies is a document of the generated stream. This is the
// assertion that catches the next divergence: a step added to the deploy and not to the
// stream fails here rather than in someone's `kubectl apply`.
func TestGenBrokerMatchesWhatDeployApplies(t *testing.T) {
	cfg := adminCfg()
	stream, err := GenBroker(cfg)
	if err != nil {
		t.Fatalf("GenBroker: %v", err)
	}

	rr := fakeFrom(replies{})
	c := NewCluster(rr, cfg, nil, nil)
	ctx := context.Background()
	if err := c.CreateNamespace(ctx); err != nil {
		t.Fatalf("CreateNamespace: %v", err)
	}
	if err := c.CreateSecrets(ctx); err != nil {
		t.Fatalf("CreateSecrets: %v", err)
	}
	if err := c.DeployBroker(ctx); err != nil {
		t.Fatalf("DeployBroker: %v", err)
	}

	var applied int
	for _, call := range rr.Calls() {
		if !viaRunInput(call) || string(call.Stdin) == "" {
			continue
		}
		applied++
		if !strings.Contains(string(stream), strings.Trim(string(call.Stdin), "\n")) {
			t.Errorf("the deploy applies a manifest `broker generate` does not print:\n%s", string(call.Stdin))
		}
	}
	if applied != 3 {
		t.Fatalf("expected the deploy to apply 3 manifests (namespace, secrets, CR), got %d", applied)
	}
}

// TestGenBrokerWithNoSecretsIsNamespaceAndCR is the operator-managed shape: no Secret of
// this tool's to build, so `broker generate` prints the Namespace and the CR with nothing
// between them -- no blank document -- and the deploy applies exactly those two, each a
// real manifest. The replies-based sibling above could not tell a blank apply from a
// real one, which is how an empty `kubectl apply -f -` would have slipped through.
func TestGenBrokerWithNoSecretsIsNamespaceAndCR(t *testing.T) {
	cfg := haCfg() // no semp.adminPass, no existing credentials Secret, no TLS, pull or users
	stream, err := GenBroker(cfg)
	if err != nil {
		t.Fatalf("GenBroker: %v", err)
	}
	if n := strings.Count(string(stream), "\n---\n"); n != 1 {
		t.Errorf("want exactly one separator (Namespace, CR), got %d:\n%s", n, stream)
	}
	if strings.Contains(string(stream), "kind: Secret") {
		t.Errorf("no Secret is built, so none may be printed:\n%s", stream)
	}

	rr := fakeFrom(replies{})
	c := NewCluster(rr, cfg, nil, nil)
	ctx := context.Background()
	for _, step := range []func(context.Context) error{c.CreateNamespace, c.CreateSecrets} {
		if err := step(ctx); err != nil {
			t.Fatalf("deploy step: %v", err)
		}
	}
	if err := c.DeployBroker(ctx); err != nil {
		t.Fatalf("DeployBroker: %v", err)
	}
	var applied int
	for _, call := range rr.Calls() {
		if !viaRunInput(call) {
			continue
		}
		if strings.TrimSpace(string(call.Stdin)) == "" {
			t.Errorf("a blank manifest reached `kubectl apply`: %+v", call)
			continue
		}
		applied++
	}
	if applied != 2 {
		t.Errorf("expected the deploy to apply 2 manifests (namespace, CR), got %d", applied)
	}
}

// TestAdminSecretStatesEmitTheirArtifacts pins everything the admin Secret's states emit,
// in one place and for both directions: what `broker generate` prints, what `broker
// deploy` applies, and what `broker remove` deletes. Each state is checked for the Secret
// documents in the stream, the CR's adminCredentialsSecret, the applies (every one a
// real, non-blank part of the printed stream), and the delete set. The two states in
// which this tool builds no admin Secret run beside a TLS Secret it does build, which is
// where a leak would show: the stream and the delete set must carry that Secret and still
// never the admin one.
func TestAdminSecretStatesEmitTheirArtifacts(t *testing.T) {
	withTLS := func(t *testing.T, c *config.Config) {
		t.Helper()
		dir := t.TempDir()
		c.TLS.Cert = writeTempPEM(t, dir, "tls.crt", "CERTIFICATE")
		c.TLS.CertKey = writeTempPEM(t, dir, "tls.key", "PRIVATE KEY")
	}
	cases := []struct {
		name     string
		set      func(*testing.T, *config.Config)
		secrets  []string // Secret documents printed, applied and deleted, sorted
		crAdmin  string   // the CR's adminCredentialsSecret; "" means the field is absent
		neverRef string   // a Secret no emitted artifact may build or delete
	}{
		{"password beside the old adminSecret key, which is read and ignored",
			func(_ *testing.T, c *config.Config) {
				c.SEMP.AdminPass, c.K8s.AdminSecret = "pw", "stale-admin"
			}, []string{"dev-broker-admin"}, "dev-broker-admin", "stale-admin"},
		{"password and a derived name", func(_ *testing.T, c *config.Config) {
			c.SEMP.AdminPass = "pw"
		}, []string{"dev-broker-admin"}, "dev-broker-admin", ""},
		{"name only, beside a TLS Secret this tool builds", func(t *testing.T, c *config.Config) {
			c.K8s.Secrets.Credentials.Existing = "byo-admin"
			withTLS(t, c)
		}, []string{"dev-broker-tls"}, "byo-admin", "byo-admin"},
		{"name only, nothing else", func(_ *testing.T, c *config.Config) {
			c.K8s.Secrets.Credentials.Existing = "byo-admin"
		}, nil, "byo-admin", "byo-admin"},
		{"neither, beside a TLS Secret this tool builds", func(t *testing.T, c *config.Config) {
			withTLS(t, c)
		}, []string{"dev-broker-tls"}, "", "dev-broker-pubsubplus-admin-creds"},
		{"neither, nothing else", func(*testing.T, *config.Config) {}, nil, "", "dev-broker-pubsubplus-admin-creds"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := haCfg()
			tc.set(t, cfg)

			// broker generate
			stream, err := GenBroker(cfg)
			if err != nil {
				t.Fatalf("GenBroker: %v", err)
			}
			if got := secretNamesIn(string(stream)); !slices.Equal(got, tc.secrets) {
				t.Errorf("generate prints Secrets %v, want %v:\n%s", got, tc.secrets, stream)
			}
			adminLine := "  adminCredentialsSecret: \"" + tc.crAdmin + "\"\n"
			switch {
			case tc.crAdmin != "" && !strings.Contains(string(stream), adminLine):
				t.Errorf("CR must reference the admin Secret %q:\n%s", tc.crAdmin, stream)
			case tc.crAdmin == "" && strings.Contains(string(stream), "adminCredentialsSecret"):
				t.Errorf("CR must name no admin Secret, so the operator generates one:\n%s", stream)
			}

			// broker deploy: exactly the printed documents, none blank
			rr := fakeFrom(replies{})
			c := NewCluster(rr, cfg, nil, nil)
			ctx := context.Background()
			for _, step := range []func(context.Context) error{c.CreateNamespace, c.CreateSecrets} {
				if err := step(ctx); err != nil {
					t.Fatalf("deploy step: %v", err)
				}
			}
			if err := c.DeployBroker(ctx); err != nil {
				t.Fatalf("DeployBroker: %v", err)
			}
			var applied []string
			var appliedSecrets []string
			for _, call := range rr.Calls() {
				if !viaRunInput(call) {
					continue
				}
				body := strings.Trim(string(call.Stdin), "\n")
				if strings.TrimSpace(body) == "" {
					t.Errorf("a blank manifest reached `kubectl apply`: %+v", call)
					continue
				}
				if !strings.Contains(string(stream), body) {
					t.Errorf("deploy applies a manifest generate does not print:\n%s", string(call.Stdin))
				}
				applied = append(applied, body)
				appliedSecrets = append(appliedSecrets, secretNamesIn(string(call.Stdin))...)
			}
			sort.Strings(appliedSecrets)
			if !slices.Equal(appliedSecrets, tc.secrets) {
				t.Errorf("deploy applies Secrets %v, want %v", appliedSecrets, tc.secrets)
			}
			wantApplies := 2 // Namespace, CR
			if len(tc.secrets) > 0 {
				wantApplies++ // the Secrets, as one stream
			}
			if len(applied) != wantApplies {
				t.Errorf("deploy made %d applies, want %d", len(applied), wantApplies)
			}

			// broker remove: exactly the Secrets this tool built
			rr = fakeFrom(replies{})
			if err := NewCluster(rr, cfg, nil, nil).DeleteSecrets(ctx); err != nil {
				t.Fatalf("DeleteSecrets: %v", err)
			}
			var deleted []string
			for _, call := range rr.Calls() {
				if len(call.Args()) > 2 && call.Args()[0] == "delete" && call.Args()[1] == "secret" {
					deleted = append(deleted, call.Args()[2])
				}
			}
			sort.Strings(deleted)
			if !slices.Equal(deleted, tc.secrets) {
				t.Errorf("remove deletes Secrets %v, want %v", deleted, tc.secrets)
			}
			if tc.neverRef != "" {
				for _, name := range append(deleted, appliedSecrets...) {
					if name == tc.neverRef {
						t.Errorf("%s is not this tool's to build or delete", tc.neverRef)
					}
				}
			}
		})
	}
}

// secretNamesIn lists, sorted, the metadata.name of every Secret document in a
// multi-document stream.
func secretNamesIn(stream string) []string {
	var names []string
	for _, doc := range strings.Split(stream, "\n---\n") {
		if !strings.Contains("\n"+doc, "\nkind: Secret\n") {
			continue
		}
		for _, line := range strings.Split(doc, "\n") {
			if name, ok := strings.CutPrefix(line, "  name: "); ok {
				names = append(names, strings.Trim(name, "\""))
				break
			}
		}
	}
	sort.Strings(names)
	return names
}

// TestGenSecretsBuildsNothingWithoutMaterial: nil, not an empty manifest, when this env
// file supplies nothing to build a Secret from.
func TestGenSecretsBuildsNothingWithoutMaterial(t *testing.T) {
	got, err := GenSecrets(haCfg())
	if err != nil || got != nil {
		t.Errorf("GenSecrets = (%q, %v), want (nil, nil)", got, err)
	}
}

// TestJoinManifestsDropsBlankDocuments: a blank part is left out rather than joined, so a
// stream never carries an empty document between two separators.
func TestJoinManifestsDropsBlankDocuments(t *testing.T) {
	got := string(joinManifests([][]byte{[]byte("a: 1\n"), nil, []byte("\n"), []byte("b: 2\n")}))
	if got != "a: 1\n---\nb: 2\n" {
		t.Errorf("joinManifests = %q, want the two real documents and one separator", got)
	}
}

// tlsCfg is haCfg with a real certificate pair on disk, so the TLS Secret is one this
// env file builds (config.Config.ManagesTLSSecret) under the derived dev-broker-tls.
func tlsCfg(t *testing.T) *config.Config {
	t.Helper()
	dir := t.TempDir()
	crt, key := filepath.Join(dir, "tls.crt"), filepath.Join(dir, "tls.key")
	filetest.WriteFile(t, crt, "CERT\n", 0o600)
	filetest.WriteFile(t, key, "KEY\n", 0o600)
	cfg := haCfg()
	cfg.TLS.Cert, cfg.TLS.CertKey = crt, key
	return cfg
}

// TestServerCertChanged covers the comparison a Kubernetes deploy makes before it
// rewrites the TLS Secret: the live Secret's digest annotation against the files on
// disk, read by jsonpath so the Secret's data -- the private key -- never comes back.
// Absent Secret, or none this env file builds: unchanged (nothing to compare, and a new
// TLS block rolls the pods through the CR). Equal: unchanged. Different, missing, or
// unreadable: changed.
func TestServerCertChanged(t *testing.T) {
	current := tlsDigest([]byte("KEY\n"), []byte("CERT\n"))
	for _, tc := range []struct {
		name string
		out  string
		err  error
		want bool
	}{
		{"no Secret yet", "", nil, false},
		{"same certificate", "dev-broker-tls\n" + current, nil, false},
		{"renewed certificate", "dev-broker-tls\n" + strings.Repeat("0", 64), nil, true},
		{"no annotation (an earlier build)", "dev-broker-tls\n", nil, true},
		{"unreadable", "", errors.New("forbidden"), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rr := fakeFrom(replies{out: []byte(tc.out), outErr: tc.err})
			c := NewCluster(rr, tlsCfg(t), nil, nil)
			got, err := c.ServerCertChanged(context.Background())
			if err != nil {
				t.Fatalf("ServerCertChanged: %v", err)
			}
			if got != tc.want {
				t.Errorf("changed = %t, want %t", got, tc.want)
			}
			call := rr.Last()
			if !slices.Contains(call.Args(), "dev-broker-tls") || !slices.Contains(call.Args(), "--ignore-not-found") {
				t.Errorf("argv = %v, want a get of the derived Secret that tolerates its absence", call.Args())
			}
			for _, a := range call.Args() {
				if a == "json" || a == "yaml" || (strings.HasPrefix(a, "jsonpath=") && strings.Contains(a, ".data")) {
					t.Errorf("argv = %v must read only the name and the annotation, never the data", call.Args())
				}
			}
		})
	}
	t.Run("a Secret this env file does not build", func(t *testing.T) {
		cfg := haCfg()
		cfg.K8s.Secrets.TLS.Existing = "byo-tls-secret" // no files
		rr := fakeFrom(replies{})
		got, err := NewCluster(rr, cfg, nil, nil).ServerCertChanged(context.Background())
		if err != nil || got || len(rr.Calls()) != 0 {
			t.Errorf("changed=%t err=%v calls=%v, want an unchanged answer without asking the cluster", got, err, rr.Calls())
		}
	})
}

// TestBrokerPodsExist: what "a broker is already running" means to a deploy deciding
// whether a renewed certificate needs a restart -- the primary pod is there. No answer,
// or a failed read, is false, so a preview never offers a restart.
func TestBrokerPodsExist(t *testing.T) {
	for _, tc := range []struct {
		out  string
		err  error
		want bool
	}{
		{"pod/dev-broker-pubsubplus-p-0\n", nil, true},
		{"", nil, false},
		{"", errors.New("unreachable"), false},
	} {
		rr := fakeFrom(replies{out: []byte(tc.out), outErr: tc.err})
		log, narration := logBuf()
		c := NewCluster(rr, haCfg(), log, nil)
		if got := c.BrokerPodsExist(context.Background()); got != tc.want {
			t.Errorf("out=%q err=%v: BrokerPodsExist = %t, want %t", tc.out, tc.err, got, tc.want)
		}
		if call := rr.Last(); !slices.Contains(call.Args(), "dev-broker-pubsubplus-p-0") {
			t.Errorf("argv = %v, want the primary pod", call.Args())
		}
		// A failed read answers false, but never silently: the renewed certificate is in
		// the Secret while a running broker serves the old one, so the way to finish is named.
		warned := strings.Contains(narration.String(), "get on pods in solace") &&
			strings.Contains(narration.String(), "broker restart")
		if warned != (tc.err != nil) {
			t.Errorf("err=%v: warned = %t, narration %q", tc.err, warned, narration.String())
		}
	}
}

// TestClusterOutDefaultsToStdout covers the report sink's default: a Cluster built with no Out
// writes its reports to stdout, where a report belongs (stderr narrates, stdout reports) -- not to
// nowhere, and not to stderr. An injected sink is used as given.
func TestClusterOutDefaultsToStdout(t *testing.T) {
	if got := (&Cluster{}).out(); got != os.Stdout {
		t.Errorf("out() with no sink = %v, want os.Stdout", got)
	}
	buf := &bytes.Buffer{}
	if got := (&Cluster{Out: buf}).out(); got != buf {
		t.Errorf("out() with a sink = %v, want the injected writer", got)
	}
}

// TestCreateNamespaceStopsOnPreflightFailure: a refused `auth can-i create namespaces` stops
// CreateNamespace before any manifest is applied -- the same shape as the other preflighted
// operations, and the one that matters on a first deploy, where the namespace is the first write
// of everything that follows.
func TestCreateNamespaceStopsOnPreflightFailure(t *testing.T) {
	rr := fakeFrom(replies{canI: "no"})
	c := newCluster(rr)
	err := c.CreateNamespace(context.Background())
	if err == nil {
		t.Fatal("CreateNamespace must fail when the permission probe answers no")
	}
	for _, want := range []string{"does not exist", "not allowed to create namespaces", "kubectl create namespace solace"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error = %v, want it to contain %q", err, want)
		}
	}
	for _, call := range rr.Calls() {
		if viaRunInput(call) {
			t.Errorf("a refused create still applied a manifest: %+v", call)
		}
	}
}

// TestCreateNamespaceStopsWhenTheCreateProbeIsUnanswered: an absent namespace whose create
// probe got no readable answer stops the deploy with the probe's own error -- what to check,
// not a claim that the namespace may not be created -- and applies nothing.
func TestCreateNamespaceStopsWhenTheCreateProbeIsUnanswered(t *testing.T) {
	rr := fakeFrom(replies{canIByResource: map[string]string{"namespaces": "maybe"}})
	err := newCluster(rr).CreateNamespace(context.Background())
	if err == nil || !strings.Contains(err.Error(), "could not read the answer") {
		t.Fatalf("CreateNamespace err = %v, want the unreadable probe answer", err)
	}
	if strings.Contains(err.Error(), "does not exist") {
		t.Errorf("an unanswered probe is not a refusal: %v", err)
	}
	if viaRunInput(rr.Last()) {
		t.Errorf("nothing may be applied: %+v", rr.Calls())
	}
}

// TestCreateNamespaceSkipsANamespaceThatExists: an identity confined to the namespace can
// read it by name but can never create one, and applying the manifest over an existing
// namespace would PATCH it. So a namespace that is there is neither probed for nor applied
// -- the one read is the whole step, even when `create namespaces` would be refused.
func TestCreateNamespaceSkipsANamespaceThatExists(t *testing.T) {
	rr := fakeFrom(replies{out: []byte("namespace/solace\n"), canI: "no"})
	c := newCluster(rr)
	if err := c.CreateNamespace(context.Background()); err != nil {
		t.Fatalf("an existing namespace must not need create on namespaces: %v", err)
	}
	want := []string{"get", "namespace", "solace", "--ignore-not-found", "-o", "name"}
	if len(rr.Calls()) != 1 || !slices.Equal((rr.Calls()[0]).Args(), want) {
		t.Errorf("calls = %+v, want only the read %v", rr.Calls(), want)
	}
}

// TestCreateNamespaceCreatesAnAbsentNamespace: an empty read is a namespace that is not
// there, and creating it is genuinely needed -- so the read, then the probe, then the apply.
func TestCreateNamespaceCreatesAnAbsentNamespace(t *testing.T) {
	rr := fakeFrom(replies{})
	c := newCluster(rr)
	if err := c.CreateNamespace(context.Background()); err != nil {
		t.Fatalf("CreateNamespace: %v", err)
	}
	if len(rr.Calls()) != 3 {
		t.Fatalf("calls = %+v, want the read, the probe and the apply", rr.Calls())
	}
	if (rr.Calls()[0]).Args()[0] != "get" || !isCanI((rr.Calls()[1]).Args()) || !viaRunInput(rr.Calls()[2]) {
		t.Errorf("order = %+v, want the read, then `auth can-i create namespaces`, then the apply", rr.Calls())
	}
}

// TestCreateNamespaceDecidesByTheProbeWhenTheReadFails: an identity whose role does not
// read namespaces cannot say whether its namespace exists, so the create probe decides.
// Permitted, the manifest is applied. Refused, the deploy goes on with a warning naming the
// grant that would have answered, because the namespaced checks after it stop the deploy
// if the namespace is really missing. Unanswered, the deploy stops as it always did.
func TestCreateNamespaceDecidesByTheProbeWhenTheReadFails(t *testing.T) {
	for _, tc := range []struct {
		name      string
		canI      string
		canIErr   error
		wantErr   bool
		wantApply bool
		wantWarn  string
	}{
		{"create permitted", "", nil, false, true, ""},
		{"create refused", "no", nil, false, false, "get on namespaces in solace"},
		{"no answer", "", errFake, true, false, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rr := fakeFrom(replies{outErrQueue: []error{errFake}, canI: tc.canI, canIErr: tc.canIErr})
			log, narration := logBuf()
			c := NewCluster(rr, haCfg(), log, nil)
			err := c.CreateNamespace(context.Background())
			if (err != nil) != tc.wantErr {
				t.Fatalf("err = %v, want an error: %v", err, tc.wantErr)
			}
			if applied := viaRunInput(rr.Last()); applied != tc.wantApply {
				t.Errorf("applied = %v, want %v (calls %+v)", applied, tc.wantApply, rr.Calls())
			}
			if tc.wantWarn != "" && !strings.Contains(narration.String(), tc.wantWarn) {
				t.Errorf("narration = %q, want a warning naming %q", narration.String(), tc.wantWarn)
			}
		})
	}
}

// TestGenSecretsStopsAtASecretItCannotBuild: GenSecrets is the one rendering behind both `broker
// generate` and the apply, so a Secret whose builder refuses must fail the whole render --
// returning the documents built so far would print, or apply, a partial set that the CR then
// references the rest of. Both refusals here are states only a Config assembled in code can reach
// (config.Load requires a name and a password), which is exactly what GenSecrets is handed on the
// render-only path, where nothing validated it.
func TestGenSecretsStopsAtASecretItCannotBuild(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mutate func(*config.Config)
		want   string
	}{
		{"an admin Secret with no name to build it under", func(c *config.Config) {
			c.SEMP.AdminPass = "pw"
			c.K8s.Name = ""
		}, "the admin secret has no name"},
		{"an additional user with no password", func(c *config.Config) {
			c.SEMP.AdditionalUsers = []config.AdditionalUser{{Username: "ops", AccessLevel: "read-only"}}
		}, `semp.additionalUsers "ops" has no password`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := haCfg()
			tc.mutate(cfg)
			got, err := GenSecrets(cfg)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("GenSecrets = (%q, %v), want an error containing %q", got, err, tc.want)
			}
			if got != nil {
				t.Errorf("a failed build must return no manifest, got:\n%s", got)
			}
		})
	}
}

// TestCreateSecretsStopsWhenASecretCannotBeBuilt: the whole manifest is built after the permission
// probe and before the first apply, so a builder error aborts cleanly -- the cluster was asked,
// and nothing was applied, rather than a partial Secret set left behind for the operator to find.
func TestCreateSecretsStopsWhenASecretCannotBeBuilt(t *testing.T) {
	cfg := haCfg()
	cfg.SEMP.AdditionalUsers = []config.AdditionalUser{{Username: "ops", AccessLevel: "read-only"}}
	rr := fakeFrom(replies{})
	err := NewCluster(rr, cfg, nil, nil).CreateSecrets(context.Background())
	if err == nil || !strings.Contains(err.Error(), `"ops" has no password`) {
		t.Fatalf("CreateSecrets err = %v, want the additional user with no password named", err)
	}
	if calls := afterPreflight(t, rr, "create", "secrets"); len(calls) != 0 {
		t.Errorf("a Secret that could not be built must leave nothing applied, got %+v", calls)
	}
}

// TestGenBrokerStopsWhenASecretCannotBeBuilt: `broker generate` fails rather than print a stream
// that is missing a Secret the CR references -- a manifest an operator would review, approve and
// pipe to kubectl, only to have the broker pods wait on a Secret nothing creates.
func TestGenBrokerStopsWhenASecretCannotBeBuilt(t *testing.T) {
	cfg := haCfg()
	cfg.SEMP.AdditionalUsers = []config.AdditionalUser{{Username: "ops", AccessLevel: "read-only"}}
	got, err := GenBroker(cfg)
	if err == nil || !strings.Contains(err.Error(), `"ops" has no password`) {
		t.Fatalf("GenBroker = (%q, %v), want the additional user with no password named", got, err)
	}
	if got != nil {
		t.Errorf("a failed build must print no stream at all, got:\n%s", got)
	}
}

// TestUpdateServerCertSecretStopsOnPreflightFailure: a refused `auth can-i patch secrets` stops the
// rotation before it reads the certificate and private key off disk -- loading key material for a
// cluster that will not accept it is work not worth doing -- and before any apply.
func TestUpdateServerCertSecretStopsOnPreflightFailure(t *testing.T) {
	rr := fakeFrom(replies{canI: "no"})
	c := NewCluster(rr, tlsCfg(t), nil, nil)
	err := c.UpdateServerCertSecret(context.Background())
	if err == nil || !strings.Contains(err.Error(), "not allowed to patch secrets") {
		t.Fatalf("UpdateServerCertSecret err = %v, want the refused permission named", err)
	}
	if len(rr.Calls()) != 1 {
		t.Errorf("%d calls after a refused probe, want only the probe itself: %+v", len(rr.Calls()), rr.Calls())
	}
}

// TestUpdateServerCertSecretProbesWhatApplyUses: rewriting an existing Secret with `kubectl
// apply` is a GET then a PATCH -- never the PUT `update` names -- so the write, patch, is
// the verb probed, and the read is not (reads are not requirements). Probing `update`
// refused a Role granting exactly get and patch, and passed one granting update alone,
// which then failed inside the apply.
func TestUpdateServerCertSecretProbesWhatApplyUses(t *testing.T) {
	rr := fakeFrom(replies{canIByVerb: map[string]string{"update": "no"}})
	c := NewCluster(rr, tlsCfg(t), nil, nil)
	if err := c.UpdateServerCertSecret(context.Background()); err != nil {
		t.Fatalf("a get+patch identity must be able to rotate the Secret: %v", err)
	}
	rest := afterPreflights(t, rr, rbac.Probe{Verb: "patch", Resource: "secrets"})
	if len(rest) != 1 || !viaRunInput(rest[0]) {
		t.Errorf("after the probe, want only the apply: %+v", rest)
	}
	if _, asked := probedNamespace(rr, "get", "secrets"); asked {
		t.Error("get on secrets is a read, so it is not probed as a requirement")
	}
}

// TestServerCertChangedFailsWhenTheCertificateFilesCannotBeRead: with files configured but not
// readable there is nothing to compare the cluster's Secret against, and that is an error naming
// the file -- not "unchanged", which would skip a renewal, and not "changed", which would offer a
// restart for a certificate that does not exist. The cluster is not asked at all.
func TestServerCertChangedFailsWhenTheCertificateFilesCannotBeRead(t *testing.T) {
	cfg := haCfg()
	cfg.TLS.Cert = filepath.Join(t.TempDir(), "gone.crt")
	cfg.TLS.CertKey = filepath.Join(t.TempDir(), "gone.key")
	rr := fakeFrom(replies{})
	changed, err := NewCluster(rr, cfg, nil, nil).ServerCertChanged(context.Background())
	if !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("ServerCertChanged err = %v, want the unreadable certificate file", err)
	}
	if !strings.Contains(err.Error(), cfg.TLS.Cert) {
		t.Errorf("error = %v, want it to name %s", err, cfg.TLS.Cert)
	}
	if changed {
		t.Error("a certificate that could not be read must not report as changed")
	}
	if len(rr.Calls()) != 0 {
		t.Errorf("nothing to compare means the cluster is not asked; got %+v", rr.Calls())
	}
}

// TestEveryClusterOperationRefusesAClientTheModuleRefuses: each place the cluster builds its client
// returns the client's refusal of a privilege-escalation kubernetes.cli, and nothing runs. The
// transport holds the same rule on every method, since it builds its client per call.
func TestEveryClusterOperationRefusesAClientTheModuleRefuses(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name string
		call func(c *Cluster) error
	}{
		{"Reachable", func(c *Cluster) error { return c.Reachable(ctx) }},
		{"outputKube", func(c *Cluster) error { _, err := c.outputKube(ctx, "get", "ns"); return err }},
		{"Logs", func(c *Cluster) error { return c.Logs(ctx, config.Primary, runner.LogOptions{}) }},
		{"OperatorLogs", func(c *Cluster) error { return c.OperatorLogs(ctx, runner.LogOptions{}) }},
		{"interactiveExec", func(c *Cluster) error { return c.interactiveExec(ctx, config.Primary, "bash") }},
		{"waitRollout", func(c *Cluster) error { return c.waitRollout(ctx, "statefulset", "x", "solace") }},
		{"scale", func(c *Cluster) error { return c.scale(ctx, "x", 1) }},
		{"deleteNamed", func(c *Cluster) error { return c.deleteNamed(ctx, "pvc", "x") }},
		{"DeleteNamespace", func(c *Cluster) error { return c.DeleteNamespace(ctx) }},
		{"NamespaceOccupants", func(c *Cluster) error { _, _, err := c.NamespaceOccupants(ctx); return err }},
		{"Transport.Run", func(c *Cluster) error {
			return NewTransport(c.R, c.Cfg).Run(ctx, config.Primary, "ls")
		}},
		{"Transport.Output", func(c *Cluster) error {
			_, err := NewTransport(c.R, c.Cfg).Output(ctx, config.Primary, "ls")
			return err
		}},
		{"Transport.OutputInput", func(c *Cluster) error {
			_, err := NewTransport(c.R, c.Cfg).OutputInput(ctx, config.Primary, nil, "ls")
			return err
		}},
		{"Transport.Upload", func(c *Cluster) error {
			return NewTransport(c.R, c.Cfg).Upload(ctx, config.Primary, []byte("x"), "/tmp/x")
		}},
		{"Transport.UploadFile", func(c *Cluster) error {
			return NewTransport(c.R, c.Cfg).UploadFile(ctx, config.Primary, "x", "/tmp/x")
		}},
		{"Transport.Download", func(c *Cluster) error {
			return NewTransport(c.R, c.Cfg).Download(ctx, config.Primary, "/tmp/x", "x")
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rr := fakeFrom(replies{})
			c := newCluster(rr)
			c.Cfg.K8s.CLI = "sudo"
			if err := tc.call(c); err == nil {
				t.Fatal("a privilege-escalation kubernetes.cli must be refused")
			}
			if len(rr.Calls()) != 0 {
				t.Errorf("nothing may run before the refusal: %+v", rr.Calls())
			}
		})
	}
}
