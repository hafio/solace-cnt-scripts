package cli

import (
	"context"
	"errors"
	"io"
	"os"
	"strings"
	"time"

	"github.com/hafio/go-deploy-utility/confirm"
	"github.com/hafio/go-deploy-utility/kube"
	"github.com/hafio/go-deploy-utility/podman"
	"github.com/hafio/go-deploy-utility/runner"
	"github.com/spf13/cobra"

	"github.com/hafio/go-deploy-utility/output"
	"solace/internal/config"
	"solace/internal/engine"
	"solace/internal/k8s"
)

// App is the shared context threaded through every command: the parsed global
// flags, the resolved config, and the Runner used for all external commands.
// It replaces the bash "source 000-env.sh" bootstrap -- one load, reused by the
// whole command tree. Explicit context, never a global.
type App struct {
	EnvName string // -e/--env value: an env file name, or a path
	BaseDir string // dir searched for the env file, and holding env/ (defaults to CWD)
	Verbose bool   // -v/--verbose: announce every external command as it runs

	// PlatformFlag is the raw --platform value, still in whatever spelling was
	// typed (canonical or the kube/dk/pm abbreviations). Platform below is the
	// resolved one, settled by resolvePlatform from this flag or, when it is
	// empty, from the platform sections the env file declares.
	PlatformFlag string

	Platform config.Platform
	Cfg      *config.Config
	Runner   runner.Runner

	// Prompt seams, in the spirit of Manager.Resolve/Geteuid: the confirm
	// helpers gate destructive actions on a terminal, and a test cannot supply
	// one. Interactive nil means confirm.StdinIsTerminal and PromptIn nil means
	// os.Stdin. Nothing user-facing sets either field; only tests do.
	Interactive func() bool
	PromptIn    io.Reader

	// The run's single Prompter, built on first use by prompter. It must be shared
	// across questions: it holds the one buffered reader, and a per-call reader
	// discards whatever it buffered past the line it returned, which loses the
	// answer to the NEXT question in the same run.
	prompt *confirm.Prompter

	// NewRunner builds the Runner every command executes through. It exists as a
	// seam for the same reason Interactive/PromptIn do: a test cannot supply a
	// cluster or a container engine, and the property worth asserting is which
	// argv a command would issue. Nil means the production runner, so nothing but
	// a test ever substitutes one -- there is no user-facing way to make this tool
	// print commands instead of running them, because `generate` is how you look
	// at an artifact before applying it.
	NewRunner func(a *App) runner.Runner

	// engineChecked is set by engineUp once `<runtime> info` has answered for this command
	// (docker/podman), and carried to the Manager the command builds (ctrManager).
	engineChecked bool

	// Command-local flag scratch space. Only one command runs per invocation,
	// so sharing these on the app context is safe.
	deleteLayer bool     // remove --delete-data / --delete-crd (take the retained layer too)
	noPrompt    bool     // --no-prompt: ask nothing, and take the safe answer to each question
	delNS       bool     // broker remove --delete-namespace (with --no-prompt: delete it unasked)
	all         bool     // status broker --all (every broker in the cluster)
	detail      bool     // status --detail (static artifacts, not just running ones)
	pod         string   // --pod role selector for cli/shell/copy/cli-script
	destDir     string   // copy into --dir
	days        int      // diagnostics --days
	encrypt     bool     // diagnostics --encrypt (an encrypted .tgz.p7m instead of a readable .tgz)
	restart     bool     // deploy broker --restart (bounce a running broker)
	out         string   // --out/-o: write the rendered artifact here instead of stdout
	follow      bool     // logs --follow/-f: keep streaming instead of printing a snapshot
	tail        string   // logs --tail: how many trailing lines (a count; empty is every line)
	since       string   // logs --since: how far back to read, canonicalised as a duration
	timestamps  bool     // logs --timestamps: prefix each line with its time
	previous    bool     // logs broker --previous: the PREVIOUS container's logs (kubernetes only)
	vpns        []string // export-config --vpn: capture only these message-VPNs (repeatable)
	brokerOnly  bool     // export-config --broker-only: broker-level configuration only
	watch       bool     // status --watch: re-run the report until Ctrl-C
	interval    string   // status --interval: how often --watch refreshes ("" = the 5s default)

	// The `broker configure` direction flags. Each leaf has a DEFAULT direction and a
	// flag for the other one, so `configure domain-certs` applies and
	// `configure domain-certs --remove` removes -- no sub-verb, and no flag whose
	// absence has to be memorised. The default flag is registered too and is
	// redundant by design: a script may prefer to say which way it is going, and
	// refusing the obvious spelling would be a papercut for nothing.
	//
	// Both flags of a pair set at once is a usage error, checked by the pair's own
	// helper rather than left to whichever the handler happened to read first.
	flagApply   bool // configure ... --apply (the default for certs and keys)
	flagRemove  bool // configure ... --remove
	flagDisable bool // configure ... --disable (the default for the hardening pair)
	flagEnable  bool // configure ... --enable

	// Hostname resolves this host's name for the container node-role detection
	// containerRole does (broker.Ops.LocalRole). Unset -- the production case --
	// it stays broker.New's os.Hostname; a test injects a fixed name, which is
	// the only way to exercise a deploy that decides its own role. Same shape as
	// NewRunner/Interactive/PromptIn.
	Hostname func() (string, error)

	// LocalAddrs is the second half of that detection: this machine's own interface
	// addresses, matched against redundancy.*.addr when no configured name matches
	// the hostname. Same seam, same reason -- a test can no more renumber the machine
	// running the suite than rename it, and detection that read the real interfaces
	// would pass or fail on what the CI host happens to be addressed as.
	LocalAddrs func() (map[string]bool, error)

	// Geteuid reports this process's effective uid, for the podman rootless/rootful
	// guard prepare runs (container.GuardPodmanEUID). Unset it is os.Geteuid; a test
	// injects one for the reason Hostname exists -- the suite can no more choose
	// which account it runs as than rename the machine, so a podman command driven
	// through a NON-Echo runner would otherwise pass or fail on who ran `go test`.
	Geteuid func() int
	// ProgramResolver resolves a program to its real file for the podman.cli check at deploy
	// (podman.CheckSameProgram). Unset it is podman.OSResolver(), which reads the host; a test
	// gives a fake so the comparison needs no files.
	ProgramResolver podman.Resolver

	// Sleep and Terminal are --watch's seams (watch.go), in the spirit of
	// Interactive/PromptIn. Sleep waits one interval, or ends the watch by returning an
	// error; nil is a real timer that Ctrl-C cancels. Terminal says whether a refresh may
	// clear the screen; nil is stdout being a terminal that takes escape sequences.
	// Only tests set either: a test cannot sit through a real interval, and its stdout is
	// a pipe.
	Sleep    func(ctx context.Context, d time.Duration) error
	Terminal func() bool

	// frameOut and frameLog are where a report and its progress and warning lines go
	// while a --watch refresh collects them into its frame (watch.go); nil, the rest of
	// the time, is stdout and stderr. Only watchLoop sets them, one refresh at a time.
	frameOut io.Writer
	frameLog func(string, ...any)

	// tally counts the tagged rows every sink of this run prints, so a list or a report can end
	// with output.Summary. wireClosing starts it for each command and the watch for each frame;
	// the entry types are handed it, and nil (a handler run outside a command) counts nothing.
	tally *output.Tally

	// kubeContext is the kubeconfig context announceKubeContext resolved at load,
	// repeated by every destructive Kubernetes prompt (k8sWhat). Empty when it
	// could not be resolved, when the platform is not Kubernetes, or under a
	// test-supplied runner -- the prompts drop the clause rather than guess.
	kubeContext string

	// platformNote is the Kubernetes platform line's own note ("from ./env.yaml",
	// "--platform", "selected"), held by resolvePlatform until load prints the line.
	platformNote string

	// contextErr is why the run's kubeconfig context could not be read (announceKubeContext):
	// the run ends with it before its command does anything (wireClosing).
	contextErr error
}

// load resolves the env file for the app's platform and builds the config +
// runner. Called last in every runnable command's PreRunE (prepare, platform.go)
// so config errors surface before any work, and help still works without a valid
// env (cobra skips PreRun for --help). By then a.Platform is settled, which is
// what config.Load needs to scope its defaults and validation. cmd is the command
// about to run: announceCommands needs it to stay quiet where nothing executes, and it
// decides the check -- the full one (config.Load) for validate, deploy and generate,
// the light one (config.LoadLight) for every other command, which needs only the keys it
// uses. A broker command on the light check still needs the broker named
// (config.Config.RequireBrokerTarget), refused here, before any prompt.
func (a *App) load(cmd *cobra.Command) error {
	path, err := config.ResolveEnvPath(a.BaseDir, a.EnvName)
	if err != nil {
		return err
	}
	// Echo the winner: a file in the base dir shadows the env/ copy of the same
	// name, and that has to be visible rather than silent.
	step("env file: %s", path)
	full := needsFullEnv(cmd)
	loadEnv := config.LoadLight
	if full {
		loadEnv = config.Load
	}
	cfg, err := loadEnv(path, a.Platform)
	if err != nil {
		return err
	}
	if !full && underBroker(cmd) {
		if err := cfg.RequireBrokerTarget(a.Platform); err != nil {
			return err
		}
	}
	// The Kubernetes documents carry the tool's version as an annotation; the version is the
	// linker's, so it is stamped here rather than read from the env file.
	cfg.SetToolVersion(version)
	a.Cfg = cfg
	if err := a.fillStandaloneNodeName(full); err != nil {
		return err
	}
	if a.NewRunner != nil {
		// A test-supplied runner: it does not execute, so there are no binaries
		// worth resolving and announcing.
		a.Runner = a.NewRunner(a)
		if a.Platform == config.K8s {
			a.kubePlatformLine("")
		}
		return nil
	}
	a.Runner = engine.NewExec(os.Stderr, a.Verbose)
	if a.willExecute(cmd) {
		a.announceCommands()
		a.announceKubeContext()
	} else if a.Platform == config.K8s {
		a.kubePlatformLine("")
	}
	return nil
}

// fillStandaloneNodeName names a STANDALONE container broker after the host it runs
// on when the env file left redundancy.primary.name empty. The name is the broker's
// routername and the container's hostname, and with one node it is always THIS host --
// which is what the broker would have called itself anyway.
//
// Here, at load, rather than where the role is decided: the routername is read by the
// check report, the DNS check, the rendered artifact and `validate` alike, and a fill
// that happened on only the deploying paths would have those four disagree about the
// name of the same broker.
//
// Container-only and standalone-only. Kubernetes never reads redundancy.*.name (the
// operator names the pods off kubernetes.name), and HA keeps all three names mandatory
// at load, because each one keys a group-table entry every host renders and no host
// knows another machine's name -- see config.FillStandaloneNodeName.
//
// full is the full check: a host name taken as the routername is then held to the
// node-name rule the file's own would be (config.Config.CheckFilledNodeName), and a host
// whose name breaks it has to state redundancy.primary.name.
func (a *App) fillStandaloneNodeName(full bool) error {
	if !a.Platform.IsContainer() {
		return nil
	}
	name, err := a.hostname()
	if err != nil {
		// Not fatal on its own: validate does not require the name in standalone, and
		// the render simply carries an empty routername. Say so rather than failing a
		// command that may not need it.
		warn("cannot read this host's name for the broker's routername: %v", err)
		return nil
	}
	if !a.Cfg.FillStandaloneNodeName(name) {
		return nil
	}
	if full {
		if err := a.Cfg.CheckFilledNodeName(); err != nil {
			return err
		}
	}
	step("routername not configured; using this host's name: %s", name)
	return nil
}

// hostname reads this host's name through the App's seam, defaulting to os.Hostname.
// Same shape as broker.Ops.hostname, and the same reason: a test cannot rename the
// machine running the suite.
func (a *App) geteuid() int {
	if a.Geteuid != nil {
		return a.Geteuid()
	}
	return os.Geteuid()
}

func (a *App) hostname() (string, error) {
	fn := a.Hostname
	if fn == nil {
		fn = os.Hostname
	}
	h, err := fn()
	return strings.TrimSpace(h), err
}

// announceKubeContext resolves the kubeconfig context every kubectl call in this run will
// land in, pins the run to it, and reports it as the platform line, beside the `using
// kubectl:` line.
//
// It is the one fact the preamble was missing that an operator cannot recover
// from anywhere else. The env file names a namespace, never a cluster: which
// cluster is decided entirely by the kubeconfig's current context, so an env
// file that says "dev" and a context that drifted to prod look identical right
// up until the work lands. Naming it here puts the answer in front of the
// operator BEFORE any prompt, which is also why a.kubeContext is kept for the
// destructive prompts to repeat (k8sWhat) rather than looked up again there.
//
// The client's Pin reads `config current-context`, which reads the kubeconfig file and
// contacts nothing, so this costs no round trip and works against an unreachable
// cluster. With kubernetes.context set the context is that one and nothing runs. The answer
// is written into the run's config (Config.K8s.Context), which every client of the run is
// built from, so no later call can land in a context the kubeconfig has drifted to since.
//
// With no current context at all (kubectl inside a pod) nothing is pinned and the line says
// the run acts as the pod's service account. Either way the line is the run's one Kubernetes
// platform line, its source note first (kubePlatformLine). Any other failure to read it stops
// the run: a context that cannot be read could land the work in a cluster nobody chose, so
// contextErr ends the run before its command does anything.
func (a *App) announceKubeContext() {
	if a.Platform != config.K8s {
		return
	}
	kc, err := kube.New(engine.Setup(engine.NoEnv(a.Runner)), a.Cfg.KubeConfig())
	if err != nil {
		a.kubePlatformLine("")
		return
	}
	pinned, _, err := kc.Pin(bg())
	switch ctx := pinned.Context(); {
	case errors.Is(err, runner.ErrNoContext):
		a.kubePlatformLine("no kubeconfig context; acting as the pod's service account")
	case err == nil && ctx != "":
		a.kubeContext = ctx
		a.Cfg.K8s.Context = ctx
		a.kubePlatformLine("context " + ctx)
	default:
		a.kubePlatformLine("")
		if err != nil {
			a.contextErr = k8s.ContextUnreadable(err)
		}
	}
}

// clusterCLILine is the cluster command as an operator types it: the program, then
// --kubeconfig and --context when the kubernetes block sets them, so a command shown in a
// warning reaches the same cluster. A backslash in the context file reads as '/'.
func clusterCLILine(cfg *config.Config) string {
	line := cfg.K8s.CLI
	if line == "" {
		line = "kubectl"
	}
	if cfg.K8s.ContextFile != "" {
		line += " --kubeconfig " + strings.ReplaceAll(cfg.K8s.ContextFile, `\`, "/")
	}
	if cfg.K8s.Context != "" {
		line += " --context " + cfg.K8s.Context
	}
	return line
}

// announceCommands names the programs this env file chose, resolved, before any of them
// runs -- so the information sits with `:: env file:` in the preamble instead of
// repeating itself between report lines on every call -- and, when a cli key names a
// program other than the platform's own, says so as one info line the clients word
// (kube.Config.Notice, containercli.Config.Notice).
//
// The set is the programs CONFIG TEXT chose: the cluster CLI of kubernetes.cli, the engine
// of docker.cli or podman.cli, and docker.compose. The tool's own fixed helpers (mkdir,
// chown, rm, sh, systemctl) were chosen here, not by an env file, so they are not announced.
//
// It never fails. A name that resolves nowhere is skipped silently: this is a report,
// and the first real execution already fails with runner.Resolve's own actionable
// message (not found on PATH, or the current-directory refusal).
func (a *App) announceCommands() {
	var names []string
	switch a.Platform {
	case config.K8s:
		names = append(names, firstOf(a.Cfg.K8s.CLI, "kubectl"))
	case config.Docker, config.Podman:
		names = append(names, a.Cfg.ContainerProgram(a.Platform))
		if a.Platform == config.Docker && a.Cfg.Docker.Compose == "standalone" {
			names = append(names, "docker-compose")
		}
	}
	// Keyed by resolved path, not by name: two names for one binary deserve one line,
	// while a standalone docker-compose gets its own.
	seen := make(map[string]bool, len(names))
	for _, name := range names {
		path, err := runner.Resolve(name)
		if err != nil || seen[path] {
			continue
		}
		seen[path] = true
		step("using %s: %s", name, path)
	}
	for _, notice := range a.Cfg.CLINotices(a.Platform) {
		progress().Info("%s", notice)
	}
}

// firstOf is v, or def when v is empty.
func firstOf(v, def string) string {
	if v == "" {
		return def
	}
	return v
}

// progress is the stderr sink every line this package narrates goes through, so
// the `    :: ` and `[tag]` shapes are defined once, in the shared module's output package, rather
// than at each call site. It is a function rather than a package variable
// because a Sink holds nothing worth caching and nothing here is global, and the
// helpers below need one from call sites that have no *App in scope.
func progress() *output.Sink { return output.New(os.Stderr) }

// lineSink is what the k8s/container/broker entry types are handed as their Log:
// a RAW line emitter. They build their own output.Sink over it and add the
// prefixes there, which is why this deliberately is not `step` -- passing a
// prefixing function would prefix twice, once here and once in the callee.
func lineSink() func(string, ...any) { return progress().Line }

// stdout is the report sink the k8s and container entry types are handed: a --watch
// refresh's frame while one is being collected, stdout otherwise.
func (a *App) stdout() io.Writer {
	if a.frameOut != nil {
		return a.frameOut
	}
	return os.Stdout
}

// lineSink is lineSink for the entry types this App builds: a --watch refresh's frame
// while one is being collected, so a warning is drawn with the report it belongs to.
func (a *App) lineSink() func(string, ...any) {
	if a.frameLog != nil {
		return a.frameLog
	}
	return lineSink()
}

// warn prints a non-fatal warning to stderr in the house [warn] style.
func warn(format string, args ...any) { progress().Warn(format, args...) }

// step prints a progress line to stderr so it never pollutes rendered stdout.
func step(format string, args ...any) { progress().Step(format, args...) }
