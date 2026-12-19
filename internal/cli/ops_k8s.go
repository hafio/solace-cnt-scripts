package cli

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/hafio/go-deploy-utility/confirm"
	"github.com/hafio/go-deploy-utility/exitcode"
	"github.com/hafio/go-deploy-utility/kube"
	"github.com/hafio/go-deploy-utility/kube/nsgate"
	"github.com/hafio/go-deploy-utility/runner"

	"solace/internal/broker"
	"solace/internal/config"
	"solace/internal/k8s"
)

// The k8s handlers wire the cobra tree to the two Kubernetes entry types: k8s.Cluster
// (operations that talk to the cluster/operator, over runner.Runner) and broker.Ops
// (config/verify operations against a running broker, over the kubectl Transport).
// A test installs runner.Echo through App.NewRunner, so every handler is exercisable
// without a cluster. Progress goes to stderr via step; rendered artifacts are the only
// stdout (emit).

// k8sCluster builds a Cluster over the app's runner/config, wiring stdout as the report
// sink. It wires no reader: the package asks two questions, through Confirm and ConfirmScope.
func k8sCluster(a *App) *k8s.Cluster {
	c := k8s.NewCluster(a.Runner, a.Cfg, a.lineSink(), a.stdout())
	// Same seam container.Manager carries. The downgrade is answered by --no-prompt on
	// `operator deploy`; widening the watch to every namespace is NOT -- it has its own
	// seam, which asks a terminal and nothing else, so no flag can approve it.
	c.Confirm = func(question string) (bool, error) { return confirmDowngrade(a, question) }
	c.ConfirmScope = func(question string) (bool, error) { return confirmScope(a, question) }
	c.Tally = a.tally
	return c
}

// k8sOps builds a broker.Ops over the kubectl-exec transport for config/verify steps.
func k8sOps(a *App) *broker.Ops {
	o := broker.New(k8s.NewTransport(a.Runner, a.Cfg), a.Cfg, lineSink())
	o.Tally = a.tally
	return o
}

// bg is the context for CLI-invoked operations. A plain background context matches the
// bash scripts' run-to-completion behavior; cancellation is a later concern.
func bg() context.Context { return context.Background() }

// today / nowStamp stamp certificate filenames and diagnostics archives, porting the
// `date +%F` / `date +%Y%m%d-%H%M%S` of 051/069.
func today() string    { return time.Now().Format("2006-01-02") }
func nowStamp() string { return time.Now().Format("20060102-150405") }

// lifecycle

// opK8sValidate / opK8sValidateBroker / opK8sValidateOperator are the three views of
// one report (k8s/checkreport.go). One builder behind all three is what makes the
// whole-file view provably equal to the two halves rather than a third thing that has to
// be kept in step with them.
//
// Every cluster-backed row is read from the cluster; the config echo is tagged [info] so
// it cannot be mistaken for something that was checked. A missing operator is a [warn],
// not a failure: validating a cluster before installing anything is a normal thing to do.
func opK8sValidate(a *App) error         { return k8sCluster(a).Validate(bg()) }
func opK8sValidateBroker(a *App) error   { return k8sCluster(a).ValidateBroker(bg()) }
func opK8sValidateOperator(a *App) error { return k8sCluster(a).ValidateOperator(bg()) }

// opK8sDeploy brings the broker up: the prerequisites first, then the CR.
//
// The prerequisites are folded in rather than being their own `prepare` verb, because
// both are idempotent -- `kubectl apply` of a Namespace and of a multi-doc Secret
// manifest -- so running them on every deploy costs nothing and removes a step an
// operator could forget. `deploy operator` stays separate: the operator is
// cluster-scoped and shared between brokers, so installing it is not this broker's
// business.
//
// This tool never labels nodes. The env file's placement labels are selectors the
// rendered CR carries, not labels stamped onto anyone's cluster.
func opK8sDeploy(a *App) error {
	c := k8sCluster(a)
	ctx := bg()
	// Before any change: with no admin Secret named, refuse the deploy that would pair an
	// earlier broker's password with a new random one (k8s/adminsecret.go).
	if err := c.AdminPasswordPreflight(ctx); err != nil {
		return err
	}
	// Before CreateSecrets rewrites the digest this compares against.
	certChanged, err := c.ServerCertChanged(ctx)
	if err != nil {
		return err
	}
	// Every write's permission before the first write, so a refusal cannot leave half a
	// deployment behind.
	if err := c.PreflightDeploy(ctx); err != nil {
		return err
	}
	if err := c.CreateNamespace(ctx); err != nil {
		return err
	}
	if err := c.CreateSecrets(ctx); err != nil {
		return err
	}
	if err := c.DeployBroker(ctx); err != nil {
		return err
	}
	// Fire and forget, but not fire and hope: `apply` exiting 0 does not prove the
	// resource exists -- an admission webhook can reject it, and a CRD that is present
	// but not yet established fails differently -- so the CR is read back before this
	// reports success. Readiness is deliberately NOT waited on; `broker status` is for
	// watching it come up.
	if err := c.ConfirmBrokerApplied(ctx); err != nil {
		return err
	}
	if !certChanged || !c.BrokerPodsExist(ctx) {
		return nil
	}
	return k8sRestartForCertificate(a, c)
}

// k8sRestartForCertificate finishes a deploy that renewed the server certificate of a
// running broker. The Secret is updated, but a pod reads it only when it starts, and a
// Secret's content is not part of the pod template -- so, unlike a CR change, nothing
// makes the operator roll the pods. The same consent a container deploy takes: --restart
// pre-approves, --no-prompt approves, otherwise it asks, and a non-interactive run without
// either leaves the broker running and says how to finish. The restart is broker restart's own
// rolling one.
//
// If the same deploy also changed the CR, the operator may already be rolling the pods
// with the new Secret mounted; declining is then the right answer.
func k8sRestartForCertificate(a *App, c *k8s.Cluster) error {
	what := k8sWhat(a, "broker "+a.Cfg.K8s.Name)
	if !a.restart && !confirmRestart(a, "Restart "+what+" now to serve the renewed server certificate?") {
		warn("the renewed server certificate is in Secret %s, but the running broker still presents the previous one.",
			a.Cfg.TLSServerSecretName())
		warn("re-run with --restart, run `broker restart`, or hot-swap it without a restart: `broker configure server-certs`.")
		return nil
	}
	return c.RestartRolling(bg())
}

// The namespace and secrets steps are no longer commands of their own: `broker deploy`
// applies both, idempotently, and `broker remove` removes them. `prepare` existed only
// because they were separate, and a prerequisite you can forget to run is a prerequisite
// that gets forgotten.

// configure steps
//
// There is deliberately no run-everything step. Each of these talks to a live broker over
// its CLI and they are not uniformly re-runnable, so the order that works on a fresh
// broker is documented on the `configure` command rather than baked into a command that
// would stop halfway through on its second run.
//
// Each leaf reads its direction pair (--apply/--remove, or --disable/--enable) through
// wantRemove/wantEnable, which is also where both-at-once becomes a usage error. The
// default direction is the one an operator wants nine times out of ten, so it needs no
// flag at all.

// opK8sConfigServerCerts loads, updates or removes the TLS server certificate.
//
// Apply is a hot-swap in two halves, and never restarts a pod. With a TLS Secret (named
// in kubernetes.secrets.tls.existing, or built from tls.cert/certKey --
// config.Config.TLSServerSecretName) the Secret is rewritten first: it is what a pod
// mounts when it next starts, so a restart keeps the new certificate. Then the
// certificate is loaded over the CLI into every node (--pod narrows), which is what the
// RUNNING broker serves -- a running pod does not re-read its Secret. A named Secret this
// env file supplies no files for fails at the first half, since there is nothing here to
// rebuild it or to load from.
//
// --remove is CLI-only and spans the same nodes the apply path does. It has no
// secret-managed form, and refuses rather than inventing one -- see the branch below.
func opK8sConfigServerCerts(a *App) error {
	remove, err := wantRemove(a)
	if err != nil {
		return err
	}
	if remove {
		// Secret-managed deployments have no CLI removal, and must not pretend to: the
		// operator mounts the TLS Secret and would reconcile the certificate
		// straight back, so the command would report success over a broker that still
		// presents it. Say where the certificate actually comes from instead.
		if name := a.Cfg.TLSServerSecretName(); name != "" {
			// Clearing the keys also ends this env file's ownership of a Secret it built, so
			// `broker remove` would no longer delete it: say so, or the advice leaves a
			// private key behind that also keeps the namespace from ever being offered.
			after := "the Secret is not this env file's, so it stays where it is managed"
			if a.Cfg.ManagesTLSSecret() {
				after = fmt.Sprintf("then delete the Secret by hand -- once the files are gone this env file no "+
					"longer owns it, so `broker remove` will not: kubectl delete secret %s -n %s", name, a.Cfg.K8s.Namespace)
			}
			return fmt.Errorf("the TLS server certificate comes from the Secret %q, which the operator "+
				"mounts -- removing it over the broker CLI would be undone at the next reconcile.\n"+
				"  To stop presenting it, clear kubernetes.secrets.tls.existing and tls.cert/tls.certKey (the CR's TLS "+
				"block goes with them) and redeploy; %s",
				name, after)
		}
		// The whole group, like the apply path: a certificate gone from one node and
		// still loaded on another is a half state nobody asked for. --pod still narrows.
		roles, err := podRoles(a, k8s.HARoles(a.Cfg))
		if err != nil {
			return err
		}
		if ok, err := confirmAction(a, "Remove the TLS server certificate from", "remove the TLS server certificate from",
			k8sWhat(a, "broker "+a.Cfg.K8s.Name)); err != nil || !ok {
			return declined(err)
		}
		return k8sOps(a).RemoveServerCerts(bg(), roles...)
	}
	roles, err := podRoles(a, k8s.HARoles(a.Cfg))
	if err != nil {
		return err
	}
	if a.Cfg.TLSServerSecretName() != "" {
		// Whether this env file supplies the files to rebuild it is UpdateServerCertSecret's
		// question, not this one's: being told the Secret is managed elsewhere beats being
		// asked for a certificate whose only use would be to overwrite someone else's.
		if err := k8sCluster(a).UpdateServerCertSecret(bg()); err != nil {
			return err
		}
	}
	return k8sOps(a).ServerCert(bg(), today(), roles...)
}

// opK8sConfigDomainCerts loads or removes the configured domain certificate authorities.
// --remove is implemented here, unlike its siblings, because
// `no ssl domain-certificate-authority` is a documented CLI form -- and, like every
// other removal in this tree, it asks before it acts.
//
// The directory walk (config.ResolveDomainCerts) runs here, at the op, rather
// than at Load: it is the first point where "the configured dirs must be
// readable" is actually true, so a deploy, generate or convert that never
// touches domain certificates does not fail on a machine that lacks the
// certificate directory. It runs for BOTH directions -- apply and --remove --
// so a directory-derived CA is not silently left on the broker by a removal
// that used to see only broker.domainCerts.files' explicit names.
func opK8sConfigDomainCerts(a *App) error {
	remove, err := wantRemove(a)
	if err != nil {
		return err
	}
	role, err := podRole(a)
	if err != nil {
		return err
	}
	certs, err := config.ResolveDomainCerts(a.Cfg.Broker.DomainCerts, nil)
	if err != nil {
		return err
	}
	if remove {
		if ok, err := confirmAction(a, "Remove", "remove",
			k8sWhat(a, "the configured domain CA certificates from broker "+a.Cfg.K8s.Name)); err != nil || !ok {
			return declined(err)
		}
		return k8sOps(a).RemoveDomainCerts(bg(), role, domainCANames(certs))
	}
	return k8sOps(a).DomainCerts(bg(), role, certs)
}

// opK8sConfigProductKeys applies or revokes the configured product keys. The roles
// default to primary and, in HA, backup -- never the monitor, which carries no message
// spool -- and BOTH directions use that same set: a key revoked on the primary and left
// on the backup is a licensing state that changes at the next failover.
func opK8sConfigProductKeys(a *App) error {
	remove, err := wantRemove(a)
	if err != nil {
		return err
	}
	roles, err := podRoles(a, k8s.ProductKeyRoles(a.Cfg))
	if err != nil {
		return err
	}
	if remove {
		if ok, err := confirmAction(a, "Revoke every configured product key from", "revoke the product keys from",
			k8sWhat(a, "broker "+a.Cfg.K8s.Name)); err != nil || !ok {
			return declined(err)
		}
		return k8sOps(a).RemoveProductKeys(bg(), a.Cfg.Broker.ProductKeys, roles...)
	}
	return k8sOps(a).ProductKeys(bg(), a.Cfg.Broker.ProductKeys, roles...)
}

// opK8sConfigDefaultVPN shuts the default message-VPN down, or starts it back up.
// One node: config-sync replicates it to the mates. Shutting it down stops every
// client connection using it, so that direction asks first, like every other
// disruptive `broker configure` leaf.
func opK8sConfigDefaultVPN(a *App) error {
	enable, err := wantEnable(a)
	if err != nil {
		return err
	}
	role, err := podRole(a)
	if err != nil {
		return err
	}
	if enable {
		return k8sOps(a).EnableDefaultVPN(bg(), role)
	}
	if ok, err := confirmAction(a, "Shut down", "shut down",
		k8sWhat(a, "the default message-VPN on broker "+a.Cfg.K8s.Name)); err != nil || !ok {
		return declined(err)
	}
	return k8sOps(a).DisableDefaultVPN(bg(), role)
}

// opK8sConfigDefaultUsers shuts the "default" client-username down in every VPN, or
// starts it back up. One node, for the same config-sync reason. Shutting it down
// blocks any client still relying on that username, so that direction asks first.
func opK8sConfigDefaultUsers(a *App) error {
	enable, err := wantEnable(a)
	if err != nil {
		return err
	}
	role, err := podRole(a)
	if err != nil {
		return err
	}
	if enable {
		return k8sOps(a).EnableDefaultUsers(bg(), role)
	}
	if ok, err := confirmAction(a, "Shut down", "shut down",
		k8sWhat(a, "the default client-username in every message-VPN on broker "+a.Cfg.K8s.Name)); err != nil || !ok {
		return declined(err)
	}
	return k8sOps(a).DisableDefaultUsers(bg(), role)
}

// opK8sConfigLeader asserts the config-sync leader from the PRIMARY pod, always: the pod is
// not a choice (--pod is refused on Kubernetes), and Ops.Leader refuses unless that pod
// reports Local Active. The backup and the monitor are never touched, and nothing here asks
// a question -- so --no-prompt, which the command takes on every platform, is ignored here.
func opK8sConfigLeader(a *App) error { return k8sOps(a).Leader(bg(), config.Primary) }

// `config apply additional-users` is gone, and so is the broker-CLI op behind it.
// admin.additionalUsers is applied declaratively now: k8s.AdditionalUsersSecret builds a
// Secret of its own and the CR names it in spec.extraEnvVarsSecret, so the users exist from
// the broker's first boot rather than being created afterwards by a command that was not
// re-runnable. There is nothing left to wire here.

// opK8sExportConfig captures the broker's configuration from the target pod.
//
// It takes a role rather than resolving one itself because it is wired through
// withPodRole: a capture reads one node, and on Kubernetes which node matters --
// config-sync makes the mates agree on VPN-level configuration but NOT on
// per-node settings, so a capture of the primary does not fully describe the
// backup.
func opK8sExportConfig(a *App, role config.Role) error {
	return runExport(a, k8sOps(a), role, nil)
}

// opK8sImportConfig applies a captured configuration to the target pod.
//
// Unlike opK8sExecCLI, which takes only a name from broker.cliScriptsDir, the
// path is used exactly as given. cliScriptsDir holds scripts an operator
// maintains; this file is an artifact export-config just wrote, so resolving it
// somewhere else would look for it where it is not.
func opK8sImportConfig(a *App, file string) error {
	role, err := podRole(a)
	if err != nil {
		return err
	}
	return runImport(a, k8sOps(a), role, file, nil)
}

// opK8sExecCLI uploads a Solace CLI script from broker.cliScriptsDir to the target pod
// and runs it there. The argument is a file NAME, never a path (resolveScriptPath). The
// interactive file-picker menu of the bash 059 is not ported.
func opK8sExecCLI(a *App, file string) error {
	role, localPath, err := resolveScript(a, file, "cli-script")
	if err != nil {
		return err
	}
	return k8sOps(a).ExecCLI(bg(), role, localPath)
}

// opK8sExecShell uploads a shell script from broker.cliScriptsDir to the target pod and
// runs it there with bash.
//
// It resolves its file exactly like opK8sExecCLI -- one folder, one rule, one helper --
// so an operator who keeps both kinds of script in one place does not have to remember
// which command treats the folder differently. What it runs is arbitrary code inside the
// broker container; the command's help says so, and says that the output is shown in full.
func opK8sExecShell(a *App, file string) error {
	role, localPath, err := resolveScript(a, file, "shell-script")
	if err != nil {
		return err
	}
	return k8sOps(a).ExecShellScript(bg(), role, localPath)
}

// resolveScript is what both Kubernetes script runners share: the pod --pod names, and
// the file resolveScriptPath finds in broker.cliScriptsDir. One definition, so the two
// runners cannot resolve the same argument to two different files.
func resolveScript(a *App, file, verb string) (config.Role, string, error) {
	role, err := podRole(a)
	if err != nil {
		return config.Primary, "", err
	}
	localPath, err := resolveScriptPath(a, file, verb)
	if err != nil {
		return config.Primary, "", err
	}
	return role, localPath, nil
}

// check / smoke steps

func opK8sVerifyRedundancy(a *App) error { return k8sOps(a).Redundancy(bg()) }

// opK8sVerifyDiagnostics gathers show-command output and a diagnostics bundle into the
// configured diagnostics dir -- from every broker node, or from the one --pod names.
//
// It registers --pod and ignored it: the flag narrowed nothing and every run gathered
// the whole group, which is the accepted-and-silently-dropped shape this tree refuses
// everywhere else. podRoles is the same narrowing the server-cert and product-key steps
// already take, and it announces what it narrowed.
func opK8sVerifyDiagnostics(a *App) error {
	opts, err := diagnosticsOptions(a)
	if err != nil {
		return err
	}
	roles, err := podRoles(a, k8s.HARoles(a.Cfg))
	if err != nil {
		return err
	}
	return k8sOps(a).Diagnostics(bg(), a.Cfg.Broker.HostDiagnosticDir, nowStamp(), opts, roles...)
}

func opK8sVerifyLogin(a *App, role config.Role) error {
	return k8sLogin(a, k8sOps(a), role)
}

// k8sLogin tests a SEMP login as the fixed k8s admin user. Login writes the outcome to
// stdout and reports ok=false (not an error) on a failed login, so the handler turns a
// failed login into a non-zero exit.
func k8sLogin(a *App, o *broker.Ops, role config.Role) error {
	pass, err := k8sAdminPassword(a)
	if err != nil {
		return err
	}
	ok, err := o.Login(bg(), role, config.AdminUser, pass)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("SEMP login failed on the %s node (see reason above)", role)
	}
	return nil
}

// k8sAdminPassword is the admin password a SEMP login sends: semp.adminPass when the env
// file carries it, and otherwise the one in the Secret the broker actually uses -- the
// referenced kubernetes.secrets.credentials.existing, or the operator's generated Secret -- read back on
// stdout, never argv. mateSEMPPassword (replication.go) is the same shape for a DR mate.
// An empty password is never sent: a login that fails for a reason in the config reads
// as a broker fault, and repeated failures count towards the broker's lockout. A
// semp.adminPassEnv whose variable this shell has not set (a light load leaves it empty)
// is read back the same way: the Secret is the one deploy built from it.
func k8sAdminPassword(a *App) (string, error) {
	if a.Cfg.SEMP.AdminPass != "" {
		return a.Cfg.SEMP.AdminPass, nil
	}
	return k8s.ReadAdminPassword(a.Runner, a.Cfg)
}

// day-2 ops

// opK8sStatusBroker reports on the broker. The two flags widen it along different
// axes and compose: --all trades this env file's one broker for every broker in the
// cluster, and --detail trades the running-artifact summary for the full
// description, load balancer included.
func opK8sStatusBroker(a *App, role config.Role) error {
	c := k8sCluster(a)
	ctx := bg()
	if a.all {
		return c.ClusterReport(ctx, a.detail)
	}
	if err := c.BrokerReport(ctx, a.detail); err != nil {
		return err
	}
	if !a.detail {
		return nil
	}
	// Scoped to one broker, --detail can afford to go further than the survey's
	// listing: the full description of the pod and the load balancer is what you
	// actually read when one broker is misbehaving.
	if err := c.DescribeBroker(ctx, role); err != nil {
		return err
	}
	return c.DescribeLB(ctx)
}

// opK8sStatusOperator reports the operator's controller state; --detail adds the
// full description of its Deployment.
func opK8sStatusOperator(a *App) error {
	c := k8sCluster(a)
	ctx := bg()
	if err := c.OperatorReport(ctx); err != nil {
		return err
	}
	if !a.detail {
		return nil
	}
	return c.OperatorDescribe(ctx)
}

func opK8sLogs(a *App, role config.Role) error {
	o, err := logOptions(a)
	if err != nil {
		return err
	}
	// --previous is kubernetes-only, so it is set here rather than in logOptions,
	// which builds only the options every platform shares.
	o.Previous = a.previous
	ctx, stop := followContext(a)
	defer stop()
	return endedByInterrupt(ctx, k8sCluster(a).Logs(ctx, role, o))
}

// opK8sCLI / opK8sShell hand the terminal to a session in the pod, so the session's
// own exit status is this tool's (exitcode.ChildExit). `broker perform cli-script` is
// deliberately NOT marked: it runs a script through the CLI and reports on the
// script, which is this tool's own judgement rather than a status to pass along.
func opK8sCLI(a *App, role config.Role) error {
	return exitcode.ChildExit(k8sCluster(a).CLI(bg(), role))
}

func opK8sShell(a *App, role config.Role) error {
	return exitcode.ChildExit(k8sCluster(a).Shell(bg(), role))
}

func opK8sCopyFrom(a *App, files []string) error {
	role, err := podRole(a)
	if err != nil {
		return err
	}
	return k8sCluster(a).CopyFrom(bg(), role, files)
}

func opK8sCopyInto(a *App, files []string) error {
	role, err := podRole(a)
	if err != nil {
		return err
	}
	return k8sCluster(a).CopyInto(bg(), role, files, a.destDir)
}

// opK8sStartBroker / opK8sStopBroker scale the broker statefulset(s) between 1 and
// 0. This is Kubernetes' version of stopping a deployed broker without deleting it:
// the StatefulSet, its PVCs and the CR all survive, which is exactly what
// `<runtime> stop` leaves behind on a container host.
func opK8sStartBroker(a *App) error { return k8sCluster(a).ReplicasStart(bg()) }
func opK8sStopBroker(a *App) error  { return k8sCluster(a).ReplicasStop(bg()) }

// opK8sRestart bounces broker pods for a manualPodRestart upgrade. Deleting a pod
// interrupts messaging on that node, so it takes the same confirmation a delete
// does: --no-prompt proceeds, an interactive session is asked, and a non-interactive
// one without it refuses rather than bouncing a production broker unattended.
func opK8sRestart(a *App, roleArg string) error {
	c := k8sCluster(a)
	if roleArg == "" {
		if ok, err := confirmAction(a, "Restart", "restart",
			k8sWhat(a, "every broker pod, one at a time (monitor, backup, primary),")); err != nil || !ok {
			return declined(err)
		}
		return c.RestartRolling(bg())
	}
	role, err := config.ParseRole(roleArg)
	if err != nil {
		return exitcode.AsUsage(err)
	}
	if ok, err := confirmAction(a, "Restart", "restart", k8sWhat(a, "the "+roleWord(role)+" broker pod")); err != nil || !ok {
		return declined(err)
	}
	return c.RestartPod(bg(), role)
}

// roleWord spells a role out for a prompt. It delegates to config.Role.Word, which is
// where the canonical spelling lives now that the env file keys on it too.
func roleWord(role config.Role) string { return role.Word() }

// operator lifecycle

// opK8sOperatorDeploy installs the operator; with a gen flag it prints the
// rendered bundle only. It backs both `operator deploy` and `prep operator`.
func opK8sOperatorDeploy(a *App) error {
	return k8sCluster(a).OperatorApply(bg())
}

// opK8sOperatorRemove releases THIS env file's claim on the operator.
//
// It may not remove anything at all. The operator is cluster-scoped and shared, so
// OperatorRelease first compares the namespaces it WATCHES against the ones this env file
// accounts for: covering all of them means the install is this env file's to delete, and
// covering only some means those namespaces come off the watch list and the operator stays
// up for the rest. An operator watching every namespace is kept with a warning, since
// "all except one" cannot be expressed.
//
// The layer question is the CRDs, whose deletion cascades to every PubSubPlusEventBroker
// in the cluster -- including brokers this env file has never heard of.
func opK8sOperatorRemove(a *App) error {
	if ok, err := confirmDelete(a, "the EventBroker operator in namespace "+
		k8s.OperatorNamespace(a.Cfg)+k8sContext(a)); err != nil || !ok {
		return declined(err)
	}
	c := k8sCluster(a)
	// The CRDs are the retained layer, gated exactly as `broker remove --delete-data`
	// gates the data: without --delete-crd they are kept and nothing is asked; with it,
	// confirmLayer wants an exact "yes" or --no-prompt: the flag raises the question
	// rather than answering it, for the one deletion that cascades to every
	// PubSubPlusEventBroker in the cluster. OperatorDelete refuses outright while any
	// broker exists, so a "yes" here is never honoured against a live broker.
	//
	// A broker still on the cluster fixes the answer, so the question is not asked
	// then: without the flag the CRDs are kept with a warning naming the brokers; with
	// it the request goes straight to OperatorDelete's refusal, which lists them --
	// prompting first would invite a "yes" this tool will not honour. A listing failure
	// is not fatal here and does not settle the answer, so the question is still asked --
	// but with --delete-crd it is said rather than swallowed: OperatorDelete probes the
	// same cluster-wide list and runs the cascade gate before it deletes anything, and an
	// identity that may not read it is refused there with the operator still installed.
	refs, listErr := c.BrokerCRs(bg())
	brokersExist := listErr == nil && len(refs) > 0
	deleteCRDs := false
	switch {
	case a.deleteLayer && brokersExist:
		deleteCRDs = true
	case a.deleteLayer:
		if listErr != nil {
			warn("could not list the broker resources across the cluster (%v); --delete-crd needs that list to "+
				"prove no broker would be cascade-deleted, so it is checked again before anything is removed", listErr)
		}
		var err error
		if deleteCRDs, err = confirmLayer(a, layerCRD); err != nil {
			return err
		}
	case brokersExist:
		warn("%d broker resource(s) still exist, so the operator CRDs are kept "+
			"(deleting them would cascade-delete every one): %s", len(refs), strings.Join(refs, ", "))
	}
	err := c.OperatorRelease(bg(), deleteCRDs)
	if deleteBounded(err) {
		return alreadyReported{err}
	}
	return err
}

// opK8sOperatorStart / opK8sOperatorStop scale the controller Deployment.
//
// Stopping it freezes reconciliation for EVERY namespace the operator watches, not just
// this broker's, and nothing else reports that -- so it confirms first, through the same
// gate a removal uses. Starting it is additive and does not.
func opK8sOperatorStart(a *App) error { return k8sCluster(a).OperatorScale(bg(), 1) }

func opK8sOperatorStop(a *App) error {
	if ok, err := confirmAction(a, "Stop", "stop", "the operator, freezing reconciliation for every broker "+
		"it watches"+k8sContext(a)); err != nil || !ok {
		return declined(err)
	}
	return k8sCluster(a).OperatorScale(bg(), 0)
}

func opK8sOperatorRestart(a *App) error { return k8sCluster(a).OperatorRestart(bg()) }
func opK8sOperatorLogs(a *App) error {
	o, err := logOptions(a)
	if err != nil {
		return err
	}
	ctx, stop := followContext(a)
	defer stop()
	return endedByInterrupt(ctx, k8sCluster(a).OperatorLogs(ctx, o))
}

// opK8sGenBroker / opK8sGenOperator print what deploy would apply and change nothing.
// Rendering is a command of its own rather than a flag on the command that would otherwise
// deploy: an artifact you meant to inspect and a cluster you meant to change should not be
// one typo apart.
// opK8sGenBroker renders the Secret manifests followed by the broker CR, joined as one
// multi-document stream in APPLY ORDER.
//
// ONE command, not a separate credential-bearing half. Split in two, the outputs would
// have to be applied in the right order by hand, and that ordering is the part that is
// easy to get wrong: the CR names Secrets that have to exist first. Emitting both in the
// order `broker deploy` applies them makes this output the artifact rather than a
// description of one.
//
// It therefore carries whichever of the admin password, the TLS private key and the
// registry credential this env file supplies, in base64 -- and none of them when it
// supplies none, since a Secret this tool only references, or one the operator
// generates, is not in the stream. That is what makes Kubernetes the only platform whose generate
// output is secret-bearing: a Secret manifest IS the artifact there, whereas a compose
// file or quadlet unit can only ever reference a secret the engine already holds.
func opK8sGenBroker(a *App) error {
	b, err := k8s.GenBroker(a.Cfg)
	if err != nil {
		return err
	}
	return emitOrWrite(a, b, "broker manifests")
}

// opK8sGenOperator renders the whole operator install stream -- namespace, image-pull
// secret when configured, then the bundle -- in the order OperatorApply applies it. The
// separate `generate secrets operator` is gone for the same reason its broker sibling is.
func opK8sGenOperator(a *App) error {
	b, err := k8s.GenOperator(a.Cfg)
	if err != nil {
		return err
	}
	return emitOrWrite(a, b, "operator install stream")
}

// remove

// opK8sRemoveBroker is the whole prompted teardown: the broker, its secrets, optionally
// its persistent data, and -- only if nothing else is left in it -- its namespace.
//
// The ORDER matters twice over. The CR goes before the PVCs because
// kubernetes.io/pvc-protection holds a claim while a pod still mounts it, so a PVC queued
// ahead of its workload waits forever. And the namespace question comes last, after
// everything this env file owns is gone, because that is the only point at which "is
// anything else in here?" has a meaningful answer.
//
// Keeping the data is what keeps the namespace: retained PVCs are occupancy, so a removal
// that keeps the data cannot then cascade it away by deleting the namespace. That hazard
// is structural rather than documented.
func opK8sRemoveBroker(a *App) error {
	// Said BEFORE the question, while keeping the data can still be paired with keeping
	// the password it needs.
	if a.Cfg.AdminSecretName() == "" {
		warnWhereTheAdminPasswordIs(a)
	}
	if ok, err := confirmDelete(a, k8sWhat(a, "broker "+a.Cfg.K8s.Name)); err != nil || !ok {
		return declined(err)
	}
	c := k8sCluster(a)
	ctx := bg()
	// The layer question is asked once, before any of the work, so a removal cannot get
	// halfway through and then stop to ask something -- and every permission the removal
	// will use is asked about next, so it cannot get halfway through and then be refused.
	purge, err := confirmLayer(a, layerData)
	if err != nil {
		return err
	}
	if err := c.PreflightRemoval(ctx, purge); err != nil {
		return err
	}
	if err := c.DeleteBroker(ctx, purge); err != nil {
		return removeStopped(a, err)
	}
	if err := c.DeleteSecrets(ctx); err != nil {
		return removeStopped(a, err)
	}
	return removeNamespaceIfEmpty(a, c)
}

// deleteBounded reports whether err is a delete that ran out its bound (runner.ErrTimedOut),
// and says what that means when it is: kubectl stopped waiting, the deletion was asked for and
// goes on in the cluster, and a second remove finishes the job.
func deleteBounded(err error) bool {
	if !errors.Is(err, runner.ErrTimedOut) {
		return false
	}
	progress().Fail("the deletion was asked for and goes on in the cluster: kubectl stopped waiting after %ds\n"+
		"run remove again to see whether it has finished", int(kube.DefaultDeleteTimeout.Seconds()))
	return true
}

// removeStopped is the end of a broker remove that stopped on err. A delete that reached its
// bound also keeps the namespace, with a warning, since a delete is still in progress in it;
// the remove fails either way and nothing after the delete is run.
func removeStopped(a *App, err error) error {
	if deleteBounded(err) {
		warn("namespace %q kept: a delete was still in progress", a.Cfg.K8s.Namespace)
		return alreadyReported{err}
	}
	return err
}

// warnWhereTheAdminPasswordIs says where the broker's admin password is when this env file
// names no admin Secret, because `broker remove` keeps the data and a later deploy onto it
// needs the password it was first deployed with. The live CR decides which case it is:
// one that still names an admin Secret -- the env file dropped it since -- keeps that
// Secret, which this removal leaves in place; otherwise the password is only in the
// operator's generated Secret, which goes with the broker. A CR that cannot be read gets
// the second, more cautious, warning. The command shown is this env file's own cluster CLI,
// so the context or kubeconfig file of the kubernetes block reaches the same cluster.
func warnWhereTheAdminPasswordIs(a *App) {
	cli := clusterCLILine(a.Cfg)
	name, ns, gen := a.Cfg.K8s.Name, a.Cfg.K8s.Namespace, a.Cfg.OperatorAdminSecretName()
	if live, found, err := k8sCluster(a).LiveAdminSecret(bg()); err == nil && found && live != "" && live != gen {
		warn("broker %s's CR keeps its admin password in the Secret %s, which this env file does not name. "+
			"broker remove leaves that Secret in place; to deploy onto the kept data later, set "+
			"kubernetes.secrets.credentials.existing: %s (or semp.adminPass to its password)", name, live, live)
		return
	}
	warn("broker %s's admin password is only in %s, which the Solace operator generated and deletes with the "+
		"broker. If you keep the data, copy the password first and set semp.adminPass to it -- a later deploy onto "+
		"that data needs it. This prints it base64-encoded: %s get secret %s -n %s "+
		"-o jsonpath='{.data.username_admin_password}'", name, gen, cli, gen, ns)
}

// removeNamespaceIfEmpty offers the namespace for deletion ONLY when nothing of anyone
// else's is in it, and never deletes one Kubernetes owns. It never fails the removal that
// ran it: by now everything this env file owns is gone, and every way out of the gate short
// of a confirmed delete keeps the namespace with a warning.
//
// Deleting a namespace cascades to everything inside, including whatever another team put
// there, and this tool very often did not create it -- so the namespace is not in the
// removal's delete set at all. The gate is the shared one (kube/nsgate), in its order:
//
//  1. the protected namespaces are never touched;
//  2. nsgate.Decide reads the two flags and the terminal and, before anything is read or
//     probed, keeps the namespace when nobody can say yes: --no-prompt alone keeps it,
//     and so does a run with no terminal; both flags (--no-prompt --delete-namespace)
//     delete it without asking, and a terminal asks;
//  3. the namespace is listed, and what is left is judged: the broker CR and what it owns
//     (its StatefulSets, Pods and Services by ownerReference, and the Secrets this env
//     file built), what is being deleted, and what Kubernetes puts in every namespace are
//     discounted; anything else -- retained data PVCs, a second broker's objects -- is
//     listed and the namespace kept, on every path including both flags, since a warning
//     an operator can act on beats a prompt whose yes would destroy someone else's work;
//  4. `delete namespaces` is probed BEFORE the question, so nobody is asked and then refused;
//  5. the questions, when Decide said to ask: a yes, then the namespace's name typed in
//     full; a decline, a wrong name or a failed prompt keeps the namespace;
//  6. the delete, whose failure is a warning too -- but one that ran out its bound fails the
//     remove, since the deletion goes on in the cluster.
//
// A check that cannot run keeps the namespace. That direction is the safety property: a
// namespace wrongly reported empty gets cascade-deleted, while one wrongly reported
// occupied merely stays.
//
// The one thing it returns is a namespace delete that reached its bound: the deletion goes on
// in the cluster, so the remove fails and says so (deleteBounded).
func removeNamespaceIfEmpty(a *App, c *k8s.Cluster) error {
	ns := a.Cfg.K8s.Namespace
	if nsgate.Protected(ns) {
		warn("namespace %q is a Kubernetes namespace and is never removed by this tool", ns)
		return nil
	}
	action, why := nsgate.Decide(nsgate.Facts{Terminal: a.prompter().Terminal(), NoPrompt: a.noPrompt,
		DeleteNamespace: a.delNS})
	if action == nsgate.Keep {
		warn("namespace %q kept: %s", ns, why)
		return nil
	}
	occupants, answered, err := c.NamespaceOccupants(bg())
	if err != nil {
		warn("%v", err)
		return nil
	}
	if !answered {
		warn("namespace %q kept: what is in it could not be read", ns)
		return nil
	}
	if len(occupants) > 0 {
		c.ReportNamespaceOccupied(occupants)
		return nil
	}
	if err := c.PreflightAll(bg(), nsgate.DeleteProbeFor(ns)); err != nil {
		warn("namespace %q kept: %v", ns, err)
		return nil
	}
	if action == nsgate.Ask {
		ok, err := askDeleteNamespace(a, ns)
		if err != nil {
			warn("namespace %q kept: %v", ns, err)
			return nil
		}
		if !ok {
			warn("namespace %q kept: the removal was not confirmed", ns)
			return nil
		}
	}
	if err := c.DeleteNamespace(bg()); err != nil {
		if deleteBounded(err) {
			return alreadyReported{err}
		}
		warn("namespace %q kept: could not delete it: %v", ns, err)
	}
	return nil
}

// askDeleteNamespace is the two questions of the namespace gate: a yes, then the name of
// the namespace typed in full. Every way out that keeps the namespace says so with one [warn]
// line (removeNamespaceIfEmpty), a "no" and a name that does not match alike. The way out of the first, which a no-terminal run never
// reaches because Decide keeps the namespace first, is the two flags.
func askDeleteNamespace(a *App, ns string) (bool, error) {
	p := a.prompter()
	yes, err := p.Confirm("Delete the now-empty namespace "+ns+k8sContext(a)+"? [y/N] ", confirm.Lenient,
		false, "the namespace removal", "pass --"+confirm.NoPromptName+" --"+nsgate.DeleteNamespaceName)
	if err != nil || !yes {
		return false, err
	}
	matched, answered, err := p.AskName("This deletes everything in it. Type the namespace name ("+ns+
		") to confirm, anything else keeps it: ", ns)
	switch {
	case err != nil:
		return false, err
	case !answered:
		return false, confirm.Unanswered()
	case !matched:
		return false, fmt.Errorf("the name typed is not %q", ns)
	}
	return true, nil
}

// k8sWhat labels a destructive Kubernetes target the way containerWhat labels a
// container one: the object, then WHERE it is.
//
// Both facts matter, for different reasons. The namespace is in the env file but not in
// the prompt, so an operator with several env files open had nothing to check the
// question against. The context is not in the env file AT ALL -- the kubeconfig's current
// context decides which cluster every call lands in, so a file that says "dev" against a
// context that has drifted to prod reads identically. It is appended only when known
// (announceKubeContext resolved one), because a prompt that says "context " with nothing
// after it is worse than one that does not mention it.
func k8sWhat(a *App, object string) string {
	return fmt.Sprintf("%s in namespace %s%s", object, a.Cfg.K8s.Namespace, k8sContext(a))
}

// k8sContext is the trailing "(context X)" clause on its own, for the prompts that name
// their own location -- the namespace question says which namespace goes as part of its
// sentence, and the operator prompts are in the OPERATOR's namespace rather than the
// broker's. Appending k8sWhat's namespace to any of those would state a second, wrong or
// duplicate location.
func k8sContext(a *App) string {
	if a.kubeContext == "" {
		return ""
	}
	// %q: the context name came out of kubectl, not the env file, and this lands in
	// a confirmation prompt.
	return fmt.Sprintf(" (context %q)", a.kubeContext)
}

// domainCANames returns the CA names from an already-resolved certificate set
// (config.ResolveDomainCerts, shared by the apply and --remove directions so
// neither sees a different set of names than the other); RemoveDomainCerts
// sorts and validates them.
func domainCANames(certs []config.DomainCert) []string {
	names := make([]string, 0, len(certs))
	for _, c := range certs {
		names = append(names, c.Name)
	}
	return names
}

// podRole resolves --pod to a single role, defaulting to the Primary when unset.
// config.ParseRole owns that default, so the empty string means primary everywhere a role
// is read -- except `broker restart`, which reads a.pod raw because empty there means
// "every pod, rolling".
func podRole(a *App) (config.Role, error) {
	role, err := config.ParseRole(a.pod)
	return role, exitcode.AsUsage(err)
}

// podRoles resolves --pod against the role set an operation would use by default.
//
// Unset --pod keeps the default set, which is what makes the fixed sets meaningful: a
// server certificate belongs on every node, product keys on primary and backup but never
// the monitor. Narrowing a set of more than one is warned about, because a partly-licensed
// or partly-certified redundancy group is almost always a mistake rather than a plan.
func podRoles(a *App, defaults []config.Role) ([]config.Role, error) {
	if a.pod == "" {
		return defaults, nil
	}
	role, err := podRole(a)
	if err != nil {
		return nil, err
	}
	if len(defaults) > 1 {
		warn("--pod %s narrows this to 1 of %d node(s) that would otherwise be covered",
			role, len(defaults))
	}
	return []config.Role{role}, nil
}

// The `deploy all` / `remove all` orchestration is gone with the third noun. `broker
// deploy` and `broker remove` now carry the whole per-broker lifecycle themselves, and the
// operator has its own noun -- so there is no longer a command whose job was to sequence
// two others, and no ambiguity about which of the three a given run touched.
