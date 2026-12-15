package config

import (
	"errors"
	"fmt"
	"net/netip"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode"

	"github.com/hafio/go-deploy-utility/containerart/workload"
	"github.com/hafio/go-deploy-utility/kube"
)

// Validate is the full check, for the commands that need the whole env file: validate,
// deploy and generate. A key that cannot be applied on p is refused first
// (refuseUnappliable). Then the shared module checks the keys both tools share and every
// problem it finds is returned at once, one per line (sharedProblems, problemsError);
// only a file the module accepts reaches this tool's own rules (validateOwn), which stop
// at the first problem.
func (c *Config) Validate(p Platform) error {
	switch p {
	case K8s, Docker, Podman:
	default:
		return fmt.Errorf("unknown platform %q", p)
	}
	if err := c.refuseUnappliable(p); err != nil {
		return err
	}
	if ps := c.sharedProblems(p); len(ps) > 0 {
		return problemsError(ps)
	}
	return c.validateOwn(p)
}

// ValidateLight is the check of every other command. A key the file leaves out is not a
// problem here, but every value it holds is held to its grammar: a key that cannot be
// applied on p (refuseUnappliable), the module's problems on the values present
// (presentProblems), the execution guard over every command line, the characters of the
// secrets that reach a curl config, the replication block when there is one, the host
// paths and domain certificates the broker commands read, and this tool's own grammars
// on the values present (validateLightValues, light.go). What it skips is "state it",
// the rules across keys and this tool's product rules. A command that needs a key a file
// may leave out says so itself (RequireBrokerTarget).
func (c *Config) ValidateLight(p Platform) error {
	switch p {
	case K8s, Docker, Podman:
	default:
		return fmt.Errorf("unknown platform %q", p)
	}
	if err := c.refuseUnappliable(p); err != nil {
		return err
	}
	if err := c.validateRedundancyEnabled(); err != nil {
		return err
	}
	if ps := c.presentProblems(p); len(ps) > 0 {
		return problemsError(ps)
	}
	if err := c.validateExecCommands(p); err != nil {
		return err
	}
	if err := c.validateCredentialChars(); err != nil {
		return err
	}
	if err := c.validateReplication(); err != nil {
		return err
	}
	if err := c.validateDomainCerts(); err != nil {
		return err
	}
	if err := c.validateHostPaths(p); err != nil {
		return err
	}
	return c.validateLightValues(p)
}

// RequireBrokerTarget refuses, for a broker command other than validate, deploy and
// generate, a Kubernetes env file that does not name the broker: kubernetes.name and
// kubernetes.namespace, which every such command passes to the cluster CLI. The full
// check requires them already; on docker and podman the container name is defaulted.
func (c *Config) RequireBrokerTarget(p Platform) error {
	if p != K8s {
		return nil
	}
	var missing []string
	if strings.TrimSpace(c.K8s.Name) == "" {
		missing = append(missing, "kubernetes.name")
	}
	if strings.TrimSpace(c.K8s.Namespace) == "" {
		missing = append(missing, "kubernetes.namespace")
	}
	if len(missing) > 0 {
		return missingErr(missing)
	}
	return nil
}

// validateOwn is this tool's own rules, after the module's check: the keys only this
// tool has, and the rules this tool keeps on a shared key beyond the module's. The first
// problem fails.
func (c *Config) validateOwn(p Platform) error {
	if err := c.validateDomainCerts(); err != nil {
		return err
	}
	if err := c.validateRedundancyEnabled(); err != nil {
		return err
	}

	// The command lines are user-supplied and reach os/exec, so they go through the
	// full execution guard (execguard.go) on every platform before anything can run.
	// This is the first of the two enforcement points; every executor re-runs the same
	// check immediately before it builds argv, so a hostile env file is inert even on a
	// path that never reached Validate.
	if err := c.validateExecCommands(p); err != nil {
		return err
	}

	// Scaling applies to every platform -- k8s through the CR, containers through
	// the environment -- so it is checked once here (scaling.go).
	if err := c.validateScaling(); err != nil {
		return err
	}
	// The tier's memory is the floor of a stated resources.memory on every platform.
	if err := c.validateTierMemory(p); err != nil {
		return err
	}

	// These secrets are shared top-level fields (not platform-scoped), and each
	// reaches a consumer that cannot tolerate a control character in the value:
	// semp.adminPass and semp.monitorPass reach broker.sempCurl's curl config on
	// stdin, redundancy.psk and tls.certPassphrase travel the same way through the
	// container config path.
	if err := c.validateCredentialChars(); err != nil {
		return err
	}

	// Replication is platform-neutral: the same DR pair is describable from a
	// kubernetes, docker or podman env file.
	if err := c.validateReplication(); err != nil {
		return err
	}

	// Host paths are the OTHER charset (hostpath.go), run on the values AS WRITTEN:
	// Load rebases relative paths onto the env file's directory only after the checks.
	if err := c.validateHostPaths(p); err != nil {
		return err
	}

	// The module reads a tag that starts with sha256: as a digest. This tool keeps
	// refusing one: the CR writes the repository and the tag apart, and the health-check
	// gate reads the broker version from the tag.
	if strings.HasPrefix(c.Image.Tag, "sha256:") {
		return errors.New("image.tag holds a digest (the value is not shown): this tool writes the image " +
			"repository and tag apart and reads the broker version from the tag, so write a release tag such " +
			"as 10.26.0.8755")
	}

	if p == K8s {
		return c.validateK8s()
	}
	return c.validateContainer(p)
}

// validateRedundancyEnabled holds redundancy.enabled, a shared enum on every platform,
// to its two words.
func (c *Config) validateRedundancyEnabled() error {
	switch c.Redundancy.Enabled {
	case "true", "false":
		return nil
	}
	return errors.New("redundancy.enabled must be true or false (the value is not shown)")
}

// validateDomainCerts checks the two things about broker.domainCerts that need no
// filesystem, at LOAD -- which is the whole reason they are here and not left to
// config.ResolveDomainCerts.
//
// The resolver deliberately runs at the OP (opK8sConfigDomainCerts), not at load,
// because it reads directories: a certificate directory that happens not to exist on
// this machine must not fail a `deploy` or a `generate` that never touches domain
// certificates. But a files KEY and an empty files VALUE are pure string facts about
// the env file, so deferring them buys nothing and costs the operator a full
// generate/deploy/verify cycle before the typo surfaces -- at the one command that
// actually uploads, which is the worst moment to learn the name was never legal.
//
// The key is held to validExplicitCAName (domaincerts.go) rather than a rule of its
// own: a directory-derived name satisfies that charset by construction, since
// DeriveCAName sanitises it, and an explicit one is typed straight into the env file
// with nothing sanitising it at all. One rule, two sources, so the two cannot drift
// into disagreeing about what a legal CA name is.
func (c *Config) validateDomainCerts() error {
	// Sorted, and inline rather than through a helper: the package already has a
	// sortedKeys for map[string]int, and ResolveDomainCerts sorts its own copy of
	// these same keys the same way. The order matters because Go randomises map
	// iteration -- an error that named a different one of two bad keys per run
	// would make a bug report unreproducible.
	names := make([]string, 0, len(c.Broker.DomainCerts.Files))
	for ca := range c.Broker.DomainCerts.Files {
		names = append(names, ca)
	}
	sort.Strings(names)
	for _, ca := range names {
		if err := validExplicitCAName(ca); err != nil {
			return err
		}
		// Empty is not "will be defaulted" here, which is the asymmetry
		// CheckHostPath encodes for every other path field (it returns nil on an
		// empty value for exactly that reason, hostpath.go). Nothing defaults a
		// files entry: the operator named a certificate authority and gave it no
		// certificate, so the entry can only ever fail -- at upload, reading "".
		if c.Broker.DomainCerts.Files[ca] == "" {
			return fmt.Errorf("broker.domainCerts.files[%s] has no path: an entry names a certificate "+
				"authority and the FULL host path of its certificate, and nothing defaults the path. "+
				"Give it one, or remove the entry", ca)
		}
	}
	return nil
}

// validateHostPaths runs CheckHostPath over every field whose value is a path on
// the machine running this tool. The list is per platform because the fields are:
// only a container platform has a compose file or a data dir, and only kubernetes
// reads the certificate files into a Secret -- but tls.* and broker.* are
// platform-neutral and checked everywhere, since a container deployment reads the
// same certificate and the same script folder.
//
// TestValidateHostPathsMatchesTheRebaseList pins the list against
// rebaseHostPaths, so a field that gains a rebase without a check, or the reverse,
// fails rather than quietly diverging.
func (c *Config) validateHostPaths(p Platform) error {
	fields := []struct{ field, value string }{
		{"tls.cert", c.TLS.Cert},
		{"tls.certKey", c.TLS.CertKey},
		{"broker.cliScriptsDir", c.Broker.CLIScriptsDir},
		{"broker.hostDiagnosticDir", c.Broker.HostDiagnosticDir},
	}
	for i, ca := range c.TLS.CAs {
		fields = append(fields, struct{ field, value string }{fmt.Sprintf("tls.cas[%d]", i), ca})
	}
	for i, d := range c.Broker.DomainCerts.Dirs {
		fields = append(fields,
			struct{ field, value string }{fmt.Sprintf("broker.domainCerts.dirs[%d]", i), d.Path})
	}
	for ca, path := range c.Broker.DomainCerts.Files {
		fields = append(fields,
			struct{ field, value string }{fmt.Sprintf("broker.domainCerts.files[%s]", ca), path})
	}
	// The data directory, checked with the SAME function as everything above: its
	// leading '~' was expanded first (expandHomePaths), and its absoluteness is required
	// per platform (validateContainer). Only the platform being loaded has one.
	if p.IsContainer() {
		fields = append(fields,
			struct{ field, value string }{platformKey(p) + ".dataDir", c.ContainerBlock(p).DataDir})
	}
	for _, f := range fields {
		if err := CheckHostPath(f.field, f.value); err != nil {
			return err
		}
	}
	return nil
}

// nodeNameRE is the rule for a node name (redundancy.primary.name, backup.name,
// monitor.name): lower-case letters, digits, '-' and '.'. A node name is the broker's
// routername and the <name> of its redundancy_group_node_<name>_* settings, which the
// broker splits on '_'; Solace documents lower-case letters and digits, and a group named
// with '-' and '.' was tested to form and fail over (the adoption round's answer 1B). An
// upper-case letter is refused, never lower-cased on load, so the file says exactly what
// is deployed.
var nodeNameRE = regexp.MustCompile(`^[a-z0-9.-]+$`)

// validNodeName holds one node name to nodeNameRE and to the module's host-name rule,
// ignoring an empty value: emptiness is requireAll's job, and a standalone file may leave
// every name out.
func validNodeName(field, value string) error {
	if value == "" {
		return nil
	}
	if nodeNameRE.MatchString(value) {
		// The name is also the container's host name, written into the compose file and the
		// quadlet unit: the module's RFC 1123 rule applies on top (a label that starts or ends
		// with '-', an empty label). The stricter of the two holds.
		if fe := workload.ValidHostName(value); fe != nil {
			return fe.At(field)
		}
		return nil
	}
	return fmt.Errorf("%s may hold only lower-case letters, digits, '-' and '.' (the value is not shown): it "+
		"is the broker's routername and the <name> of its redundancy_group_node_<name>_* settings, which the "+
		"broker splits on '_'. An upper-case letter is refused rather than lower-cased: write the name as it "+
		"is deployed", field)
}

// brokerUsernameRE is the rule for a CLI username: it starts with a lower-case letter,
// then lower-case letters, digits, '-' and '.', 1-32 characters in all -- the broker's own
// 32-character limit, held to the node-name rule (nodeNameRE) since the name becomes the
// <name> of its username_<name>_* settings, which the broker splits on '_'.
//
// Checked here rather than left to the broker, because the broker rejects it at CREATE
// time -- on a running deployment, after everything else has already been applied.
var brokerUsernameRE = regexp.MustCompile(`^[a-z][a-z0-9.-]{0,31}$`)

// envVarNameRE is the C-identifier shape Kubernetes requires of an environment variable
// name. It is NARROWER than brokerUsernameRE, which admits '.' and '-': those are legal in
// a Secret KEY but not in the variable envFrom projects it into, and the kubelet drops the
// ones that do not match rather than failing the pod.
var envVarNameRE = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// dnsLabelBodyRE is the Kubernetes DNS-1123 label charset and start/end rule
// (RFC 1123): lowercase alphanumerics and '-', starting and ending with an
// alphanumeric. Its length bound is validDNSLabel's (63, a Kubernetes object name).
// A value outside it could splice into the hand-built Secret/namespace YAML these
// fields reach by string concatenation (k8s/secrets.go, k8s/prep.go) or the CR
// (render/render.go): a newline plus "---" adds an extra document to the applied
// stream, and a bare colon breaks the mapping.
var dnsLabelBodyRE = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]*[a-z0-9])?$`)

// maxDNSLabelLen is the general Kubernetes object-name limit (a Secret,
// namespace, or CR name).
const maxDNSLabelLen = 63

// brokerPodSuffixShape is the longest thing the operator appends to kubernetes.name
// when deriving an object name: the pod's "-pubsubplus-<role letter>-0". Only its
// LENGTH is used, so the letter here stands for any role.
//
// It is spelled out rather than imported because internal/config must not depend on
// internal/k8s -- config is the leaf every platform package reads. The copy is the
// smaller cost, and TestPodNameSuffixMatchesTheConfigBound in internal/k8s is what
// stops the two drifting: it derives a real pod name and checks the length this
// constant claims.
const brokerPodSuffixShape = "-pubsubplus-p-0"

// BrokerPodSuffixShape exposes that suffix so internal/k8s can assert its own
// derivation still matches the bound applied here. An accessor rather than an exported
// constant: nothing outside a test has any business reading it, and a function makes
// that obvious at the call site.
func BrokerPodSuffixShape() string { return brokerPodSuffixShape }

// maxDNSSubdomainLen is the Kubernetes limit for a DNS-1123 SUBDOMAIN -- the rule
// the API applies to most object names, Secrets included.
const maxDNSSubdomainLen = 253

// dnsSubdomainRE is one or more DNS-1123 labels joined by single dots. It is the
// rule Kubernetes really enforces on a Secret name, as opposed to the stricter
// single-label rule a namespace or Service name must meet -- see the two callers
// in validateK8s for which fields get which and why.
var dnsSubdomainRE = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]*[a-z0-9])?(\.[a-z0-9]([a-z0-9-]*[a-z0-9])?)*$`)

// validDNSSubdomain checks one Kubernetes DNS-1123 subdomain, ignoring an empty
// value: every field that reaches it is optional, so an absent value stays legal
// and only a non-empty malformed one is rejected.
func validDNSSubdomain(field, value string) error {
	if value == "" {
		return nil
	}
	if len(value) > maxDNSSubdomainLen || !dnsSubdomainRE.MatchString(value) {
		return fmt.Errorf("%s %q is invalid: must be a Kubernetes DNS-1123 subdomain -- lowercase "+
			"alphanumerics, '-' and '.', each dot-separated part starting and ending with an "+
			"alphanumeric, at most %d characters", field, value, maxDNSSubdomainLen)
	}
	return nil
}

// validDNSLabel checks one Kubernetes DNS-1123 label, ignoring an empty value: the
// fields that reach it (operator.namespace, a watch namespace, a Secret reference's
// namespace) are optional or already required -- an absent value must stay legal, so
// only a non-empty malformed one is rejected here.
func validDNSLabel(field, value string) error {
	if value == "" {
		return nil
	}
	if len(value) > maxDNSLabelLen || !dnsLabelBodyRE.MatchString(value) {
		return fmt.Errorf("%s %q is invalid: must be a Kubernetes DNS-1123 label -- lowercase "+
			"alphanumerics and '-', starting and ending with an alphanumeric, at most %d characters",
			field, value, maxDNSLabelLen)
	}
	return nil
}

// secretKeyRE is the charset Kubernetes allows in a Secret (or ConfigMap) data key.
var secretKeyRE = regexp.MustCompile(`^[-._a-zA-Z0-9]+$`)

// validSecretKey checks one Secret data key against the rule the API itself applies
// (IsConfigMapKey): that charset, at most the subdomain length, and neither '.' nor
// anything starting with '..'. Unlike the DNS checks above it does not skip an empty
// value -- its one caller has already required it.
func validSecretKey(field, value string) error {
	if len(value) > maxDNSSubdomainLen || !secretKeyRE.MatchString(value) ||
		value == "." || strings.HasPrefix(value, "..") {
		return fmt.Errorf("%s %q is invalid: must be a Kubernetes Secret data key -- letters, digits, "+
			"'-', '_' and '.', not '.' and not starting with '..', at most %d characters",
			field, value, maxDNSSubdomainLen)
	}
	return nil
}

// CheckSecretKeyRef holds one Kubernetes Secret reference -- the namespace, name and data
// key a `kubectl get secret <name> -n <namespace> -o jsonpath={.data.<key>}` is built
// from -- to the grammar the API gives each. A value outside it never names a Secret that
// exists, and is worse than a failed read: a dash-led name or namespace is parsed by
// kubectl as a flag (`-A`, `--kubeconfig=/x`), and the key is spliced into a jsonpath
// expression. It is "config text must not choose what executes" applied to the
// arguments rather than to argv[0], and like execguard.Check it is enforced twice from this
// one definition: in Validate for replication.sites[].via.semp.passSecret, and again by
// internal/k8s's secret reader immediately before argv is built.
//
// prefix is prepended verbatim to each value's name, so it carries its own separator:
// Validate passes "replication.sites[1].via.semp.passSecret." and reports
// "replication.sites[1].via.semp.passSecret.namespace", while the reader, which has no
// field path, passes "secret " and reports "secret namespace".
func CheckSecretKeyRef(prefix, namespace, name, key string) error {
	for _, f := range []struct{ field, value string }{
		{"namespace", namespace},
		{"name", name},
		{"key", key},
	} {
		if strings.TrimSpace(f.value) == "" {
			return fmt.Errorf("%s%s must be set", prefix, f.field)
		}
	}
	// A namespace is a single LABEL and a Secret name the looser SUBDOMAIN, the same
	// split validateK8s makes for kubernetes.namespace and the Secret names it carries.
	if err := validDNSLabel(prefix+"namespace", namespace); err != nil {
		return err
	}
	if err := validDNSSubdomain(prefix+"name", name); err != nil {
		return err
	}
	return validSecretKey(prefix+"key", key)
}

// keyValueEntries is a named list of user-supplied "key: value" fragments, kept as
// a slice rather than a map so a failure message is deterministic.
type keyValueEntries struct {
	field   string
	entries []string
}

// requireKeyValue checks that each entry carries the "key: value" shape the
// renderer emits as a YAML mapping entry. The renderer quotes both halves, so any
// character is safe once the shape holds -- what cannot be recovered is an entry
// with no key at all.
func requireKeyValue(groups []keyValueEntries) error {
	for _, g := range groups {
		for i, entry := range g.entries {
			key, _, ok := strings.Cut(entry, ":")
			if !ok || strings.TrimSpace(key) == "" {
				return fmt.Errorf("%s[%d] = %q is not a \"key: value\" entry; write it as `key: value`", g.field, i, entry)
			}
		}
	}
	return nil
}

func (c *Config) validateK8s() error {
	// kubernetes.name, kubernetes.namespace and the image are the module's: required,
	// and held to its rules, before this runs. semp.adminPass is NOT required here,
	// unlike docker and podman: without it the CR references
	// kubernetes.secrets.credentials.existing, or names no Secret and lets the Solace
	// operator generate a random password (Config.AdminSecretName).
	//
	// A size is what the operator asks a StorageClass to provision. With custom volume
	// mounts the volumes already exist at whatever size they were created, so demanding
	// one would be demanding a number that changes nothing.
	if !c.K8s.Storage.UsesCustomMounts() {
		if missing := requireAll(map[string]string{
			"kubernetes.storage.msgNodeSize": c.K8s.Storage.MsgNodeSize,
		}); len(missing) > 0 {
			return missingErr(missing)
		}
	}
	// Ahead of validateStorage, whose class-and-mount message shows the class.
	if err := c.validateK8sCRValues(); err != nil {
		return err
	}
	if err := c.validateStorage(); err != nil {
		return err
	}
	if err := validDNSLabel("kubernetes.operator.namespace", c.K8s.Operator.Namespace); err != nil {
		return err
	}
	// The DERIVED names, not just the typed one. kubernetes.name is suffixed into
	// every object the operator creates, and the longest of those is the pod:
	// <name>-pubsubplus-<role>-0. Kubernetes stamps a pod's own name into the
	// statefulset.kubernetes.io/pod-name LABEL, and a label VALUE is capped at 63 --
	// so a name the module accepts on its own can still produce a pod the cluster
	// refuses, with an error naming a label nobody wrote.
	if n := len(c.K8s.Name) + len(brokerPodSuffixShape); n > maxDNSLabelLen {
		return fmt.Errorf("kubernetes.name is %d characters, which is too long once the operator's suffixes "+
			"are added: the derived pod name <name>%s would be %d characters, and Kubernetes copies a pod's name "+
			"into a label whose values stop at %d.\n  Use at most %d characters",
			len(c.K8s.Name), brokerPodSuffixShape, n, maxDNSLabelLen, maxDNSLabelLen-len(brokerPodSuffixShape))
	}
	if err := c.validateExistingSecretNames(); err != nil {
		return err
	}
	// Both halves or neither: a lone cert would build a Secret with no tls.key in it --
	// which the operator mounts, and the broker then fails to start a listener over.
	if (c.TLS.Cert == "") != (c.TLS.CertKey == "") {
		return errors.New("tls.cert and tls.certKey must be set together: the TLS Secret carries both, and one " +
			"without the other builds a Secret the broker cannot use. To point at a Secret that already exists, " +
			"set kubernetes.secrets.tls.existing alone and leave both of these unset")
	}
	if err := c.validateK8sSecretRefs(); err != nil {
		return err
	}
	if err := validUpdateStrategy(c.K8s.UpdateStrategy); err != nil {
		return err
	}
	if err := c.validateK8sIDs(); err != nil {
		return err
	}
	// The operator bundle's values and the CR's storage sizes are written into YAML
	// as-is (artifactvalues.go).
	if err := c.validateK8sArtifactValues(); err != nil {
		return err
	}
	if err := c.validateK8sService(); err != nil {
		return err
	}
	pl := c.K8s.Placement
	if err := requireKeyValue([]keyValueEntries{
		{"kubernetes.placement.labelsPrimary", pl.LabelsPrimary},
		{"kubernetes.placement.labelsBackup", pl.LabelsBackup},
		{"kubernetes.placement.labelsMonitor", pl.LabelsMonitor},
	}); err != nil {
		return err
	}
	if err := c.validateAdditionalUsers(K8s); err != nil {
		return err
	}
	return validatePlacementAffinity(pl)
}

// validateExistingSecretNames holds this tool's own two existing keys to the Secret-name
// rule the module holds credentials.existing and imagePull.existing to. An empty name is
// skipped: it names no Secret.
func (c *Config) validateExistingSecretNames() error {
	for _, f := range []struct{ field, value string }{
		{"kubernetes.secrets.tls.existing", c.K8s.Secrets.TLS.Existing},
		{"kubernetes.secrets.additionalUsers.existing", c.K8s.Secrets.AdditionalUsers.Existing},
	} {
		if f.value == "" {
			continue
		}
		if fe := workload.CheckSecretName(workload.SinkKubernetes, f.value); fe != nil {
			return fe.At(f.field)
		}
	}
	return nil
}

// validUpdateStrategy holds kubernetes.updateStrategy to the CR's two words.
func validUpdateStrategy(s string) error {
	switch s {
	case "automatedRolling", "manualPodRestart":
		return nil
	}
	return errors.New("kubernetes.updateStrategy must be automatedRolling or manualPodRestart (the value " +
		"is not shown)")
}

// validateK8sIDs refuses a security id of 0. The module holds each id to a plain number
// and each pair to "both or neither"; operator 1.4.2 reads 0 as its own default (1000001
// for a user, 1000002 for a group), or on OpenShift as "let the SCC assign one" -- never
// as root -- so a 0 in the file would not mean what it says.
func (c *Config) validateK8sIDs() error {
	for _, f := range []struct{ field, value, operatorDefault string }{
		{"kubernetes.securityContext.runAsUser", c.K8s.SecurityContext.RunAsUser, "1000001"},
		{"kubernetes.securityContext.fsGroup", c.K8s.SecurityContext.FSGroup, "1000002"},
		{"kubernetes.containerSecurity.runAsUser", c.K8s.ContainerSecurity.RunAsUser, "1000001"},
		{"kubernetes.containerSecurity.runAsGroup", c.K8s.ContainerSecurity.RunAsGroup, "1000002"},
	} {
		if f.value == "0" {
			return fmt.Errorf("%s is 0, which the operator reads as its default (%s, or an id the SCC assigns "+
				"on OpenShift), not as root: state the id you mean, or leave both ids of the pair unset (or "+
				"write default on both) for the operator's own", f.field, f.operatorDefault)
		}
	}
	return nil
}

// validateK8sService holds kubernetes.service to the rules this tool keeps beyond the
// module's: every port entry has a name, held to workload.ValidPortName (at most 15
// characters), since the operator copies the name to a port of the broker container;
// no two entries share a container port (targetPort, or port when it is 0), for the same
// reason; the MetalLB keys only with the LoadBalancer type; and no annotation with an
// empty key. The module's own rule on the port and protocol pair replaces the unique
// service port this tool checked before.
func (c *Config) validateK8sService() error {
	svc := c.K8s.Service
	containerPorts := make(map[int]int, len(svc.Ports))
	for i, sp := range svc.Ports {
		at := "kubernetes.service.ports[" + strconv.Itoa(i) + "]"
		if sp.Name == "" {
			return fmt.Errorf("%s.name is empty: the operator names a port of the broker container after it, so "+
				"every entry needs one, such as tcp-smf", at)
		}
		if fe := workload.ValidPortName(sp.Name); fe != nil {
			return fe.At(at + ".name")
		}
		target := sp.TargetPort
		if target == 0 {
			target = sp.Port
		}
		if prev, dup := containerPorts[target]; dup {
			return fmt.Errorf("%s has the same container port as kubernetes.service.ports[%d] (targetPort, or port "+
				"when targetPort is unset): the operator copies each entry to a port of the broker container, and "+
				"two entries cannot share one -- give each its own targetPort", at, prev)
		}
		containerPorts[target] = i
	}
	if svc.Type != "LoadBalancer" {
		for _, f := range []struct{ field, value string }{
			{"kubernetes.service.loadBalancer.ip", svc.LoadBalancer.IP},
			{"kubernetes.service.loadBalancer.ipPool", svc.LoadBalancer.IPPool},
		} {
			if f.value != "" {
				return fmt.Errorf("%s is set but kubernetes.service.type is not LoadBalancer: the MetalLB keys ask a "+
					"load balancer for an address, which no other Service type has. Remove the key, or set "+
					"kubernetes.service.type to LoadBalancer", f.field)
			}
		}
	}
	if _, empty := svc.Annotations[""]; empty {
		return errors.New("kubernetes.service.annotations has an entry with an empty key: write each annotation " +
			"as key: value")
	}
	return nil
}

// validateK8sCRValues holds the values of this tool's own Kubernetes keys that the CR
// writes bare (render.go): the service account, the storage class, the custom claims and
// the MetalLB pool, which names an IPAddressPool object (DNS-1123 subdomains, the rule
// Kubernetes gives those object names), the anti-affinity namespaces (DNS-1123 labels) and
// the MetalLB address (validLoadBalancerIPs). Empty values pass. The full and the light
// check both ask it, since the light remove pipes the CR into kubectl delete. No value is
// shown.
func (c *Config) validateK8sCRValues() error {
	k := c.K8s
	if err := crSubdomain("kubernetes.serviceAccount", k.ServiceAccount); err != nil {
		return err
	}
	if err := crSubdomain("kubernetes.storage.class", k.Storage.Class); err != nil {
		return err
	}
	for _, r := range []Role{Primary, Backup, Monitor} {
		claim, _ := k.Storage.CustomMountFor(r)
		if err := crSubdomain("kubernetes.storage.customVolumeMount."+r.Word(), claim); err != nil {
			return err
		}
	}
	for i, ns := range k.Placement.AntiAffinityNS {
		if err := crLabel(fmt.Sprintf("kubernetes.placement.antiAffinityNamespaces[%d]", i), ns); err != nil {
			return err
		}
	}
	if ip := k.Service.LoadBalancer.IP; ip != "" && !validLoadBalancerIPs(ip) {
		return errors.New("kubernetes.service.loadBalancer.ip is invalid (the value is not shown): it must be " +
			"one IP address, such as 192.0.2.10, or for a dual-stack Service one IPv4 and one IPv6 address " +
			"joined by a comma, as MetalLB's loadBalancerIPs annotation reads it")
	}
	return crSubdomain("kubernetes.service.loadBalancer.ipPool", k.Service.LoadBalancer.IPPool)
}

// crSubdomain holds one optional CR value to the DNS-1123 subdomain rule without showing
// it, unlike validDNSSubdomain, whose callers' messages show the value.
func crSubdomain(field, value string) error {
	if value == "" || len(value) <= maxDNSSubdomainLen && dnsSubdomainRE.MatchString(value) {
		return nil
	}
	return fmt.Errorf("%s is invalid (the value is not shown): it must be a Kubernetes DNS-1123 subdomain -- "+
		"lowercase alphanumerics, '-' and '.', each dot-separated part starting and ending with an "+
		"alphanumeric, at most %d characters", field, maxDNSSubdomainLen)
}

// crLabel holds one optional CR value to the DNS-1123 label rule without showing it,
// unlike validDNSLabel.
func crLabel(field, value string) error {
	if value == "" || len(value) <= maxDNSLabelLen && dnsLabelBodyRE.MatchString(value) {
		return nil
	}
	return fmt.Errorf("%s is invalid (the value is not shown): it must be a Kubernetes DNS-1123 label -- "+
		"lowercase alphanumerics and '-', starting and ending with an alphanumeric, at most %d characters",
		field, maxDNSLabelLen)
}

// validLoadBalancerIPs reports whether s is what MetalLB's loadBalancerIPs annotation
// reads: one IP address, or for a dual-stack Service one IPv4 and one IPv6 address joined
// by a comma. A zone (fe80::1%eth0) is refused: it is free text, and no Service address
// carries one.
func validLoadBalancerIPs(s string) bool {
	parts := strings.Split(s, ",")
	if len(parts) > 2 {
		return false
	}
	v4 := 0
	for _, p := range parts {
		a, err := netip.ParseAddr(p)
		if err != nil || a.Zone() != "" {
			return false
		}
		if a.Is4() {
			v4++
		}
	}
	return len(parts) == 1 || v4 == 1
}

// validateStorage enforces the one-storage-story rule and checks the claims.
//
// A broker node gets its data volume one of two ways: provisioned by the operator from a
// StorageClass, or mounted from a PersistentVolumeClaim that already exists. A file naming
// both is describing two, and which one the operator honours is not something this tool
// should guess on the operator's behalf -- so it is refused rather than resolved.
func (c *Config) validateStorage() error {
	st := c.K8s.Storage
	if !st.UsesCustomMounts() {
		return nil
	}

	if st.Class != "" {
		return fmt.Errorf("kubernetes.storage.class and kubernetes.storage.customVolumeMount cannot both be set: "+
			"a storage class asks the operator to PROVISION a volume, a custom mount hands it one that already "+
			"exists, and the CRD does not say which wins.\n"+
			"  Drop kubernetes.storage.class to use the custom claim(s), or drop customVolumeMount to provision "+
			"from %q", st.Class)
	}

	// Keys are the canonical role words. An unknown key is a typo, and a typo here is the
	// dangerous kind: the role it was meant for falls back to default provisioning,
	// quietly, on a broker whose storage someone deliberately took control of.
	known := map[string]bool{}
	for _, r := range []Role{Primary, Backup, Monitor} {
		known[r.Word()] = true
	}
	for key, claim := range st.CustomVolumeMount {
		if !known[key] {
			return fmt.Errorf("kubernetes.storage.customVolumeMount.%s is not a role: expected one of %s",
				key, strings.Join(RoleNames(), ", "))
		}
		if strings.TrimSpace(claim) == "" {
			return fmt.Errorf("kubernetes.storage.customVolumeMount.%s is empty: name the PersistentVolumeClaim "+
				"to mount, or remove the key", key)
		}
	}

	// Every role in the redundancy group, or none. A half-covered HA group is far more
	// likely to be a mistyped key than a deliberate mix, and the failure mode is silent:
	// the uncovered node provisions from the cluster default and nothing says so.
	//
	// Roles OUTSIDE the group are ignored rather than refused -- a backup entry in a
	// standalone file describes a node that does not exist, which is harmless and is
	// exactly what a file switched from HA to standalone looks like.
	var missing []string
	for _, r := range c.redundancyRoles() {
		if _, ok := st.CustomMountFor(r); !ok {
			missing = append(missing, "kubernetes.storage.customVolumeMount."+r.Word())
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("customVolumeMount must cover every node in the redundancy group or none of them; "+
			"missing: %s.\n"+
			"  A role left out is provisioned from the cluster's default StorageClass instead, which is not "+
			"something a half-finished list should decide silently", strings.Join(missing, ", "))
	}
	return nil
}

// redundancyRoles is the set of broker nodes this config actually deploys.
func (c *Config) redundancyRoles() []Role {
	if c.RedundancyEnabled() {
		return []Role{Primary, Backup, Monitor}
	}
	return []Role{Primary}
}

// accessLevels are the broker's global access levels, in increasing order of
// privilege. The value reaches the broker as a username_<user>_globalaccesslevel
// setting (containers) or a `global-access-level` CLI attribute (k8s), so an invalid
// one is a user the broker declines to create -- checked here where the field can be
// named.
var accessLevels = map[string]bool{
	"none": true, "read-only": true, "mesh-manager": true, "read-write": true, "admin": true,
}

// accessLevelList is the enum for error messages, in the same order.
const accessLevelList = "'none', 'read-only', 'mesh-manager', 'read-write' or 'admin'"

// foldToEnvVar upper-cases a username and folds every character an environment
// variable name cannot carry to '_' -- the same mapping render's
// ContainerSecret.EnvVar applies to the whole secret name when docker sources a
// compose secret from the host environment. It exists here only to detect the
// collision that mapping can create; the rendering itself stays in render, and
// config must not import it (render depends on config). A small package-local copy.
func foldToEnvVar(name string) string {
	var b strings.Builder
	for _, r := range strings.ToUpper(name) {
		if (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			continue
		}
		b.WriteByte('_')
	}
	return b.String()
}

// checkCredentialChars rejects a control character (unicode.IsControl: this
// covers Unicode's control category, not just the ASCII set
// execguard.IsControl checks, since a secret can carry any encoding) in one secret value. An empty
// value is left alone -- emptiness is requireAll's or the caller's own job, not
// this check's. The message names the field and the byte offset of the
// offending character but never the value itself, or even the character: these
// are secrets, and this repo's rule is that reports say set/MISSING and never
// echo one.
func checkCredentialChars(field, value string) error {
	if i := strings.IndexFunc(value, unicode.IsControl); i >= 0 {
		return fmt.Errorf("%s contains a control character at byte offset %d; remove it "+
			"(the value is a secret and is not shown)", field, i)
	}
	return nil
}

// validateCredentialChars checks every top-level secret that reaches a curl
// config fed on stdin (broker.sempCurl -> curlConfigLine, semp.go) or an
// equivalent line-oriented consumer: curlConfigLine escapes a quote and a
// backslash but not a newline, so a credential carrying one breaks out of its
// line before the request is even sent. Rejecting it here -- rather than
// escaping harder in curlConfigLine -- means the value never reaches that
// shape at all. semp.additionalUsers passwords get the same check inline in
// validateAdditionalUsers, where the per-user field name is already at hand.
func (c *Config) validateCredentialChars() error {
	for _, f := range []struct{ field, value string }{
		{"semp.adminPass", c.SEMP.AdminPass},
		{"semp.monitorPass", c.SEMP.MonitorPass},
		{"redundancy.psk", c.Redundancy.PSK},
		{"tls.certPassphrase", c.TLS.CertPassphrase},
		{"image.pass", c.Image.Pass}, // reaches `login --password-stdin`; one rule for every secret
	} {
		if err := checkCredentialChars(f.field, f.value); err != nil {
			return err
		}
	}
	return nil
}

// replTransports is the transport vocabulary, and replTransportList is how an error
// spells it. Three words: `encrypted` is the DMR name for ssl and is refused by name
// rather than quietly accepted, so an env file cannot carry a fourth spelling the
// renderer would have to decide about.
var replTransports = map[string]bool{
	TransportPlainText:  true,
	TransportCompressed: true,
	TransportSSL:        true,
}

const replTransportList = "plainText, compressed or ssl"

// validateReplication checks the DR block. The whole section is optional -- most
// deployments have no pair -- but a partially written one is an error rather than a
// half-configured switchover waiting to happen.
//
// What is NOT checked here is a site's `via`: it says how to reach a site when it is
// the MATE, and only the switch command ever needs it. Requiring it at load would
// refuse a file that configures replication perfectly well for the local-only command,
// so the switch checks both sites' blocks in its own preflight instead, before any
// mutation. An EMPTY `via:` is accepted for the same reason and not as a preference: a
// block with neither child decodes to the zero value, which is indistinguishable from an
// absent key, so there is nothing here to tell the two apart (validateReplVia).
func (c *Config) validateReplication() error {
	r := c.Replication
	if !r.Configured() {
		return nil
	}
	if len(r.Sites) != 2 {
		return fmt.Errorf("replication.sites must hold exactly 2 entries, one per site (got: %d). "+
			"Replication is a pair; omit the whole replication: section if this broker has no DR mate",
			len(r.Sites))
	}

	seenRouter := make(map[string]int, 4)
	seenVRN := make(map[string]int, 2)
	for i, s := range r.Sites {
		field := fmt.Sprintf("replication.sites[%d]", i)
		if strings.TrimSpace(s.VirtualRouterName) == "" {
			return fmt.Errorf("%s.virtualRouterName must be set: it is the site's key, referenced by "+
				"replication.vpns[].activeAt, and the operand the mate is given as "+
				"`replication mate virtual-router-name`", field)
		}
		if j, dup := seenVRN[s.VirtualRouterName]; dup {
			return fmt.Errorf("%s.virtualRouterName %q is the same as replication.sites[%d]'s: the two "+
				"sites must be distinguishable", field, s.VirtualRouterName, j)
		}
		seenVRN[s.VirtualRouterName] = i

		if len(s.RouterNames) == 0 {
			return fmt.Errorf("%s.routerNames must list at least one name: it is matched against the "+
				"broker's own `show router-name` so it can find itself in this file. List every node "+
				"of the site's HA group, since the backup node reports its own name", field)
		}
		for k, n := range s.RouterNames {
			if strings.TrimSpace(n) == "" {
				return fmt.Errorf("%s.routerNames[%d] must not be empty", field, k)
			}
			if j, dup := seenRouter[n]; dup {
				return fmt.Errorf("%s.routerNames[%d] %q is already declared by replication.sites[%d]: "+
					"a router belongs to one site, and an overlap would leave a broker unable to tell "+
					"which end of the pair it is", field, k, n, j)
			}
			seenRouter[n] = i
		}

		if err := validateReplEndpoints(field, s.Endpoints); err != nil {
			return err
		}
		if err := validateReplVia(field, s.Via); err != nil {
			return err
		}
	}

	seenVPN := make(map[string]bool, len(r.VPNs))
	for i, v := range r.VPNs {
		field := fmt.Sprintf("replication.vpns[%d]", i)
		if strings.TrimSpace(v.Name) == "" {
			return fmt.Errorf("%s.name must be set", field)
		}
		if seenVPN[v.Name] {
			return fmt.Errorf("%s.name %q is listed twice; each VPN appears once", field, v.Name)
		}
		seenVPN[v.Name] = true
		if _, ok := seenVRN[v.ActiveAt]; !ok {
			return fmt.Errorf("%s.activeAt %q names no site: it must be one of the declared "+
				"virtualRouterName values (%s), not a router name", field, v.ActiveAt,
				strings.Join(sortedKeys(seenVRN), ", "))
		}
	}
	return nil
}

// validateReplEndpoints checks one site's mate addresses. The two-per-transport ceiling
// is the software grammar's; an appliance takes only one, but which platform a site runs
// is not in the file and must not be -- the broker knows, so the renderer refuses an
// unrenderable set at apply time, when the CLI banner has said what the target is.
func validateReplEndpoints(field string, eps []ReplEndpoint) error {
	if len(eps) == 0 {
		return fmt.Errorf("%s.endpoints must list at least one address: it is how the other broker "+
			"dials this site, and a site with none is unreachable for replication", field)
	}
	perTransport := make(map[string]int, 3)
	// seen keys the NORMALISED triple, so `plain-text` written out and left blank count
	// as the same address rather than two. A duplicate is refused rather than quietly
	// de-duplicated, because it is a typo in a file that is byte-identical at both sites
	// and the operator should see it once instead of wondering later why a count differs.
	//
	// It matters more than a tidiness rule: `broker configure data-replication` decides
	// whether the mate needs converging by comparing the file's endpoint set against what
	// the broker reports, and the broker reports each address ONCE. A file listing one
	// address twice therefore never compares equal, so every run would decide the mate
	// differs, shut replication down on every VPN on the broker to rewrite identical mate
	// lines, and do it again on the next run -- an outage per invocation, forever.
	seen := make(map[string]int, len(eps))
	for k, e := range eps {
		ef := fmt.Sprintf("%s.endpoints[%d]", field, k)
		if strings.TrimSpace(e.Host) == "" {
			return fmt.Errorf("%s.host must be set", ef)
		}
		if e.Port < 1 || e.Port > 65535 {
			return fmt.Errorf("%s.port must be between 1 and 65535 (got: %d)", ef, e.Port)
		}
		t := e.Transport
		if t == "" {
			t = TransportPlainText // the CLI's own default for an unqualified entry
		}
		if !replTransports[t] {
			return fmt.Errorf("%s.transport must be %s (got: %q). `encrypted` is the routing name for "+
				"the same thing; use ssl", ef, replTransportList, e.Transport)
		}
		key := fmt.Sprintf("%s|%d|%s", strings.TrimSpace(e.Host), e.Port, t)
		if first, dup := seen[key]; dup {
			return fmt.Errorf("%s repeats the address already given as %s.endpoints[%d] "+
				"(%s:%d over %s). Each endpoint must be distinct: the broker reports an address "+
				"once, so a repeated one makes `broker configure data-replication` read the mate "+
				"as different on every run and shut replication down on every VPN to rewrite the "+
				"same lines", ef, field, first, e.Host, e.Port, t)
		}
		seen[key] = k

		perTransport[t]++
		if perTransport[t] > 2 {
			return fmt.Errorf("%s: replication accepts at most 2 addresses per transport, and %q has "+
				"%d", field, t, perTransport[t])
		}
	}
	return nil
}

// validateReplVia checks a site's access block when it has one. Exactly one mechanism,
// because the key present IS the choice -- there is no separate name to disagree with it.
func validateReplVia(field string, v ReplVia) error {
	switch {
	case v.Kubernetes != nil && v.SEMP != nil:
		return fmt.Errorf("%s.via declares both kubernetes and semp: name one, since the key that is "+
			"present is the mechanism", field)
	case v.Kubernetes != nil:
		k := v.Kubernetes
		at := field + ".via.kubernetes"
		// The same three client keys as the kubernetes section, held to the module's
		// client rules: cli empty (kubectl), kubectl or oc; the context file a host path
		// not starting with '-'; the context one word.
		if err := (kube.Config{CLI: k.CLI, ContextFile: k.ContextFile, Context: k.Context}).Check(); err != nil {
			return siteClientError(at, err)
		}
		if strings.TrimSpace(k.Namespace) == "" {
			return fmt.Errorf("%s.namespace must be set", at)
		}
		if strings.TrimSpace(k.Name) == "" {
			return fmt.Errorf("%s.name must be set: the mate's PubSubPlusEventBroker name, which its pod is "+
				"named after", at)
		}
		// Both reach the cluster CLI's command line, as -n and in the pod name.
		if err := validDNSLabel(at+".namespace", k.Namespace); err != nil {
			return err
		}
		if err := validDNSLabel(at+".name", k.Name); err != nil {
			return err
		}
	case v.SEMP != nil:
		return validateReplViaSEMP(field, v.SEMP)
	}
	// A `via:` with neither child decodes to the zero value, indistinguishable from an
	// absent key -- so an empty block is accepted here and the switch command's own
	// preflight is what reports a site it cannot reach.
	return nil
}

// siteClientError names, in a refusal of kube.Config.Check, the site key a field of the
// module's client config stands for: Config.CLI is <at>.cli, and so on.
func siteClientError(at string, err error) error {
	msg := err.Error()
	for _, f := range []struct{ field, key string }{
		{"Config.ContextFile", ".contextFile"},
		{"Config.Context", ".context"},
		{"Config.CLI", ".cli"},
	} {
		if rest, ok := strings.CutPrefix(msg, f.field); ok {
			return errors.New(at + f.key + rest)
		}
	}
	return fmt.Errorf("%s: %w", at, err)
}

// validateReplViaSEMP checks the SEMP leg, including the credential. There is no stdin
// prompt, so a missing source is a config error on every path rather than a question
// nobody can answer under --no-prompt.
func validateReplViaSEMP(field string, s *ReplViaSEMP) error {
	if strings.TrimSpace(s.Host) == "" {
		return fmt.Errorf("%s.via.semp.host must be set, and it is not derived from endpoints: "+
			"replication runs over the message backbone, so a reachable replication endpoint proves "+
			"nothing about SEMP reachability", field)
	}
	if s.Port < 1 || s.Port > 65535 {
		return fmt.Errorf("%s.via.semp.port must be between 1 and 65535 (got: %d)", field, s.Port)
	}
	set := 0
	if s.Pass != "" {
		set++
	}
	if s.PassEnv != "" {
		set++
	}
	if s.PassSecret != nil {
		set++
	}
	if set == 0 {
		return fmt.Errorf("%s.via.semp needs the mate's admin password: set pass, or point passEnv at "+
			"an environment variable, or name a Kubernetes Secret in passSecret. There is no prompt for "+
			"it", field)
	}
	if set > 1 {
		return fmt.Errorf("%s.via.semp declares more than one of pass, passEnv and passSecret: use one, "+
			"so which value reaches the mate is never a precedence question", field)
	}
	if s.PassSecret != nil {
		if err := CheckSecretKeyRef(field+".via.semp.passSecret.", s.PassSecret.Namespace,
			s.PassSecret.Name, s.PassSecret.Key); err != nil {
			return err
		}
	}
	// Same reasoning as validateCredentialChars: this value reaches a curl config on
	// stdin, where a newline breaks out of its line before the request is sent.
	return checkCredentialChars(field+".via.semp.pass", s.Pass)
}

// sortedKeys renders a set as a stable, readable list for an error message.
func sortedKeys(m map[string]int) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// validateAdditionalUsers checks the extra CLI users in semp.additionalUsers, which every
// platform carries but delivers differently: containers mount each password as a file,
// while Kubernetes puts both password and access level in the pod environment from a
// dedicated Secret (<kubernetes.name>-additional-users, projected via
// spec.extraEnvVarsSecret) -- so on both platforms the user exists from the broker's first
// boot, with nothing to run afterwards. Access level is required rather than defaulted --
// silently choosing someone's permissions is not a default worth having. p selects the
// platform-specific rules; only the k8s path constrains the USERNAME, since the kubelet's
// envFrom projection silently drops any Secret key that is not a valid environment
// variable name.
func (c *Config) validateAdditionalUsers(p Platform) error {
	seen := make(map[string]bool, len(c.SEMP.AdditionalUsers))
	folded := make(map[string]string, len(c.SEMP.AdditionalUsers))
	for i, u := range c.SEMP.AdditionalUsers {
		field := fmt.Sprintf("semp.additionalUsers[%d]", i)
		if strings.TrimSpace(u.Username) == "" {
			return fmt.Errorf("%s.username must be set", field)
		}
		if err := checkBrokerUsername(field, u.Username); err != nil {
			return err
		}
		if u.Username == AdminUser || u.Username == MonitorUser {
			return fmt.Errorf("%s.username %q is a built-in user: admin has semp.adminPass and monitor has "+
				"semp.monitorPass -- additionalUsers is for users beyond those", field, u.Username)
		}
		if seen[u.Username] {
			return fmt.Errorf("%s.username %q is listed twice; each user appears once", field, u.Username)
		}
		seen[u.Username] = true
		// Two users differing only in separator style are distinct to the broker but
		// fold to ONE docker host variable name (render's ContainerSecret.EnvVar maps
		// every non-alphanumeric to '_' and uppercases), which would feed one user's
		// password to both. Caught here, where both offending fields can be named,
		// rather than silently at deploy time.
		//
		// CONTAINERS ONLY, as the message itself says. Kubernetes delivers these as
		// Secret keys projected one-to-one into the environment, with no folding at all,
		// so a fold there would refuse a configuration that works (and the username rule
		// on Kubernetes has refused a '.' or '-' before this point anyway).
		key := foldToEnvVar(u.Username)
		if other := folded[key]; p.IsContainer() && other != "" {
			return fmt.Errorf("%s.username %q collides with %q: they differ only in '.' and '-', which "+
				"become the same host environment variable (...%s...) for docker's compose secrets -- rename "+
				"one", field, u.Username, other, key)
		}
		folded[key] = u.Username
		if !accessLevels[u.AccessLevel] {
			return fmt.Errorf("%s.accessLevel must be %s (got: %q)", field, accessLevelList, u.AccessLevel)
		}
		if u.Password == "" {
			return fmt.Errorf("%s.password must not be empty; set it, or point %s.passwordEnv at an "+
				"environment variable holding it", field, field)
		}
		if err := checkCredentialChars(field+".password", u.Password); err != nil {
			return err
		}
		// Kubernetes delivers these users through a Secret that the CR names in
		// spec.extraEnvVarsSecret, so every key in it becomes an environment variable in
		// the broker container. The kubelet SKIPS keys that are not valid environment
		// variable names -- silently, bar one pod event -- so a username carrying '.' or
		// '-' would produce a user with no password, or no user at all, with nothing in
		// the deploy to say so. The Secret key itself would be legal; it is the envFrom
		// projection that drops it.
		//
		// Containers are unaffected: they mount the password as a FILE and only the
		// access level rides the environment, so the wider brokerUsernameRE above still
		// holds there. This is the one rule that differs by platform, which is why it is here
		// rather than in the shared loop above.
		if p == K8s && !envVarNameRE.MatchString(u.Username) {
			return fmt.Errorf("%s.username %q cannot be used on Kubernetes: it becomes the environment "+
				"variables username_%s_password and username_%s_globalaccesslevel, and Kubernetes "+
				"silently DROPS environment variables whose names are not letters, digits and "+
				"underscores (starting with a letter or underscore) -- the user would be created "+
				"without a password, or not at all. Rename it, or drop the '.'/'-'", field,
				u.Username, u.Username, u.Username)
		}
	}
	return nil
}

// checkBrokerUsername holds one additional user's name, at field (semp.additionalUsers[i]),
// to brokerUsernameRE.
func checkBrokerUsername(field, name string) error {
	if brokerUsernameRE.MatchString(name) {
		return nil
	}
	return fmt.Errorf("%s.username is invalid (the value is not shown): it must start with a lower-case "+
		"letter, then lower-case letters, digits, '-' or '.', and be 1-32 characters. The name becomes the "+
		"<name> of the broker settings username_<name>_*, which the broker splits on '_', and the broker "+
		"would otherwise reject it at CREATE time, on a running deployment. An upper-case letter is "+
		"refused rather than lower-cased", field)
}

// nodeMatchOperators are the node-label match operators Kubernetes accepts. The
// value reaches the manifest unquoted as a bare enum, so it is checked here.
var nodeMatchOperators = map[string]bool{
	"In": true, "NotIn": true, "Exists": true, "DoesNotExist": true, "Gt": true, "Lt": true,
}

// validatePlacementAffinity checks the additive affinity blocks. It deliberately
// does not police weight bounds, matching the existing laxness on
// antiAffinityWeight -- what it catches is a value the API server would reject
// with a far less obvious message, or a term with no topology to spread over.
func validatePlacementAffinity(pl Placement) error {
	for i, term := range pl.NodeAffinity.Preferred {
		if err := validateMatchExprs(fmt.Sprintf("kubernetes.placement.nodeAffinity.preferred[%d].match", i), term.Match); err != nil {
			return err
		}
	}
	if err := validateMatchExprs("kubernetes.placement.nodeAffinity.required", pl.NodeAffinity.Required); err != nil {
		return err
	}
	for _, group := range []struct {
		field string
		terms []PodAffinityTerm
	}{
		{"kubernetes.placement.podAffinity", pl.PodAffinity},
		{"kubernetes.placement.podAntiAffinity", pl.PodAntiAffinity},
	} {
		for i, term := range group.terms {
			if strings.TrimSpace(term.TopologyKey) == "" {
				return fmt.Errorf("%s[%d].topologyKey must be set (e.g. kubernetes.io/hostname)", group.field, i)
			}
		}
	}
	return nil
}

func validateMatchExprs(field string, exprs []NodeMatchExpr) error {
	for i, e := range exprs {
		if strings.TrimSpace(e.Key) == "" {
			return fmt.Errorf("%s[%d].key must be set", field, i)
		}
		if err := checkMatchOperator(fmt.Sprintf("%s[%d].operator", field, i), e.Operator); err != nil {
			return err
		}
		needsValues := e.Operator == "In" || e.Operator == "NotIn" || e.Operator == "Gt" || e.Operator == "Lt"
		if needsValues && len(e.Values) == 0 {
			return fmt.Errorf("%s[%d].values must not be empty for operator %s", field, i, e.Operator)
		}
	}
	return nil
}

// checkMatchOperator holds one node-affinity match operator to the enum Kubernetes takes.
// The CR writes it bare (render.writeMatchExprs), so the light check asks it too
// (validateLightMatchOperators).
func checkMatchOperator(field, op string) error {
	if nodeMatchOperators[op] {
		return nil
	}
	return fmt.Errorf("%s is invalid (the value is not shown): expected In, NotIn, Exists, DoesNotExist, Gt "+
		"or Lt", field)
}

// validateK8sSecretRefs refuses the credential and Secret-name combinations Kubernetes
// cannot deliver. Everything else about the Secrets the CR names has a working state --
// built from the material under the derived name, referenced by
// kubernetes.secrets.<kind>.existing, or (the credentials) generated by the operator --
// so these are the only refusals:
//
//   - material and an existing name for one kind. The module refuses it for the
//     image-pull Secret; this tool refuses it for the credentials, the TLS and the
//     additional users' Secrets. Which one the operator meant is not a guess to make.
//   - a monitor password or a pre-shared key with no admin password. Both are entries of
//     the Secret this tool builds from semp.adminPass; without it this tool builds no
//     Secret, and one it only references, or one the operator generates, is not one it
//     writes into. Refusing beats dropping them: a key the env file sets and the broker
//     never receives is the silent kind of wrong.
//   - a kubernetes.secrets.credentials.existing in the operator's own names for this
//     broker. The operator generates those Secrets, owns them and deletes them with the
//     broker, so the next deploy after `broker remove` finds the Secret gone.
//   - two of the Secrets the CR names resolving to one name. One Secret cannot be two of
//     these.
func (c *Config) validateK8sSecretRefs() error {
	sec := c.K8s.Secrets
	// The derived name is the one this tool would build: the real name once kubernetes.name
	// is set, the placeholder only when it is empty (that gap is refused on its own).
	base := c.K8s.Name
	if base == "" {
		base = "<kubernetes.name>"
	}
	for _, k := range []struct {
		field, material, gives, derived string
		both                            bool
	}{
		{"kubernetes.secrets.credentials.existing", "semp.adminPass (or semp.adminPassEnv)", "gives", "-admin",
			c.ManagesAdminSecret() && sec.Credentials.Existing != ""},
		{"kubernetes.secrets.tls.existing", "tls.cert and tls.certKey", "give", "-tls",
			c.ManagesTLSSecret() && sec.TLS.Existing != ""},
		{"kubernetes.secrets.additionalUsers.existing", "semp.additionalUsers", "gives", "-additional-users",
			c.ManagesAdditionalUsersSecret() && sec.AdditionalUsers.Existing != ""},
	} {
		if k.both {
			return fmt.Errorf("%s names a Secret while %s also %s the material to build one: keep one -- "+
				"remove the material to use the named Secret, or remove the name to have this tool build %s "+
				"from the material", k.field, k.material, k.gives, base+k.derived)
		}
	}
	if !c.ManagesAdminSecret() {
		if c.SEMP.MonitorPass != "" || c.SEMP.MonitorPassEnv != "" {
			return errors.New("semp.monitorPass is set but semp.adminPass is not: on Kubernetes the monitor password " +
				"is an entry of the credentials Secret this tool builds from semp.adminPass, and without it this tool " +
				"builds none -- a Secret named in kubernetes.secrets.credentials.existing is never written to.\n" +
				"  Set semp.adminPass (or semp.adminPassEnv), or drop semp.monitorPass/semp.monitorPassEnv and the " +
				"operator generates the monitor password itself")
		}
		if c.PSKConfigured() {
			return errors.New("redundancy.psk is set but semp.adminPass is not: on Kubernetes the pre-shared key is " +
				"an entry of the credentials Secret this tool builds from semp.adminPass, and without it this tool " +
				"builds none -- a Secret named in kubernetes.secrets.credentials.existing is never written to.\n" +
				"  Set semp.adminPass (or semp.adminPassEnv), or drop redundancy.psk/redundancy.pskEnv and the " +
				"operator generates and distributes a key itself")
		}
	}
	if name, prefix := sec.Credentials.Existing, c.K8s.Name+operatorObjectInfix; name != "" && c.K8s.Name != "" &&
		strings.HasPrefix(name, prefix) {
		return fmt.Errorf("kubernetes.secrets.credentials.existing is one of the names the Solace operator gives "+
			"its own objects for this broker (%s...): it generates and owns those Secrets and deletes them with the "+
			"broker, so the next deploy after `broker remove` would find this one gone.\n"+
			"  Copy it under a name of your own and name the copy, or leave the key unset and let the operator "+
			"manage it", prefix)
	}
	refs := []struct{ field, name string }{
		{"the credentials Secret", c.AdminSecretName()},
		{"the TLS Secret", c.TLSServerSecretName()},
		{"the image-pull Secret", c.ImagePullSecretName()},
		{"the additional users' Secret", c.AdditionalUsersSecretName()},
	}
	for i := range refs {
		for j := i + 1; j < len(refs); j++ {
			if refs[i].name != "" && refs[i].name == refs[j].name {
				return fmt.Errorf("%s and %s are the same Secret %q: the CR would reference one Secret for both, and "+
					"one Secret cannot carry both sets of keys.\n  Name them apart in kubernetes.secrets",
					refs[i].field, refs[j].field, refs[i].name)
			}
		}
	}
	return nil
}

// pskValue is the pre-shared key however it was supplied -- literally, or through the
// environment variable pskEnv names. Load resolves pskEnv into PSK before validation, so
// this reads PSK first and falls back to the variable's NAME only to answer "was one
// configured at all", which is what the container requirement actually asks.
func (c *Config) pskValue() string {
	if c.Redundancy.PSK != "" {
		return c.Redundancy.PSK
	}
	return c.Redundancy.PSKEnv
}

// validateContainerPSK enforces the one credential this tool will not invent.
//
// The asymmetry with Kubernetes is the operator's rather than a preference: there the Solace
// operator generates a key and distributes it to the pods it owns, so an empty one is a
// legitimate deployment. Nothing does that for three container hosts -- each reads its own
// env file -- so a key one host invented is a key the other two never see, and the group
// fails to form with no obvious cause.
//
// This tool used to generate one on the first HA deploy and write it back into the env file.
// That is gone: it only ever ran on one host, the value still had to be copied to the other
// two by hand, and a deploy that edits the file it was handed is a surprise on a file that
// may be version-controlled or templated. So the key is the operator's to make, and the
// message has to hand them the command rather than just naming the field.
func (c *Config) validateContainerPSK(p Platform) error {
	if strings.TrimSpace(c.pskValue()) != "" {
		return nil
	}
	return fmt.Errorf("redundancy.psk must be set when redundancy.enabled is true on %s.\n"+
		"  Generate one:  openssl rand -base64 32\n"+
		"  Then put the SAME value in the env file on all three hosts -- a group whose members "+
		"hold different keys never forms.\n"+
		"  (On Kubernetes this key is optional: the Solace operator generates and distributes "+
		"its own when it is left empty.)", platformKey(p))
}

func (c *Config) validateContainer(p Platform) error {
	key := platformKey(p)
	cb := c.ContainerBlock(p)
	// The image, the name and the run user are the module's, checked before this runs.
	req := map[string]string{
		"semp.adminPass": c.SEMP.AdminPass,
		key + ".dataDir": cb.DataDir,
	}
	// redundancy.primary.name is NOT here. In standalone it is optional: there is one
	// node, it is always this host, and FillStandaloneNodeName supplies the host's own
	// hostname as the routername when the env file leaves it out (CheckFilledNodeName
	// holds that one to the rule). In HA it is mandatory, below, with the other two.
	if c.RedundancyEnabled() {
		// The pre-shared key gets its own error rather than joining req below, because the
		// generic "these fields must not be empty" tells an operator nothing about what to
		// do, and this is the one field where nothing else will do it for them.
		if err := c.validateContainerPSK(p); err != nil {
			return err
		}
		// Every name is required in HA, and cannot be defaulted the way the standalone
		// one is: each is the KEY of that node's entry in the group table EVERY host
		// renders (redundancy_group_node_<name>_connectvia). A host knows its own
		// hostname and no other machine's, so a guess here would build a table the other
		// two hosts do not agree with, and the group would never form.
		req["redundancy.primary.name"] = c.Redundancy.Primary.Name
		req["redundancy.primary.addr"] = c.Redundancy.Primary.Addr
		req["redundancy.backup.name"] = c.Redundancy.Backup.Name
		req["redundancy.backup.addr"] = c.Redundancy.Backup.Addr
		req["redundancy.monitor.name"] = c.Redundancy.Monitor.Name
		req["redundancy.monitor.addr"] = c.Redundancy.Monitor.Addr
	}
	if missing := requireAll(req); len(missing) > 0 {
		return missingErr(missing)
	}

	// A certificate with no key cannot produce the bundle a container mounts, and the
	// reverse produces no TLS at all: every container site keys on TLS.Cert alone -- the
	// compose secret, the quadlet secret, the configsync/matelink pairs -- so a lone
	// certKey would give no error, no warning and no TLS.
	if (c.TLS.Cert == "") != (c.TLS.CertKey == "") {
		return fmt.Errorf("tls.cert and tls.certKey must be set together: on %s the server certificate is "+
			"delivered as ONE file containing the private key followed by the certificate, so both halves are "+
			"needed (set the missing one, or unset both to deploy without broker TLS)", key)
	}

	// The data dir must be ABSOLUTE, and it is the one host path that is required to
	// be rather than being resolved against the env file's directory like the rest
	// (hostpath.go, rebaseHostPaths). It is the host side of a bind mount, so a bare
	// relative value is read by podman as the name of a NAMED VOLUME and would mount an
	// empty volume over the broker's data with no error; and it is the target of
	// `rm -rf` on `remove broker --delete-data` (container.Manager.purgeData), so
	// silently changing which directory a recursive delete points at is not a fix.
	if err := validDataDir(key, cb.DataDir); err != nil {
		return err
	}

	for _, f := range []struct{ field, value string }{
		{"redundancy.primary.name", c.Redundancy.Primary.Name},
		{"redundancy.backup.name", c.Redundancy.Backup.Name},
		{"redundancy.monitor.name", c.Redundancy.Monitor.Name},
	} {
		if err := validNodeName(f.field, f.value); err != nil {
			return err
		}
	}
	// The tier decides HOW MANY cpus the broker gets; resources.cpuset decides which. A
	// set of the wrong size silently resizes the broker, which is the one mistake the
	// tier exists to prevent -- and it is invisible afterwards, since nothing downstream
	// compares the two. The module has held the set to its grammar already.
	if s, want := cb.Resources.CPUSet, c.Scaling.CPU; s != "" && want != "" {
		n, err := strconv.Atoi(want)
		if err == nil && cpuSetCount(s) != n {
			return fmt.Errorf("%s.resources.cpuset names %d cpus, but scaling.maxConnections %d sizes this broker "+
				"for %d: list exactly %d cpu ids (which ones is yours to choose, e.g. %s)", key, cpuSetCount(s),
				c.Scaling.MaxConnections, n, n, cpuSetRange(want))
		}
	}
	// The monitor's own cpu, this tool's key: the same grammar, and a fixed count, since
	// it arbitrates quorum rather than carrying the tier's load.
	if s := cb.Resources.MonitorCPUSet; s != "" {
		if fe := workload.ValidCPUSet(s); fe != nil {
			return fe.At(key + ".resources.monitorCpuset")
		}
		if cpuSetCount(s) != MonitorCPUs {
			return fmt.Errorf("%s.resources.monitorCpuset names %d cpus: the monitor node gets exactly %d, since it "+
				"arbitrates quorum and carries no spool. Name one cpu id, or set %s.resources.cpuset for the "+
				"messaging nodes", key, cpuSetCount(s), MonitorCPUs, key)
		}
	}
	if err := c.validateAdditionalUsers(p); err != nil {
		return err
	}
	// The built-in probe needs a broker that serves it; an explicit cmd is the
	// operator's own and the module has held its tokens to the sink's rules.
	if hc := cb.HealthCheck; hc.Enabled && len(hc.Cmd) == 0 {
		if err := c.checkHealthCheckVersion(p); err != nil {
			return err
		}
	}
	// The core-dump limit is written into the quadlet and compose file as-is
	// (artifactvalues.go).
	return c.validateContainerArtifactValues(p)
}

// validDataDir holds <key>.dataDir to SafeDataDir: an absolute path below the file system
// root, which also means it cannot start with '-' and be read by find or rm as an option
// (container.Manager.purgeData checks it again before it builds argv). The light load asks
// it too: remove --delete-data empties this directory.
func validDataDir(key, dir string) error {
	if SafeDataDir(dir) {
		// The path is written as-is into the compose volume or the quadlet Volume= line, so
		// it is held to that sink's grammar too: a leading '\', a UNC path or a ':' after
		// the root is refused (the module's rule).
		sink := workload.SinkCompose
		if key == "podman" {
			sink = workload.SinkQuadlet
		}
		if fe := workload.CheckMountSource(sink, dir); fe != nil {
			return fe.At(key + ".dataDir")
		}
		return nil
	}
	return fmt.Errorf("%s.dataDir must be an absolute path below the file system root (the value is not shown; "+
		"a drive letter or a leading '\\' only on Windows): it is the host side of a bind mount, and it is what "+
		"`remove broker --delete-data` empties -- a relative value would be read by podman as a named volume, "+
		"and a root or relative one would leave a recursive delete pointing at the whole file system or at "+
		"whatever directory the command was run from (e.g. /opt/solace/data)", key)
}

// checkHealthCheckVersion gates the built-in readiness probe on the broker
// release that first serves /health-check/readiness. An older broker has no such
// endpoint, so the probe would fail forever and report a healthy broker as
// unhealthy -- under podman's auto-restart, a restart loop. An unidentifiable tag
// is refused for the same reason: this cannot be verified, and guessing "new
// enough" is the dangerous direction. Both errors name the explicit-cmd escape
// hatch, which is the supported way to probe an older or custom-tagged broker.
func (c *Config) checkHealthCheckVersion(p Platform) error {
	field := platformKey(p) + ".healthCheck"
	ok, known := c.Image.AtLeast(HealthCheckMinMajor, HealthCheckMinMinor)
	switch {
	case !known:
		return fmt.Errorf("%s is enabled with no cmd, which uses the built-in readiness probe, but the broker "+
			"version cannot be read from image.tag; the probe needs %d.%d or later -- use a version-numbered tag, "+
			"or set %s.cmd to your own probe", field, HealthCheckMinMajor, HealthCheckMinMinor, field)
	case !ok:
		return fmt.Errorf("%s is enabled with no cmd, which uses the built-in readiness probe, but image.tag is "+
			"older than %d.%d, where /health-check/readiness was introduced -- upgrade the broker, or set %s.cmd "+
			"to a probe that image supports", field, HealthCheckMinMajor, HealthCheckMinMinor, field)
	}
	return nil
}

func platformKey(p Platform) string {
	if p == Podman {
		return "podman"
	}
	return "docker"
}

func requireAll(fields map[string]string) []string {
	var missing []string
	for name, val := range fields {
		if strings.TrimSpace(val) == "" {
			missing = append(missing, name)
		}
	}
	return missing
}

func missingErr(missing []string) error {
	sort.Strings(missing)
	return fmt.Errorf("these fields must not be empty: %s", strings.Join(missing, ", "))
}
