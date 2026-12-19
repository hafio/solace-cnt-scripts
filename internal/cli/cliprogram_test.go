package cli

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/hafio/go-deploy-utility/capturetest"
	"github.com/hafio/go-deploy-utility/exitcode"
	"github.com/hafio/go-deploy-utility/runner/runnertest"
	"github.com/spf13/cobra"

	"solace/internal/config"
	"solace/internal/engine"
)

// writeRuntimeEnv writes a standalone env whose kubernetes.cli is the given value, so a
// test can drive the whole CLI -- flag parsing, config.Load or LoadLight, the checks, and
// the executors -- against one hostile value.
func writeRuntimeEnv(t *testing.T, cli string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "runtime.yaml")
	doc := "redundancy:\n  enabled: false\n" +
		"image:\n  name: solace/solace-pubsub-standard\n  tag: \"10.10.1.35\"\n" +
		"semp:\n  adminPass: " + smokeAdminPass + "\n" +
		"kubernetes:\n  name: broker\n  namespace: solace\n  cli: " + cli + "\n" +
		"  storage:\n    msgNodeSize: 30Gi\n"
	if err := os.WriteFile(path, []byte(doc), 0o600); err != nil {
		t.Fatalf("writing env: %v", err)
	}
	return path
}

// TestAllowCommandIsGone: no command in the tree registers --allow-command, and passing it
// is a usage error on a command that executes and on one that only renders alike. A cli key
// names any program, so there is nothing to approve.
func TestAllowCommandIsGone(t *testing.T) {
	root := newRootCmd(&App{})
	var walk func(c *cobra.Command)
	walk = func(c *cobra.Command) {
		if c.Flags().Lookup("allow-command") != nil || c.PersistentFlags().Lookup("allow-command") != nil {
			t.Errorf("%s still registers --allow-command", c.CommandPath())
		}
		for _, sub := range c.Commands() {
			walk(sub)
		}
	}
	walk(root)
	for _, args := range [][]string{
		{"validate", "--allow-command", "lima", "--platform", "kubernetes"},
		{"broker", "status", "--allow-command", "microk8s", "--platform", "kubernetes"},
		{"broker", "generate", "--allow-command", "lima", "--platform", "docker"},
		{"convert", "--allow-command", "lima", "somefile"},
	} {
		_, err := runRootWith(t, args, echoRunner)
		if err == nil {
			t.Fatalf("%v was accepted; --allow-command no longer exists", args)
		}
		if got := exitcode.Code(err); got != exitcode.Usage {
			t.Errorf("%v exit code = %d, want %d (usage)", args, got, exitcode.Usage)
		}
	}
}

// TestEscalationIsRefusedEndToEnd: an env file naming a privilege-escalation wrapper as
// kubernetes.cli is refused, whatever else is on the command line, and nothing runs.
// Elevate the tool itself instead: `sudo solace-util ...`.
func TestEscalationIsRefusedEndToEnd(t *testing.T) {
	env := writeRuntimeEnv(t, "sudo")
	for _, verb := range [][]string{{"broker", "status"}, {"validate"}, {"broker", "remove", "--no-prompt"}} {
		_, err := runRootWith(t, append(append([]string{}, verb...), "--platform", "kubernetes", "--env", env), echoRunner)
		if err == nil {
			t.Errorf("`solace-util %s` accepted kubernetes.cli: sudo", strings.Join(verb, " "))
		}
	}
}

// TestSmuggledSubcommandIsRefused: the attack the one-token rule exists for. This tool
// appends its own subcommand, so `kubectl delete` in the config would put a destructive
// verb ahead of it. kubernetes.cli is one program, so the client's check refuses the
// whole value, now that the program may be any name or absolute path.
func TestSmuggledSubcommandIsRefused(t *testing.T) {
	for _, cli := range []string{"kubectl delete", "kubectl delete ns prod", "kubectl --"} {
		t.Run(cli, func(t *testing.T) {
			env := writeRuntimeEnv(t, cli)
			_, err := runRootWith(t, []string{"broker", "status", "--platform", "kubernetes", "--env", env}, echoRunner)
			if err == nil {
				t.Fatalf("kubernetes.cli %q was accepted", cli)
			}
		})
	}
}

// TestGenPathNeverExecutes backs the trust-model note's promise: rendering an
// artifact from an untrusted env file is safe, because that path runs nothing. The
// promise is tested at the level that matters: no external command is issued.
func TestGenPathNeverExecutes(t *testing.T) {
	app := &App{}
	root := newRootCmd(app)
	root.SetArgs([]string{"broker", "generate", "--platform", "kubernetes", "--env", writeRuntimeEnv(t, "curl")})
	root.SetOut(nil)
	root.SetErr(nil)
	_ = capturetest.Stdout(t, func() { _ = root.Execute() })
	// Whatever the outcome, no runner was ever handed a command: App.load builds
	// the Runner, and nothing under `generate` calls it.
	if rr, ok := app.Runner.(*runnertest.Fake); ok && len(rr.Calls()) > 0 {
		t.Errorf("the gen path executed %d command(s): %+v", len(rr.Calls()), rr.Calls())
	}
}

// TestAnnounceKubeContext: the context every kubectl call lands in is read through the
// client's Pin, named on the platform line before any prompt, and written into the run's
// config so every client of the run carries it. With kubernetes.context set it is that one
// and nothing runs; otherwise it is the kubeconfig's current context, read by `config
// current-context`; a kubeconfig with none says the run acts as the pod's service account and
// pins nothing.
func TestAnnounceKubeContext(t *testing.T) {
	t.Run("a configured context is named without running anything", func(t *testing.T) {
		cfg, err := config.Load(writeStandaloneEnv(t), config.K8s)
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		cfg.K8s.Context = "dev-cluster"
		a := &App{Cfg: cfg, Platform: config.K8s, Runner: engine.NewExec(os.Stderr, false)}
		got := capturetest.Stderr(t, a.announceKubeContext)
		if a.kubeContext != "dev-cluster" || !strings.Contains(got, ":: platform: kubernetes (context dev-cluster)") {
			t.Errorf("kubeContext = %q, stderr = %q, want the configured context named", a.kubeContext, got)
		}
	})
	t.Run("the current context is read from kubectl", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("the stub is a shell script")
		}
		dir := t.TempDir()
		stub := "#!/bin/sh\nif [ \"$1\" = config ] && [ \"$2\" = current-context ]; then echo prod-cluster; fi\n"
		if err := os.WriteFile(filepath.Join(dir, "kubectl"), []byte(stub), 0o755); err != nil {
			t.Fatalf("write stub: %v", err)
		}
		t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
		cfg, err := config.Load(writeStandaloneEnv(t), config.K8s)
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		a := &App{Cfg: cfg, Platform: config.K8s, Runner: engine.NewExec(os.Stderr, false)}
		got := capturetest.Stderr(t, a.announceKubeContext)
		if a.kubeContext != "prod-cluster" || !strings.Contains(got, ":: platform: kubernetes (context prod-cluster)") {
			t.Errorf("kubeContext = %q, stderr = %q, want the current context named", a.kubeContext, got)
		}
		if a.Cfg.K8s.Context != "prod-cluster" || a.Cfg.KubeConfig().Context != "prod-cluster" {
			t.Errorf("the run's config holds context %q, want the pinned prod-cluster", a.Cfg.K8s.Context)
		}
	})
	t.Run("a kubeconfig with no current context says so and pins nothing", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("the stub is a shell script")
		}
		dir := t.TempDir()
		stub := "#!/bin/sh\necho 'error: current-context is not set' >&2\nexit 1\n"
		if err := os.WriteFile(filepath.Join(dir, "kubectl"), []byte(stub), 0o755); err != nil {
			t.Fatalf("write stub: %v", err)
		}
		t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
		cfg, err := config.Load(writeStandaloneEnv(t), config.K8s)
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		a := &App{Cfg: cfg, Platform: config.K8s, Runner: engine.NewExec(os.Stderr, false)}
		got := capturetest.Stderr(t, a.announceKubeContext)
		want := ":: platform: kubernetes (no kubeconfig context; acting as the pod's service account)"
		if !strings.Contains(got, want) {
			t.Errorf("stderr = %q, want %q", got, want)
		}
		if a.kubeContext != "" || a.Cfg.K8s.Context != "" || a.contextErr != nil {
			t.Errorf("kubeContext = %q, config context = %q, err = %v, want nothing pinned and no error",
				a.kubeContext, a.Cfg.K8s.Context, a.contextErr)
		}
	})
	t.Run("a kubectl that cannot answer stops the run and pins nothing", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("the stub is a shell script")
		}
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "kubectl"), []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
			t.Fatalf("write stub: %v", err)
		}
		t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
		cfg, err := config.Load(writeStandaloneEnv(t), config.K8s)
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		a := &App{Cfg: cfg, Platform: config.K8s, Runner: engine.NewExec(os.Stderr, false)}
		capturetest.Stderr(t, a.announceKubeContext)
		if a.kubeContext != "" || a.Cfg.K8s.Context != "" {
			t.Errorf("kubeContext = %q, config context = %q, want nothing pinned", a.kubeContext, a.Cfg.K8s.Context)
		}
		if a.contextErr == nil || !strings.Contains(a.contextErr.Error(), "the kubeconfig context could not be read") ||
			!strings.Contains(a.contextErr.Error(), "set kubernetes.context in env.yaml, or fix the kubeconfig") {
			t.Errorf("contextErr = %v, want the unreadable-context error with its hint", a.contextErr)
		}
	})
	t.Run("a platform that is not kubernetes names nothing", func(t *testing.T) {
		cfg, err := config.Load(writeCtrStandaloneEnv(t), config.Docker)
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		a := &App{Cfg: cfg, Platform: config.Docker}
		if got := capturetest.Stderr(t, a.announceKubeContext); got != "" || a.kubeContext != "" {
			t.Errorf("kubeContext = %q, stderr = %q, want nothing on docker", a.kubeContext, got)
		}
	})
}

// TestKubePlatformLineIsOneLine: the Kubernetes platform line is printed once, its source note
// first and the context after it, joined with "; " inside one parenthesis; with no note and no
// context it prints nothing.
func TestKubePlatformLineIsOneLine(t *testing.T) {
	for _, tc := range []struct{ note, extra, want string }{
		{"from ./env.yaml", "context prod", ":: platform: kubernetes (from ./env.yaml; context prod)"},
		{"--platform", "context prod", ":: platform: kubernetes (--platform; context prod)"},
		{"from ./env.yaml", "no kubeconfig context; acting as the pod's service account",
			":: platform: kubernetes (from ./env.yaml; no kubeconfig context; acting as the pod's service account)"},
		{"selected", "", ":: platform: kubernetes (selected)"},
		{"", "", ""},
	} {
		a := &App{platformNote: tc.note}
		got := strings.TrimSpace(capturetest.Stderr(t, func() { a.kubePlatformLine(tc.extra) }))
		if got != tc.want {
			t.Errorf("note %q, extra %q: line = %q, want %q", tc.note, tc.extra, got, tc.want)
		}
		if a.platformNote != "" {
			t.Errorf("the note must be spent once printed, got %q", a.platformNote)
		}
	}
	// resolvePlatform holds a Kubernetes line back and prints a container one at once.
	a := &App{}
	if got := capturetest.Stderr(t, func() { a.announcePlatform(config.K8s, "from e.yaml") }); got != "" || a.platformNote != "from e.yaml" {
		t.Errorf("kubernetes: stderr = %q, note = %q, want it held for load", got, a.platformNote)
	}
	if got := capturetest.Stderr(t, func() { a.announcePlatform(config.Podman, "selected") }); !strings.Contains(got, ":: platform: podman (selected)") {
		t.Errorf("podman: stderr = %q, want its line at once", got)
	}
}

// TestClusterCLILine: the cluster command shown in a warning is the program, then the
// kubeconfig file and context the env file names, so it reaches the same cluster.
func TestClusterCLILine(t *testing.T) {
	cfg := &config.Config{}
	if got := clusterCLILine(cfg); got != "kubectl" {
		t.Errorf("default = %q, want kubectl", got)
	}
	cfg.K8s.CLI = "oc"
	cfg.K8s.ContextFile = `C:\kube\config`
	cfg.K8s.Context = "prod"
	if got, want := clusterCLILine(cfg), "oc --kubeconfig C:/kube/config --context prod"; got != want {
		t.Errorf("line = %q, want %q", got, want)
	}
}

// TestDeleteNamespaceIsAKubernetesFlagOfBrokerRemove: --delete-namespace is registered on
// `broker remove` and nowhere else, and on docker and podman, where there is no namespace
// to delete, passing it is a usage error naming the flag, as for every platform-scoped flag.
func TestDeleteNamespaceIsAKubernetesFlagOfBrokerRemove(t *testing.T) {
	root := newRootCmd(&App{})
	if findCmd(t, root, "broker", "remove").Flags().Lookup("delete-namespace") == nil {
		t.Fatal("broker remove has no --delete-namespace flag")
	}
	var walk func(c *cobra.Command)
	walk = func(c *cobra.Command) {
		if c.CommandPath() != "solace-util broker remove" && c.Flags().Lookup("delete-namespace") != nil {
			t.Errorf("%s registers --delete-namespace; only broker remove deletes a namespace", c.CommandPath())
		}
		for _, sub := range c.Commands() {
			walk(sub)
		}
	}
	walk(root)
	for _, platform := range []string{"docker", "podman"} {
		_, err := runRootWith(t, []string{"broker", "remove", "--no-prompt", "--delete-namespace",
			"--platform", platform, "--env", writeCtrStandaloneEnv(t)}, echoRunner)
		if err == nil || !strings.Contains(err.Error(), "delete-namespace") {
			t.Errorf("%s: err = %v, want a refusal naming --delete-namespace", platform, err)
		}
		if got := exitcode.Code(err); got != exitcode.Usage {
			t.Errorf("%s: exit code = %d, want %d (usage)", platform, got, exitcode.Usage)
		}
	}
}

// TestConfirmHelpersNameTheirWayOut: a prompt that cannot be asked fails naming the whole way
// out, in the words confirm.Prompter.Confirm is given. Every helper --no-prompt answers says
// `pass --no-prompt`; the watch-widening question, which --no-prompt never answers, names
// the env-file key instead; and --no-prompt approves exactly the helpers it should.
func TestConfirmHelpersNameTheirWayOut(t *testing.T) {
	no := func() bool { return false }
	unattended := func() *App { return &App{Interactive: no} }
	for _, tc := range []struct {
		name string
		ask  func(*App) (bool, error)
	}{
		{"confirmAction", func(a *App) (bool, error) { return confirmAction(a, "Restart", "restart", "the broker") }},
		{"confirmActionStrict", func(a *App) (bool, error) { return confirmActionStrict(a, "Import", "import", "x") }},
		{"confirmDelete", func(a *App) (bool, error) { return confirmDelete(a, "the broker") }},
		{"confirmRedeploy", func(a *App) (bool, error) { return confirmRedeploy(a, "Redeploy?") }},
		{"confirmDowngrade", func(a *App) (bool, error) { return confirmDowngrade(a, "Downgrade?") }},
		{"confirmLayer", func(a *App) (bool, error) { a.deleteLayer = true; return confirmLayer(a, layerData) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if ok, err := tc.ask(unattended()); ok || err == nil ||
				!strings.Contains(err.Error(), "pass --no-prompt instead") {
				t.Errorf("no terminal: (%v, %v), want an error ending \"pass --no-prompt instead\"", ok, err)
			}
			a := unattended()
			a.noPrompt = true
			if ok, err := tc.ask(a); !ok || err != nil {
				t.Errorf("--no-prompt: (%v, %v), want (true, nil)", ok, err)
			}
		})
	}
	// confirmLayer asks nothing without its own flag, whatever else was passed.
	if ok, err := confirmLayer(&App{noPrompt: true, Interactive: no}, layerData); ok || err != nil {
		t.Errorf("confirmLayer without --delete-data = (%v, %v), want (false, nil)", ok, err)
	}
}
