package render

import (
	"errors"
	"fmt"

	"github.com/hafio/go-deploy-utility/containerart/compose"
	"github.com/hafio/go-deploy-utility/containerart/quadlet"
	"github.com/hafio/go-deploy-utility/containerart/workload"
	"github.com/hafio/go-deploy-utility/containerart/writer"
	"github.com/hafio/go-deploy-utility/envblock"

	"solace/internal/config"
)

// teardownImage is the image ComposeTeardown's one service names. Compose takes no service
// without an image, and `down` never pulls, runs or reads it.
const teardownImage = "scratch"

// containerSpec builds the module's description of the broker container of platform p (docker
// or podman) for the node id: the one workload.Spec that compose.File and quadlet.Unit both
// write from. The shared keys (image, pull policy, run user, restart, root, time zone, extra
// hosts, ports, network, memory, cpuset and the probe) are read by the module from the same
// blocks config.Load checks them as (Config.DockerEnv, Config.PodmanEnv), so load and render
// share one mapping. What is set here is the tool's own: identity, host name, the monitor's
// footprint, the environment, secrets, the data mount, shm and the ulimits. The compose-only
// and quadlet-only parts (the digest label, which carries an environment variable on compose)
// are the caller's.
//
// Every problem the module finds in the shared keys is returned at once, under its env-file
// key; what it refuses of the whole description is Render's. Nothing is read from the host.
func containerSpec(c *config.Config, id config.NodeIdentity, p config.Platform) (workload.Spec, error) {
	var (
		s    workload.Spec
		err  error
		list []envblock.Problem
	)
	if p == config.Podman {
		e := c.PodmanEnv()
		list = e.Check()
		s, err = e.Spec()
	} else {
		e := c.DockerEnv()
		list = e.Check()
		s, err = e.Spec()
	}
	if len(list) > 0 {
		errs := make([]error, 0, len(list))
		for _, pr := range list {
			errs = append(errs, pr)
		}
		return workload.Spec{}, errors.Join(errs...)
	}
	if err != nil {
		return workload.Spec{}, err
	}
	cb := c.ContainerBlock(p)
	limits, f := ulimits(cb)
	if f != nil {
		return workload.Spec{}, f.At(string(p) + ".ulimits.core")
	}

	// The monitor node takes its own footprint rather than the tier's: it arbitrates quorum,
	// carries no spool and routes no traffic (config.MonitorCPUs / MonitorMem). Only the two
	// CAPS change -- shm and the ulimits are broker requirements and host ceilings, identical
	// on every role.
	if id.IsMonitor() {
		s.CPUSet, s.Memory = cb.Resources.MonitorCPUSet, config.MonitorMem
	}
	for _, sec := range ContainerSecrets(c, p) {
		s.Secrets = append(s.Secrets, workload.Secret{Name: sec.Name, Target: sec.Target(), EnvVar: sec.EnvVar()})
	}
	for _, pair := range EnvPairs(c, id) {
		s.Env = append(s.Env, workload.EnvVar{Name: pair.Key, Value: pair.Value})
	}
	// The data directory is private to this container, so it is relabelled Z: SELinux hosts
	// need it, and elsewhere it is ignored. There is no certificate volume: the bundle rides
	// the secret machinery, sourced from the compose child's environment on docker and from
	// podman's store on podman. The root file system is writable: this tool supports no
	// read-only root (docs/container-security.md), and a stated readOnlyRoot: true is refused
	// at load.
	s.Identity = Owner(cb.Name, "")
	s.HostName = id.Hostname
	s.ShmSize = config.ContainerShmSize
	s.Ulimits = limits
	s.Mounts = []workload.Mount{{Source: cb.DataDir, Target: dataMount, Writable: true, Relabel: workload.RelabelPrivate}}
	return s, nil
}

// ulimits are the three limits both engines are asked for: nofile and memlock are
// constants, core the operator's (ulimits.core, -1 unless lowered). Written in this order.
func ulimits(cb config.Container) ([]workload.Ulimit, *workload.FieldError) {
	memlock, f := workload.ParseLimit("memlock=" + config.ContainerMemLock)
	if f != nil {
		return nil, f
	}
	core, f := workload.ParseLimit("core=" + cb.CoreLimit())
	if f != nil {
		return nil, f
	}
	return []workload.Ulimit{
		{Name: "nofile", Soft: config.ContainerNoFileSoft, Hard: config.ContainerNoFileHard},
		memlock,
		core,
	}, nil
}

// Compose writes the docker compose file for this host's broker, through the module's
// compose.File: one service under the project docker.projectName. The project is declared,
// not left to be derived: with no `name:`, compose takes the project from the basename of
// the directory holding the file, so the name changes when the file is generated somewhere
// else, and the old project's containers, network and volumes become orphans `down` no
// longer finds. It is written in the file rather than passed as `compose -p` so it is
// visible in `generate broker`, and so COMPOSE_PROJECT_NAME keeps working as an override
// (compose's own precedence puts that variable above a file's `name:` and below `-p`).
//
// The deploy digest rides as the container label DeployDigestLabel, interpolated from the
// compose child's environment (DeployDigestEnvVar) so a redeploy can ask the running
// container which file and which secret values it was created with, and so compose
// recreates it when one of them changes. The error is the module's problems, one per line
// (Problems); nothing partial is returned.
func Compose(c *config.Config, id config.NodeIdentity) ([]byte, error) {
	s, err := containerSpec(c, id, config.Docker)
	if err != nil {
		return nil, Problems("compose file", err)
	}
	s.Digest = workload.DigestLabel{Key: DeployDigestLabel, EnvVar: DeployDigestEnvVar}
	b, err := compose.File{Project: c.Docker.ProjectName, Service: s}.Render()
	if err != nil {
		return nil, Problems("compose file", err)
	}
	return b, nil
}

// ComposeTeardown is the compose file a docker remove hands `docker compose down`: the
// project and its one service by name alone -- docker.projectName and docker.name -- so it is
// built from those two keys and needs nothing else of the env file. `down` finds the
// container by its project and service and removes it with the project's network; the
// configs and secrets the deployed file declares are content and environment, which leave
// nothing on the engine to remove, so this file declares none and `down` reads no
// credential. The module's compose.File writes only a full, checked service, so this file
// stays the tool's own until the down form is settled (step 3 of the adoption round).
func ComposeTeardown(c *config.Config) ([]byte, error) {
	cb := c.ContainerBlock(config.Docker)
	var errs []error
	project := c.Docker.ProjectName
	if !compose.ValidProject(project) {
		errs = append(errs, errors.New("docker.projectName is not a compose project name: use lower-case letters, "+
			"digits, '_' and '-', starting with a letter or digit (the value is not shown)"))
	}
	if f := workload.CheckName(cb.Name); f != nil {
		errs = append(errs, f.At("docker.name"))
	}
	if len(errs) > 0 {
		return nil, Problems("compose teardown file", errors.Join(errs...))
	}
	service := writer.Map(
		writer.KV("image", writer.Str(teardownImage)),
		writer.KV("container_name", writer.Str(cb.Name)),
	)
	b, err := writer.Marshal(writer.Map(
		writer.KV("name", writer.Str(project)),
		writer.KV("services", writer.Map(writer.DataKV(cb.Name, service))),
	), writer.Compose)
	return b, Problems("compose teardown file", err)
}

// Quadlet writes the podman systemd .container unit for this host, through the module's
// quadlet.Unit. The unit carries the deploy digest label DeployDigestLabel, the sha256 of
// the unit text without that line; the deploy still compares the unit on disk byte for byte
// (container.Manager.unitChanged) until the clients take the running-container compare over
// (step 3 of the adoption round).
//
// Memory and the cpuset ride PodmanArgs=, since quadlet has no key for a cpuset and Memory=
// needs podman 5.5; the extra hosts are AddHost=, which needs podman 5.3 (podman.Floor) and is
// written only when extraHosts is stated, so a unit without them loads on the older podman this
// tool supports (TestQuadletKeysAreWithinTheFloor). The error is the module's problems, one per
// line (Problems); nothing partial is returned.
func Quadlet(c *config.Config, id config.NodeIdentity) ([]byte, error) {
	s, err := containerSpec(c, id, config.Podman)
	if err != nil {
		return nil, Problems("quadlet unit", err)
	}
	s.Digest = workload.DigestLabel{Key: DeployDigestLabel}
	f, err := quadlet.Unit{
		Spec:        s,
		Description: fmt.Sprintf("Solace PubSub+ Event Broker (%s, nodetype=%s)", id.Hostname, id.NodeType),
		Rootful:     c.Podman.Rootful,
	}.Render()
	if err != nil {
		return nil, Problems("quadlet unit", err)
	}
	return f.Content, nil
}
