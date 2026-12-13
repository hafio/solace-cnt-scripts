package k8s

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/hafio/go-deploy-utility/kube"
	"github.com/hafio/go-deploy-utility/runner"

	"solace/internal/config"
)

// adminsecret.go is where this deployment's admin password lives on Kubernetes when the
// env file does not carry it, and the one deploy that would lose it.
//
// config.Config.AdminSecretName decides what the CR names: a Secret this tool builds from
// semp.adminPass, one it only references, or none -- in which case the Solace operator
// generates <kubernetes.name>-pubsubplus-admin-creds with a random password. The last two
// leave this tool without the password, so the commands that authenticate read it back
// from the cluster (ReadAdminPassword), and `broker deploy` refuses the one transition
// that would leave nobody holding it (AdminPasswordPreflight).
//
// That transition exists because the broker reads its admin password from the Secret
// only when it boots on a FRESH data volume (Solace's configuration keys are evaluated
// "upon initial startup ... or after a reload to the default configuration", and the
// operator guide says changing the Secret later "will not result in password updates in
// the broker"). The operator's generated Secret is owned by the CR and deleted with it,
// while `broker remove` keeps the data by default -- so a redeploy onto that data would
// get a new random password the broker ignores.

// AdminSecretInUse is the Secret the broker's admin password is in: the one the CR names
// (config.Config.AdminSecretName), or, when it names none, the one the operator generates
// (config.Config.OperatorAdminSecretName).
func AdminSecretInUse(cfg *config.Config) string {
	if name := cfg.AdminSecretName(); name != "" {
		return name
	}
	return cfg.OperatorAdminSecretName()
}

// ReadAdminPassword reads the broker's admin password back out of AdminSecretInUse, for a
// command that must authenticate when the env file carries no semp.adminPass, or a light
// command whose semp.adminPassEnv names an unset variable. It goes through readSecretKey,
// the reader replication already uses, and adds the next step that fits whichever Secret
// it was.
func ReadAdminPassword(r runner.Runner, cfg *config.Config) (string, error) {
	cmd, err := cfg.ClusterCommand()
	if err != nil {
		return "", err
	}
	name := AdminSecretInUse(cfg)
	pass, err := readSecretKey(r, cmd, cfg.K8s.Namespace, name, adminPassKey, fmt.Sprintf("broker %q", cfg.K8s.Name))
	if err == nil {
		return pass, nil
	}
	var next string
	switch {
	case cfg.ManagesAdminSecret():
		// A light command whose semp.adminPassEnv names a variable this shell does not
		// hold: the password is in the Secret deploy built from it.
		why := "semp.adminPassEnv gives no password in this shell"
		if unset := cfg.UnsetSecret(&cfg.SEMP.AdminPass); unset != nil {
			why = unset.Error()
		}
		next = fmt.Sprintf("%s. The password is read back from %s instead, the Secret `broker deploy` builds from "+
			"semp.adminPassEnv: it must exist in namespace %s with the key %s -- deploy the broker first, or "+
			"export the variable", why, name, cfg.K8s.Namespace, adminPassKey)
	case cfg.AdminSecretName() == "":
		next = fmt.Sprintf("semp.adminPass and kubernetes.secrets.credentials.existing are both unset, so the "+
			"Solace operator generates %s when it first reconciles the broker -- deploy the broker first, or set "+
			"semp.adminPass", name)
	default:
		next = fmt.Sprintf("kubernetes.secrets.credentials.existing names %s, which this tool references but "+
			"never creates: it must exist in namespace %s with the key %s -- or set semp.adminPass", name,
			cfg.K8s.Namespace, adminPassKey)
	}
	return "", fmt.Errorf("%w\n  %s. Reading it needs `get secrets` in namespace %s", err, next, cfg.K8s.Namespace)
}

// LiveAdminSecret reads the admin Secret the running broker's CR names. found is false
// when no broker of this name exists in the namespace, or when the runner answered
// nothing at all (the preview and test seams). name is "" for a broker on the operator's
// generated Secret.
//
// The CR is read BY NAME, so `get` on the kind is all it takes -- the permission a deploy
// already needs to confirm its own apply -- rather than `list`, which a Role written for
// this tool's own operations need not grant.
func (c *Cluster) LiveAdminSecret(ctx context.Context) (name string, found bool, err error) {
	raw, err := c.outKube(ctx, func(b []string) runner.Cmd {
		return kube.Get(b, kube.GetOptions{Namespace: c.ns(), IgnoreNotFound: true, Output: "json"}, brokerResource, c.Cfg.K8s.Name)
	})
	if err != nil {
		return "", false, err
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		return "", false, nil
	}
	var brokers struct {
		Items []struct {
			Metadata objectMeta `json:"metadata"`
			Spec     struct {
				AdminCredentialsSecret string `json:"adminCredentialsSecret"`
			} `json:"spec"`
		} `json:"items"`
	}
	if err := json.Unmarshal(normalizeToList(raw), &brokers); err != nil {
		return "", false, fmt.Errorf("decode the brokers in namespace %q: %w", c.ns(), err)
	}
	for _, b := range brokers.Items {
		if b.Metadata.Name == c.Cfg.K8s.Name {
			return b.Spec.AdminCredentialsSecret, true, nil
		}
	}
	return "", false, nil
}

// AdminPasswordPreflight refuses the deploy that is certain to leave the broker with an
// admin password nobody holds. It applies only when the CR will name no admin Secret, so
// the operator generates one:
//
//   - the broker already runs with its password in a Secret the CR names. Dropping the
//     reference makes the operator generate a new random password the broker ignores.
//   - no broker exists, but an earlier one's data PVCs do. The operator would generate a
//     new random password for data that keeps the old one.
//
// Everything else passes: a first deploy, and a broker already on its generated Secret,
// which the operator reuses. A runner that answers nothing has told us nothing (the
// preview and test seams), so there is nothing to refuse on.
//
// Both reads are BY NAME -- this broker's CR, and its own data claims -- so each needs
// only `get` on its kind. Neither is probed first: a read is not a requirement, so each is
// simply made, and a read the cluster REFUSES (kube.Forbidden on kubectl's own words) is
// told apart from every other failure. A refused CR read is not fatal: the deploy's own
// apply, not this check, is what needs that grant, and the data check below decides. A
// refused claims read is a WARNING naming what went unchecked and the way to settle it, and
// the deploy goes on -- a wrong guess here costs a broker that needs semp.adminPass set and a
// redeploy, never data. Any other failed claims read keeps its error, with the way out.
//
// A failed CR read -- most often the CRD not being installed yet, where no broker can exist,
// or this identity not being allowed to get brokers -- is not fatal on its own, and the data
// check decides: a running broker always has its data claims, so a refusal still follows
// whenever there is something to lose. Claims under a custom volume mount are not checked:
// they exist before a first deploy, so their presence says nothing about earlier data
// (docs/configuration.md, "The admin Secret", says so).
func (c *Cluster) AdminPasswordPreflight(ctx context.Context) error {
	if c.Cfg.AdminSecretName() != "" {
		return nil
	}
	name, generated := c.Cfg.K8s.Name, c.Cfg.OperatorAdminSecretName()
	live, found, crErr := c.LiveAdminSecret(ctx)
	if crErr == nil && found {
		if live != "" && live != generated {
			return fmt.Errorf("broker %q runs with its admin password in the Secret %q, and this env file names no "+
				"admin Secret and no semp.adminPass: the CR would drop that reference and the operator would generate "+
				"%s with a new random password, which the broker ignores -- it read its password once, on a fresh "+
				"data volume -- so nothing would hold its working password.\n"+
				"  Keep the reference: set kubernetes.secrets.credentials.existing: %s (or semp.adminPass to that "+
				"password)",
				name, live, generated, live)
		}
		return nil
	}
	var pvcs struct {
		Items []struct {
			Metadata objectMeta `json:"metadata"`
		} `json:"items"`
	}
	want := map[string]bool{}
	what := []string{"pvc"}
	for _, role := range HARoles(c.Cfg) {
		want[pvcName(c.Cfg, role)] = true
		what = append(what, pvcName(c.Cfg, role))
	}
	stderr, err := c.getJSONTee(ctx, &pvcs, getRead{kube.GetOptions{Namespace: c.ns(), IgnoreNotFound: true}, what})
	if err != nil && kube.Forbidden(stderr) {
		c.progress().Warn("not checked: whether namespace %s holds an earlier broker's data -- this identity may "+
			"not get persistentvolumeclaims there. If broker %s was removed with its data kept, set semp.adminPass "+
			"to its admin password (or kubernetes.secrets.credentials.existing to a Secret holding it) before "+
			"deploying: the "+
			"operator would otherwise generate a new password the kept data does not accept", c.ns(), name)
		return nil
	}
	if err != nil {
		return fmt.Errorf("check namespace %q for an earlier broker's data before letting the operator generate "+
			"its admin password: %w\n  Set semp.adminPass (or kubernetes.secrets.credentials.existing) to deploy "+
			"without this check",
			c.ns(), err)
	}
	var kept []string
	for _, p := range pvcs.Items {
		if want[p.Metadata.Name] {
			kept = append(kept, p.Metadata.Name)
		}
	}
	if len(kept) == 0 {
		return nil
	}
	unread := ""
	if crErr != nil {
		unread = fmt.Sprintf(" (the broker CR could not be read to tell whether it is still running: %v)", crErr)
	}
	return fmt.Errorf("broker %q has data in namespace %q (%s)%s, and this env file names no admin Secret and no "+
		"semp.adminPass: the operator would generate %s with a new random password, but the data keeps the password "+
		"it was first deployed with -- the broker reads it only on a fresh data volume -- so nothing would hold its "+
		"working password, and in HA the standby and monitor pods would never become Ready.\n"+
		"  Set semp.adminPass to that broker's admin password (or kubernetes.secrets.credentials.existing to a "+
		"Secret holding it), "+
		"or, if the data is not needed, remove it first with `broker remove --delete-data`",
		name, c.ns(), strings.Join(kept, ", "), unread, generated)
}
