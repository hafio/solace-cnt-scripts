package config

import (
	"fmt"

	"github.com/hafio/go-deploy-utility/containercli"
	"github.com/hafio/go-deploy-utility/kube"
	"github.com/hafio/go-deploy-utility/podman"
)

// An env file is executable content: the client keys (kubernetes.cli, contextFile and
// context; docker.cli, compose and context; podman.cli; a replication site's via.kubernetes
// keys) choose the program this process runs on the operator's own machine, and env files
// travel, so the person who wrote one is routinely not the person who runs it. The shared
// module's clients hold each key to its rules (one program token, no whitespace, shell or
// control character, no leading '-'; a host path for the context file; a one-word context),
// run the program directly and never through a shell, refuse a privilege-escalation wrapper,
// and say aloud when the program is not the standard one. The module checks the keys at
// load (shared.go for the docker, podman and kubernetes sections, validateReplVia for each
// replication site), and every client checks them again when it is built, so an
// executor handed a *Config that never went through Load is held to the same rules.
//
// What this file holds is the wiring: the client configuration each section writes, and the
// sentences that say a program is not the standard one.

// KubeConfig is the kube.Config the kubernetes section's three client keys write.
func (c *Config) KubeConfig() kube.Config {
	return kube.Config{CLI: c.K8s.CLI, ContextFile: c.K8s.ContextFile, Context: c.K8s.Context}
}

// SiteKubeConfig is the kube.Config of one replication site's via.kubernetes block, named by
// its virtualRouterName: the mate's own cluster CLI.
func (c *Config) SiteKubeConfig(virtualRouterName string) (kube.Config, error) {
	for _, s := range c.Replication.Sites {
		if s.VirtualRouterName != virtualRouterName {
			continue
		}
		if s.Via.Kubernetes == nil {
			return kube.Config{}, fmt.Errorf("replication site %q is not reached over kubernetes: it declares %s",
				virtualRouterName, viaDescription(s.Via))
		}
		return siteKubeConfig(s.Via.Kubernetes), nil
	}
	return kube.Config{}, fmt.Errorf("replication.sites declares no site with virtualRouterName %q", virtualRouterName)
}

func siteKubeConfig(v *ReplViaKube) kube.Config {
	return kube.Config{CLI: v.CLI, ContextFile: v.ContextFile, Context: v.Context}
}

// ContainerConfig is the containercli.Config the section of the container platform p writes:
// docker's cli, compose and context, or podman's cli. Rootless follows podman.rootful. Env is
// the tool's to add (the rootless session variables, the compose secrets).
func (c *Config) ContainerConfig(p Platform) containercli.Config {
	if p == Podman {
		cfg := c.PodmanEnv().Client()
		cfg.Rootless = !c.Podman.Rootful
		return cfg
	}
	return c.DockerEnv().Client()
}

// PodmanClientConfig is the podman.Config of the podman section: its cli. Env is the tool's
// to add (the rootless session variables).
func (c *Config) PodmanClientConfig() podman.Config {
	return podman.Config{CLI: c.PodmanEnv().Podman.CLI}
}

// ContainerProgram is the name the container platform p's engine program is shown by in
// reports and hints: the cli key as written, else the engine's own name.
func (c *Config) ContainerProgram(p Platform) string {
	cli := c.Docker.CLI
	if p == Podman {
		cli = c.Podman.CLI
	}
	if cli == "" {
		return string(p)
	}
	return cli
}

// ContainerRuntime is the runtime command line of the container platform p as a report
// shows it: the program, and docker's --context when set. It is for display only; the
// client builds the real one. Any other platform has none.
func (c *Config) ContainerRuntime(p Platform) string {
	if !p.IsContainer() {
		return ""
	}
	line := c.ContainerProgram(p)
	if p == Docker && c.Docker.Context != "" {
		line += " --context " + c.Docker.Context
	}
	return line
}

// CLINotices are the sentences that say a client key names a program other than the
// standard one ("running /opt/bin/kubectl in place of kubectl"), for the clients this
// invocation will use: the kubernetes section's on every platform (a replication passSecret
// is read with it whatever platform the broker runs on), the container platform's own, and
// each replication site's. A key left empty says nothing.
func (c *Config) CLINotices(p Platform) []string {
	var out []string
	add := func(s string) {
		if s != "" {
			out = append(out, s)
		}
	}
	add(c.KubeConfig().Notice())
	if p.IsContainer() {
		add(c.ContainerConfig(p).Notice())
	}
	for _, s := range c.Replication.Sites {
		if s.Via.Kubernetes != nil {
			add(siteKubeConfig(s.Via.Kubernetes).Notice())
		}
	}
	return out
}

// viaDescription names what a site DOES declare, so a wrong-mechanism error says which
// one to reach for rather than only which one is missing.
func viaDescription(v ReplVia) string {
	switch {
	case v.SEMP != nil:
		return "via.semp"
	case v.Kubernetes != nil:
		return "via.kubernetes"
	default:
		return "no via block at all"
	}
}
