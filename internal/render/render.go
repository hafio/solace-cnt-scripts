// Package render turns a validated config.Config into the deployment artifacts
// each platform applies:
//
//   - BrokerCR         -- the Kubernetes PubSubPlusEventBroker custom resource
//   - EnvPairs         -- the ordered Solace key=value config both container engines share
//   - Quadlet          -- a podman systemd .container unit
//   - Compose          -- a docker compose file
//   - ComposeTeardown  -- the compose file a docker remove hands `down`
//   - ContainerSecrets -- the secret values both engines externalize
//
// It is the Go port of the bash generators: gen_yaml (020-deploy-broker.sh),
// gen_env_pairs (docker-podman/000-env.sh), gen_quadlet (podman-020) and
// gen_compose (docker-020).
//
// Every artifact is written by the shared module's renderers: the compose file by
// compose.File, the quadlet unit by quadlet.Unit and the Kubernetes documents by
// kubernetes.Manifest, each from one description this package builds (container.go,
// brokercr.go). The module holds every value to its sink's grammar before it writes a
// line, so each function here returns an error: the module's problems, printed as one
// list (Problems). The ownership labels, the quoting and the key order are the
// module's; what this package keeps is what only this tool knows -- the broker's
// settings (EnvPairs), its secrets (ContainerSecrets) and the shape of its custom
// resource.
//
// No deployment artifact here ever carries a secret value: every secret is
// externalized (podman's secret store, docker's environment-sourced compose
// secrets) and referenced by name, so a rendered artifact is safe to print, diff,
// and commit.
//
// NOTHING here emits a secret value any more. The container artifacts reference their
// secrets by name (podman) or by environment variable (docker), and the Kubernetes Secret
// manifests -- the one artifact that does carry values -- are built in internal/k8s. So
// every byte this package produces is safe to show, on every platform.
//
// Both engines deliver secrets to the broker the same way k8s does: as files the
// broker reads through the setting's *filepath variant, mounted under
// /mnt/secrets under the name of the setting they feed -- deliberately not the
// engines' own /run/secrets (see secretMount).
//
// Every function here is a pure function of the config (no I/O, no exec), so the
// output is stable and golden-tested in render_test.go.
package render

import (
	"fmt"
	"strconv"
	"strings"

	"solace/internal/config"
)

// In-container paths the broker image expects.
const (
	// DataMount is where the broker keeps its data, and so where the data directory goes.
	DataMount = "/var/lib/solace"
	certMount = "/mnt/certs/server/tls.pem"
	// secretMount is where THIS TOOL tells both engines to put a file-backed
	// secret. Deliberately not /run/secrets, which is where each engine would put
	// them if left to itself:
	//
	//   - it is the engine's own default, so a bare `target=` lands there whatever
	//     this tool intended, which makes a half-finished move silent rather than
	//     loud (see Target below);
	//   - on RHEL and OpenShift, CRI-O bind-mounts host subscription data over
	//     /run/secrets in every container, which would shadow anything mounted at
	//     the same path. That does not arise for docker and podman here, but it is
	//     the reason not to build on a directory the platform believes it owns.
	//
	// One constant, so the *filepath settings the broker reads and the mount the
	// engine performs cannot disagree.
	secretMount = "/mnt/secrets"
)

// EnvPair is one Solace broker configuration setting. Both container engines
// consume the same ordered list; only the on-disk framing differs.
type EnvPair struct{ Key, Value string }

// Assignment renders the pair as "key=value" (podman Environment=, env-file line).
func (p EnvPair) Assignment() string { return p.Key + "=" + p.Value }

// Suffixes for the engine-side secret names. The name is the container name plus
// one of these: it is a host-wide identifier (a podman secret in the host's store,
// a host environment variable feeding compose), so two brokers on one host must
// not collide -- while the default container name "solace" keeps the names the
// tool has always used. The deploy artifact and the secret-creation script derive
// them the same way, and nothing else consumes them.
const (
	adminPassSuffix = "-admin-password"
	pskSuffix       = "-redundancy-psk"
	certPassSuffix  = "-tls-passphrase"
	certSuffix      = "-tls-servercertificate"

	// filePathSuffix turns a broker setting into its "read the value from this
	// file" variant (username_admin_password ->
	// username_admin_passwordfilepath). Every platform uses this form: secrets
	// reach the broker as files, never as environment values.
	filePathSuffix = "filepath"

	// certFilePathKey is the server certificate's own *filepath setting, spelled
	// out because it does NOT follow filePathSuffix's pattern: this one setting
	// carries an underscore before "filepath" where every credential setting does
	// not. Deriving it as "tls_servercertificate" + filePathSuffix would produce
	// tls_servercertificatefilepath -- a setting the broker does not read -- and
	// nothing would report the mistake, because neither engine nor broker errors on
	// an unknown environment key. TLS would simply be off.
	certFilePathKey = "tls_servercertificate_filepath"
)

// secretSpec is one secret of this deployment before the engine-side name is
// known: the broker setting it feeds, the env-file key it came from, its value,
// and the suffix that names it on the host. ContainerSecrets adds the container
// name; EnvPairs needs only the setting, since the in-container path is derived
// from it and is therefore identical on both engines.
type secretSpec struct {
	envKey     string
	configKey  string
	value      string
	nameSuffix string
}

// containerSecretSpecs lists the values that must never appear in a deploy
// artifact: the admin password (always), one password per additional CLI user, the
// redundancy pre-shared key in HA, and the server-certificate passphrase when the
// key is encrypted. The order is fixed -- config order for the users -- so the
// rendered references and the secret-creation script are deterministic and
// golden-testable.
func containerSecretSpecs(c *config.Config) []secretSpec {
	specs := []secretSpec{{
		envKey:     "username_" + config.AdminUser + "_password",
		configKey:  "semp.adminPass",
		value:      c.SEMP.AdminPass,
		nameSuffix: adminPassSuffix,
	}}
	// Usernames are unique and identifier-checked by config.Validate, so both the
	// host-side name and the in-container filename are unique without further work.
	for _, u := range c.SEMP.AdditionalUsers {
		specs = append(specs, secretSpec{
			envKey:     "username_" + u.Username + "_password",
			configKey:  "semp.additionalUsers." + u.Username + ".password",
			value:      u.Password,
			nameSuffix: "-user-" + u.Username + "-password",
		})
	}
	if c.RedundancyEnabled() {
		specs = append(specs, secretSpec{
			envKey:     "redundancy_authentication_presharedkey_key",
			configKey:  "redundancy.psk",
			value:      c.Redundancy.PSK,
			nameSuffix: pskSuffix,
		})
	}
	// Only when the key is actually encrypted: an empty passphrase must not
	// produce a secret the broker would then try to unlock a plain key with. A
	// tls.certPassphraseEnv states it too, as ManagesAdminSecret reads
	// semp.adminPassEnv: the full load refuses that variable unset, and a light load
	// leaves the value empty but still needs the name, so `remove` deletes the secret
	// `deploy` created.
	if c.TLS.CertPassphrase != "" || c.TLS.CertPassphraseEnv != "" {
		specs = append(specs, secretSpec{
			envKey:     "tls_servercertificate_passphrase",
			configKey:  "tls.certPassphrase",
			value:      c.TLS.CertPassphrase,
			nameSuffix: certPassSuffix,
		})
	}
	return specs
}

// ContainerSecret is one broker setting whose value is a secret, kept out of
// every deployment artifact. Both engines mount Value as a file at MountPath and
// point FilePathKey at it; they differ only in where the value comes from --
// podman's own secret store, or a host environment variable compose reads. Value
// is only ever handed to the engine, never rendered into an artifact.
type ContainerSecret struct {
	Name      string // engine-side secret name (container name + suffix)
	EnvKey    string // the broker setting this secret feeds
	Value     string // the secret itself
	ConfigKey string // the env-file key it came from, for actionable errors

	// SourceFiles names the host files whose concatenation IS this secret's value,
	// for the one secret whose bytes do not come from the env file: the server
	// certificate bundle. Empty for every credential secret.
	//
	// It is diagnostic, not the read itself -- reports name these files, and the
	// actual bundle is built by broker.ServerCertBundle, which is the only place
	// that refuses a tls.cert already carrying a private key. render is pure and
	// may not open a file, so Value is empty here until something outside this
	// package resolves it (container.ResolveSecretValues).
	SourceFiles []string

	// mount and filePathKey override the derived in-container path and broker
	// setting for a secret that does not live under secretMount. Unexported so only
	// this package can mint one: every other ContainerSecret, including the literals
	// a caller that builds a Config in code keeps the derived behaviour with a zero value.
	mount       string
	filePathKey string
}

// FilePathKey is the broker setting that reads the value from the mounted secret
// file instead of taking it directly.
func (s ContainerSecret) FilePathKey() string {
	if s.filePathKey != "" {
		return s.filePathKey
	}
	return s.EnvKey + filePathSuffix
}

// MountPath is where the secret's file appears inside the container. It is named
// after the broker setting rather than the host-side secret name, so the layout
// inside the container is the same on every host and matches the data keys of the
// equivalent Kubernetes Secret.
func (s ContainerSecret) MountPath() string {
	if s.mount != "" {
		return s.mount
	}
	return secretFilePath(s.EnvKey)
}

// Target is what compose's `target:` and podman's `target=` take, and it must be
// the ABSOLUTE in-container path rather than a bare filename.
//
// This is the half of the secrets-directory move that is easy to miss and fails
// silently. Given a bare name, both engines resolve it under their OWN
// /run/secrets: the file is created, the container starts, and the broker looks for
// it at the secretMount path this tool put in the *filepath settings and finds
// nothing. Nothing errors -- authentication just fails later, somewhere else. So
// Target returns MountPath rather than deriving a name from it, which makes the two
// one expression that cannot drift.
//
// A path-valued target= is a podman 4.5 feature (the floor is 4.7) and needs compose
// 2.23.1 on the docker side; both are recorded in docs/operations.md's version
// floors, and neither is enforced at runtime.
func (s ContainerSecret) Target() string { return s.MountPath() }

// EnvVar is the host environment variable docker's compose file reads this
// secret's value from: the uppercased secret name with every character a variable
// name cannot carry replaced by '_'. A name starting with a digit gets a leading
// '_', since a shell cannot export the former.
func (s ContainerSecret) EnvVar() string {
	var b strings.Builder
	for i, r := range strings.ToUpper(s.Name) {
		switch {
		case r >= 'A' && r <= 'Z':
			b.WriteRune(r)
		case r >= '0' && r <= '9':
			if i == 0 {
				b.WriteByte('_')
			}
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
	}
	return b.String()
}

// CertDigestLabel is the annotation carrying the sha256 of the server certificate bundle
// on the Kubernetes TLS Secret, which is how a redeploy tells a renewed certificate from an
// unchanged one without reading the key back. The container platforms do not use it: podman
// compares the stored secret's value itself, and docker compares the deploy digest.
const CertDigestLabel = "solace-util.sha256"

// DeployDigestLabel is the container label docker's compose file carries to make a
// change to a secret's VALUE visible to compose: compose compares a service's
// configuration, not the content of a secret, so a rotated password under an unchanged
// file would keep the old container. The label's value is interpolated from the compose
// child's environment (DeployDigestEnvVar), where the deploy sets the digest of the
// file and every value the child receives, so any change recreates the container and an
// unchanged deploy changes nothing.
const DeployDigestLabel = "solace-util.deploy-sha256"

// DeployDigestEnvVar is the compose-environment variable that fills DeployDigestLabel.
// It is a fixed name, so no config text can fold into a name the child's loader reads,
// and it cannot equal a secret's EnvVar, which always ends in a different suffix.
const DeployDigestEnvVar = "SOLACE_DEPLOY_SHA256"

// secretFilePath is the in-container path of the secret feeding setting envKey.
func secretFilePath(envKey string) string { return secretMount + "/" + envKey }

// ContainerSecrets is the deployment's secrets with their engine-side names for
// platform p, which is what the artifacts reference and the Manager creates.
func ContainerSecrets(c *config.Config, p config.Platform) []ContainerSecret {
	prefix := c.ContainerBlock(p).Name
	specs := containerSecretSpecs(c)
	secrets := make([]ContainerSecret, 0, len(specs)+1)
	for _, s := range specs {
		secrets = append(secrets, ContainerSecret{
			Name:      prefix + s.nameSuffix,
			EnvKey:    s.envKey,
			Value:     s.value,
			ConfigKey: s.configKey,
		})
	}
	// The server certificate, appended LAST so no existing index or golden moves. Its
	// value is the bundle the broker needs in ONE file -- the private key, the
	// certificate, then the tls.cas chain (broker.ServerCertBundle) -- and both engines
	// deliver it the way they deliver every other credential: docker from the compose
	// child's environment, podman from its own secret store, each mounted at certMount
	// with the engine's default 0444 mode, so any run user can read it, root or not.
	// Nothing is written to the host.
	//
	// It is NOT a containerSecretSpecs entry, which is the trap worth naming: EnvPairs
	// walks that list directly, so a spec would emit a second, wrongly spelled
	// *filepath pair pointing under secretMount, colliding with the correct one this
	// renderer already emits (certFilePathKey).
	if c.TLS.Cert != "" && c.TLS.CertKey != "" {
		secrets = append(secrets, ContainerSecret{
			Name:      prefix + certSuffix,
			EnvKey:    "tls_servercertificate",
			ConfigKey: "tls.cert",
			// Value stays empty here: render may not read a file. The order is the
			// bundle's own (broker.ServerCertBundle): key, certificate, chain.
			SourceFiles: append([]string{c.TLS.CertKey, c.TLS.Cert}, c.TLS.CAs...),
			mount:       certMount,
			filePathKey: certFilePathKey,
		})
	}
	return secrets
}

// EnvPairs ports gen_env_pairs: the ordered broker config for a container host,
// branching on redundancy. id is this host's resolved identity (ResolveNode).
// It takes no platform: every value it reads is shared, since the docker and
// podman broker configuration is identical and only the framing differs.
//
// No secret value is here: each one is externalized (ContainerSecrets) and this
// list only points the broker at the file it will be mounted as, so it is safe to
// print in full.
func EnvPairs(c *config.Config, id config.NodeIdentity) []EnvPair {
	// No TZ here: the timezone is the description's own field (workload.Spec.Timezone),
	// which both renderers write as TZ, and the module refuses a TZ in the environment
	// beside it.
	pairs := []EnvPair{
		{"routername", id.Hostname},
		{"nodetype", id.NodeType},
	}

	if c.RedundancyEnabled() {
		if id.ActiveStandby != "" {
			pairs = append(pairs, EnvPair{"redundancy_activestandbyrole", id.ActiveStandby})
		}
		pairs = append(pairs,
			EnvPair{"redundancy_enable", "yes"},
			EnvPair{"configsync_enable", "yes"},
		)
		n := c.Redundancy
		pairs = append(pairs,
			EnvPair{groupKey(n.Primary.Name, "connectvia"), n.Primary.Addr},
			EnvPair{groupKey(n.Primary.Name, "nodetype"), "message_routing"},
			EnvPair{groupKey(n.Backup.Name, "connectvia"), n.Backup.Addr},
			EnvPair{groupKey(n.Backup.Name, "nodetype"), "message_routing"},
			EnvPair{groupKey(n.Monitor.Name, "connectvia"), n.Monitor.Addr},
			EnvPair{groupKey(n.Monitor.Name, "nodetype"), "monitoring"},
		)
		// Cert AND CertKey, the same guard ContainerSecrets and Quadlet apply. They
		// are what create and mount the file these settings point at, so a cert with
		// no key would enable mate-link TLS against a certificate that was never
		// delivered -- and the broker would fail to come up rather than say so here.
		if c.TLS.Cert != "" && c.TLS.CertKey != "" {
			pairs = append(pairs,
				EnvPair{"configsync_tls_enable", "yes"},
				EnvPair{"redundancy_matelink_tls_enable", "yes"},
			)
		}
	} else {
		pairs = append(pairs, EnvPair{"redundancy_enable", "no"})
	}

	if c.TLS.Cert != "" && c.TLS.CertKey != "" {
		pairs = append(pairs, EnvPair{certFilePathKey, certMount})
	}

	// Every scaling knob reaches the container in the same order and under the
	// same broker setting names the k8s CR writes into spec.systemScaling -- one
	// schema block, one set of settings, two ways of delivering them. They are
	// emitted unconditionally so the artifact states the whole sizing rather
	// than leaving the broker's internal defaults to fill the gaps invisibly.
	//
	// That the two platforms share every name is a constraint worth keeping, not
	// a coincidence: it is what lets config.scalingKeys name ONE destination per
	// setting. A setting whose name had to differ per platform could not be
	// expressed there at all -- which is a real limit, because a systemd
	// Environment= name is alphanumeric and underscore only, so a broker setting
	// spelled with a hyphen cannot reach a container this way.
	pairs = append(pairs,
		EnvPair{"system_scaling_maxconnectioncount", itoa(c.Scaling.MaxConnections)},
		EnvPair{"system_scaling_maxqueuemessagecount", itoa(c.Scaling.MaxQueueMessages)},
		EnvPair{"system_scaling_maxkafkabridgecount", itoa(c.Scaling.MaxKafkaBridge)},
		EnvPair{"system_scaling_maxkafkabrokerconnectioncount", itoa(c.Scaling.MaxKafkaConnections)},
		EnvPair{"system_scaling_maxbridgecount", itoa(c.Scaling.MaxBridges)},
		EnvPair{"system_scaling_maxsubscriptioncount", itoa(c.Scaling.MaxSubscriptions)},
		EnvPair{"system_scaling_maxguaranteedmessagesize", itoa(c.Scaling.MaxGuaranteedMsgMB)},
		EnvPair{"messagespool_maxspoolusage", itoa(c.Scaling.MaxSpoolUsageMB)},
		EnvPair{"username_" + config.AdminUser + "_globalaccesslevel", "admin"},
	)

	// An additional user's access level is not a secret, so it rides the artifact
	// like any other setting; only the password is externalized (below).
	for _, u := range c.SEMP.AdditionalUsers {
		pairs = append(pairs, EnvPair{"username_" + u.Username + "_globalaccesslevel", u.AccessLevel})
	}

	// Point each secret-bearing setting at the file the engine mounts it as. The
	// path derives from the setting, not from the per-host secret name, so both
	// engines emit exactly these lines and the value stays out of the artifact.
	for _, s := range containerSecretSpecs(c) {
		pairs = append(pairs, EnvPair{s.envKey + filePathSuffix, secretFilePath(s.envKey)})
	}
	return pairs
}

// SecretPreflight reports the first secret this deployment cannot create because its value
// is unset. Creating an EMPTY secret is worse than refusing: the broker starts with a blank
// password or mate-link key and fails later, obscurely, somewhere else.
//
// Its one caller is Manager.prepareSecrets, and only outside the Echo runner. On a loaded
// env file the credential values have already been checked by config.Validate -- the psk in
// particular is mandatory in an HA container group -- so this is the backstop for a Config
// built in code rather than the everyday gate, and it must stay cheap and value-only.
func SecretPreflight(c *config.Config, p config.Platform) error {
	for _, s := range ContainerSecrets(c, p) {
		if s.Value != "" {
			continue
		}
		// A file-backed secret has no value in the env file, so this check cannot
		// speak about it: its message says "set it in the env file", which for the
		// certificate would be a lie -- tls.cert IS set, the bytes just live on the
		// host. Readability is enforced where the files are actually read
		// (container.ResolveSecretValues), which fails loud naming the file.
		if len(s.SourceFiles) > 0 {
			continue
		}
		hint := ""
		if s.ConfigKey == "redundancy.psk" {
			// Nothing generates this any more -- it is the operator's to make -- so the hint
			// is the command and the rule, the same pair config.validateContainerPSK prints
			// when it refuses the file one layer earlier.
			hint = ". Generate one with `openssl rand -base64 32` and use the SAME value in " +
				"the env file on all three hosts"
		}
		return fmt.Errorf("%s is empty but the deploy needs it as secret %q; set it in the env file%s",
			s.ConfigKey, s.Name, hint)
	}
	return nil
}

// SecretScript is gone, and nothing replaced it.
//
// It rendered the secret-CREATION step for `generate secrets broker`: `podman secret
// create` lines for podman, `export VAR=...` lines for docker. Both carried the values,
// which made it the one renderer in this package that emitted a secret at all -- the
// property the package doc otherwise claims outright.
//
// The command it served is gone with the `generate secrets` sub-tree. On both container
// platforms a secret cannot be part of the deploy artifact, so the only thing that command
// could print was the values, and `broker deploy` creates them itself (podman through its
// secret store, docker through the compose child's environment) -- so nothing needed a
// script to run by hand. On Kubernetes a Secret manifest IS the artifact, so the values
// live in `broker generate` there instead.
//
// SecretPreflight below stays: deploy runs it, and it is what turns a missing value into a
// named config key rather than an engine error.

// --- small helpers -----------------------------------------------------------

func groupKey(node, suffix string) string {
	return "redundancy_group_node_" + node + "_" + suffix
}

func itoa(i int) string { return strconv.Itoa(i) }
