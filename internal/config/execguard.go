package config

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"unicode"

	"github.com/hafio/go-deploy-utility/execguard"
)

// An env file is executable content: the client keys (kubernetes.cli, contextFile and
// context; docker.cli, compose and context; a replication site's via.kubernetes keys)
// make the command lines this process runs on the operator's own machine, and env files
// travel -- repos, pull requests, shared archives -- so the person who wrote one is
// routinely not the person who runs it.
//
// Until step 3 of the adoption round, when the module's clients take these keys over, one
// small function per section builds the old command line from them (kubeCommand,
// dockerCommand, composeCommand), each value one argv entry. The token rules, the
// escalation ban and the --allow-command approvals live in the shared execguard package;
// what stays here is the wiring: which command lines are guarded, which binaries each may
// run, and the accessors every executor resolves argv through, so the check the validator
// ran is re-run immediately before argv is built (k8s.Cluster.clusterCmd,
// container.Manager.runtime and composeCmd, and the two transports). A guard message names
// the key a token came from (keyedGuardError), never a position in a list the operator
// never wrote.

// execBinaries is the per-platform allowlist: the CLIs this tool actually drives.
// Nothing else may be argv[0] from config alone. `oc` is OpenShift's kubectl;
// `docker-compose` is the standalone compose binary docker.compose: standalone names.
// The module's client checks hold kubernetes.cli to kubectl or oc and docker.cli to
// docker before this guard runs. Ordered for the error message, which names the list.
var execBinaries = map[Platform][]string{
	K8s:    {"kubectl", "oc"},
	Docker: {"docker", "docker-compose"},
	Podman: {"podman"},
}

// clusterRules guard the kubernetes command line, checked on every platform: a
// replication passSecret is read with it whatever platform the broker runs on.
func clusterRules() execguard.Rules { return rulesFor("kubernetes", K8s, "") }

// runtimeRules guard the docker or podman command line.
func runtimeRules(p Platform) execguard.Rules { return rulesFor(platformKey(p), p, "") }

// siteRules guard one replication site's via.kubernetes command line -- the cluster CLI
// this tool runs to reach a DR mate. The allowlist is the KUBERNETES one whatever
// platform the LOCAL broker runs on: a docker-hosted broker whose mate sits in a cluster
// still needs kubectl allowed.
//
// site is the schema path's index, the numeric position: a file with a missing
// virtualRouterName still has to say WHERE to look.
func siteRules(site string) execguard.Rules {
	return rulesFor("replication.sites["+site+"].via.kubernetes", K8s, "")
}

// composeRules guard the compose command line. It is the one allowed a bare token, and
// only the exact word `compose` as the LAST token: the compose plugin really is a
// subcommand of the runtime (`docker compose`), so refusing it would refuse the
// plugin's own command line.
func composeRules() execguard.Rules { return rulesFor("docker.compose", Docker, "compose") }

// rulesFor builds one command line's rules. Scope is the platform name, which is what
// keeps the message reading "allowed on kubernetes are ...", and Allowed is a copy so a
// caller of the shared package can never edit the allowlist through the rules.
func rulesFor(field string, p Platform, subword string) execguard.Rules {
	return execguard.Rules{
		Field:   field,
		Scope:   string(p),
		Allowed: append([]string(nil), execBinaries[p]...),
		Subword: subword,
	}
}

// isSpace reports the whitespace a single argument may not contain, over the whole
// Unicode White_Space property rather than just ASCII space, the same rule the
// shared token check applies. The host-path gate uses it for its own whitespace
// refusal.
func isSpace(r rune) bool { return unicode.IsSpace(r) }

// AllowCommands records the operator's --allow-command approvals for this
// invocation and is the ONLY way to widen the allowlist. It is deliberately not
// reachable from the env file: the authority to run something unusual belongs to
// the person at the keyboard, who can see what they are approving, and never to
// the config author, who may be a stranger. There is no config key for it, the
// field holding it is unexported so the YAML decoder cannot reach it, and the flag
// lives on the CLI's platform commands rather than anywhere config is read.
//
// The values are checked and recorded by execguard.Approve, which refuses a path, a
// token the charset refuses, and any privilege-escalation wrapper; a bad value
// records nothing.
func (c *Config) AllowCommands(names []string) error {
	a, err := execguard.Approve("solace-util", names)
	if err != nil {
		return err
	}
	c.approvals = a
	return nil
}

// keyedCommand is a command line built from env keys, with the key each token came from.
type keyedCommand struct {
	argv Command
	keys []string
}

// add appends args, each named by key.
func (k *keyedCommand) add(key string, args ...string) {
	for _, a := range args {
		k.argv = append(k.argv, a)
		k.keys = append(k.keys, key)
	}
}

// kubeCommand builds a cluster command line from the three client keys of the section at
// (kubernetes, or a replication site's via.kubernetes): the CLI, kubectl when empty, then
// --kubeconfig and the context file, then --context and the context, each when set. A
// backslash in the context file becomes '/', which kubectl reads the same on Windows and
// the guard's token charset accepts.
func kubeCommand(at, cli, contextFile, context string) keyedCommand {
	var k keyedCommand
	if cli == "" {
		cli = "kubectl"
	}
	k.add(at+".cli", cli)
	if contextFile != "" {
		k.add(at+".contextFile", "--kubeconfig", strings.ReplaceAll(contextFile, `\`, "/"))
	}
	if context != "" {
		k.add(at+".context", "--context", context)
	}
	return k
}

// dockerCommand builds the docker command line from docker.cli (docker when empty) and
// docker.context.
func (c *Config) dockerCommand() keyedCommand {
	var k keyedCommand
	cli := c.Docker.CLI
	if cli == "" {
		cli = "docker"
	}
	k.add("docker.cli", cli)
	if c.Docker.Context != "" {
		k.add("docker.context", "--context", c.Docker.Context)
	}
	return k
}

// composeCommand builds the compose command line from docker.compose: the plugin (empty
// or plugin) is the docker command line plus `compose`, standalone is `docker-compose`.
// The module refuses docker.context beside standalone, which has no context flag.
func (c *Config) composeCommand() keyedCommand {
	if c.Docker.Compose == "standalone" {
		var k keyedCommand
		k.add("docker.compose", "docker-compose")
		return k
	}
	k := c.dockerCommand()
	k.add("docker.compose", "compose")
	return k
}

// guard runs the execution guard over a keyed command line and names, in a refusal, the
// key the offending token came from.
func (c *Config) guard(rules execguard.Rules, k keyedCommand) error {
	if err := execguard.Check(rules, k.argv, c.approvals); err != nil {
		return keyedGuardError(rules.Field, k.keys, err)
	}
	return nil
}

// keyedGuardError rewrites each `<field>[i]` of a guard message into the key token i came
// from, so the message names docker.context rather than a position in a list the env
// file never wrote. An index past the keys is left as it is.
func keyedGuardError(field string, keys []string, err error) error {
	re := regexp.MustCompile(regexp.QuoteMeta(field) + `\[(\d+)\]`)
	msg := re.ReplaceAllStringFunc(err.Error(), func(m string) string {
		i, _ := strconv.Atoi(re.FindStringSubmatch(m)[1])
		if i >= len(keys) {
			return m
		}
		return keys[i]
	})
	return errors.New(msg)
}

// validateExecCommands runs the guard over every command line this tool executes on the
// platform being validated. It is the validator half of the two enforcement points; the
// accessors below are the executor half.
func (c *Config) validateExecCommands(p Platform) error {
	if _, err := c.ClusterCommand(); err != nil {
		return err
	}
	if p.IsContainer() {
		if _, err := c.RuntimeCommand(p); err != nil {
			return err
		}
	}
	if p == Docker {
		if _, err := c.ComposeCommand(); err != nil {
			return err
		}
	}
	// A replication site's own cluster CLI reaches os/exec exactly like the kubernetes
	// section's, so it goes through the same guard on every platform -- the mate may be
	// in a cluster whatever this end runs on.
	for i, s := range c.Replication.Sites {
		if s.Via.Kubernetes == nil {
			continue
		}
		if _, err := c.siteCommand(i); err != nil {
			return err
		}
	}
	return nil
}

// SiteCommand returns the guarded cluster command for one replication site, named by its
// virtualRouterName. It is the sibling of ClusterCommand and exists for the same reason:
// the mate channel is built straight from a *Config and must not assume Validate ever
// ran, so the check the validator performed is re-run immediately before argv is built.
func (c *Config) SiteCommand(virtualRouterName string) (Command, error) {
	for i, s := range c.Replication.Sites {
		if s.VirtualRouterName != virtualRouterName {
			continue
		}
		if s.Via.Kubernetes == nil {
			return nil, fmt.Errorf("replication site %q is not reached over kubernetes: it declares %s",
				virtualRouterName, viaDescription(s.Via))
		}
		return c.siteCommand(i)
	}
	return nil, fmt.Errorf("replication.sites declares no site with virtualRouterName %q", virtualRouterName)
}

// siteCommand builds and guards the command line of the site at index i, which reaches
// its mate over kubernetes.
func (c *Config) siteCommand(i int) (Command, error) {
	v := c.Replication.Sites[i].Via.Kubernetes
	site := strconv.Itoa(i)
	k := kubeCommand("replication.sites["+site+"].via.kubernetes", v.CLI, v.ContextFile, v.Context)
	if err := c.guard(siteRules(site), k); err != nil {
		return nil, err
	}
	return k.argv, nil
}

// viaDescription names what a site DOES declare, so a wrong-mechanism error says which
// one to reach for rather than only which one is missing.
func viaDescription(v ReplVia) string {
	switch {
	case v.SEMP != nil:
		return "via.semp"
	case v.Kubernetes != nil:
		return "via.kubernetes"
	default:
		return "no via block at all"
	}
}

// ClusterCommand returns the guarded kubernetes command line. Every k8s executor resolves
// argv through this rather than building it, so the check the validator ran is re-run
// immediately before argv is built.
func (c *Config) ClusterCommand() (Command, error) {
	k := kubeCommand("kubernetes", c.K8s.CLI, c.K8s.ContextFile, c.K8s.Context)
	if err := c.guard(clusterRules(), k); err != nil {
		return nil, err
	}
	return k.argv, nil
}

// RuntimeCommand returns the guarded container runtime command line for p: docker's from
// docker.cli and docker.context, and podman alone.
func (c *Config) RuntimeCommand(p Platform) (Command, error) {
	var k keyedCommand
	switch p {
	case Docker:
		k = c.dockerCommand()
	case Podman:
		k.add("podman", "podman")
	default:
		return nil, fmt.Errorf("platform %q has no container runtime", p)
	}
	if err := c.guard(runtimeRules(p), k); err != nil {
		return nil, err
	}
	return k.argv, nil
}

// ComposeCommand returns the guarded compose command line (composeCommand), the one
// definition the manager runs and Validate checked.
func (c *Config) ComposeCommand() (Command, error) {
	k := c.composeCommand()
	if err := c.guard(composeRules(), k); err != nil {
		return nil, err
	}
	return k.argv, nil
}
