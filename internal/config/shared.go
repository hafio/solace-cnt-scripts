package config

import (
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/hafio/go-deploy-utility/envblock"
)

// The keys this tool shares with the other tool of the shared module are the module's
// blocks (package envblock), and the module checks them: sharedProblems hands it the set
// of the platform being loaded, after ApplyDefaults has filled this tool's defaults, and
// gets every problem back at once, each naming its full key path and never a value.
// Validate prints that whole list and stops; this tool's own rules (validate.go) run only
// on a file the module accepted, and stop at the first.

// sharedImage is the image block as it was written. resolveSecretRefs has already read
// an image.userEnv or image.passEnv into its literal sibling, and the module refuses a
// literal beside its variable, so the copy handed to the module leaves the literal empty
// wherever a variable named it -- the file as written, which resolveSecretRefs held to
// "one or the other" already.
func (c *Config) sharedImage() envblock.Image {
	img := c.Image.Image
	if img.UserEnv != "" {
		img.User = ""
	}
	if img.PassEnv != "" {
		img.Pass = ""
	}
	return img
}

// sharedHealth is the health-check block the module is handed: with the built-in
// readiness probe as its cmd when it is enabled with none (BuiltinHealthCmd). The
// Config keeps the empty cmd, which is what tells the version gate and the renderers
// that the probe is the built-in one.
func sharedHealth(h HealthCheck) *envblock.HealthCheck {
	if h.Enabled && len(h.Cmd) == 0 {
		h.Cmd = BuiltinHealthCmd()
	}
	return &h
}

// DockerEnv is the docker platform's set of shared blocks, as the module reads it.
func (c *Config) DockerEnv() envblock.DockerEnv {
	return envblock.DockerEnv{
		Image:      c.sharedImage(),
		Timezone:   c.Timezone,
		ExtraHosts: c.ExtraHosts,
		Docker:     c.Docker.Docker,
		Network:    c.Docker.Network,
		Resources:  c.Docker.Resources.Resources,
		Health:     sharedHealth(c.Docker.HealthCheck),
	}
}

// PodmanEnv is the podman platform's set of shared blocks, as the module reads it.
func (c *Config) PodmanEnv() envblock.PodmanEnv {
	return envblock.PodmanEnv{
		Image:      c.sharedImage(),
		Timezone:   c.Timezone,
		ExtraHosts: c.ExtraHosts,
		Podman:     c.Podman.Podman,
		Network:    c.Podman.Network,
		Resources:  c.Podman.Resources.Resources,
		Health:     sharedHealth(c.Podman.HealthCheck),
	}
}

// KubernetesEnv is the kubernetes platform's set of shared blocks, as the module reads
// it. extraHosts is not in it: this tool refuses the key on Kubernetes before the
// module's check (refuseUnappliable). This tool has none of the three optional
// Kubernetes keys (replicas, resources.cpu, containerSecurity.readOnlyRootFilesystem),
// so each is nil.
func (c *Config) KubernetesEnv() envblock.KubernetesEnv {
	k := c.K8s
	return envblock.KubernetesEnv{
		Image:             c.sharedImage(),
		Timezone:          c.Timezone,
		Kubernetes:        k.Kubernetes,
		Resources:         k.Resources,
		Secrets:           k.Secrets.Secrets,
		SecurityContext:   k.SecurityContext.SecurityContext,
		ContainerSecurity: k.ContainerSecurity.ContainerSecurity,
		Placement:         k.Placement.Placement,
		Service:           k.Service.Service,
	}
}

// sharedProblems is the module's check of the platform p: every problem of its shared
// keys, in the order of the module's tree.
func (c *Config) sharedProblems(p Platform) []envblock.Problem {
	switch p {
	case Docker:
		return append(c.DockerEnv().Check(), c.kubernetesClientProblems()...)
	case Podman:
		return append(c.PodmanEnv().Check(), c.kubernetesClientProblems()...)
	case K8s:
		return c.KubernetesEnv().Check()
	}
	return nil
}

// kubernetesClientProblems holds the kubernetes section's three client keys to the module's
// client rules on a container platform, where the module's check of the platform does not
// read them: a replication passSecret is read with that client whatever platform the
// broker runs on. On Kubernetes the module's own check of the section holds them.
func (c *Config) kubernetesClientProblems() []envblock.Problem {
	err := c.KubeConfig().Check()
	if err == nil {
		return nil
	}
	err = siteClientError("kubernetes", err)
	key, _, _ := strings.Cut(err.Error(), " ")
	return []envblock.Problem{{Key: strings.TrimSuffix(key, ":"), Err: err}}
}

// problemsError joins the module's problems into one error, one per line under a line
// that counts them, in the module's order.
func problemsError(ps []envblock.Problem) error {
	lines := make([]string, 0, len(ps)+1)
	noun := "problems"
	if len(ps) == 1 {
		noun = "problem"
	}
	lines = append(lines, "the env file has "+strconv.Itoa(len(ps))+" "+noun+" in the keys this tool shares with "+
		"the shared module; fix each one (docs/configuration.md lists every key):")
	for _, p := range ps {
		lines = append(lines, "  "+p.Error())
	}
	return errors.New(strings.Join(lines, "\n"))
}

// refuseUnappliable refuses, on every command, a key this tool takes and cannot apply as
// written on p ("Refuse what cannot be applied"): extraHosts on Kubernetes, where the
// operator's PubSubPlusEventBroker resource has no field for host entries; readOnlyRoot
// true on docker and podman, since this tool supports no read-only root file system; and
// kubernetes.placement.podAntiAffinity beside a spread other than none, since the spread is
// the built-in anti-affinity term and the two would state the same placement twice (E14).
// Never dropped silently, never only a warning.
func (c *Config) refuseUnappliable(p Platform) error {
	switch {
	case p == K8s && len(c.ExtraHosts) > 0:
		return errors.New("extraHosts cannot be applied on Kubernetes: the operator's PubSubPlusEventBroker " +
			"resource has no field for host entries, so the broker pods would never get them. Remove extraHosts " +
			"from this env file, or resolve those names in the cluster's DNS instead; docker and podman write " +
			"the entries to the container's /etc/hosts")
	case p.IsContainer() && c.readOnlyRoot(p):
		return fmt.Errorf("%s.readOnlyRoot is true, which this tool cannot apply: it supports no read-only "+
			"root file system (the broker writes under its own directories). Remove the key or set it to "+
			"false", platformKey(p))
	case p == K8s && len(c.K8s.Placement.PodAntiAffinity) > 0 && c.K8s.Placement.Spread != "none":
		return errors.New("kubernetes.placement.podAntiAffinity cannot be applied beside " +
			"kubernetes.placement.spread, which is not none (its default is preferred): the spread is the " +
			"built-in anti-affinity term, and the CR would carry both. Set kubernetes.placement.spread to none " +
			"to state the terms yourself, or remove kubernetes.placement.podAntiAffinity")
	}
	return nil
}

// readOnlyRoot reports whether the env file states readOnlyRoot: true for the container
// platform p.
func (c *Config) readOnlyRoot(p Platform) bool {
	ro := c.Docker.ReadOnlyRoot
	if p == Podman {
		ro = c.Podman.ReadOnlyRoot
	}
	return ro != nil && *ro
}
