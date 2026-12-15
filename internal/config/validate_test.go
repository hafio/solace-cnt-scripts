package config

import (
	"fmt"
	"strconv"
	"strings"
	"testing"

	"github.com/hafio/go-deploy-utility/envblock"
)

// These pin the rules this tool keeps of its own, in validateOwn (validate.go), which run
// only after the shared module has accepted the keys both tools share. Each has a refused
// row and a passing row, and every refusal names the full key path and never the value.
// The module's own rules are proved by the module's tests and by the rows in
// config_test.go that show a refusal reaching Validate; the replication rules are in
// replication_test.go, the secret-name rules in adminsecret_test.go, imagepullsecret_test.go
// and tlssecret_test.go, and the cpuset rules in scaling_test.go.

// engineOf is the node keys docker and podman share, of the container platform p.
func engineOf(c *Config, p Platform) *Engine {
	if p == Podman {
		return &c.Podman.Engine
	}
	return &c.Docker.Engine
}

// TestOwnRuleNodeNames: a node name is the broker's routername, so it holds only
// lower-case letters, digits, '-' and '.'. An upper-case letter is refused and the value
// is never lower-cased, so the file says exactly what is deployed; the refusal names the
// role's key and does not show the name. The name is also the container's host name, so the
// module's RFC 1123 rule holds it too: a label that starts or ends with '-' or is empty is
// refused. Standalone holds a written name to the same rules and may leave it out.
// Kubernetes never reads the three names.
func TestOwnRuleNodeNames(t *testing.T) {
	roles := []struct {
		field string
		set   func(*Config, string)
		get   func(*Config) string
	}{
		{"redundancy.primary.name", func(c *Config, v string) { c.Redundancy.Primary.Name = v },
			func(c *Config) string { return c.Redundancy.Primary.Name }},
		{"redundancy.backup.name", func(c *Config, v string) { c.Redundancy.Backup.Name = v },
			func(c *Config) string { return c.Redundancy.Backup.Name }},
		{"redundancy.monitor.name", func(c *Config, v string) { c.Redundancy.Monitor.Name = v },
			func(c *Config) string { return c.Redundancy.Monitor.Name }},
	}
	for _, p := range []Platform{Docker, Podman} {
		for _, r := range roles {
			for _, good := range []string{"solace-p", "node1", "mq.east-1", "a"} {
				c := validContainerConfig(p, "true")
				r.set(c, good)
				if err := c.Validate(p); err != nil {
					t.Errorf("%s: %s = %q must be accepted: %v", p, r.field, good, err)
				}
			}
			for _, bad := range []string{"Solace-P", "solace_p", "solace p", "node/1", "n\u00f6de", "-solace", "broker-", "a..b",
				"mq.-1"} {
				c := validContainerConfig(p, "true")
				r.set(c, bad)
				err := c.Validate(p)
				if err == nil {
					t.Errorf("%s: %s = %q must be refused", p, r.field, bad)
					continue
				}
				if !strings.Contains(err.Error(), r.field) {
					t.Errorf("%s: error %q should name %s", p, err, r.field)
				}
				if strings.Contains(err.Error(), bad) {
					t.Errorf("%s: error %q must not show the name", p, err)
				}
				if got := r.get(c); got != bad {
					t.Errorf("%s: %s was rewritten to %q; a name is refused, never lower-cased", p, r.field, got)
				}
			}
		}
		// Standalone: a written name is held to the rule, an empty one is left to the host.
		c := validContainerConfig(p, "false")
		c.Redundancy.Primary.Name = "Solace-P"
		if err := c.Validate(p); err == nil || !strings.Contains(err.Error(), "redundancy.primary.name") {
			t.Errorf("%s standalone: err = %v, want a refusal naming redundancy.primary.name", p, err)
		}
		c.Redundancy.Primary.Name = ""
		if err := c.Validate(p); err != nil {
			t.Errorf("%s standalone: an empty name is filled from the host, not refused: %v", p, err)
		}
	}

	// Kubernetes names the pods off kubernetes.name and reads none of the three.
	c := validK8sConfig()
	c.Redundancy.Primary.Name = "Bad_Name"
	if err := c.Validate(K8s); err != nil {
		t.Errorf("kubernetes does not read redundancy.primary.name: %v", err)
	}
}

// TestOwnRuleAdditionalUsername: the name of a broker CLI user starts with a lower-case
// letter, then lower-case letters, digits, '-' and '.', 1 to 32 characters. The refusal
// names the entry's key and not the name, which is never lower-cased.
func TestOwnRuleAdditionalUsername(t *testing.T) {
	user := func(name string) []AdditionalUser {
		return []AdditionalUser{{Username: name, AccessLevel: "read-only", Password: "p"}}
	}
	for _, p := range []Platform{K8s, Docker, Podman} {
		for _, good := range []string{"bob", "a", "u2", strings.Repeat("a", 32)} {
			c := validPlatformConfig(p)
			c.SEMP.AdditionalUsers = user(good)
			if err := c.Validate(p); err != nil {
				t.Errorf("%s: username %q must be accepted: %v", p, good, err)
			}
		}
		for _, bad := range []string{"Bob", "1bob", "bob_x", "bo b", strings.Repeat("a", 33)} {
			c := validPlatformConfig(p)
			c.SEMP.AdditionalUsers = user(bad)
			err := c.Validate(p)
			if err == nil {
				t.Errorf("%s: username %q must be refused", p, bad)
				continue
			}
			if !strings.Contains(err.Error(), "semp.additionalUsers[0].username") {
				t.Errorf("%s: error %q should name semp.additionalUsers[0].username", p, err)
			}
			if strings.Contains(err.Error(), bad) {
				t.Errorf("%s: error %q must not show the name", p, err)
			}
		}
		c := validPlatformConfig(p)
		c.SEMP.AdditionalUsers = user("  ")
		if err := c.Validate(p); err == nil || !strings.Contains(err.Error(), "semp.additionalUsers[0].username must be set") {
			t.Errorf("%s: a blank username: err = %v, want it required by key", p, err)
		}
	}
	// Containers take '.' and '-' in the name; Kubernetes projects the name into an
	// environment variable, which takes neither (the rule that differs by platform).
	c := validContainerConfig(Docker, "false")
	c.SEMP.AdditionalUsers = user("ops-team.1")
	if err := c.Validate(Docker); err != nil {
		t.Errorf("a name with '-' and '.' must be accepted on docker: %v", err)
	}
	c = validK8sConfig()
	c.SEMP.AdditionalUsers = user("ops-team.1")
	if err := c.Validate(K8s); err == nil || !strings.Contains(err.Error(), "semp.additionalUsers[0].username") {
		t.Errorf("a name with '-' and '.' must be refused on kubernetes naming the key, got: %v", err)
	}
}

// TestOwnRuleK8sService holds kubernetes.service to the rules beyond the module's: every
// port entry has a name that is a Kubernetes port name (at most 15 characters, a letter in
// it), no two entries share a container port (targetPort, or port when it is 0), the
// MetalLB keys are only for the LoadBalancer type, and an annotation has a key.
func TestOwnRuleK8sService(t *testing.T) {
	withPorts := func(ports ...envblock.ServicePort) *Config {
		c := validK8sConfig()
		c.K8s.Service.Ports = ports
		return c
	}
	t.Run("ports that pass", func(t *testing.T) {
		c := withPorts(
			envblock.ServicePort{Name: "tcp-smf", Port: 55555},
			envblock.ServicePort{Name: "tcp-smfssl", Port: 55443},
			envblock.ServicePort{Name: "tcp-web", Port: 8080, TargetPort: 8008},
		)
		if err := c.Validate(K8s); err != nil {
			t.Errorf("distinct container ports with port names must validate: %v", err)
		}
	})
	for _, tc := range []struct {
		name  string
		ports []envblock.ServicePort
		want  string
	}{
		{"a single entry with no name", []envblock.ServicePort{{Port: 55555}},
			"kubernetes.service.ports[0].name is empty"},
		{"a name longer than a port name may be", []envblock.ServicePort{{Name: "tcp-smf-compress", Port: 55003}},
			"kubernetes.service.ports[0].name"},
		{"a name with no letter", []envblock.ServicePort{{Name: "5555", Port: 5555}},
			"kubernetes.service.ports[0].name"},
		{"the same container port by targetPort", []envblock.ServicePort{
			{Name: "smf", Port: 55555}, {Name: "smf-tls", Port: 55443, TargetPort: 55555}},
			"kubernetes.service.ports[1] has the same container port as kubernetes.service.ports[0]"},
		{"the same container port on another protocol", []envblock.ServicePort{
			{Name: "first", Port: 5000}, {Name: "second", Port: 5001, TargetPort: 5000, Protocol: "UDP"}},
			"kubernetes.service.ports[1] has the same container port as kubernetes.service.ports[0]"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := withPorts(tc.ports...).Validate(K8s)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("err = %v, want it to contain %q", err, tc.want)
			}
		})
	}

	for _, typ := range []string{"ClusterIP", "NodePort"} {
		for _, key := range []struct {
			field string
			set   func(*Config)
		}{
			{"kubernetes.service.loadBalancer.ip", func(c *Config) { c.K8s.Service.LoadBalancer.IP = "10.0.0.5" }},
			{"kubernetes.service.loadBalancer.ipPool", func(c *Config) { c.K8s.Service.LoadBalancer.IPPool = "pool-a" }},
		} {
			c := validK8sConfig()
			c.K8s.Service.Type = typ
			key.set(c)
			err := c.Validate(K8s)
			if err == nil {
				t.Errorf("type %s with %s must be refused", typ, key.field)
				continue
			}
			for _, want := range []string{key.field, "kubernetes.service.type"} {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("type %s: error %q should name %s", typ, err, want)
				}
			}
		}
	}
	c := validK8sConfig()
	c.K8s.Service.Type = "LoadBalancer"
	c.K8s.Service.LoadBalancer.IP, c.K8s.Service.LoadBalancer.IPPool = "10.0.0.5", "pool-a"
	if err := c.Validate(K8s); err != nil {
		t.Errorf("the MetalLB keys with the LoadBalancer type must validate: %v", err)
	}
	c = validK8sConfig()
	c.K8s.Service.Type = "ClusterIP"
	if err := c.Validate(K8s); err != nil {
		t.Errorf("a ClusterIP Service with no MetalLB keys must validate: %v", err)
	}

	c = validK8sConfig()
	c.K8s.Service.Annotations = map[string]string{"": "x"}
	if err := c.Validate(K8s); err == nil || !strings.Contains(err.Error(), "kubernetes.service.annotations") {
		t.Errorf("an annotation with an empty key: err = %v, want a refusal naming kubernetes.service.annotations", err)
	}
	c.K8s.Service.Annotations = map[string]string{"metallb.universe.tf/allow-shared-ip": "broker"}
	if err := c.Validate(K8s); err != nil {
		t.Errorf("an annotation with a key must validate: %v", err)
	}
}

// TestOwnRuleK8sSecurityIDs: the module holds each id to a plain number and each pair to
// both-or-neither; this tool refuses an id of 0 in any of the four, which the operator
// would read as its own default rather than as root. The word default on both and a
// number pass.
func TestOwnRuleK8sSecurityIDs(t *testing.T) {
	for _, tc := range []struct {
		field string
		set   func(c *Config, id string)
	}{
		{"kubernetes.securityContext.runAsUser", func(c *Config, id string) {
			c.K8s.SecurityContext.RunAsUser, c.K8s.SecurityContext.FSGroup = id, "1000"
		}},
		{"kubernetes.securityContext.fsGroup", func(c *Config, id string) {
			c.K8s.SecurityContext.RunAsUser, c.K8s.SecurityContext.FSGroup = "1000", id
		}},
		{"kubernetes.containerSecurity.runAsUser", func(c *Config, id string) {
			c.K8s.ContainerSecurity.RunAsUser, c.K8s.ContainerSecurity.RunAsGroup = id, "1000"
		}},
		{"kubernetes.containerSecurity.runAsGroup", func(c *Config, id string) {
			c.K8s.ContainerSecurity.RunAsUser, c.K8s.ContainerSecurity.RunAsGroup = "1000", id
		}},
	} {
		c := validK8sConfig()
		tc.set(c, "0")
		err := c.Validate(K8s)
		if err == nil || !strings.Contains(err.Error(), tc.field+" is 0") {
			t.Errorf("%s = 0: err = %v, want a refusal naming the key", tc.field, err)
		}
		for _, id := range []string{"1000", "1000001"} {
			c := validK8sConfig()
			tc.set(c, id)
			if err := c.Validate(K8s); err != nil {
				t.Errorf("%s = %s must be accepted: %v", tc.field, id, err)
			}
		}
	}
	c := validK8sConfig()
	c.K8s.SecurityContext.RunAsUser, c.K8s.SecurityContext.FSGroup = "default", "default"
	c.K8s.ContainerSecurity.RunAsUser, c.K8s.ContainerSecurity.RunAsGroup = "default", "default"
	if err := c.Validate(K8s); err != nil {
		t.Errorf("the word default on both ids of each pair must validate: %v", err)
	}
}

// TestOwnRuleImageTagIsNotADigest: the module reads a tag that starts with sha256: as a
// digest and accepts it; this tool writes the repository and the tag apart and reads the
// broker version from the tag, so it refuses one on every platform, naming image.tag and
// not showing the digest.
func TestOwnRuleImageTagIsNotADigest(t *testing.T) {
	digest := "sha256:" + strings.Repeat("a", 64)
	for _, p := range []Platform{K8s, Docker, Podman} {
		for _, good := range []string{"10.26.0.8755", "latest"} {
			c := validPlatformConfig(p)
			c.Image.Tag = good
			if err := c.Validate(p); err != nil {
				t.Errorf("%s: image.tag %q must be accepted: %v", p, good, err)
			}
		}
		c := validPlatformConfig(p)
		c.Image.Tag = digest
		err := c.Validate(p)
		if err == nil || !strings.Contains(err.Error(), "image.tag") {
			t.Errorf("%s: a digest tag: err = %v, want a refusal naming image.tag", p, err)
			continue
		}
		if strings.Contains(err.Error(), strings.Repeat("a", 64)) {
			t.Errorf("%s: the error must not show the digest: %v", p, err)
		}
	}
}

// TestOwnRuleDataDirIsAbsolute: the data directory is the host side of a bind mount and
// what --delete-data empties, so it must be absolute -- a relative one is read by podman as
// a named volume. The refusal names <platform>.dataDir without showing the path; an empty
// one is a missing key.
func TestOwnRuleDataDirIsAbsolute(t *testing.T) {
	for _, p := range []Platform{Docker, Podman} {
		key := platformKey(p) + ".dataDir"
		c := validContainerConfig(p, "false")
		engineOf(c, p).DataDir = "/srv/solace/data"
		if err := c.Validate(p); err != nil {
			t.Errorf("%s: an absolute %s must be accepted: %v", p, key, err)
		}
		engineOf(c, p).DataDir = "data/solace-secret-dir"
		err := c.Validate(p)
		if err == nil || !strings.Contains(err.Error(), key+" must be an absolute path") {
			t.Fatalf("%s: a relative %s: err = %v, want the absolute-path refusal", p, key, err)
		}
		if strings.Contains(err.Error(), "solace-secret-dir") {
			t.Errorf("%s: the error must not show the path: %v", p, err)
		}
		// The root, however it is spelled, is what --delete-data would empty whole.
		for _, root := range []string{"/", "//", "/srv/.."} {
			engineOf(c, p).DataDir = root
			if err := c.Validate(p); err == nil || !strings.Contains(err.Error(), key+" must be an absolute path below") {
				t.Errorf("%s: %s %q: err = %v, want the root refused", p, key, root, err)
			}
		}
		engineOf(c, p).DataDir = ""
		if err := c.Validate(p); err == nil || !strings.Contains(err.Error(), key) {
			t.Errorf("%s: an empty %s: err = %v, want it named as missing", p, key, err)
		}
	}
}

// TestOwnRuleDataDirHoldsTheSinkGrammar: the data directory is written as-is into the compose
// volume (docker) or the quadlet Volume= line (podman), so the module's mount-source rule for
// that sink holds it on top of this tool's own: a ':' after the root would add a field to the
// mount line. The refusal names <platform>.dataDir and does not show the path.
func TestOwnRuleDataDirHoldsTheSinkGrammar(t *testing.T) {
	for _, p := range []Platform{Docker, Podman} {
		key := platformKey(p) + ".dataDir"
		c := validContainerConfig(p, "false")
		engineOf(c, p).DataDir = "/srv/solace-secret-dir:/etc"
		err := c.Validate(p)
		if err == nil || !strings.Contains(err.Error(), key) || !strings.Contains(err.Error(), "':'") {
			t.Fatalf("%s: a ':' in %s: err = %v, want the mount-source refusal naming the key", p, key, err)
		}
		if strings.Contains(err.Error(), "solace-secret-dir") {
			t.Errorf("%s: the error must not show the path: %v", p, err)
		}
	}
}

// TestRefusedWhenItCannotBeApplied: readOnlyRoot true on docker and podman (this tool supports
// no read-only root file system) and kubernetes.placement.podAntiAffinity beside a spread other
// than none are refused, each naming the key (both keys for the second) with what to do.
// False, unstated and spread none pass, and the platform not loaded is not asked.
func TestRefusedWhenItCannotBeApplied(t *testing.T) {
	on, off := true, false
	for _, p := range []Platform{Docker, Podman} {
		key := platformKey(p) + ".readOnlyRoot"
		c := validContainerConfig(p, "false")
		ro := &c.Docker.ReadOnlyRoot
		if p == Podman {
			ro = &c.Podman.ReadOnlyRoot
		}
		*ro = &off
		if err := c.Validate(p); err != nil {
			t.Errorf("%s: %s false must be accepted: %v", p, key, err)
		}
		*ro = &on
		err := c.Validate(p)
		if err == nil || !strings.Contains(err.Error(), key+" is true") || !strings.Contains(err.Error(), "set it to false") {
			t.Errorf("%s: %s true: err = %v, want a refusal naming the key and saying to remove it or set false", p, key, err)
		}
		other := Docker
		if p == Docker {
			other = Podman
		}
		if err := c.refuseUnappliable(other); err != nil {
			t.Errorf("%s: %s true is not asked on %s: %v", p, key, other, err)
		}
	}

	term := []PodAffinityTerm{{TopologyKey: "kubernetes.io/hostname"}}
	for _, spread := range []string{"", "preferred", "required"} {
		c := validK8sConfig()
		c.K8s.Placement.PodAntiAffinity = term
		c.K8s.Placement.Spread = spread
		err := c.Validate(K8s)
		if err == nil || !strings.Contains(err.Error(), "kubernetes.placement.podAntiAffinity") ||
			!strings.Contains(err.Error(), "kubernetes.placement.spread") {
			t.Errorf("spread %q: err = %v, want a refusal naming podAntiAffinity and spread", spread, err)
		}
	}
	c := validK8sConfig()
	c.K8s.Placement.PodAntiAffinity = term
	c.K8s.Placement.Spread = "none"
	if err := c.Validate(K8s); err != nil {
		t.Errorf("podAntiAffinity with spread none must be accepted: %v", err)
	}
	c.K8s.Placement.Spread = "required"
	c.K8s.Placement.PodAntiAffinity = nil
	if err := c.Validate(K8s); err != nil {
		t.Errorf("a spread with no podAntiAffinity must be accepted: %v", err)
	}
}

// TestK8sCRValuesHoldTheirGrammar: the values of this tool's own keys the CR writes bare
// are held to their Kubernetes rules by the full and the light check alike, since the
// light remove pipes the CR into kubectl delete. A newline and a second document on each
// is refused naming the key without the value; the legal forms pass, and the MetalLB
// address is one IP address, or one IPv4 and one IPv6 address joined by a comma.
func TestK8sCRValuesHoldTheirGrammar(t *testing.T) {
	const payload = "x\n---\napiVersion: v1\nkind: Namespace\nmetadata:\n  name: payments"
	type row struct {
		key  string
		set  func(*Config, string)
		body string // the light file, %s taking the value as a YAML double-quoted scalar
	}
	rows := []row{
		{"kubernetes.serviceAccount", func(c *Config, v string) { c.K8s.ServiceAccount = v },
			"kubernetes:\n  serviceAccount: %s\n"},
		{"kubernetes.storage.class", func(c *Config, v string) { c.K8s.Storage.Class = v },
			"kubernetes:\n  storage:\n    class: %s\n"},
		{"kubernetes.storage.customVolumeMount.primary", func(c *Config, v string) {
			c.K8s.Storage.CustomVolumeMount = map[string]string{"primary": v}
		}, "kubernetes:\n  storage:\n    customVolumeMount:\n      primary: %s\n"},
		{"kubernetes.placement.antiAffinityNamespaces[1]", func(c *Config, v string) {
			c.K8s.Placement.AntiAffinityNS = []string{"sol-ns", v}
		}, "kubernetes:\n  placement:\n    antiAffinityNamespaces:\n    - sol-ns\n    - %s\n"},
		{"kubernetes.service.loadBalancer.ip", func(c *Config, v string) { c.K8s.Service.LoadBalancer.IP = v },
			"kubernetes:\n  service:\n    loadBalancer:\n      ip: %s\n"},
		{"kubernetes.service.loadBalancer.ipPool", func(c *Config, v string) { c.K8s.Service.LoadBalancer.IPPool = v },
			"kubernetes:\n  service:\n    loadBalancer:\n      ipPool: %s\n"},
	}
	refused := func(how, key, v string, err error) {
		t.Helper()
		if err == nil || !strings.Contains(err.Error(), key+" is invalid (the value is not shown)") {
			t.Errorf("%s: %s %q: err = %v, want a refusal naming the key", how, key, v, err)
		}
		if err != nil && strings.Contains(err.Error(), "payments") {
			t.Errorf("%s: %s: the refusal must not show the value: %v", how, key, err)
		}
	}
	for _, r := range rows {
		c := validK8sConfig()
		r.set(c, payload)
		refused("Validate", r.key, payload, c.Validate(K8s))
		_, err := LoadLight(writeTempYAML(t, fmt.Sprintf(r.body, strconv.Quote(payload))), K8s)
		refused("LoadLight", r.key, payload, err)
	}

	c := validK8sConfig()
	c.K8s.ServiceAccount = "solace-sa.v1"
	c.K8s.Placement.AntiAffinityNS = []string{"sol-ns", "ns-b"}
	c.K8s.Service.LoadBalancer.IPPool = "pool-a.example"
	if err := c.Validate(K8s); err != nil {
		t.Errorf("legal values were refused: %v", err)
	}
	c.K8s.Storage.CustomVolumeMount = map[string]string{"primary": "data-p", "backup": "data-b", "monitor": "data-m"}
	if err := c.Validate(K8s); err != nil {
		t.Errorf("legal claims were refused: %v", err)
	}
	c = validK8sConfig()
	c.K8s.Storage.Class = "fast-ssd.example.com"
	if err := c.Validate(K8s); err != nil {
		t.Errorf("a legal storage class was refused: %v", err)
	}
	for _, ip := range []string{"192.0.2.10", "2001:db8::10", "192.0.2.10,2001:db8::10", "2001:db8::10,192.0.2.10"} {
		c.K8s.Service.LoadBalancer.IP = ip
		if err := c.Validate(K8s); err != nil {
			t.Errorf("loadBalancer.ip %q was refused: %v", ip, err)
		}
	}
	for _, ip := range []string{"192.0.2.10,192.0.2.11", "2001:db8::1,2001:db8::2", "fe80::1%eth0",
		"192.0.2.1,2001:db8::1,10.0.0.1", "192.0.2.10 ", "192.0.2.256", "lb.example.com", "192.0.2.10,"} {
		c.K8s.Service.LoadBalancer.IP = ip
		refused("Validate", "kubernetes.service.loadBalancer.ip", ip, c.Validate(K8s))
	}
	for _, pool := range []string{"pool_a", "Pool"} {
		c = validK8sConfig()
		c.K8s.Service.LoadBalancer.IPPool = pool
		refused("Validate", "kubernetes.service.loadBalancer.ipPool", pool, c.Validate(K8s))
	}
}

// TestOwnRuleHealthCheckVersionGate: the built-in readiness probe needs a broker that
// serves /health-check/readiness (10.26 or later). Enabled with no cmd it is refused for
// an older tag and for one whose version cannot be read, naming <platform>.healthCheck and
// the way out (cmd); an explicit cmd is the operator's own probe and is not gated, and a
// disabled block is legal on any tag.
func TestOwnRuleHealthCheckVersionGate(t *testing.T) {
	enabled := func(p Platform, tag string) *Config {
		c := validContainerConfig(p, "true")
		c.Image.Tag = tag
		engineOf(c, p).HealthCheck.Enabled = true
		return c
	}
	for _, p := range []Platform{Docker, Podman} {
		field := platformKey(p) + ".healthCheck"
		for _, ok := range []string{"10.26.0.5", "11.1.0.0"} {
			if err := enabled(p, ok).Validate(p); err != nil {
				t.Errorf("%s: tag %s must be accepted with the built-in probe: %v", p, ok, err)
			}
		}
		for _, tc := range []struct{ tag, want string }{
			{"10.25.1.4", "older than 10.26"},
			{"latest", "cannot be read from image.tag"},
		} {
			err := enabled(p, tc.tag).Validate(p)
			if err == nil {
				t.Errorf("%s: tag %s must be refused with the built-in probe", p, tc.tag)
				continue
			}
			for _, want := range []string{field + " is enabled with no cmd", tc.want, field + ".cmd"} {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("%s: tag %s: error %q should mention %q", p, tc.tag, err, want)
				}
			}
		}
		c := enabled(p, "9.13.1.4")
		engineOf(c, p).HealthCheck.Cmd = []string{"curl", "-fs", "http://localhost:8080/SEMP/v2/monitor"}
		if err := c.Validate(p); err != nil {
			t.Errorf("%s: an explicit cmd must not be version-gated: %v", p, err)
		}
		c = validContainerConfig(p, "true")
		c.Image.Tag = "9.13.1.4"
		if err := c.Validate(p); err != nil {
			t.Errorf("%s: a disabled health check must validate on any tag: %v", p, err)
		}
	}
}

// TestOwnRulesWaitForTheModule: this tool's own rules run only on a file the shared module
// accepted. A file with a module problem and an own-rule problem gets the module's list
// (every problem at once, counted) and not the own rule's refusal; fixing the module's
// problems lets the own rule speak.
func TestOwnRulesWaitForTheModule(t *testing.T) {
	c := validK8sConfig()
	// An own-rule refusal and a module problem, together.
	c.Image.Tag = "sha256:" + strings.Repeat("a", 64)
	c.K8s.Name = "Bad_Name"
	err := c.Validate(K8s)
	if err == nil || !strings.Contains(err.Error(), "the env file has 1 problem") ||
		!strings.Contains(err.Error(), "kubernetes.name") {
		t.Fatalf("err = %v, want the module's one problem on kubernetes.name", err)
	}
	if strings.Contains(err.Error(), "digest") {
		t.Errorf("the own rule must not run while the module has a problem: %v", err)
	}

	c.K8s.Namespace = "Bad_NS"
	err = c.Validate(K8s)
	if err == nil || strings.Contains(err.Error(), "the env file has 1 problem") ||
		!strings.Contains(err.Error(), "kubernetes.name") || !strings.Contains(err.Error(), "kubernetes.namespace") {
		t.Errorf("err = %v, want both module problems at once", err)
	}

	c.K8s.Name, c.K8s.Namespace = "mybroker", "sol-ns"
	err = c.Validate(K8s)
	if err == nil || !strings.Contains(err.Error(), "image.tag holds a digest") {
		t.Errorf("err = %v, want the own rule once the module is satisfied", err)
	}
}
