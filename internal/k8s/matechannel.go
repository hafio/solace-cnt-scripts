package k8s

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/hafio/go-deploy-utility/kube"
	"github.com/hafio/go-deploy-utility/output"
	"github.com/hafio/go-deploy-utility/runner"

	"solace/internal/broker"
	"solace/internal/config"
	"solace/internal/engine"
)

// matechannel.go reaches a REPLICATION site in another cluster.
//
// It lives here rather than in internal/broker because internal/k8s already imports
// internal/broker -- the reverse would be an import cycle, and internal/broker execs
// nothing of its own in any case. The interface and every parser stay there; this file
// is only the kubectl leg, handed over as a broker.CLIRunner. It is the same seam
// NewTransport already uses, and internal/cli wires both the same way.
//
// The site is addressed by its OWN kubernetes block, not by this env file's: a DR mate
// is a different deployment, usually in a different cluster, and the cluster is carried
// in that block's cli, contextFile and context (e.g. `context: dr`), which the shared
// module's client holds to the same rules as the kubernetes block's.

// NewMateChannel builds the channel to one replication site over its own cluster CLI.
//
// cfg is THIS env file, which names the site; everything about WHERE to go comes from the
// site entry.
//
// log is the RAW line sink Cluster, Manager and Ops all take, and for the same reason:
// this leg cleans up after itself and a failed cleanup has to be visible without being
// fatal. A nil log discards, so a caller that has no sink is not forced to invent one.
func NewMateChannel(r runner.Runner, cfg *config.Config, site config.ReplSite,
	log func(string, ...any)) (broker.MateChannel, error) {
	k := site.Via.Kubernetes
	if k == nil {
		return nil, fmt.Errorf("replication site %q is not reached over kubernetes", site.VirtualRouterName)
	}
	r = engine.NoEnv(r)
	// The client checks the site's keys HERE, not only in Validate: this channel is built
	// straight from a *config.Config and must not assume Validate ever ran -- the same
	// reason Cluster.Kube and kubectlTransport re-check them on every call.
	kcfg, err := cfg.SiteKubeConfig(site.VirtualRouterName)
	if err != nil {
		return nil, err
	}
	kc, err := kube.New(engine.Setup(r), kcfg)
	if err != nil {
		return nil, err
	}
	// The mate's own context is pinned like the run's: with none set the mate's kubeconfig
	// is asked once for its current one, and every call of this channel carries it. A
	// kubeconfig with none (a pod's service account) or a preview, which asks nothing, goes
	// on unpinned; Pin hands back the client it was given with its error.
	if kc, err = pinned(r, kc); err != nil {
		return nil, err
	}

	// Always the site's PRIMARY pod. The replication role is `HA: yes` in the broker's
	// own config-sync table, so a change written here reaches that site's HA backup
	// without this tool having to find it -- which is what lets one MateChannel stand
	// for a whole HA group.
	pod := podNameFor(k.Name, config.Primary)

	what := fmt.Sprintf("site %s (%s/%s)", site.VirtualRouterName, k.Namespace, pod)
	target := kc.Pod(kube.Pod{Namespace: k.Namespace, Name: pod})
	run := func(ctx context.Context, name, script string) ([]byte, error) {
		// Upload on stdin, never as an argument: a replication script carries no
		// secret today, but the body-on-stdin rule is the transport's and is not
		// worth a local exception.
		if _, err := target.Upload(ctx, broker.CLIScriptPath(name), []byte(script), false); err != nil {
			return nil, fmt.Errorf("upload cli script %q to %s: %w", name, what, err)
		}
		// Deleted on every path out, including a failed run. The LOCAL leg has always
		// done this (Ops.removeCLI); this leg did not, so every `configure dr` and
		// `perform dr` over kubectl accumulated a script inside a broker belonging to
		// the OTHER site -- the one place in this tool that writes to somebody else's
		// cluster, and so the one place a leak is least defensible. The comment above
		// says the script carries no secret TODAY; leaving files behind against that
		// assurance is what makes the word "today" expensive later.
		//
		// Best-effort and never fatal, exactly as removeCLI is: a failed cleanup must
		// not turn a successful role change into a reported failure, and the operator
		// can see it in the warning.
		defer func() {
			_, _, err := target.ExecOutput(ctx, nil, "rm", "-f", broker.CLIScriptPath(name))
			if err != nil && log != nil {
				output.NewFunc(log).Warn("cleanup of cli script %q on %s failed: %v", name, what, err)
			}
		}()
		// The CLI is handed the RELATIVE name: its working directory is the scripts
		// folder, which is what Ops.RunCLI has always relied on.
		out, _, err := target.ExecOutput(ctx, nil, broker.CLIBinary, "-Apes", broker.CLIArg(name))
		if err != nil {
			return out, fmt.Errorf("run cli script %q on %s: %w", name, what, err)
		}
		return out, nil
	}
	return broker.NewCLIMate(run, what), nil
}

// ContextUnreadable is the error of a kubeconfig context that could not be read (cause is
// what Pin answered), with the way on.
func ContextUnreadable(cause error) error {
	return fmt.Errorf("the kubeconfig context could not be read: %w\n"+
		"set kubernetes.context in env.yaml, or fix the kubeconfig", cause)
}

// pinned is kc bound to the context its kubeconfig names as current (kube.Client.Pin), so
// every call of a client for another cluster lands in one context. A kubeconfig with no
// current context (runner.ErrNoContext) and a preview, which asks nothing, leave kc as it is;
// any other failure to read the context is ContextUnreadable.
func pinned(r runner.Runner, kc *kube.Client) (*kube.Client, error) {
	if engine.IsEcho(r) {
		return kc, nil
	}
	p, _, err := kc.Pin(context.Background())
	if err != nil && !errors.Is(err, runner.ErrNoContext) {
		return nil, ContextUnreadable(err)
	}
	return p, nil
}

// ReadSecretKey reads one key out of a Kubernetes Secret, for a replication site whose
// mate password lives in a cluster rather than in the env file.
//
// It uses the SITE's own cluster CLI when it has one, so a site reached over SEMP can
// still keep its password in a cluster this machine can see -- and falls back to this
// env file's own cluster client otherwise.
//
// Only the one key is fetched, through the client's SecretValue (which reads the one key
// and decodes it, so the value never lands in a file and never reaches argv or a Result).
func ReadSecretKey(r runner.Runner, cfg *config.Config, site config.ReplSite,
	ref *config.ReplPassSecret) (string, error) {
	kcfg, err := secretKubeConfig(cfg, site)
	if err != nil {
		return "", err
	}
	// A site with its own cluster is pinned to that cluster's context; this env file's own is
	// pinned already, by the run.
	return readSecretKey(r, kcfg, site.Via.Kubernetes != nil, ref.Namespace, ref.Name, ref.Key,
		fmt.Sprintf("replication site %q", site.VirtualRouterName))
}

// readSecretKey is the one Secret-key reader behind ReadSecretKey and ReadAdminPassword,
// so there is one read, one set of refusals. whose names what the password is for, in the
// error text.
//
// A value read from a cluster has not been through config's credential checks, and it
// goes on to a `curl -K -` config on stdin, where an embedded line break starts a new
// directive. So a control character is refused here, naming its position and never the
// value.
func readSecretKey(r runner.Runner, kcfg kube.Config, pin bool, namespace, name, key, whose string) (string, error) {
	// Checked here as well as in Validate, from config's one definition: this reader is
	// handed values straight from a *config.Config and must not assume Load ran.
	// Unchecked, a dash-led name or namespace is a kubectl flag.
	if err := config.CheckSecretKeyRef("secret ", namespace, name, key); err != nil {
		return "", fmt.Errorf("refusing to read a secret for %s: %w", whose, err)
	}
	kc, err := kube.New(engine.Setup(engine.NoEnv(r)), kcfg)
	if err != nil {
		return "", err
	}
	if pin {
		if kc, err = pinned(r, kc); err != nil {
			return "", err
		}
	}
	raw, _, err := kc.SecretValue(context.Background(), namespace, name, key)
	switch {
	case errors.Is(err, runner.ErrNotFound):
		return "", fmt.Errorf("secret %s/%s has no key %q, so %s has no password", namespace, name, key, whose)
	case errors.Is(err, runner.ErrUnanswered):
		return "", fmt.Errorf("secret %s/%s key %q is not valid base64", namespace, name, key)
	case err != nil:
		return "", fmt.Errorf("read secret %s/%s for %s: %w", namespace, name, whose, err)
	}
	// A trailing newline is what `echo -n` forgets and `kubectl create secret
	// --from-file` keeps; it would be sent as part of the password.
	pass := strings.TrimRight(string(raw), "\r\n")
	if pass == "" {
		// A value that was only a line break -- `--from-file` of a blank line -- or no value
		// at all is no password, and sending an empty one fails a login for a reason in the
		// Secret.
		return "", fmt.Errorf("secret %s/%s key %q is empty once its trailing line break is dropped, or "+
			"holds no value, so %s has no password", namespace, name, key, whose)
	}
	for i := 0; i < len(pass); i++ {
		if pass[i] < 0x20 || pass[i] == 0x7f {
			return "", fmt.Errorf("secret %s/%s key %q contains a control character at byte %d; the value is a "+
				"secret and is not shown -- rewrite it without one", namespace, name, key, i)
		}
	}
	return pass, nil
}

// secretKubeConfig picks the cluster client keys for a secret read: the site's own when it
// declares them, this env file's otherwise.
func secretKubeConfig(cfg *config.Config, site config.ReplSite) (kube.Config, error) {
	if site.Via.Kubernetes != nil {
		return cfg.SiteKubeConfig(site.VirtualRouterName)
	}
	return cfg.KubeConfig(), nil
}
