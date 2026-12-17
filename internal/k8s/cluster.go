package k8s

import (
	"context"
	"io"
	"time"

	"github.com/hafio/go-deploy-utility/kube"
	"github.com/hafio/go-deploy-utility/output"
	"github.com/hafio/go-deploy-utility/runner"

	"solace/internal/config"
	"solace/internal/engine"
)

// defaultOperatorNS is where the operator lands when kubernetes.operator.namespace
// is not configured (000-env.sh:83). It is what both `deploy operator` installs to
// and what every other operator command then addresses, so the two cannot disagree.
const defaultOperatorNS = "pubsubplus-operator-system"

// operatorDeployment is the fixed name of the operator's controller Deployment and
// ServiceAccount (assets/operator-1.4.2.yaml.tmpl).
const operatorDeployment = "pubsubplus-eventbroker-operator"

// operatorClusterRole is the fixed name of the ClusterRole the operator bundle grants its
// ServiceAccount, which the bundle's fixed-name ClusterRoleBinding refers to
// (assets/operator-1.4.2.yaml.tmpl). The `bind` escalation probe names it; a test pins it
// to the rendered bundle so the two cannot drift.
const operatorClusterRole = "pubsubplus-eventbroker-operator-role"

// operatorDeployRef is the same Deployment in the `<kind>/<name>` form kubectl wants for
// describe and set env. Written once so the call sites cannot disagree about the prefix.
const operatorDeployRef = "deployment/" + operatorDeployment

// Cluster performs Kubernetes operations that talk to the cluster or the operator --
// as opposed to a running broker, which goes through internal/broker over the
// transport. Every command routes through R (Kube builds the client over it), so the Echo
// runner records it and tests capture the exact argv. Out is the report sink; Log is the narration sink.
type Cluster struct {
	R   runner.Runner
	Cfg *config.Config
	// Log is the RAW line sink for progress: it receives one already-formatted
	// line and emits it verbatim. The `::` step mark and the `[tag]` marks are added by
	// the output Sink built over it (progress below), so a call site
	// cannot hand-type a prefix that drifts from the rest of the tool. nil
	// discards.
	Log func(string, ...any)
	Out io.Writer
	// Tally counts the tagged rows the progress and report sinks print; the command that
	// set it calls Summary. nil counts nothing.
	Tally *output.Tally
	// Now is the clock, a seam so the AGE column the status commands render is
	// testable against a fixed instant. nil means time.Now.
	Now func() time.Time

	// Confirm asks the operator whether to downgrade the cluster-scoped operator, the
	// same seam container.Manager carries. nil DECLINES, which is what a run with no
	// way to ask must do. An error is a question that could not be put (no terminal,
	// no --no-prompt) and is returned as the command's failure, not read as a "no".
	//
	// A func rather than a reader/writer pair on purpose: internal/cli owns the
	// terminal, so every other confirmation -- including the removal prompts and the
	// namespace question -- is asked there and reaches here as a decision already made.
	Confirm func(question string) (bool, error)

	// ConfirmScope asks whether the operator may watch EVERY namespace. It is its own
	// seam because --no-prompt answers Confirm and must never answer this: widening
	// the watch needs a terminal. nil DECLINES; an error is returned as the failure.
	ConfirmScope func(question string) (bool, error)
}

// NewCluster builds a Cluster over the given runner, config, line sink and output
// sink. Confirm is left nil, which DECLINES; a caller that can ask sets it.
func NewCluster(r runner.Runner, cfg *config.Config, log func(string, ...any), out io.Writer) *Cluster {
	return &Cluster{R: engine.NoEnv(r), Cfg: cfg, Log: log, Out: out}
}

// confirm asks the operator question through the Confirm seam. A nil Confirm DECLINES:
// the question this seam carries is "may I do something whose blast radius is wider
// than this env file" -- downgrade a shared operator -- and a run with no way to ask
// must answer no. Routed through one helper so the nil-declines rule cannot be spelled
// differently at a second call site.
func (c *Cluster) confirm(question string) (bool, error) {
	if c.Confirm == nil {
		return false, nil
	}
	return c.Confirm(question)
}

// confirmScope is confirm for the watch-widening question, over ConfirmScope.
func (c *Cluster) confirmScope(question string) (bool, error) {
	if c.ConfirmScope == nil {
		return false, nil
	}
	return c.ConfirmScope(question)
}

// progress is the stderr Sink for this package's narration: phases through Step,
// leveled status through OK/Warn/Fail/Info. A nil Log discards.
func (c *Cluster) progress() *output.Sink { return output.NewFunc(c.Log).Counting(c.Tally) }

// report is the stdout Sink for report bodies -- sections, key/value blocks,
// tables and the per-item outcome lines that belong to a report rather than to
// the progress narration.
func (c *Cluster) report() *output.Sink { return output.New(c.out()).Counting(c.Tally) }

// logf announces one phase of work (a `::` step) via the injected line sink.
func (c *Cluster) logf(format string, a ...any) { c.progress().Step(format, a...) }

// ns is the broker namespace.
func (c *Cluster) ns() string { return c.Cfg.K8s.Namespace }

// Kube builds the shared module's kube client for this cluster, from the runner this
// Cluster holds and the kubernetes section's client keys (cli, contextFile, context). It is
// built per call, so a runner replaced after construction (a `--watch` Redirect) is the one
// the client uses, and the client's own check of the keys runs every time: the Cluster is
// built straight from a *config.Config and must not assume Validate ever ran. The streams
// are this process's own, or the Redirect's.
func (c *Cluster) Kube() (*kube.Client, error) {
	return kube.New(engine.Setup(c.R), c.Cfg.KubeConfig())
}

// apply pipes a rendered manifest to `kubectl apply -f -` on stdin (never a temp
// file, so secret-bearing manifests stay off disk).
func (c *Cluster) apply(ctx context.Context, manifest []byte) error {
	kc, err := c.Kube()
	if err != nil {
		return err
	}
	_, err = kc.Apply(ctx, manifest)
	return err
}

// deleteManifest pipes a rendered manifest to `kubectl delete -f - --ignore-not-found`, so
// teardown mirrors apply through one code path and is idempotent. crds lets the stream hold
// a CustomResourceDefinition, which the client refuses otherwise: only the operator's own
// CRD removal sets it.
func (c *Cluster) deleteManifest(ctx context.Context, manifest []byte, crds bool) error {
	kc, err := c.Kube()
	if err != nil {
		return err
	}
	_, err = kc.Delete(ctx, manifest, kube.DeleteOptions{CRDs: crds})
	return err
}

// operatorNS resolves the namespace the operator runs in: the configured
// Operator.Namespace if set, otherwise the fixed default it is installed to.
// Mirrors 000-env.sh:73-83.
func (c *Cluster) operatorNS(ctx context.Context) string {
	ns, _ := c.operatorNSOrigin(ctx)
	return ns
}

// operatorNSOrigin is the one definition of that two-branch rule, and also names
// where the value came from; only the `check` report needs the origin.
//
// There is deliberately no third branch that SEARCHES the cluster for the operator.
// Matching a Deployment by name across every namespace is unanchored and unowned: on a
// cluster running two operator installs it can resolve to another team's, and `remove
// operator` would then delete the one the person answering the prompt never saw named.
// deploy and remove resolve the SAME namespace from the SAME two local rules, and this
// tool never looks at a namespace the env file
// did not name or the default did not imply.
//
// ctx is retained only to keep this and operatorNS interchangeable with the
// ~13 call sites that already hold one; nothing here reaches the cluster any more,
// which is the point.
func (c *Cluster) operatorNSOrigin(_ context.Context) (ns, origin string) {
	if ns := c.Cfg.K8s.Operator.Namespace; ns != "" {
		return ns, "kubernetes.operator.namespace"
	}
	return defaultOperatorNS, "default -- kubernetes.operator.namespace is unset"
}

// OperatorNamespace is that same rule for a caller holding only a config: the CLI
// names the operator's namespace in its removal prompt, which happens before there
// is a Cluster to ask. Exporting it is only honest now that the answer is two
// local rules -- while it still searched the cluster, no config-only caller could
// have produced the same answer.
func OperatorNamespace(cfg *config.Config) string {
	if ns := cfg.K8s.Operator.Namespace; ns != "" {
		return ns
	}
	return defaultOperatorNS
}
