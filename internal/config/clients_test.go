package config

import (
	"strings"
	"testing"

	"github.com/hafio/go-deploy-utility/containercli"
	"github.com/hafio/go-deploy-utility/kube"
	"gopkg.in/yaml.v3"
)

// decodeStrict runs a document through the same strict decoder Load uses, so the
// schema tests below exercise the real load path. It returns the raw decode error;
// DecodeStrict (load.go) is the same decode with the operator's wording.
func decodeStrict(doc string, c *Config) error {
	dec := yaml.NewDecoder(strings.NewReader(doc))
	dec.KnownFields(true)
	return dec.Decode(c)
}

// guardConfig builds a config that passes Validate on p with everything EXCEPT the
// client keys already correct, so a Validate failure in these tests can only have come
// from the module's check of those keys. Defaults are applied
// first, exactly as config.Load does, so the other fields hold their real defaults unless
// a case overrides them.
func guardConfig(p Platform) *Config {
	c := &Config{Redundancy: Redundancy{Enabled: "false"}}
	c.Image.Name = "solace/solace-pubsub-standard"
	c.Image.Tag = "10.10.1.35"
	c.SEMP.AdminPass = "s3cret-not-a-real-password"
	c.K8s.Name = "broker"
	c.K8s.Namespace = "solace"
	c.K8s.Storage.MsgNodeSize = "30Gi"
	c.Redundancy.Primary.Name = "primary-host"
	c.ApplyDefaults(p)
	return c
}

// TestGuardConfigIsValid guards the fixture itself: every case below reads a
// Validate failure as "a client key was refused", which is only sound while
// the untouched fixture validates cleanly on every platform. It walks Platforms()
// rather than a literal, so a fourth platform is covered the day it is declared
// instead of the day someone remembers this loop.
func TestGuardConfigIsValid(t *testing.T) {
	for _, p := range Platforms() {
		if err := guardConfig(p).Validate(p); err != nil {
			t.Errorf("guardConfig(%s) must validate cleanly before any client key is overridden: %v", p, err)
		}
	}
}

// TestClientConfigsBuildFromTheClientKeys pins what the accessors hand the shared module's
// clients: the kubernetes section's three keys, docker's cli, compose and context, and
// podman's cli with Rootless following podman.rootful. An empty key stays empty, which each
// client reads as the standard program.
func TestClientConfigsBuildFromTheClientKeys(t *testing.T) {
	c := guardConfig(Docker)
	if got := c.KubeConfig(); got != (kube.Config{}) {
		t.Errorf("KubeConfig with empty keys = %+v, want the zero value (kubectl)", got)
	}
	c.K8s.CLI, c.K8s.ContextFile, c.K8s.Context = "oc", "/k/c", "dev"
	if got, want := c.KubeConfig(), (kube.Config{CLI: "oc", ContextFile: "/k/c", Context: "dev"}); got != want {
		t.Errorf("KubeConfig = %+v, want %+v", got, want)
	}

	c.Docker.CLI, c.Docker.Compose, c.Docker.Context = "docker", "standalone", ""
	d := c.ContainerConfig(Docker)
	if d.Engine != containercli.Docker || d.CLI != "docker" || d.Compose != "standalone" || d.Context != "" {
		t.Errorf("ContainerConfig(Docker) = %+v, want docker's three client keys", d)
	}

	c.Podman.CLI = "/opt/bin/podman"
	c.Podman.Rootful = false
	p := c.ContainerConfig(Podman)
	if p.Engine != containercli.Podman || p.CLI != "/opt/bin/podman" || !p.Rootless {
		t.Errorf("ContainerConfig(Podman) = %+v, want podman, its cli, rootless", p)
	}
	c.Podman.Rootful = true
	if c.ContainerConfig(Podman).Rootless {
		t.Error("ContainerConfig(Podman).Rootless is true for podman.rootful, want false")
	}
	if got := c.PodmanClientConfig(); got.CLI != "/opt/bin/podman" {
		t.Errorf("PodmanClientConfig().CLI = %q, want the podman.cli key", got.CLI)
	}
}

// TestContainerProgramNamesTheProgramInReports: the program a report names is the cli key as
// written, else the engine's own name.
func TestContainerProgramNamesTheProgramInReports(t *testing.T) {
	c := &Config{}
	if c.ContainerProgram(Docker) != "docker" || c.ContainerProgram(Podman) != "podman" {
		t.Errorf("empty keys: got %q and %q, want the engines' own names",
			c.ContainerProgram(Docker), c.ContainerProgram(Podman))
	}
	c.Docker.CLI, c.Podman.CLI = "/usr/local/bin/docker", "/opt/bin/podman"
	if c.ContainerProgram(Docker) != c.Docker.CLI || c.ContainerProgram(Podman) != c.Podman.CLI {
		t.Errorf("set keys: got %q and %q, want them as written", c.ContainerProgram(Docker), c.ContainerProgram(Podman))
	}
}

// TestCLINoticesSayNothingForTheStandardPrograms: a file that leaves every client key empty
// has nothing to say aloud, on every platform.
func TestCLINoticesSayNothingForTheStandardPrograms(t *testing.T) {
	for _, p := range Platforms() {
		if got := guardConfig(p).CLINotices(p); len(got) != 0 {
			t.Errorf("CLINotices(%s) with empty keys = %q, want none", p, got)
		}
	}
}

// TestCLINoticesNameEveryNonStandardProgram: each client key that names a program other than
// the standard one adds one sentence -- the kubernetes section's on every platform, the
// container platform's own, and each replication site's -- and a program that is a standard
// name (oc) says nothing.
func TestCLINoticesNameEveryNonStandardProgram(t *testing.T) {
	c := guardConfig(Docker)
	c.K8s.CLI = "/opt/bin/kubectl"
	c.Docker.CLI = "/opt/bin/docker"
	c.Replication.Sites = []ReplSite{
		{Via: ReplVia{Kubernetes: &ReplViaKube{CLI: "/opt/bin/oc"}}},
		{Via: ReplVia{Kubernetes: &ReplViaKube{CLI: "oc"}}},
		{Via: ReplVia{SEMP: &ReplViaSEMP{}}},
	}
	got := c.CLINotices(Docker)
	if len(got) != 3 {
		t.Fatalf("CLINotices(docker) = %q, want one sentence each for kubernetes.cli, docker.cli and the first site", got)
	}
	for i, want := range []string{"/opt/bin/kubectl", "/opt/bin/docker", "/opt/bin/oc"} {
		if !strings.Contains(got[i], want) {
			t.Errorf("notice %d = %q, want it to name %s", i, got[i], want)
		}
	}
	if k := guardConfig(K8s); len(k.CLINotices(K8s)) != 0 {
		t.Errorf("a kubernetes file with no program set says nothing, got %q", k.CLINotices(K8s))
	}
}

// TestContainerRuntimeShowsTheProgramAndTheDockerContext: the runtime line a report shows is
// the program, with docker's --context when set; podman has no context and another platform
// has no line.
func TestContainerRuntimeShowsTheProgramAndTheDockerContext(t *testing.T) {
	c := &Config{}
	c.Docker.CLI, c.Docker.Context = "/opt/bin/docker", "lima-vm"
	c.Podman.CLI = "podman"
	for p, want := range map[Platform]string{
		Docker: "/opt/bin/docker --context lima-vm", Podman: "podman", K8s: "",
	} {
		if got := c.ContainerRuntime(p); got != want {
			t.Errorf("ContainerRuntime(%s) = %q, want %q", p, got, want)
		}
	}
}
