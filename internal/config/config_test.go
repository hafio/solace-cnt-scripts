package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"solace/internal/examples"
)

// TestPlatformConstantsMatchSchemaSections pins the naming rule CLAUDE.md states:
// a platform's constant value is also its top-level section key in the env file,
// so the word an operator passes to --platform and the block they edit are the
// same. The yaml tag is a separate literal from the constant and nothing in the
// compiler ties them, so this is the only thing stopping the two from drifting.
//
// It matters more now than it did when the platform was a subcommand: the section
// key is what DetectPlatforms looks for, so a constant that drifted from its tag
// would not merely read oddly -- every env file would resolve to no platform at all.
func TestPlatformConstantsMatchSchemaSections(t *testing.T) {
	sections := map[string]bool{}
	rt := reflect.TypeOf(Config{})
	for i := 0; i < rt.NumField(); i++ {
		if tag := rt.Field(i).Tag.Get("yaml"); tag != "" {
			sections[tag] = true
		}
	}
	for _, p := range Platforms() {
		if !sections[string(p)] {
			t.Errorf("platform %q has no top-level %q: section in Config", p, p)
		}
	}
}

func TestPlatformIsContainer(t *testing.T) {
	tests := []struct {
		p    Platform
		want bool
	}{
		{K8s, false},
		{Docker, true},
		{Podman, true},
	}
	for _, tc := range tests {
		if got := tc.p.IsContainer(); got != tc.want {
			t.Errorf("Platform(%q).IsContainer() = %v, want %v", tc.p, got, tc.want)
		}
	}
}

func TestRedundancyEnabled(t *testing.T) {
	tests := []struct {
		redundancy string
		want       bool
	}{
		{"true", true},
		{"false", false},
		{"", false},
		{"maybe", false},
		{"yes", false}, // the old spelling is not silently honoured; Validate refuses it
	}
	for _, tc := range tests {
		c := &Config{Redundancy: Redundancy{Enabled: tc.redundancy}}
		if got := c.RedundancyEnabled(); got != tc.want {
			t.Errorf("redundancy.enabled=%q RedundancyEnabled() = %v, want %v", tc.redundancy, got, tc.want)
		}
	}
}

func TestImageRef(t *testing.T) {
	tests := []struct {
		name, registry, repo, tag string
		want                      string
	}{
		{"no registry", "", "solace/broker", "latest", "solace/broker:latest"},
		{"with registry", "reg.example.com", "solace/broker", "10.0", "reg.example.com/solace/broker:10.0"},
	}
	for _, tc := range tests {
		var img Image
		img.Registry, img.Name, img.Tag = tc.registry, tc.repo, tc.tag
		if got := img.Ref(); got != tc.want {
			t.Errorf("%s: Ref() = %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestParseRole(t *testing.T) {
	tests := []struct {
		in      string
		want    Role
		wantErr bool
	}{
		{"p", Primary, false},
		{"primary", Primary, false},
		{"b", Backup, false},
		{"backup", Backup, false},
		{"m", Monitor, false},
		{"monitor", Monitor, false},
		{"", Primary, false},
		{"bogus", "", true},
	}
	for _, tc := range tests {
		got, err := ParseRole(tc.in)
		if tc.wantErr {
			if err == nil {
				t.Errorf("ParseRole(%q) expected error, got nil", tc.in)
			}
			continue
		}
		if err != nil {
			t.Errorf("ParseRole(%q) unexpected error: %v", tc.in, err)
			continue
		}
		if got != tc.want {
			t.Errorf("ParseRole(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

// TestRoleNames pins the completion suggestion list to the parser. Both now read
// the same abbrev set, so they cannot disagree about spelling -- what is left to
// check is coverage: a Role constant that never made it into roleTable would be
// unreachable through the CLI, and this is where that fails rather than at a
// user's TAB press.
func TestRoleNames(t *testing.T) {
	names := RoleNames()
	got := map[Role]bool{}
	for _, name := range names {
		r, err := ParseRole(name)
		if err != nil {
			t.Errorf("RoleNames() offers %q, which ParseRole rejects: %v", name, err)
			continue
		}
		if got[r] {
			t.Errorf("RoleNames() offers two names for role %q", r)
		}
		got[r] = true
	}
	for _, want := range []Role{Primary, Backup, Monitor} {
		if !got[want] {
			t.Errorf("RoleNames() = %v, missing a name for role %q", names, want)
		}
	}
}

// TestRoleAbbrevIsTheRoleValue pins the reason roles need no reverse table: the
// approved short form IS the Role constant, so `p` cannot come to mean anything
// other than Primary. A role whose entry carried some other letter would give the
// CLI a spelling the pod-name suffixes do not use.
func TestRoleAbbrevIsTheRoleValue(t *testing.T) {
	set := RoleAbbrev()
	for _, name := range set.Names() {
		short := set.Short(name)
		if len(short) != 1 {
			t.Errorf("role %q has short forms %v, want exactly one", name, short)
			continue
		}
		r, err := ParseRole(name)
		if err != nil {
			t.Errorf("ParseRole(%q) from the set's own name: %v", name, err)
			continue
		}
		if short[0] != r.Letter() {
			t.Errorf("role %q abbreviates to %q, but its Role value is %q", name, short[0], r.Letter())
		}
	}
}

// TestRoleErrorTeachesBothSpellings pins that the rejection is rendered from the
// set rather than typed beside it. The old message was a hand-written list, which
// is the thing that outlives the table it describes.
func TestRoleErrorTeachesBothSpellings(t *testing.T) {
	_, err := ParseRole("bogus")
	if err == nil {
		t.Fatal("ParseRole(\"bogus\") should fail")
	}
	for _, want := range append(RoleAbbrev().Names(), RoleAbbrev().Shorts()...) {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q should name %q", err, want)
		}
	}
}

func TestRoleLetter(t *testing.T) {
	tests := []struct {
		r    Role
		want string
	}{
		{Primary, "p"},
		{Backup, "b"},
		{Monitor, "m"},
	}
	for _, tc := range tests {
		if got := tc.r.Letter(); got != tc.want {
			t.Errorf("Role(%q).Letter() = %q, want %q", tc.r, got, tc.want)
		}
	}
}

func haNodesConfig(redundancy string) *Config {
	return &Config{
		Redundancy: Redundancy{
			Enabled: redundancy,
			Primary: Node{Name: "solace-p", Addr: "10.0.0.1"},
			Backup:  Node{Name: "solace-b", Addr: "10.0.0.2"},
			Monitor: Node{Name: "solace-m", Addr: "10.0.0.3"},
		},
	}
}

func TestResolveNodeStandalone(t *testing.T) {
	c := haNodesConfig("false")
	// Role is ignored in standalone; always the primary as a message_routing node.
	for _, r := range []Role{Primary, Backup, Monitor} {
		got := c.ResolveNode(r)
		want := NodeIdentity{Hostname: "solace-p", NodeType: "message_routing"}
		if got != want {
			t.Errorf("standalone ResolveNode(%q) = %+v, want %+v", r, got, want)
		}
	}
}

func TestResolveNodeHA(t *testing.T) {
	c := haNodesConfig("true")
	tests := []struct {
		role Role
		want NodeIdentity
	}{
		{Primary, NodeIdentity{Hostname: "solace-p", NodeType: "message_routing", ActiveStandby: "primary"}},
		{Backup, NodeIdentity{Hostname: "solace-b", NodeType: "message_routing", ActiveStandby: "backup"}},
		{Monitor, NodeIdentity{Hostname: "solace-m", NodeType: "monitoring"}},
	}
	for _, tc := range tests {
		if got := c.ResolveNode(tc.role); got != tc.want {
			t.Errorf("HA ResolveNode(%q) = %+v, want %+v", tc.role, got, tc.want)
		}
	}
}

// TestContainerRuntime: the display command line is built from docker.cli and
// docker.context, and podman's from podman.cli (podman when empty).
func TestContainerRuntime(t *testing.T) {
	c := &Config{}
	c.Docker.Context = "remote"
	c.Podman.CLI = "/opt/bin/podman"
	tests := []struct {
		p    Platform
		want string
	}{
		{Docker, "docker --context remote"}, // docker.cli is empty, which is docker
		{Podman, "/opt/bin/podman"},
		{K8s, ""},
	}
	for _, tc := range tests {
		if got := c.ContainerRuntime(tc.p); got != tc.want {
			t.Errorf("ContainerRuntime(%q) = %q, want %q", tc.p, got, tc.want)
		}
	}
}

// TestContainerBlock: the view carries the name and user of the platform's module block
// and its Engine keys.
func TestContainerBlock(t *testing.T) {
	c := &Config{}
	c.Docker.Name, c.Docker.RunAs, c.Docker.DataDir = "dkr", "1:1", "/srv/dkr"
	c.Podman.Name, c.Podman.RunAs, c.Podman.DataDir = "pod", "2:2", "/srv/pod"
	for _, tc := range []struct {
		p                    Platform
		name, runAs, dataDir string
	}{
		{Docker, "dkr", "1:1", "/srv/dkr"},
		{Podman, "pod", "2:2", "/srv/pod"},
		{K8s, "dkr", "1:1", "/srv/dkr"}, // non-podman falls through to the docker block
	} {
		b := c.ContainerBlock(tc.p)
		if b.Name != tc.name || b.RunAs != tc.runAs || b.DataDir != tc.dataDir {
			t.Errorf("ContainerBlock(%q) = name %q, runAs %q, dataDir %q; want %q, %q, %q", tc.p, b.Name, b.RunAs,
				b.DataDir, tc.name, tc.runAs, tc.dataDir)
		}
	}
}

func TestNetworkBlock(t *testing.T) {
	c := &Config{}
	c.Docker.Network.Mode = "host"
	c.Podman.Network.Mode = "bridge"
	if got := c.NetworkBlock(Docker).Mode; got != "host" {
		t.Errorf("NetworkBlock(Docker).Mode = %q, want %q", got, "host")
	}
	if got := c.NetworkBlock(Podman).Mode; got != "bridge" {
		t.Errorf("NetworkBlock(Podman).Mode = %q, want %q", got, "bridge")
	}
}

// TestHostNetwork: only network.mode host shares the host's network. Every other mode,
// the empty one that is no longer defaulted among them, is written as bridge.
func TestHostNetwork(t *testing.T) {
	for _, tc := range []struct {
		mode string
		want bool
	}{
		{"host", true},
		{"", false},
		{"bridge", false},
		{"none", false},
		{"pasta", false},
	} {
		for _, p := range []Platform{Docker, Podman} {
			c := &Config{}
			c.Docker.Network.Mode = tc.mode
			if p == Podman {
				c.Docker.Network.Mode, c.Podman.Network.Mode = "host", tc.mode // read p's own block only
			}
			if got := c.HostNetwork(p); got != tc.want {
				t.Errorf("%s network.mode %q: HostNetwork = %v, want %v", p, tc.mode, got, tc.want)
			}
		}
	}
}

func TestApplyDefaultsK8s(t *testing.T) {
	c := &Config{}
	c.K8s.Namespace = "sol-ns"
	c.ApplyDefaults(K8s)

	// Unset redundancy means standalone: HA provisions three brokers, so it is the
	// choice that must be explicit.
	if c.Redundancy.Enabled != "false" {
		t.Errorf("redundancy.enabled default = %q, want %q", c.Redundancy.Enabled, "false")
	}
	if c.K8s.UpdateStrategy != "automatedRolling" {
		t.Errorf("UpdateStrategy = %q, want automatedRolling", c.K8s.UpdateStrategy)
	}
	// Not defaulted: whether a Secret is built or referenced depends on whether the material
	// is there to build it from, which is Config.AdminSecretName's question at read time.
	// Filling an existing name would make "reference this Secret" and "build it" (or "let
	// the operator generate one") indistinguishable (adminsecret_test.go pins the states).
	if s := c.K8s.Secrets; s.Credentials.Existing != "" || s.ImagePull.Existing != "" || s.TLS.Existing != "" ||
		s.AdditionalUsers.Existing != "" {
		t.Errorf("K8s.Secrets = %+v, want every existing name left unset for the name methods to resolve", s)
	}
	if c.Broker.HostDiagnosticDir != "diag-configs" {
		t.Errorf("HostDiagnosticDir = %q", c.Broker.HostDiagnosticDir)
	}
	if c.Broker.CLIScriptsDir != "cli" {
		t.Errorf("CLIScriptsDir = %q", c.Broker.CLIScriptsDir)
	}
	if c.K8s.Storage.MonNodeSize != "5Gi" {
		t.Errorf("Storage.MonNodeSize = %q", c.K8s.Storage.MonNodeSize)
	}
	// CPU has no key: it is fixed by the scaling tier and lands on Scaling.CPU. Memory
	// comes from the same tier (100 -> 3410Mi) into kubernetes.resources.memory.
	if c.K8s.Resources.Memory != "3410Mi" {
		t.Errorf("Resources.Memory = %q, want 3410Mi", c.K8s.Resources.Memory)
	}
	if c.Scaling.CPU != "2" {
		t.Errorf("Scaling.CPU = %q, want 2", c.Scaling.CPU)
	}
	if img := c.K8s.Operator.Image; img.Name != "solace/pubsubplus-eventbroker-operator" || img.Tag != "1.4.2" {
		t.Errorf("Operator.Image = %+v", img)
	}
	if r := c.K8s.Operator.Resources; r.CPU != "500m" || r.Memory != "512Mi" {
		t.Errorf("Operator resources = %+v", r)
	}
	// The shared keys the module requires stated, filled with what the CR has always
	// carried: the pull policy, the Service type and the spread of the built-in
	// anti-affinity.
	if c.K8s.ImagePullPolicy != "IfNotPresent" || c.K8s.Service.Type != "LoadBalancer" ||
		c.K8s.Placement.Spread != "preferred" {
		t.Errorf("imagePullPolicy = %q, service.type = %q, placement.spread = %q", c.K8s.ImagePullPolicy,
			c.K8s.Service.Type, c.K8s.Placement.Spread)
	}
	if c.Scaling.MaxConnections != 100 || c.Scaling.MaxSpoolUsageMB != 10000 ||
		c.Scaling.MaxQueueMessages != 100 || c.Scaling.MaxBridges != 25 ||
		c.Scaling.MaxSubscriptions != 50000 || c.Scaling.MaxGuaranteedMsgMB != 10 {
		t.Errorf("Scaling defaults = %+v", c.Scaling)
	}
	// kubernetes.service.ports is NOT defaulted: unset, the CR carries no spec.service.ports
	// and the operator's own CRD default applies, so filling a copy here would pin one
	// operator version's list onto every cluster.
	if len(c.K8s.Service.Ports) != 0 {
		t.Errorf("K8s.Service.Ports = %v, want it left empty for the operator's default", c.K8s.Service.Ports)
	}
	// Nor are the four security ids: unset writes no securityContext block, and the
	// operator applies its own.
	if c.K8s.SecurityContext.Configured() || c.K8s.ContainerSecurity.Configured() {
		t.Errorf("security ids were defaulted: %+v %+v", c.K8s.SecurityContext, c.K8s.ContainerSecurity)
	}
	// Anti-affinity defaults to the broker namespace with weight 100.
	if len(c.K8s.Placement.AntiAffinityNS) != 1 || c.K8s.Placement.AntiAffinityNS[0] != "sol-ns" {
		t.Errorf("AntiAffinityNS = %v, want [sol-ns]", c.K8s.Placement.AntiAffinityNS)
	}
	if c.K8s.Placement.AntiAffinityWeight != 100 {
		t.Errorf("AntiAffinityWeight = %d, want 100", c.K8s.Placement.AntiAffinityWeight)
	}
}

// wantRunUser is passed rather than assumed: it is the one knob in this block whose
// default depends on the platform and, for podman, on rootless (load.go).
func assertContainerBlockDefaults(t *testing.T, b Container, wantRunUser string) {
	t.Helper()
	if b.RunAs != wantRunUser {
		t.Errorf("RunAs = %q, want %q", b.RunAs, wantRunUser)
	}
	if b.Name != "solace" {
		t.Errorf("Name = %q, want solace", b.Name)
	}
	// The container default tier is 1000 connections -> 6898Mi, rewritten into the
	// b|k|m|g suffix docker and podman accept, and 2 cores -> cpuset 0-1.
	if b.Resources.Memory != "6898m" {
		t.Errorf("Resources.Memory = %q, want 6898m", b.Resources.Memory)
	}
	if b.Resources.CPUSet != "0-1" {
		t.Errorf("Resources.CPUSet = %q, want 0-1 (tier 1000, 2 cores)", b.Resources.CPUSet)
	}
	// The monitor's cpu does not move with the tier, so it defaults flat.
	if b.Resources.MonitorCPUSet != "0" {
		t.Errorf("Resources.MonitorCPUSet = %q, want 0", b.Resources.MonitorCPUSet)
	}
	if b.DataDir != "/opt/solace/data" {
		t.Errorf("DataDir = %q, want /opt/solace/data", b.DataDir)
	}
	// network.mode is not filled: empty is the engine's own default network, and host
	// networking is an opt-in widening.
	if b.Network.Mode != "" {
		t.Errorf("Network.Mode = %q, want it left empty", b.Network.Mode)
	}
	// core is the one ulimit an env file sets, and takes Solace's recommended unlimited.
	if b.Ulimits.Core != ContainerCore {
		t.Errorf("Ulimits.Core = %q, want the default %q", b.Ulimits.Core, ContainerCore)
	}
	// The health check stays disabled by default, but its timings are filled so the
	// block only needs `enabled` and `cmd` to be useful.
	if b.HealthCheck.Enabled {
		t.Error("HealthCheck must be opt-in")
	}
	if b.HealthCheck.Interval != "5s" || b.HealthCheck.Timeout != "5s" ||
		b.HealthCheck.StartPeriod != "60s" || b.HealthCheck.Retries != 3 {
		t.Errorf("HealthCheck timing defaults = %+v", b.HealthCheck)
	}
}

func assertContainerScaling(t *testing.T, c *Config) {
	t.Helper()
	if c.Scaling.MaxConnections != 1000 || c.Scaling.MaxQueueMessages != 100 || c.Scaling.MaxSpoolUsageMB != 100000 {
		t.Errorf("container Scaling defaults = %+v", c.Scaling)
	}
	// Every knob reaches the container, so the ones that used to be k8s-only are
	// defaulted here too -- and to the same values, so an env file that omits them
	// sizes the same broker on either platform.
	if c.Scaling.MaxBridges != 25 || c.Scaling.MaxSubscriptions != 50000 || c.Scaling.MaxGuaranteedMsgMB != 10 {
		t.Errorf("container Scaling defaults missing the shared knobs = %+v", c.Scaling)
	}
	// The kafka pair has no default on either platform: 0 is a real value.
	if c.Scaling.MaxKafkaBridge != 0 || c.Scaling.MaxKafkaConnections != 0 {
		t.Errorf("container kafka scaling should stay 0 = %+v", c.Scaling)
	}
	if c.Scaling.CPU != "2" {
		t.Errorf("container Scaling.CPU = %q, want 2 (tier 1000)", c.Scaling.CPU)
	}
}

func TestApplyDefaultsDocker(t *testing.T) {
	c := &Config{}
	c.ApplyDefaults(Docker)

	// The client keys are not filled: empty docker.cli is docker and empty docker.compose
	// is the plugin, which is what the command lines are built from.
	if c.Docker.CLI != "" || c.Docker.Compose != "" || c.Docker.Context != "" {
		t.Errorf("client keys were filled: cli=%q compose=%q context=%q", c.Docker.CLI, c.Docker.Compose,
			c.Docker.Context)
	}
	if got := c.ContainerRuntime(Docker); got != "docker" {
		t.Errorf("ContainerRuntime(Docker) = %q, want docker", got)
	}
	if c.Docker.ProjectName != DefaultProjectName || c.Docker.Restart != "always" ||
		c.Docker.ImagePullPolicy != "missing" {
		t.Errorf("projectName = %q, restart = %q, imagePullPolicy = %q", c.Docker.ProjectName, c.Docker.Restart,
			c.Docker.ImagePullPolicy)
	}
	if ro := c.Docker.ReadOnlyRoot; ro == nil || *ro {
		t.Errorf("readOnlyRoot = %v, want a stated false", ro)
	}
	// Container config/verify reuse these broker.* fields, so they default here too.
	if c.Broker.HostDiagnosticDir != "diag-configs" {
		t.Errorf("container HostDiagnosticDir = %q, want diag-configs", c.Broker.HostDiagnosticDir)
	}
	if c.Broker.CLIScriptsDir != "cli" {
		t.Errorf("container CLIScriptsDir = %q, want cli", c.Broker.CLIScriptsDir)
	}
	// Docker takes the image's own uid: its engine is privileged, so container uid 0
	// would be host root.
	assertContainerBlockDefaults(t, c.ContainerBlock(Docker), ImageRunUser)
	assertContainerScaling(t, c)
}

func TestApplyDefaultsPodmanRootful(t *testing.T) {
	c := &Config{}
	c.Podman.Rootful = true
	c.ApplyDefaults(Podman)

	if got := c.ContainerRuntime(Podman); got != "podman" {
		t.Errorf("ContainerRuntime(Podman) = %q, want podman", got)
	}
	if c.Podman.Restart != "always" || c.Podman.ImagePullPolicy != "missing" {
		t.Errorf("restart = %q, imagePullPolicy = %q", c.Podman.Restart, c.Podman.ImagePullPolicy)
	}
	if ro := c.Podman.ReadOnlyRoot; ro == nil || *ro {
		t.Errorf("readOnlyRoot = %v, want a stated false", ro)
	}
	assertContainerBlockDefaults(t, c.ContainerBlock(Podman), ImageRunUser)
	assertContainerScaling(t, c)

	if c.Podman.QuadletDir != "/etc/containers/systemd" {
		t.Errorf("rootful QuadletDir = %q, want /etc/containers/systemd", c.Podman.QuadletDir)
	}
	if c.Podman.SystemctlUser != "" {
		t.Errorf("rootful SystemctlUser = %q, want empty", c.Podman.SystemctlUser)
	}
	if c.Podman.WantedBy != "multi-user.target" {
		t.Errorf("rootful WantedBy = %q, want multi-user.target", c.Podman.WantedBy)
	}
}

func TestApplyDefaultsPodmanRootlessXDG(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", tmp)

	c := &Config{}
	c.ApplyDefaults(Podman)
	// Rootless is the default, and its quadlet directory is not ApplyDefaults': it
	// can fail, so resolveQuadletDir fills it, after the defaults and before the
	// home-directory expansion.
	if err := c.resolveQuadletDir(Podman); err != nil {
		t.Fatalf("resolveQuadletDir: %v", err)
	}

	want := filepath.ToSlash(filepath.Join(tmp, "containers", "systemd"))
	if c.Podman.QuadletDir != want {
		t.Errorf("rootless QuadletDir = %q, want %q", c.Podman.QuadletDir, want)
	}
	if c.Podman.SystemctlUser != "--user" {
		t.Errorf("rootless SystemctlUser = %q, want --user", c.Podman.SystemctlUser)
	}
	if c.Podman.WantedBy != "default.target" {
		t.Errorf("rootless WantedBy = %q, want default.target", c.Podman.WantedBy)
	}
	// The fourth knob rootless changes, and the only one that is not a systemd
	// detail: the image's own 1000001 is unreachable inside a stock 65536-entry
	// subuid range, so rootless takes a low id the default allocation covers.
	if c.Podman.RunAs != RootlessRunUser {
		t.Errorf("rootless RunAs = %q, want %q", c.Podman.RunAs, RootlessRunUser)
	}
}

// TestRootlessRunUserFitsAStockSubuidRange is the arithmetic behind that choice,
// pinned rather than left in a comment: a range has to reach the id itself, so the
// image's uid would need 1000002 entries against the 65536 useradd allocates.
func TestRootlessRunUserFitsAStockSubuidRange(t *testing.T) {
	const stockSubuidCount = 65536

	// splitIDs parses both constants the same way, so neither can be read with the
	// wrong shape -- an earlier version Atoi'd the whole "uid:gid" string, discarded
	// the error, and silently compared against 0.
	splitIDs := func(name, v string) (uid, gid int) {
		t.Helper()
		u, g, ok := strings.Cut(v, ":")
		if !ok {
			t.Fatalf("%s %q must carry an explicit gid", name, v)
		}
		uid, err := strconv.Atoi(u)
		if err != nil {
			t.Fatalf("%s uid %q must be numeric: %v", name, u, err)
		}
		gid, err = strconv.Atoi(g)
		if err != nil {
			t.Fatalf("%s gid %q must be numeric: %v", name, g, err)
		}
		return uid, gid
	}

	rootlessUID, rootlessGID := splitIDs("RootlessRunUser", RootlessRunUser)
	imageUID, imageGID := splitIDs("ImageRunUser", ImageRunUser)

	// Gid 0 on both is the group the broker image expects, and the one gid that
	// needs no subgid allocation: rootless maps container gid 0 to the invoking
	// user's own primary group.
	if rootlessGID != 0 || imageGID != 0 {
		t.Errorf("both defaults must name gid 0, got rootless %d and image %d", rootlessGID, imageGID)
	}
	// A range has to reach the id itself, so the count is uid+1.
	if rootlessUID+1 > stockSubuidCount {
		t.Errorf("RootlessRunUser uid %d needs %d subuids, more than the stock %d",
			rootlessUID, rootlessUID+1, stockSubuidCount)
	}
	if imageUID+1 <= stockSubuidCount {
		t.Errorf("ImageRunUser uid %d now fits a stock range, so the rootless split may no longer be needed", imageUID)
	}
}

func TestApplyDefaultsPodmanRootlessHomeDir(t *testing.T) {
	// Empty XDG_CONFIG_HOME exercises the home-directory branch.
	t.Setenv("XDG_CONFIG_HOME", "")

	c := &Config{homeDir: func() (string, error) { return "/home/op", nil }}
	c.ApplyDefaults(Podman)
	if c.Podman.QuadletDir != "" {
		t.Fatalf("ApplyDefaults must leave the rootless QuadletDir to resolveQuadletDir, got %q", c.Podman.QuadletDir)
	}
	if err := c.resolveQuadletDir(Podman); err != nil {
		t.Fatalf("resolveQuadletDir: %v", err)
	}

	if want := "/home/op/.config/containers/systemd"; c.Podman.QuadletDir != want {
		t.Errorf("rootless QuadletDir = %q, want %q", c.Podman.QuadletDir, want)
	}
	if c.Podman.SystemctlUser != "--user" {
		t.Errorf("rootless SystemctlUser = %q, want --user", c.Podman.SystemctlUser)
	}
	if c.Podman.WantedBy != "default.target" {
		t.Errorf("rootless WantedBy = %q, want default.target", c.Podman.WantedBy)
	}
}

// TestResolveQuadletDirRefusals: a rootless quadlet directory that cannot be resolved
// is a load error, never a guess. A relative XDG_CONFIG_HOME is one podman's generator
// cannot use either, and an unresolvable or empty home leaves nothing to build on.
// Each refusal names the way out. The directory is no key of the env file
// (podman.quadletDir is an unknown one), so there is nothing an operator set to skip to.
func TestResolveQuadletDirRefusals(t *testing.T) {
	home := func() (string, error) { return "/home/op", nil }
	for _, tc := range []struct {
		name    string
		xdg     string
		home    func() (string, error)
		wantErr string
	}{
		{name: "relative XDG_CONFIG_HOME", xdg: "rel/config", home: home, wantErr: "not an absolute path"},
		{name: "unresolvable home", home: func() (string, error) { return "", fmt.Errorf("no home for this user") },
			wantErr: "no home for this user"},
		{name: "empty home", home: func() (string, error) { return "", nil }, wantErr: "home directory"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("XDG_CONFIG_HOME", tc.xdg)
			c := &Config{homeDir: tc.home}
			err := c.resolveQuadletDir(Podman)
			if err == nil {
				t.Fatalf("want an error mentioning %q, got dir %q", tc.wantErr, c.Podman.QuadletDir)
			}
			for _, want := range []string{tc.wantErr, "rootless quadlet directory cannot be resolved"} {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("error %q should mention %q", err, want)
				}
			}
			if c.Podman.QuadletDir != "" {
				t.Errorf("a refused resolve must leave quadletDir unset, got %q", c.Podman.QuadletDir)
			}
		})
	}
}

// TestResolveQuadletDirOnlyForRootlessPodman: a rootful config keeps the system
// directory ApplyDefaults gave it, and another platform has no quadlet unit, so its
// load never depends on this account's home.
func TestResolveQuadletDirOnlyForRootlessPodman(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", "rel/config")
	rootful := &Config{}
	rootful.Podman.Rootful = true
	rootful.ApplyDefaults(Podman)
	if err := rootful.resolveQuadletDir(Podman); err != nil || rootful.Podman.QuadletDir != "/etc/containers/systemd" {
		t.Errorf("rootful: dir=%q err=%v, want the system directory and no error", rootful.Podman.QuadletDir, err)
	}
	docker := &Config{}
	docker.ApplyDefaults(Docker)
	if err := docker.resolveQuadletDir(Docker); err != nil || docker.Podman.QuadletDir != "" {
		t.Errorf("docker: dir=%q err=%v, want untouched and no error", docker.Podman.QuadletDir, err)
	}
}

func validK8sConfig() *Config {
	c := &Config{}
	c.Image.Name = "solace/broker"
	c.Image.Tag = "latest"
	c.SEMP.AdminPass = "s3cret"
	c.K8s.Name = "mybroker"
	c.K8s.Namespace = "sol-ns"
	c.K8s.Storage.MsgNodeSize = "30Gi"
	c.ApplyDefaults(K8s)
	return c
}

func TestValidateK8sValid(t *testing.T) {
	if err := validK8sConfig().Validate(K8s); err != nil {
		t.Errorf("valid k8s config Validate returned error: %v", err)
	}
}

// TestValidateK8sMissingMandatory: the mandatory shared keys are the module's, and it
// reports every one that is missing at once, counted, one indented line per key in the
// order of its tree. The image counts once: the module names the first part of the
// reference it refuses. semp.adminPass is not among them on Kubernetes: without it the CR
// references kubernetes.secrets.credentials.existing or lets the operator generate one
// (adminsecret_test.go). kubernetes.storage.msgNodeSize is this tool's own and waits for
// a file the module accepts.
func TestValidateK8sMissingMandatory(t *testing.T) {
	c := &Config{Redundancy: Redundancy{Enabled: "true"}} // no defaults applied; all mandatory empty
	err := c.Validate(K8s)
	if err == nil {
		t.Fatal("expected error for missing mandatory k8s fields")
	}
	lines := strings.Split(err.Error(), "\n")
	want := []string{
		"the env file has 3 problems in the keys this tool shares with the shared module; fix each one " +
			"(docs/configuration.md lists every key):",
		"  image.name: ",
		"  kubernetes.name: is empty",
		"  kubernetes.namespace: is empty",
	}
	if len(lines) != len(want) {
		t.Fatalf("message has %d lines, want %d:\n%v", len(lines), len(want), err)
	}
	for i, w := range want {
		if !strings.HasPrefix(lines[i], w) {
			t.Errorf("line %d = %q, want it to start %q", i, lines[i], w)
		}
	}
	if strings.Contains(err.Error(), "msgNodeSize") {
		t.Errorf("an own rule ran before the module's problems were fixed: %v", err)
	}
}

func TestValidateK8sBadUpdateStrategy(t *testing.T) {
	c := validK8sConfig()
	c.K8s.UpdateStrategy = "rollThemAll"
	err := c.Validate(K8s)
	if err == nil || !strings.Contains(err.Error(), "kubernetes.updateStrategy must be") {
		t.Errorf("expected updateStrategy enum error, got: %v", err)
	}
}

func validContainerConfig(p Platform, redundancy string) *Config {
	c := haNodesConfig(redundancy)
	c.Image.Name = "solace/broker"
	c.Image.Tag = "latest"
	c.SEMP.AdminPass = "s3cret"
	// Mandatory on containers in HA and optional on Kubernetes: nothing distributes a
	// key across three container hosts, so each env file must carry the same one.
	c.Redundancy.PSK = "psk-shared-by-all-three-hosts"
	c.ApplyDefaults(p)
	return c
}

func TestValidateContainerHA(t *testing.T) {
	for _, p := range []Platform{Docker, Podman} {
		c := validContainerConfig(p, "true")
		if err := c.Validate(p); err != nil {
			t.Errorf("valid HA %q config Validate returned error: %v", p, err)
		}
	}
}

// TestValidateContainerStandalone: standalone requires NO node field at all. There is one
// node, it is always this host, and an omitted redundancy.primary.name is answered by the
// host's own hostname (FillStandaloneNodeName, applied at load by the CLI) -- so demanding
// one would reject a file this tool can complete itself. A configured name still wins.
func TestValidateContainerStandalone(t *testing.T) {
	base := func() *Config {
		c := &Config{Redundancy: Redundancy{Enabled: "false"}}
		c.Image.Name = "solace/broker"
		c.Image.Tag = "latest"
		c.SEMP.AdminPass = "s3cret"
		return c
	}
	t.Run("with a routername", func(t *testing.T) {
		c := base()
		c.Redundancy.Primary.Name = "solace-only"
		c.ApplyDefaults(Docker)
		if err := c.Validate(Docker); err != nil {
			t.Errorf("valid standalone config Validate returned error: %v", err)
		}
	})
	t.Run("without one", func(t *testing.T) {
		c := base()
		c.ApplyDefaults(Docker)
		if err := c.Validate(Docker); err != nil {
			t.Errorf("standalone must not require redundancy.primary.name: %v", err)
		}
	})
}

// TestValidateContainerMissingMandatory covers the BULK missing-fields message: one run
// names every empty mandatory field rather than making the operator fix them one at a time.
//
// redundancy.psk is deliberately not in that list and is set here so it does not fire. It
// gets its own error ahead of this one (validateContainerPSK) because it is the single
// field nothing else will fill in -- no default, no generator, and a value that has to match
// on two other machines -- so it needs the openssl command rather than a place in a list.
// TestPSKIsMandatoryOnContainers is what pins that message.
//
// The image is set here: it is a shared key, which the module requires before any rule of
// this tool runs (TestValidateK8sMissingMandatory shows the module's list).
func TestValidateContainerMissingMandatory(t *testing.T) {
	c := &Config{Redundancy: Redundancy{Enabled: "true"}}
	c.Image.Name, c.Image.Tag = "solace/broker", "10.26.0.8755"
	c.Redundancy.PSK = "supplied-so-the-bulk-check-is-what-fires"
	c.ApplyDefaults(Docker) // DataDir defaults, but admin/nodes stay empty
	err := c.Validate(Docker)
	if err == nil {
		t.Fatal("expected error for missing mandatory container fields")
	}
	msg := err.Error()
	if !strings.HasPrefix(msg, "these fields must not be empty:") {
		t.Fatalf("unexpected error: %v", err)
	}
	for _, want := range []string{"semp.adminPass", "redundancy.primary.name",
		"redundancy.primary.addr", "redundancy.backup.name", "redundancy.backup.addr", "redundancy.monitor.name",
		"redundancy.monitor.addr"} {
		if !strings.Contains(msg, want) {
			t.Errorf("missing-fields message %q does not name %q", msg, want)
		}
	}
}

// TestBridgePortsArePassThrough: the container port list is never defaulted (nor is
// kubernetes.service.ports, where the operator's own default fills in). Which ports a
// broker exposes, and on which address, is the operator's decision, so the default
// network -- an unfilled mode, written as bridge -- with no list publishes nothing, an
// explicit list is kept exactly as written, and host mode is left alone too.
func TestBridgePortsArePassThrough(t *testing.T) {
	for _, p := range []Platform{Docker, Podman} {
		c := &Config{}
		c.ApplyDefaults(p)
		if n := c.NetworkBlock(p); n.Mode != "" || len(n.Ports) != 0 || c.HostNetwork(p) {
			t.Errorf("%s default network = %+v, want an empty mode with nothing published", p, n)
		}

		listed := []string{"127.0.0.1:18080:8080", "55555:55555/tcp"}
		c2 := &Config{}
		c2.Docker.Network.Ports = append([]string(nil), listed...)
		c2.Podman.Network.Ports = append([]string(nil), listed...)
		c2.ApplyDefaults(p)
		if got := c2.NetworkBlock(p).Ports; !reflect.DeepEqual(got, listed) {
			t.Errorf("%s: an explicit port list must be kept as written, got %v want %v", p, got, listed)
		}

		c3 := &Config{}
		c3.Docker.Network.Mode = "host"
		c3.Podman.Network.Mode = "host"
		c3.ApplyDefaults(p)
		if n := c3.NetworkBlock(p); n.Mode != "host" || len(n.Ports) != 0 {
			t.Errorf("%s: host mode must be kept and publish nothing, got %+v", p, n)
		}
	}
}

// TestContainerCoreLimitSpellings: the engines take -1 for unlimited and systemd takes
// infinity, so the one configured value has two spellings, and an empty value -- a
// Config built in code without ApplyDefaults -- falls back to the default rather than
// rendering `Ulimit=core=` with nothing after it.
func TestContainerCoreLimitSpellings(t *testing.T) {
	for _, tc := range []struct{ core, engine, systemd string }{
		{"", "-1", "infinity"},
		{"-1", "-1", "infinity"},
		{"0", "0", "0"},
		{"1073741824", "1073741824", "1073741824"},
	} {
		b := Container{Engine: Engine{Ulimits: Ulimits{Core: tc.core}}}
		if got := b.CoreLimit(); got != tc.engine {
			t.Errorf("CoreLimit(%q) = %q, want %q", tc.core, got, tc.engine)
		}
		if got := b.SystemdCoreLimit(); got != tc.systemd {
			t.Errorf("SystemdCoreLimit(%q) = %q, want %q", tc.core, got, tc.systemd)
		}
	}
}

// TestImageTagVersion covers the tag parsing the health-check gate rests on. The
// unknown case is the important one: a tag with no version must report "unknown",
// never a guess in either direction.
func TestImageTagVersion(t *testing.T) {
	cases := []struct {
		tag          string
		major, minor int
		known        bool
	}{
		{"10.26.1.5", 10, 26, true},
		{"10.26", 10, 26, true},
		{"11.0.0.1", 11, 0, true},
		{"10.26.0-rc1", 10, 26, true},
		{"9.13.1.4", 9, 13, true},
		{"latest", 0, 0, false},
		{"", 0, 0, false},
		{"10", 0, 0, false}, // no minor to compare
		{"stable.build", 0, 0, false},
	}
	for _, tc := range cases {
		var img Image
		img.Tag = tc.tag
		major, minor, known := img.TagVersion()
		if known != tc.known || (known && (major != tc.major || minor != tc.minor)) {
			t.Errorf("TagVersion(%q) = (%d, %d, %v), want (%d, %d, %v)",
				tc.tag, major, minor, known, tc.major, tc.minor, tc.known)
		}
	}

	// AtLeast compares major before minor, so a newer major with a lower minor wins.
	for _, tc := range []struct {
		tag       string
		ok, known bool
	}{
		{"10.26.0.1", true, true},
		{"10.27.0.1", true, true},
		{"11.0.0.1", true, true},
		{"10.25.9.9", false, true},
		{"9.99.0.0", false, true},
		{"latest", false, false},
	} {
		var img Image
		img.Tag = tc.tag
		ok, known := img.AtLeast(HealthCheckMinMajor, HealthCheckMinMinor)
		if ok != tc.ok || known != tc.known {
			t.Errorf("AtLeast(%q) = (%v, %v), want (%v, %v)", tc.tag, ok, known, tc.ok, tc.known)
		}
	}
}

// TestValidateHealthCheck covers the opt-in probe. With no cmd it uses the built-in
// readiness endpoint, which only exists from 10.26 -- so an older or
// unidentifiable tag is refused rather than deploying a probe that fails forever
// (and, under podman's auto-restart, loops). An explicit cmd is the escape hatch
// and skips the gate.
func TestValidateHealthCheck(t *testing.T) {
	enabled := func(p Platform, tag string) *Config {
		c := validContainerConfig(p, "true")
		c.Image.Tag = tag
		block := &c.Docker.Engine
		if p == Podman {
			block = &c.Podman.Engine
		}
		block.HealthCheck.Enabled = true
		return c
	}

	t.Run("built-in probe needs 10.26 or later", func(t *testing.T) {
		c := enabled(Docker, "10.26.0.5")
		if err := c.Validate(Docker); err != nil {
			t.Errorf("10.26 must be accepted: %v", err)
		}
		c = enabled(Podman, "11.1.0.0")
		if err := c.Validate(Podman); err != nil {
			t.Errorf("a later major must be accepted: %v", err)
		}
	})

	t.Run("an older broker is refused", func(t *testing.T) {
		c := enabled(Docker, "10.25.1.4")
		err := c.Validate(Docker)
		if err == nil || !strings.Contains(err.Error(), "older than 10.26") {
			t.Fatalf("expected the too-old error, got: %v", err)
		}
		if !strings.Contains(err.Error(), "healthCheck.cmd") {
			t.Errorf("the error should offer the explicit-cmd escape hatch, got: %v", err)
		}
	})

	t.Run("an unidentifiable tag is refused", func(t *testing.T) {
		c := enabled(Docker, "latest")
		err := c.Validate(Docker)
		if err == nil || !strings.Contains(err.Error(), "cannot be read from image.tag") {
			t.Fatalf("expected the unknown-version error, got: %v", err)
		}
	})

	t.Run("an explicit cmd skips the version gate", func(t *testing.T) {
		c := enabled(Docker, "9.13.1.4") // far older than the built-in probe needs
		c.Docker.HealthCheck.Cmd = []string{"curl", "-fs", "http://localhost:8080/SEMP/v2/monitor"}
		if err := c.Validate(Docker); err != nil {
			t.Errorf("an operator-supplied probe must not be version-gated: %v", err)
		}
		// It still reaches exec, so it keeps the boundary check, which is the module's now.
		c.Docker.HealthCheck.Cmd = []string{"curl", "-fs\n"}
		if err := c.Validate(Docker); err == nil || !strings.Contains(err.Error(), "docker.healthCheck.cmd[1]") {
			t.Errorf("expected a control-character error for the probe argv, got: %v", err)
		}
	})

	t.Run("disabled is the default and stays legal on any tag", func(t *testing.T) {
		c := validContainerConfig(Podman, "false") // tag "latest", health check off
		if err := c.Validate(Podman); err != nil {
			t.Errorf("a disabled health check must validate: %v", err)
		}
	})
}

// TestValidateContainerBridge: bridge is legal with or without ports. An empty list
// publishes nothing, which is the operator's call -- it used to be refused, back when
// config.Load filled a default set a hand-built config lacked.
func TestValidateContainerBridge(t *testing.T) {
	for _, p := range []Platform{Docker, Podman} {
		for _, ports := range [][]string{nil, {"55555:55555"}} {
			c := validContainerConfig(p, "true")
			n := &c.Docker.Network
			if p == Podman {
				n = &c.Podman.Network
			}
			n.Mode = "bridge"
			n.Ports = ports
			if err := c.Validate(p); err != nil {
				t.Errorf("%s bridge with ports %v Validate returned error: %v", p, ports, err)
			}
		}
	}
}

// TestValidateContainerIdentifiers covers the format checks on the values that
// reach the compose/quadlet artifact in structural positions: a container or node
// name carrying a colon, '=' or newline would produce a broken artifact instead of
// an error. The container name is the module's docker.name; the node names are this
// tool's own.
func TestValidateContainerIdentifiers(t *testing.T) {
	bad := []string{"sol ace", "sol:ace", "sol=ace", "sol\nace", "sol/ace"}
	for _, name := range bad {
		t.Run("docker.name "+name, func(t *testing.T) {
			c := validContainerConfig(Docker, "true")
			c.Docker.Name = name
			if err := c.Validate(Docker); err == nil || !strings.Contains(err.Error(), "docker.name") {
				t.Errorf("expected a docker.name format error for %q, got: %v", name, err)
			}
		})
		t.Run("redundancy.backup.name "+name, func(t *testing.T) {
			c := validContainerConfig(Podman, "true")
			c.Redundancy.Backup.Name = name
			if err := c.Validate(Podman); err == nil || !strings.Contains(err.Error(), "redundancy.backup.name") {
				t.Errorf("expected a redundancy.backup.name format error for %q, got: %v", name, err)
			}
		})
	}
	// Standalone leaves the backup/monitor rows empty, which must stay legal: the
	// format check skips empty values, since emptiness is requireAll's job.
	c := validContainerConfig(Docker, "false")
	c.Redundancy.Backup.Name, c.Redundancy.Monitor.Name = "", ""
	if err := c.Validate(Docker); err != nil {
		t.Errorf("standalone with empty backup/monitor names must validate: %v", err)
	}
}

// TestValidateContainerRunUser pins the module's runAs form: a numeric uid:gid, or the
// word default for the image's own user. A name, a bare uid or a leading zero is refused,
// naming the key.
func TestValidateContainerRunUser(t *testing.T) {
	for _, p := range []Platform{Docker, Podman} {
		key := platformKey(p) + ".runAs"
		for _, ok := range []string{"0:0", "1000:1000", "1000001:0", "default"} {
			c := validContainerConfig(p, "true")
			c.Docker.RunAs, c.Podman.RunAs = ok, ok
			if err := c.Validate(p); err != nil {
				t.Errorf("%s %q must be accepted: %v", key, ok, err)
			}
		}
		for _, bad := range []string{"1000", "solace:solace", "1000 1000", "1000:", "root:root:root", "root\n",
			"007:0"} {
			c := validContainerConfig(p, "true")
			c.Docker.RunAs, c.Podman.RunAs = bad, bad
			if err := c.Validate(p); err == nil || !strings.Contains(err.Error(), key) {
				t.Errorf("expected a %s format error for %q, got: %v", key, bad, err)
			}
		}
	}
}

// TestValidateK8sKeyValueEntries covers the "key: value" fragments the CR renderer
// emits as mapping entries. The renderer quotes both halves, so the only
// unrecoverable shape is an entry with no key -- which used to be pasted into the
// manifest verbatim and corrupt it. The Service annotations are a mapping now
// (kubernetes.service.annotations), so only the placement labels are fragments.
func TestValidateK8sKeyValueEntries(t *testing.T) {
	cases := []struct {
		name  string
		apply func(*Config)
		field string
	}{
		{"label with an empty key", func(c *Config) {
			c.K8s.Placement.LabelsPrimary = []string{" : solace"}
		}, "kubernetes.placement.labelsPrimary[0]"},
		{"label without a colon", func(c *Config) {
			c.K8s.Placement.LabelsMonitor = []string{"not-a-pair"}
		}, "kubernetes.placement.labelsMonitor[0]"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := validK8sConfig()
			tc.apply(c)
			err := c.Validate(K8s)
			if err == nil || !strings.Contains(err.Error(), tc.field) {
				t.Fatalf("expected an error naming %s, got: %v", tc.field, err)
			}
		})
	}
	// A value carrying a colon is fine: the renderer quotes it.
	c := validK8sConfig()
	c.K8s.Service.Annotations = map[string]string{"external-dns.alpha.kubernetes.io/target": "https://x:8443"}
	c.K8s.Placement.LabelsPrimary = []string{"nodetype: solace"}
	if err := c.Validate(K8s); err != nil {
		t.Errorf("a quoted-safe value must be accepted: %v", err)
	}
}

// TestValidatePullPolicy covers the enum, now the module's, plus the empty case, which
// must stay legal: ApplyDefaults fills IfNotPresent, and the module takes an empty word as
// the cluster's own default.
func TestValidatePullPolicy(t *testing.T) {
	for _, ok := range []string{"", "Always", "IfNotPresent", "Never"} {
		c := validK8sConfig()
		c.K8s.ImagePullPolicy = ok
		if err := c.Validate(K8s); err != nil {
			t.Errorf("pullPolicy %q must be accepted: %v", ok, err)
		}
	}
	c := validK8sConfig()
	c.K8s.ImagePullPolicy = "always" // k8s is case-sensitive here
	if err := c.Validate(K8s); err == nil || !strings.Contains(err.Error(), "\n  kubernetes.imagePullPolicy: ") {
		t.Errorf("expected a pullPolicy enum error, got: %v", err)
	}
}

// TestValidateK8sSecurityIDs: the four pod security ids reach the CR unquoted
// (render.writeSecurity), where kubectl re-reads them as YAML -- so the module refuses at
// load every stated spelling other than plain decimal digits up to the id ceiling
// Kubernetes enforces, naming the key and never echoing a refused shape. Each pair is
// stated whole or not at all, and the word default on both ids of a pair states none. An id
// of 0 is this tool's own refusal (TestOwnRuleK8sSecurityIDs in validate_test.go).
func TestValidateK8sSecurityIDs(t *testing.T) {
	pairs := []struct {
		first, second string
		set           func(c *Config, first, second string)
	}{
		{"kubernetes.securityContext.runAsUser", "kubernetes.securityContext.fsGroup", func(c *Config, a, b string) {
			c.K8s.SecurityContext.RunAsUser, c.K8s.SecurityContext.FSGroup = a, b
		}},
		{"kubernetes.containerSecurity.runAsUser", "kubernetes.containerSecurity.runAsGroup", func(c *Config, a, b string) {
			c.K8s.ContainerSecurity.RunAsUser, c.K8s.ContainerSecurity.RunAsGroup = a, b
		}},
	}
	good := [][2]string{{"", ""}, {"1", "1"}, {"1000001", "1000002"}, {"2147483647", "2147483647"}, {"default", "default"}}
	const aboveCeiling = "2147483648"
	bad := []string{"abc", "-1", "+5", "1e6", "1000.0", " 1000", "1000 ", "1000\n", "007", "010", "0x3E8",
		"1_000", "true", "1000001\n  developer: true", "1000001\n---\nkind: Secret", "9223372036854775808", aboveCeiling}
	for _, pr := range pairs {
		for _, g := range good {
			t.Run("accepts/"+pr.first+"/"+g[0], func(t *testing.T) {
				c := validK8sConfig()
				pr.set(c, g[0], g[1])
				if err := c.Validate(K8s); err != nil {
					t.Errorf("%s = %q and %s = %q must be accepted: %v", pr.first, g[0], pr.second, g[1], err)
				}
			})
		}
		for _, v := range bad {
			for _, side := range []string{pr.first, pr.second} {
				t.Run("refuses/"+side+"/"+v, func(t *testing.T) {
					c := validK8sConfig()
					if side == pr.first {
						pr.set(c, v, "1000")
					} else {
						pr.set(c, "1000", v)
					}
					err := c.Validate(K8s)
					if err == nil {
						t.Fatalf("%s = %q must be refused", side, v)
					}
					// The module's line starts with the key, then the number when one is shown.
					if msg := err.Error(); !strings.Contains(msg, "\n  "+side+": ") &&
						!strings.Contains(msg, "\n  "+side+" ") {
						t.Errorf("error %q should name %s", err, side)
					}
					// Only a number above the ceiling is shown; a refused shape never is.
					if v != aboveCeiling && strings.Contains(err.Error(), strconv.Quote(v)) {
						t.Errorf("error %q echoed the refused value", err)
					}
				})
			}
		}
		t.Run("refuses one id of "+pr.first+" without the other", func(t *testing.T) {
			c := validK8sConfig()
			pr.set(c, "1000", "")
			if err := c.Validate(K8s); err == nil || !strings.Contains(err.Error(), "\n  "+pr.second+": is not stated") {
				t.Errorf("err = %v, want %s refused as not stated", err, pr.second)
			}
			c = validK8sConfig()
			pr.set(c, "default", "1000")
			if err := c.Validate(K8s); err == nil || !strings.Contains(err.Error(), "\n  "+pr.first+": is not stated") {
				t.Errorf("err = %v, want %s (the word default) refused as not stated", err, pr.first)
			}
		})
	}
}

// TestLoadSecurityIDsAsWritten pins that the check sees what the operator TYPED: YAML
// hands a scalar to a string field verbatim, so an unquoted 1e6 or 010 reaches validation
// as those characters, not as a number yaml has already reinterpreted.
func TestLoadSecurityIDsAsWritten(t *testing.T) {
	ok := writeTempYAML(t, minimalK8s("  securityContext:\n    runAsUser: 1000001\n    fsGroup: 1000002\n"))
	if _, err := Load(ok, K8s); err != nil {
		t.Errorf("unquoted decimal ids must load: %v", err)
	}
	// Both ids of the pair are stated, so the refusal is the spelling's and not the pair's.
	for _, tc := range []struct{ body, field string }{
		{"  securityContext:\n    runAsUser: 1e6\n    fsGroup: 1000\n", "kubernetes.securityContext.runAsUser"},
		{"  securityContext:\n    runAsUser: 1000\n    fsGroup: 010\n", "kubernetes.securityContext.fsGroup"},
	} {
		_, err := Load(writeTempYAML(t, minimalK8s(tc.body)), K8s)
		if err == nil || !strings.Contains(err.Error(), "the env file has 1 problem") ||
			!strings.Contains(err.Error(), "\n  "+tc.field+": ") {
			t.Errorf("Load(%q) err = %v, want the one refusal naming %s", tc.body, err, tc.field)
		}
	}
}

// TestValidateK8sDNSLabels covers H4: kubernetes.namespace, kubernetes.name, the
// four existing Secret names, and operator.namespace reach a hand-built Secret/namespace
// manifest by string concatenation (k8s/secrets.go, k8s/prep.go) or the CR
// (render/render.go), so a malformed value must be rejected as a Kubernetes
// DNS-1123 label or subdomain -- naming the field -- rather than splicing an extra
// document or a broken mapping into the applied YAML. The module holds the name, the
// namespace and its two Secret keys; this tool holds operator.namespace and its own two
// Secret keys to the same rules.
func TestValidateK8sDNSLabels(t *testing.T) {
	type field struct {
		field string
		set   func(*Config, string)
	}
	// A namespace must be a single LABEL, and so must kubernetes.name: it is
	// suffixed into the StatefulSet/Service/pod names the operator derives, and a
	// Service name cannot carry a dot.
	labelFields := []field{
		{"kubernetes.namespace", func(c *Config, v string) { c.K8s.Namespace = v }},
		{"kubernetes.name", func(c *Config, v string) { c.K8s.Name = v }},
		{"kubernetes.operator.namespace", func(c *Config, v string) { c.K8s.Operator.Namespace = v }},
	}
	// Secret names are the looser SUBDOMAIN rule, which is what Kubernetes really
	// enforces on them. Holding these to the label rule would reject
	// "prod.solace-admin-secret" -- accepted by kubectl today -- for no benefit. The
	// credentials name drops semp.adminPass, since a Secret is named or built, never both.
	subdomainFields := []field{
		{"kubernetes.secrets.credentials.existing", func(c *Config, v string) {
			c.SEMP.AdminPass, c.K8s.Secrets.Credentials.Existing = "", v
		}},
		{"kubernetes.secrets.imagePull.existing", func(c *Config, v string) { c.K8s.Secrets.ImagePull.Existing = v }},
		{"kubernetes.secrets.tls.existing", func(c *Config, v string) { c.K8s.Secrets.TLS.Existing = v }},
		{"kubernetes.secrets.additionalUsers.existing", func(c *Config, v string) {
			c.K8s.Secrets.AdditionalUsers.Existing = v
		}},
	}
	type badCase struct{ name, value string }
	// Rejected by BOTH rules -- these are the shapes that would splice an extra
	// document or a broken mapping into the hand-built YAML.
	shared := []badCase{
		{"uppercase", "Solace-NS"},
		{"leading hyphen", "-solace"},
		{"newline plus doc separator", "solace\n---"},
		{"colon", "sol:ace"},
		{"space", "sol ace"},
	}

	check := func(t *testing.T, f field, good string, bad []badCase) {
		t.Helper()
		t.Run(f.field+"/valid", func(t *testing.T) {
			c := validK8sConfig()
			f.set(c, good)
			if err := c.Validate(K8s); err != nil {
				t.Errorf("%q must be accepted for %s: %v", good, f.field, err)
			}
		})
		for _, bc := range bad {
			t.Run(f.field+"/"+bc.name, func(t *testing.T) {
				c := validK8sConfig()
				f.set(c, bc.value)
				err := c.Validate(K8s)
				if err == nil || !strings.Contains(err.Error(), f.field) {
					t.Errorf("expected a %s error naming the field for %q, got: %v", f.field, bc.value, err)
				}
			})
		}
	}

	for _, f := range labelFields {
		check(t, f, "good-value", append(append([]badCase{}, shared...),
			badCase{"dot", "sol.ace"},
			badCase{"64 characters", strings.Repeat("a", 64)},
		))
	}
	for _, f := range subdomainFields {
		// The dot moves to the VALID side here: that is the whole difference
		// between the two rules, so it is pinned rather than left implied.
		check(t, f, "prod.solace-admin-secret", append(append([]badCase{}, shared...),
			badCase{"leading dot", ".solace"},
			badCase{"double dot", "sol..ace"},
			badCase{"254 characters", strings.Repeat("a", 254)},
			badCase{"a 64-character part", strings.Repeat("a", 64)},
		))
		t.Run(f.field+"/63-plus characters are fine for a subdomain", func(t *testing.T) {
			c := validK8sConfig()
			f.set(c, strings.Repeat("a", 40)+"."+strings.Repeat("b", 40))
			if err := c.Validate(K8s); err != nil {
				t.Errorf("an 81-character secret name of two parts is legal as a subdomain: %v", err)
			}
		})
	}
}

// TestValidateK8sOptionalSecretNamesStayOptional pins the rule-8 regression the
// H4 hardening could have introduced: the existing Secret names and
// operator.namespace were never mandatory, and adding the DNS-1123 shape check
// must not start requiring them -- every existing env file that leaves one
// blank must keep loading.
func TestValidateK8sOptionalSecretNamesStayOptional(t *testing.T) {
	c := validK8sConfig()
	c.K8s.Secrets = KubeSecrets{}
	c.K8s.Operator.Namespace = ""
	if err := c.Validate(K8s); err != nil {
		t.Errorf("empty optional secret-name fields must still validate: %v", err)
	}
}

// TestValidatePlacementAffinity covers the additive affinity blocks: an operator or
// topologyKey the API server would reject should fail here, where the message can
// name the field.
func TestValidatePlacementAffinity(t *testing.T) {
	cases := []struct {
		name  string
		apply func(*Config)
		want  string
	}{
		{"unknown operator", func(c *Config) {
			c.K8s.Placement.NodeAffinity.Required = []NodeMatchExpr{{Key: "k", Operator: "Contains"}}
		}, "required[0].operator is invalid"},
		{"missing key", func(c *Config) {
			c.K8s.Placement.NodeAffinity.Required = []NodeMatchExpr{{Operator: "Exists"}}
		}, "required[0].key must be set"},
		{"In without values", func(c *Config) {
			c.K8s.Placement.NodeAffinity.Required = []NodeMatchExpr{{Key: "k", Operator: "In"}}
		}, "values must not be empty"},
		{"preferred term operator", func(c *Config) {
			c.K8s.Placement.NodeAffinity.Preferred = []WeightedNodeTerm{
				{Weight: 50, Match: []NodeMatchExpr{{Key: "k", Operator: "nope"}}},
			}
		}, "preferred[0].match[0].operator"},
		{"pod affinity without topologyKey", func(c *Config) {
			c.K8s.Placement.PodAffinity = []PodAffinityTerm{{MatchLabels: map[string]string{"a": "b"}}}
		}, "podAffinity[0].topologyKey must be set"},
		{"pod anti-affinity without topologyKey", func(c *Config) {
			c.K8s.Placement.Spread = "none" // podAntiAffinity is refused beside any other spread
			c.K8s.Placement.PodAntiAffinity = []PodAffinityTerm{{Weight: 10}}
		}, "podAntiAffinity[0].topologyKey must be set"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := validK8sConfig()
			tc.apply(c)
			err := c.Validate(K8s)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("expected an error containing %q, got: %v", tc.want, err)
			}
		})
	}

	// A fully populated, valid set must pass, including Exists with no values.
	c := validK8sConfig()
	c.K8s.Placement.NodeAffinity = NodeAffinity{
		Preferred: []WeightedNodeTerm{{Weight: 100, Match: []NodeMatchExpr{{Key: "zone", Operator: "In", Values: []string{"a"}}}}},
		Required:  []NodeMatchExpr{{Key: "solace", Operator: "Exists"}},
	}
	c.K8s.Placement.PodAffinity = []PodAffinityTerm{{TopologyKey: "kubernetes.io/hostname", Weight: 5}}
	c.K8s.Placement.Spread = "none"
	c.K8s.Placement.PodAntiAffinity = []PodAffinityTerm{{TopologyKey: "topology.kubernetes.io/zone"}}
	if err := c.Validate(K8s); err != nil {
		t.Errorf("a valid affinity set must be accepted: %v", err)
	}
}

func TestValidateContainerBadNetworkMode(t *testing.T) {
	c := validContainerConfig(Podman, "true")
	c.Podman.Network.Mode = "sidecar"
	if err := c.Validate(Podman); err == nil || !strings.Contains(err.Error(), "\n  podman.network.mode: ") {
		t.Errorf("expected bad network mode error, got: %v", err)
	}
}

// TestValidateDockerComposeCommand: docker.compose is a word now, not a command line --
// empty or plugin for `docker compose`, standalone for the docker-compose binary. Any
// other word is refused naming the key, and standalone has no context flag, so a stated
// docker.context beside it is refused naming docker.context.
func TestValidateDockerComposeCommand(t *testing.T) {
	for _, ok := range []string{"", "plugin", "standalone"} {
		c := validContainerConfig(Docker, "true")
		c.Docker.Compose = ok
		if err := c.Validate(Docker); err != nil {
			t.Errorf("docker.compose %q must be accepted: %v", ok, err)
		}
	}
	c := validContainerConfig(Docker, "true")
	c.Docker.Compose = "docker-compose"
	if err := c.Validate(Docker); err == nil || !strings.Contains(err.Error(), "\n  docker.compose: ") {
		t.Errorf("expected docker.compose refused, got: %v", err)
	}
	c = validContainerConfig(Docker, "true")
	c.Docker.Compose, c.Docker.Context = "standalone", "remote"
	if err := c.Validate(Docker); err == nil || !strings.Contains(err.Error(), "\n  docker.context: ") {
		t.Errorf("expected docker.context refused beside standalone compose, got: %v", err)
	}
}

func TestValidateUnknownPlatform(t *testing.T) {
	c := &Config{Redundancy: Redundancy{Enabled: "true"}}
	// Reach the platform switch, not the scaling checks ahead of it.
	c.Scaling.MaxConnections = 100
	c.Scaling.MaxGuaranteedMsgMB = 10
	err := c.Validate(Platform("nope"))
	if err == nil || !strings.Contains(err.Error(), "unknown platform") {
		t.Errorf("expected unknown platform error, got: %v", err)
	}
	if err := c.ValidateLight(Platform("nope")); err == nil || !strings.Contains(err.Error(), "unknown platform") {
		t.Errorf("ValidateLight: expected unknown platform error, got: %v", err)
	}
}

// TestValidateBadRedundancy: redundancy.enabled is this tool's own enum, checked by the
// full check once the module accepts the file, and first among the light check's own rules.
func TestValidateBadRedundancy(t *testing.T) {
	c := validK8sConfig()
	c.Redundancy.Enabled = "sometimes"
	if err := c.Validate(K8s); err == nil || !strings.Contains(err.Error(), "redundancy.enabled must be") {
		t.Errorf("expected redundancy enum error, got: %v", err)
	}
	if err := c.ValidateLight(K8s); err == nil || !strings.Contains(err.Error(), "redundancy.enabled must be") {
		t.Errorf("ValidateLight: expected redundancy enum error, got: %v", err)
	}
}

// envTree writes the fixture layout the resolver is exercised against and
// returns its root: a base-dir copy that shadows an env/ copy of the same name,
// a file reachable only through the env/ fallback, the default name in env/, a
// nested path outside env/ plus a same-named decoy inside it, and a directory
// occupying a candidate path.
func envTree(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	for _, rel := range []string{
		"solo.yaml",          // base dir only
		"dev.yaml",           // shadows env/dev.yaml
		"env/dev.yaml",       // shadowed
		"env/only.yaml",      // env/ fallback only
		"env/env.yaml",       // the default name, via the fallback
		"sub/nested.yaml",    // reached as a path
		"env/sub/decoy.yaml", // must stay unreachable from "sub/decoy.yaml"
	} {
		p := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatalf("MkdirAll %s: %v", p, err)
		}
		if err := os.WriteFile(p, []byte("redundancy:\n  enabled: \"false\"\n"), 0o600); err != nil {
			t.Fatalf("WriteFile %s: %v", p, err)
		}
	}
	if err := os.MkdirAll(filepath.Join(root, "adir"), 0o755); err != nil {
		t.Fatalf("MkdirAll adir: %v", err)
	}
	return root
}

func TestResolveEnvPath(t *testing.T) {
	root := envTree(t)
	at := func(rel string) string { return filepath.Join(root, filepath.FromSlash(rel)) }

	tests := []struct {
		name    string
		base    string
		in      string
		want    string
		wantErr []string
	}{
		{name: "bare name in the base dir", base: root, in: "solo.yaml", want: at("solo.yaml")},
		{name: "base dir shadows env dir", base: root, in: "dev.yaml", want: at("dev.yaml")},
		{name: "falls back to the env dir", base: root, in: "only.yaml", want: at("env/only.yaml")},
		{name: "empty name uses the default", base: root, in: "", want: at("env/env.yaml")},
		{
			name: "no extension is inferred", base: root, in: "dev",
			wantErr: []string{`env file "dev" not found`, strconv.Quote(at("env/dev"))},
		},
		{name: "path is used verbatim", base: root, in: at("sub/nested.yaml"), want: at("sub/nested.yaml")},
		{
			// A path names one file; it must not be retried under env/.
			name: "path does not fall back to the env dir", base: root, in: at("sub/decoy.yaml"),
			wantErr: []string{"not found", strconv.Quote(at("sub/decoy.yaml"))},
		},
		{
			name: "base dir is ignored for a path", base: root, in: filepath.FromSlash("sub/nested.yaml"),
			wantErr: []string{strconv.Quote(filepath.FromSlash("sub/nested.yaml"))},
		},
		{
			name: "a directory is not a match", base: root, in: "adir",
			wantErr: []string{`env file "adir" not found`},
		},
		{
			name: "not found names both candidates", base: root, in: "missing.yaml",
			wantErr: []string{strconv.Quote(at("missing.yaml")), strconv.Quote(at("env/missing.yaml"))},
		},
		{
			name: "control characters are rejected", base: root, in: "dev\n.yaml",
			wantErr: []string{"control characters are not allowed"},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ResolveEnvPath(tc.base, tc.in)
			if len(tc.wantErr) > 0 {
				if err == nil {
					t.Fatalf("ResolveEnvPath(%q, %q) = %q, want an error", tc.base, tc.in, got)
				}
				for _, want := range tc.wantErr {
					if !strings.Contains(err.Error(), want) {
						t.Errorf("error %q does not contain %q", err.Error(), want)
					}
				}
				return
			}
			if err != nil {
				t.Fatalf("ResolveEnvPath(%q, %q) returned error: %v", tc.base, tc.in, err)
			}
			if got != tc.want {
				t.Errorf("ResolveEnvPath(%q, %q) = %q, want %q", tc.base, tc.in, got, tc.want)
			}
		})
	}
}

// An empty baseDir means the current directory, for both candidates.
func TestResolveEnvPathEmptyBaseDir(t *testing.T) {
	root := envTree(t)
	t.Chdir(root)

	cases := []struct{ in, want string }{
		{"dev.yaml", "dev.yaml"},
		{"only.yaml", filepath.Join("env", "only.yaml")},
		{"", filepath.Join("env", EnvFileDefault)},
		{filepath.FromSlash("sub/nested.yaml"), filepath.FromSlash("sub/nested.yaml")},
	}
	for _, tc := range cases {
		got, err := ResolveEnvPath("", tc.in)
		if err != nil {
			t.Errorf("ResolveEnvPath(\"\", %q) returned error: %v", tc.in, err)
			continue
		}
		if got != tc.want {
			t.Errorf("ResolveEnvPath(\"\", %q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

// The default name resolves in the base dir before the env/ fallback is tried.
func TestResolveEnvPathDefaultInBaseDir(t *testing.T) {
	root := t.TempDir()
	want := filepath.Join(root, EnvFileDefault)
	if err := os.WriteFile(want, []byte("redundancy:\n  enabled: \"false\"\n"), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	got, err := ResolveEnvPath(root, "")
	if err != nil {
		t.Fatalf("ResolveEnvPath returned error: %v", err)
	}
	if got != want {
		t.Errorf("ResolveEnvPath(%q, \"\") = %q, want %q", root, got, want)
	}
}

func writeTempYAML(t *testing.T, content string) string {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "env.yaml")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	return path
}

func TestLoadSuccess(t *testing.T) {
	yaml := `redundancy:
  enabled: "false"
image:
  name: solace/broker
  tag: latest
semp:
  adminPass: s3cret
kubernetes:
  name: mybroker
  namespace: sol-ns
  storage:
    msgNodeSize: 30Gi
`
	path := writeTempYAML(t, yaml)
	c, err := Load(path, K8s)
	if err != nil {
		t.Fatalf("Load returned error: %v", err)
	}
	if c == nil {
		t.Fatal("Load returned nil config")
	}
	if c.K8s.Name != "mybroker" || c.K8s.Namespace != "sol-ns" {
		t.Errorf("loaded config = %+v", c.K8s)
	}
	// Defaults were applied during Load.
	if c.K8s.UpdateStrategy != "automatedRolling" {
		t.Errorf("UpdateStrategy default not applied: %q", c.K8s.UpdateStrategy)
	}
}

func TestLoadReadError(t *testing.T) {
	_, err := Load(filepath.Join(t.TempDir(), "does-not-exist.yaml"), K8s)
	if err == nil || !strings.Contains(err.Error(), "read env file") {
		t.Errorf("expected read error, got: %v", err)
	}
}

func TestLoadParseError(t *testing.T) {
	path := writeTempYAML(t, "]")
	_, err := Load(path, K8s)
	if err == nil || !strings.Contains(err.Error(), "parse env file") {
		t.Errorf("expected parse error, got: %v", err)
	}
}

// TestLoadRejectsTheOldK8sSection pins the deliberate hard break: the platform
// section is `kubernetes:`, and the old `k8s:` spelling is not aliased. Strict
// decoding is what refuses it, so the test asserts the ordinary unknown-key error
// rather than a bespoke hint -- there is no migration path in the loader, and an
// env file that quietly kept working under both names would make the rename a lie.
func TestLoadRejectsTheOldK8sSection(t *testing.T) {
	path := writeTempYAML(t, "k8s:\n  name: b\n  namespace: ns\n")
	_, err := Load(path, K8s)
	if err == nil {
		t.Fatal("the old k8s: section should not load")
	}
	if !strings.Contains(err.Error(), "parse env file") || !strings.Contains(err.Error(), "k8s") {
		t.Errorf("error %q should be the strict-decoding error naming the k8s field", err.Error())
	}
}

func TestLoadUnknownField(t *testing.T) {
	path := writeTempYAML(t, "bogusTopLevelKey: 123\n")
	_, err := Load(path, K8s)
	if err == nil || !strings.Contains(err.Error(), "parse env file") {
		t.Errorf("expected unknown-field parse error, got: %v", err)
	}
}

// A legacy bash env file handed to -e is the likeliest way to get a file that is
// not YAML, so the error says so and names the converter.
func TestLoadBashEnvFileHint(t *testing.T) {
	path := writeTempYAML(t, "#!/bin/bash\nSOLBK_NAME=\"broker\"\nSOLBK_NS=\"solace\"\n")
	_, err := Load(path, K8s)
	if err == nil {
		t.Fatal("a bash env file should not load")
	}
	for _, want := range []string{"not valid YAML", "this looks like a legacy bash env file", "solace-util convert"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not mention %q", err.Error(), want)
		}
	}
}

// Any other non-YAML file still says the file must be YAML, and still points at
// the converter as the way to migrate a bash one.
func TestLoadNotYAMLHint(t *testing.T) {
	path := writeTempYAML(t, "this is just a sentence, not a mapping\n")
	_, err := Load(path, K8s)
	if err == nil {
		t.Fatal("a non-YAML file should not load")
	}
	for _, want := range []string{"not valid YAML", "env/sample.yaml", "solace-util convert"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not mention %q", err.Error(), want)
		}
	}
	// The generic hint mentions converting a bash env file, so the check is for
	// the identification phrase the bash-specific branch adds, not the words.
	if strings.Contains(err.Error(), "this looks like a legacy bash env file") {
		t.Errorf("a plain non-YAML file must not be identified as a bash env file: %v", err)
	}
}

// A file that is valid YAML but carries an unknown key is a schema problem, not
// a format one: it must not gain the convert hint.
func TestLoadUnknownFieldHasNoConvertHint(t *testing.T) {
	path := writeTempYAML(t, "bogusTopLevelKey: 123\n")
	_, err := Load(path, K8s)
	if err == nil {
		t.Fatal("an unknown key should not load")
	}
	if strings.Contains(err.Error(), "solace-util convert") || strings.Contains(err.Error(), "not valid YAML") {
		t.Errorf("unknown-key error should stay a schema error, got: %v", err)
	}
}

func TestLoadValidationError(t *testing.T) {
	// Parses fine, but the module's mandatory keys are missing -> Validate fails with its
	// list: image.name, kubernetes.name and kubernetes.namespace.
	path := writeTempYAML(t, "redundancy:\n  enabled: \"false\"\n")
	_, err := Load(path, K8s)
	if err == nil || !strings.Contains(err.Error(), "the env file has 3 problems") {
		t.Errorf("expected validation error, got: %v", err)
	}
}

// --- secret references (*Env keys) -------------------------------------------

// minimalK8s is the smallest valid k8s document, with body appended, so a secret
// -reference test can assert on resolution rather than on unrelated mandatory
// fields.
func minimalK8s(body string) string {
	return "redundancy:\n  enabled: \"false\"\n" +
		"image:\n  name: solace/broker\n  tag: \"10.26.0\"\n" +
		"kubernetes:\n  name: b\n  namespace: ns\n  storage:\n    msgNodeSize: 10Gi\n" +
		body
}

// TestLoadResolvesSecretRefs is the point of the *Env keys: an env file that
// carries no secret at all still loads into a fully-populated config.
func TestLoadResolvesSecretRefs(t *testing.T) {
	t.Setenv("SOLACE_TEST_ADMIN", "from-env")
	t.Setenv("SOLACE_TEST_APPUSER", "app-from-env")
	path := writeTempYAML(t, minimalK8s(
		"semp:\n  adminPassEnv: SOLACE_TEST_ADMIN\n"+
			"  additionalUsers:\n    - username: appuser\n      accessLevel: read-only\n      passwordEnv: SOLACE_TEST_APPUSER\n"))
	c, err := Load(path, K8s)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if c.SEMP.AdminPass != "from-env" {
		t.Errorf("semp.adminPass = %q, want the value of SOLACE_TEST_ADMIN", c.SEMP.AdminPass)
	}
	if len(c.SEMP.AdditionalUsers) != 1 || c.SEMP.AdditionalUsers[0].Password != "app-from-env" {
		t.Errorf("additionalUsers = %+v", c.SEMP.AdditionalUsers)
	}
}

func TestLoadSecretRefErrors(t *testing.T) {
	t.Setenv("SOLACE_TEST_SET", "UNIQUE-ENV-VALUE")
	t.Setenv("SOLACE_TEST_EMPTY", "")
	cases := []struct {
		name string
		body string
		want []string
	}{
		{
			"unset variable",
			"semp:\n  adminPassEnv: SOLACE_TEST_MISSING\n",
			[]string{"semp.adminPassEnv", "SOLACE_TEST_MISSING", "not set"},
		},
		{
			// An exported-but-empty variable is the likelier operator mistake, and it
			// would otherwise deploy a broker with a blank password.
			"empty variable",
			"semp:\n  adminPassEnv: SOLACE_TEST_EMPTY\n",
			[]string{"semp.adminPassEnv", "set but empty"},
		},
		{
			"both keys set",
			"semp:\n  adminPass: UNIQUE-LITERAL-VALUE\n  adminPassEnv: SOLACE_TEST_SET\n",
			[]string{"semp.adminPass", "semp.adminPassEnv", "both set"},
		},
		{
			// The reference key takes a NAME; ${...} is the way that goes wrong.
			"value where a name belongs",
			"semp:\n  adminPassEnv: ${SOLACE_TEST_SET}\n",
			[]string{"semp.adminPassEnv", "holds a variable reference"},
		},
		{
			// A name that fails the name rules is not echoed back: the likeliest such
			// "name" is the secret itself, pasted into the reference key by mistake.
			// UNIQUE-LITERAL-VALUE is caught by the no-leak assertion below.
			"invalid name is not echoed",
			"semp:\n  adminPassEnv: UNIQUE-LITERAL-VALUE\n",
			[]string{"semp.adminPassEnv", "not a valid environment variable name"},
		},
		{
			"per-user reference",
			"semp:\n  adminPass: p\n  additionalUsers:\n    - username: appuser\n      accessLevel: none\n      passwordEnv: SOLACE_TEST_MISSING\n",
			[]string{"semp.additionalUsers[0].passwordEnv", "SOLACE_TEST_MISSING"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Load(writeTempYAML(t, minimalK8s(tc.body)), K8s)
			if err == nil {
				t.Fatal("Load should fail rather than deploy a broker with the wrong secret")
			}
			for _, want := range tc.want {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("error %q does not mention %q", err, want)
				}
			}
			// However it fails, the message names keys and variables -- never a value.
			for _, leak := range []string{"UNIQUE-LITERAL-VALUE", "UNIQUE-ENV-VALUE"} {
				if strings.Contains(err.Error(), leak) {
					t.Errorf("error echoed a secret value: %v", err)
				}
			}
		})
	}
}

// TestSecretRefsLeaveLiteralsAlone guards the other direction: a literal password
// that happens to look like a reference is still just a password, since only the
// dedicated *Env key resolves anything.
func TestSecretRefsLeaveLiteralsAlone(t *testing.T) {
	t.Setenv("SOLACE_TEST_ADMIN", "from-env")
	path := writeTempYAML(t, minimalK8s("semp:\n  adminPass: ${SOLACE_TEST_ADMIN}\n"))
	c, err := Load(path, K8s)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if c.SEMP.AdminPass != "${SOLACE_TEST_ADMIN}" {
		t.Errorf("semp.adminPass = %q; a literal must never be expanded", c.SEMP.AdminPass)
	}
}

// --- additional users --------------------------------------------------------

// TestAdditionalUserNameFollowsTheBrokerRule covers the broker's OWN grammar as this tool
// holds it, which applies wherever the user is created and so is checked on every platform:
// start with a lower-case letter, then lower-case letters, digits, '-' or '.', 1-32
// characters. An underscore is refused because the broker splits its username_<name>_*
// settings on '_', and an upper-case letter is refused rather than lower-cased. Checked at
// load because the broker would otherwise reject it at CREATE time -- on a running
// deployment, after everything else has been applied.
func TestAdditionalUserNameFollowsTheBrokerRule(t *testing.T) {
	bad := []struct{ name, why string }{
		{"1user", "starts with a digit"},
		{"-user", "starts with a hyphen"},
		{".user", "starts with a dot"},
		{"_user", "starts with an underscore"},
		{"app_user", "carries an underscore"},
		{"User", "carries an upper-case letter"},
		{strings.Repeat("u", 33), "33 characters, one over the limit"},
		{"", "empty"},
	}
	for _, tc := range bad {
		c := validContainerConfig(Docker, "false")
		c.SEMP.AdditionalUsers = []AdditionalUser{{Username: tc.name, AccessLevel: "read-only", Password: "p"}}
		err := c.Validate(Docker)
		if err == nil {
			t.Errorf("username %q (%s) must be refused", tc.name, tc.why)
			continue
		}
		if !strings.Contains(err.Error(), "semp.additionalUsers[0].username") {
			t.Errorf("username %q: error %q should name the key", tc.name, err)
		}
		if tc.name != "" && strings.Contains(err.Error(), strconv.Quote(tc.name)) {
			t.Errorf("username %q: the refusal must not show the value: %v", tc.name, err)
		}
	}
	// The boundaries themselves are legal: one letter, and exactly 32 characters.
	for _, ok := range []string{"a", strings.Repeat("u", 32)} {
		c := validContainerConfig(Docker, "false")
		c.SEMP.AdditionalUsers = []AdditionalUser{{Username: ok, AccessLevel: "read-only", Password: "p"}}
		if err := c.Validate(Docker); err != nil {
			t.Errorf("username %q is within the broker's rule: %v", ok, err)
		}
	}
}

// TestAdditionalUserNameIsStricterOnKubernetes covers the one rule that differs by
// platform. The users reach a Kubernetes broker through spec.extraEnvVarsSecret, which is
// projected with envFrom -- and the kubelet SILENTLY DROPS keys that are not valid
// environment variable names. A username carrying '.' or '-' would produce a user with no
// password, or no user at all, with nothing in the deploy to say so. Containers mount the
// password as a FILE, so the wider rule still holds there.
func TestAdditionalUserNameIsStricterOnKubernetes(t *testing.T) {
	for _, name := range []string{"app.user", "app-user"} {
		k := validK8sConfig()
		k.SEMP.AdditionalUsers = []AdditionalUser{{Username: name, AccessLevel: "read-only", Password: "p"}}
		err := k.Validate(K8s)
		if err == nil {
			t.Fatalf("username %q must be refused on Kubernetes: envFrom would drop it", name)
		}
		if !strings.Contains(err.Error(), "DROPS") {
			t.Errorf("error %q should say the variable is dropped, which is why it fails silently", err)
		}

		// The same name is fine on a container platform.
		c := validContainerConfig(Docker, "false")
		c.SEMP.AdditionalUsers = []AdditionalUser{{Username: name, AccessLevel: "read-only", Password: "p"}}
		if err := c.Validate(Docker); err != nil {
			t.Errorf("username %q mounts as a file on docker and must stay legal: %v", name, err)
		}
	}
}

// TestAdditionalUserPasswordCharsAreFreeOnKubernetes pins a restriction this change
// LIFTED. Kubernetes used to create these users over the broker CLI, so their passwords
// could not contain the characters the CLI rejects in a quoted value. They go into a Secret
// now, base64-encoded, and are never interpolated into a CLI line -- so the restriction is
// gone, and a password that was refused before must load.
func TestAdditionalUserPasswordCharsAreFreeOnKubernetes(t *testing.T) {
	c := validK8sConfig()
	c.SEMP.AdditionalUsers = []AdditionalUser{
		{Username: "appuser", AccessLevel: "read-only", Password: `a:b(c)"d;e'f<g>h,i*j&k|l`},
	}
	if err := c.Validate(K8s); err != nil {
		t.Errorf("the CLI's quoting rules no longer apply to these passwords: %v", err)
	}
}

func TestValidateAdditionalUsers(t *testing.T) {
	valid := AdditionalUser{Username: "appuser", AccessLevel: "read-write", Password: "pw"}
	cases := []struct {
		name  string
		users []AdditionalUser
		want  string
	}{
		{"ok", []AdditionalUser{valid}, ""},
		{"no username", []AdditionalUser{{AccessLevel: "none", Password: "pw"}}, "username must be set"},
		{"bad username", []AdditionalUser{{Username: "app user", AccessLevel: "none", Password: "pw"}}, "is invalid"},
		{"builtin admin", []AdditionalUser{{Username: "admin", AccessLevel: "none", Password: "pw"}}, "built-in user"},
		{"builtin monitor", []AdditionalUser{{Username: "monitor", AccessLevel: "none", Password: "pw"}}, "built-in user"},
		{"duplicate", []AdditionalUser{valid, valid}, "listed twice"},
		{"bad access level", []AdditionalUser{{Username: "appuser", AccessLevel: "root", Password: "pw"}}, "accessLevel must be"},
		{"no access level", []AdditionalUser{{Username: "appuser", Password: "pw"}}, "accessLevel must be"},
		{"mesh-manager is a level", []AdditionalUser{{Username: "appuser", AccessLevel: "mesh-manager", Password: "pw"}}, ""},
		{"empty password", []AdditionalUser{{Username: "appuser", AccessLevel: "none"}}, "password must not be empty"},
	}
	// Both platforms validate the same list: the extra users reach the broker on
	// every one of them now.
	for _, p := range []Platform{K8s, Docker} {
		for _, tc := range cases {
			t.Run(string(p)+"/"+tc.name, func(t *testing.T) {
				var c *Config
				if p == K8s {
					c = validK8sConfig()
				} else {
					c = validContainerConfig(p, "false")
				}
				c.SEMP.AdditionalUsers = tc.users
				err := c.Validate(p)
				if tc.want == "" {
					if err != nil {
						t.Fatalf("valid users rejected: %v", err)
					}
					return
				}
				if err == nil || !strings.Contains(err.Error(), tc.want) {
					t.Errorf("error = %v, want it to mention %q", err, tc.want)
				}
			})
		}
	}
}

// TestAdditionalUserNamesCollideOnDocker pins the fold-collision rule where it applies.
//
// Two usernames differing only in '.' or '-' are distinct to the broker but fold to
// ONE docker host variable name (render's ContainerSecret.EnvVar maps every non-alphanumeric
// to '_'), which would feed one user's password to both. It is checked here rather than at
// deploy time so both offending fields can be named.
//
// It is docker-specific for a reason worth stating: on Kubernetes the stricter username
// rule rejects a '-' or '.' outright, so the pair can never be formed there in the first
// place. TestAdditionalUserNamesDoNotCollideOnKubernetes is the other half of that.
func TestAdditionalUserNamesCollideOnDocker(t *testing.T) {
	c := validContainerConfig(Docker, "false")
	c.SEMP.AdditionalUsers = []AdditionalUser{
		{Username: "svc-a", AccessLevel: "none", Password: "pw"},
		{Username: "svc.a", AccessLevel: "none", Password: "pw"},
	}
	err := c.Validate(Docker)
	if err == nil {
		t.Fatal("two usernames folding to one host variable must be refused")
	}
	for _, want := range []string{"semp.additionalUsers[1].username", "collides with", `"svc-a"`, "SVC_A"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q should name the collision and both usernames (%s)", err, want)
		}
	}
}

// TestAdditionalUserNamesDoNotCollideOnKubernetes: the fold is a docker concern. On
// Kubernetes the pair that folds together can no longer be formed: the broker rule
// leaves only '.' and '-' to differ in, and the Kubernetes rule refuses either outright,
// so the pair is refused for the variable Kubernetes would drop and never as a collision.
func TestAdditionalUserNamesDoNotCollideOnKubernetes(t *testing.T) {
	c := validK8sConfig()
	c.SEMP.AdditionalUsers = []AdditionalUser{
		{Username: "svc-a", AccessLevel: "none", Password: "pw"},
		{Username: "svc.a", AccessLevel: "none", Password: "pw"},
	}
	err := c.Validate(K8s)
	if err == nil || !strings.Contains(err.Error(), "DROPS") || strings.Contains(err.Error(), "collides with") {
		t.Errorf("err = %v, want the first name refused for the dropped variable, not as a collision", err)
	}
	c.SEMP.AdditionalUsers = []AdditionalUser{
		{Username: "svca", AccessLevel: "none", Password: "pw"},
		{Username: "svcb", AccessLevel: "none", Password: "pw"},
	}
	if err := c.Validate(K8s); err != nil {
		t.Errorf("two distinct plain usernames must load on Kubernetes: %v", err)
	}
}

// An additional user's password is NOT charset-restricted on Kubernetes, and that is
// deliberate rather than an omission (TestAdditionalUserPasswordCharsAreFreeOnKubernetes
// above pins it). The password goes into a Secret, base64-encoded, and is never
// interpolated into a broker CLI line, so the CLI's quoting rules do not reach it.

// TestValidateAdditionalUserClashesWithABuiltIn: `admin` and `monitor` are the broker's
// own accounts, with their own keys (semp.adminPass, semp.monitorPass), so listing one
// under additionalUsers would produce two secrets feeding a single broker setting. The
// clash is against that fixed pair and nothing else: the admin user is `admin` on every
// platform, so there is no configured name for a username to collide with.
func TestValidateAdditionalUserClashesWithABuiltIn(t *testing.T) {
	for _, name := range []string{AdminUser, MonitorUser} {
		c := validContainerConfig(Docker, "false")
		c.SEMP.AdditionalUsers = []AdditionalUser{{Username: name, AccessLevel: "none", Password: "pw"}}
		err := c.Validate(Docker)
		if err == nil || !strings.Contains(err.Error(), "built-in user") {
			t.Errorf("%q is built in and must be refused, got: %v", name, err)
		}
	}
	// A name that only collided because admin.user could be set to it is now fine.
	c := validContainerConfig(Docker, "false")
	c.SEMP.AdditionalUsers = []AdditionalUser{{Username: "operator", AccessLevel: "none", Password: "pw"}}
	if err := c.Validate(Docker); err != nil {
		t.Errorf("`operator` is an ordinary username now that admin.user is gone: %v", err)
	}
}

// controlCharCases are the control characters M12 rejects: a newline and a tab
// (both plausible mistakes -- a value pasted with trailing whitespace, or a
// multi-line paste) plus a NUL (the character isCtrl/IsControl exists to catch
// at all). curlConfigLine (broker/semp.go) escapes a quote and a backslash but
// not these, so any of them breaks a credential out of its curl-config line.
var controlCharCases = []struct{ name, value string }{
	{"newline", "sec\nret"},
	{"tab", "sec\tret"},
	{"nul", "sec\x00ret"},
}

// TestValidateCredentialControlChars covers M12: semp.adminPass, semp.monitorPass,
// redundancy.psk (the redundancy PSK) and tls.certPassphrase are rejected outright
// on a control character rather than escaped harder, and the error must never
// echo the secret value.
func TestValidateCredentialControlChars(t *testing.T) {
	fields := []struct {
		field string
		set   func(*Config, string)
	}{
		{"semp.adminPass", func(c *Config, v string) { c.SEMP.AdminPass = v }},
		{"semp.monitorPass", func(c *Config, v string) { c.SEMP.MonitorPass = v }},
		{"redundancy.psk", func(c *Config, v string) { c.Redundancy.PSK = v }},
		{"tls.certPassphrase", func(c *Config, v string) { c.TLS.CertPassphrase = v }},
		{"image.pass", func(c *Config, v string) { c.Image.Pass = v }},
	}
	for _, f := range fields {
		for _, bc := range controlCharCases {
			t.Run(f.field+"/"+bc.name, func(t *testing.T) {
				c := validK8sConfig()
				f.set(c, bc.value)
				err := c.Validate(K8s)
				if err == nil || !strings.Contains(err.Error(), f.field) {
					t.Errorf("expected a %s control-character error, got: %v", f.field, err)
				}
				if err != nil && strings.Contains(err.Error(), bc.value) {
					t.Errorf("the error must not echo the secret value: %v", err)
				}
			})
		}
	}
}

// TestValidateAdditionalUserControlChars covers the same M12 rule for
// semp.additionalUsers[].password, which reaches a mounted file on containers and a
// CLI line (broker/scripts.go's `create username ... password ...`).
func TestValidateAdditionalUserControlChars(t *testing.T) {
	for _, bc := range controlCharCases {
		t.Run(bc.name, func(t *testing.T) {
			c := validK8sConfig()
			c.SEMP.AdditionalUsers = []AdditionalUser{{Username: "appuser", AccessLevel: "read-only", Password: bc.value}}
			err := c.Validate(K8s)
			if err == nil || !strings.Contains(err.Error(), "semp.additionalUsers[0].password") {
				t.Errorf("expected an additionalUsers[0].password control-character error, got: %v", err)
			}
			if err != nil && strings.Contains(err.Error(), bc.value) {
				t.Errorf("the error must not echo the secret value: %v", err)
			}
		})
	}
}

// --- shared keys: security ids, defaults, the light check, the strict decode --------

// TestStatedID: a security id is stated when it is set and is not the module's word
// default, which asks for the operator's own id. The word is matched exactly: Default is
// an id the module refuses, and 0 is one this tool refuses (validateK8sIDs).
func TestStatedID(t *testing.T) {
	for _, tc := range []struct {
		id   string
		want bool
	}{
		{"", false},
		{"default", false},
		{"1000001", true},
		{"0", true},
		{"Default", true},
	} {
		if got := StatedID(tc.id); got != tc.want {
			t.Errorf("StatedID(%q) = %v, want %v", tc.id, got, tc.want)
		}
	}
}

// TestSecurityConfiguredWithTheWordDefault: a securityContext or containerSecurity block
// is configured when any id in it is stated. The word default on every id states none, so
// the CR carries no block and the operator applies its own ids; one stated id beside it
// configures the block.
func TestSecurityConfiguredWithTheWordDefault(t *testing.T) {
	var pod PodSecurity
	var ctr ContainerSecurity
	if pod.Configured() || ctr.Configured() {
		t.Error("an empty block must not count as configured")
	}
	pod.RunAsUser, pod.FSGroup = "default", "default"
	ctr.RunAsUser, ctr.RunAsGroup = "default", "default"
	if pod.Configured() || ctr.Configured() {
		t.Errorf("the word default on every id states none: pod %+v, container %+v", pod, ctr)
	}
	for _, tc := range []struct {
		name string
		set  func(*PodSecurity, *ContainerSecurity)
		pod  bool
		ctr  bool
	}{
		{"securityContext.runAsUser", func(p *PodSecurity, _ *ContainerSecurity) { p.RunAsUser = "1000" }, true, false},
		{"securityContext.fsGroup", func(p *PodSecurity, _ *ContainerSecurity) { p.FSGroup = "1000" }, true, false},
		{"containerSecurity.runAsUser", func(_ *PodSecurity, c *ContainerSecurity) { c.RunAsUser = "1000" }, false,
			true},
		{"containerSecurity.runAsGroup", func(_ *PodSecurity, c *ContainerSecurity) { c.RunAsGroup = "1000" }, false,
			true},
	} {
		p, c := pod, ctr
		tc.set(&p, &c)
		if p.Configured() != tc.pod || c.Configured() != tc.ctr {
			t.Errorf("%s stated beside default: pod configured %v, container configured %v; want %v, %v",
				tc.name, p.Configured(), c.Configured(), tc.pod, tc.ctr)
		}
	}
}

// loadTestBool writes a *bool key's value as the env file would: true, false, or nil when
// the key is not stated.
func loadTestBool(b *bool) string {
	if b == nil {
		return "nil"
	}
	return strconv.FormatBool(*b)
}

// TestApplyDefaultsFillsTheSharedKeys: the module fills no default of its own, so each
// shared key this tool has a default for is filled by ApplyDefaults, one row per default,
// and a stated value is kept. The rows that want "" are the keys left unfilled on purpose:
// network.mode, whose empty value is the engine's own network (host is an opt-in
// widening); the client keys, whose empty values are docker and kubectl; and the security
// ids, which the operator fills. The operator's image and resources are this tool's own
// keys, filled in the same pass.
func TestApplyDefaultsFillsTheSharedKeys(t *testing.T) {
	for _, tc := range []struct {
		p      Platform
		key    string
		stated string
		want   string
		field  func(*Config) *string
	}{
		{K8s, "kubernetes.imagePullPolicy", "", "IfNotPresent",
			func(c *Config) *string { return &c.K8s.ImagePullPolicy }},
		{K8s, "kubernetes.imagePullPolicy", "Always", "Always",
			func(c *Config) *string { return &c.K8s.ImagePullPolicy }},
		{K8s, "kubernetes.service.type", "", "LoadBalancer",
			func(c *Config) *string { return &c.K8s.Service.Type }},
		{K8s, "kubernetes.service.type", "ClusterIP", "ClusterIP",
			func(c *Config) *string { return &c.K8s.Service.Type }},
		{K8s, "kubernetes.placement.spread", "", "preferred",
			func(c *Config) *string { return &c.K8s.Placement.Spread }},
		{K8s, "kubernetes.resources.memory", "", "3410Mi",
			func(c *Config) *string { return &c.K8s.Resources.Memory }},
		{K8s, "kubernetes.resources.memory", "8Gi", "8Gi",
			func(c *Config) *string { return &c.K8s.Resources.Memory }},
		{K8s, "kubernetes.operator.image.name", "", DefaultOperatorImageName,
			func(c *Config) *string { return &c.K8s.Operator.Image.Name }},
		{K8s, "kubernetes.operator.image.tag", "", DefaultOperatorImageTag,
			func(c *Config) *string { return &c.K8s.Operator.Image.Tag }},
		{K8s, "kubernetes.operator.resources.cpu", "", "500m",
			func(c *Config) *string { return &c.K8s.Operator.Resources.CPU }},
		{K8s, "kubernetes.operator.resources.memory", "", "512Mi",
			func(c *Config) *string { return &c.K8s.Operator.Resources.Memory }},
		{K8s, "kubernetes.cli", "", "",
			func(c *Config) *string { return &c.K8s.CLI }},
		{K8s, "kubernetes.securityContext.runAsUser", "", "",
			func(c *Config) *string { return &c.K8s.SecurityContext.RunAsUser }},
		{K8s, "kubernetes.containerSecurity.runAsGroup", "", "",
			func(c *Config) *string { return &c.K8s.ContainerSecurity.RunAsGroup }},

		{Docker, "docker.name", "", "solace",
			func(c *Config) *string { return &c.Docker.Name }},
		{Docker, "docker.runAs", "", ImageRunUser,
			func(c *Config) *string { return &c.Docker.RunAs }},
		{Docker, "docker.runAs", "default", ImageRunUser,
			func(c *Config) *string { return &c.Docker.RunAs }},
		{Docker, "docker.runAs", "0:0", "0:0",
			func(c *Config) *string { return &c.Docker.RunAs }},
		{Docker, "docker.restart", "", "always",
			func(c *Config) *string { return &c.Docker.Restart }},
		{Docker, "docker.restart", "no", "no",
			func(c *Config) *string { return &c.Docker.Restart }},
		{Docker, "docker.imagePullPolicy", "", "missing",
			func(c *Config) *string { return &c.Docker.ImagePullPolicy }},
		{Docker, "docker.projectName", "", DefaultProjectName,
			func(c *Config) *string { return &c.Docker.ProjectName }},
		{Docker, "docker.resources.memory", "", "6898m",
			func(c *Config) *string { return &c.Docker.Resources.Memory }},
		{Docker, "docker.resources.cpuset", "", "0-1",
			func(c *Config) *string { return &c.Docker.Resources.CPUSet }},
		{Docker, "docker.healthCheck.interval", "", "5s",
			func(c *Config) *string { return &c.Docker.HealthCheck.Interval }},
		{Docker, "docker.healthCheck.timeout", "", "5s",
			func(c *Config) *string { return &c.Docker.HealthCheck.Timeout }},
		{Docker, "docker.healthCheck.startPeriod", "", "60s",
			func(c *Config) *string { return &c.Docker.HealthCheck.StartPeriod }},
		{Docker, "docker.network.mode", "", "",
			func(c *Config) *string { return &c.Docker.Network.Mode }},
		{Docker, "docker.cli", "", "",
			func(c *Config) *string { return &c.Docker.CLI }},
		{Docker, "docker.compose", "", "",
			func(c *Config) *string { return &c.Docker.Compose }},
		{Docker, "docker.context", "", "",
			func(c *Config) *string { return &c.Docker.Context }},

		{Podman, "podman.name", "", "solace",
			func(c *Config) *string { return &c.Podman.Name }},
		{Podman, "podman.runAs", "", RootlessRunUser,
			func(c *Config) *string { return &c.Podman.RunAs }},
		{Podman, "podman.runAs", "default", RootlessRunUser,
			func(c *Config) *string { return &c.Podman.RunAs }},
		{Podman, "podman.restart", "", "always",
			func(c *Config) *string { return &c.Podman.Restart }},
		{Podman, "podman.imagePullPolicy", "", "missing",
			func(c *Config) *string { return &c.Podman.ImagePullPolicy }},
		{Podman, "podman.resources.memory", "", "6898m",
			func(c *Config) *string { return &c.Podman.Resources.Memory }},
		{Podman, "podman.resources.cpuset", "", "0-1",
			func(c *Config) *string { return &c.Podman.Resources.CPUSet }},
		{Podman, "podman.healthCheck.interval", "", "5s",
			func(c *Config) *string { return &c.Podman.HealthCheck.Interval }},
		{Podman, "podman.healthCheck.timeout", "", "5s",
			func(c *Config) *string { return &c.Podman.HealthCheck.Timeout }},
		{Podman, "podman.healthCheck.startPeriod", "", "60s",
			func(c *Config) *string { return &c.Podman.HealthCheck.StartPeriod }},
		{Podman, "podman.network.mode", "", "",
			func(c *Config) *string { return &c.Podman.Network.Mode }},
	} {
		c := &Config{}
		*tc.field(c) = tc.stated
		c.ApplyDefaults(tc.p)
		if got := *tc.field(c); got != tc.want {
			t.Errorf("%s %s stated as %q: after ApplyDefaults %q, want %q", tc.p, tc.key, tc.stated, got, tc.want)
		}
	}

	// The keys that are not text: readOnlyRoot is a stated false unless written, and the
	// retries a stated count.
	for _, p := range []Platform{Docker, Podman} {
		c := &Config{}
		c.ApplyDefaults(p)
		b := c.ContainerBlock(p)
		ro := c.Docker.ReadOnlyRoot
		if p == Podman {
			ro = c.Podman.ReadOnlyRoot
		}
		if got := loadTestBool(ro); got != "false" {
			t.Errorf("%s.readOnlyRoot after ApplyDefaults = %s, want false", p, got)
		}
		if b.HealthCheck.Retries != 3 {
			t.Errorf("%s.healthCheck.retries after ApplyDefaults = %d, want 3", p, b.HealthCheck.Retries)
		}
		on := true
		c = &Config{}
		c.Docker.ReadOnlyRoot, c.Podman.ReadOnlyRoot = &on, &on
		c.Docker.HealthCheck.Retries, c.Podman.HealthCheck.Retries = 5, 5
		c.ApplyDefaults(p)
		if got := loadTestBool(c.Docker.ReadOnlyRoot) + "/" + loadTestBool(c.Podman.ReadOnlyRoot); got != "true/true" {
			t.Errorf("%s: a stated readOnlyRoot must be kept, got %s", p, got)
		}
		if got := c.ContainerBlock(p).HealthCheck.Retries; got != 5 {
			t.Errorf("%s: stated retries must be kept, got %d", p, got)
		}
	}
	// Rootful podman is a privileged engine, so it takes the image's own user.
	c := &Config{}
	c.Podman.Rootful = true
	c.ApplyDefaults(Podman)
	if c.Podman.RunAs != ImageRunUser {
		t.Errorf("rootful podman.runAs after ApplyDefaults = %q, want %q", c.Podman.RunAs, ImageRunUser)
	}
}

// TestDefaultsLandBeforeTheSharedCheck: the module requires docker.projectName, the
// container name and readOnlyRoot stated, yet the docker and podman starters leave all
// three out. They load because ApplyDefaults runs before the module's check: the same
// decoded starter is refused with those keys named when the defaults are skipped, and the
// file loads when they are not.
func TestDefaultsLandBeforeTheSharedCheck(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	for _, tc := range []struct {
		p        Platform
		unstated []string
	}{
		{Docker, []string{"docker.projectName", "docker.name", "docker.readOnlyRoot"}},
		{Podman, []string{"podman.name", "podman.readOnlyRoot"}},
	} {
		ex, err := examples.Get(string(tc.p))
		if err != nil {
			t.Fatal(err)
		}
		c, err := DecodeStrict(ex.Body)
		if err != nil {
			t.Fatalf("%s starter: %v", tc.p, err)
		}
		err = c.Validate(tc.p)
		if err == nil {
			t.Fatalf("%s starter without its defaults must be refused by the module", tc.p)
		}
		for _, key := range tc.unstated {
			if !strings.Contains(err.Error(), "\n  "+key+": ") {
				t.Errorf("%s: err = %v, want %s refused as unstated", tc.p, err, key)
			}
		}
		if _, err := Load(writeTempYAML(t, string(ex.Body)), tc.p); err != nil {
			t.Errorf("%s starter must load once the defaults land before the check: %v", tc.p, err)
		}
	}
}

// TestLoadIgnoresTheOldSecretNameKeys: kubernetes.adminSecret, tlsServerSecret and
// imagePullSecret are read and ignored in this release (docs/migration.md), so a file still
// carrying them loads under both checks, with no rule held to their values. The Secret
// names come from kubernetes.secrets and the material alone: derived when the file gives
// the material, the existing name when it names one, none otherwise -- never an old value.
func TestLoadIgnoresTheOldSecretNameKeys(t *testing.T) {
	const image = "image:\n  name: solace/broker\n  tag: \"10.26.0\"\n"
	const kube = "kubernetes:\n  name: b\n  namespace: ns\n  storage:\n    msgNodeSize: 10Gi\n" +
		"  adminSecret: Old_Admin_Secret\n  tlsServerSecret: Old_Tls_Secret\n  imagePullSecret: Old_Pull_Secret\n"
	for _, tc := range []struct {
		name string
		doc  string
		want [3]string
	}{
		{"no material", image + kube, [3]string{"", "", ""}},
		{"material", image + "  user: reg-user\n  pass: reg-pass\nsemp:\n  adminPass: s3cret\n" + kube,
			[3]string{"b-admin", "", "b-image-pull"}},
		{"existing", image + kube + "  secrets:\n    credentials:\n      existing: new-admin\n" +
			"    tls:\n      existing: new-tls\n    imagePull:\n      existing: new-pull\n",
			[3]string{"new-admin", "new-tls", "new-pull"}},
	} {
		path := writeTempYAML(t, tc.doc)
		for _, loader := range []struct {
			name string
			fn   func(string, Platform) (*Config, error)
		}{{"Load", Load}, {"LoadLight", LoadLight}} {
			c, err := loader.fn(path, K8s)
			if err != nil {
				t.Errorf("%s/%s: the old keys must be ignored, got: %v", tc.name, loader.name, err)
				continue
			}
			got := [3]string{c.AdminSecretName(), c.TLSServerSecretName(), c.ImagePullSecretName()}
			if got != tc.want {
				t.Errorf("%s/%s: Secret names (credentials, tls, imagePull) = %q, want %q", tc.name, loader.name, got,
					tc.want)
			}
		}
	}
}

// TestLoadResolvesTheImageAccountFromTheEnvironment: image.userEnv is new beside
// image.passEnv, and both are read at load like every other ...Env key. The module refuses
// a literal beside its variable, and the resolved account is such a pair by then, so the
// load passing shows the module is handed the keys as written (sharedImage). An unset
// variable is refused naming the key and the variable, never a value.
func TestLoadResolvesTheImageAccountFromTheEnvironment(t *testing.T) {
	t.Setenv("SOLACE_TEST_REG_USER", "reg-user-from-env")
	t.Setenv("SOLACE_TEST_REG_PASS", "reg-pass-from-env")
	doc := func(userEnv string) string {
		return "image:\n  name: solace/broker\n  tag: \"10.26.0\"\n  userEnv: " + userEnv + "\n" +
			"  passEnv: SOLACE_TEST_REG_PASS\n" +
			"kubernetes:\n  name: b\n  namespace: ns\n  storage:\n    msgNodeSize: 10Gi\n"
	}
	c, err := Load(writeTempYAML(t, doc("SOLACE_TEST_REG_USER")), K8s)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if c.Image.User != "reg-user-from-env" || c.Image.Pass != "reg-pass-from-env" {
		t.Errorf("image account = %q/%q, want both read from the environment", c.Image.User, c.Image.Pass)
	}
	if got := c.ImagePullSecretName(); got != "b-image-pull" {
		t.Errorf("ImagePullSecretName = %q, want the Secret built from the account", got)
	}
	_, err = Load(writeTempYAML(t, doc("SOLACE_TEST_REG_MISSING")), K8s)
	if err == nil {
		t.Fatal("an unset image.userEnv variable must fail the load")
	}
	for _, want := range []string{"image.userEnv", "SOLACE_TEST_REG_MISSING", "not set"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not mention %q", err, want)
		}
	}
	if strings.Contains(err.Error(), "-from-env") {
		t.Errorf("the error echoed a secret value: %v", err)
	}
}

// TestLoadLightTakesAFileWithOnlyTheKeysItUses: a command other than validate, deploy and
// generate reads only the keys it uses, so a file holding just those loads with the
// defaults filled: a Kubernetes file naming only the broker, or not even that (the
// operator commands need neither), and docker and podman files with no image and no
// password. The full check still refuses each of them.
func TestLoadLightTakesAFileWithOnlyTheKeysItUses(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	for _, tc := range []struct {
		p    Platform
		body string
	}{
		{K8s, "kubernetes:\n  name: b\n  namespace: ns\n"},
		{K8s, "kubernetes:\n  cli: oc\n"},
		{Docker, "docker:\n  context: remote\n"},
		{Podman, "podman:\n  name: broker\n"},
	} {
		path := writeTempYAML(t, tc.body)
		c, err := LoadLight(path, tc.p)
		if err != nil {
			t.Errorf("%s %q: LoadLight: %v", tc.p, tc.body, err)
			continue
		}
		if c.Redundancy.Enabled != "false" {
			t.Errorf("%s %q: the defaults were not filled (redundancy.enabled %q)", tc.p, tc.body, c.Redundancy.Enabled)
		}
		if _, err := Load(path, tc.p); err == nil {
			t.Errorf("%s %q: the full check must still refuse a file with no image", tc.p, tc.body)
		}
	}
}

// TestLoadLightHoldsTheClientKeysAndNames: the light check holds the client keys, the
// names that reach a command line, and every other shared value the file holds to the
// module's rules, per platform, in the module's counted list. An empty Kubernetes name or
// namespace is not a problem here: a value left out is asked only by the full check.
func TestLoadLightHoldsTheClientKeysAndNames(t *testing.T) {
	for _, tc := range []struct {
		p    Platform
		body string
		key  string
	}{
		{K8s, "kubernetes:\n  cli: sudo\n", "kubernetes.cli"},
		{K8s, "kubernetes:\n  contextFile: -kubeconfig\n", "kubernetes.contextFile"},
		{K8s, "kubernetes:\n  context: two words\n", "kubernetes.context"},
		{K8s, "kubernetes:\n  name: Bad_Name\n", "kubernetes.name"},
		{K8s, "kubernetes:\n  namespace: Bad_NS\n", "kubernetes.namespace"},
		{K8s, "kubernetes:\n  name: \"\"\n  namespace: \"\"\n", ""},
		{K8s, "kubernetes:\n  imagePullPolicy: always\n", "kubernetes.imagePullPolicy"},
		{K8s, "image:\n  name: Solace/Broker\n", "image.name"},
		{Docker, "docker:\n  cli: two words\n", "docker.cli"},
		{Docker, "docker:\n  compose: v2\n", "docker.compose"},
		{Docker, "docker:\n  context: -ctx\n", "docker.context"},
		{Docker, "docker:\n  name: Bad_Name\n", "docker.name"},
		{Docker, "docker:\n  restart: sometimes\n", "docker.restart"},
		{Podman, "podman:\n  rootful: true\n  name: Bad_Name\n", "podman.name"},
		{Podman, "podman:\n  rootful: true\n  restart: unless-stopped\n", "podman.restart"},
	} {
		_, err := LoadLight(writeTempYAML(t, tc.body), tc.p)
		if tc.key == "" {
			if err != nil {
				t.Errorf("%s %q: the light check must not hold this file: %v", tc.p, tc.body, err)
			}
			continue
		}
		if err == nil || !strings.HasPrefix(err.Error(), "the env file has ") ||
			!strings.Contains(err.Error(), "\n  "+tc.key+": ") {
			t.Errorf("%s %q: err = %v, want the module's one problem on %s", tc.p, tc.body, err, tc.key)
		}
	}
}

// TestLoadLightHoldsTheClientKeys: the light check holds every client key to the module's
// client rules, the kubernetes one included on docker, since a replication passSecret is read
// with it. A program is one
// token: two words are refused on every platform, and any one token is accepted.
func TestLoadLightHoldsTheClientKeys(t *testing.T) {
	_, err := LoadLight(writeTempYAML(t, "kubernetes:\n  cli: two words\n"), Docker)
	if err == nil || !strings.Contains(err.Error(), "kubernetes.cli") {
		t.Fatalf("a kubernetes.cli of two words must fail the light load on docker too: %v", err)
	}
	if strings.Contains(err.Error(), "two words") {
		t.Errorf("error %q must not show the value", err)
	}
	_, err = LoadLight(writeTempYAML(t, "podman:\n  rootful: true\n  cli: two words\n"), Podman)
	if err == nil || !strings.Contains(err.Error(), "podman.cli") {
		t.Fatalf("a podman.cli of two words must fail the light load: %v", err)
	}
	if !strings.Contains(err.Error(), "the env file has") {
		t.Errorf("podman.cli is a common key, so the module's list names it: %v", err)
	}
	if _, err = LoadLight(writeTempYAML(t, "podman:\n  rootful: true\n  cli: /opt/bin/podman\n"), Podman); err != nil {
		t.Errorf("an absolute program must load: %v", err)
	}
}

// TestRequireBrokerTarget: a broker command other than validate, deploy and generate
// needs kubernetes.name and kubernetes.namespace, which the light check lets a file leave
// out; each missing one is named, a blank value counts as missing, and docker and podman
// need nothing here (the container name is defaulted).
func TestRequireBrokerTarget(t *testing.T) {
	c := &Config{}
	if err := c.RequireBrokerTarget(K8s); err == nil ||
		err.Error() != "these fields must not be empty: kubernetes.name, kubernetes.namespace" {
		t.Errorf("both missing: err = %v", err)
	}
	c.K8s.Name, c.K8s.Namespace = "  ", "ns"
	if err := c.RequireBrokerTarget(K8s); err == nil ||
		err.Error() != "these fields must not be empty: kubernetes.name" {
		t.Errorf("blank name: err = %v", err)
	}
	c.K8s.Name = "b"
	if err := c.RequireBrokerTarget(K8s); err != nil {
		t.Errorf("both named: %v", err)
	}
	for _, p := range []Platform{Docker, Podman} {
		if err := (&Config{}).RequireBrokerTarget(p); err != nil {
			t.Errorf("%s needs no broker target: %v", p, err)
		}
	}
}

// TestValidateLightKeepsTheSecretAndReplicationRules: the light check still holds the
// secrets that reach a curl config to their characters and a replication block to its
// shape, on a file that needs nothing else, each refused as the full check refuses it and
// with no secret shown.
func TestValidateLightKeepsTheSecretAndReplicationRules(t *testing.T) {
	c := &Config{}
	c.ApplyDefaults(K8s)
	c.SEMP.AdminPass = "sec\nret-UNIQUE"
	err := c.ValidateLight(K8s)
	if err == nil || !strings.Contains(err.Error(), "semp.adminPass") || strings.Contains(err.Error(), "UNIQUE") {
		t.Errorf("control character: err = %v, want semp.adminPass refused without its value", err)
	}
	c = &Config{}
	c.ApplyDefaults(K8s)
	c.Replication.Sites = []ReplSite{{VirtualRouterName: "site-a"}}
	err = c.ValidateLight(K8s)
	if err == nil || !strings.Contains(err.Error(), "replication.sites must hold exactly 2 entries") {
		t.Errorf("one site: err = %v, want the pair rule", err)
	}
}

// loadTestUnknownDoc writes a document that sets key to 1 under node, a dotted path of
// blocks in which a segment ending in [] is a list whose first entry holds the rest. It
// returns the document, the line of key and the full path a message writes for key.
func loadTestUnknownDoc(node, key string) (doc string, line int, path string) {
	var b strings.Builder
	col, dash := 0, false
	write := func(text string) {
		line++
		pad := strings.Repeat(" ", col)
		if dash {
			pad = strings.Repeat(" ", col-2) + "- "
		}
		b.WriteString(pad + text + "\n")
	}
	if node != "" {
		for _, seg := range strings.Split(node, ".") {
			name, entry := strings.CutSuffix(seg, "[]")
			write(name + ":")
			path += name
			if entry {
				path += "[0]"
			}
			path += "."
			col, dash = col+2, entry
		}
	}
	write(key + ": 1")
	return b.String(), line, path + key
}

// loadTestUnknownKeyRefused asserts the strict decode's refusal of the key at path on line:
// the full path and the line, the two pages that list the keys, and no Go type.
func loadTestUnknownKeyRefused(t *testing.T, doc string, line int, path string) {
	t.Helper()
	_, err := DecodeStrict([]byte(doc))
	if err == nil {
		t.Errorf("%s: the unknown key must be refused:\n%s", path, doc)
		return
	}
	msg := err.Error()
	want := "line " + strconv.Itoa(line) + ": the key " + path + " is not one this tool reads"
	if !strings.Contains(msg, want) {
		t.Errorf("%s: error %q does not say %q", path, msg, want)
	}
	for _, hint := range []string{"docs/configuration.md", "docs/migration.md"} {
		if !strings.Contains(msg, hint) {
			t.Errorf("%s: error %q does not point at %s", path, msg, hint)
		}
	}
	if strings.Contains(msg, "not found in type") || strings.Contains(msg, "config.") {
		t.Errorf("%s: error %q names a Go type", path, msg)
	}
}

// TestDecodeStrictRefusesAnUnknownKeyInEverySection: the strict decode refuses a key this
// tool does not read in every block of the file, the module's blocks among them, and the
// message names the key by its full path (a list entry by its index) and its line, with
// the two pages that list the keys and never a Go type. The scaling block decodes itself
// and names the key with the settings it takes.
func TestDecodeStrictRefusesAnUnknownKeyInEverySection(t *testing.T) {
	for _, node := range []string{
		"", "image", "redundancy", "redundancy.primary", "semp", "semp.additionalUsers[]", "tls",
		"replication.sites[]", "broker", "broker.domainCerts", "docker", "docker.network", "docker.resources",
		"docker.healthCheck", "docker.ulimits", "podman", "podman.network", "podman.resources",
		"podman.healthCheck", "kubernetes", "kubernetes.resources", "kubernetes.secrets",
		"kubernetes.secrets.credentials", "kubernetes.secrets.tls", "kubernetes.storage",
		"kubernetes.securityContext", "kubernetes.containerSecurity", "kubernetes.placement",
		"kubernetes.service", "kubernetes.service.ports[]", "kubernetes.service.loadBalancer",
		"kubernetes.operator", "kubernetes.operator.image", "kubernetes.operator.resources", "extraHosts[]",
	} {
		doc, line, path := loadTestUnknownDoc(node, "bogusKey")
		loadTestUnknownKeyRefused(t, doc, line, path)
	}
	_, err := DecodeStrict([]byte("scaling:\n  bogusKey: 1\n"))
	if err == nil || !strings.Contains(err.Error(), "line 2: scaling.bogusKey is not a scaling setting") {
		t.Errorf("scaling: err = %v, want the key named with its line", err)
	}
}

// TestDecodeStrictRefusesOldKeysAsUnknown: a key renamed or removed in this release is an
// unknown key like any other -- none is kept only to be refused by name -- and the message
// sends the operator to docs/migration.md, which lists each with its replacement. The
// three old Kubernetes Secret keys are read and ignored instead
// (TestLoadIgnoresTheOldSecretNameKeys), and scaling.maxPool is refused by the scaling
// block (TestScalingMaxPoolIsAnUnknownKey in scaling_test.go).
func TestDecodeStrictRefusesOldKeysAsUnknown(t *testing.T) {
	for _, tc := range []struct{ node, key string }{
		{"", "admin"},
		{"image", "repo"},
		{"docker", "container"},
		{"docker", "command"},
		{"docker", "composeFile"},
		{"docker", "runtime"},
		{"docker.ulimits", "nofile"},
		{"docker.ulimits", "memlock"},
		{"docker.resources", "cpu"},
		{"podman", "container"},
		{"podman", "quadletDir"},
		{"podman", "baseDir"},
		{"podman", "rootless"},
		{"podman", "command"},
		{"podman", "runtime"},
		{"podman.resources", "cpu"},
		{"kubernetes", "command"},
		{"kubernetes", "runtime"},
		{"kubernetes", "msgNode"},
		{"kubernetes", "ports"},
		{"kubernetes", "loadBalancer"},
		{"kubernetes.containerSecurity", "readOnlyRootFilesystem"},
		{"kubernetes.operator", "cpu"},
		{"kubernetes.operator", "mem"},
		{"kubernetes.operator", "watchBrokerNs"},
		{"kubernetes.operator.image", "registry"},
		{"redundancy", "sameHost"},
		{"replication.sites[].via.kubernetes", "command"},
		{"broker", "cliScriptsFolder"},
		{"broker", "diagDir"},
		{"broker.domainCerts", "folder"},
	} {
		doc, line, path := loadTestUnknownDoc(tc.node, tc.key)
		loadTestUnknownKeyRefused(t, doc, line, path)
	}
}

// TestDecodeStrictNamesTheKindOfAWrongValue: a value of the wrong kind is named by its key
// path and line with the kind the key takes -- a number, a list, a block, text, or true or
// false -- and never the value, which may be a secret written under the wrong key, nor a
// Go type. Two old shapes read this way: a one-string kubernetes.operator.image and a
// list-form docker.compose.
func TestDecodeStrictNamesTheKindOfAWrongValue(t *testing.T) {
	for _, tc := range []struct {
		doc  string
		want string
	}{
		{"podman:\n  rootful: maybe\n", "line 2: podman.rootful takes true or false"},
		{"docker:\n  readOnlyRoot: sometimes\n", "line 2: docker.readOnlyRoot takes true or false"},
		{"kubernetes:\n  service:\n    ports:\n    - port: http\n", "line 4: kubernetes.service.ports[0].port takes a number"},
		{"docker:\n  healthCheck:\n    retries: three\n", "line 3: docker.healthCheck.retries takes a number"},
		{"docker:\n  network:\n    ports: 8080\n", "line 3: docker.network.ports takes a list"},
		{"extraHosts:\n- ip: 10.0.0.5\n  hostnames: mq1.internal\n", "line 3: extraHosts[0].hostnames takes a list"},
		{"image: solace\n", "line 1: image takes a block"},
		{"kubernetes:\n  operator:\n    image: solace/op:1.4\n", "line 3: kubernetes.operator.image takes a block"},
		{"tls: UNIQUE-SECRET-VALUE\n", "line 1: tls takes a block"},
		{"timezone:\n  zone: UTC\n", "line 2: timezone takes text"},
		{"docker:\n  compose:\n  - docker\n  - compose\n", "line 3: docker.compose takes text"},
		{"semp:\n  adminPass:\n    value: UNIQUE-SECRET-VALUE\n", "line 3: semp.adminPass takes text"},
	} {
		_, err := DecodeStrict([]byte(tc.doc))
		if err == nil {
			t.Errorf("%q: a value of the wrong kind must be refused", tc.doc)
			continue
		}
		msg := err.Error()
		if !strings.Contains(msg, tc.want) {
			t.Errorf("%q: error %q does not say %q", tc.doc, msg, tc.want)
		}
		for _, leak := range []string{"UNIQUE", "cannot unmarshal", "config.", "envblock."} {
			if strings.Contains(msg, leak) {
				t.Errorf("%q: error %q shows %q", tc.doc, msg, leak)
			}
		}
	}
}

// TestDecodeErrorFallbacks: the rewording never loses the error. A key or a value the
// parsed document does not hold on the reported line keeps yaml's bare key name or reads
// "the value"; any other decode error is returned unchanged; and documentRoot takes a node
// that is not a document, or a document with nothing in it, as the root itself.
func TestDecodeErrorFallbacks(t *testing.T) {
	raw := []byte("image:\n  name: solace/broker\n")
	err := decodeError(errors.New("yaml: unmarshal errors:\n  line 9: field ghost not found in type config.Config"), raw)
	if err == nil || !strings.Contains(err.Error(), "line 9: the key ghost is not one this tool reads") ||
		!strings.Contains(err.Error(), "docs/migration.md") {
		t.Errorf("unknown key off the document: err = %v", err)
	}
	err = decodeError(errors.New("yaml: unmarshal errors:\n  line 7: cannot unmarshal !!str `x` into int"), raw)
	if err == nil || !strings.Contains(err.Error(), "line 7: the value takes a number") ||
		strings.Contains(err.Error(), "docs/migration.md") {
		t.Errorf("wrong kind off the document: err = %v", err)
	}
	other := errors.New("yaml: line 1: did not find expected key")
	if got := decodeError(other, raw); got != other {
		t.Errorf("an error that is neither kind must be returned as it is, got %v", got)
	}
	m := &yaml.Node{Kind: yaml.MappingNode}
	if documentRoot(m) != m {
		t.Error("documentRoot must take a mapping node as the root")
	}
	empty := &yaml.Node{Kind: yaml.DocumentNode}
	if documentRoot(empty) != empty {
		t.Error("documentRoot must take an empty document as the root")
	}
}

// TestToolVersionIsStampedAfterLoad: the tool's own version is not an env-file key; the
// command line stamps it, and a Config that was never stamped has none.
func TestToolVersionIsStampedAfterLoad(t *testing.T) {
	var c Config
	if c.ToolVersion() != "" {
		t.Errorf("an unstamped Config has no version, got %q", c.ToolVersion())
	}
	c.SetToolVersion("v1.2.3")
	if c.ToolVersion() != "v1.2.3" {
		t.Errorf("ToolVersion = %q, want v1.2.3", c.ToolVersion())
	}
}

// TestWatchBrokerNSEnabledDefaultsToTrue: unset watches the broker namespace, and only an
// explicit false opts out.
func TestWatchBrokerNSEnabledDefaultsToTrue(t *testing.T) {
	yes, no := true, false
	for _, tc := range []struct {
		set  *bool
		want bool
	}{{nil, true}, {&yes, true}, {&no, false}} {
		if got := (Operator{WatchBrokerNamespace: tc.set}).WatchBrokerNSEnabled(); got != tc.want {
			t.Errorf("WatchBrokerNamespace %v: WatchBrokerNSEnabled = %v, want %v", tc.set, got, tc.want)
		}
	}
}
