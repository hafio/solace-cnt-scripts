package render

import (
	"sort"
	"strings"

	"github.com/hafio/go-deploy-utility/containerart/kubernetes"
	"github.com/hafio/go-deploy-utility/containerart/workload"
	"github.com/hafio/go-deploy-utility/containerart/writer"

	"solace/internal/config"
)

// The ids the broker pods run as when the env file states none: the operator's own
// defaults (1000001 for the user, 1000002 for the group), written out so the artifact states
// what the pods run as. The word default asks for none, which is what an OpenShift cluster
// needs, since its security context constraint assigns the ids.
const (
	DefaultUserID  = "1000001"
	DefaultGroupID = "1000002"
)

// BrokerManifest is the PubSubPlusEventBroker resource as the one-document manifest the
// shared module writes (kubernetes.Custom): the resource's own `spec` is the tree
// brokerSpec builds, and the module adds the ownership labels and the lib annotation. It
// checks nothing: BrokerCR renders it, BrokerRefs names it for a remove, and both return the
// module's problems.
func BrokerManifest(c *config.Config) kubernetes.Manifest {
	return kubernetes.Manifest{
		Owner: Owner(c.K8s.Name, c.ToolVersion()),
		Docs: []kubernetes.Doc{kubernetes.Custom{
			Meta:       kubernetes.Meta{Name: c.K8s.Name, Namespace: c.K8s.Namespace},
			APIVersion: "pubsubplus.solace.com/v1beta1",
			Kind:       "PubSubPlusEventBroker",
			Spec:       brokerSpec(c),
		}},
	}
}

// BrokerCR renders the PubSubPlusEventBroker manifest for the k8s platform, porting gen_yaml.
// Redundancy is emitted as the CR's bool (yes -> true). The error is the module's problems,
// one per line (Problems); nothing partial is returned.
func BrokerCR(c *config.Config) ([]byte, error) {
	b, err := BrokerManifest(c).Render()
	if err != nil {
		return nil, Problems("broker custom resource", err)
	}
	return b, nil
}

// BrokerRefs writes the resource by kind, name and namespace alone, which is all a delete
// needs: it reads no other key of the env file, so a remove on the light load path does not
// render the whole resource. The error is the module's problems (Problems).
func BrokerRefs(c *config.Config) ([]byte, error) {
	b, err := BrokerManifest(c).Refs()
	if err != nil {
		return nil, Problems("broker custom resource", err)
	}
	return b, nil
}

// brokerSpec builds the tree under the resource's `spec`, in the order gen_yaml has always
// written it. Numbers are numbers and text is quoted; a key with an underscore, a dot or a
// slash is data and goes through DataKV, which the module quotes.
func brokerSpec(c *config.Config) writer.Node {
	var spec []writer.Entry
	add := func(key string, v writer.Node) { spec = append(spec, writer.KV(key, v)) }
	str, num := writer.Str, func(n int) writer.Node { return writer.Int(int64(n)) }

	repo := c.Image.Name
	if c.Image.Registry != "" {
		repo = c.Image.Registry + "/" + repo
	}
	// Unset keeps the value this renderer has always written.
	pullPolicy := c.K8s.ImagePullPolicy
	if pullPolicy == "" {
		pullPolicy = "IfNotPresent"
	}
	image := []writer.Entry{
		writer.KV("repository", str(repo)),
		writer.KV("tag", str(c.Image.Tag)),
		writer.KV("pullPolicy", str(pullPolicy)),
	}
	if name := c.ImagePullSecretName(); name != "" {
		image = append(image, writer.KV("pullSecrets", writer.Seq(writer.Map(writer.KV("name", str(name))))))
	}
	add("image", writer.Map(image...))
	if c.K8s.ServiceAccount != "" {
		add("serviceAccount", writer.Map(writer.KV("name", str(c.K8s.ServiceAccount))))
	}
	// The three states of config.Config.AdminSecretName: a Secret this tool builds from
	// semp.adminPass (<kubernetes.name>-admin), one it only references, or none -- the field
	// omitted, and the Solace operator generates <kubernetes.name>-pubsubplus-admin-creds
	// with a random password of its own.
	adminSecret := c.AdminSecretName()
	if adminSecret != "" {
		add("adminCredentialsSecret", str(adminSecret))
	}
	// Whether that Secret is one this tool builds, and so carries the entries below. A
	// Secret it only references may lack them, and the operator never checks.
	builtAdmin := c.ManagesAdminSecret() && adminSecret != ""
	// Only with a monitor password: internal/k8s.AdminSecret writes the
	// username_monitor_password key only when semp.monitorPass is set, and the operator
	// checks that a named Secret exists but never which keys it carries -- so naming the
	// admin Secret here without one points the broker's monitor user at a file that is not
	// there. Omitted, the operator generates <name>-pubsubplus-monitor-creds with a random
	// password of its own. Keyed on the resolved value, as the Secret builder is.
	// config.Validate refuses a monitor password without semp.adminPass on Kubernetes, so
	// from a loaded config builtAdmin is always true here; a Config built in code without it
	// gets no field rather than one pointing at a Secret without the key.
	if c.SEMP.MonitorPass != "" && builtAdmin {
		add("monitoringCredentialsSecret", str(adminSecret))
	}
	// Omitted when there are no additional users, the same way preSharedAuthKeySecret is:
	// naming a Secret that does not exist would fail the pod on a mount the deployment never
	// needed. envFrom projects every key of this one into the environment, which is why it is
	// a Secret of its own and not the credentials Secret.
	if len(c.SEMP.AdditionalUsers) > 0 {
		add("extraEnvVarsSecret", str(c.AdditionalUsersSecretName()))
	}
	add("redundancy", writer.Bool(c.RedundancyEnabled()))
	// Omitted entirely when no key is configured: the CRD generates its own in that case,
	// and naming a Secret that does not carry preshared_auth_key would break a deployment
	// that would otherwise have worked. Like the monitor password, a key needs semp.adminPass
	// on Kubernetes (config.Validate), so it always rides in the Secret this tool builds.
	if c.PSKConfigured() && builtAdmin {
		add("preSharedAuthKeySecret", str(adminSecret))
	}
	if c.K8s.UpdateStrategy != "" {
		add("updateStrategy", str(c.K8s.UpdateStrategy))
	}
	add("podDisruptionBudgetForHA", writer.Bool(true))

	s := c.Scaling
	// messagespool_maxspoolusage: until this change k8s alone spelled it maxSpoolUsage;
	// docker and podman already used this name (EnvPairs), so this is Kubernetes converging
	// on the name the containers already had, not the reverse. See docs/configuration.md's
	// Scaling section.
	scaling := []writer.Entry{
		writer.DataKV("system_scaling_maxconnectioncount", num(s.MaxConnections)),
		writer.DataKV("system_scaling_maxqueuemessagecount", num(s.MaxQueueMessages)),
		writer.DataKV("system_scaling_maxkafkabridgecount", num(s.MaxKafkaBridge)),
		writer.DataKV("system_scaling_maxkafkabrokerconnectioncount", num(s.MaxKafkaConnections)),
		writer.DataKV("system_scaling_maxbridgecount", num(s.MaxBridges)),
		writer.DataKV("system_scaling_maxsubscriptioncount", num(s.MaxSubscriptions)),
		writer.DataKV("system_scaling_maxguaranteedmessagesize", num(s.MaxGuaranteedMsgMB)),
		writer.DataKV("messagespool_maxspoolusage", num(s.MaxSpoolUsageMB)),
	}
	// CPU is derived from the tier above rather than read from the env file
	// (config/scaling.go). It is empty only for a Config built in code that never ran
	// ApplyDefaults; emitting nothing then leaves the operator's own default in place, which
	// beats writing an empty quantity the CRD would reject.
	if s.CPU != "" {
		scaling = append(scaling, writer.KV("messagingNodeCpu", str(s.CPU)))
	}
	if mem := c.K8s.Resources.Memory; mem != "" {
		scaling = append(scaling, writer.KV("messagingNodeMemory", str(mem)))
	}
	add("systemScaling", writer.Map(scaling...))

	var storage []writer.Entry
	if c.K8s.Storage.Class != "" {
		storage = append(storage, writer.KV("useStorageClass", str(c.K8s.Storage.Class)))
	}
	if mounts := customVolumeMounts(c); len(mounts) > 0 {
		storage = append(storage, writer.KV("customVolumeMount", writer.Seq(mounts...)))
	}
	// The sizes are still emitted alongside a custom mount. Whether the operator reads them
	// for a claim it did not provision is not documented in the CRD, and rendering what the
	// env file says is the reading that cannot lose information: if the operator ignores
	// them the CR is merely verbose, whereas omitting them would silently drop a size it
	// might have honoured.
	if c.K8s.Storage.MsgNodeSize != "" {
		storage = append(storage, writer.KV("messagingNodeStorageSize", str(c.K8s.Storage.MsgNodeSize)))
	}
	if c.K8s.Storage.MonNodeSize != "" {
		storage = append(storage, writer.KV("monitorNodeStorageSize", str(c.K8s.Storage.MonNodeSize)))
	}
	if len(storage) > 0 {
		add("storage", writer.Map(storage...))
	}
	// The bash gen_yaml hardcoded a timezone; here it is config, and an unset one leaves the
	// broker on the image default rather than pinning a region.
	if c.Timezone != "" {
		add("timezone", str(c.Timezone))
	}

	// Keyed on the resolved name (config.Config.TLSServerSecretName): a supplied cert/key
	// pair builds <kubernetes.name>-tls, and the CR has to reference that same name. All four
	// fields are always written together -- the CRD defaults serverTlsConfigSecret to
	// example-tls-secret and swaps the two filename defaults, so leaving any one to the CRD
	// is a pod that cannot mount.
	if name := c.TLSServerSecretName(); name != "" {
		add("tls", writer.Map(
			writer.KV("serverTlsConfigSecret", str(name)),
			writer.KV("enabled", writer.Bool(true)),
			writer.KV("certFilename", str("tls.crt")),
			writer.KV("certKeyFilename", str("tls.key")),
		))
	}

	// Never readOnlyRootFilesystem: this tool does not support a read-only root on
	// Kubernetes (docs/container-security.md, rule 6), and the key is not one it reads.
	if user, group, ok := securityIDs(c.K8s.SecurityContext.RunAsUser, c.K8s.SecurityContext.FSGroup); ok {
		add("securityContext", writer.Map(writer.KV("runAsUser", idNode(user)), writer.KV("fsGroup", idNode(group))))
	}
	if user, group, ok := securityIDs(c.K8s.ContainerSecurity.RunAsUser, c.K8s.ContainerSecurity.RunAsGroup); ok {
		add("brokerContainerSecurity", writer.Map(writer.KV("runAsUser", idNode(user)),
			writer.KV("runAsGroup", idNode(group))))
	}
	if m := stringMap(c.K8s.PodAnnotations); m != nil {
		add("podAnnotations", m)
	}
	if m := stringMap(c.K8s.PodLabels); m != nil {
		add("podLabels", m)
	}
	if n := nodeAssignment(c); n != nil {
		add("nodeAssignment", n)
	}

	svc := c.K8s.Service
	// A closed enum the shared module has checked. A Config built in code without
	// ApplyDefaults carries none and gets the type this renderer always wrote.
	svcType := svc.Type
	if svcType == "" {
		svcType = "LoadBalancer"
	}
	service := []writer.Entry{writer.KV("type", str(svcType))}
	if a := lbAnnotations(svc); a != nil {
		service = append(service, writer.KV("annotations", a))
	}
	// Omitted entirely when kubernetes.service.ports is unset, so the CRD's default for
	// spec.service.ports -- the operator's own list -- applies; a bare `ports:` would be a
	// null left for the apiserver to interpret. A list that IS set replaces that default
	// whole. port is the Service's port and targetPort the broker container's (0: the same
	// number); an empty protocol is TCP, which this renderer always wrote.
	if len(svc.Ports) > 0 {
		var ports []writer.Node
		for _, sp := range svc.Ports {
			target := sp.TargetPort
			if target == 0 {
				target = sp.Port
			}
			proto := sp.Protocol
			if proto == "" {
				proto = "TCP"
			}
			ports = append(ports, writer.Map(
				writer.KV("containerPort", num(target)),
				writer.KV("name", str(sp.Name)),
				writer.KV("protocol", str(proto)),
				writer.KV("servicePort", num(sp.Port)),
			))
		}
		service = append(service, writer.KV("ports", writer.Seq(ports...)))
	}
	add("service", writer.Map(service...))
	return writer.Map(spec...)
}

// securityIDs reads one identity pair of the security blocks: the user and the group (or
// fsGroup) the broker runs as. Both unset, the pair is the operator's defaults
// (DefaultUserID and DefaultGroupID), written out; both the word default, or one of each
// (config.StatedID), it is none and ok is false; otherwise it is the pair as stated. The
// module refuses one id of a pair without the other, so a loaded file never reaches the
// last case with one missing.
func securityIDs(user, group string) (u, g string, ok bool) {
	switch {
	case user == "" && group == "":
		return DefaultUserID, DefaultGroupID, true
	case config.StatedID(user) && config.StatedID(group):
		return user, group, true
	}
	return "", "", false
}

// idNode is a security id as the number it is. An id that is not a plain number (load
// refused it first, so only a Config built in code gets here) is written as text, for the
// cluster to refuse, rather than dropped.
func idNode(id string) writer.Node {
	if n, f := workload.ParseID(id); f == nil {
		return writer.Int(int64(n))
	}
	return writer.Str(id)
}

// customVolumeMounts is spec.storage.customVolumeMount[], one entry per role that names an
// existing PersistentVolumeClaim.
//
// Emitted in role order rather than map order: a Go map iterates randomly, and this renders
// into a CR that is diffed, golden-tested and re-applied, so an unstable order would show up
// as a change on every deploy.
//
// The role word is capitalised because the CRD constrains it to an enum of Primary, Backup
// and Monitor -- the env file keeps this tool's own lowercase spelling, and the translation
// happens here, at the boundary, the way every other CR-shaped value does.
func customVolumeMounts(c *config.Config) []writer.Node {
	var mounts []writer.Node
	for _, role := range []config.Role{config.Primary, config.Backup, config.Monitor} {
		claim, ok := c.K8s.Storage.CustomMountFor(role)
		if !ok {
			continue
		}
		mounts = append(mounts, writer.Map(
			writer.KV("name", writer.Str(role.Title())),
			writer.KV("persistentVolumeClaim", writer.Map(writer.KV("claimName", writer.Str(claim)))),
		))
	}
	return mounts
}

// stringMap writes an optional map as a mapping with every key and value quoted, so an
// annotation carrying a colon or a quote cannot corrupt the manifest. Keys are sorted: Go map
// order is random, and the output has to be deterministic to be diffable and golden-tested.
// An empty map is nil, which the caller leaves out.
func stringMap(m map[string]string) writer.Node {
	if len(m) == 0 {
		return nil
	}
	entries := make([]writer.Entry, 0, len(m))
	for _, k := range sortedKeys(m) {
		entries = append(entries, writer.DataKV(k, writer.Str(m[k])))
	}
	return writer.Map(entries...)
}

// sortedKeys returns a map's keys in a stable order.
func sortedKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// lbAnnotations is spec.service.annotations: the MetalLB keys of
// kubernetes.service.loadBalancer, then kubernetes.service.annotations in key order, both
// halves quoted. nil when there are none.
func lbAnnotations(svc config.KubeService) writer.Node {
	lb := svc.LoadBalancer
	var entries []writer.Entry
	if lb.IP != "" {
		entries = append(entries,
			writer.DataKV("metallb.universe.tf/loadBalancerIPs", writer.Str(lb.IP)),
			writer.DataKV("metallb.io/loadBalancerIPs", writer.Str(lb.IP)))
	}
	if lb.IPPool != "" {
		entries = append(entries,
			writer.DataKV("metallb.universe.tf/address-pool", writer.Str(lb.IPPool)),
			writer.DataKV("metallb.io/address-pool", writer.Str(lb.IPPool)))
	}
	for _, k := range sortedKeys(svc.Annotations) {
		entries = append(entries, writer.DataKV(k, writer.Str(svc.Annotations[k])))
	}
	if len(entries) == 0 {
		return nil
	}
	return writer.Map(entries...)
}

// nodeAssignment is the nodeAssignment list when any placement knob is set (tolerations,
// node labels, or an affinity), or nil. Backup/Monitor nodes are only emitted in HA. Mirrors
// gen_yaml's nodeAssignment section.
func nodeAssignment(c *config.Config) writer.Node {
	pl := c.K8s.Placement
	hasTol := len(pl.TolerationsPrimary)+len(pl.TolerationsBackup)+len(pl.TolerationsMonitor) > 0
	hasLabels := len(pl.LabelsPrimary)+len(pl.LabelsBackup)+len(pl.LabelsMonitor) > 0
	hasAffinity := pl.NodeAffinity.Configured() || len(pl.PodAffinity) > 0 || antiAffinityConfigured(pl)
	if !hasTol && !hasLabels && !hasAffinity {
		return nil
	}
	nodes := []writer.Node{nodeFor("Primary", pl.TolerationsPrimary, pl.LabelsPrimary, pl)}
	if c.RedundancyEnabled() {
		nodes = append(nodes,
			nodeFor("Backup", pl.TolerationsBackup, pl.LabelsBackup, pl),
			nodeFor("Monitor", pl.TolerationsMonitor, pl.LabelsMonitor, pl))
	}
	return writer.Seq(nodes...)
}

// spreadTerm reports whether the built-in spread term is written: the broker pods spread
// across hosts unless kubernetes.placement.spread is none, which is also what an unset one
// means (preferred), and the term names the namespaces antiAffinityNamespaces holds.
func spreadTerm(pl config.Placement) bool {
	return pl.Spread != "none" && len(pl.AntiAffinityNS) > 0
}

// antiAffinityConfigured reports whether a podAntiAffinity block is written at all: the
// spread term, or the terms the env file states (which load refuses beside a spread).
func antiAffinityConfigured(pl config.Placement) bool {
	return spreadTerm(pl) || len(pl.PodAntiAffinity) > 0
}

// nodeFor is one nodeAssignment entry: the role's tolerations and node selector, then the
// affinity every role shares. The `spec` is left out when the role has none of them.
func nodeFor(name string, tols, labels []string, pl config.Placement) writer.Node {
	var spec []writer.Entry
	if len(tols) > 0 {
		items := make([]writer.Node, 0, len(tols))
		for _, t := range tols {
			key, val, eff, equal := parseToleration(t)
			toleration := []writer.Entry{writer.KV("key", writer.Str(key))}
			if equal {
				toleration = append(toleration, writer.KV("operator", writer.Str("Equal")),
					writer.KV("value", writer.Str(val)))
			} else {
				toleration = append(toleration, writer.KV("operator", writer.Str("Exists")))
			}
			toleration = append(toleration, writer.KV("effect", writer.Str(eff)))
			items = append(items, writer.Map(toleration...))
		}
		spec = append(spec, writer.KV("tolerations", writer.Seq(items...)))
	}
	if len(labels) > 0 {
		selector := make([]writer.Entry, 0, len(labels))
		for _, l := range labels {
			// These configured forms (placement.labels*) are free text; both halves are
			// quoted, so a value carrying a colon, a quote or a leading '@' cannot corrupt the
			// document. Validate has already rejected an entry with no key at all.
			key, value := cut(l, ":")
			selector = append(selector, writer.DataKV(strings.TrimSpace(key), writer.Str(strings.TrimSpace(value))))
		}
		spec = append(spec, writer.KV("nodeSelector", writer.Map(selector...)))
	}
	// The three affinity kinds share one `affinity:` key and are each emitted only when
	// configured, so a config using nothing but the spread renders exactly the block it
	// always has.
	var affinity []writer.Entry
	if pl.NodeAffinity.Configured() {
		affinity = append(affinity, writer.KV("nodeAffinity", nodeAffinity(pl.NodeAffinity)))
	}
	if len(pl.PodAffinity) > 0 {
		affinity = append(affinity, writer.KV("podAffinity", podTerms(pl.PodAffinity, nil)))
	}
	if antiAffinityConfigured(pl) {
		affinity = append(affinity, writer.KV("podAntiAffinity", podTerms(pl.PodAntiAffinity, spread(pl))))
	}
	if len(affinity) > 0 {
		spec = append(spec, writer.KV("affinity", writer.Map(affinity...)))
	}
	if len(spec) == 0 {
		return writer.Map(writer.KV("name", writer.Str(name)))
	}
	return writer.Map(writer.KV("name", writer.Str(name)), writer.KV("spec", writer.Map(spec...)))
}

// nodeAffinity is the nodeAffinity block. Required is rendered as a single ANDed
// nodeSelectorTerm, which is the subset the schema models.
func nodeAffinity(na config.NodeAffinity) writer.Node {
	var entries []writer.Entry
	if len(na.Preferred) > 0 {
		terms := make([]writer.Node, 0, len(na.Preferred))
		for _, term := range na.Preferred {
			terms = append(terms, writer.Map(
				writer.KV("weight", writer.Int(int64(term.Weight))),
				writer.KV("preference", writer.Map(writer.KV("matchExpressions", matchExprs(term.Match)))),
			))
		}
		entries = append(entries, writer.KV("preferredDuringSchedulingIgnoredDuringExecution", writer.Seq(terms...)))
	}
	if len(na.Required) > 0 {
		entries = append(entries, writer.KV("requiredDuringSchedulingIgnoredDuringExecution", writer.Map(
			writer.KV("nodeSelectorTerms", writer.Seq(writer.Map(writer.KV("matchExpressions", matchExprs(na.Required))))),
		)))
	}
	return writer.Map(entries...)
}

func matchExprs(exprs []config.NodeMatchExpr) writer.Node {
	items := make([]writer.Node, 0, len(exprs))
	for _, e := range exprs {
		expr := []writer.Entry{writer.KV("key", writer.Str(e.Key)), writer.KV("operator", writer.Str(e.Operator))}
		if len(e.Values) > 0 {
			values := make([]writer.Node, 0, len(e.Values))
			for _, v := range e.Values {
				values = append(values, writer.Str(v))
			}
			expr = append(expr, writer.KV("values", writer.Seq(values...)))
		}
		items = append(items, writer.Map(expr...))
	}
	return writer.Seq(items...)
}

// spreadPlan is how the built-in spread term is written: preferred (with the
// antiAffinityWeight) or required (the weight does not apply).
type spreadPlan struct {
	namespaces []string
	weight     int
	required   bool
}

// spread returns the built-in spread term of the placement, or nil when kubernetes.placement.spread
// is none or there is no namespace to name.
func spread(pl config.Placement) *spreadPlan {
	if !spreadTerm(pl) {
		return nil
	}
	return &spreadPlan{namespaces: pl.AntiAffinityNS, weight: pl.AntiAffinityWeight, required: pl.Spread == "required"}
}

// podTerms is a podAffinity or podAntiAffinity block. The spread term, when there is one,
// comes first among its kind: the fixed broker-spread term (topology key kubernetes.io/hostname,
// the operator's own broker label, the namespaces antiAffinityNamespaces holds) as a
// preference, or as a requirement under spread required; terms adds any explicitly configured
// ones after it. Weight 0 means a required term.
func podTerms(terms []config.PodAffinityTerm, sp *spreadPlan) writer.Node {
	var preferred, required []writer.Node
	if sp != nil {
		namespaces := make([]writer.Node, 0, len(sp.namespaces))
		for _, ns := range sp.namespaces {
			namespaces = append(namespaces, writer.Str(ns))
		}
		term := []writer.Entry{
			writer.KV("topologyKey", writer.Str("kubernetes.io/hostname")),
			writer.KV("labelSelector", writer.Map(writer.KV("matchLabels", writer.Map(
				writer.DataKV("app.kubernetes.io/name", writer.Str("pubsubpluseventbroker")))))),
			writer.KV("namespaces", writer.Seq(namespaces...)),
		}
		if sp.required {
			required = append(required, writer.Map(term...))
		} else {
			preferred = append(preferred, writer.Map(writer.KV("weight", writer.Int(int64(sp.weight))),
				writer.KV("podAffinityTerm", writer.Map(term...))))
		}
	}
	for _, t := range terms {
		term := []writer.Entry{writer.KV("topologyKey", writer.Str(t.TopologyKey))}
		term = append(term, podTermSelector(t)...)
		if t.Weight > 0 {
			preferred = append(preferred, writer.Map(writer.KV("weight", writer.Int(int64(t.Weight))),
				writer.KV("podAffinityTerm", writer.Map(term...))))
		} else {
			required = append(required, writer.Map(term...))
		}
	}
	var entries []writer.Entry
	if len(preferred) > 0 {
		entries = append(entries, writer.KV("preferredDuringSchedulingIgnoredDuringExecution", writer.Seq(preferred...)))
	}
	if len(required) > 0 {
		entries = append(entries, writer.KV("requiredDuringSchedulingIgnoredDuringExecution", writer.Seq(required...)))
	}
	return writer.Map(entries...)
}

// podTermSelector is a pod-affinity term's selector and namespaces, the part shared by the
// preferred and required forms.
func podTermSelector(t config.PodAffinityTerm) []writer.Entry {
	var entries []writer.Entry
	if len(t.MatchLabels) > 0 {
		labels := make([]writer.Entry, 0, len(t.MatchLabels))
		for _, k := range sortedKeys(t.MatchLabels) {
			labels = append(labels, writer.DataKV(k, writer.Str(t.MatchLabels[k])))
		}
		entries = append(entries, writer.KV("labelSelector", writer.Map(writer.KV("matchLabels", writer.Map(labels...)))))
	}
	if len(t.Namespaces) > 0 {
		namespaces := make([]writer.Node, 0, len(t.Namespaces))
		for _, ns := range t.Namespaces {
			namespaces = append(namespaces, writer.Str(ns))
		}
		entries = append(entries, writer.KV("namespaces", writer.Seq(namespaces...)))
	}
	return entries
}

// parseToleration splits "key[=value]:effect", porting gen_yaml's toleration parsing (key
// before the first ':', effect after the last ':').
func parseToleration(s string) (key, value, effect string, equal bool) {
	keyPart := s
	if i := strings.Index(s, ":"); i >= 0 {
		keyPart = s[:i]
	}
	if i := strings.LastIndex(s, ":"); i >= 0 {
		effect = s[i+1:]
	}
	if i := strings.Index(keyPart, "="); i >= 0 {
		return keyPart[:i], keyPart[i+1:], effect, true
	}
	return keyPart, "", effect, false
}

// cut splits s on the first sep; if sep is absent, before=s and after="".
func cut(s, sep string) (before, after string) {
	if i := strings.Index(s, sep); i >= 0 {
		return s[:i], s[i+len(sep):]
	}
	return s, ""
}
