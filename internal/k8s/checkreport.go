package k8s

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/hafio/go-deploy-utility/envblock"
	"github.com/hafio/go-deploy-utility/kube/rbac"

	"solace/internal/config"
	"solace/internal/output"
)

// This file is `validate` on Kubernetes: the grouped, tagged report an operator reads
// before deploying, in three views (whole file, broker half, operator half).
//
// The tag on each row is the point. Most of a check report is the env file read
// back -- useful, but not evidence of anything -- while a handful of rows cost a
// cluster round-trip and actually prove something. Rendering both the same way
// invited reading the whole report as "validated", when most of it was never
// checked at all. So:
//
//	[INFO]  echoed from the env file. Not checked.
//	[ OK ]  checked against the cluster, and good.
//	[FAIL]  checked, and it will stop a deploy.
//	[WARN]  checked, and worth knowing before you deploy.
//	[SKIP]  not checked, and the report says so rather than implying a pass.
//
// The second decision here: every check runs before any of them reports a
// failure, so one run tells you everything that is wrong. The old flow returned
// at the first failure, which meant fixing an unreachable cluster only to
// discover the StorageClass was wrong too.

// checkKeyWidth is the key column shared by every section of the check report. A
// constant rather than a computed width because the sections are built by
// different methods and must line up with each other.
const checkKeyWidth = 17

// checkRow is one report row: a verdict, a key, and a value.
type checkRow struct {
	Level output.Level
	Key   string
	Value string
}

// info/ok/fail/warn/skipped build a row at each level. They exist so the section
// builders below read as data rather than as a wall of struct literals.
func info(key, format string, a ...any) checkRow {
	return checkRow{output.LevelInfo, key, fmt.Sprintf(format, a...)}
}
func okRow(key, format string, a ...any) checkRow {
	return checkRow{output.LevelOK, key, fmt.Sprintf(format, a...)}
}
func failRow(key, format string, a ...any) checkRow {
	return checkRow{output.LevelFail, key, fmt.Sprintf(format, a...)}
}
func warnRow(key, format string, a ...any) checkRow {
	return checkRow{output.LevelWarn, key, fmt.Sprintf(format, a...)}
}
func skipRow(key, format string, a ...any) checkRow {
	return checkRow{output.LevelSkip, key, fmt.Sprintf(format, a...)}
}

// checkReport accumulates the rows of each section, so the verification steps can
// contribute to whichever section they belong in and the whole thing renders in a
// fixed order at the end.
type checkReport struct {
	config      []checkRow
	deployment  []checkRow
	operator    []checkRow
	broker      []checkRow
	credentials []checkRow
	placement   []checkRow

	// install is the operator-install verdict (operatorInstallRow), the one row every
	// view shows. setInstall puts it in the Operator section, and `broker validate`, which
	// renders no Operator section, closes its Deployment section with this copy instead --
	// so each view carries it exactly once.
	install *checkRow
}

// setInstall records the operator-install verdict: in the Operator section, and as the
// copy `broker validate` shows (sections).
func (rep *checkReport) setInstall(row checkRow) {
	rep.operator = append(rep.operator, row)
	rep.install = &row
}

// validateScope selects which halves of the report render.
//
// There is ONE report builder and three views of it, rather than three builders. That is
// what makes `validate` provably equal to `broker validate` plus `operator validate`: the
// rows cannot drift between the scoped commands and the whole-file one, because there is
// only one set of them. A single env file describes both nouns, so the whole-file view is
// the one to run; the scoped views exist for when only half is interesting.
type validateScope int

const (
	scopeAll      validateScope = iota // both halves -- top-level `validate`
	scopeBroker                        // `broker validate`
	scopeOperator                      // `operator validate`
)

// wantsBroker and wantsOperator say which sections a scope renders. The operator-install
// verdict (is an `operator deploy` needed before this broker can be reconciled?) belongs
// to both halves -- it is a fact about the operator and a precondition for deploying the
// broker -- so sections() gives it to whichever half renders, once.
func (s validateScope) wantsBroker() bool   { return s != scopeOperator }
func (s validateScope) wantsOperator() bool { return s != scopeBroker }

// sections returns the report's sections in the order an operator reads them, filtered to
// the scope: what is being deployed and whether the cluster will take it, then the
// operator it depends on, then the broker's own shape, then credentials, then placement.
func (rep *checkReport) sections(scope validateScope) []struct {
	title string
	rows  []checkRow
} {
	type section = struct {
		title string
		rows  []checkRow
	}
	var out []section
	if scope.wantsBroker() {
		deployment := rep.deployment
		if !scope.wantsOperator() && rep.install != nil {
			deployment = append(append([]checkRow{}, rep.deployment...), *rep.install)
		}
		out = append(out, section{"Config", rep.config}, section{"Deployment", deployment})
	}
	if scope.wantsOperator() {
		out = append(out, section{"Operator", rep.operator})
	}
	if scope.wantsBroker() {
		out = append(out,
			section{"Broker", rep.broker},
			section{"Credentials", rep.credentials},
			section{"Placement", rep.placement})
	}
	return out
}

// failed counts the rows that will stop a deploy, within the scope being rendered. A
// failure in a section this view does not show must not fail this view: `operator
// validate` is not the place a bad StorageClass is reported.
func (rep *checkReport) failed(scope validateScope) int {
	n := 0
	for _, section := range rep.sections(scope) {
		for _, row := range section.rows {
			if row.Level == output.LevelFail {
				n++
			}
		}
	}
	return n
}

// render writes the scope's sections, each with the shared key width so the halves line
// up with each other when both are shown.
func (rep *checkReport) render(r *output.Sink, scope validateScope) {
	for _, section := range rep.sections(scope) {
		if len(section.rows) == 0 {
			continue
		}
		r.Section(section.title)
		for _, row := range section.rows {
			r.KVRowAt(row.Level, checkKeyWidth, row.Key, row.Value)
		}
		r.Line("")
	}
}

// Validate is the whole-env-file report behind the top-level `validate`. A single env file
// describes both the broker and the operator, so this is the view to run.
func (c *Cluster) Validate(ctx context.Context) error {
	return c.validate(ctx, scopeAll)
}

// ValidateBroker is `broker validate`: everything about this broker, plus the
// operator-install verdict -- whether the running operator covers its namespace is a
// precondition for deploying it.
func (c *Cluster) ValidateBroker(ctx context.Context) error {
	return c.validate(ctx, scopeBroker)
}

// ValidateOperator is `operator validate`: the operator's install state -- the verdict,
// read off the running operator's WATCH_NAMESPACE against this env file's broker
// namespace -- its version and its configured watch scope.
func (c *Cluster) ValidateOperator(ctx context.Context) error {
	return c.validate(ctx, scopeOperator)
}

// validate builds the whole report and renders the requested view. It confirms the env
// file was accepted and shows what it resolved to (the ports included), echoes the rest of
// the config, probes what needs a cluster, and returns an error naming how many checks
// failed -- after reporting all of them, so one run tells you everything that is wrong.
func (c *Cluster) validate(ctx context.Context, scope validateScope) error {
	rep := &checkReport{}
	c.validationRows(rep)
	c.configRows(rep)

	if c.isEcho() {
		// A preview still ISSUES the reads, so the Echo runner records the argv --
		// that is what makes the whole command tree assertable without a cluster.
		// What it cannot do is decode an answer, so each cluster-backed row says
		// it was skipped rather than being quietly omitted.
		_ = c.Reachable(ctx)
		if scope.wantsBroker() {
			_ = c.Preflight(ctx, "create", brokerResource)
			_, _ = c.resolveStorageClass(ctx)
		}
		rep.deployment = append(rep.deployment,
			skipRow("api server", "skipped (preview)"),
			skipRow("permission", "skipped (preview)"))
		rep.setInstall(skipRow(installKey, "skipped (preview)"))
		rep.broker = append(rep.broker, skipRow("storage class", "skipped (preview)"))
		rep.render(c.report(), scope)
		return nil
	}

	c.verifyRows(ctx, rep, scope)
	rep.render(c.report(), scope)

	if n := rep.failed(scope); n > 0 {
		return fmt.Errorf("%d check(s) failed; the rows tagged [FAIL] above say what to fix", n)
	}
	return nil
}

// validationRows is the one section that is NOT an echo: config.Load already ran
// Validate over the whole env file before this command's report could even start
// building, so a malformed kubernetes.service.ports entry (or any other invalid field)
// would have failed loudly right there, before this report ever runs. These rows
// say so plainly instead of leaving an operator to infer it, and report what
// Validate actually leaves resolved: the Service ports as the CR will carry them -- or,
// when the env file left it unset, that the CR carries none and the operator's own
// default applies. That is real,
// already-checked information -- not merely echoed -- so unlike configRows below
// these are [ OK ], and deliberately can never be [FAIL]: `check deploy` is
// read-only and must not fail just for having ports to show.
func (c *Cluster) validationRows(rep *checkReport) {
	rep.config = append(rep.config,
		okRow("env file", "accepted -- an invalid field would have stopped this command before this report could run"))
	rep.config = append(rep.config, portRows(c.Cfg.K8s.Service.Ports)...)
}

// portsPerRow groups the ports row into fixed-width chunks rather than one row
// per port. A full kubernetes.service.ports list runs to 17 entries or more; one row
// each would make this section alone longer than every other section in the
// report combined, and one unwrapped line would run far past what every other
// row in this report reads as (KVRowAt's tag plus the checkKeyWidth key column
// already costs 27 columns before the value even starts). Four
// "name=port" pairs (~18 characters apiece with the ", " separator) keeps each
// wrapped line under 100 columns, matching the width the rest of the report
// settles at, while still fitting 17 onto five lines instead of seventeen.
const portsPerRow = 4

// portRows renders ports as a leading count row plus its pairs wrapped across
// as many continuation rows as it takes, each entry as portEntry spells it.
//
// An empty list says the operator's default applies, never "none": the CR then
// carries no spec.service.ports and the installed CRD fills its own list in. No count
// is given, since which list that is belongs to the operator version, not this file.
func portRows(sps []envblock.ServicePort) []checkRow {
	if len(sps) == 0 {
		return []checkRow{okRow("ports", "not set -- the CR omits them and the operator's default applies")}
	}
	ports := make([]string, len(sps))
	for i, sp := range sps {
		ports[i] = portEntry(sp)
	}
	rows := make([]checkRow, 0, len(ports)/portsPerRow+1)
	for i := 0; i < len(ports); i += portsPerRow {
		end := i + portsPerRow
		if end > len(ports) {
			end = len(ports)
		}
		key := ""
		if i == 0 {
			key = fmt.Sprintf("ports (%d)", len(ports))
		}
		rows = append(rows, okRow(key, "%s", strings.Join(ports[i:end], ", ")))
	}
	return rows
}

// portEntry spells one Service port as name=containerPort, then :servicePort when the
// Service's port differs from the container's (targetPort), then /protocol when the env
// file states one -- the numbers the broker CR carries, in the compact form one row of the
// report has room for.
func portEntry(sp envblock.ServicePort) string {
	target := sp.TargetPort
	if target == 0 {
		target = sp.Port
	}
	s := sp.Name + "=" + strconv.Itoa(target)
	if sp.Port != target {
		s += ":" + strconv.Itoa(sp.Port)
	}
	if sp.Protocol != "" {
		s += "/" + sp.Protocol
	}
	return s
}

// clusterCmdText is the cluster command line the env file makes, for the report: the
// program (kubectl when kubernetes.cli is empty), then the context file and the context when
// set, and the client's sentence when the program is not the standard one. The client has
// checked the keys at load; a refusal, which is not expected here, is shown as one.
func clusterCmdText(cfg *config.Config) string {
	kc := cfg.KubeConfig()
	if err := kc.Check(); err != nil {
		return "(refused: " + err.Error() + ")"
	}
	line := orValue(kc.CLI, "kubectl")
	if kc.ContextFile != "" {
		line += " --kubeconfig " + kc.ContextFile
	}
	if kc.Context != "" {
		line += " --context " + kc.Context
	}
	if n := kc.Notice(); n != "" {
		line += " (" + n + ")"
	}
	return line
}

// configRows is everything readable from the env file alone. Every row is [INFO]:
// it is what you asked for, not proof of anything.
func (c *Cluster) configRows(rep *checkReport) {
	cfg := c.Cfg

	mode := "standalone (single broker)"
	if cfg.RedundancyEnabled() {
		mode = "HA redundancy group (primary + backup + monitor)"
	}
	rep.deployment = append(rep.deployment,
		info("namespace", "%s", cfg.K8s.Namespace),
		info("name", "%s", cfg.K8s.Name),
		info("image", "%s", cfg.Image.Ref()),
		// The NAME shown is the derived one when image.user and image.pass are present,
		// so this reports the Secret that will actually exist, not merely what the env
		// file spelled out.
		info("image pull", "secret=%s creds=%s",
			orNone(cfg.ImagePullSecretName()), setOrNone(cfg.ManagesImagePullSecret())),
		info("redundancy", "%s", mode),
		info("cluster cmd", "%s", clusterCmdText(cfg)),
	)

	rep.operator = append(rep.operator,
		info("image", "%s", operatorImage(cfg)),
		info("cpu", "%s", orNone(cfg.K8s.Operator.Resources.CPU)),
		info("mem", "%s", orNone(cfg.K8s.Operator.Resources.Memory)),
		// What THIS env file asks for, which is not necessarily what is running: the
		// operator is shared, so a deploy applies the union of this list and the
		// installed one. operatorInstallRow reports what the cluster actually says.
		//
		// An empty list does not mean "the broker namespace" -- it means every
		// namespace in the cluster, the widest scope the operator has and the one
		// least likely to be chosen on purpose.
		info("watch scope (env)", "%s", orValue(watchNamespace(cfg),
			"(empty -- the operator would watch ALL namespaces)")),
	)

	rep.broker = append(rep.broker,
		info("update strategy", "%s", orNone(cfg.K8s.UpdateStrategy)),
		info("scaling tier", "%d connections", cfg.Scaling.MaxConnections),
		// Resources.Memory, not Storage.MsgNodeSize: the first is the container's memory
		// limit (rendered as the CR's messagingNodeMemory), the second is the size
		// of its data volume. They are different numbers with similar names, and
		// reporting the disk size as "mem" is exactly the confusion this row exists
		// to prevent.
		info("cpu", "%s", orNone(cfg.Scaling.CPU)),
		info("mem", "%s", orNone(cfg.K8s.Resources.Memory)),
		info("message storage", "%s", orNone(cfg.K8s.Storage.MsgNodeSize)),
		info("monitor storage", "%s", orNone(cfg.K8s.Storage.MonNodeSize)),
	)
	rep.broker = append(rep.broker, storageInfoRows(cfg)...)

	// user= is the literal "admin": the operator reads the fixed
	// username_admin_password key out of the credentials Secret, so that is the
	// broker's admin user whatever an env file says.
	rep.credentials = append(rep.credentials,
		info("admin user", "admin"),
		adminSecretRow(cfg),
		info("passwords", "admin=%s monitor=%s", adminPassState(cfg), monitorPassState(cfg)),
		additionalUsersRow(cfg),
	)
	// The pre-shared key is optional here and mandatory on containers, so an empty one
	// is a legitimate deployment rather than a gap -- but which of the two keys the
	// group will end up using is not visible anywhere else, since neither the CR nor
	// the Secret is written until deploy. Standalone has no group, so no row.
	if cfg.RedundancyEnabled() {
		rep.credentials = append(rep.credentials, pskRow(cfg))
	}
	if name := cfg.TLSServerSecretName(); name != "" {
		// Naming the Secret and supplying the files it is built from are separate
		// decisions, and the row has to say which one this env file made: otherwise
		// "tls secret: solace-tls-secret" reads as "this tool will create it" in the
		// case where it will not, and a missing Secret is only discovered by the
		// operator failing to mount it.
		// The derived name is otherwise invisible until something mounts it.
		origin := "built from tls.cert/tls.certKey; name derived from kubernetes.name"
		if !cfg.ManagesTLSSecret() {
			origin = "must already exist -- this env file supplies no cert/key"
		}
		rep.credentials = append(rep.credentials,
			info("tls secret", "%s (%s)", name, origin),
			info("tls files", "cert=%s key=%s cas=%d",
				orNone(cfg.TLS.Cert), setOrMissing(cfg.TLS.CertKey), len(cfg.TLS.CAs)))
		if cfg.TLS.CertPassphrase != "" || cfg.TLS.CertPassphraseEnv != "" {
			// The CRD's spec.tls carries only serverTlsConfigSecret, certFilename,
			// certKeyFilename and enabled -- there is no passphrase field and no Secret
			// key the operator reads one from. An encrypted key therefore cannot be used
			// on this platform, and saying nothing would leave that to be discovered by
			// a broker that will not start.
			rep.credentials = append(rep.credentials, warnRow("tls passphrase",
				"set, but NOT applied on kubernetes -- the CRD has no passphrase field; "+
					"supply an unencrypted key, or decrypt it into the Secret yourself"))
		}
	} else {
		rep.credentials = append(rep.credentials, info("tls", "(not configured)"))
	}

	p := cfg.K8s.Placement
	rep.placement = append(rep.placement,
		info("service", "type=%s ip=%s pool=%s", orNone(cfg.K8s.Service.Type),
			orNone(cfg.K8s.Service.LoadBalancer.IP), orNone(cfg.K8s.Service.LoadBalancer.IPPool)),
		info("node labels", "p=%d b=%d m=%d",
			len(p.LabelsPrimary), len(p.LabelsBackup), len(p.LabelsMonitor)),
		info("anti-affinity", "%d namespace(s)", len(p.AntiAffinityNS)),
	)
}

// verifyRows runs the checks that need a cluster. Reachability comes first: with
// no API server every other probe would fail for the same reason, and three
// identical failures are less useful than one plus three honest skips.
//
// Only the checks the scope renders are made. `operator validate` shows neither the
// broker's permission row nor its StorageClass, so it does not ask for them: an identity
// managing only the operator would otherwise trip reads it cannot make -- StorageClasses
// are cluster-scoped -- and see kubectl's refusals for rows it was never shown.
func (c *Cluster) verifyRows(ctx context.Context, rep *checkReport, scope validateScope) {
	if err := c.Reachable(ctx); err != nil {
		rep.deployment = append(rep.deployment, failRow("api server", "%v", err))
		const why = "skipped (cluster unreachable)"
		rep.deployment = append(rep.deployment, skipRow("permission", why))
		rep.setInstall(skipRow(installKey, why))
		rep.broker = append(rep.broker, skipRow("storage class", why))
		return
	}
	rep.deployment = append(rep.deployment, okRow("api server", "reachable"))

	if scope.wantsBroker() {
		if err := c.Preflight(ctx, "create", brokerResource); err != nil {
			rep.deployment = append(rep.deployment, failRow("permission", "%v", err))
		} else {
			rep.deployment = append(rep.deployment, okRow("permission", "create %s", brokerResource))
		}
	}

	// ONE cluster-wide `get deployment --all-namespaces`, read twice. The install
	// verdict wants its WATCH_NAMESPACE and the version row its running image, both off
	// the same object -- and each used to fetch it for itself, so every healthy
	// `validate` and `check deploy` paid for a full cluster-wide list twice. The error
	// and the searched scope are threaded rather than swallowed, because "could not be
	// read", "not in the operator namespace, and the rest could not be listed" and "no
	// operator installed" are different answers and the verdict says which.
	dep, onlyNS, depErr := c.findOperatorDeployment(ctx)
	c.operatorRows(ctx, rep, dep, onlyNS, depErr)
	if scope.wantsBroker() {
		c.storageRows(ctx, rep)
	}
}

// installKey is the operator-install verdict's key.
const installKey = "operator install"

// operatorInstallRow answers the question this report exists to answer about the
// operator: is an `operator deploy` required before this broker will be reconciled? It
// reads the operator that is RUNNING -- its WATCH_NAMESPACE against this env file's
// broker namespace -- never the config.
//
// It replaces two rows that asked that two ways and could disagree: `installed` looked for
// the Deployment (and the CRD) in the resolved operator namespace only, while `operator
// watch` searched every namespace, so an operator installed elsewhere read as covering
// this broker AND as not installed. Now the one Deployment findOperatorDeployment resolves
// decides it, and the advice is what would actually fix it -- `operator deploy` alone
// cannot add the broker namespace when this env file leaves it out of the watch list
// (watchBrokerNamespace: false), and it installs a SECOND operator when the running one lives in
// another namespace.
//
// onlyNS is set when the cluster-wide list was refused and only that namespace was read.
// Finding nothing there is then NOT "no operator is installed": an operator elsewhere is
// invisible, and advising `operator deploy` as if it were certain would walk the reader
// into installing a second one. So that answer is `unknown`, and names both ways out.
//
// Every verdict is [ OK ] or [WARN], never [FAIL]: an operator that does not cover this
// namespace yet is fixed by the next command, and `validate` is also what you run before
// installing anything.
func (c *Cluster) operatorInstallRow(opNS string, dep *deploymentItem, onlyNS string, depErr error) checkRow {
	ns := c.ns()
	if depErr != nil {
		return warnRow(installKey, "unknown -- the operator Deployment could not be read: %v", depErr)
	}
	elsewhere := dep != nil && dep.Metadata.Namespace != opNS
	// What has to change before `operator deploy` covers this namespace, in order.
	var fixes []string
	if elsewhere {
		fixes = append(fixes, fmt.Sprintf("set kubernetes.operator.namespace: %s", dep.Metadata.Namespace))
	}
	if desired := desiredWatch(c.Cfg); len(desired) > 0 && !containsString(desired, ns) {
		fixes = append(fixes, fmt.Sprintf("add %q to kubernetes.operator.watchNamespaces (watchBrokerNamespace is false)", ns))
	}
	if dep == nil && onlyNS != "" {
		return warnRow(installKey, "unknown -- no operator in %s, and the rest of the cluster could not be "+
			"listed; if one runs in another namespace, set kubernetes.operator.namespace to it; otherwise %s",
			onlyNS, installSteps(fixes, "installs it"))
	}
	if dep == nil {
		return warnRow(installKey, "required -- no operator is installed; %s", installSteps(fixes, "installs it"))
	}
	list, allNS, _ := watchFromDeployment(dep)
	scope := "ALL namespaces"
	if !allNS {
		scope = strings.Join(list, ",")
	}
	if !allNS && !containsString(list, ns) {
		return warnRow(installKey, "required -- the operator in %s watches %s and NOT %q, so this broker would "+
			"not be reconciled; %s", dep.Metadata.Namespace, scope, ns, installSteps(fixes, "adds it"))
	}
	// The namespace first: `operator start` acts on the namespace the env file resolves, so
	// for an operator running elsewhere it only works once that is set.
	var but []string
	if elsewhere {
		but = append(but, fmt.Sprintf("kubernetes.operator.namespace resolves to %s, so `solace-util operator "+
			"deploy` would install a second operator there -- set it to %s", opNS, dep.Metadata.Namespace))
	}
	if dep.Spec.Replicas != nil && *dep.Spec.Replicas == 0 {
		but = append(but, "it is STOPPED (0 replicas), so nothing is reconciled until `solace-util operator start`")
	}
	if len(but) == 0 {
		return okRow(installKey, "not required -- the operator in %s watches %s, %q included",
			dep.Metadata.Namespace, scope, ns)
	}
	return warnRow(installKey, "not required -- the operator in %s watches %s, %q included; but %s",
		dep.Metadata.Namespace, scope, ns, strings.Join(but, "; and "))
}

// installSteps renders the fixes, then the deploy that applies them. With nothing to fix
// first, the deploy is the whole answer and says what it does.
func installSteps(fixes []string, what string) string {
	if len(fixes) == 0 {
		return "`solace-util operator deploy` " + what
	}
	return strings.Join(fixes, ", then ") + ", then run `solace-util operator deploy`"
}

// containsString is a membership test over a small slice. A loop rather than a map: these
// lists are a handful of namespaces long, and building a map to ask one question costs
// more than the scan.
func containsString(list []string, want string) bool {
	for _, s := range list {
		if s == want {
			return true
		}
	}
	return false
}

// storageInfoRows says where each broker node's data volume comes from. It echoes the
// env file and contacts nothing; the cluster-checked verdict is Cluster.storageRows.
//
// "which volume is this broker actually on" is the question worth answering before a
// deploy, and it is not readable off the env file at a glance once custom mounts are in
// play: a role named in customVolumeMount mounts an existing claim, everything else is
// provisioned. Reported per role so a claim meant for one node and typed under another is
// visible rather than inferred.
func storageInfoRows(cfg *config.Config) []checkRow {
	if !cfg.K8s.Storage.UsesCustomMounts() {
		if cfg.K8s.Storage.Class != "" {
			return []checkRow{info("storage", "provisioned from StorageClass %q", cfg.K8s.Storage.Class)}
		}
		return []checkRow{info("storage", "provisioned from the cluster's default StorageClass")}
	}
	var rows []checkRow
	for _, role := range HARoles(cfg) {
		claim, ok := cfg.K8s.Storage.CustomMountFor(role)
		if !ok {
			// Unreachable while validateStorage demands all-or-none, and reported rather
			// than assumed away: if that rule is ever relaxed, this is the row that says
			// which node quietly went back to default provisioning.
			rows = append(rows, warnRow("storage "+role.Word(), "cluster default StorageClass (no custom mount)"))
			continue
		}
		rows = append(rows, info("storage "+role.Word(), "custom mount %s (never deleted by --delete-data)", claim))
	}
	return rows
}

// operatorRows takes the already-fetched operator Deployment rather than looking it up:
// verifyRows reads it once for both the install verdict and the version row.
func (c *Cluster) operatorRows(ctx context.Context, rep *checkReport, dep *deploymentItem, onlyNS string, depErr error) {
	ns, origin := c.operatorNSOrigin(ctx)
	rep.operator = append(rep.operator, okRow("namespace", "%s (%s)", ns, origin))
	rep.setInstall(c.operatorInstallRow(ns, dep, onlyNS, depErr))
	if depErr != nil || dep == nil {
		return
	}

	running := imageFromDeployment(dep)
	if running == "" {
		return
	}
	_, runningTag := imageTag(running)
	_, wantTag := imageTag(operatorImage(c.Cfg))
	switch cmp, ok := compareVersions(runningTag, wantTag); {
	case !ok || cmp == 0:
		rep.operator = append(rep.operator, okRow("running version", "%s", orNone(runningTag)))
	case cmp > 0:
		// The cluster is ahead. `operator deploy` would roll it back, which is
		// what the downgrade prompt guards -- worth knowing here too.
		rep.operator = append(rep.operator, warnRow("running version",
			"%s, NEWER than the configured %s -- `solace-util operator deploy` would downgrade it", runningTag, wantTag))
	default:
		rep.operator = append(rep.operator, warnRow("running version",
			"%s, older than the configured %s -- `solace-util operator deploy` would upgrade it", runningTag, wantTag))
	}
}

// allCustomMounted reports whether EVERY node in the group mounts an existing claim, so
// the operator provisions nothing and no StorageClass is in play.
//
// Asked per role rather than off UsesCustomMounts alone: validateStorage demands all-or-
// none today, so the two agree, but if that rule is ever relaxed a partly covered group
// still has claims to bind and must keep being checked.
func allCustomMounted(cfg *config.Config) bool {
	roles := HARoles(cfg)
	if len(roles) == 0 {
		return false
	}
	for _, role := range roles {
		if _, ok := cfg.K8s.Storage.CustomMountFor(role); !ok {
			return false
		}
	}
	return true
}

// storageRows validates the StorageClass the broker's claims will bind. It is the
// check that most often explains a broker whose pods never start.
//
// Unless there are no claims to bind. With every node on a customVolumeMount the operator
// provisions nothing, so there is no class in play: validateStorage refuses class and
// customVolumeMount together, so resolveStorageClass would fall through to the cluster
// default and FAIL the whole report over a class the deploy never touches -- advising a
// fix (`set kubernetes.storage.class`) that config.Load then refuses. The config-side
// storageInfoRows above has always branched on this; the cluster-side one had not, and
// the shared name is what hid the gap -- which is why they no longer share one.
func (c *Cluster) storageRows(ctx context.Context, rep *checkReport) {
	if allCustomMounted(c.Cfg) {
		rep.broker = append(rep.broker, info("storage class",
			"not checked -- every node mounts an existing claim, so nothing is provisioned"))
		return
	}
	name, err := c.resolveStorageClass(ctx)
	if err != nil {
		rep.broker = append(rep.broker, c.storageReadRow(ctx, err,
			rbac.Probe{Verb: "list", Resource: "storageclasses"}, "the default StorageClass"))
		return
	}
	if name == "" {
		// (009) is the pre-Go bash script this check ports from -- provenance
		// for tracing the port, not something a user reading this line needs.
		rep.broker = append(rep.broker, failRow("storage class",
			"no default StorageClass found and kubernetes.storage.class is not set"))
		return
	}
	binding, expansion, err := c.storageClassAttrs(ctx, name)
	if err != nil {
		rep.broker = append(rep.broker, c.storageReadRow(ctx, err,
			rbac.Probe{Verb: "get", Resource: "storageclasses", Name: name}, "StorageClass "+name))
		return
	}
	// Report what was actually found, not a summary of what was wanted: when a
	// class is rejected, the values are the whole explanation.
	value := fmt.Sprintf("%s (volumeBindingMode=%s allowVolumeExpansion=%s)", name, binding, expansion)
	if err := storageClassSuitable(name, binding, expansion); err != nil {
		rep.broker = append(rep.broker, failRow("storage class", "%s -- %v", value, err))
		return
	}
	rep.broker = append(rep.broker, okRow("storage class", "%s", value))
}

// storageReadRow is the row for a StorageClass read that failed. StorageClasses are
// cluster-scoped, so an identity confined to its namespace may not read them at all -- and
// that is no reason to fail a report about a deploy that never reads them either: the
// operator binds the claims, under its own grants. So a read the cluster REFUSED is [SKIP],
// not checked, as when the cluster is unreachable, naming the grant that would check it and
// what a cluster admin can confirm instead. Everything else stays [FAIL]: a verdict (more than
// one default class), a class that is not there, or a permission question nobody answered.
func (c *Cluster) storageReadRow(ctx context.Context, err error, p rbac.Probe, what string) checkRow {
	if !errors.Is(err, errMultipleDefaultClasses) {
		if allowed, answered := c.canI(ctx, p); answered && !allowed {
			return skipRow("storage class", "not checked -- this identity may not %s (cluster-scoped), so %s "+
				"could not be read. Grant get and list on storageclasses, or have a cluster admin confirm it has "+
				"volumeBindingMode=WaitForFirstConsumer and allowVolumeExpansion=true", p, what)
		}
	}
	return failRow("storage class", "%v", err)
}

// adminSecretRow says which of config.Config.AdminSecretName's three states this env file
// is in, because the report is the only place that shows before a deploy: a Secret this
// tool builds and removes, one it only references, or none -- the operator generating
// one. The last is a [WARN], not because it is wrong but because it is the one state in
// which `broker remove` (which keeps the data) takes the only copy of the password with
// it: the broker reads its password once, on a fresh data volume, so a later deploy onto
// that data needs the old password and the operator would generate a new one.
func adminSecretRow(cfg *config.Config) checkRow {
	name := cfg.AdminSecretName()
	switch {
	case name != "" && cfg.ManagesAdminSecret():
		return info("admin secret", "%s (built from semp.adminPass, deleted by broker remove; name derived from "+
			"kubernetes.name)", name)
	case name != "":
		return info("admin secret", "%s (must already exist -- referenced only, never created or deleted)", name)
	}
	gen := cfg.OperatorAdminSecretName()
	return warnRow("admin secret", "(none) -- the operator generates %s with a random password and deletes it with "+
		"the broker. Before a `broker remove` that keeps the data, copy that password and set semp.adminPass to it: "+
		"the broker reads its password only on a fresh data volume, so a deploy onto the kept data needs the old one",
		gen)
}

// adminPassState is the admin password's half of the passwords row, in the same terms.
func adminPassState(cfg *config.Config) string {
	switch {
	case cfg.ManagesAdminSecret():
		return "set"
	case cfg.AdminSecretName() != "":
		return "(none -- in the referenced Secret)"
	}
	return "(none -- the operator generates its own)"
}

// monitorPassState says what happens to the broker's monitor user, not only whether a
// value is set: with none, the CR omits monitoringCredentialsSecret and the operator
// generates the password itself, which nothing else in the report would reveal.
func monitorPassState(cfg *config.Config) string {
	if cfg.SEMP.MonitorPass != "" {
		return "set"
	}
	return "(none -- the operator generates its own)"
}

// pskRow says which pre-shared key an HA group will authenticate with. Set, the value
// becomes the preshared_auth_key entry of the credentials Secret and the CR points at it;
// empty, the CR omits preSharedAuthKeySecret entirely and the operator generates and
// distributes a key of its own. Both are supported, so this is [INFO] rather than a
// verdict -- but it is the only place the choice is stated before a deploy makes it.
func pskRow(cfg *config.Config) checkRow {
	if !cfg.PSKConfigured() {
		return info("preshared key", "(not set) -- the operator generates and distributes its own")
	}
	return info("preshared key", "set -- %s in %s", pskSecretKey, orNone(cfg.AdminSecretName()))
}

// additionalUsersRow reports admin.additionalUsers and where their credentials land.
//
// They are applied on Kubernetes through a Secret of their own that the CR names in
// spec.extraEnvVarsSecret, so this is an [INFO] echo rather than a warning. What the row
// has to say is that the passwords reach the broker as environment variables here, unlike
// every other secret this tool handles: the CRD cannot mount an arbitrary Secret as files,
// so envFrom is the only channel, and someone reviewing where their credentials end up
// should not have to read the CRD to find that out. The container
// platforms are unaffected: they create these users at boot from the mounted password file.
//
// The replacement is planned as a second mounted Secret surfaced as environment variables
// (see broker.AdditionalUsers). Drop this warning back to an info row when that lands.
func additionalUsersRow(cfg *config.Config) checkRow {
	n := len(cfg.SEMP.AdditionalUsers)
	if n == 0 {
		return info("additional users", "0")
	}
	return info("additional users",
		"%d in Secret %s -- passwords reach the broker as environment variables here, not as "+
			"mounted files (the CRD offers no volume passthrough)", n, cfg.AdditionalUsersSecretName())
}
