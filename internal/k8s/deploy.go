package k8s

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/hafio/go-deploy-utility/kube"
	"github.com/hafio/go-deploy-utility/kube/rbac"
	"github.com/hafio/go-deploy-utility/runner"

	"solace/internal/render"
)

// brokerYAMLFile is where DeployBroker writes the rendered CR when keepYAML is set,
// mirroring the bash `.broker.yaml` the operator deploy leaves in the working
// directory (020:206-210).
const brokerYAMLFile = ".broker.yaml"

// DeployBroker renders the PubSubPlusEventBroker CR (through the shared module's
// kubernetes.Manifest) and applies it on stdin
// (020:211). When keepYAML is set it also writes the manifest to .broker.yaml in
// the current directory for inspection/version control (020:206-210). The CR
// carries only secret *names*, never secret values, so applying on stdin -- rather
// than the bash apply-from-file -- changes nothing about what lands on disk.
func (c *Cluster) DeployBroker(ctx context.Context, keepYAML bool) error {
	// Before the keepYAML write and before the apply: a deploy that cannot create
	// the CR must not leave a manifest on disk suggesting it got further than it did.
	// Only the write is probed. ConfirmBrokerApplied reads the CR back afterwards, but a
	// read-back is a confirmation, not a requirement: an identity that may create the CR
	// and not get it still deploys, and is told the apply could not be confirmed.
	if err := c.Preflight(ctx, "create", brokerResource); err != nil {
		return err
	}
	manifest, err := render.BrokerCR(c.Cfg)
	if err != nil {
		return err
	}
	if keepYAML {
		if err := os.WriteFile(brokerYAMLFile, manifest, 0o644); err != nil {
			return fmt.Errorf("writing %s: %w", brokerYAMLFile, err)
		}
		c.logf("wrote broker manifest to %s", brokerYAMLFile)
	}
	c.logf("deploying broker %s in %s", c.Cfg.K8s.Name, c.ns())
	return c.apply(ctx, manifest)
}

// ConfirmBrokerApplied reads the broker CR back and fails if it is not there.
//
// `kubectl apply` exiting 0 is weaker evidence than it looks: a validating or mutating
// admission webhook can reject or rewrite the object, and a CRD that exists but is not
// yet Established fails in its own way. So "deployed" is made to mean "the object is in
// the cluster" rather than "the write returned without complaining". This is the whole
// of the confirmation -- readiness is NOT waited on, because the operator reconciles
// asynchronously and `broker status` is the command for watching that.
//
// A read-back the cluster REFUSES (kube.Forbidden on kubectl's own words) is a warning, not
// a failure: the apply was accepted, and an identity that may create the broker but not get
// it cannot confirm it. Every other failure to read it back keeps its error.
//
// A runner that answers with NOTHING has not told us the broker is absent -- it has told
// us nothing at all, which is a different fact and must not be reported as the alarming
// one. That is the preview case (runner.Echo has no cluster behind it), and it is also
// any seam a test installs.
//
// The distinction is drawn on the OBSERVATION rather than on the runner type. A real
// `kubectl get <resource> <name>` for an object that does not exist exits non-zero and
// is caught as an error above, so a successful call returning no output can only mean
// nobody answered -- which is true of every silent runner, not just runner.Echo.
func (c *Cluster) ConfirmBrokerApplied(ctx context.Context) error {
	name := c.Cfg.K8s.Name
	raw, stderr, err := c.outTeeKube(ctx, func(b []string) runner.Cmd {
		return kube.Get(b, kube.GetOptions{Namespace: c.ns(), Output: "json"}, brokerResource, name)
	})
	if err != nil && kube.Forbidden(stderr) {
		c.progress().Warn("broker %q was applied in namespace %q, but this identity may not read it back to "+
			"confirm (get on %s)", name, c.ns(), brokerResource)
		return nil
	}
	if err != nil {
		return fmt.Errorf("applied broker %q but could not read it back in namespace %q: %w\n"+
			"  Check it with `solace-util broker validate`", name, c.ns(), err)
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		c.report().KVRow(reportKeyWidth, "broker", "read-back skipped (no answer from the runner)")
		return nil
	}
	var list brokerList
	if err := json.Unmarshal(normalizeToList(raw), &list); err != nil {
		return fmt.Errorf("applied broker %q but could not read it back in namespace %q: %w\n"+
			"  Check it with `solace-util broker validate`", name, c.ns(), err)
	}
	if len(list.Items) == 0 {
		return fmt.Errorf("applied broker %q but it does not exist in namespace %q.\n"+
			"  The apply was accepted and the object is not there, which usually means an admission "+
			"webhook rejected or rewrote it, or the operator's CRD is installed but not yet established.\n"+
			"  Check the operator with `solace-util operator validate`", name, c.ns())
	}
	for _, item := range list.Items {
		if item.Metadata.Name == name {
			c.progress().OK("broker %q applied in namespace %q.", name, c.ns())
			return nil
		}
	}
	return fmt.Errorf("applied broker %q but the cluster returned a different object in namespace %q",
		name, c.ns())
}

// deletesClaims reports whether a removal deletes any data claim at all: only with purge,
// and never a custom volume mount's, so a purge whose every node mounts one deletes none
// and must not demand the permission to.
func (c *Cluster) deletesClaims(purge bool) bool {
	if !purge {
		return false
	}
	for _, role := range HARoles(c.Cfg) {
		if _, ok := c.Cfg.K8s.Storage.CustomMountFor(role); !ok {
			return true
		}
	}
	return false
}

// PreflightDeploy asks, before `broker deploy` writes anything, whether it may create what it
// writes: create on the broker resource, and create on Secrets when this env file
// builds one -- the same questions each step asks just before its own write, asked up front
// so a refusal lands before the FIRST write. Writes only: the read-back after the apply is
// not asked about (ConfirmBrokerApplied warns when it is refused). (The patch a re-deploy's
// apply sends over an existing object is not asked about, here or in the steps.) Without it, an identity bound to the
// built-in edit role but not to the broker resource -- which edit does not cover -- had its
// Secrets written and was then refused at the CR, leaving half a deployment behind. The
// namespace is not asked about here: whether creating one is needed at all is known only
// once it has been read (CreateNamespace).
func (c *Cluster) PreflightDeploy(ctx context.Context) error {
	probes := []rbac.Probe{{Verb: "create", Resource: brokerResource}}
	if len(ownedSecretNames(c.Cfg)) > 0 {
		probes = append(probes, rbac.Probe{Verb: "create", Resource: "secrets"})
	}
	return c.PreflightAll(ctx, probes...)
}

// PreflightRemoval asks, before `broker remove` deletes anything, for every permission the
// removal will use: delete on the broker CR, on the data claims when the purge really
// deletes one, and on the Secrets this env file owns. Each step still probes its own kinds;
// this is what makes a refusal land BEFORE the first delete instead of halfway through. A
// `delete secrets` refused once the CR -- and with --delete-data the data -- was already
// gone used to end the removal there, leaving the TLS private key and the admin password
// behind and a half-removed broker for the next run to make sense of. The namespace is not
// asked about: it is deleted, if at all, only once the removal has left it empty and that
// has been confirmed, and the namespace gate probes it then (removeNamespaceIfEmpty).
func (c *Cluster) PreflightRemoval(ctx context.Context, purge bool) error {
	probes := []rbac.Probe{{Verb: "delete", Resource: brokerResource}}
	if c.deletesClaims(purge) {
		probes = append(probes, rbac.Probe{Verb: "delete", Resource: "persistentvolumeclaims"})
	}
	if len(ownedSecretNames(c.Cfg)) > 0 {
		probes = append(probes, rbac.Probe{Verb: "delete", Resource: "secrets"})
	}
	return c.PreflightAll(ctx, probes...)
}

// DeleteBroker removes the broker CR (120:55) via `delete -f - --ignore-not-found`
// of the manifest's name-only form (render.BrokerRefs), so a repeat teardown is a no-op. When purge is set it
// then deletes the per-role data PVCs (data-<name>-pubsubplus-<role>-0; 120:65-69),
// one delete per role rather than aborting on the first failure -- an RBAC gap on
// one PVC must not leave the others behind. `--ignore-not-found` already absorbs
// the benign "already gone" case, so anything that still errors is real (an RBAC
// denial, a stuck finalizer): those are collected and reported, never swallowed,
// because a caller gating on this function's return must be able to trust a nil
// error to mean the data is actually gone.
//
// purge defaults to false at the call site (keep data by default), the deliberately
// safer inverse of legacy 120's purge-by-default. The confirm/flag logic lives in
// the CLI layer; here purge is just the decision already made.
func (c *Cluster) DeleteBroker(ctx context.Context, purge bool) error {
	// The claims are probed only when they will actually be deleted, so a removal
	// that keeps the data does not demand a permission it never uses.
	probes := []rbac.Probe{{Verb: "delete", Resource: brokerResource}}
	if c.deletesClaims(purge) {
		probes = append(probes, rbac.Probe{Verb: "delete", Resource: "persistentvolumeclaims"})
	}
	if err := c.PreflightAll(ctx, probes...); err != nil {
		return err
	}
	// By name alone (kubernetes.Manifest.Refs): a delete reads no other key of the env file,
	// so the whole resource is not rendered -- and a remove on the light load path cannot be
	// refused for a key it never uses.
	refs, err := render.BrokerRefs(c.Cfg)
	if err != nil {
		return err
	}
	c.logf("deleting broker %s in %s", c.Cfg.K8s.Name, c.ns())
	if err := c.deleteStdin(ctx, refs); err != nil {
		return err
	}
	if !purge {
		// Stated rather than left to be inferred: which of the two layers survived a
		// removal is the fact an operator most needs from this command's output.
		c.logf("PVCs kept -- the broker's persistent data survives (pass --delete-data to remove it)")
		return nil
	}
	var failed []string
	var errs []error
	var kept []string
	for _, role := range HARoles(c.Cfg) {
		// A custom volume mount names a claim the OPERATOR did not provision and this
		// tool did not create. It can point at a volume that predates this broker
		// entirely, and nothing here can tell the difference -- so --delete-data is a
		// no-op for that role, whatever else it deletes.
		//
		// Reported per role rather than silently skipped: someone who passed
		// --delete-data and got a surviving volume needs to know it survived, and why,
		// or they will assume the flag failed.
		if claim, ok := c.Cfg.K8s.Storage.CustomMountFor(role); ok {
			kept = append(kept, claim)
			c.progress().Info("PVC %s kept: a custom volume mount this tool did not create.", claim)
			continue
		}
		pvc := pvcName(c.Cfg, role)
		c.logf("deleting PVC %s", pvc)
		if err := c.kubectl(ctx, "delete", "pvc", pvc, "-n", c.ns(), "--ignore-not-found"); err != nil {
			// Logged per PVC as it happens, so the operator sees each failure even
			// though the loop keeps going to give every role a chance to delete.
			c.progress().Warn("could not delete PVC %s: %v", pvc, err)
			failed = append(failed, pvc)
			errs = append(errs, fmt.Errorf("%s: %w", pvc, err))
		}
	}
	if len(failed) > 0 {
		// errors.Join, not the last error alone: the roles can fail for DIFFERENT
		// reasons -- one on RBAC, another on a stuck finalizer -- and keeping only the
		// last one hid the first from both the message and errors.Is.
		return fmt.Errorf("PVCs not deleted: %s (persistent data survives; check RBAC or a stuck finalizer): %w",
			strings.Join(failed, ", "), errors.Join(errs...))
	}
	switch {
	case len(kept) > 0 && len(kept) == len(HARoles(c.Cfg)):
		c.logf("no PVC was deleted: every node uses a custom volume mount (%s). "+
			"Those volumes are yours -- remove them by hand if you mean to", strings.Join(kept, ", "))
	case len(kept) > 0:
		c.logf("PVCs deleted, except the custom volume mount(s) kept above: %s", strings.Join(kept, ", "))
	default:
		c.logf("PVCs deleted -- the broker's persistent data is gone")
	}
	return nil
}
