package k8s

import (
	"context"
	"errors"

	"github.com/hafio/go-deploy-utility/kube"
	"github.com/hafio/go-deploy-utility/runner"

	"solace/internal/broker"
	"solace/internal/config"
	"solace/internal/engine"
)

// kubectlTransport implements broker.Transport over the shared module's kube client: each
// call binds the role's pod (kube.Client.Pod, a runner.Target) and runs exec, upload or cp
// against it. Broker pods are single-container, so no container is named. Every call routes
// through the injected runner.Runner, so the Echo runner records the command without running
// it and tests capture the exact argv.
type kubectlTransport struct {
	r   runner.Runner
	cfg *config.Config
}

// NewTransport builds the Kubernetes broker.Transport over the given runner and
// config. The returned transport binds each role to pod <name>-pubsubplus-<role>-0
// in the broker namespace.
func NewTransport(r runner.Runner, cfg *config.Config) broker.Transport {
	return &kubectlTransport{r: engine.NoEnv(r), cfg: cfg}
}

// target is the role's pod as a runner.Target. The client is built per call from the
// config, which the client checks again, so the transport -- constructed straight from a
// *config.Config -- does not assume Validate ever ran.
func (k *kubectlTransport) target(role config.Role) (runner.Target, error) {
	kc, err := kube.New(engine.Setup(k.r), k.cfg.KubeConfig())
	if err != nil {
		return nil, err
	}
	return kc.Pod(kube.Pod{Namespace: k.cfg.K8s.Namespace, Name: podName(k.cfg, role)}), nil
}

func (k *kubectlTransport) Run(ctx context.Context, role config.Role, argv ...string) error {
	t, err := k.target(role)
	if err != nil {
		return err
	}
	_, err = t.Exec(ctx, argv...)
	return err
}

// Output returns what the command wrote to stdout beside its error: a broker CLI often
// says why in that same stream, and the callers that scan a transcript need the text more
// than the error alone (the client's ExecOutput keeps it on a non-zero exit).
func (k *kubectlTransport) Output(ctx context.Context, role config.Role, argv ...string) ([]byte, error) {
	t, err := k.target(role)
	if err != nil {
		return nil, err
	}
	out, _, err := t.ExecOutput(ctx, nil, argv...)
	return out, k.previewed(err)
}

// previewed drops the one error a preview owes: under the Echo runner nothing runs, so a read
// that asks for an answer is runner.ErrUnanswered by construction, and the command was echoed
// all the same. A call that is not a preview keeps its error.
func (k *kubectlTransport) previewed(err error) error {
	if err != nil && engine.IsEcho(k.r) && errors.Is(err, runner.ErrUnanswered) {
		return nil
	}
	return err
}

func (k *kubectlTransport) OutputInput(ctx context.Context, role config.Role, in []byte, argv ...string) ([]byte, error) {
	t, err := k.target(role)
	if err != nil {
		return nil, err
	}
	if in == nil {
		in = []byte{}
	}
	out, _, err := t.ExecOutput(ctx, in, argv...)
	return out, k.previewed(err)
}

// Upload writes data to destPath inside the pod through the client's Upload: the body rides
// stdin (shown as a byte count under the Echo runner), never an argv or a temp file.
func (k *kubectlTransport) Upload(ctx context.Context, role config.Role, data []byte, destPath string) error {
	t, err := k.target(role)
	if err != nil {
		return err
	}
	_, err = t.Upload(ctx, destPath, data, false)
	return err
}

// UploadFile copies a local file into the pod via `kubectl cp -n <ns> <local> <pod>:<dest>`.
func (k *kubectlTransport) UploadFile(ctx context.Context, role config.Role, localPath, destPath string) error {
	t, err := k.target(role)
	if err != nil {
		return err
	}
	_, err = t.CopyTo(ctx, localPath, destPath)
	return err
}

// Download copies remotePath from the pod to localPath via `kubectl cp -n <ns>
// <pod>:<remote> <local>`.
func (k *kubectlTransport) Download(ctx context.Context, role config.Role, remotePath, localPath string) error {
	t, err := k.target(role)
	if err != nil {
		return err
	}
	_, err = t.CopyFrom(ctx, remotePath, localPath)
	return err
}
