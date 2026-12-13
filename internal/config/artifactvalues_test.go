package config

import (
	"strings"
	"testing"
)

// artifactInjections are values that would restructure the artifact they land in if
// written as-is: a new quadlet key, a new quadlet section with a command systemd
// runs, a new YAML key, a new YAML document, and a compose interpolation that
// expands one of the secrets in the compose child's environment.
var artifactInjections = []string{
	"8080:8080\nPodmanArgs=--privileged",
	"8080:8080\n[Service]\nExecStartPre=/bin/sh -c id",
	"5s\n    cap_add: [ALL]",
	"latest\n---\nkind: Secret",
	"${SOLACE_ADMIN_PASSWORD}",
}

// The image reference, the time zone, the network ports and the health-check times of
// the broker are the shared module's to check (shared.go) and its tests prove them; what
// is pinned here is this tool's own values that reach an artifact as written: the core
// limit, the operator image and resources, the storage sizes and the watch list.

// validPlatformConfig is the valid fixture for p from the per-platform builders.
func validPlatformConfig(p Platform) *Config {
	if p == K8s {
		return validK8sConfig()
	}
	return validContainerConfig(p, "false")
}

// TestValidateContainerArtifactValues covers ulimits.core through Validate on both
// engines: it must be -1 or a byte count that fits an int64, with injections refused like
// any other malformed value, and the refusal names <platform>.ulimits.core without showing
// the value. The defaults ApplyDefaults fills pass.
func TestValidateContainerArtifactValues(t *testing.T) {
	for _, p := range []Platform{Docker, Podman} {
		field := platformKey(p) + ".ulimits.core"
		if err := validContainerConfig(p, "false").Validate(p); err != nil {
			t.Fatalf("%s: the defaults must validate: %v", p, err)
		}
		for _, v := range []string{"-1", "0", "1073741824", "9223372036854775807"} {
			c := validContainerConfig(p, "false")
			engineOf(c, p).Ulimits.Core = v
			if err := c.Validate(p); err != nil {
				t.Errorf("%s = %q must be accepted: %v", field, v, err)
			}
		}
		for _, v := range []string{"unlimited", "infinity", "-2", "+1", "007", "1k", "1G", "1 024", " 0", "0.5",
			"9223372036854775808", "0\n[Service]\nExecStartPre=/bin/true", "-1\n    cap_add: [ALL]"} {
			c := validContainerConfig(p, "false")
			engineOf(c, p).Ulimits.Core = v
			err := c.Validate(p)
			if err == nil {
				t.Errorf("%s = %q must be refused", field, v)
				continue
			}
			for _, want := range []string{field, "-1"} {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("error %q should name %s", err, want)
				}
			}
		}
		// The message no longer echoes the value: an injection must not reach a log line.
		for _, v := range []string{"9223372036854775808", "0\n[Service]\nExecStartPre=/bin/true"} {
			c := validContainerConfig(p, "false")
			engineOf(c, p).Ulimits.Core = v
			if err := c.Validate(p); err == nil || strings.Contains(err.Error(), v) {
				t.Errorf("%s = %q: err = %v, want a refusal that does not show the value", field, v, err)
			}
		}
	}
}

// TestValidateK8sOperatorImage holds the operator image, the module's three-part
// reference (registry, name, tag), to the module's rules for each part, checked as
// kubernetes.operator.image.<part>. A tag that starts with sha256: is a digest and
// must be 64 lower-case hex digits. Every injection is refused in every part.
func TestValidateK8sOperatorImage(t *testing.T) {
	digest := "sha256:" + strings.Repeat("a", 64)
	for _, f := range []struct {
		name string
		set  func(*Config, string)
		good []string
		bad  []string
	}{
		{"kubernetes.operator.image.registry", func(c *Config, v string) { c.K8s.Operator.Image.Registry = v },
			[]string{"registry.example.com", "localhost:5000", "10.0.0.5:5000", "ghcr.io"},
			[]string{"https://registry.example.com", "registry.example.com/", "-registry", "reg istry", "reg:port"}},
		{"kubernetes.operator.image.name", func(c *Config, v string) { c.K8s.Operator.Image.Name = v },
			[]string{"solace/pubsubplus-eventbroker-operator", "solace/op", "team/sub/op-1"},
			[]string{"Solace/Op", "solace//op", "/solace", "solace/", "-solace", "solace op", "ghcr.io/solace/op"}},
		{"kubernetes.operator.image.tag", func(c *Config, v string) { c.K8s.Operator.Image.Tag = v },
			[]string{"1.4.2", "latest", "v1_2-rc.3", digest},
			[]string{"-rc", ".hidden", "1 0", "sha256:abc", strings.Repeat("a", 129)}},
	} {
		for _, v := range f.good {
			c := validK8sConfig()
			f.set(c, v)
			if err := c.Validate(K8s); err != nil {
				t.Errorf("%s = %q must be accepted: %v", f.name, v, err)
			}
		}
		for _, v := range append(append([]string{}, f.bad...), artifactInjections...) {
			c := validK8sConfig()
			f.set(c, v)
			err := c.Validate(K8s)
			if err == nil {
				t.Errorf("%s = %q must be refused", f.name, v)
				continue
			}
			if !strings.Contains(err.Error(), f.name) {
				t.Errorf("error %q should name %s", err, f.name)
			}
		}
	}
}

// TestValidateK8sArtifactValues covers the Kubernetes values text/template and the CR
// renderer substitute raw: the operator's cpu and memory and the two storage sizes
// (Kubernetes quantities, no sign or exponent), and every watchNamespaces entry (a
// DNS-1123 label, after the same trimming the watch list gets). Each refusal names the
// full key path; a quantity is never shown back.
func TestValidateK8sArtifactValues(t *testing.T) {
	for _, f := range []struct {
		name string
		set  func(*Config, string)
		good []string
		bad  []string
	}{
		{"kubernetes.operator.resources.cpu", func(c *Config, v string) { c.K8s.Operator.Resources.CPU = v },
			[]string{"500m", "1", "1.5", ".5"}, []string{"-1", "1e3", "500 m", "m", "1.", "0x10"}},
		{"kubernetes.operator.resources.memory", func(c *Config, v string) { c.K8s.Operator.Resources.Memory = v },
			[]string{"512Mi", "1Gi", "1G", "268435456"}, []string{"512MB", "512mi", "Mi", "+512Mi"}},
		{"kubernetes.storage.msgNodeSize", func(c *Config, v string) { c.K8s.Storage.MsgNodeSize = v },
			[]string{"30Gi", "1Ti", "500G"}, []string{"30 Gi", "30GiB", "-30Gi"}},
		{"kubernetes.storage.monNodeSize", func(c *Config, v string) { c.K8s.Storage.MonNodeSize = v },
			[]string{"5Gi"}, []string{"5gb"}},
	} {
		for _, v := range f.good {
			c := validK8sConfig()
			f.set(c, v)
			if err := c.Validate(K8s); err != nil {
				t.Errorf("%s = %q must be accepted: %v", f.name, v, err)
			}
		}
		for _, v := range append(append([]string{}, f.bad...), artifactInjections...) {
			c := validK8sConfig()
			f.set(c, v)
			err := c.Validate(K8s)
			if err == nil {
				t.Errorf("%s = %q must be refused", f.name, v)
				continue
			}
			if !strings.Contains(err.Error(), f.name) {
				t.Errorf("error %q should name %s", err, f.name)
			}
		}
		for _, v := range artifactInjections {
			c := validK8sConfig()
			f.set(c, v)
			if err := c.Validate(K8s); err == nil || strings.Contains(err.Error(), v) {
				t.Errorf("%s = %q: err = %v, want a refusal that does not show the value", f.name, v, err)
			}
		}
	}

	for _, good := range []string{"", "team-a", "team-a, team-b", "team-a,,team-b,"} {
		c := validK8sConfig()
		c.K8s.Operator.WatchNamespaces = good
		if err := c.Validate(K8s); err != nil {
			t.Errorf("watchNamespaces %q must be accepted: %v", good, err)
		}
	}
	for _, bad := range []string{"team-a,Team-B", "team_a", "team-a\"\n  - name: X", "team-a\n---\nkind: Secret"} {
		c := validK8sConfig()
		c.K8s.Operator.WatchNamespaces = bad
		err := c.Validate(K8s)
		if err == nil || !strings.Contains(err.Error(), "kubernetes.operator.watchNamespaces entry") {
			t.Errorf("watchNamespaces %q: err = %v, want a refusal naming the entry", bad, err)
		}
	}
}

// TestOperatorImage pins how the operator image reference is built from the three keys:
// the operator's own registry first, else the broker's image.registry as the prefix it has
// always taken, else the bare name; a tag that starts with sha256: is joined with '@'
// instead of ':'; and with nothing stated the defaults give the bundled operator image.
func TestOperatorImage(t *testing.T) {
	digest := "sha256:" + strings.Repeat("b", 64)
	for _, tc := range []struct {
		name, opRegistry, imgRegistry, opName, tag, want string
	}{
		{"operator registry wins", "ops.example.com", "img.example.com", "solace/op", "1.4.2", "ops.example.com/solace/op:1.4.2"},
		{"image registry prefixes an operator with none", "", "img.example.com", "solace/op", "1.4.2", "img.example.com/solace/op:1.4.2"},
		{"neither registry is the bare name", "", "", "solace/op", "1.4.2", "solace/op:1.4.2"},
		{"a digest tag joins with @", "", "", "solace/op", digest, "solace/op@" + digest},
		{"a digest tag keeps the operator registry", "ops.example.com", "img.example.com", "solace/op", digest,
			"ops.example.com/solace/op@" + digest},
		{"a digest tag keeps the image registry prefix", "", "img.example.com", "solace/op", digest,
			"img.example.com/solace/op@" + digest},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := &Config{}
			c.Image.Registry = tc.imgRegistry
			c.K8s.Operator.Image.Registry = tc.opRegistry
			c.K8s.Operator.Image.Name = tc.opName
			c.K8s.Operator.Image.Tag = tc.tag
			if got := c.OperatorImage(); got != tc.want {
				t.Errorf("OperatorImage() = %q, want %q", got, tc.want)
			}
		})
	}

	t.Run("the defaults give the bundled operator image", func(t *testing.T) {
		c := validK8sConfig()
		c.Image.Registry = ""
		want := DefaultOperatorImageName + ":" + DefaultOperatorImageTag
		if got := c.OperatorImage(); got != want {
			t.Errorf("OperatorImage() = %q, want %q", got, want)
		}
	})
}
