package config

import (
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/hafio/go-deploy-utility/envblock"
	"github.com/hafio/go-deploy-utility/envblock/envblocktest"
)

// These pin shared.go: the keys this tool shares with the other tool of the shared module
// are the module's blocks, handed to the module's check per platform after ApplyDefaults,
// with every problem reported at once before this tool's own rules run (validate_test.go).

// sharedTestBase is a config that passes Validate on p.
func sharedTestBase(p Platform) *Config {
	if p == K8s {
		return validK8sConfig()
	}
	return validContainerConfig(p, "false")
}

// TestConfigFollowsTheSharedEnvKeys holds Config to the module's tree of shared keys
// (envblocktest): every common key is at its path with its type, an optional block is
// whole or absent, a document of every key decodes with each value where it belongs, and
// the strict decode refuses an unknown key in every block of the tree.
func TestConfigFollowsTheSharedEnvKeys(t *testing.T) {
	envblocktest.Assert(t, envblocktest.Tool{
		New: func() any { return &Config{} },
		Decode: func(doc []byte, v any) error {
			c, err := DecodeStrict(doc)
			if err != nil {
				return err
			}
			*v.(*Config) = *c
			return nil
		},
	})
}

// TestSharedImageLeavesALiteralOutBesideItsVariable: resolveSecretRefs reads image.userEnv
// and image.passEnv into their literal siblings, and the module refuses a literal beside
// its variable, so the image handed to the module leaves a literal out wherever a variable
// named it. The Config keeps the resolved account for the renderers, and a literal with no
// variable is the file as written and reaches the module.
func TestSharedImageLeavesALiteralOutBesideItsVariable(t *testing.T) {
	var c Config
	c.Image.Name, c.Image.Tag = "solace/broker", "10.26.0"
	c.Image.User, c.Image.UserEnv = "resolved-user", "REG_USER"
	c.Image.Pass, c.Image.PassEnv = "resolved-pass", "REG_PASS"
	img := c.sharedImage()
	if img.User != "" || img.Pass != "" || img.UserEnv != "REG_USER" || img.PassEnv != "REG_PASS" ||
		img.Name != "solace/broker" || img.Tag != "10.26.0" {
		t.Errorf("sharedImage = %+v, want the keys as written with no resolved literal", img)
	}
	if c.Image.User != "resolved-user" || c.Image.Pass != "resolved-pass" {
		t.Errorf("the Config must keep the resolved account, got %q/%q", c.Image.User, c.Image.Pass)
	}
	c.Image.UserEnv, c.Image.PassEnv = "", ""
	if img := c.sharedImage(); img.User != "resolved-user" || img.Pass != "resolved-pass" {
		t.Errorf("a literal with no variable must reach the module, got %+v", img)
	}

	k := validK8sConfig()
	k.Image.User, k.Image.UserEnv = "resolved-user", "REG_USER"
	k.Image.Pass, k.Image.PassEnv = "resolved-pass", "REG_PASS"
	if err := k.Validate(K8s); err != nil {
		t.Errorf("a resolved account beside its variables must validate: %v", err)
	}
}

// TestSharedHealthHandsTheBuiltinProbe: an enabled health check with no cmd is handed to the
// module with the built-in readiness probe as its cmd, so the module holds a real probe to
// its rules. The Config keeps the empty cmd, which tells the version gate and the renderers
// the probe is the built-in one; a disabled block or a stated cmd is handed as it is.
func TestSharedHealthHandsTheBuiltinProbe(t *testing.T) {
	var h HealthCheck
	if got := sharedHealth(h); got == nil || len(got.Cmd) != 0 {
		t.Errorf("a disabled block must be handed with no cmd, got %+v", got)
	}
	h.Enabled = true
	if got := sharedHealth(h); !reflect.DeepEqual(got.Cmd, BuiltinHealthCmd()) {
		t.Errorf("enabled with no cmd: handed cmd %q, want the built-in %q", got.Cmd, BuiltinHealthCmd())
	}
	if len(h.Cmd) != 0 {
		t.Errorf("the caller's block must keep its empty cmd, got %q", h.Cmd)
	}
	h.Cmd = []string{"curl", "-fs", "http://localhost:8080/"}
	if got := sharedHealth(h); !reflect.DeepEqual(got.Cmd, h.Cmd) {
		t.Errorf("a stated cmd must be handed as it is, got %q", got.Cmd)
	}

	c := &Config{}
	c.Docker.HealthCheck.Enabled, c.Podman.HealthCheck.Enabled = true, true
	if got := c.DockerEnv().Health; got == nil || !reflect.DeepEqual(got.Cmd, BuiltinHealthCmd()) {
		t.Errorf("DockerEnv health = %+v, want the built-in probe", got)
	}
	if got := c.PodmanEnv().Health; got == nil || !reflect.DeepEqual(got.Cmd, BuiltinHealthCmd()) {
		t.Errorf("PodmanEnv health = %+v, want the built-in probe", got)
	}
	if len(c.Docker.HealthCheck.Cmd) != 0 || len(c.Podman.HealthCheck.Cmd) != 0 {
		t.Errorf("the Config's cmds must stay empty, got %q and %q", c.Docker.HealthCheck.Cmd, c.Podman.HealthCheck.Cmd)
	}
}

// TestSharedEnvsCarryTheirBlocks: each platform's set hands the module the blocks of that
// platform and the top-level shared keys, and none of this tool's own keys. Kubernetes gets
// no extraHosts (refused before the module's check) and none of the module's optional
// Kubernetes keys, which this tool does not take. An unknown platform has no shared check.
func TestSharedEnvsCarryTheirBlocks(t *testing.T) {
	c := &Config{Timezone: "Europe/Paris"}
	c.Image.Name, c.Image.Tag = "solace/broker", "10.26.0"
	c.ExtraHosts = []envblock.ExtraHost{{IP: "10.0.0.5", Hostnames: []string{"mq1.internal"}}}
	c.Docker.Name, c.Docker.Context = "dkr", "remote"
	c.Docker.Network.Mode = "host"
	c.Docker.Resources.Memory, c.Docker.Resources.MonitorCPUSet = "1g", "3"
	c.Podman.Name, c.Podman.Rootful = "pod", true
	c.Podman.Network.Ports = []string{"8080:8080"}
	c.Podman.Resources.CPUSet = "0-3"
	c.K8s.Name, c.K8s.Namespace = "b", "ns"
	c.K8s.Resources.Memory = "3410Mi"
	c.K8s.Secrets.Credentials.Existing = "creds"
	c.K8s.Secrets.TLS.Existing = "own-tls"
	c.K8s.SecurityContext.RunAsUser = "1000"
	c.K8s.ContainerSecurity.RunAsGroup = "2000"
	c.K8s.Placement.Spread = "required"
	c.K8s.Service.Type = "ClusterIP"
	c.K8s.Service.LoadBalancer.IP = "10.0.0.9"

	d := c.DockerEnv()
	if !reflect.DeepEqual(d.Image, c.Image.Image) || d.Timezone != c.Timezone ||
		!reflect.DeepEqual(d.ExtraHosts, c.ExtraHosts) || !reflect.DeepEqual(d.Docker, c.Docker.Docker) ||
		!reflect.DeepEqual(d.Network, c.Docker.Network) || d.Resources != c.Docker.Resources.Resources ||
		d.Health == nil || d.CPU != nil {
		t.Errorf("DockerEnv = %+v", d)
	}
	p := c.PodmanEnv()
	if !reflect.DeepEqual(p.Image, c.Image.Image) || p.Timezone != c.Timezone ||
		!reflect.DeepEqual(p.ExtraHosts, c.ExtraHosts) || !reflect.DeepEqual(p.Podman, c.Podman.Podman) ||
		!reflect.DeepEqual(p.Network, c.Podman.Network) || p.Resources != c.Podman.Resources.Resources ||
		p.Health == nil || p.CPU != nil {
		t.Errorf("PodmanEnv = %+v", p)
	}
	k := c.KubernetesEnv()
	if !reflect.DeepEqual(k.Image, c.Image.Image) || k.Timezone != c.Timezone ||
		!reflect.DeepEqual(k.Kubernetes, c.K8s.Kubernetes) || k.Resources != c.K8s.Resources ||
		!reflect.DeepEqual(k.Secrets, c.K8s.Secrets.Secrets) ||
		k.SecurityContext != c.K8s.SecurityContext.SecurityContext ||
		k.ContainerSecurity != c.K8s.ContainerSecurity.ContainerSecurity ||
		!reflect.DeepEqual(k.Placement, c.K8s.Placement.Placement) || !reflect.DeepEqual(k.Service, c.K8s.Service.Service) {
		t.Errorf("KubernetesEnv = %+v", k)
	}
	if k.ExtraHosts != nil || k.Replicas != nil || k.CPU != nil || k.ReadOnlyRootFilesystem != nil {
		t.Errorf("KubernetesEnv carries a key this tool does not hand it: %+v", k)
	}
	if ps := c.sharedProblems(Platform("nope")); ps != nil {
		t.Errorf("an unknown platform has no shared check, got %v", ps)
	}
}

// TestProblemsErrorCountsTheProblems: the module's problems become one error whose first
// line counts them, in the singular for one, then one line per problem indented by two
// spaces, in the module's order.
func TestProblemsErrorCountsTheProblems(t *testing.T) {
	const head = " in the keys this tool shares with the shared module; fix each one " +
		"(docs/configuration.md lists every key):"
	name := envblock.Problem{Key: "docker.name", Err: errors.New("docker.name: must be a DNS label")}
	restart := envblock.Problem{Key: "docker.restart", Err: errors.New("docker.restart: is not a restart word")}
	one := "the env file has 1 problem" + head + "\n  docker.name: must be a DNS label"
	if got := problemsError([]envblock.Problem{name}).Error(); got != one {
		t.Errorf("one problem:\n%s\nwant\n%s", got, one)
	}
	two := "the env file has 2 problems" + head + "\n  docker.name: must be a DNS label" +
		"\n  docker.restart: is not a restart word"
	if got := problemsError([]envblock.Problem{name, restart}).Error(); got != two {
		t.Errorf("two problems:\n%s\nwant\n%s", got, two)
	}
}

// TestRefuseUnappliable: extraHosts is refused on Kubernetes, where the operator's
// resource has no field for host entries, and only there; the refusal names the key and
// shows no entry.
func TestRefuseUnappliable(t *testing.T) {
	hosts := []envblock.ExtraHost{{IP: "10.0.0.5", Hostnames: []string{"mq1.internal"}}}
	for _, tc := range []struct {
		p       Platform
		hosts   []envblock.ExtraHost
		refused bool
	}{
		{K8s, hosts, true},
		{K8s, nil, false},
		{Docker, hosts, false},
		{Podman, hosts, false},
	} {
		c := &Config{ExtraHosts: tc.hosts}
		err := c.refuseUnappliable(tc.p)
		if (err != nil) != tc.refused {
			t.Errorf("%s with %d host entries: err = %v, want refused %v", tc.p, len(tc.hosts), err, tc.refused)
			continue
		}
		if err == nil {
			continue
		}
		if msg := err.Error(); !strings.HasPrefix(msg, "extraHosts cannot be applied on Kubernetes") ||
			!strings.Contains(msg, "no field for host entries") || strings.Contains(msg, "10.0.0.5") ||
			strings.Contains(msg, "mq1.internal") {
			t.Errorf("refusal = %q, want extraHosts named, the reason given and no entry shown", msg)
		}
	}
}

// TestExtraHostsRefusedOnKubernetes: on Kubernetes extraHosts is refused by every command,
// the full check and the light one, before anything else is checked -- on a file with
// nothing else in it, on one that is otherwise valid, and from a file on disk.
func TestExtraHostsRefusedOnKubernetes(t *testing.T) {
	hosts := []envblock.ExtraHost{{IP: "10.0.0.5", Hostnames: []string{"mq1.internal"}}}
	check := func(name string, err error) {
		t.Helper()
		if err == nil {
			t.Errorf("%s: extraHosts must be refused on Kubernetes", name)
			return
		}
		for _, want := range []string{"extraHosts", "no field for host entries"} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("%s: error %q does not mention %q", name, err, want)
			}
		}
		if strings.Contains(err.Error(), "the env file has") {
			t.Errorf("%s: the refusal must come before the module's check: %v", name, err)
		}
	}
	bare := &Config{ExtraHosts: hosts}
	check("Validate", bare.Validate(K8s))
	check("ValidateLight", bare.ValidateLight(K8s))
	valid := validK8sConfig()
	valid.ExtraHosts = hosts
	check("Validate on an otherwise valid file", valid.Validate(K8s))
	_, err := LoadLight(writeTempYAML(t, "extraHosts:\n- ip: 10.0.0.5\n  hostnames:\n  - mq1.internal\n"), K8s)
	check("LoadLight", err)
}

// TestExtraHostsCheckedOnContainers: on docker and podman extraHosts is the module's key,
// held to its rules with the rest of the shared keys. Valid entries load, the host gateway
// among them; a bad address, or an entry with no names, is refused naming the entry's key.
func TestExtraHostsCheckedOnContainers(t *testing.T) {
	for _, p := range []Platform{Docker, Podman} {
		c := validContainerConfig(p, "false")
		c.ExtraHosts = []envblock.ExtraHost{
			{IP: "10.0.0.5", Hostnames: []string{"mq1.internal", "mq1"}},
			{IP: "host-gateway", Hostnames: []string{"host.internal"}},
		}
		if err := c.Validate(p); err != nil {
			t.Errorf("%s: valid host entries must be accepted: %v", p, err)
		}
		if err := c.ValidateLight(p); err != nil {
			t.Errorf("%s: valid host entries must pass the light check: %v", p, err)
		}
		for _, tc := range []struct {
			key   string
			entry envblock.ExtraHost
		}{
			{"extraHosts[0].ip", envblock.ExtraHost{IP: "10.0.0.999", Hostnames: []string{"mq1.internal"}}},
			{"extraHosts[0].hostnames", envblock.ExtraHost{IP: "10.0.0.5"}},
		} {
			c := validContainerConfig(p, "false")
			c.ExtraHosts = []envblock.ExtraHost{tc.entry}
			if err := c.Validate(p); err == nil || !strings.Contains(err.Error(), "\n  "+tc.key) {
				t.Errorf("%s: err = %v, want the module's problem on %s", p, err, tc.key)
			}
		}
	}
}

// TestValidateReportsEverySharedProblemAtOnce: the module reports every problem of the
// shared keys in one error, counted on its first line, one indented line per problem in
// the order of the module's tree, each naming the full key path and no value.
func TestValidateReportsEverySharedProblemAtOnce(t *testing.T) {
	c := validContainerConfig(Docker, "false")
	c.Image.Tag = "-UNIQUE-TAG"
	c.Docker.Name = "Bad_Name_UNIQUE"
	c.Docker.Resources.Memory = "UNIQUE-3410Mi"
	err := c.Validate(Docker)
	if err == nil {
		t.Fatal("three bad shared keys must be refused")
	}
	lines := strings.Split(err.Error(), "\n")
	want := []string{
		"the env file has 3 problems in the keys this tool shares with the shared module; fix each one " +
			"(docs/configuration.md lists every key):",
		"  image.tag: ",
		"  docker.name: ",
		"  docker.resources.memory: ",
	}
	if len(lines) != len(want) {
		t.Fatalf("message has %d lines, want %d:\n%v", len(lines), len(want), err)
	}
	for i, w := range want {
		if !strings.HasPrefix(lines[i], w) {
			t.Errorf("line %d = %q, want it to start %q", i, lines[i], w)
		}
	}
	if strings.Contains(err.Error(), "UNIQUE") {
		t.Errorf("the module's list echoed a value: %v", err)
	}
}

// TestValidateReportsOnlyTheSharedProblems: a file with a problem of the shared keys and one
// of this tool's own gets the module's list alone; this tool's rules run only on a file the
// module accepted (TestOwnRulesWaitForTheModule in validate_test.go shows the own rule
// speaking once the module is satisfied).
func TestValidateReportsOnlyTheSharedProblems(t *testing.T) {
	c := validContainerConfig(Podman, "false")
	c.Podman.Restart = "unless-stopped"
	c.Podman.DataDir = "relative/data"
	err := c.Validate(Podman)
	if err == nil || !strings.HasPrefix(err.Error(), "the env file has 1 problem in") ||
		!strings.Contains(err.Error(), "\n  podman.restart: ") {
		t.Fatalf("err = %v, want the module's one problem on podman.restart", err)
	}
	if strings.Contains(err.Error(), "dataDir") {
		t.Errorf("an own rule ran beside the module's list: %v", err)
	}
}

// TestValidateOwnRulesStopAtTheFirst: on a file the module accepted, this tool's own rules
// fail at the first problem alone, as one plain error rather than a counted list.
func TestValidateOwnRulesStopAtTheFirst(t *testing.T) {
	c := validContainerConfig(Docker, "false")
	c.Docker.DataDir = "relative/data"
	c.Docker.Resources.MonitorCPUSet = "all"
	err := c.Validate(Docker)
	if err == nil || !strings.HasPrefix(err.Error(), "docker.dataDir must be an absolute path") {
		t.Fatalf("err = %v, want the dataDir rule alone", err)
	}
	if strings.Contains(err.Error(), "monitorCpuset") || strings.Contains(err.Error(), "the env file has") {
		t.Errorf("the own rules must stop at the first problem: %v", err)
	}
}

// TestValidateMovedSharedKeys: each key this round moved into a module block, or whose rule
// moved to the module, is refused by the module's check when it breaks the rule, on a
// config that passes otherwise, and the refusal names the key's NEW full path on a line of
// the module's list. The readOnlyRoot and one-id rows leave a required key unstated.
func TestValidateMovedSharedKeys(t *testing.T) {
	ports := func(sp ...envblock.ServicePort) func(*Config) {
		return func(c *Config) { c.K8s.Service.Ports = sp }
	}
	health := func(e *Engine, cmd []string, retries int) {
		e.HealthCheck.Enabled, e.HealthCheck.Cmd, e.HealthCheck.Retries = true, cmd, retries
	}
	probe := []string{"curl", "-fs", "http://localhost:5550/health-check/readiness"}
	for i, tc := range []struct {
		p   Platform
		key string
		set func(*Config)
	}{
		{K8s, "image.registry", func(c *Config) { c.Image.Registry = "bad_registry" }},
		{K8s, "image.name", func(c *Config) { c.Image.Name = "Solace/Broker" }},
		{Docker, "image.tag", func(c *Config) { c.Image.Tag = "-1" }},
		{Docker, "image.userEnv", func(c *Config) { c.Image.UserEnv = "$REG_USER" }},
		{Podman, "image.passEnv", func(c *Config) { c.Image.PassEnv = "1BAD" }},
		{Podman, "timezone", func(c *Config) { c.Timezone = "Not A Zone" }},

		{Docker, "docker.cli", func(c *Config) { c.Docker.CLI = "podman" }},
		{Docker, "docker.compose", func(c *Config) { c.Docker.Compose = "v2" }},
		{Docker, "docker.context", func(c *Config) { c.Docker.Context = "-ctx" }},
		{Docker, "docker.projectName", func(c *Config) { c.Docker.ProjectName = "Bad Project" }},
		{Docker, "docker.name", func(c *Config) { c.Docker.Name = "Bad_Name" }},
		{Docker, "docker.restart", func(c *Config) { c.Docker.Restart = "sometimes" }},
		{Docker, "docker.imagePullPolicy", func(c *Config) { c.Docker.ImagePullPolicy = "IfNotPresent" }},
		{Docker, "docker.runAs", func(c *Config) { c.Docker.RunAs = "solace" }},
		{Docker, "docker.readOnlyRoot", func(c *Config) { c.Docker.ReadOnlyRoot = nil }},
		{Docker, "docker.network.mode", func(c *Config) { c.Docker.Network.Mode = "sidecar" }},
		{Docker, "docker.network.ports[0]", func(c *Config) { c.Docker.Network.Ports = []string{"eighty"} }},
		{Docker, "docker.resources.memory", func(c *Config) { c.Docker.Resources.Memory = "3410Mi" }},
		{Docker, "docker.resources.cpuset", func(c *Config) { c.Docker.Resources.CPUSet = "all" }},
		{Docker, "docker.healthCheck.interval", func(c *Config) { c.Docker.HealthCheck.Interval = "fast" }},
		{Docker, "docker.healthCheck.timeout", func(c *Config) { c.Docker.HealthCheck.Timeout = "1.5s" }},
		{Docker, "docker.healthCheck.startPeriod", func(c *Config) { c.Docker.HealthCheck.StartPeriod = "soon" }},
		{Docker, "docker.healthCheck.cmd[1]", func(c *Config) { health(&c.Docker.Engine, []string{"curl", ""}, 3) }},
		{Docker, "docker.healthCheck.retries", func(c *Config) { health(&c.Docker.Engine, probe, 0) }},

		{Podman, "podman.name", func(c *Config) { c.Podman.Name = "Bad_Name" }},
		{Podman, "podman.restart", func(c *Config) { c.Podman.Restart = "unless-stopped" }},
		{Podman, "podman.imagePullPolicy", func(c *Config) { c.Podman.ImagePullPolicy = "daily" }},
		{Podman, "podman.runAs", func(c *Config) { c.Podman.RunAs = "1000" }},
		{Podman, "podman.readOnlyRoot", func(c *Config) { c.Podman.ReadOnlyRoot = nil }},
		{Podman, "podman.network.mode", func(c *Config) { c.Podman.Network.Mode = "sidecar" }},
		{Podman, "podman.network.ports[0]", func(c *Config) { c.Podman.Network.Ports = []string{"eighty"} }},
		{Podman, "podman.resources.memory", func(c *Config) { c.Podman.Resources.Memory = "1Gi" }},
		{Podman, "podman.resources.cpuset", func(c *Config) { c.Podman.Resources.CPUSet = "all" }},
		{Podman, "podman.healthCheck.timeout", func(c *Config) { c.Podman.HealthCheck.Timeout = "1.5s" }},
		{Podman, "podman.healthCheck.cmd[2]", func(c *Config) {
			health(&c.Podman.Engine, []string{"sh", "-c", "curl -fs http://localhost:5550/"}, 3)
		}},
		{Podman, "podman.healthCheck.interval", func(c *Config) {
			health(&c.Podman.Engine, probe, 3)
			c.Podman.HealthCheck.Interval = "0s"
		}},
		{Podman, "podman.healthCheck.startPeriod", func(c *Config) {
			health(&c.Podman.Engine, probe, 3)
			c.Podman.HealthCheck.StartPeriod = "-5s"
		}},

		{K8s, "kubernetes.cli", func(c *Config) { c.K8s.CLI = "helm" }},
		{K8s, "kubernetes.contextFile", func(c *Config) { c.K8s.ContextFile = "-kubeconfig" }},
		{K8s, "kubernetes.context", func(c *Config) { c.K8s.Context = "two words" }},
		{K8s, "kubernetes.name", func(c *Config) { c.K8s.Name = "Bad_Name" }},
		{K8s, "kubernetes.namespace", func(c *Config) { c.K8s.Namespace = "Bad_NS" }},
		{K8s, "kubernetes.imagePullPolicy", func(c *Config) { c.K8s.ImagePullPolicy = "always" }},
		{K8s, "kubernetes.resources.memory", func(c *Config) { c.K8s.Resources.Memory = "3410m" }},
		{K8s, "kubernetes.secrets.credentials.existing", func(c *Config) { c.K8s.Secrets.Credentials.Existing = "Bad_Secret" }},
		{K8s, "kubernetes.secrets.imagePull.existing", func(c *Config) { c.K8s.Secrets.ImagePull.Existing = "Bad_Secret" }},
		{K8s, "kubernetes.secrets.imagePull.existing", func(c *Config) {
			c.K8s.Secrets.ImagePull.Existing = "pull-secret"
			c.Image.User, c.Image.Pass = "reg-user", "reg-pass"
		}},
		{K8s, "kubernetes.service.type", func(c *Config) { c.K8s.Service.Type = "ExternalName" }},
		{K8s, "kubernetes.service.ports[0].name", ports(envblock.ServicePort{Name: "Tcp-Smf", Port: 55555})},
		{K8s, "kubernetes.service.ports[0].port", ports(envblock.ServicePort{Name: "smf", Port: 0})},
		{K8s, "kubernetes.service.ports[0].targetPort", ports(envblock.ServicePort{Name: "smf", Port: 55555,
			TargetPort: 70000})},
		{K8s, "kubernetes.service.ports[0].protocol", ports(envblock.ServicePort{Name: "smf", Port: 55555,
			Protocol: "SCTP"})},
		{K8s, "kubernetes.service.ports[1].port", ports(envblock.ServicePort{Name: "a", Port: 55555},
			envblock.ServicePort{Name: "b", Port: 55555, Protocol: "TCP"})},
		{K8s, "kubernetes.placement.spread", func(c *Config) { c.K8s.Placement.Spread = "always" }},
		{K8s, "kubernetes.securityContext.runAsUser", func(c *Config) {
			c.K8s.SecurityContext.RunAsUser, c.K8s.SecurityContext.FSGroup = "1e6", "1000"
		}},
		{K8s, "kubernetes.securityContext.fsGroup", func(c *Config) { c.K8s.SecurityContext.RunAsUser = "1000" }},
		{K8s, "kubernetes.containerSecurity.runAsUser", func(c *Config) {
			c.K8s.ContainerSecurity.RunAsUser, c.K8s.ContainerSecurity.RunAsGroup = "-1", "1000"
		}},
		{K8s, "kubernetes.containerSecurity.runAsGroup", func(c *Config) {
			c.K8s.ContainerSecurity.RunAsUser, c.K8s.ContainerSecurity.RunAsGroup = "1000", "2147483648"
		}},
	} {
		c := sharedTestBase(tc.p)
		tc.set(c)
		err := c.Validate(tc.p)
		if err == nil || !strings.HasPrefix(err.Error(), "the env file has ") ||
			!strings.Contains(err.Error(), "\n  "+tc.key) {
			t.Errorf("row %d, %s on %s: err = %v, want the module's list naming the key", i, tc.key, tc.p, err)
		}
	}
}
