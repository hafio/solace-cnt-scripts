package config

import (
	"os"
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// TestPresentProblemsKeepTheValuesPresent: the light check keeps the module's problems on
// the values the Config holds, per platform, and drops the ones on values left empty,
// which only ask for the key to be stated (an empty image.name here). An unknown platform
// has no problems.
func TestPresentProblemsKeepTheValuesPresent(t *testing.T) {
	c := &Config{}
	c.K8s.CLI, c.K8s.Name = "sudo", "Bad_Name"
	c.Docker.Compose, c.Docker.Name, c.Docker.Restart = "v2", "Bad_Name", "sometimes"
	c.Podman.Name, c.Podman.Restart = "Bad_Name", "sometimes"
	for _, tc := range []struct {
		p    Platform
		want []string
	}{
		{K8s, []string{"kubernetes.cli", "kubernetes.name"}},
		{Docker, []string{"docker.compose", "docker.name", "docker.restart"}},
		{Podman, []string{"podman.name", "podman.restart"}},
	} {
		var got []string
		for _, pr := range c.presentProblems(tc.p) {
			got = append(got, pr.Key)
		}
		for _, key := range tc.want {
			if !slices.Contains(got, key) {
				t.Errorf("%s: light problems on %q, want one on %s", tc.p, got, key)
			}
		}
		if slices.Contains(got, "image.name") {
			t.Errorf("%s: an empty image.name only asks to be stated, which the light check does not ask", tc.p)
		}
		if all := len(c.sharedProblems(tc.p)); all <= len(got) {
			t.Errorf("%s: the full check finds %d problems, want more than the light check's %d", tc.p, all, len(got))
		}
	}
	if ps := c.presentProblems(Platform("nope")); len(ps) != 0 {
		t.Errorf("an unknown platform has no problems, got %v", ps)
	}
}

// TestPresentReadsTheKeyPath: present follows a key path through mappings and list
// indexes, and a value is present when it is a non-empty scalar or a non-empty list or
// mapping; a missing key, a bad index or a path through a scalar is not present.
func TestPresentReadsTheKeyPath(t *testing.T) {
	var doc yaml.Node
	if err := yaml.Unmarshal([]byte("a:\n  s: x\n  e: \"\"\n  n: null\n  l:\n  - p: 1\n    q:\n    - z\n  m: {}\n"), &doc); err != nil {
		t.Fatal(err)
	}
	for key, want := range map[string]bool{
		"a.s": true, "a.e": false, "a.n": false, "a.l": true, "a.l[0].p": true, "a.l[0].q[0]": true,
		"a.m": false, "a.x": false, "a.l[1]": false, "a.l[x]": false, "a.s.t": false, "a.s[0]": false,
	} {
		if got := present(&doc, key); got != want {
			t.Errorf("present(%q) = %v, want %v", key, got, want)
		}
	}
	if present(&yaml.Node{Kind: yaml.DocumentNode}, "a") {
		t.Error("an empty document holds nothing")
	}
}

// TestLoadLightRefusesAnInjectedPullPolicy: `broker remove` on Kubernetes loads light and
// pipes the CR it renders into `kubectl delete -f -`, and the CR writes
// kubernetes.imagePullPolicy as-is. A value carrying a second manifest would delete that
// manifest's object too, so the light load holds the present value to its grammar, names
// the key and never shows the value.
func TestLoadLightRefusesAnInjectedPullPolicy(t *testing.T) {
	body := "kubernetes:\n  name: b\n  namespace: ns\n" +
		"  imagePullPolicy: \"IfNotPresent\\n---\\napiVersion: v1\\nkind: Namespace\\nmetadata:\\n  name: payments\"\n"
	_, err := LoadLight(writeTempYAML(t, body), K8s)
	if err == nil || !strings.Contains(err.Error(), "kubernetes.imagePullPolicy") {
		t.Fatalf("err = %v, want a refusal naming kubernetes.imagePullPolicy", err)
	}
	if strings.Contains(err.Error(), "payments") {
		t.Errorf("the refusal must not show the value: %v", err)
	}
}

// TestLoadLightHoldsThisToolsOwnValues: the values only this tool has are held to their
// grammars on the light load too, each only when present -- the operator namespace the
// operator bundle writes, a Service port name and the update strategy the CR writes, the
// core-dump limit the compose file writes, an additional username that names a podman
// secret remove deletes, a node name (also held to the module's host-name rule), the data
// directory (also held to the module's mount-source rule for its sink), readOnlyRoot true and
// a podAntiAffinity beside the default spread, both refused as keys this tool cannot apply.
func TestLoadLightHoldsThisToolsOwnValues(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	for _, tc := range []struct {
		p    Platform
		body string
		key  string
	}{
		{K8s, "kubernetes:\n  operator:\n    namespace: Bad_NS\n", "kubernetes.operator.namespace"},
		{K8s, "kubernetes:\n  updateStrategy: rollingUpdate\n", "kubernetes.updateStrategy"},
		{K8s, "kubernetes:\n  service:\n    ports:\n    - name: Bad_Name\n      port: 55555\n",
			"kubernetes.service.ports[0].name"},
		{K8s, "kubernetes:\n  secrets:\n    tls:\n      existing: \"byo\\n---\"\n", "kubernetes.secrets.tls.existing"},
		{Docker, "docker:\n  ulimits:\n    core: \"-1\\nprivileged: true\"\n", "docker.ulimits.core"},
		{Podman, "semp:\n  additionalUsers:\n  - username: \"app; rm\"\n", "semp.additionalUsers[0].username"},
		{Docker, "redundancy:\n  primary:\n    name: Pri_Host\n", "redundancy.primary.name"},
		{Docker, "redundancy:\n  primary:\n    name: pri-\n", "redundancy.primary.name"},
		{Podman, "redundancy:\n  backup:\n    name: -bkp\n", "redundancy.backup.name"},
		{Docker, "docker:\n  dataDir: /srv/data:/etc\n", "docker.dataDir"},
		{Podman, "podman:\n  dataDir: /srv/data:/etc\n", "podman.dataDir"},
		{Docker, "docker:\n  readOnlyRoot: true\n", "docker.readOnlyRoot"},
		{Podman, "podman:\n  readOnlyRoot: true\n", "podman.readOnlyRoot"},
		{K8s, "kubernetes:\n  placement:\n    podAntiAffinity:\n    - topologyKey: kubernetes.io/hostname\n",
			"kubernetes.placement.podAntiAffinity"},
	} {
		_, err := LoadLight(writeTempYAML(t, tc.body), tc.p)
		if err == nil || !strings.Contains(err.Error(), tc.key) {
			t.Errorf("%s %q: err = %v, want a refusal naming %s", tc.p, tc.body, err, tc.key)
		}
	}
}

// TestLoadLightRequiresAnAbsoluteDataDir: remove --delete-data empties the data directory
// with find, so the light load refuses a relative one, one starting with '-', which find
// would read as an expression, and the file system root however it is spelled.
func TestLoadLightRequiresAnAbsoluteDataDir(t *testing.T) {
	for _, dir := range []string{"-delete", "data/solace", "/", "/opt/.."} {
		_, err := LoadLight(writeTempYAML(t, "docker:\n  dataDir: "+dir+"\n"), Docker)
		if err == nil || !strings.Contains(err.Error(), "docker.dataDir must be an absolute path") {
			t.Errorf("dataDir %q: err = %v, want the absolute-path refusal", dir, err)
		}
	}
}

// TestLoadLightHoldsTheNodeAffinityOperator: the CR writes a node-affinity operator bare,
// and the light remove pipes the CR into kubectl delete, so the light load holds every
// operator stated to the enum, naming the key without the value. The rules across a
// term's keys (values for In) stay with Validate.
func TestLoadLightHoldsTheNodeAffinityOperator(t *testing.T) {
	const payload = "\"In\\n---\\napiVersion: v1\\nkind: Namespace\\nmetadata:\\n  name: payments\\nx: |1\""
	for _, tc := range []struct{ body, key string }{
		{"kubernetes:\n  placement:\n    nodeAffinity:\n      required:\n      - key: zone\n        operator: " +
			payload + "\n        values:\n        - a\n", "kubernetes.placement.nodeAffinity.required[0].operator"},
		{"kubernetes:\n  placement:\n    nodeAffinity:\n      preferred:\n      - weight: 10\n        match:\n" +
			"        - key: zone\n          operator: " + payload + "\n",
			"kubernetes.placement.nodeAffinity.preferred[0].match[0].operator"},
	} {
		_, err := LoadLight(writeTempYAML(t, tc.body), K8s)
		if err == nil || !strings.Contains(err.Error(), tc.key+" is invalid") {
			t.Errorf("err = %v, want a refusal naming %s", err, tc.key)
		}
		if err != nil && strings.Contains(err.Error(), "payments") {
			t.Errorf("the refusal must not show the value: %v", err)
		}
	}
	body := "kubernetes:\n  name: b\n  namespace: ns\n  placement:\n    nodeAffinity:\n      required:\n" +
		"      - key: zone\n        operator: In\n"
	if _, err := LoadLight(writeTempYAML(t, body), K8s); err != nil {
		t.Errorf("an operator in the enum must load, values or not: %v", err)
	}
}

// TestLoadLightLeavesAnUnsetVariableEmpty: a light command needs only the keys it uses,
// so a ...Env key naming a variable this shell has not set loads with its field empty.
// UnsetSecret tells a command that uses the value why, naming the key; the material still
// counts as stated, so remove deletes the Secret deploy built from it. The full load
// refuses the same file.
func TestLoadLightLeavesAnUnsetVariableEmpty(t *testing.T) {
	const name = "SOLACE_UTIL_TEST_UNSET_SECRET"
	t.Setenv(name, "")
	if err := os.Unsetenv(name); err != nil {
		t.Fatal(err)
	}
	path := writeTempYAML(t, "kubernetes:\n  name: b\n  namespace: ns\nsemp:\n  adminPassEnv: "+name+"\n")
	c, err := LoadLight(path, K8s)
	if err != nil {
		t.Fatalf("LoadLight: %v", err)
	}
	if c.SEMP.AdminPass != "" {
		t.Error("an unset variable must leave semp.adminPass empty")
	}
	if err := c.UnsetSecret(&c.SEMP.AdminPass); err == nil || !strings.Contains(err.Error(), "semp.adminPassEnv") {
		t.Errorf("UnsetSecret = %v, want the error naming semp.adminPassEnv", err)
	}
	if err := c.UnsetSecret(&c.SEMP.MonitorPass); err != nil {
		t.Errorf("a field with no ...Env key is not unset: %v", err)
	}
	if !c.ManagesAdminSecret() || c.AdminSecretName() != "b-admin" {
		t.Errorf("semp.adminPassEnv states the material: manages %v, name %q", c.ManagesAdminSecret(),
			c.AdminSecretName())
	}
	pull := &Config{}
	pull.K8s.Name = "b"
	pull.Image.UserEnv, pull.Image.PassEnv = name, name
	if !pull.ManagesImagePullSecret() || pull.ImagePullSecretName() != "b-image-pull" {
		t.Errorf("image.userEnv and image.passEnv state the material: manages %v, name %q",
			pull.ManagesImagePullSecret(), pull.ImagePullSecretName())
	}
	if _, err := Load(path, K8s); err == nil || !strings.Contains(err.Error(), "semp.adminPassEnv") {
		t.Errorf("the full load must refuse the unset variable: %v", err)
	}
}

// TestLoadLightKeepsTheFilesOwnReferenceMistakes: both keys of a secret set, or a
// malformed variable name, is the file's own mistake whatever the shell holds, so the
// light load still refuses it.
func TestLoadLightKeepsTheFilesOwnReferenceMistakes(t *testing.T) {
	for _, body := range []string{
		"semp:\n  adminPass: pw\n  adminPassEnv: SOME_NAME\n",
		"semp:\n  adminPassEnv: \"$NAME\"\n",
	} {
		if _, err := LoadLight(writeTempYAML(t, body), Docker); err == nil ||
			!strings.Contains(err.Error(), "semp.adminPassEnv") {
			t.Errorf("%q: err = %v, want a refusal naming semp.adminPassEnv", body, err)
		}
	}
}
