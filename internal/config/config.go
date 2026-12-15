// Package config defines the single unified YAML schema for every platform
// (kubernetes, docker, podman), plus loading, defaulting, and validation. It
// replaces the two bash bootstraps (000-env.sh and docker-podman/000-env.sh):
// shared identity/image/admin/tls/redundancy live at the top level;
// platform-specific knobs live under kubernetes/docker/podman, with the HA group under redundancy.
//
// The keys both tools share are the shared module's own blocks (package envblock),
// inlined into the structs below beside this tool's own keys. The module checks those
// keys (shared.go) and fills no default: this package fills its defaults first
// (ApplyDefaults) and runs its own rules after the module's check (validate.go).
package config

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/hafio/go-deploy-utility/envblock"
	"github.com/hafio/go-deploy-utility/execguard"
	"gopkg.in/yaml.v3"
)

// Platform selects which platform's defaults, validation, and renderers apply.
type Platform string

const (
	K8s    Platform = "kubernetes"
	Docker Platform = "docker"
	Podman Platform = "podman"
)

// IsContainer reports whether p is a host-container platform (docker or podman),
// which share the container config, host-prep, and env-pair generation.
func (p Platform) IsContainer() bool { return p == Docker || p == Podman }

// Config is the whole deserialized env file. Fields shared by all platforms sit
// at the top; platform sections hold the rest. Unknown-to-a-platform fields are
// simply ignored by that platform's renderer.
type Config struct {
	// Redundancy is the HA group: whether there is one, who is in it, and the
	// pre-shared key its members authenticate with. Unified across platforms -- the
	// k8s renderer emits enabled as a bool into the CR, the container renderer emits
	// the redundancy_*/configsync_* key=value set (or just redundancy_enable=no).
	Redundancy Redundancy `yaml:"redundancy"`

	// Timezone applies to every platform -- the k8s CR's timezone field and the
	// containers' TZ setting are the same knob. Unset on purpose: an omitted
	// value leaves the broker on the image default rather than pinning a region.
	Timezone string `yaml:"timezone"`

	// ExtraHosts is the shared module's optional top-level list of host entries,
	// written to the container's /etc/hosts on docker (extra_hosts) and podman (AddHost=,
	// which needs podman 5.3). On Kubernetes it is refused at load in every command
	// (refuseUnappliable): the operator's PubSubPlusEventBroker resource has no field for
	// host entries.
	ExtraHosts []envblock.ExtraHost `yaml:"extraHosts"`

	Image       Image       `yaml:"image"`
	SEMP        SEMP        `yaml:"semp"`
	TLS         TLS         `yaml:"tls"`
	Scaling     Scaling     `yaml:"scaling"`
	Replication Replication `yaml:"replication"`
	Broker      Broker      `yaml:"broker"`

	K8s    K8sConfig    `yaml:"kubernetes"`
	Docker DockerConfig `yaml:"docker"`
	Podman PodmanConfig `yaml:"podman"`

	// approvals holds the binaries the operator approved for this invocation
	// with --allow-command. Unexported on purpose: yaml.v3 cannot decode into an
	// unexported field, so no env file can widen its own allowlist -- that
	// authority stays with the person at the keyboard (see AllowCommands).
	approvals execguard.Approvals

	// baseDir is the directory of the env file this Config was loaded from, and
	// every relative host path in the file resolves against it (rebaseHostPaths).
	// Unexported for the same reason approvals is: yaml.v3 cannot decode into
	// it, so a file cannot declare its own base and thereby reach a path outside
	// the directory it was found in.
	//
	// Empty is the documented no-op. A Config built by hand or by
	// internal/convert never goes through Load, has no path to derive a base from,
	// and must keep behaving exactly as it did -- paths left as written.
	baseDir string

	// homeDir resolves the current user's home directory for leading-'~'
	// expansion (expandHomePaths, hostpath.go). nil means the real
	// os.UserHomeDir; a test swaps it in so the home-directory branches do not
	// depend on the environment the test happens to run in. Unexported for the
	// same reason baseDir is -- no env file can supply its own answer here.
	homeDir func() (string, error)

	// unset holds, after a light load, each secret whose ...Env key names a variable
	// this shell has not set, keyed by the secret field it would have filled. The field
	// stays empty; a command that uses it asks UnsetSecret and fails naming the key.
	unset map[*string]error

	// toolVersion is this tool's own version, which the Kubernetes documents carry as the
	// deploy.solace.com/version annotation. Unexported for the reason baseDir is: no env file
	// can set it. The command line stamps it after the load (SetToolVersion); empty leaves the
	// annotation out.
	toolVersion string
}

// ToolVersion is the version this tool was built at, as the command line stamped it, or ""
// when none was (a Config built in code, a test).
func (c *Config) ToolVersion() string { return c.toolVersion }

// SetToolVersion records the tool's own version, which the Kubernetes documents carry as an
// annotation. It is held to the label-value grammar when written, not here.
func (c *Config) SetToolVersion(v string) { c.toolVersion = v }

// UnsetSecret reports why the secret field at f is empty after a light load: the error
// names its ...Env key and the variable that is not set. It is nil when the field was
// resolved, written literally or never referenced. Only the light load leaves a variable
// unresolved; the full load refuses it.
func (c *Config) UnsetSecret(f *string) error { return c.unset[f] }

// The four Secrets the broker CR names follow one rule (the owner's Secrets ruling,
// 2026-11-27): material in the env file means this tool builds the Secret under its
// DERIVED name (<kubernetes.name>-admin, -tls, -image-pull, -additional-users); a name in
// kubernetes.secrets.<kind>.existing means the CR references that Secret and this tool
// builds, applies and deletes nothing for it; both is a load error (validateK8sSecretRefs,
// and the module's check for the image-pull Secret); neither builds and names nothing.
//
// Each name method therefore returns the derived name whenever the material is there,
// and the existing name otherwise. A file that states both never passes the full load,
// and on a light command (remove among them) the derived name wins, so a Secret the file
// only names is never one this tool deletes. The old keys kubernetes.adminSecret,
// tlsServerSecret and imagePullSecret are read and ignored (K8sConfig): nothing here
// reads them.
//
// They live here rather than in internal/k8s because internal/render needs them too, to
// emit the CR fields, and render cannot import k8s (k8s imports render). One definition,
// two callers, in the leaf they share.

// ManagesAdditionalUsersSecret reports whether this tool builds the Secret carrying
// semp.additionalUsers, which is true exactly when the env file lists any.
func (c *Config) ManagesAdditionalUsersSecret() bool { return len(c.SEMP.AdditionalUsers) > 0 }

// AdditionalUsersSecretName is the Secret the broker CR names in spec.extraEnvVarsSecret:
// <kubernetes.name>-additional-users when the env file lists additional users,
// kubernetes.secrets.additionalUsers.existing otherwise, or "" when there is neither.
func (c *Config) AdditionalUsersSecretName() string {
	if c.ManagesAdditionalUsersSecret() && c.K8s.Name != "" {
		return c.K8s.Name + "-additional-users"
	}
	return c.K8s.Secrets.AdditionalUsers.Existing
}

// ManagesAdminSecret reports whether this tool builds the broker's credentials Secret on
// Kubernetes, which is true exactly when the env file supplies the admin password to build
// it from. With no password this tool builds, applies and deletes nothing for it -- the
// Secret is the one kubernetes.secrets.credentials.existing names, or, with no name
// either, the Solace operator generates one itself (OperatorAdminSecretName).
// semp.adminPassEnv states the material as much as the literal does, whether or not its
// variable is set: a light load leaves an unset one unresolved, and remove still has to
// delete the Secret deploy built.
//
// The monitor password and the pre-shared key are entries of this same Secret, so they
// need it: validateK8sSecretRefs refuses either without semp.adminPass.
func (c *Config) ManagesAdminSecret() bool {
	return c.SEMP.AdminPass != "" || c.SEMP.AdminPassEnv != ""
}

// AdminSecretName is the credentials Secret the broker CR's adminCredentialsSecret names,
// or "" when the CR omits the field and the operator generates one: <kubernetes.name>-admin
// when this tool builds it (semp.adminPass set), kubernetes.secrets.credentials.existing
// otherwise. Nothing is derived from an empty kubernetes.name.
func (c *Config) AdminSecretName() string {
	if c.ManagesAdminSecret() && c.K8s.Name != "" {
		return c.K8s.Name + "-admin"
	}
	return c.K8s.Secrets.Credentials.Existing
}

// OperatorAdminSecretName is the Secret the Solace operator generates when the CR names
// no adminCredentialsSecret: <kubernetes.name>-pubsubplus-admin-creds, holding a random
// username_admin_password. The operator owns it (a controller reference to the CR), so it
// is deleted with the broker. Spelled here rather than in internal/k8s because
// validateK8sSecretRefs refuses a kubernetes.secrets.credentials.existing in the
// operator's namespace of names, and config must not import k8s;
// TestOperatorAdminSecretNameMatchesTheBrokerNames in internal/k8s is what stops it
// drifting from the names that package derives.
func (c *Config) OperatorAdminSecretName() string {
	return c.K8s.Name + operatorObjectInfix + "admin-creds"
}

// operatorObjectInfix is what the Solace operator puts between the CR name and every
// object it derives from it -- StatefulSets, the Service, and the Secrets it generates.
const operatorObjectInfix = "-pubsubplus-"

// PSKConfigured reports whether a pre-shared key was supplied, literally or through
// redundancy.pskEnv. Load resolves pskEnv into PSK, but a Config built in code may carry
// only the variable name, and the CR, the report and validation must agree on the answer.
func (c *Config) PSKConfigured() bool {
	return c.Redundancy.PSK != "" || c.Redundancy.PSKEnv != ""
}

// ManagesTLSSecret reports whether this tool builds the TLS Secret itself, which is true
// exactly when the env file supplies the material to build it from. Naming the Secret
// (kubernetes.secrets.tls.existing) only says the broker should USE one: it already
// exists, created by hand or by cert-manager, in which case the CR references it by name
// and nothing here reads, applies or deletes it.
func (c *Config) ManagesTLSSecret() bool {
	return c.TLS.Cert != "" || c.TLS.CertKey != ""
}

// TLSServerSecretName is the TLS Secret the broker CR's tls block references, or "" when
// there is none and the CR carries no tls block: <kubernetes.name>-tls when this tool
// builds it from tls.cert and tls.certKey, kubernetes.secrets.tls.existing otherwise.
//
// Every reader of the name goes through here: the CR, the Secret built from the files,
// the delete set and the server-certs routing have to agree on one name, and a derived
// default read raw at any one of them is a CR pointing at a Secret nothing built.
func (c *Config) TLSServerSecretName() string {
	if c.ManagesTLSSecret() && c.K8s.Name != "" {
		return c.K8s.Name + "-tls"
	}
	return c.K8s.Secrets.TLS.Existing
}

// ManagesImagePullSecret reports whether this tool builds the broker's image-pull Secret
// itself, which is true exactly when the env file supplies registry credentials to build it
// from. "Or equivalent" (image.userEnv, image.passEnv) states the material too, whether
// or not its variable is set, for the reason ManagesAdminSecret gives.
func (c *Config) ManagesImagePullSecret() bool {
	return (c.Image.User != "" || c.Image.UserEnv != "") && (c.Image.Pass != "" || c.Image.PassEnv != "")
}

// ImagePullSecretName is the name the broker CR's pullSecrets entry references, or ""
// when there is nothing to reference: <kubernetes.name>-image-pull when this tool builds
// it from the registry account, kubernetes.secrets.imagePull.existing otherwise. The
// module's check refuses the existing name beside a registry account.
func (c *Config) ImagePullSecretName() string {
	if c.ManagesImagePullSecret() && c.K8s.Name != "" {
		return c.K8s.Name + "-image-pull"
	}
	return c.K8s.Secrets.ImagePull.Existing
}

// RedundancyEnabled reports HA mode (redundancy.enabled: true). Container HA and k8s HA
// both key off this; HA-only steps (leader, redundancy verify) no-op otherwise.
func (c *Config) RedundancyEnabled() bool { return c.Redundancy.Enabled == "true" }

// Command is an external command line: argv[0] plus any leading arguments that
// precede every call's own. It is no longer read from the env file: the structured
// client keys (kubernetes.cli, contextFile and context; docker.cli, compose and context;
// a replication site's via.kubernetes keys) are turned into one by execguard.go's
// builders, until the shared module's clients take those keys over (step 3 of the
// adoption round). Each key's value stays one argv entry, so nothing is ever split on
// whitespace.
type Command []string

// Name is argv[0] -- the executable actually run.
func (c Command) Name() string {
	if len(c) == 0 {
		return ""
	}
	return c[0]
}

// Args prepends the configured leading arguments to a single call's own args. It
// always builds a new slice, so a caller's backing array is never aliased or
// appended into by a later call.
func (c Command) Args(extra ...string) []string {
	if len(c) <= 1 {
		return extra
	}
	out := make([]string, 0, len(c)-1+len(extra))
	out = append(out, c[1:]...)
	return append(out, extra...)
}

// Argv is the whole command line for one call -- the program, the configured leading
// arguments, then the call's own -- as the argv a runner.Cmd takes. Like Args it always
// builds a new slice. An unset Command has no program, so the result starts with the
// call's own first argument and the runner refuses it as an empty program rather than
// running that as one.
func (c Command) Argv(extra ...string) []string {
	out := make([]string, 0, len(c)+len(extra))
	out = append(out, c...)
	return append(out, extra...)
}

// String renders the command for reports and error messages.
func (c Command) String() string { return strings.Join(c, " ") }

// Image is the broker image reference and registry credentials, shared by every
// platform: the shared module's image block (registry, name, tag, user, userEnv, pass,
// passEnv), which the module checks. Kubernetes builds the image-pull Secret from the
// account; the pull policy and the name of an existing pull Secret live under
// kubernetes.* instead. This tool refuses a digest in image.tag (validateOwn): the CR
// writes the repository and the tag apart, and the health-check gate reads a version
// from the tag.
type Image struct {
	envblock.Image `yaml:",inline"`
}

// Ref is the fully-qualified image reference, with the optional registry prefix.
func (i Image) Ref() string {
	if i.Registry != "" {
		return fmt.Sprintf("%s/%s:%s", i.Registry, i.Name, i.Tag)
	}
	return fmt.Sprintf("%s:%s", i.Name, i.Tag)
}

// TagVersion parses the leading major.minor of the image tag ("10.26.1.5" -> 10,
// 26). ok is false when the tag carries no version at all -- "latest", a digest,
// a bare codename -- and callers must treat that as *unknown*, never as old or
// new: a feature gate that guessed either way would be wrong half the time.
func (i Image) TagVersion() (major, minor int, ok bool) {
	parts := strings.Split(strings.TrimSpace(i.Tag), ".")
	if len(parts) < 2 {
		return 0, 0, false
	}
	major, ok = atoiPrefix(parts[0])
	if !ok {
		return 0, 0, false
	}
	minor, ok = atoiPrefix(parts[1])
	if !ok {
		return 0, 0, false
	}
	return major, minor, true
}

// AtLeast reports whether the image tag names a broker release at or above
// major.minor. known is false when the tag carries no version to compare.
func (i Image) AtLeast(major, minor int) (ok, known bool) {
	haveMajor, haveMinor, known := i.TagVersion()
	if !known {
		return false, false
	}
	if haveMajor != major {
		return haveMajor > major, true
	}
	return haveMinor >= minor, true
}

// atoiPrefix parses the digits at the start of s, so a tag component like "0-rc1"
// still yields 0. It fails when there are no leading digits at all.
func atoiPrefix(s string) (int, bool) {
	end := 0
	for end < len(s) && s[end] >= '0' && s[end] <= '9' {
		end++
	}
	if end == 0 {
		return 0, false
	}
	n, err := strconv.Atoi(s[:end])
	if err != nil {
		return 0, false
	}
	return n, true
}

// SEMP holds the broker's management (SEMP/CLI) credentials. Passwords are secrets:
// never logged/echoed. Every secret field has a sibling *Env key naming an environment
// variable to read the value from instead, so an env file can be reviewed and shared
// without carrying a single secret (resolveSecretRefs).
//
// There is deliberately no username field. The built-in admin user is called `admin` on
// every platform: Kubernetes has no choice -- the operator reads the fixed
// username_admin_password key out of the credentials Secret -- and letting the container
// platforms name it something else bought a divergence nobody asked for, at the cost of a
// value that reached a Secret key, a compose `target:`, a podman `target=` and a broker
// setting. The monitor user is likewise fixed at `monitor`.
type SEMP struct {
	AdminPass       string           `yaml:"adminPass"`       // SOLBK_ADM_PASS (secret; mandatory on docker/podman)
	AdminPassEnv    string           `yaml:"adminPassEnv"`    // env var holding adminPass instead
	MonitorPass     string           `yaml:"monitorPass"`     // SOLBK_MON_PASS (k8s, secret)
	MonitorPassEnv  string           `yaml:"monitorPassEnv"`  // env var holding monitorPass instead
	AdditionalUsers []AdditionalUser `yaml:"additionalUsers"` // extra CLI users beyond admin/monitor
}

// AdminUser and MonitorUser are the broker's built-in management accounts. They are the
// broker's names, not this schema's, which is why they are constants rather than fields.
const (
	AdminUser   = "admin"
	MonitorUser = "monitor"
)

// AdditionalUser is one extra broker CLI user. It replaces the old
// admin.userPasswords "user=password" list: the access level was not expressible
// there, and a password is now referable through the environment like every other
// secret. Exactly one of Password/PasswordEnv must be set.
type AdditionalUser struct {
	Username    string `yaml:"username"`    // becomes username_<username>_password
	AccessLevel string `yaml:"accessLevel"` // none|read-only|mesh-manager|read-write|admin (accessLevels)
	Password    string `yaml:"password"`    // secret
	PasswordEnv string `yaml:"passwordEnv"` // env var holding password instead
}

// TLS is the broker server certificate + trusted CAs, shared by every platform.
// The k8s Secret built from these files is <kubernetes.name>-tls
// (Config.TLSServerSecretName).
type TLS struct {
	Cert    string   `yaml:"cert"`    // SOLBK_TLS_CERT
	CertKey string   `yaml:"certKey"` // SOLBK_TLS_CERTKEY
	CAs     []string `yaml:"cas"`     // SOLBK_TLS_CERTCAS
	// CertPassphrase unlocks an encrypted server-certificate key. It is a secret,
	// so on containers it is externalized like the admin password rather than
	// written into the deploy artifact. Empty means the key is not encrypted.
	CertPassphrase    string `yaml:"certPassphrase"`
	CertPassphraseEnv string `yaml:"certPassphraseEnv"` // env var holding certPassphrase instead
}

// Scaling is the broker's sizing, and every knob applies to every platform. They
// differ only in delivery: k8s writes them into the CR's spec.systemScaling,
// while docker and podman pass them to the container as environment variables
// under the same broker setting names (render.EnvPairs).
//
// Every knob below is settable under EITHER of two spellings: the friendly
// name the yaml tag documents, or the destination broker setting this tool
// emits for it (also given here, in the comment). Both write the same field.
// That is NOT what the tags below do by themselves, though, and that is the
// fact a future reader is most likely to delete by accident: Scaling has its
// own UnmarshalYAML (scaling.go), which TAKES OVER decoding for this whole
// struct, and yaml.v3's KnownFields(true) (load.go) -- the mechanism that
// makes a typo'd key fail loud everywhere else in this schema -- never
// reaches inside a type with a custom UnmarshalYAML. So the tags below are
// documentation only; the actual closed allowlist, the dual-spelling table
// and the duplicate-spelling refusal are scaling.go's scalingKeys and
// Scaling.UnmarshalYAML, and unknown-key rejection inside this block is that
// method's job, not the decoder's.
type Scaling struct {
	MaxConnections      int `yaml:"maxConnections"`      // system_scaling_maxconnectioncount
	MaxQueueMessages    int `yaml:"maxQueueMessages"`    // system_scaling_maxqueuemessagecount
	MaxSpoolUsageMB     int `yaml:"maxSpoolUsageMB"`     // messagespool_maxspoolusage (same name on every platform)
	MaxKafkaBridge      int `yaml:"maxKafkaBridge"`      // system_scaling_maxkafkabridgecount
	MaxKafkaConnections int `yaml:"maxKafkaConnections"` // system_scaling_maxkafkabrokerconnectioncount
	MaxBridges          int `yaml:"maxBridges"`          // system_scaling_maxbridgecount
	MaxSubscriptions    int `yaml:"maxSubscriptions"`    // system_scaling_maxsubscriptioncount
	MaxGuaranteedMsgMB  int `yaml:"maxGuaranteedMsgMB"`  // system_scaling_maxguaranteedmessagesize

	// CPU is the broker CPU the MaxConnections tier fixes, derived in
	// ApplyDefaults once MaxConnections resolves (scaling.go). Not read from
	// YAML, so no env file can set it: k8s renders it as messagingNodeCpu,
	// docker and podman as their own CPU cap; no key could contradict the tier.
	// Scaling.UnmarshalYAML refuses both `cpu` and `messagingNodeCpu` as
	// scaling: keys by name (scalingDenylist), for the same reason: neither
	// spelling of a derived value belongs in this schema.
	CPU string `yaml:"-"`
}

// Replication is data replication: a DR pair of SEPARATE brokers, per message-VPN,
// each VPN active at one site and standby at the other. It is not Redundancy, which is
// one HA group inside a single deployment -- this block describes two of those.
//
// THE BLOCK IS BYTE-IDENTICAL AT BOTH SITES. Nothing in it is written from one site's
// point of view: a broker reads its own `show router-name`, finds itself in Sites, and
// whichever entry is not itself is its mate (Locate). So the DR site's env file carries
// this block verbatim, with nothing reversed or paired up -- which is the whole reason
// there is no `mate:` key and no per-site role.
//
// internal/convert does not carry the legacy REPL_* variables over: they describe ONE
// mate, this block describes the pair, so it reports all three as dropped.
type Replication struct {
	Sites []ReplSite `yaml:"sites"` // exactly 2, or none at all
	VPNs  []ReplVPN  `yaml:"vpns"`  // listed = replication enabled at both sites
}

// ReplSite is one end of the pair -- a single broker or a whole HA group. Three of its
// four fields say what the OTHER side needs to know about this one; only RouterNames
// says who this one is, which is what lets a single text be correct at both ends.
type ReplSite struct {
	// VirtualRouterName is the site's KEY: what ReplVPN.ActiveAt references, and the
	// literal operand the mate emits as `replication mate virtual-router-name "<v>"`.
	// Mandatory and never derived. An earlier design defaulted it to "v:" + the first
	// router name; stating it outright means the file holds the exact string the CLI
	// will be given, so nothing in the mate-address path is inferred.
	VirtualRouterName string `yaml:"virtualRouterName"`

	// RouterNames is what a broker ANSWERS TO -- matched against its own
	// `show router-name` so it can find itself. A list because a site can be an HA
	// pair and only ONE of its nodes appears in the virtual router name: run against
	// the other node and a single-name key would never match, leaving the broker
	// unable to locate itself in its own file.
	RouterNames []string `yaml:"routerNames"`

	// Endpoints is how the other BROKER dials this one. Never dialled by this tool --
	// it is rendered into the mate's CLI lines and nothing more. It is a flat list of
	// (host, port, transport) triples rather than hosts x ports, because the two are
	// not a cross product: a real capture carries two ssl entries on one port, which a
	// cross product could only express by inventing four more lines.
	Endpoints []ReplEndpoint `yaml:"endpoints"`

	// Via is how THIS TOOL reaches this site when it is the MATE. A site never reads
	// its own Via: running here, the tool takes its own access from the env file's
	// kubernetes:/docker:/podman: section like every other command. Only the
	// replication switch reads it, and only from the other entry -- so it is optional
	// at load and checked when a command actually needs it.
	Via ReplVia `yaml:"via"`
}

// Replication transports. The yaml spellings are this schema's; the CLI's own words are
// `plain-text`/`compressed`/`ssl` and the mapping lives in internal/broker, so nothing
// here has to know CLI syntax. There are exactly three: the request schema offers a
// fourth, `encrypted`, which is the DMR spelling of ssl and is deliberately not accepted
// -- the reply schema's six-entry cap is 3 transports x 2 addresses, which only works if
// those two words name one transport.
const (
	TransportPlainText  = "plainText"
	TransportCompressed = "compressed"
	TransportSSL        = "ssl"
)

// ReplEndpoint is one address the mate dials this site on. Transport may be empty,
// meaning plain text -- the CLI's own default, and how a capture spells an unqualified
// entry.
type ReplEndpoint struct {
	Host      string `yaml:"host"`
	Port      int    `yaml:"port"`
	Transport string `yaml:"transport"` // plainText|compressed|ssl; empty means plainText
}

// ReplVia holds EXACTLY ONE mechanism. The key that is present is the discriminator,
// rather than a string naming one beside a separate block: that way a `via` cannot name
// a mechanism whose settings are missing, or name one while the other is filled. A whole
// class of mismatch stops being expressible instead of needing a rule to catch it.
//
// Pointers so an absent block is distinguishable from an empty one, which is what makes
// "exactly one" checkable at all.
type ReplVia struct {
	Kubernetes *ReplViaKube `yaml:"kubernetes"`
	SEMP       *ReplViaSEMP `yaml:"semp"`
}

// Set reports whether this site declares any mechanism.
func (v ReplVia) Set() bool { return v.Kubernetes != nil || v.SEMP != nil }

// ReplViaKube reaches the mate with its own cluster CLI, named by the same three keys
// as kubernetes.cli, contextFile and context: the client binary (kubectl or oc), the
// kubeconfig file and the context in it. SiteCommand builds the command line from them,
// which passes the same execution guard as the kubernetes section's, so --allow-command
// stays the only door to widen the allowlist.
type ReplViaKube struct {
	CLI         string `yaml:"cli"`         // kubectl (default) or oc
	ContextFile string `yaml:"contextFile"` // the mate's kubeconfig file; ~ expanded at load
	Context     string `yaml:"context"`     // a context of that file
	Namespace   string `yaml:"namespace"`   // the mate's namespace
	Name        string `yaml:"name"`        // the mate's PubSubPlusEventBroker name
}

// ReplViaSEMP reaches the mate over SEMP, with curl exec'd inside THIS host's broker
// container -- so it needs no second kubeconfig and no new binary.
//
// Host is declared and never derived from Endpoints: replication runs over the message
// backbone, so a reachable replication endpoint proves nothing about SEMP reachability.
// TLS is declared for the same reason -- the local broker's own posture says nothing
// about a DR site's, and this hop is a WAN rather than a rack.
type ReplViaSEMP struct {
	Host     string `yaml:"host"`
	Port     int    `yaml:"port"`
	TLS      bool   `yaml:"tls"`      // https rather than http; declared, never inferred
	Insecure bool   `yaml:"insecure"` // skip certificate verification (self-signed mate)

	// Exactly one of these supplies the mate's admin password. The username is always
	// config.AdminUser -- the broker's own name, not this schema's. There is no stdin
	// prompt: the shared prompt echoes, and a no-echo read is a dependency decision this
	// feature does not need to take.
	Pass       string          `yaml:"pass"`       // secret; discouraged, this file travels
	PassEnv    string          `yaml:"passEnv"`    // env var holding pass instead
	PassSecret *ReplPassSecret `yaml:"passSecret"` // a Kubernetes Secret holding it
}

// ReplPassSecret names a Kubernetes Secret holding the mate's admin password. It is read
// with that site's via.kubernetes command line when it has one, and this file's
// kubernetes one otherwise -- so a site reached over SEMP can still keep its password
// in a cluster this machine can read.
type ReplPassSecret struct {
	Namespace string `yaml:"namespace"`
	Name      string `yaml:"name"`
	Key       string `yaml:"key"`
}

// ReplVPN is one replicated message-VPN. Listing it means replication is ENABLED for it
// at BOTH sites; a VPN replicating on the broker but absent from the list has its
// replication shut down. ActiveAt names the site that owns the active role, so the two
// sites derive opposite roles from the same sentence and two actives is not expressible.
type ReplVPN struct {
	Name     string `yaml:"name"`
	ActiveAt string `yaml:"activeAt"` // a site's virtualRouterName
}

// Configured reports whether the env file declares data replication at all. The block is
// optional: most deployments have no DR pair, and an absent section must not make every
// other command fail validation.
func (r Replication) Configured() bool { return len(r.Sites) > 0 || len(r.VPNs) > 0 }

// Locate finds this broker among the sites by the router name it reports, and returns
// its own entry and the mate's.
//
// All three non-happy paths are errors rather than guesses. No match usually means a
// typo, and the message prints what was read beside every name declared so the
// difference is visible. More than one match is a config error that Validate also
// prevents. There is deliberately no "assume the first": a wrong guess here points a
// switchover at the wrong broker.
func (r Replication) Locate(routerName string) (self, mate ReplSite, err error) {
	var found []int
	for i, s := range r.Sites {
		for _, n := range s.RouterNames {
			if n == routerName {
				found = append(found, i)
				break
			}
		}
	}
	switch len(found) {
	case 1:
		i := found[0]
		return r.Sites[i], r.Sites[1-i], nil
	case 0:
		var declared []string
		for _, s := range r.Sites {
			declared = append(declared, s.RouterNames...)
		}
		return ReplSite{}, ReplSite{}, fmt.Errorf("this broker reports router name %q, which is not in "+
			"replication.sites: the declared names are %s. Fix the name in the env file, or run this "+
			"command against the broker the file describes", routerName, strings.Join(declared, ", "))
	default:
		return ReplSite{}, ReplSite{}, fmt.Errorf("router name %q matches replication.sites[%d] (%s) and "+
			"replication.sites[%d] (%s): routerNames must not overlap", routerName,
			found[0], r.Sites[found[0]].VirtualRouterName, found[1], r.Sites[found[1]].VirtualRouterName)
	}
}

// Broker holds the post-deployment broker configuration every platform applies
// over the broker CLI, plus the local folders those operations read and write.
// It is platform-neutral on purpose: the container ops apply exactly the same
// domain certificates, product keys, and .cli scripts as the kubernetes ops do,
// and while these lived under kubernetes.* a container env file had to carry a
// kubernetes: section to reach them -- which made "which platform is this file
// for?" unanswerable from the file itself (DetectPlatforms).
type Broker struct {
	CLIScriptsDir     string      `yaml:"cliScriptsDir"`     // SOLBK_CLISCRIPTS_FOLDER
	HostDiagnosticDir string      `yaml:"hostDiagnosticDir"` // SOLBK_DIAG_DIR
	ProductKeys       []string    `yaml:"productKeys"`       // SOLBK_PRODUCTKEYS
	DomainCerts       DomainCerts `yaml:"domainCerts"`
}

// K8sConfig holds everything specific to the operator-based Kubernetes deployment. The
// shared module's kubernetes block (cli, contextFile, context, name, namespace,
// imagePullPolicy) is inlined; the rest of the shared keys sit in the nodes below, each a
// module block or a struct inlining one beside this tool's own keys.
type K8sConfig struct {
	envblock.Kubernetes `yaml:",inline"`

	// AdminSecret, TLSServerSecret and ImagePullSecret are the old Secret-name keys
	// kubernetes.adminSecret, tlsServerSecret and imagePullSecret. Every command reads
	// them and ignores them, with no warning (the adoption round's step 1): an env file
	// written before kubernetes.secrets still loads. Nothing reads these fields; the
	// Secret names come from the material in the file or from kubernetes.secrets.
	AdminSecret     string `yaml:"adminSecret"`
	TLSServerSecret string `yaml:"tlsServerSecret"`
	ImagePullSecret string `yaml:"imagePullSecret"`

	Secrets           KubeSecrets            `yaml:"secrets"`
	Resources         envblock.KubeResources `yaml:"resources"`      // messagingNodeMemory, from the tier when unset
	UpdateStrategy    string                 `yaml:"updateStrategy"` // automatedRolling|manualPodRestart
	ServiceAccount    string                 `yaml:"serviceAccount"` // SOLBK_SVC_ACCOUNT (optional)
	Storage           Storage                `yaml:"storage"`
	Operator          Operator               `yaml:"operator"`
	SecurityContext   PodSecurity            `yaml:"securityContext"`   // -> spec.securityContext
	ContainerSecurity ContainerSecurity      `yaml:"containerSecurity"` // -> spec.brokerContainerSecurity
	PodAnnotations    map[string]string      `yaml:"podAnnotations"`    // -> spec.podAnnotations
	PodLabels         map[string]string      `yaml:"podLabels"`         // -> spec.podLabels
	Placement         Placement              `yaml:"placement"`
	Service           KubeService            `yaml:"service"` // -> spec.service
}

// KubeSecrets names Secrets that already exist, one node per kind: the module's
// credentials and imagePull, and this tool's own tls and additionalUsers. A name here
// means the CR references that Secret and this tool builds, applies and deletes nothing
// for it; stating material for the same kind as well is a load error.
type KubeSecrets struct {
	envblock.Secrets `yaml:",inline"`

	TLS             envblock.Existing `yaml:"tls"`             // the server certificate Secret
	AdditionalUsers envblock.Existing `yaml:"additionalUsers"` // projected into the broker's environment
}

// KubeService is spec.service of the CR: the module's type and ports, plus this tool's
// MetalLB keys and free annotations. The loadBalancer keys are refused unless the type is
// LoadBalancer (validateOwn).
type KubeService struct {
	envblock.Service `yaml:",inline"`

	LoadBalancer LoadBalancer      `yaml:"loadBalancer"`
	Annotations  map[string]string `yaml:"annotations"` // -> spec.service.annotations, in key order
}

// Storage is how each broker node gets its data volume: provisioned from a StorageClass,
// or mounted from a PersistentVolumeClaim you created yourself.
//
// The two are mutually exclusive per file, not per role. `class` names a StorageClass for
// the operator to provision from; `customVolumeMount` hands it claims that already exist.
// A file that says both is describing two different storage stories, and which one wins
// would come down to which field the operator happened to read -- so validate refuses it.
//
// MsgNodeSize/MonNodeSize are the sizes the operator requests when it provisions: volume
// sizes, not the memory limit kubernetes.resources.memory sets.
type Storage struct {
	Class       string `yaml:"class"`       // SOLBK_STORAGECLASS
	MsgNodeSize string `yaml:"msgNodeSize"` // SOLBK_STORAGE_MSGNODE
	MonNodeSize string `yaml:"monNodeSize"` // SOLBK_STORAGE_MONNODE

	// CustomVolumeMount maps a role to an EXISTING PersistentVolumeClaim, keyed by the
	// canonical role word (primary/backup/monitor). It becomes
	// spec.storage.customVolumeMount[] in the CR.
	//
	// The claims are yours: this tool never creates them and, crucially, never deletes
	// them -- `broker remove --delete-data` skips any role mounted this way and says so.
	// A claim named here can point at a volume holding data that predates this broker,
	// and there is no safe way for a tool to tell the difference.
	CustomVolumeMount map[string]string `yaml:"customVolumeMount"`
}

// CustomMountFor returns the claim configured for a role, if any. Roles are keyed by the
// canonical word, which is what the env file must use -- abbreviations are a CLI-input
// convenience and are refused in the file.
func (s Storage) CustomMountFor(r Role) (string, bool) {
	claim, ok := s.CustomVolumeMount[r.Word()]
	return claim, ok && claim != ""
}

// UsesCustomMounts reports whether any role is mounted from a claim the operator did not
// provision. It is what gates the storage-class rules and the removal's data handling.
func (s Storage) UsesCustomMounts() bool {
	for _, claim := range s.CustomVolumeMount {
		if claim != "" {
			return true
		}
	}
	return false
}

// Operator is the cluster-scoped EventBroker Operator configuration.
type Operator struct {
	// Image is the operator image's name and tag, defaulted to
	// solace/pubsubplus-eventbroker-operator:1.4.2. It has no registry: the operator is
	// always pulled from the broker's image.registry (OperatorImage), with that image's
	// account.
	Image                OperatorImageRef  `yaml:"image"`
	Namespace            string            `yaml:"namespace"`            // SOLOP_NS (blank -> defaultOperatorNS)
	WatchNamespaces      string            `yaml:"watchNamespaces"`      // SOLOP_WATCH_NS
	WatchBrokerNamespace *bool             `yaml:"watchBrokerNamespace"` // SOLOP_WATCH_SOLBK_NS (nil -> default true)
	Resources            OperatorResources `yaml:"resources"`
}

// OperatorImageRef is kubernetes.operator.image: the name and the tag, and no registry, so a
// registry under it is an unknown key. A tag starting sha256: is a digest.
type OperatorImageRef struct {
	Name string `yaml:"name"`
	Tag  string `yaml:"tag"`
}

// OperatorResources is the operator Deployment's CPU and memory, both Kubernetes
// quantities.
type OperatorResources struct {
	CPU    string `yaml:"cpu"`    // SOLOP_CPU
	Memory string `yaml:"memory"` // SOLOP_MEM
}

// WatchBrokerNSEnabled reports whether the operator should also watch the
// broker namespace. Unset (nil) defaults to true, matching the bash default
// SOLOP_WATCH_SOLBK_NS=true; set it to false in YAML to opt out.
func (o Operator) WatchBrokerNSEnabled() bool {
	return o.WatchBrokerNamespace == nil || *o.WatchBrokerNamespace
}

// OperatorImage is the operator image reference the operator Deployment runs:
// kubernetes.operator.image behind image.registry, or bare when image.registry is empty.
// The operator states no registry of its own, so it is always pulled from the broker
// image's registry, with the image.* account (the regcred Secret).
func (c *Config) OperatorImage() string {
	img := c.K8s.Operator.Image
	sep := ":"
	if strings.HasPrefix(img.Tag, "sha256:") {
		// The module reads a tag that starts with sha256: as a digest.
		sep = "@"
	}
	ref := img.Name + sep + img.Tag
	if c.Image.Registry != "" {
		return c.Image.Registry + "/" + ref
	}
	return ref
}

// PodSecurity is the broker pod's securityContext: the module's runAsUser and fsGroup,
// strings so an unset id stays distinguishable from a stated one. The module refuses one
// id of the pair without the other; this tool refuses an id of 0 (validateOwn), which
// operator 1.4.2 would read as "use the default" rather than as root. The block is
// omitted from the CR when nothing is set, and so is an id written as the module's word
// default (StatedID), which leaves the operator's own.
type PodSecurity struct {
	envblock.SecurityContext `yaml:",inline"`
}

// Configured reports whether any id is stated, which is what decides if the
// block reaches the CR at all.
func (s PodSecurity) Configured() bool { return StatedID(s.RunAsUser) || StatedID(s.FSGroup) }

// StatedID reports whether a security id is one the CR carries: set, and not the
// module's word default, which asks for the operator's own id.
func StatedID(id string) bool { return id != "" && id != "default" }

// ContainerSecurity is the broker container's own security settings: the module's
// runAsUser and runAsGroup, under the same rules as PodSecurity. This tool takes no
// readOnlyRootFilesystem key: it supports no read-only root on any platform, so the key
// is an unknown one.
type ContainerSecurity struct {
	envblock.ContainerSecurity `yaml:",inline"`
}

// Configured reports whether any id is stated (StatedID).
func (s ContainerSecurity) Configured() bool {
	return StatedID(s.RunAsUser) || StatedID(s.RunAsGroup)
}

// Placement controls broker pod scheduling (tolerations, node labels, anti-affinity),
// with the module's spread key inlined (none, preferred or required; preferred when
// unset). The spread is the built-in anti-affinity term of the CR: none writes no term,
// preferred a preferred one with antiAffinityWeight, required a required one.
type Placement struct {
	envblock.Placement `yaml:",inline"`

	TolerationsPrimary []string `yaml:"tolerationsPrimary"`     // SOLBK_NODETOL_PRI
	TolerationsBackup  []string `yaml:"tolerationsBackup"`      // SOLBK_NODETOL_BKP
	TolerationsMonitor []string `yaml:"tolerationsMonitor"`     // SOLBK_NODETOL_MON
	LabelsPrimary      []string `yaml:"labelsPrimary"`          // SOLBK_NODELABEL_PRI
	LabelsBackup       []string `yaml:"labelsBackup"`           // SOLBK_NODELABEL_BKP
	LabelsMonitor      []string `yaml:"labelsMonitor"`          // SOLBK_NODELABEL_MON
	AntiAffinityNS     []string `yaml:"antiAffinityNamespaces"` // SOLBK_ANTIAFFINITY_NS
	AntiAffinityWeight int      `yaml:"antiAffinityWeight"`     // SOLBK_ANTIAFFINITY_WT

	// The blocks below are additive: unset, the rendered CR is exactly what
	// AntiAffinityNS/Weight and the label/toleration lists above produce, so an
	// existing env file is unaffected. They apply to every broker role -- per-role
	// affinity is not modelled, matching how AntiAffinityNS already behaves.
	NodeAffinity    NodeAffinity      `yaml:"nodeAffinity"`
	PodAffinity     []PodAffinityTerm `yaml:"podAffinity"`
	PodAntiAffinity []PodAffinityTerm `yaml:"podAntiAffinity"`
}

// NodeAffinity mirrors the Kubernetes nodeAffinity subset the operator passes
// through, rather than inventing a parallel spelling. Deliberately not modelled:
// matchFields, and OR-ed nodeSelectorTerms -- Required is one ANDed term.
type NodeAffinity struct {
	Preferred []WeightedNodeTerm `yaml:"preferred"`
	Required  []NodeMatchExpr    `yaml:"required"`
}

// Configured reports whether either list was set, which is what decides if a
// nodeAffinity block reaches the CR at all.
func (n NodeAffinity) Configured() bool { return len(n.Preferred) > 0 || len(n.Required) > 0 }

// WeightedNodeTerm is one weighted preference: every expression in Match must hold
// for the weight to apply.
type WeightedNodeTerm struct {
	Weight int             `yaml:"weight"` // 1-100
	Match  []NodeMatchExpr `yaml:"match"`
}

// NodeMatchExpr is a node-label match expression.
type NodeMatchExpr struct {
	Key      string   `yaml:"key"`
	Operator string   `yaml:"operator"` // In|NotIn|Exists|DoesNotExist|Gt|Lt
	Values   []string `yaml:"values"`   // required by In/NotIn/Gt/Lt
}

// PodAffinityTerm is one pod (anti-)affinity rule. Weight 0 makes it a required
// term; 1-100 makes it a preference with that weight. The pod selector is
// matchLabels only -- matchExpressions there is not modelled.
type PodAffinityTerm struct {
	Weight      int               `yaml:"weight"`
	TopologyKey string            `yaml:"topologyKey"`
	MatchLabels map[string]string `yaml:"matchLabels"`
	Namespaces  []string          `yaml:"namespaces"`
}

// LoadBalancer holds the MetalLB options of kubernetes.service.loadBalancer, written as
// annotations of the Service. Free annotations are kubernetes.service.annotations.
type LoadBalancer struct {
	IP     string `yaml:"ip"`     // SOLBK_LOADBALANCER_IP
	IPPool string `yaml:"ipPool"` // SOLBK_IPPOOL
}

// DomainCerts are trusted domain CA certificates loaded post-deploy.
//
// Dirs are walked one level deep (never a subdirectory) for every file matching
// its extensions, deriving a CA name per file (config.DeriveCAName). Files
// names one certificate explicitly, by the CA name an operator chooses and its
// FULL host path -- for a certificate whose derived name is unwanted, or to
// load one file out of a directory of many. config.ResolveDomainCerts merges
// the two into the set actually uploaded; see its doc comment for the merge
// order and the duplicate-name rule.
type DomainCerts struct {
	Dirs  []CertDir         `yaml:"dirs"`
	Files map[string]string `yaml:"files"` // CA-NAME -> full host path
}

// CertDir is one directory broker.domainCerts.dirs walks: every file directly
// inside it (never a subdirectory, rule B) whose extension matches FileExt --
// or the default cer/crt/pem (config.MatchesCertExt) when FileExt is empty --
// is loaded as a domain CA, named by config.DeriveCAName.
type CertDir struct {
	Path string
	// FileExt REPLACES the default extensions for this dir alone, as a
	// comma-separated list (config.MatchesCertExt tolerates either spelling of
	// the leading dot and folds case). Empty keeps the default.
	FileExt string
}

// UnmarshalYAML accepts either a scalar (a plain path, taking the default
// extensions) or a mapping with `path` and an optional `fileExt` (a scalar or an
// explicit structure). The mapping form is decoded by hand against a CLOSED
// key set for the reason Scaling's own UnmarshalYAML is (scaling.go): a custom
// UnmarshalYAML takes over decoding for the node it is declared on, so
// yaml.v3's KnownFields(true) (load.go) never reaches inside it -- without this
// check, a typo'd `fileExts:` would decode clean, leave FileExt at "", and
// silently fall back to the default extensions instead of failing loud the way
// every other typo in this schema does.
func (d *CertDir) UnmarshalYAML(value *yaml.Node) error {
	switch value.Kind {
	case yaml.ScalarNode:
		var s string
		if err := value.Decode(&s); err != nil {
			return err
		}
		d.Path, d.FileExt = s, ""
		return nil
	case yaml.MappingNode:
		var path, fileExt string
		havePath := false
		for i := 0; i+1 < len(value.Content); i += 2 {
			key, val := value.Content[i], value.Content[i+1]
			switch key.Value {
			case "path":
				if err := val.Decode(&path); err != nil {
					return err
				}
				havePath = true
			case "fileExt":
				if err := val.Decode(&fileExt); err != nil {
					return err
				}
			default:
				return fmt.Errorf("line %d: broker.domainCerts.dirs entry has an unknown key %q; "+
					"expected path and, optionally, fileExt", key.Line, key.Value)
			}
		}
		if !havePath {
			return fmt.Errorf("line %d: broker.domainCerts.dirs entry needs a path", value.Line)
		}
		d.Path, d.FileExt = path, fileExt
		return nil
	default:
		return fmt.Errorf("line %d: a broker.domainCerts.dirs entry must be a path, or a mapping with "+
			"path and optionally fileExt", value.Line)
	}
}

// DockerConfig holds the docker platform: the module's docker block inlined (cli,
// compose, context, projectName, name, restart, imagePullPolicy, runAs, readOnlyRoot),
// then the node keys docker and podman share (Engine).
//
// cli, compose and context make the command lines this tool runs (execguard.go) until
// the module's client takes them over in step 3 of the adoption round. projectName,
// restart, imagePullPolicy and network.mode reach the compose file as written
// (render.Compose); readOnlyRoot true is refused at load.
type DockerConfig struct {
	envblock.Docker `yaml:",inline"`
	Engine          `yaml:",inline"`
}

// PodmanConfig holds the podman platform: the module's podman block inlined (rootful,
// name, restart, imagePullPolicy, runAs, readOnlyRoot), then the node keys docker and
// podman share (Engine). The podman binary is always podman; the quadlet directory
// follows from rootful.
type PodmanConfig struct {
	// Rootful (the module's podman.rootful) is DECLARED, never detected from the
	// invoking euid, and false (rootless) is the default: rootful podman is deployed only
	// when asked for. It decides where the unit is installed, which systemd instance
	// loads it, which uid:gid the container runs as and where the private key lands --
	// so one env file must render one artifact from any account and any OS, which is
	// what `generate` promises. The euid is then checked AGAINST it before any podman
	// command runs (container.GuardPodmanEUID, called by cli.prepare), rather than being
	// allowed to pick the other mode silently: `sudo` is a refusal, not a second
	// deployment.
	envblock.Podman `yaml:",inline"`
	Engine          `yaml:",inline"`

	// Derived from Rootful at load (not read from YAML): the quadlet directory
	// (resolveQuadletDir), the systemctl scope and the unit's WantedBy target.
	QuadletDir    string `yaml:"-"`
	SystemctlUser string `yaml:"-"`
	WantedBy      string `yaml:"-"`
}

// Engine is the node keys docker and podman share beside the module's engine block: the
// module's network and health-check blocks, the resources with this tool's monitor cpuset
// beside the module's memory and cpuset, and this tool's dataDir and core ulimit.
type Engine struct {
	Network     envblock.Network `yaml:"network"`
	Resources   EngineResources  `yaml:"resources"`
	HealthCheck HealthCheck      `yaml:"healthCheck"`
	DataDir     string           `yaml:"dataDir"` // SOLBK_DATA_DIR (host bind mount)

	// Ulimits holds the one limit an env file sets, core (see the Ulimits type).
	Ulimits Ulimits `yaml:"ulimits"`
}

// EngineResources is <docker|podman>.resources: the module's memory and cpuset, and this
// tool's monitorCpuset.
//
// Memory is the container memory limit in docker's and podman's own b|k|m|g suffix,
// NOT the Mi/Gi Kubernetes quantity kubernetes.resources.memory takes. It defaults to the
// scaling tier's memory (scaling.go).
//
// CPUSet pins the container to specific host cpus -- docker's `cpuset:`, podman's
// --cpuset-cpus. A cpu LIST or RANGE ("0-3", "0,2,4"), not a core count. Defaults to the
// tier's cores as 0-(cores-1) (cpuSetRange, scaling.go); an explicit value wins, because
// which cpus are free is a host fact the tier cannot know. HOW MANY is the tier's, so
// validateOwn refuses a set of the wrong size -- that would silently resize the broker.
// Rootless podman carries it too: the user@<uid>.service drop-in its rlimits already need
// also delegates the cpuset controller, and container.checkLimits refuses a host where it
// is absent.
type EngineResources struct {
	envblock.Resources `yaml:",inline"`

	// MonitorCPUSet is the same key for the HA monitor, whose footprint is
	// MonitorCPUs/MonitorMem rather than the tier's. Only WHICH cpu is settable: the
	// count is fixed at one, so validateOwn refuses a set naming more. Defaults to "0"
	// rather than from the tier, since the monitor's size does not vary with it.
	MonitorCPUSet string `yaml:"monitorCpuset"`
}

// Container is the one platform's container settings as the renderers and executors
// read them, whichever of docker and podman it is: the name and user of the module's
// block and the shared Engine keys. ContainerBlock returns it; it is a view, never
// decoded.
type Container struct {
	Name  string // <platform>.name
	RunAs string // <platform>.runAs, uid:gid
	Engine
}

// HealthCheck is the container engine's own probe against the broker (the module's
// healthCheck block), which upgrades `docker ps`/`compose ps` and podman's auto-restart
// from "the process is up" to "the broker is ready". It is opt-in; leaving the whole
// block out renders the artifacts unchanged.
//
// Enabled with no cmd uses the built-in readiness probe (the broker's own
// /health-check/readiness endpoint, BuiltinHealthCmd), which is what the module's check
// is handed. That endpoint only exists from HealthCheckMinMajor.HealthCheckMinMinor
// onward, so validateOwn refuses to enable it against an older -- or an unidentifiable
// -- image tag: an always-failing probe would mark the container permanently unhealthy,
// which under podman's auto-restart becomes a restart loop. Setting cmd explicitly is the
// escape hatch and skips the version gate, since the probe is then the operator's own
// choice. The quadlet form is a command line rather than an argv, so the module refuses a
// podman token holding whitespace or a shell character -- wrap such a probe in a script.
type HealthCheck = envblock.HealthCheck

// HealthPort is where the broker serves its own health-check endpoints.
const HealthPort = "5550"

// BuiltinHealthCmd is the built-in readiness probe, run inside the container when the
// health check is enabled with no cmd.
func BuiltinHealthCmd() []string {
	return []string{"curl", "-fs", "http://localhost:" + HealthPort + "/health-check/readiness"}
}

// The first broker release exposing /health-check/readiness, which the built-in
// probe depends on.
const (
	HealthCheckMinMajor = 10
	HealthCheckMinMinor = 26
)

// The container limits the broker needs. Fixed rather than configurable -- bar
// core -- because there is no value an env file could carry that would be right
// for one deployment and wrong for another, so the renderers emit these and
// an env file has no key for them.
//
// ContainerCore is the exception: it is the DEFAULT of the live
// <docker|podman>.ulimits.core. Solace recommends unlimited core dumps,
// which is what a crash report needs, but a dump is a copy of the broker's memory,
// so an operator who would rather none lands on disk can lower it (Container.CoreLimit).
//
// They live here rather than in internal/render because internal/convert names the
// value each old variable is now fixed at, and config must never import render.
// internal/container reads the nofile pair too, to check it against what this host
// will allow (limits.go).
//
// Two spellings of the same limit: the engines take -1 for unlimited, systemd
// takes infinity, and a quadlet unit now carries both -- Ulimit= in [Container]
// is what podman asks for the container, Limit*= in [Service] is what systemd
// gives the podman process, and the second bounds the first when rootless.
const (
	ContainerShmSize      = "2g"
	ContainerNoFileSoft   = 2448
	ContainerNoFileHard   = 1048576
	ContainerMemLock      = "-1"
	ContainerCore         = "-1"
	ContainerLimitMemLock = "infinity"
	ContainerLimitCore    = "infinity"

	// The monitor node of an HA group arbitrates quorum: it carries no message
	// spool and routes no traffic, so it is sized for that rather than for the
	// tier the two messaging nodes take. The same argument kubernetes.storage's
	// monNodeSize already makes for its PVC.
	//
	// These two numbers are the OPERATOR's, not a Solace-published figure: the
	// scaling tiers are messaging-node sizing (scaling.go) and the CRD states a
	// monitor minimum only for storage.
	//
	// Container platforms only. On Kubernetes the operator sizes the monitor pod
	// and this tool sets nothing.
	MonitorCPUs = 1
	MonitorMem  = "2g"
)

// ContainerNoFile is the nofile pair in the engines' own soft:hard spelling,
// which quadlet's Ulimit=nofile= and systemd's LimitNOFILE= both take as one token.
func ContainerNoFile() string {
	return fmt.Sprintf("%d:%d", ContainerNoFileSoft, ContainerNoFileHard)
}

// Ulimits is <docker|podman>.ulimits. Core is the core-dump limit, "-1" for unlimited
// or a byte count. It defaults to ContainerCore and is held to that grammar at load
// (validCoreLimit), since it is written into the quadlet unit and the compose file
// as-is. SOLBK_ULIMIT_CORE converts to it. nofile and memlock are the constants above.
type Ulimits struct {
	Core string `yaml:"core"`
}

// CoreLimit is the core-dump limit the engines are asked for: ulimits.core, or
// ContainerCore when it is empty. A Config built in code without ApplyDefaults --
// which is what the executors are handed and several tests construct -- carries an
// empty value, and `Ulimit=core=` or `core:` with nothing after it fails the unit.
func (b Container) CoreLimit() string {
	if b.Ulimits.Core == "" {
		return ContainerCore
	}
	return b.Ulimits.Core
}

// SystemdCoreLimit is CoreLimit in systemd's LimitCORE= spelling: infinity for the
// engines' -1, and the byte count as written otherwise.
func (b Container) SystemdCoreLimit() string {
	if v := b.CoreLimit(); v != "-1" {
		return v
	}
	return ContainerLimitCore
}

// Redundancy is everything about the HA group: whether there is one, who is in it, and
// the key its members authenticate to each other with.
//
// The on/off switch lives here rather than as a separate top-level scalar because the two
// were always one decision -- `redundancy.enabled: true` with no node table is not a deployable
// state, and neither is a node table nobody reads.
type Redundancy struct {
	// Enabled is "true" or "false" as written; RedundancyEnabled is the reader. It stays
	// a string rather than a bool so a value that is neither gets this schema's own
	// actionable error instead of yaml's. Omitted means false: HA provisions three
	// brokers, so it is opted into, never inherited.
	Enabled string `yaml:"enabled"`

	Primary Node `yaml:"primary"` // message_routing (also the standalone broker)
	Backup  Node `yaml:"backup"`  // message_routing (redundancy only)
	Monitor Node `yaml:"monitor"` // monitoring (redundancy only)

	// PSK is the pre-shared key the group's members authenticate with, and how it
	// reaches the broker differs by platform even though the value does not.
	//
	// On docker and podman it is MANDATORY -- refused at load when empty, with the
	// `openssl rand -base64 32` command in the message -- and is externalized like every
	// other container secret: mounted at
	// /mnt/secrets/redundancy_authentication_presharedkey_key and read through the
	// setting's own *keyfilepath variant. Nothing generates it: a key one host invented
	// is a key the other two never see, so it is the operator's to make and to copy.
	//
	// On Kubernetes it is OPTIONAL. Left empty, the operator generates its own key and
	// spec.preSharedAuthKeySecret is omitted entirely; set, the value becomes the
	// `preshared_auth_key` entry of the credentials Secret this tool builds from
	// semp.adminPass, and the CR points at that Secret -- so on Kubernetes a key needs
	// semp.adminPass, and validateK8s refuses one without it. The CRD fixes that key
	// name, so it is not ours to choose.
	PSK    string `yaml:"psk"`    // SOLBK_REDUNDANCY_PSK (secret)
	PSKEnv string `yaml:"pskEnv"` // env var holding psk instead
}

// Node is one redundancy-group member.
type Node struct {
	// Name is the broker's routername, and the container's hostname on docker/podman.
	//
	// MANDATORY for all three members of an HA container group, and not defaultable:
	// each name is the KEY of that node's entry in the group table EVERY host renders
	// (redundancy_group_node_<name>_connectvia), so a host filling in one it invented
	// would build a table the other two disagree with and the group would never form.
	//
	// OPTIONAL in a standalone container deployment, where there is one node and it is
	// always this host: the CLI fills it from the host's own OS hostname at load
	// (Config.FillStandaloneNodeName), which is what the broker would have called
	// itself anyway. Not read at all on Kubernetes -- the operator names the pods after
	// kubernetes.name.
	Name string `yaml:"name"`
	// Addr is the host the other members reach this node at -- an IP or a resolvable
	// name. Named addr rather than ip because a DNS name has always been valid here and
	// calling it "ip" invited an address-shaped answer to a question that accepts both.
	Addr string `yaml:"addr"`
}
