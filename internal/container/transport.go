// Package container implements the docker/podman ("container") platform: a
// node-local broker.Transport over `<engine> exec/cp`, plus a host Manager that
// deploys and operates one broker container per host (the analog of k8s.Cluster).
// It ports the docker-podman/*.sh script family. Unlike k8s -- where one control
// point drives every pod in a namespace -- a container host runs a single broker,
// so the transport is node-local and ignores the role argument; the one HA
// coordination that needs the backup, the redundancy test, runs from the primary
// host and reaches it over SEMP instead (see broker's RedundancyCoordinated).
package container

import (
	"context"
	"errors"
	"os"

	"github.com/hafio/go-deploy-utility/containercli"
	"github.com/hafio/go-deploy-utility/rootless"
	"github.com/hafio/go-deploy-utility/runner"

	"solace/internal/broker"
	"solace/internal/config"
	"solace/internal/engine"
)

// containerTransport implements broker.Transport over the shared module's containercli
// client, bound to the single broker container on this host (client.Container(name) is the
// runner.Target every call goes through). Node-local: there is one container per host, so
// the role argument is ignored (the k8s transport maps it to a pod; here every call
// targets the same container). Every call routes through the injected runner.Runner, so
// the Echo runner records the command without running it and tests capture the exact argv.
type containerTransport struct {
	r    runner.Runner
	cfg  *config.Config
	p    config.Platform
	name string // container name

	// host and euid are the reads the rootless podman session variables come from; they
	// are seams so a test needs no real user session.
	host rootless.Host
	euid func() int
}

// NewTransport builds the container broker.Transport over the given runner,
// config, and platform. It captures the container name (cfg.ContainerBlock(p).Name)
// once; the role argument on every method is ignored (node-local, one
// container/host). The client is NOT captured -- it is built from the env file's client
// keys on every call (client below).
func NewTransport(r runner.Runner, cfg *config.Config, p config.Platform) broker.Transport {
	return &containerTransport{
		r:    r,
		cfg:  cfg,
		p:    p,
		name: cfg.ContainerBlock(p).Name,
		host: rootless.OSHost(),
		euid: os.Geteuid,
	}
}

// sessionEnv is the user session variables rootless podman needs when the environment
// lacks them (XDG_RUNTIME_DIR, DBUS_SESSION_BUS_ADDRESS), as the client's own Env. Only
// a rootless podman reads them, nothing is read under the Echo runner, and a session that
// cannot be repaired adds none: the engine's own refusal then says what is wrong. The
// manager reports the session itself (ensureUserSession).
func (c *containerTransport) sessionEnv() []string {
	if c.p != config.Podman || c.cfg.Podman.Rootful || engine.IsEcho(c.r) {
		return nil
	}
	sess, err := c.host.UserSession(c.euid())
	if err != nil {
		return nil
	}
	return sess.Env()
}

// client builds the container client from the env file's client keys on every call, so what
// it checks is what the file says now and a Config that never went through config.Load is
// held to the same rules. With no session variable to pass, the runner is narrowed to
// refuse any child environment (engine.NoEnv), as every holder but the compose manager
// does; with one, the variables ride the client's Env and nothing else may.
func (c *containerTransport) client() (*containercli.Client, error) {
	cfg := c.cfg.ContainerConfig(c.p)
	cfg.Env = c.sessionEnv()
	r := c.r
	if len(cfg.Env) == 0 {
		r = engine.NoEnv(r)
	}
	return containercli.New(engine.Setup(r), cfg)
}

// target is the broker container as a runner.Target.
func (c *containerTransport) target() (runner.Target, error) {
	cl, err := c.client()
	if err != nil {
		return nil, err
	}
	return cl.Container(c.name), nil
}

func (c *containerTransport) Run(ctx context.Context, _ config.Role, argv ...string) error {
	t, err := c.target()
	if err != nil {
		return err
	}
	_, err = t.Exec(ctx, argv...)
	return err
}

// Output returns what the command wrote to stdout. A command that ran and exited non-zero
// returns the stdout it wrote beside the error (runner.Target.ExecOutput), which the
// import driver reads to learn why a CLI script stopped.
func (c *containerTransport) Output(ctx context.Context, _ config.Role, argv ...string) ([]byte, error) {
	t, err := c.target()
	if err != nil {
		return nil, err
	}
	out, _, err := t.ExecOutput(ctx, nil, argv...)
	return out, c.previewed(err)
}

// previewed drops the one error a preview owes: under the Echo runner nothing runs, so a read
// that asks for an answer is runner.ErrUnanswered by construction, and the command was echoed
// all the same. A call that is not a preview keeps its error.
func (c *containerTransport) previewed(err error) error {
	if err != nil && engine.IsEcho(c.r) && errors.Is(err, runner.ErrUnanswered) {
		return nil
	}
	return err
}

func (c *containerTransport) OutputInput(ctx context.Context, _ config.Role, in []byte, argv ...string) ([]byte, error) {
	t, err := c.target()
	if err != nil {
		return nil, err
	}
	if in == nil {
		in = []byte{}
	}
	out, _, err := t.ExecOutput(ctx, in, argv...)
	return out, c.previewed(err)
}

// Upload writes data to destPath inside the container through the target's Upload, which
// pipes it to `sh -c` on stdin -- the secret-safe path: the body rides Cmd.Stdin (shown as
// a byte count under the Echo runner), never an argv or a temp file. destPath is
// tool-generated and the client holds it to an absolute path.
func (c *containerTransport) Upload(ctx context.Context, _ config.Role, data []byte, destPath string) error {
	t, err := c.target()
	if err != nil {
		return err
	}
	_, err = t.Upload(ctx, destPath, data, false)
	return err
}

// UploadFile copies a local file into the container via
// `<runtime> cp <local> <name>:<dest>`.
func (c *containerTransport) UploadFile(ctx context.Context, _ config.Role, localPath, destPath string) error {
	t, err := c.target()
	if err != nil {
		return err
	}
	_, err = t.CopyTo(ctx, localPath, destPath)
	return err
}

// Download copies remotePath from the container to localPath via
// `<runtime> cp <name>:<remote> <local>`.
func (c *containerTransport) Download(ctx context.Context, _ config.Role, remotePath, localPath string) error {
	t, err := c.target()
	if err != nil {
		return err
	}
	_, err = t.CopyFrom(ctx, remotePath, localPath)
	return err
}
