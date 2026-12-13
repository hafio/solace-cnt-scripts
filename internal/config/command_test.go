package config

import (
	"reflect"
	"strings"
	"testing"
)

// argvIs fails the test unless got holds exactly want, one entry each: the builders put each
// env value in one argv entry, so a value that was split on whitespace shows as extra entries.
func argvIs(t *testing.T, got Command, want ...string) {
	t.Helper()
	if !reflect.DeepEqual([]string(got), want) {
		t.Errorf("argv = %#v, want %#v", []string(got), want)
	}
}

// keysAre fails the test unless the key each token came from is exactly want, in order.
func keysAre(t *testing.T, got []string, want ...string) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Errorf("keys = %#v, want %#v", got, want)
	}
}

// TestKubeCommandBuildsFromTheClientKeys pins kubeCommand, which replaced decoding a command
// line from the env file: the program (kubectl when cli is empty), then --kubeconfig and the
// context file, then --context and the context, each only when set, each value ONE argv entry,
// and the key each token came from.
func TestKubeCommandBuildsFromTheClientKeys(t *testing.T) {
	t.Run("nothing set is kubectl", func(t *testing.T) {
		k := kubeCommand("kubernetes", "", "", "")
		argvIs(t, k.argv, "kubectl")
		keysAre(t, k.keys, "kubernetes.cli")
	})
	t.Run("oc is the program as written", func(t *testing.T) {
		k := kubeCommand("kubernetes", "oc", "", "")
		argvIs(t, k.argv, "oc")
	})
	t.Run("the context file is --kubeconfig", func(t *testing.T) {
		k := kubeCommand("kubernetes", "kubectl", "/home/op/.kube/config", "")
		argvIs(t, k.argv, "kubectl", "--kubeconfig", "/home/op/.kube/config")
		keysAre(t, k.keys, "kubernetes.cli", "kubernetes.contextFile", "kubernetes.contextFile")
	})
	t.Run("backslashes of the context file become slashes", func(t *testing.T) {
		k := kubeCommand("kubernetes", "", `C:\Users\op\.kube\config`, "")
		argvIs(t, k.argv, "kubectl", "--kubeconfig", "C:/Users/op/.kube/config")
	})
	t.Run("the context is --context", func(t *testing.T) {
		k := kubeCommand("kubernetes", "", "", "dev")
		argvIs(t, k.argv, "kubectl", "--context", "dev")
		keysAre(t, k.keys, "kubernetes.cli", "kubernetes.context", "kubernetes.context")
	})
	t.Run("all three keep their order", func(t *testing.T) {
		k := kubeCommand("kubernetes", "oc", "/k/c", "dev")
		argvIs(t, k.argv, "oc", "--kubeconfig", "/k/c", "--context", "dev")
		keysAre(t, k.keys, "kubernetes.cli", "kubernetes.contextFile", "kubernetes.contextFile",
			"kubernetes.context", "kubernetes.context")
	})
	t.Run("a value with whitespace stays one entry", func(t *testing.T) {
		k := kubeCommand("kubernetes", "", "/tmp/my kube config", "my context")
		argvIs(t, k.argv, "kubectl", "--kubeconfig", "/tmp/my kube config", "--context", "my context")
	})
	t.Run("a replication site names its own keys", func(t *testing.T) {
		at := "replication.sites[2].via.kubernetes"
		k := kubeCommand(at, "", "/k/dr", "")
		argvIs(t, k.argv, "kubectl", "--kubeconfig", "/k/dr")
		keysAre(t, k.keys, at+".cli", at+".contextFile", at+".contextFile")
	})
}

// TestDockerCommandBuildsFromTheClientKeys pins dockerCommand: docker.cli (docker when empty),
// then --context and docker.context when set.
func TestDockerCommandBuildsFromTheClientKeys(t *testing.T) {
	c := &Config{}
	k := c.dockerCommand()
	argvIs(t, k.argv, "docker")
	keysAre(t, k.keys, "docker.cli")

	c.Docker.CLI = "docker"
	c.Docker.Context = "lima"
	k = c.dockerCommand()
	argvIs(t, k.argv, "docker", "--context", "lima")
	keysAre(t, k.keys, "docker.cli", "docker.context", "docker.context")

	c.Docker.Context = "my context"
	argvIs(t, c.dockerCommand().argv, "docker", "--context", "my context")
}

// TestComposeCommandBuildsFromTheClientKeys pins composeCommand: the plugin (docker.compose
// empty or plugin) is the docker command line plus `compose`, standalone is docker-compose
// alone. The context is a docker flag, so it is not part of the standalone line (the module
// refuses the pair).
func TestComposeCommandBuildsFromTheClientKeys(t *testing.T) {
	for _, mode := range []string{"", "plugin"} {
		c := &Config{}
		c.Docker.Compose = mode
		k := c.composeCommand()
		argvIs(t, k.argv, "docker", "compose")
		keysAre(t, k.keys, "docker.cli", "docker.compose")

		c.Docker.Context = "prod"
		k = c.composeCommand()
		argvIs(t, k.argv, "docker", "--context", "prod", "compose")
		keysAre(t, k.keys, "docker.cli", "docker.context", "docker.context", "docker.compose")
	}

	c := &Config{}
	c.Docker.Compose = "standalone"
	c.Docker.Context = "prod"
	k := c.composeCommand()
	argvIs(t, k.argv, "docker-compose")
	keysAre(t, k.keys, "docker.compose")
}

// TestCommandIsNoLongerAKey: kubernetes.command, docker.command, podman.command and a list
// under docker.compose are not in the schema any more. Each is refused when the file is read,
// by its full key path, and never reaches a command line.
func TestCommandIsNoLongerAKey(t *testing.T) {
	cases := []struct {
		name string
		doc  string
		want string
	}{
		{"kubernetes.command", "kubernetes:\n  command: kubectl\n",
			"the key kubernetes.command is not one this tool reads"},
		{"kubernetes.command as a list", "kubernetes:\n  command:\n  - microk8s\n  - kubectl\n",
			"the key kubernetes.command is not one this tool reads"},
		{"docker.command", "docker:\n  command: docker\n", "the key docker.command is not one this tool reads"},
		{"podman.command", "podman:\n  command: podman\n", "the key podman.command is not one this tool reads"},
		{"docker.compose as a command line", "docker:\n  compose:\n  - docker\n  - compose\n",
			"docker.compose takes text"},
		{"replication via command", "replication:\n  sites:\n  - virtualRouterName: v:dr\n    via:\n      kubernetes:\n" +
			"        command: kubectl\n",
			"the key replication.sites[0].via.kubernetes.command is not one this tool reads"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := DecodeStrict([]byte(tc.doc))
			if err == nil {
				t.Fatalf("%s decoded; it is not a key of this schema", tc.name)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error = %v, want it to contain %q", err, tc.want)
			}
		})
	}
}

// TestValidateRejectsBadClientKeys: a client key the module refuses fails the load before
// anything reaches os/exec, and the message names the key. The module's check runs ahead of
// this tool's own rules and of the guard, so each case here is the module's verdict; the
// guard's own wording is pinned through the accessors (TestClientKeysAreGuardedByKey).
func TestValidateRejectsBadClientKeys(t *testing.T) {
	cases := []struct {
		name  string
		p     Platform
		setup func(*Config)
		want  string
	}{
		{"k8s program that is neither kubectl nor oc", K8s, func(c *Config) { c.K8s.CLI = "curl" },
			"kubernetes.cli"},
		{"k8s context file read as a flag", K8s, func(c *Config) { c.K8s.ContextFile = "-x" },
			"kubernetes.contextFile"},
		{"k8s context with a newline", K8s, func(c *Config) { c.K8s.Context = "dev\n--all" },
			"kubernetes.context"},
		{"docker program that is not docker", Docker, func(c *Config) { c.Docker.CLI = "podman" },
			"docker.cli"},
		{"docker context with a newline", Docker, func(c *Config) { c.Docker.Context = "lima\n--all" },
			"docker.context"},
		{"docker compose that is neither plugin nor standalone", Docker,
			func(c *Config) { c.Docker.Compose = "docker compose" }, "docker.compose"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := guardConfig(tc.p)
			tc.setup(c)
			err := c.Validate(tc.p)
			if err == nil {
				t.Fatal("a malformed client key must fail validation")
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error = %v, want it to name %q", err, tc.want)
			}
		})
	}
}

func TestCommandNameAndArgs(t *testing.T) {
	cases := []struct {
		name     string
		cmd      Command
		wantName string
		wantArgs string
	}{
		{"unset", nil, "", "get pods"},
		{"bare binary", Command{"kubectl"}, "kubectl", "get pods"},
		{"wrapper", Command{"microk8s", "kubectl"}, "microk8s", "kubectl get pods"},
		{"profile", Command{"kubectl", "--kubeconfig", "/tmp/kc"}, "kubectl", "--kubeconfig /tmp/kc get pods"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.cmd.Name(); got != tc.wantName {
				t.Errorf("Name() = %q, want %q", got, tc.wantName)
			}
			if got := strings.Join(tc.cmd.Args("get", "pods"), " "); got != tc.wantArgs {
				t.Errorf("Args() = %q, want %q", got, tc.wantArgs)
			}
		})
	}
}

// TestCommandArgv: the whole line for one call is the command followed by the call's own
// arguments, in a slice of its own, so a later call cannot rewrite an earlier one's argv.
func TestCommandArgv(t *testing.T) {
	cases := []struct {
		name string
		cmd  Command
		want string
	}{
		{"unset", nil, "get pods"},
		{"bare binary", Command{"kubectl"}, "kubectl get pods"},
		{"wrapper", Command{"microk8s", "kubectl"}, "microk8s kubectl get pods"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := strings.Join(tc.cmd.Argv("get", "pods"), " "); got != tc.want {
				t.Errorf("Argv() = %q, want %q", got, tc.want)
			}
		})
	}
	base := make([]string, 0, 8)
	base = append(base, "microk8s", "kubectl")
	cmd := Command(base)
	first := cmd.Argv("get", "pods")
	_ = cmd.Argv("delete", "ns")
	if got := strings.Join(first, " "); got != "microk8s kubectl get pods" {
		t.Errorf("a second Argv overwrote the first: %q", got)
	}
}

// TestCommandArgsDoesNotAliasCommand guards the aliasing trap: a Command is a
// long-lived config value reused by every call, so building argv with
// append(cmd[1:], extra...) would write into its backing array whenever there is
// spare capacity -- corrupting the previous call's argv, silently and only
// sometimes. Args must allocate.
func TestCommandArgsDoesNotAliasCommand(t *testing.T) {
	// Spare capacity is the shape that makes a naive append destructive.
	base := make([]string, 0, 8)
	base = append(base, "microk8s", "kubectl")
	cmd := Command(base)

	first := cmd.Args("get", "pods")
	second := cmd.Args("delete", "ns")

	if got := strings.Join(first, " "); got != "kubectl get pods" {
		t.Errorf("the second call overwrote the first: %q", got)
	}
	if got := strings.Join(second, " "); got != "kubectl delete ns" {
		t.Errorf("second Args() = %q", got)
	}
	if got := cmd.String(); got != "microk8s kubectl" {
		t.Errorf("Args() mutated the Command itself: %q", got)
	}
}

func TestCommandString(t *testing.T) {
	cases := []struct {
		cmd  Command
		want string
	}{
		{nil, ""},
		{Command{"kubectl"}, "kubectl"},
		{Command{"microk8s", "kubectl"}, "microk8s kubectl"},
	}
	for _, tc := range cases {
		if got := tc.cmd.String(); got != tc.want {
			t.Errorf("String() = %q, want %q", got, tc.want)
		}
	}
}

// TestRuntimeDefaults: the client keys are not defaulted, and empty reproduces today's argv
// exactly -- one token, no leading arguments -- so every existing `+ kubectl ...` / `+ docker`
// dry-run assertion keeps passing unchanged.
func TestRuntimeDefaults(t *testing.T) {
	cases := []struct {
		p    Platform
		get  func(*Config) (Command, error)
		want string
	}{
		{K8s, func(c *Config) (Command, error) { return c.ClusterCommand() }, "kubectl"},
		{Docker, func(c *Config) (Command, error) { return c.RuntimeCommand(Docker) }, "docker"},
		{Podman, func(c *Config) (Command, error) { return c.RuntimeCommand(Podman) }, "podman"},
		// The cluster command is built on every platform, not just k8s.
		{Docker, func(c *Config) (Command, error) { return c.ClusterCommand() }, "kubectl"},
		{Docker, func(c *Config) (Command, error) { return c.ComposeCommand() }, "docker compose"},
	}
	for _, tc := range cases {
		c := &Config{}
		c.ApplyDefaults(tc.p)
		if c.K8s.CLI != "" || c.Docker.CLI != "" || c.Docker.Context != "" || c.K8s.ContextFile != "" ||
			c.K8s.Context != "" {
			t.Errorf("platform %q: ApplyDefaults filled a client key; an empty one already means the default", tc.p)
		}
		got, err := tc.get(c)
		if err != nil {
			t.Errorf("platform %q: %v", tc.p, err)
			continue
		}
		if got.String() != tc.want {
			t.Errorf("on platform %q: got %q, want %q", tc.p, got, tc.want)
		}
	}
}

// TestRuntimeExplicitValueSurvivesDefaults: an override must not be overwritten.
func TestRuntimeExplicitValueSurvivesDefaults(t *testing.T) {
	c := &Config{}
	c.K8s.CLI = "oc"
	c.K8s.ContextFile = "/k/c"
	c.K8s.Context = "dev"
	c.Docker.CLI = "docker"
	c.Docker.Context = "lima"
	c.ApplyDefaults(Docker)

	k, err := c.ClusterCommand()
	if err != nil {
		t.Fatalf("ClusterCommand = %v", err)
	}
	if got := k.String(); got != "oc --kubeconfig /k/c --context dev" {
		t.Errorf("kubernetes client keys = %q, want the configured values", got)
	}
	d, err := c.RuntimeCommand(Docker)
	if err != nil {
		t.Fatalf("RuntimeCommand = %v", err)
	}
	if got := d.String(); got != "docker --context lima" {
		t.Errorf("docker client keys = %q, want the configured values", got)
	}
}

// TestRetiredRuntimeKeysAreUnknown: the three .runtime keys of an earlier release are plain
// unknown keys now, like the .command keys that replaced them. The refusal names the key and
// points at the page that lists the renames, instead of naming a Go type.
func TestRetiredRuntimeKeysAreUnknown(t *testing.T) {
	cases := []struct {
		name string
		doc  string
		want string
	}{
		{"kubernetes.runtime", "kubernetes:\n  runtime: kubectl\n  name: n\n  namespace: n\n",
			"the key kubernetes.runtime is not one this tool reads"},
		{"docker.runtime", "docker:\n  runtime: docker\n", "the key docker.runtime is not one this tool reads"},
		{"podman.runtime", "podman:\n  runtime: podman\n", "the key podman.runtime is not one this tool reads"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := DecodeStrict([]byte(tc.doc))
			if err == nil {
				t.Fatal("the old key must be refused")
			}
			for _, want := range []string{tc.want, "docs/migration.md"} {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("error = %v, want it to contain %q", err, want)
				}
			}
			if strings.Contains(err.Error(), "config.") {
				t.Errorf("error = %v, must not name a Go type", err)
			}
		})
	}
}
