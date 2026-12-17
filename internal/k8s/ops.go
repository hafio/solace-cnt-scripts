package k8s

import (
	"context"
	"errors"
	"fmt"

	"github.com/hafio/go-deploy-utility/kube"
	"github.com/hafio/go-deploy-utility/kube/rbac"
	"github.com/hafio/go-deploy-utility/runner"

	"solace/internal/config"
	"solace/internal/engine"
)

// DescribeBroker describes a role's broker pod, porting desc-broker.sh:18.
func (c *Cluster) DescribeBroker(ctx context.Context, role config.Role) error {
	return c.runKube(ctx, "describe", "pod", "-n", c.ns(), podName(c.Cfg, role))
}

// DescribeLB describes the broker's load-balancer Service, porting desc-lb.sh:16.
func (c *Cluster) DescribeLB(ctx context.Context) error {
	return c.runKube(ctx, "describe", "service/"+lbServiceName(c.Cfg), "-n", c.ns())
}

// Logs streams a role's pod logs, porting logs-broker.sh:20. o carries the log flags
// (follow, tail, since, ...); the namespace is this env file's.
func (c *Cluster) Logs(ctx context.Context, role config.Role, o runner.LogOptions) error {
	kc, err := c.Kube()
	if err != nil {
		return err
	}
	_, err = kc.Logs(ctx, kube.Pod{Namespace: c.ns(), Name: podName(c.Cfg, role)}, o)
	return err
}

// interactiveExec runs `kubectl exec -i -t <pod> -n <ns> -- argv...` with this process's
// stdio wired through, for the interactive sessions (Solace CLI, shell).
func (c *Cluster) interactiveExec(ctx context.Context, role config.Role, argv ...string) error {
	kc, err := c.Kube()
	if err != nil {
		return err
	}
	res, err := kc.Attach(kube.Pod{Namespace: c.ns(), Name: podName(c.Cfg, role)}, engine.Terminal(), argv...)
	return engine.Attached(c.program(), res, err)
}

// CLI opens an interactive Solace CLI session on a role's pod, porting
// enter-solace-cli.sh:18 (`cli -A`, the bare in-pod launcher, not the full load path).
func (c *Cluster) CLI(ctx context.Context, role config.Role) error {
	return c.interactiveExec(ctx, role, "cli", "-A")
}

// Shell opens an interactive shell on a role's pod (no bash script equivalent; the
// operational analogue of CLI for host-level troubleshooting).
func (c *Cluster) Shell(ctx context.Context, role config.Role) error {
	return c.interactiveExec(ctx, role, "bash")
}

// CopyFrom copies files out of a role's pod into the current directory, porting
// copy-files-from-broker.sh:42 (each lands under its basename). It attempts every
// file and fails loud at the end if any copy failed, rather than aborting on the
// first -- so one bad path does not strand the rest.
func (c *Cluster) CopyFrom(ctx context.Context, role config.Role, files []string) error {
	if len(files) == 0 {
		return fmt.Errorf("no files specified to copy from the broker")
	}
	t := NewTransport(c.R, c.Cfg)
	var failed int
	for _, f := range files {
		// config.BaseName, not path.Base: the source is an in-broker path the
		// operator typed, and path.Base splits only on '/', so a value written with
		// a backslash would keep its directory component and become a local
		// filename with a separator in it.
		local := config.BaseName(f)
		c.logf("copying %s from %s", f, role.Word())
		if err := t.Download(ctx, role, f, local); err != nil {
			c.report().Fail("%s: %v", f, err)
			failed++
			continue
		}
		c.report().OK("%s -> %s", f, local)
	}
	if failed > 0 {
		return fmt.Errorf("%d of %d file(s) failed to copy from the broker", failed, len(files))
	}
	return nil
}

// CopyInto copies local files into destDir inside a role's pod, porting
// copy-files-into-broker.sh:53 (default destDir "." is the pod's login directory).
// Like CopyFrom it attempts all files and fails loud at the end.
func (c *Cluster) CopyInto(ctx context.Context, role config.Role, files []string, destDir string) error {
	if len(files) == 0 {
		return fmt.Errorf("no files specified to copy into the broker")
	}
	if destDir == "" {
		destDir = "."
	}
	t := NewTransport(c.R, c.Cfg)
	var failed int
	for _, f := range files {
		c.logf("copying %s into %s:%s", f, role.Word(), destDir)
		if err := t.UploadFile(ctx, role, f, destDir); err != nil {
			c.report().Fail("%s: %v", f, err)
			failed++
			continue
		}
		c.report().OK("%s -> %s:%s", f, role.Word(), destDir)
	}
	if failed > 0 {
		return fmt.Errorf("%d of %d file(s) failed to copy into the broker", failed, len(files))
	}
	return nil
}

// RestartPod deletes a role's broker pod so the StatefulSet controller recreates it
// against the pod template the operator has already updated. This is the step
// kubernetes.updateStrategy=manualPodRestart requires after `deploy` changes image.tag:
// the operator updates the template and then waits for a human, so without this
// there was no in-tool way to finish an upgrade. --ignore-not-found makes a repeat
// call harmless, and the readiness wait is bounded like ReplicasStart's.
//
// It asks `delete` on pods once, before the delete (the read and the rollout wait are not
// asked about); RestartRolling asks once for all of its pods.
func (c *Cluster) RestartPod(ctx context.Context, role config.Role) error {
	if err := c.Preflight(ctx, "delete", "pods"); err != nil {
		return err
	}
	return c.restartPod(ctx, role)
}

// restartPod is RestartPod after the permission question, so a rolling restart asks it
// once instead of once per pod.
func (c *Cluster) restartPod(ctx context.Context, role config.Role) error {
	pod := podName(c.Cfg, role)
	c.logf("deleting pod %s so the statefulset recreates it", pod)
	if err := c.deleteNamed(ctx, "pod", pod); err != nil {
		return fmt.Errorf("deleting pod %s: %w", pod, err)
	}
	sts := stsName(c.Cfg, role)
	c.logf("waiting for %s to become ready", sts)
	if err := c.waitRollout(ctx, "statefulset", sts, c.ns()); err != nil {
		return fmt.Errorf("%s did not become ready within %s after restarting %s: %w", sts, kube.DefaultRolloutTimeout, pod, err)
	}
	return nil
}

// waitRollout waits for kind/name to roll out, bounded by kube.DefaultRolloutTimeout. The bash
// replicas-start busy-waited forever (replicas-start-broker.sh:19-21); this waits via
// `kubectl rollout status --timeout` so a stuck pod fails loud instead of hanging.
//
// The wait is a convenience over a change that is already applied, so a wait the cluster
// REFUSES (runner.ErrRefused, kubectl's own words still reach the terminal) is a
// warning and the step succeeds. A timeout or any other failure is returned for the
// caller to word.
func (c *Cluster) waitRollout(ctx context.Context, kind, name, ns string) error {
	kc, err := c.Kube()
	if err != nil {
		return err
	}
	_, err = kc.RolloutStatus(ctx, kind, name, ns, 0)
	if err != nil && errors.Is(err, runner.ErrRefused) {
		c.progress().Warn("the rollout wait for %s/%s was refused (this identity may not read its rollout status "+
			"in %s), so readiness is not confirmed; the change was applied", kind, name, ns)
		return nil
	}
	return err
}

// scaleProbe is the permission `kubectl scale` needs on a StatefulSet: patch on its scale
// subresource.
func scaleProbe() rbac.Probe {
	return rbac.Probe{Verb: "patch", Resource: "statefulsets", Subresource: "scale"}
}

// scale sets a StatefulSet of the broker namespace to replicas.
func (c *Cluster) scale(ctx context.Context, sts string, replicas int) error {
	kc, err := c.Kube()
	if err != nil {
		return err
	}
	_, err = kc.Scale(ctx, "statefulset", sts, c.ns(), replicas)
	return err
}

// deleteNamed deletes objects of one kind by name in the broker namespace, and is no error
// for what is already gone.
func (c *Cluster) deleteNamed(ctx context.Context, kind string, names ...string) error {
	kc, err := c.Kube()
	if err != nil {
		return err
	}
	_, err = kc.DeleteNamed(ctx, kind, names, c.ns(), 0)
	return err
}

// runKube is the client's general Run for a command M has no method for (describe, set env),
// both streams on this process's.
func (c *Cluster) runKube(ctx context.Context, args ...string) error {
	kc, err := c.Kube()
	if err != nil {
		return err
	}
	_, err = kc.Run(ctx, args, kube.RunOptions{})
	return err
}

// program is the cluster program a session reports its status under: kubernetes.cli, or
// kubectl when it is empty.
func (c *Cluster) program() string {
	if c.Cfg.K8s.CLI != "" {
		return c.Cfg.K8s.CLI
	}
	return "kubectl"
}

// RestartRolling restarts every broker pod in RestartOrder, stopping at the first
// failure so a broken restart never cascades into the next role. `delete` on pods is asked
// once, before the first delete.
func (c *Cluster) RestartRolling(ctx context.Context) error {
	if err := c.Preflight(ctx, "delete", "pods"); err != nil {
		return err
	}
	for _, role := range RestartOrder(c.Cfg) {
		if err := c.restartPod(ctx, role); err != nil {
			return err
		}
	}
	return nil
}

// ReplicasStart scales every broker StatefulSet up to one replica and waits for each. It asks
// `patch` on statefulsets/scale (what `kubectl scale` sends) once, before the first scale.
func (c *Cluster) ReplicasStart(ctx context.Context) error {
	if err := c.PreflightAll(ctx, scaleProbe()); err != nil {
		return err
	}
	for _, role := range HARoles(c.Cfg) {
		sts := stsName(c.Cfg, role)
		c.logf("scaling %s up to 1 replica", sts)
		if err := c.scale(ctx, sts, 1); err != nil {
			return fmt.Errorf("scaling %s up: %w", sts, err)
		}
		c.logf("waiting for %s to become ready", sts)
		if err := c.waitRollout(ctx, "statefulset", sts, c.ns()); err != nil {
			return fmt.Errorf("%s did not become ready within %s: %w", sts, kube.DefaultRolloutTimeout, err)
		}
	}
	return nil
}

// ReplicasStop scales every broker StatefulSet down to zero replicas, porting
// replicas-stop-broker.sh:23-26. The bash script's y/n confirmation lives in the CLI
// layer; here the decision to stop has already been made. It asks the same permission
// question as ReplicasStart, once, before the first scale.
func (c *Cluster) ReplicasStop(ctx context.Context) error {
	if err := c.PreflightAll(ctx, scaleProbe()); err != nil {
		return err
	}
	for _, role := range HARoles(c.Cfg) {
		sts := stsName(c.Cfg, role)
		c.logf("scaling %s down to 0 replicas", sts)
		if err := c.scale(ctx, sts, 0); err != nil {
			return fmt.Errorf("scaling %s down: %w", sts, err)
		}
	}
	return nil
}
