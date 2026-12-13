package config

import (
	"strings"
	"testing"
)

// The broker's admin credentials Secret has the three states the TLS and image-pull
// Secrets have (tlssecret_test.go, imagepullsecret_test.go), keyed on semp.adminPass: with
// it this tool builds the Secret under the derived name <kubernetes.name>-admin; with only
// kubernetes.secrets.credentials.existing the CR references a Secret someone else made;
// with neither the CR names none and the Solace operator generates one. Both together are
// a load error. These pin the states, the load-time refusals that keep them honest, and
// that none of it leaks into docker or podman.

// adminCfg is a valid Kubernetes config with the admin-Secret inputs under the caller's
// control: name is kubernetes.secrets.credentials.existing.
func adminCfg(name, pass string) *Config {
	c := validK8sConfig()
	c.K8s.Secrets.Credentials.Existing = name
	c.SEMP.AdminPass = pass
	return c
}

// TestAdminSecretNameFollowsTheStates pins every state of the resolver the CR, the
// Secret builder, the delete set, the report and the login read-back all go through.
// Material always derives the name; a stated name is read only when there is no material.
func TestAdminSecretNameFollowsTheStates(t *testing.T) {
	cases := []struct {
		name, existing, pass, want string
		manages, noK8sName         bool
	}{
		{name: "password derives", pass: "pw", want: "mybroker-admin", manages: true},
		{name: "password beats a stated name", existing: "custom-admin", pass: "pw", want: "mybroker-admin", manages: true},
		{name: "named, brought by the operator", existing: "byo-admin", want: "byo-admin"},
		{name: "neither names nothing -- the operator generates one"},
		// Only a Config built in code gets here -- the module requires kubernetes.name --
		// but "-admin" alone is no Secret name, so nothing is derived.
		{name: "password but no kubernetes.name to derive from", pass: "pw", manages: true, noK8sName: true},
		{name: "password and a name but no kubernetes.name falls back to the name", existing: "byo-admin", pass: "pw",
			want: "byo-admin", manages: true, noK8sName: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := adminCfg(tc.existing, tc.pass)
			if tc.noK8sName {
				c.K8s.Name = ""
			}
			if got := c.AdminSecretName(); got != tc.want {
				t.Errorf("AdminSecretName() = %q, want %q", got, tc.want)
			}
			if got := c.ManagesAdminSecret(); got != tc.manages {
				t.Errorf("ManagesAdminSecret() = %v, want %v -- ownership follows the password, never the name",
					got, tc.manages)
			}
		})
	}
}

// TestOldSecretNameFieldsAreNeverRead: kubernetes.adminSecret, tlsServerSecret and
// imagePullSecret are read and ignored. Set to a name, none of them changes a resolved
// name -- with material the derived name wins, without it the result is empty -- and a
// config carrying all three validates exactly as it does without them.
func TestOldSecretNameFieldsAreNeverRead(t *testing.T) {
	withMaterial := validK8sConfig()
	withMaterial.TLS.Cert, withMaterial.TLS.CertKey = "certs/tls.crt", "certs/tls.key"
	withMaterial.Image.User, withMaterial.Image.Pass = "reguser", "regpass"
	bare := validK8sConfig()
	bare.SEMP.AdminPass = ""
	for _, c := range []*Config{withMaterial, bare} {
		c.K8s.AdminSecret, c.K8s.TLSServerSecret, c.K8s.ImagePullSecret = "old-admin", "old-tls", "old-pull"
	}
	for _, tc := range []struct {
		what, got, want string
	}{
		{"admin with material", withMaterial.AdminSecretName(), "mybroker-admin"},
		{"tls with material", withMaterial.TLSServerSecretName(), "mybroker-tls"},
		{"image-pull with material", withMaterial.ImagePullSecretName(), "mybroker-image-pull"},
		{"admin without material", bare.AdminSecretName(), ""},
		{"tls without material", bare.TLSServerSecretName(), ""},
		{"image-pull without material", bare.ImagePullSecretName(), ""},
	} {
		if tc.got != tc.want {
			t.Errorf("%s: name = %q, want %q -- an old key is never read", tc.what, tc.got, tc.want)
		}
	}
	for _, c := range []*Config{withMaterial, bare} {
		if err := c.Validate(K8s); err != nil {
			t.Errorf("the old Secret-name keys must be ignored, not refused: %v", err)
		}
	}
}

// TestKubernetesValidatesWithoutAnAdminPassword: the requirement it replaces guarded
// against a hardcoded default password, and neither remaining state has one -- a Secret
// someone else made, or a random password the operator generates.
func TestKubernetesValidatesWithoutAnAdminPassword(t *testing.T) {
	for _, secret := range []string{"byo-admin", ""} {
		if err := adminCfg(secret, "").Validate(K8s); err != nil {
			t.Errorf("kubernetes.secrets.credentials.existing=%q with no semp.adminPass must validate: %v",
				secret, err)
		}
	}
}

// TestAdminSecretMaterialAndExistingNameAreRefused: semp.adminPass builds the Secret, a
// name says one already exists; stating both is two stories, so the load refuses it, names
// both keys and the derived name, and never shows the password.
func TestAdminSecretMaterialAndExistingNameAreRefused(t *testing.T) {
	err := adminCfg("byo-admin", "pw-not-for-the-log").Validate(K8s)
	if err == nil {
		t.Fatal("a Secret name beside the admin password must be refused")
	}
	for _, want := range []string{"kubernetes.secrets.credentials.existing", "semp.adminPass", "mybroker-admin"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q should mention %q", err, want)
		}
	}
	if strings.Contains(err.Error(), "pw-not-for-the-log") {
		t.Errorf("the error must not echo the password: %v", err)
	}
}

// TestSecretRefusalWithNoBrokerNameShowsThePlaceholder: with kubernetes.name empty there
// is no real name to show, so the refusal names the derived Secret as
// <kubernetes.name>-admin. The full check refuses the empty name before it gets here,
// so the rule is called directly.
func TestSecretRefusalWithNoBrokerNameShowsThePlaceholder(t *testing.T) {
	c := adminCfg("byo-admin", "pw-not-for-the-log")
	c.K8s.Name = ""
	err := c.validateK8sSecretRefs()
	if err == nil || !strings.Contains(err.Error(), "build <kubernetes.name>-admin from") {
		t.Errorf("with no kubernetes.name the refusal must name <kubernetes.name>-admin: %v", err)
	}
}

// TestMonitorPasswordAndKeyNeedTheAdminPassword: both are entries of the Secret this tool
// builds from semp.adminPass. Without it this tool builds none, and a referenced or
// operator-generated Secret is never written to -- so either would be a key the env file
// sets and the broker never receives. Refused in both remaining states, and in both
// spellings (a Config built in code may carry only the *Env name).
func TestMonitorPasswordAndKeyNeedTheAdminPassword(t *testing.T) {
	cases := []struct {
		name   string
		set    func(*Config)
		naming []string
	}{
		{"monitor password", func(c *Config) { c.SEMP.MonitorPass = "mon" }, []string{"semp.monitorPass", "semp.adminPass"}},
		{"monitor password variable", func(c *Config) { c.SEMP.MonitorPassEnv = "MON" }, []string{"semp.monitorPass", "semp.adminPass"}},
		{"pre-shared key", func(c *Config) { c.Redundancy.PSK = "k" }, []string{"redundancy.psk", "semp.adminPass"}},
		{"pre-shared key variable", func(c *Config) { c.Redundancy.PSKEnv = "PSK" }, []string{"redundancy.psk", "semp.adminPass"}},
	}
	for _, tc := range cases {
		for _, secret := range []string{"byo-admin", ""} {
			t.Run(tc.name+" with credentials.existing="+secret, func(t *testing.T) {
				c := adminCfg(secret, "")
				tc.set(c)
				err := c.Validate(K8s)
				if err == nil {
					t.Fatal("must be refused: nothing would carry it to the broker")
				}
				for _, want := range append(tc.naming, "operator generates", "kubernetes.secrets.credentials.existing") {
					if !strings.Contains(err.Error(), want) {
						t.Errorf("error %q should mention %q -- the key and both ways out", err, want)
					}
				}
			})
		}
	}
	// With the password both are fine: they ride in the Secret it builds.
	c := adminCfg("", "pw")
	c.SEMP.MonitorPass, c.Redundancy.PSK = "mon", "k"
	if err := c.Validate(K8s); err != nil {
		t.Errorf("a monitor password and key beside semp.adminPass must validate: %v", err)
	}
}

// TestAdminSecretRefusesTheOperatorsOwnNames: the operator generates, owns and deletes
// <name>-pubsubplus-* Secrets with the broker, so pointing the CR at one leaves the next
// deploy after `broker remove` without it. With the password the name beside it is
// refused first, as two stories, so the operator-name rule is the answer only for a bare
// name.
func TestAdminSecretRefusesTheOperatorsOwnNames(t *testing.T) {
	err := adminCfg("mybroker-pubsubplus-admin-creds", "").Validate(K8s)
	if err == nil {
		t.Fatal("an operator-generated name must be refused")
	}
	for _, want := range []string{"kubernetes.secrets.credentials.existing", "mybroker-pubsubplus-", "Copy it"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q should mention %q", err, want)
		}
	}
	err = adminCfg("mybroker-pubsubplus-admin-creds", "pw").Validate(K8s)
	if err == nil || !strings.Contains(err.Error(), "kubernetes.secrets.credentials.existing") {
		t.Errorf("a name beside the password must be refused naming the key, got: %v", err)
	}
	// Another broker's operator names are just names here.
	if err := adminCfg("other-pubsubplus-admin-creds", "").Validate(K8s); err != nil {
		t.Errorf("a different broker's generated name is not this operator's to own here: %v", err)
	}
}

// TestSecretNamesMustNotCollide: the derived names make it possible for two Secrets the
// CR names to resolve to one name without either being written twice, and one Secret
// cannot carry two sets of keys.
func TestSecretNamesMustNotCollide(t *testing.T) {
	t.Run("a derived admin name against an existing TLS name", func(t *testing.T) {
		c := adminCfg("", "pw")
		c.K8s.Secrets.TLS.Existing = "mybroker-admin"
		err := c.Validate(K8s)
		if err == nil {
			t.Fatal("two Secrets resolving to one name must be refused")
		}
		for _, want := range []string{"the credentials Secret", "the TLS Secret", "mybroker-admin",
			"kubernetes.secrets"} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("error %q should mention %q", err, want)
			}
		}
	})
	t.Run("the existing admin name against the derived additional users' Secret", func(t *testing.T) {
		c := adminCfg("mybroker-additional-users", "")
		c.SEMP.AdditionalUsers = []AdditionalUser{{Username: "app", AccessLevel: "read-only", Password: "p"}}
		err := c.Validate(K8s)
		if err == nil || !strings.Contains(err.Error(), "the additional users' Secret") {
			t.Errorf("err = %v, want a collision naming the additional users' Secret", err)
		}
	})
	t.Run("distinct names pass", func(t *testing.T) {
		c := adminCfg("", "pw")
		c.K8s.Secrets.TLS.Existing = "tls-secret"
		if err := c.Validate(K8s); err != nil {
			t.Errorf("distinct names must validate: %v", err)
		}
	})
}

// TestAdditionalUsersSecretNameFollowsTheStates: users in the file derive
// <kubernetes.name>-additional-users; without users a stated name is the CR's reference;
// neither names nothing; a name beside users is refused, naming both keys.
func TestAdditionalUsersSecretNameFollowsTheStates(t *testing.T) {
	users := []AdditionalUser{{Username: "app", AccessLevel: "read-only", Password: "p"}}
	cases := []struct {
		name, existing, want string
		users                []AdditionalUser
		noK8sName            bool
	}{
		{name: "users derive", users: users, want: "mybroker-additional-users"},
		{name: "users beat a stated name", existing: "byo-users", users: users, want: "mybroker-additional-users"},
		{name: "a stated name alone is referenced", existing: "byo-users", want: "byo-users"},
		{name: "neither names nothing"},
		{name: "users but no kubernetes.name derive nothing", users: users, noK8sName: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := validK8sConfig()
			c.SEMP.AdditionalUsers = tc.users
			c.K8s.Secrets.AdditionalUsers.Existing = tc.existing
			if tc.noK8sName {
				c.K8s.Name = ""
			}
			if got := c.AdditionalUsersSecretName(); got != tc.want {
				t.Errorf("AdditionalUsersSecretName() = %q, want %q", got, tc.want)
			}
		})
	}

	c := validK8sConfig()
	c.SEMP.AdditionalUsers = users
	c.K8s.Secrets.AdditionalUsers.Existing = "byo-users"
	err := c.Validate(K8s)
	if err == nil {
		t.Fatal("a Secret name beside semp.additionalUsers must be refused")
	}
	for _, want := range []string{"kubernetes.secrets.additionalUsers.existing", "semp.additionalUsers",
		"mybroker-additional-users"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q should mention %q", err, want)
		}
	}
	// A stated name alone is fine, and is held to the Secret-name rule without echoing it.
	c = validK8sConfig()
	c.K8s.Secrets.AdditionalUsers.Existing = "byo-users"
	if err := c.Validate(K8s); err != nil {
		t.Errorf("a stated name with no users must validate: %v", err)
	}
	c.K8s.Secrets.AdditionalUsers.Existing = "Bad_Name"
	err = c.Validate(K8s)
	if err == nil || !strings.Contains(err.Error(), "kubernetes.secrets.additionalUsers.existing") {
		t.Fatalf("a malformed name must be refused naming the key, got: %v", err)
	}
	if strings.Contains(err.Error(), "Bad_Name") {
		t.Errorf("the error must not echo the name: %v", err)
	}
}

// TestContainersStillRequireTheAdminPassword: none of the Kubernetes states reaches
// docker or podman. There is no operator there to generate a password and no Secret to
// reference, so semp.adminPass stays mandatory.
func TestContainersStillRequireTheAdminPassword(t *testing.T) {
	for _, p := range []Platform{Docker, Podman} {
		c := validContainerConfig(p, "false")
		c.SEMP.AdminPass = ""
		err := c.Validate(p)
		if err == nil || !strings.Contains(err.Error(), "semp.adminPass") {
			t.Errorf("%s: err = %v, want semp.adminPass still required", p, err)
		}
	}
}

// TestOperatorAdminSecretName pins the name the operator generates, which the report,
// the remove warning, the deploy guard and the login read-back all name.
func TestOperatorAdminSecretName(t *testing.T) {
	if got := validK8sConfig().OperatorAdminSecretName(); got != "mybroker-pubsubplus-admin-creds" {
		t.Errorf("OperatorAdminSecretName() = %q, want %q", got, "mybroker-pubsubplus-admin-creds")
	}
}

// TestPSKConfiguredCountsBothSpellings: the CR, the report and the refusal above all ask
// this one question, so they cannot disagree about a key supplied only by variable name.
func TestPSKConfiguredCountsBothSpellings(t *testing.T) {
	c := validK8sConfig()
	if c.PSKConfigured() {
		t.Error("no key configured")
	}
	c.Redundancy.PSKEnv = "PSK"
	if !c.PSKConfigured() {
		t.Error("a variable name is a configured key")
	}
	c.Redundancy.PSKEnv, c.Redundancy.PSK = "", "k"
	if !c.PSKConfigured() {
		t.Error("a literal is a configured key")
	}
}
