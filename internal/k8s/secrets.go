package k8s

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"

	"github.com/hafio/go-deploy-utility/containerart/kubernetes"
	"github.com/hafio/go-deploy-utility/containerart/workload"

	"solace/internal/broker"
	"solace/internal/config"
	"solace/internal/render"
)

// The Secrets this tool builds are the shared module's documents (kubernetes.Secret,
// TLSSecret and RegistrySecret), written by kubernetes.Manifest, which matches the shape of
// `kubectl create secret ... -o yaml`: data only, every value base64, every key quoted and
// sorted, and the ownership labels and the lib annotation on every one. Building the
// manifest in Go and applying it on stdin (`apply -f -`) is behavior-equivalent to the bash
// `create secret --from-literal=...` form (012) but keeps every secret value off the argv and
// out of an echoed command, which the bash form leaked (012:26,36,39,43).

// renderSecrets writes docs as one manifest owned by owner. The error is the module's
// problems, one per line, none of which carries a secret value (render.Problems); what names
// the artifact in it.
func renderSecrets(owner workload.Identity, what string, docs ...kubernetes.Doc) ([]byte, error) {
	b, err := kubernetes.Manifest{Owner: owner, Docs: docs}.Render()
	if err != nil {
		return nil, render.Problems(what, err)
	}
	return b, nil
}

// brokerOwner is the identity the broker's Secrets carry: the instance is kubernetes.name, as
// the broker resource's own is.
func brokerOwner(cfg *config.Config) workload.Identity {
	return render.Owner(cfg.K8s.Name, cfg.ToolVersion())
}

// pskSecretKey is the entry the operator reads a pre-shared key from. Fixed by the CRD
// (spec.preSharedAuthKeySecret's description names it), so it is spelled once here rather
// than derived from anything of ours.
const pskSecretKey = "preshared_auth_key"

// adminPassKey is the credentials Secret's admin-password entry, the operator's spelling
// again (spec.adminCredentialsSecret's description names it). It is written here and read
// back by ReadAdminPassword, so it is spelled once for both.
const adminPassKey = "username_admin_password"

// AdminSecret builds the Opaque secret holding broker credentials, porting the
// user-secret of 012:26-32: username_admin_password and an optional
// username_monitor_password. It is built only under config.Config.ManagesAdminSecret --
// GenSecrets asks -- and fails loud on an empty admin password or no name to build under.
//
// admin.additionalUsers are deliberately NOT here, and the reason is the operator's:
// it reads only the two keys above out of this Secret, so extra username_<user>_password
// keys are ignored and including them wrote passwords into a Secret nothing ever read
// (verified against a live cluster). They get a Secret of their own instead --
// AdditionalUsersSecret, named in the CR's spec.extraEnvVarsSecret.
//
// The split is not tidiness. extraEnvVarsSecret is projected with envFrom, which turns
// EVERY key of the Secret it names into an environment variable: point it at this one and
// the admin and monitor passwords land in the pod environment too, to get the extra users
// in. A separate Secret puts exactly the additional users' material there and nothing else.
func AdminSecret(cfg *config.Config) ([]byte, error) {
	if cfg.SEMP.AdminPass == "" {
		return nil, fmt.Errorf("semp.adminPass must be set to build the admin secret")
	}
	name := cfg.AdminSecretName()
	if name == "" {
		// Unreachable from a loaded config: Load requires kubernetes.name, and the
		// password above then derives <kubernetes.name>-admin.
		return nil, fmt.Errorf("the admin secret has no name: set kubernetes.name so " +
			"<kubernetes.name>-admin can be derived")
	}
	data := map[string][]byte{
		adminPassKey: []byte(cfg.SEMP.AdminPass),
	}
	if cfg.SEMP.MonitorPass != "" {
		data["username_monitor_password"] = []byte(cfg.SEMP.MonitorPass)
	}
	// The pre-shared key rides in the SAME Secret rather than one of its own: the CR
	// references it through a separate field (preSharedAuthKeySecret), so one Secret
	// object can serve both, and a second object would be another thing to create,
	// name, and clean up for one extra key.
	//
	// `preshared_auth_key` is the CRD's spelling, not ours -- the operator looks for
	// exactly that entry, so it is written as a constant rather than derived.
	if psk := cfg.Redundancy.PSK; psk != "" {
		data[pskSecretKey] = []byte(psk)
	}
	return renderSecrets(brokerOwner(cfg), "admin Secret", kubernetes.Secret{
		Meta: kubernetes.Meta{Name: name, Namespace: cfg.K8s.Namespace},
		Data: data,
	})
}

// AdditionalUsersSecret builds the Opaque Secret behind admin.additionalUsers, which the
// broker CR names in spec.extraEnvVarsSecret. Returns nil when none are configured: the CR
// then omits the field, and a Secret with no data is not worth applying.
//
// Both halves of each user ride the environment here, which is the one place this platform
// departs from the container convention of mounting every secret as a file. The CRD has no
// way to mount an arbitrary Secret -- its spec offers extraEnvVars, extraEnvVarsCM and
// extraEnvVarsSecret, and no volume passthrough -- so username_<u>_passwordfilepath would
// name a path nothing creates. The env-var form is the only one the operator can deliver,
// and it is why config.validateAdditionalUsers holds these usernames to a stricter rule on
// Kubernetes than elsewhere: envFrom silently DROPS keys that are not valid variable names.
func AdditionalUsersSecret(cfg *config.Config) ([]byte, error) {
	if len(cfg.SEMP.AdditionalUsers) == 0 {
		return nil, nil
	}
	data := make(map[string][]byte, len(cfg.SEMP.AdditionalUsers)*2)
	for _, u := range cfg.SEMP.AdditionalUsers {
		if u.Password == "" {
			return nil, fmt.Errorf("semp.additionalUsers %q has no password to build a secret from", u.Username)
		}
		// The access level is not a secret, but it rides the same Secret because it has
		// to reach the broker as an environment variable too and extraEnvVarsSecret is
		// the only channel the CRD gives us. The container platforms put it in the
		// artifact instead, where it is not sensitive.
		data["username_"+u.Username+"_globalaccesslevel"] = []byte(u.AccessLevel)
		data["username_"+u.Username+"_password"] = []byte(u.Password)
	}
	return renderSecrets(brokerOwner(cfg), "additional users Secret", kubernetes.Secret{
		Meta: kubernetes.Meta{Name: cfg.AdditionalUsersSecretName(), Namespace: cfg.K8s.Namespace},
		Data: data,
	})
}

// TLSSecret builds the kubernetes.io/tls secret from the configured server
// certificate, porting 012:39 / 051:32: tls.crt is the certificate followed by any
// trusted CAs (the bash `--cert <(cat cert cas)`), tls.key is the private key. Both
// files are read from disk here; the manifest is applied on stdin so the key never
// reaches an argv or an echoed command.
func TLSSecret(cfg *config.Config) ([]byte, error) {
	if cfg.TLS.Cert == "" || cfg.TLS.CertKey == "" {
		return nil, fmt.Errorf("tls.cert and tls.certKey must both be set to build the TLS secret")
	}
	name := cfg.TLSServerSecretName()
	if name == "" {
		// Unreachable from a loaded config: Load requires kubernetes.name, and the pair above
		// then derives <kubernetes.name>-tls. Reaching it means a Config built in code with
		// no kubernetes.name.
		return nil, fmt.Errorf("the TLS secret has no name: set kubernetes.name so " +
			"<kubernetes.name>-tls can be derived")
	}
	key, crt, err := readTLSMaterial(cfg)
	if err != nil {
		return nil, err
	}
	return renderSecrets(brokerOwner(cfg), "TLS Secret", kubernetes.TLSSecret{
		Meta: kubernetes.Meta{
			Name:        name,
			Namespace:   cfg.K8s.Namespace,
			Annotations: []kubernetes.Annotation{{Key: render.CertDigestLabel, Value: tlsDigest(key, crt)}},
		},
		Cert: crt,
		Key:  key,
	})
}

// readTLSMaterial reads the TLS Secret's two entries off disk: the key, and the
// certificate with every tls.cas file appended, which is the chain tls.crt holds. The
// chain is joined by broker.JoinPEM, so a file without a trailing newline cannot glue the
// next file's first line onto its last.
func readTLSMaterial(cfg *config.Config) (key, crt []byte, err error) {
	cert, err := os.ReadFile(cfg.TLS.Cert)
	if err != nil {
		return nil, nil, fmt.Errorf("read tls.cert %q: %w", cfg.TLS.Cert, err)
	}
	chain := [][]byte{cert}
	for _, ca := range cfg.TLS.CAs {
		caBytes, err := os.ReadFile(ca)
		if err != nil {
			return nil, nil, fmt.Errorf("read tls CA %q: %w", ca, err)
		}
		chain = append(chain, caBytes)
	}
	crt = broker.JoinPEM(chain...)
	key, err = os.ReadFile(cfg.TLS.CertKey)
	if err != nil {
		return nil, nil, fmt.Errorf("read tls.certKey %q: %w", cfg.TLS.CertKey, err)
	}
	return key, crt, nil
}

// tlsDigest is the render.CertDigestLabel value the TLS Secret carries: the sha256 of
// the key followed by the certificate chain as the Secret holds them, CAs included, so
// a renewed CA marks the change as surely as a renewed certificate. It is an
// annotation rather than a label because a label value stops at 63 characters and
// the hex digest is 64.
func tlsDigest(key, crt []byte) string {
	sum := sha256.Sum256(append(append([]byte{}, key...), crt...))
	return hex.EncodeToString(sum[:])
}

// registrySecret is the kubernetes.io/dockerconfigjson pull secret named name in namespace
// ns for cfg.Image's registry, user and password, porting 012:43. It backs both the broker
// image-pull secret (DockerRegistrySecret) and the operator's fixed "regcred"
// (operatorRegcred, 010:29), which live in different namespaces. The auths key is
// image.registry, or Docker Hub's key (kubernetes.DockerHubKey) when the image names no
// registry: an empty key would match no registry at all.
func registrySecret(cfg *config.Config, name, ns string, unowned bool) kubernetes.RegistrySecret {
	registry := cfg.Image.Registry
	if registry == "" {
		registry = kubernetes.DockerHubKey
	}
	return kubernetes.RegistrySecret{
		Meta:     kubernetes.Meta{Name: name, Namespace: ns},
		Registry: registry,
		Username: cfg.Image.User,
		Password: cfg.Image.Pass,
		Unowned:  unowned,
	}
}

// DockerRegistrySecret builds the broker image-pull secret -- named
// <kubernetes.name>-image-pull (config.Config.ImagePullSecretName) -- in the broker
// namespace. Called only when
// ManagesImagePullSecret is true, so the derived name is always a real name here, never "".
func DockerRegistrySecret(cfg *config.Config) ([]byte, error) {
	name := cfg.ImagePullSecretName()
	if name == "" {
		return nil, fmt.Errorf("image-pull secret name must not be empty")
	}
	return renderSecrets(brokerOwner(cfg), "image-pull Secret", registrySecret(cfg, name, cfg.K8s.Namespace, false))
}

// operatorRegcredName is the fixed name of the operator's image-pull Secret. Named
// rather than inlined because OperatorDelete has to remove it BY NAME: it is applied
// separately from the bundle, and the operator namespace that would otherwise reap it is
// deliberately never deleted. Fixed rather than derived the way the broker's own pull
// secret is (config.Config.ImagePullSecretName) is the operator's own deliberate choice:
// the operator install is one thing shared by every env file in the cluster, so there is
// no per-file name to derive it from, and "regcred" stays the name whether or not this env
// file names its own kubernetes.secrets.imagePull.existing.
const operatorRegcredName = "regcred"

// operatorRegcred builds the operator's image-pull secret under the fixed name "regcred" in
// the operator namespace opNS (010:29), from the image.* account for image.registry: the
// operator image is always pulled from that registry. It is written unowned (K10): no label
// and no annotation, since the operator is shared by every env file in the cluster and the
// Secret is handled by its name. The owner the module still asks for names the operator, and
// none of it is written.
func operatorRegcred(cfg *config.Config, opNS string) ([]byte, error) {
	return renderSecrets(render.Owner(operatorOwnerInstance, ""), "operator image-pull Secret",
		registrySecret(cfg, operatorRegcredName, opNS, true))
}

// operatorOwnerInstance is the instance of the identity operatorRegcred hands the module,
// which writes nothing of it for an unowned document.
const operatorOwnerInstance = "operator"
