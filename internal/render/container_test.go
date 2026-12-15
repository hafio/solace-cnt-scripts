package render

import (
	"errors"
	"strings"
	"testing"

	"github.com/hafio/go-deploy-utility/containerart/artifacttest"
	"github.com/hafio/go-deploy-utility/envblock"

	"solace/internal/config"
)

// TestEveryNetworkWordIsWritten: network.mode is written as the word the env file states on
// both engines -- the sink's own words (compose: bridge, host, none; quadlet: private,
// bridge, pasta, slirp4netns, host, none) -- and each artifact states exactly one network.
// An empty mode is the project network on compose and private on quadlet.
func TestEveryNetworkWordIsWritten(t *testing.T) {
	for _, mode := range []string{"", "bridge", "host", "none"} {
		d := load(t, config.Docker)
		d.Docker.Network.Mode = mode
		artifacttest.AssertNetwork(t, "compose network.mode "+mode,
			string(mustCompose(t, d, d.ResolveNode(config.Primary))), mode)
	}
	for _, mode := range []string{"", "private", "bridge", "pasta", "slirp4netns", "host", "none"} {
		p := load(t, config.Podman)
		p.Podman.Network.Mode = mode
		artifacttest.AssertNetwork(t, "quadlet network.mode "+mode,
			string(mustQuadlet(t, p, p.ResolveNode(config.Primary))), mode)
	}
}

// TestHostAndNoneRefusePorts: host and none publish no port, so the module refuses a ports list
// beside either (load does too, naming the key), and the render stops with the same problem
// rather than writing an artifact that quietly drops the ports.
func TestHostAndNoneRefusePorts(t *testing.T) {
	for _, mode := range []string{"host", "none"} {
		d := load(t, config.Docker)
		d.Docker.Network.Mode = mode
		d.Docker.Network.Ports = []string{"8080:8080"}
		if _, err := Compose(d, d.ResolveNode(config.Primary)); err == nil ||
			!strings.Contains(err.Error(), "docker.network.ports") {
			t.Errorf("compose under network.mode %s with ports must be refused naming the key: %v", mode, err)
		}
		p := load(t, config.Podman)
		p.Podman.Network.Mode = mode
		p.Podman.Network.Ports = []string{"8080:8080"}
		if _, err := Quadlet(p, p.ResolveNode(config.Primary)); err == nil ||
			!strings.Contains(err.Error(), "podman.network.ports") {
			t.Errorf("quadlet under network.mode %s with ports must be refused naming the key: %v", mode, err)
		}
	}
}

// TestExtraHostsReachBothEngines: the top-level extraHosts list is extra_hosts on docker
// and AddHost= on podman, one entry per host name, and a unit without the list carries no
// AddHost= (so it loads on the podman 4.7 floor).
func TestExtraHostsReachBothEngines(t *testing.T) {
	hosts := []envblock.ExtraHost{{IP: "10.0.0.5", Hostnames: []string{"mq1.internal", "mq1"}}}

	d := load(t, config.Docker)
	if compose := string(mustCompose(t, d, d.ResolveNode(config.Primary))); strings.Contains(compose, "extra_hosts") {
		t.Errorf("no extraHosts, so no extra_hosts:\n%s", compose)
	}
	d.ExtraHosts = hosts
	compose := string(mustCompose(t, d, d.ResolveNode(config.Primary)))
	if want := "    extra_hosts:\n    - \"mq1.internal:10.0.0.5\"\n    - \"mq1:10.0.0.5\"\n"; !strings.Contains(compose, want) {
		t.Errorf("compose should carry %q:\n%s", want, compose)
	}

	p := load(t, config.Podman)
	if unit := string(mustQuadlet(t, p, p.ResolveNode(config.Primary))); strings.Contains(unit, "AddHost=") {
		t.Errorf("no extraHosts, so no AddHost=:\n%s", unit)
	}
	p.ExtraHosts = hosts
	unit := string(mustQuadlet(t, p, p.ResolveNode(config.Primary)))
	if want := "AddHost=mq1.internal:10.0.0.5\nAddHost=mq1:10.0.0.5\n"; !strings.Contains(unit, want) {
		t.Errorf("quadlet should carry %q:\n%s", want, unit)
	}
}

// TestRestartAndPullPolicyTakeEffect: docker.restart and podman.restart, and
// imagePullPolicy on both, are written as the env file states them, and the defaults
// (always, missing) are what an unset file gets.
func TestRestartAndPullPolicyTakeEffect(t *testing.T) {
	d := load(t, config.Docker)
	compose := string(mustCompose(t, d, d.ResolveNode(config.Primary)))
	for _, want := range []string{"    pull_policy: \"missing\"\n"} {
		if !strings.Contains(compose, want) {
			t.Errorf("compose default should carry %q:\n%s", want, compose)
		}
	}
	d.Docker.Restart = "unless-stopped"
	d.Docker.ImagePullPolicy = "always"
	compose = string(mustCompose(t, d, d.ResolveNode(config.Primary)))
	for _, want := range []string{"    restart: \"unless-stopped\"\n", "    pull_policy: \"always\"\n"} {
		if !strings.Contains(compose, want) {
			t.Errorf("compose should carry %q:\n%s", want, compose)
		}
	}

	p := load(t, config.Podman)
	p.Podman.Restart = "on-failure"
	p.Podman.ImagePullPolicy = "never"
	unit := string(mustQuadlet(t, p, p.ResolveNode(config.Primary)))
	for _, want := range []string{"Restart=on-failure\n", "Pull=never\n"} {
		if !strings.Contains(unit, want) {
			t.Errorf("quadlet should carry %q:\n%s", want, unit)
		}
	}
}

// TestContainerArtifactsCarryOwnership: the module's five labels lead every compose file
// and quadlet unit, with the instance the container name, and the deploy digest label is
// the last label on both sinks.
func TestContainerArtifactsCarryOwnership(t *testing.T) {
	d := load(t, config.Docker)
	compose := string(mustCompose(t, d, d.ResolveNode(config.Primary)))
	artifacttest.AssertComposeOwnership(t, "compose file", compose, Owner(d.Docker.Name, ""))
	if !strings.Contains(compose, `"`+DeployDigestLabel+`": "${`+DeployDigestEnvVar+`:-}"`) {
		t.Errorf("compose should carry the digest label:\n%s", compose)
	}

	p := load(t, config.Podman)
	unit := string(mustQuadlet(t, p, p.ResolveNode(config.Primary)))
	artifacttest.AssertQuadletOwnership(t, "quadlet unit", unit, Owner(p.Podman.Name, ""))
	if !strings.Contains(unit, "Label=\""+DeployDigestLabel+"=") {
		t.Errorf("quadlet should carry the digest label:\n%s", unit)
	}
}

// TestComposeTeardownNamesOnlyTheProjectAndTheService: a docker remove needs the project and
// the one service by name and nothing else, so the file declares no secret, no volume and no
// network, and it is built from docker.projectName and docker.name alone.
func TestComposeTeardownNamesOnlyTheProjectAndTheService(t *testing.T) {
	d := load(t, config.Docker)
	got, err := ComposeTeardown(d)
	if err != nil {
		t.Fatalf("ComposeTeardown: %v", err)
	}
	want := "name: \"" + config.DefaultProjectName + "\"\n" +
		"services:\n" +
		"  \"" + d.Docker.Name + "\":\n" +
		"    image: \"scratch\"\n" +
		"    container_name: \"" + d.Docker.Name + "\"\n"
	if string(got) != want {
		t.Errorf("teardown file:\n%s\nwant:\n%s", got, want)
	}
	for _, unwanted := range []string{"secrets", "volumes", "environment", "ports", d.SEMP.AdminPass} {
		if unwanted != "" && strings.Contains(string(got), unwanted) {
			t.Errorf("the teardown file must not carry %q:\n%s", unwanted, got)
		}
	}

	d.Docker.ProjectName = "edge-brokers"
	d.Docker.Name = "solace-2"
	got, err = ComposeTeardown(d)
	if err != nil || !strings.HasPrefix(string(got), "name: \"edge-brokers\"\n") ||
		!strings.Contains(string(got), "container_name: \"solace-2\"\n") {
		t.Errorf("the teardown file should follow docker.projectName and docker.name: %v\n%s", err, got)
	}
}

// TestComposeTeardownRefusesWhatItCannotName: a project or container name compose would
// refuse is reported, and nothing is written.
func TestComposeTeardownRefusesWhatItCannotName(t *testing.T) {
	d := load(t, config.Docker)
	d.Docker.ProjectName = "Bad Project"
	d.Docker.Name = "Bad_Name"
	got, err := ComposeTeardown(d)
	if err == nil || got != nil {
		t.Fatalf("a bad project and name must be refused, got %q, %v", got, err)
	}
	for _, want := range []string{"compose teardown file", "2 problems", "docker.projectName", "docker.name"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the error should mention %q:\n%v", want, err)
		}
	}
	if strings.Contains(err.Error(), "Bad Project") {
		t.Errorf("the error must not echo the value:\n%v", err)
	}
}

// TestRenderersReturnTheModulesProblemsAsOneList: a container name the module refuses stops
// the compose file and the quadlet unit with the module's problems, one line each, and no
// partial artifact comes back.
func TestRenderersReturnTheModulesProblemsAsOneList(t *testing.T) {
	d := load(t, config.Docker)
	d.Docker.Name = "Bad_Name"
	got, err := Compose(d, d.ResolveNode(config.Primary))
	if err == nil || got != nil {
		t.Fatalf("Compose with a bad name: want an error and no bytes, got %q, %v", got, err)
	}
	if !strings.HasPrefix(err.Error(), "the compose file cannot be written: the shared module found ") {
		t.Errorf("the error should lead with the artifact and the count:\n%v", err)
	}
	if errors.Unwrap(err) == nil {
		t.Errorf("the module's error should stay the cause: %v", err)
	}

	p := load(t, config.Podman)
	p.Podman.Name = "Bad_Name"
	got, err = Quadlet(p, p.ResolveNode(config.Primary))
	if err == nil || got != nil || !strings.HasPrefix(err.Error(), "the quadlet unit cannot be written:") {
		t.Errorf("Quadlet with a bad name: want the module's problems, got %q, %v", got, err)
	}
}

// TestContainerSpecNamesTheKeyOfABadPort: a port the module's grammar refuses (only a Config
// built in code gets there) is reported under the env-file key of its place in the list, and
// the other problems of the file are reported beside it.
func TestContainerSpecNamesTheKeyOfABadPort(t *testing.T) {
	d := load(t, config.Docker)
	d.Docker.Network.Ports = []string{"8080:8080", "eighty"}
	_, err := Compose(d, d.ResolveNode(config.Primary))
	if err == nil || !strings.Contains(err.Error(), "docker.network.ports[1]") {
		t.Errorf("the error should name docker.network.ports[1]: %v", err)
	}
}

// TestUnstatedRunAsIsLeftToTheImage: runAs default asks for the image's own user, so no
// user is written on compose, and a stated one is written as stated.
func TestUnstatedRunAsIsLeftToTheImage(t *testing.T) {
	d := load(t, config.Docker)
	d.Docker.RunAs = "default"
	if compose := string(mustCompose(t, d, d.ResolveNode(config.Primary))); strings.Contains(compose, "    user:") {
		t.Errorf("runAs default must write no user:\n%s", compose)
	}
	d.Docker.RunAs = "2000:2001"
	if compose := string(mustCompose(t, d, d.ResolveNode(config.Primary))); !strings.Contains(compose, "    user: \"2000:2001\"\n") {
		t.Errorf("a stated runAs should be written:\n%s", compose)
	}
}

// TestACoreLimitTheModuleCannotReadIsReported: ulimits.core is the one limit the operator
// writes, so a value that is not a limit (only a Config built in code gets here) is reported
// under its key and nothing is rendered.
func TestACoreLimitTheModuleCannotReadIsReported(t *testing.T) {
	d := load(t, config.Docker)
	d.Docker.Ulimits.Core = "lots"
	if _, err := Compose(d, d.ResolveNode(config.Primary)); err == nil || !strings.Contains(err.Error(), "docker.ulimits.core") {
		t.Errorf("the error should name docker.ulimits.core: %v", err)
	}
	p := load(t, config.Podman)
	p.Podman.Ulimits.Core = "lots"
	if _, err := Quadlet(p, p.ResolveNode(config.Primary)); err == nil || !strings.Contains(err.Error(), "podman.ulimits.core") {
		t.Errorf("the error should name podman.ulimits.core: %v", err)
	}
}

// TestARefusedNodeStopsTheRender: a host name the module's render refuses, though the shared
// keys pass its check, is returned as the module's problems by both renderers.
func TestARefusedNodeStopsTheRender(t *testing.T) {
	id := config.NodeIdentity{Hostname: "Bad_Host", NodeType: "message_routing", ActiveStandby: "primary"}
	d := load(t, config.Docker)
	if b, err := Compose(d, id); err == nil || b != nil || !strings.Contains(err.Error(), "the compose file cannot be written") {
		t.Errorf("Compose with a bad host name: want the module's problems, got %q, %v", b, err)
	}
	p := load(t, config.Podman)
	if b, err := Quadlet(p, id); err == nil || b != nil || !strings.Contains(err.Error(), "the quadlet unit cannot be written") {
		t.Errorf("Quadlet with a bad host name: want the module's problems, got %q, %v", b, err)
	}
}
