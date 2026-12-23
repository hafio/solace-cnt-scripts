package container

import (
	"context"
	"encoding/csv"
	"errors"
	"fmt"
	"strings"

	"github.com/hafio/go-deploy-utility/containercli"

	"solace/internal/render"
)

// The docker data directory belongs to the broker's user, whose uid is not this user's, so
// changing its owner and emptying it need root on the host. A member of the docker group has
// no root but may run containers, so both go through one short-lived container of the
// broker's own image: the image is on the host for the deploy anyway, and the owner is right
// too where the daemon maps container ids to other host ids. Podman does the same work in
// the user's namespace (podman unshare) or as root.

// emptyDataDir removes everything in the data directory and keeps the directory: the names
// that start with a dot, with two dots, and the rest. A pattern that matches nothing is a
// name that does not exist, which rm -f passes over, so the directory is listed first: one
// that cannot be read fails there instead of looking empty. The text is fixed: no value of
// the env file is part of it.
const emptyDataDir = "ls -A " + render.DataMount + " >/dev/null && rm -rf -- " + render.DataMount + "/.[!.]* " + render.DataMount + "/..?* " + render.DataMount + "/*"

// ownDockerDataDir gives docker.dataDir to docker.runAs. Only the directory itself changes
// owner. It runs as root in the container with the one capability a chown needs.
func (m *Manager) ownDockerDataDir(ctx context.Context) error {
	cb := m.Cfg.ContainerBlock(m.P)
	m.logf("setting the owner of %s to %s, in a short-lived container of the broker image", cb.DataDir, cb.RunAs)
	err := m.runOnDataDir(ctx, []string{"--user", "0:0", "--cap-add", "CHOWN"}, "chown", cb.RunAs, render.DataMount)
	if err != nil {
		return fmt.Errorf("set the owner of data dir %q to %q, in a container of the broker image: %w", cb.DataDir, cb.RunAs, err)
	}
	return nil
}

// emptyDockerDataDir removes what docker.dataDir holds, as docker.runAs and with no
// capability at all: the broker's data is the broker's own. A file another user put there may
// be refused, which fails the removal rather than taking more permission.
func (m *Manager) emptyDockerDataDir(ctx context.Context) error {
	cb := m.Cfg.ContainerBlock(m.P)
	err := m.runOnDataDir(ctx, []string{"--user", cb.RunAs}, "sh", "-c", emptyDataDir)
	if err != nil {
		return fmt.Errorf("the broker is removed, but its data dir %q was not emptied, in a container of the broker image "+
			"running as %s (a file that belongs to another user has to be removed by hand): %w", cb.DataDir, cb.RunAs, err)
	}
	return nil
}

// checkDockerPurge asks, before anything is removed, for the one part of the env file only
// `remove --delete-data` on docker needs: the image whose container empties the directory.
func (m *Manager) checkDockerPurge() error {
	if m.Cfg.Image.Name == "" || m.Cfg.Image.Tag == "" {
		return errors.New("--delete-data on docker empties docker.dataDir in a container of the broker image: " +
			"set image.name and image.tag in the env file, or remove without --delete-data (nothing was removed)")
	}
	return nil
}

// runOnDataDir runs program in a container that is gone when it ends, with the data
// directory as its only writable path. It has no network, a read-only root, no capability but
// the ones grant names, and no way to gain one. SELinux separation is off for it, in place of
// a relabel: a private label (Z) would take the directory from a broker that is running on
// it. --mount fails on a directory that is not there, where -v would make one owned by root.
func (m *Manager) runOnDataDir(ctx context.Context, grant []string, program string, args ...string) error {
	cl, err := m.engineClient(ctx)
	if err != nil {
		return err
	}
	// The engine's own default is missing: a policy that pulls (always, daily, weekly) is
	// compose's to carry out. Only never has to be said, since it forbids a pull here too.
	pull := "missing"
	if m.Cfg.Docker.ImagePullPolicy == "never" {
		pull = "never"
	}
	argv := []string{"run", "--rm", "--pull", pull, "--network", "none", "--read-only", "--cap-drop", "ALL",
		"--security-opt", "no-new-privileges", "--security-opt", "label=disable"}
	argv = append(argv, grant...)
	argv = append(argv, "--mount", bindMount(m.Cfg.ContainerBlock(m.P).DataDir, render.DataMount),
		"--entrypoint", program, m.Cfg.Image.Ref())
	_, err = cl.Run(ctx, append(argv, args...), containercli.RunOptions{})
	return err
}

// bindMount is the value of --mount for a bind of source on target. The engine reads it as
// one CSV record, so a comma or a quote in the path is quoted the way CSV has it. A
// strings.Builder takes every write, so the writer has no error to give.
func bindMount(source, target string) string {
	var b strings.Builder
	w := csv.NewWriter(&b)
	_ = w.Write([]string{"type=bind", "source=" + source, "target=" + target})
	w.Flush()
	return strings.TrimSuffix(b.String(), "\n")
}
