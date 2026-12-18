package cli

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/hafio/go-deploy-utility/exitcode"
	"github.com/hafio/go-deploy-utility/kube/kubetest"
	"github.com/hafio/go-deploy-utility/runner"
	"github.com/hafio/go-deploy-utility/runner/runnertest"
	"github.com/spf13/cobra"

	"solace/internal/config"
	"solace/internal/container"
	"solace/internal/engine"
	"solace/internal/k8s"
	"solace/internal/render"
)

// TestMain severs the package from the real stdin for every test in it.
//
// A test that reaches a confirm helper without setting App.Interactive would ask the
// default terminal test (confirm.StdinIsTerminal) about the console the suite was
// launched from, and on a developer's terminal that is a character device -- so it
// would block there waiting for a human. Pointing stdin at an already-closed pipe makes
// that test say "not a terminal" at once, which is exactly the unattended case every
// confirm helper is required to refuse with an error naming --no-prompt. Tests that
// want a real answer inject App.Interactive and App.PromptIn, one test at a time.
func TestMain(m *testing.M) {
	r, w, err := os.Pipe()
	if err != nil {
		fmt.Fprintf(os.Stderr, "TestMain: os.Pipe: %v\n", err)
		os.Exit(1)
	}
	w.Close()
	os.Stdin = r
	os.Exit(m.Run())
}

// sampleEnv is the shared fixture: the user template doubles as a valid config
// for k8s, docker, and podman (same file render_test.go renders from). During
// `go test ./internal/cli` the cwd is the package dir, so this relative path
// resolves to the repo's env/sample.yaml.
const sampleEnv = "../../env/sample.yaml"

// withEnv appends the sample --env so a command reaching PreRunE loads
// a valid config instead of the missing env.yaml. The value carries a separator,
// so it resolves verbatim rather than through the base-dir/env lookup.
func withEnv(args ...string) []string {
	return append(append([]string{}, args...), "--env", sampleEnv)
}

// echoTerminal is echoRunner for a session (`broker cli`, `broker shell`), which refuses to
// start without a terminal: it also tells the prompter there is one.
func echoTerminal(a *App) {
	echoRunner(a)
	a.Interactive = func() bool { return true }
}

// sessionConfigure is the App setup for args: a terminal for the two session commands, the
// plain echo runner for every other.
func sessionConfigure(args []string) func(*App) {
	for _, a := range args {
		if a == "cli" || a == "shell" {
			return echoTerminal
		}
	}
	return echoRunner
}

// echoRunner installs runner.Echo as the App's runner. It replaces the retired
// --dry-run flag: the flag is gone from the CLI, but the property these tests
// assert -- which argv a command would issue -- is unchanged, so the seam that
// used to be a user-facing mode is now a test-only one.
func echoRunner(a *App) {
	a.NewRunner = func(*App) runner.Runner { return runner.Echo{W: os.Stdout} }
}

// smokeAdminPass is a distinctive admin password used only by the standalone test
// env, so TestSecretsNeverEchoed can prove it never reaches stdout.
const smokeAdminPass = "SMOKE-PW-do-not-log-1234"

// writeStandaloneEnv writes a minimal single-broker (redundancy.enabled: false) env to a temp file
// and returns its path. The sample defines all three nodes, so the HA-only config and
// verify steps poll or exercise failover there -- unsuitable for a clean run over the echo
// seam. This env has no nodes, so those steps self-skip.
func writeStandaloneEnv(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "standalone.yaml")
	content := "redundancy:\n  enabled: false\n" +
		"image:\n" +
		"  name: solace-pubsub-standard\n" +
		"  tag: \"10.10.1.128\"\n" +
		"semp:\n" +
		"  adminPass: " + smokeAdminPass + "\n" +
		"kubernetes:\n" +
		"  name: dev-broker\n" +
		"  namespace: solace\n" +
		"  updateStrategy: automatedRolling\n" +
		"  storage:\n" +
		"    class: standard\n" +
		"    msgNodeSize: 30Gi\n"
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write standalone env: %v", err)
	}
	return path
}

// runStandalone runs a k8s command over the echo seam against the standalone env.
func runStandalone(t *testing.T, path string, args ...string) (string, error) {
	t.Helper()
	full := append(append([]string{}, args...), "--env", path)
	return runRootWith(t, full, echoRunner)
}

// runCtr runs a container (docker/podman) command over the echo seam against the
// given env path. It is the container-facing name for the same run that
// runStandalone performs, kept distinct for readability at container call sites
// (against both the HA sample and a container-standalone env).
func runCtr(t *testing.T, path string, args ...string) (string, error) {
	t.Helper()
	return runStandalone(t, path, args...)
}

// writeCtrStandaloneEnv writes a minimal single-broker (redundancy.enabled: false) env that is
// valid for docker and podman (data dir and network mode default). It carries no TLS,
// domainCerts, or productKeys, so the config steps that gate on those self-skip and none
// of them reach a poll loop -- keeping every run over the echo seam fast and
// deterministic. The k8s-shaped writeStandaloneEnv cannot be reused: it declares no
// docker/podman section, so resolvePlatform refuses it.
//
// It names the primary even though standalone no longer requires one: the routername ends
// up in every rendered artifact, and letting it default here would make each assertion
// depend on the name of the machine running the suite. The fallback has its own test
// (TestStandaloneRouternameFallsBackToTheHost), which injects a fixed hostname.
//
// An env file must declare its platform section -- even an empty one -- or
// resolvePlatform refuses it ("declares no platform section"). This fixture
// declares BOTH a docker and a podman section so the one file still serves either
// platform; every caller is therefore ambiguous and must pass --platform. The podman
// section asks for the rootful engine, which every caller here was written against
// when rootful was the default: rootless would change the quadlet directory, the
// systemctl argv and the euid every one of them is checked at.
func writeCtrStandaloneEnv(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "ctr-standalone.yaml")
	content := "redundancy:\n  enabled: false\n" +
		"  primary:\n" +
		"    name: pri-host\n" +
		"image:\n" +
		"  name: solace-pubsub-standard\n" +
		"  tag: \"10.10.1.128\"\n" +
		"semp:\n" +
		"  adminPass: " + smokeAdminPass + "\n" +
		"docker: {}\n" +
		"podman:\n" +
		"  rootful: true\n"
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write container standalone env: %v", err)
	}
	return path
}

// loadDirect writes yamlBody to a temp file and loads it for platform p, for
// tests that need a *config.Config to build an App directly (bypassing App.load
// and its runner-selection entirely) so a fake Runner other than runner.Echo can
// be attached -- see opFake below.
func loadDirect(t *testing.T, yamlBody string, p config.Platform) *config.Config {
	t.Helper()
	path := filepath.Join(t.TempDir(), "direct.yaml")
	if err := os.WriteFile(path, []byte(yamlBody), 0o644); err != nil {
		t.Fatalf("write direct env: %v", err)
	}
	cfg, err := config.Load(path, p)
	if err != nil {
		t.Fatalf("load direct env: %v", err)
	}
	return cfg
}

// --- scripted runnertest.Fake for direct op-function calls ------------------
//
// opK8sDeployAll/opK8sPrepAll/opK8sRemoveAll/opCtrVerifyRedundancy etc. are
// unexported handlers that take only an *App (or an *App plus a role arg), so a
// test in this package can call them directly rather than through cobra/runRoot.
// Doing so is what makes two things possible that runner.Echo cannot provide: (1)
// targeted fault injection -- Echo's Run/Output methods never return an error, so
// the ordering property "step N fails, step N+1 never runs" has no double to
// exercise it without this, mirroring internal/container's failOn
// (transport_test.go); and (2) canned Output content -- Echo always returns (nil,
// nil), which makes a poll-based HA state machine (config-sync leader,
// redundancy) exhaust its real PollInterval x PollAttempts budget (broker.New's 2s
// x 60 defaults) before timing out, since the CLI layer has no seam to shorten it.
// Supplying a healthy transcript lets the state machine succeed on its first check
// instead.
//
// The double is a plain *runnertest.Fake that opFake scripts from an ops value; a test
// that changes the answers after building assigns rr.Script = ops{...}.script().

// opCall is one recorded call as the hooks of an ops value see it.
type opCall struct {
	call  runnertest.Call // the recorded call; the via* predicates take it
	name  string
	args  []string
	stdin string // the bytes given on stdin, if any
}

// opCallOf is the view of one recorded call that the hooks of an ops value take.
func opCallOf(c runnertest.Call) opCall {
	return opCall{call: c, name: c.Argv[0], args: c.Argv[1:], stdin: string(c.Stdin)}
}

// The kind of a call, the way the retired five-method Runner interface told them apart:
// a captured stdout is Output (OutputInput with stdin), a streamed one is Run (RunInput
// with stdin), and an attached session is Attach. No call here carries an environment, so
// the old RunEnv kind never arises and is not told apart.
func viaOutput(c runnertest.Call) bool      { return !c.Attach && !c.Streamed() && c.Stdin == nil }
func viaOutputInput(c runnertest.Call) bool { return !c.Attach && !c.Streamed() && c.Stdin != nil }
func viaRun(c runnertest.Call) bool         { return c.Streamed() && c.Stdin == nil }
func viaRunInput(c runnertest.Call) bool    { return c.Streamed() && c.Stdin != nil }
func viaAttach(c runnertest.Call) bool      { return c.Attach }

// ops describes how a scripted Fake answers. fail, when set, is consulted for every call
// after it is recorded: a non-nil return is propagated as that command's error. It receives
// the whole opCall (not just name/args, unlike container's failOn) so a test can target a
// call by its stdin body as well as its argv -- see failDisableDefaultUsersUpload, which
// needs exactly that to disambiguate two steps that issue the identical script name.
// output, when set, supplies a captured read's bytes whenever fail did not fire; a nil
// answer to a read without stdin falls to the permission probe's "yes" and the healthy
// `kubectl version`, so an unscripted preflight passes.
type ops struct {
	fail   func(opCall) error
	output func(opCall) []byte
}

// script is the ops value as a runnertest.Script.
func (o ops) script() runnertest.Script {
	unscripted := kubetest.CanI(kubetest.Version(nil))
	return func(n int, c runnertest.Call) runnertest.Reply {
		oc := opCallOf(c)
		if o.fail != nil {
			if err := o.fail(oc); err != nil {
				return runnertest.Reply{Err: err}
			}
		}
		if !viaOutput(c) && !viaOutputInput(c) {
			return runnertest.Reply{}
		}
		var out []byte
		if o.output != nil {
			out = o.output(oc)
		}
		if out == nil && viaOutput(c) {
			// The client reads the API server's version out of the version reply, so an
			// unscripted one is a healthy cluster rather than an empty answer.
			return unscripted(n, c)
		}
		return runnertest.Reply{Stdout: string(out)}
	}
}

// opFake is a *runnertest.Fake answering as o says.
func opFake(o ops) *runnertest.Fake { return &runnertest.Fake{Script: o.script()} }

// opCalls is every call rr recorded, as the hooks see them.
func opCalls(rr *runnertest.Fake) []opCall {
	var out []opCall
	for _, c := range rr.Calls() {
		out = append(out, opCallOf(c))
	}
	return out
}

// opNsKinds is what `api-resources` answers in a namespace gate's test: the kinds nsgate.Read
// then lists in one templated get, which is the call the old listing tests matched by these
// same three words.
const opNsKinds = "persistentvolumeclaims\nsecrets\nconfigmaps\n"

// opNsItem is one v1 object of the listing nsgate.Read parses: its kind and name, no uid and
// no deletion time (kubectl's go-template prints an absent field as %!q(<nil>)).
func opNsItem(kind, name string) string {
	return fmt.Sprintf("%q\t%q\tn\t%q\t%%!q(<nil>)\t%%!q(<nil>)", "v1", kind, name)
}

// opNsList is the answer of nsgate.Read's templated get over items: the quoted List line,
// one line for each object, and the closing `end` line.
func opNsList(items ...string) string {
	return strings.Join(append(append([]string{`"List"`}, items...), "end"), "\n") + "\n"
}

// opNsRead answers the two calls nsgate.Read makes -- `api-resources`, then the templated
// get -- with the kinds and listing, and nil to any other call.
func opNsRead(c opCall, listing string) []byte {
	switch {
	case !viaOutput(c.call):
		return nil
	case opArgvMatch(c, "api-resources"):
		return []byte(opNsKinds)
	case opArgvMatch(c, "go-template="):
		return []byte(listing)
	}
	return nil
}

// opCanI reports whether a recorded call is the k8s read-only permission probe
// (Cluster.Preflight's `auth can-i`), which every mutating operation issues first.
// The double answers it "yes" out of band so the op-level tests below stay about
// the work they were written for; a test that needs a refusal sets output/fail for
// this call itself, as TestOpK8sDeployStopsOnPreflightRefusal does.
func opCanI(c opCall) bool {
	for _, a := range c.args {
		if a == "can-i" {
			return true
		}
	}
	return false
}

// opArgvMatch reports whether substr appears in c's command name or any of its args.
func opArgvMatch(c opCall, substr string) bool {
	if strings.Contains(c.name, substr) {
		return true
	}
	for _, a := range c.args {
		if strings.Contains(a, substr) {
			return true
		}
	}
	return false
}

// hasCall reports whether any recorded call's name or args contain substr.
func hasCall(rr *runnertest.Fake, substr string) bool {
	return callCount(rr, substr) > 0
}

// dumpCalls renders the recorded call sequence for a failure message: which command
// ran, in what order, is the only thing that distinguishes "the abort worked" from
// "the injected failure never landed". Stdin is deliberately omitted -- several of
// these uploads carry passwords.
func dumpCalls(rr *runnertest.Fake) string {
	var b strings.Builder
	for i, c := range opCalls(rr) {
		kind := "Run"
		switch {
		case viaAttach(c.call):
			kind = "Attach"
		case viaOutput(c.call):
			kind = "Output"
		case viaOutputInput(c.call):
			kind = "OutputInput"
		case viaRunInput(c.call):
			kind = "RunInput"
		}
		fmt.Fprintf(&b, "  %2d %-11s %s %s\n", i+1, kind, c.name, strings.Join(c.args, " "))
	}
	return b.String()
}

// callCount counts recorded calls whose name or args contain substr.
func callCount(rr *runnertest.Fake, substr string) int {
	n := 0
	for _, c := range opCalls(rr) {
		if opArgvMatch(c, substr) {
			n++
		}
	}
	return n
}

// opFailOn builds an ops.fail hook that errors on every call whose command
// name or args contain substr -- for a marker that is unique to one step, where
// failing its first (chronological) match aborts before any later call is made.
func opFailOn(substr string) func(opCall) error {
	return func(c opCall) error {
		if opArgvMatch(c, substr) {
			return fmt.Errorf("injected failure for %q", substr)
		}
		return nil
	}
}

// opFailOnCount builds a fail hook that errors only on the nth (1-indexed) call
// whose name or args contain substr, succeeding every other one -- for
// opK8sDeployAll/opK8sRemoveAll's repeated, textually-identical steps (every
// `apply -f -` / `delete ... --ignore-not-found` call looks the same; only its
// position in the sequence identifies which step it belongs to).
func opFailOnCount(substr string, n int) func(opCall) error {
	count := 0
	return func(c opCall) error {
		if !opArgvMatch(c, substr) {
			return nil
		}
		count++
		if count == n {
			return fmt.Errorf("injected failure for %q (call #%d)", substr, n)
		}
		return nil
	}
}

// failDisableDefaultUsersUpload targets DisableDefaultUsers' own "show-vpn" probe
// without also aborting DisableDefaultVPN's: both steps run RunCLI with the
// identical script name "show-vpn" (broker/config_ops.go), so their argv is
// indistinguishable. What differs is the uploaded body: DisableDefaultVPN's own
// closing probe uploads the interactive-mode script (showVPNScript, which opens
// "home\nenable\nconfigure"), while DisableDefaultUsers uploads the bare one
// (showVPNBareScript, just "show message-vpn *"). Matching on the upload's stdin --
// invisible to argv-only matching -- is what makes the two distinguishable at all.
func failDisableDefaultUsersUpload(c opCall) error {
	if viaRunInput(c.call) && opArgvMatch(c, ".show-vpn.cli") && !strings.Contains(c.stdin, "configure") {
		return fmt.Errorf("injected failure for disable-default-users' show-vpn upload")
	}
	return nil
}

// healthyShowRD is a canned `show redundancy` transcript of a healthy primary that
// holds activity: it satisfies primaryRedundancyUp (internal/broker/verify_ops.go)
// and reports Local Active, which is the one thing assert-leader's single read
// (Ops.LeaderCheck) asks.
const healthyShowRD = "Configuration Status: Enabled\n" +
	"Redundancy Status: Up\n" +
	"Active-Standby Role: Primary\n" +
	"ADB Link To Mate: Up\n" +
	"ADB Hello To Mate: Up\n" +
	"Activity Status: Local Active\n"

// standbyShowRD is the same healthy node standing by: its mate holds activity, so
// assert-leader refuses it.
const standbyShowRD = "Configuration Status: Enabled\n" +
	"Redundancy Status: Up\n" +
	"Active-Standby Role: Primary\n" +
	"ADB Link To Mate: Up\n" +
	"ADB Hello To Mate: Up\n" +
	"Activity Status: Mate Active\n"

// writeCLIScript puts a script named name in the folder broker.cliScriptsDir resolves
// to for the env file at envPath, and returns its path. That folder is the default,
// `cli`, which config.Load rebases onto the env file's own directory, so for an env
// file from writeStandaloneEnv or writeCtrStandaloneEnv it is <that temp dir>/cli. The
// script commands read from nowhere else, and the repo's env/ has no cli/ to borrow.
func writeCLIScript(t *testing.T, envPath, name string) string {
	t.Helper()
	dir := filepath.Join(filepath.Dir(envPath), "cli")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("make the scripts folder: %v", err)
	}
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte("home\n"), 0o644); err != nil {
		t.Fatalf("write script %s: %v", name, err)
	}
	return p
}

// capture redirects the given standard stream (os.Stdout or os.Stderr) through a
// pipe for the duration of fn and returns everything written.
func capture(t *testing.T, target **os.File, fn func()) string {
	t.Helper()
	old := *target
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe: %v", err)
	}
	*target = w
	type res struct {
		b []byte
		e error
	}
	ch := make(chan res, 1)
	go func() {
		b, e := io.ReadAll(r)
		ch <- res{b, e}
	}()
	fn()
	if err := w.Close(); err != nil {
		t.Fatalf("close pipe: %v", err)
	}
	*target = old
	out := <-ch
	if out.e != nil {
		t.Fatalf("read pipe: %v", out.e)
	}
	return string(out.b)
}

func captureStdout(t *testing.T, fn func()) string {
	t.Helper()
	return capture(t, &os.Stdout, fn)
}

func captureStderr(t *testing.T, fn func()) string {
	t.Helper()
	return capture(t, &os.Stderr, fn)
}

// runRoot builds a fresh command tree with a fresh App, runs it with args, and
// returns captured stdout plus the Execute error. A fresh App per call means no
// flag scratch state leaks between cases.
func runRoot(t *testing.T, args []string) (string, error) {
	t.Helper()
	return runRootWith(t, args, nil)
}

// runRootWith is runRoot, but lets a test configure the App before Execute --
// e.g. setting Interactive/PromptIn to deterministically drive the confirm-prompt
// branches (confirmDelete/confirmLayer/confirmRestart) that a real terminal would
// otherwise gate on the test process's own, environment-dependent stdin, or
// installing echoRunner to capture the argv a command would issue instead of
// running it for real. configure may be nil, in which case this is exactly
// runRoot.
func runRootWith(t *testing.T, args []string, configure func(*App)) (string, error) {
	t.Helper()
	var runErr error
	out := captureStdout(t, func() {
		app := &App{}
		if configure != nil {
			configure(app)
		}
		root := newRootCmd(app)
		root.SetArgs(args)
		root.SetOut(io.Discard)
		root.SetErr(io.Discard)
		runErr = root.Execute()
	})
	return out, runErr
}

// findCmd walks the tree from root by successive command names.
func findCmd(t *testing.T, root *cobra.Command, path ...string) *cobra.Command {
	t.Helper()
	cur := root
	for _, name := range path {
		var next *cobra.Command
		for _, c := range cur.Commands() {
			if c.Name() == name {
				next = c
				break
			}
		}
		if next == nil {
			t.Fatalf("command %q not found under %q", name, cur.CommandPath())
		}
		cur = next
	}
	return cur
}

func collectPaths(c *cobra.Command, acc *[]string) {
	*acc = append(*acc, c.CommandPath())
	for _, sub := range c.Commands() {
		collectPaths(sub, acc)
	}
}

// runStatusStderr runs `status broker` over the echo seam with the given flags and
// returns what reached stderr, where the resolved-env-file line is echoed.
func runStatusStderr(t *testing.T, args ...string) (string, error) {
	t.Helper()
	var runErr error
	errOut := captureStderr(t, func() {
		_, runErr = runRootWith(t, append([]string{"broker", "status", "--platform", "kubernetes"}, args...), echoRunner)
	})
	return errOut, runErr
}

// TestEnvFileLookup covers the resolver as the CLI wires it: -e names a file,
// searched in the base dir then <base-dir>/env, and the winner is echoed so a
// base-dir copy shadowing the env/ copy is visible.
func TestEnvFileLookup(t *testing.T) {
	body, err := os.ReadFile(writeStandaloneEnv(t))
	if err != nil {
		t.Fatalf("read standalone env: %v", err)
	}
	root := t.TempDir()
	put := func(rel string) string {
		t.Helper()
		p := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatalf("MkdirAll: %v", err)
		}
		if err := os.WriteFile(p, body, 0o600); err != nil {
			t.Fatalf("WriteFile: %v", err)
		}
		return p
	}

	t.Run("falls back to the env dir", func(t *testing.T) {
		want := put("env/dev.yaml")
		out, err := runStatusStderr(t, "--base-dir", root, "-e", "dev.yaml")
		if err != nil {
			t.Fatalf("status err = %v", err)
		}
		if !strings.Contains(out, ":: env file: "+want) {
			t.Errorf("stderr = %q, want the env file line for %q", out, want)
		}
	})

	t.Run("base dir shadows the env dir", func(t *testing.T) {
		want := put("dev.yaml")
		out, err := runStatusStderr(t, "--base-dir", root, "-e", "dev.yaml")
		if err != nil {
			t.Fatalf("status err = %v", err)
		}
		if !strings.Contains(out, ":: env file: "+want) {
			t.Errorf("stderr = %q, want the env file line for %q", out, want)
		}
	})

	t.Run("no extension is inferred", func(t *testing.T) {
		_, err := runStatusStderr(t, "--base-dir", root, "-e", "dev")
		if err == nil || !strings.Contains(err.Error(), `env file "dev" not found`) {
			t.Fatalf("-e dev err = %v, want a not-found error", err)
		}
	})

	t.Run("long and short flags agree", func(t *testing.T) {
		want := filepath.Join(root, "dev.yaml")
		out, err := runStatusStderr(t, "--base-dir", root, "--env", "dev.yaml")
		if err != nil {
			t.Fatalf("status err = %v", err)
		}
		if !strings.Contains(out, ":: env file: "+want) {
			t.Errorf("stderr = %q, want the env file line for %q", out, want)
		}
	})
}

// TestFirstArg / TestFirstArgOr are gone with firstArg/firstArgOr: no command reads a
// positional argument that needs defaulting any more. The platform is --platform, the role
// is --pod, and the file-path positionals that remain are required by their Args validator
// rather than defaulted.

// TestNotImplemented is gone with the notImplemented placeholder, and so is every
// deliberately-unimplemented DIRECTION: `configure server-certs --remove` and
// `configure product-keys --remove` were both loud refusals until `no ssl
// server-certificate` and `no product-key <key>` were confirmed on a live broker. Every
// command in the tree, in both directions, is wired to a real handler. The refusal shape
// they shared (notImplementedRemoval) went with them rather than being left as dead code
// for a future placeholder to maybe reuse.

func TestEmit(t *testing.T) {
	var emitErr error
	out := captureStdout(t, func() { emitErr = emit([]byte("hello world")) })
	if emitErr != nil {
		t.Fatalf("emit err = %v, want nil", emitErr)
	}
	if out != "hello world" {
		t.Errorf("emit wrote %q, want %q", out, "hello world")
	}
}

func TestWarnAndStep(t *testing.T) {
	out := captureStderr(t, func() { warn("bad %s", "thing") })
	if !strings.Contains(out, "[warn] bad thing") {
		t.Errorf("warn wrote %q, want it to contain '[warn] bad thing'", out)
	}
	out = captureStderr(t, func() { step("doing %d", 5) })
	if !strings.Contains(out, "    :: doing 5") {
		t.Errorf("step wrote %q, want it to contain '    :: doing 5'", out)
	}
}

// TestTreeStructure covers the one flat tree: the platform is resolved rather than
// typed as the first word of a command (platform.go), so every command lives
// directly off root (or off a verb group) regardless of which platform it applies
// to. The sample below is representative, not exhaustive: a top-level leaf, a
// group's child, a couple of multi-level paths, and at least one command from
// each applicability class (shared, kubernetes-only, container-only).
func TestTreeStructure(t *testing.T) {
	root := newRootCmd(&App{})

	var paths []string
	collectPaths(root, &paths)
	have := make(map[string]bool, len(paths))
	for _, p := range paths {
		have[p] = true
	}
	wantLeaves := []string{
		"solace-util validate",                      // top level, shared
		"solace-util broker deploy",                 // noun's child, shared
		"solace-util broker validate",               // the scoped half
		"solace-util operator remove",               // noun's child, kubernetes-only
		"solace-util operator generate",             // noun's child, kubernetes-only
		"solace-util broker configure server-certs", // three-level path, shared
		"solace-util broker perform assert-leader",  // three-level path, shared
		"solace-util broker copy from",
		"solace-util broker copy into",
		"solace-util broker status",
		"solace-util convert",
		"solace-util examples",
		"solace-util auto-complete",
		"solace-util auto-complete powershell",
		"solace-util version",
	}
	for _, want := range wantLeaves {
		if !have[want] {
			t.Errorf("command path %q missing from tree", want)
		}
	}
}

// TestEveryRunnableCommandIsWired pins the wiring that replaced the two
// PersistentPreRunE hooks: a command that runs something must carry the shared
// pre-run (which resolves the platform and loads the env file). Missing it is invisible
// until that one command is run, so it is checked structurally instead. The verb
// groups (check, deploy, config, remove, ...) carry no RunE at all -- they print
// help and act on nothing -- so this walk never touches them.
func TestEveryRunnableCommandIsWired(t *testing.T) {
	root := newRootCmd(&App{})

	var walk func(c *cobra.Command)
	walk = func(c *cobra.Command) {
		path := c.CommandPath()
		// A verb group carries a RunE only to print help or reject an unknown noun
		// (group(), commands.go) -- it reaches no external command, so it must NOT
		// carry the pre-run.
		excluded := c.Annotations[groupAnnotation] == "true" ||
			path == "solace-util" ||
			path == "solace-util help" ||
			path == "solace-util convert" ||
			path == "solace-util examples" ||
			path == "solace-util version" ||
			path == "solace-util auto-complete" ||
			strings.HasPrefix(path, "solace-util auto-complete ")
		if c.RunE != nil && !excluded {
			if c.PreRunE == nil {
				t.Errorf("%s: has RunE but no PreRunE (missing wireExec)", path)
			}
		}
		for _, sub := range c.Commands() {
			walk(sub)
		}
	}
	walk(root)

	eg := findCmd(t, root, "examples")
	if eg.PreRunE != nil {
		t.Error("examples has a PreRunE; it must not load an env file -- it writes one")
	}
}

// TestGroupCommandsPrintHelpAndDoNothing pins the no-implicit-actions rule
// (commands.go): a verb that owns objects acts on nothing, so running it bare prints
// its own help ON STDERR and is a usage error (exit 2), with stdout left empty for a
// script. Proof that it touches nothing is that it fails with that error and not with
// the missing default env.yaml, which a runnable leaf would -- a bare group never
// reaches PreRunE.
func TestGroupCommandsPrintHelpAndDoNothing(t *testing.T) {
	for _, path := range [][]string{
		{"broker"}, {"operator"}, {"broker", "copy"}, {"broker", "configure"}, {"broker", "perform"},
	} {
		t.Run(strings.Join(path, " "), func(t *testing.T) {
			var help bytes.Buffer
			var err error
			stdout := captureStdout(t, func() {
				root := newRootCmd(&App{})
				root.SetArgs(path)
				root.SetOut(io.Discard)
				root.SetErr(&help)
				err = root.Execute()
			})
			if !exitcode.IsUsage(err) || !strings.Contains(err.Error(), "needs a command") {
				t.Errorf("%v (bare) err = %v, want a usage error saying it needs a command", path, err)
			}
			if stdout != "" {
				t.Errorf("%v (bare) wrote %q to stdout, want nothing", path, stdout)
			}
			if !strings.Contains(help.String(), "Usage:") {
				t.Errorf("%v (bare) help on stderr = %q, want the command's help", path, help.String())
			}
		})
	}
}

// TestFlagsRegistered covers flag registration on the flat tree. Each command is
// one static shape on every platform (platform.go), so a platform-scoped flag
// like --restart is registered on `deploy broker` unconditionally and only its
// applicability (flagOnlyOn) narrows by platform.
func TestFlagsRegistered(t *testing.T) {
	root := newRootCmd(&App{})
	cases := []struct {
		path  []string
		flags []string
	}{
		{[]string{"broker", "deploy"}, []string{"restart", "no-prompt"}},
		{[]string{"broker", "remove"}, []string{"delete-data", "delete-namespace", "no-prompt"}},
		{[]string{"operator", "remove"}, []string{"delete-crd", "no-prompt"}},
		{[]string{"broker", "perform", "gather-diagnostics"}, []string{"days", "encrypt"}},
		// A backup host is asked before it asserts, so the silencer rides beside --pod.
		{[]string{"broker", "perform", "assert-leader"}, []string{"pod", "no-prompt"}},
		{[]string{"broker", "cli"}, []string{"pod"}},
		{[]string{"broker", "perform", "cli-script"}, []string{"pod"}},
		{[]string{"broker", "perform", "shell-script"}, []string{"pod"}},
		{[]string{"broker", "copy", "from"}, []string{"pod"}},
		{[]string{"broker", "copy", "into"}, []string{"pod", "dir"}},
		{[]string{"broker", "status"}, []string{"all", "detail", "pod", "watch", "interval"}},
		{[]string{"operator", "status"}, []string{"detail", "watch", "interval"}},
		// Every `broker configure` leaf whose disable/remove direction acts on a live
		// broker asks first, so all five carry the silencer.
		{[]string{"broker", "configure", "server-certs"}, []string{"apply", "remove", "no-prompt"}},
		{[]string{"broker", "configure", "product-keys"}, []string{"apply", "remove", "no-prompt"}},
		{[]string{"broker", "configure", "domain-certs"}, []string{"apply", "remove", "no-prompt"}},
		{[]string{"broker", "configure", "default-vpn"}, []string{"disable", "enable", "no-prompt"}},
		{[]string{"broker", "configure", "default-users"}, []string{"disable", "enable", "no-prompt"}},
		{[]string{"examples"}, []string{"out", "no-prompt"}},
		// Every command whose output is an artifact you keep takes the same pair.
		{[]string{"broker", "generate"}, []string{"out", "no-prompt"}},
		{[]string{"operator", "generate"}, []string{"out", "no-prompt"}},
		{[]string{"convert"}, []string{"out", "no-prompt"}},
	}
	for _, tc := range cases {
		t.Run(strings.Join(tc.path, "/"), func(t *testing.T) {
			cmd := findCmd(t, root, tc.path...)
			for _, name := range tc.flags {
				if cmd.Flags().Lookup(name) == nil {
					t.Errorf("%s: flag %q not registered", cmd.CommandPath(), name)
				}
			}
		})
	}
}

// TestOpsGatherDiagnosticsRefusesDaysBelowOne: the broker's refusal of a bad day count is
// invisible -- `cli -Apes` exits 0 over it -- so --days below 1 is a usage error at the
// flag, on both platforms, before anything runs and before the diagnostics dir is made.
func TestOpsGatherDiagnosticsRefusesDaysBelowOne(t *testing.T) {
	targets := []struct {
		name     string
		platform config.Platform
		op       func(*App) error
	}{
		{"kubernetes", config.K8s, opK8sVerifyDiagnostics},
		{"docker", config.Docker, opCtrVerifyDiagnostics},
	}
	for _, o := range targets {
		for _, days := range []int{0, -1} {
			t.Run(fmt.Sprintf("%s --days %d", o.name, days), func(t *testing.T) {
				diag := filepath.Join(t.TempDir(), "diag")
				cfg := &config.Config{}
				cfg.Broker.HostDiagnosticDir = diag
				rr := opFake(ops{})
				a := &App{Cfg: cfg, Platform: o.platform, Runner: rr, days: days}
				err := o.op(a)
				if code := exitcode.Code(err); code != exitcode.Usage {
					t.Fatalf("err = %v (exit %d), want a usage error (exit %d)", err, code, exitcode.Usage)
				}
				if want := fmt.Sprintf("--days must be at least 1 (got: %d)", days); !strings.Contains(err.Error(), want) {
					t.Errorf("err = %v, want it to name %q", err, want)
				}
				if len(opCalls(rr)) != 0 {
					t.Errorf("nothing may run on a refused --days, got:\n%s", dumpCalls(rr))
				}
				if _, statErr := os.Stat(diag); !os.IsNotExist(statErr) {
					t.Errorf("the diagnostics dir must not be created on a refused --days: %v", statErr)
				}
			})
		}
	}
}

func TestHelpNoConfig(t *testing.T) {
	// --help short-circuits before PreRunE, so no env is needed.
	cases := [][]string{
		{"--help"},
		{"broker", "--help"},
		{"broker", "configure", "--help"},
		{"broker", "status", "--help"},
		{"operator", "--help"},
	}
	for _, args := range cases {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			if _, err := runRoot(t, args); err != nil {
				t.Errorf("help %q err = %v, want nil", args, err)
			}
		})
	}
}

// TestGenerateWired covers the one render per noun that replaced the generate sub-tree.
//
// Each platform has one artifact and one command that prints it.
//
// The prefixes are what each renderer actually emits first. On k8s that is now a Secret,
// not the CR: secrets are emitted ahead of the resource that references them, so the stream
// applies in order to an empty namespace. A podman unit leads with its generated-by comment.
func TestGenerateWired(t *testing.T) {
	cases := []struct {
		name   string
		args   []string
		prefix string
	}{
		{"kubernetes broker generate", []string{"broker", "generate", "--platform", "kubernetes"}, "apiVersion: v1"},
		{"docker broker generate", []string{"broker", "generate", "--platform", "docker"}, "name:"},
		{"podman broker generate", []string{"broker", "generate", "--platform", "podman"}, "# Generated by solace-util."},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out, err := runRoot(t, withEnv(tc.args...))
			if err != nil {
				t.Fatalf("%s err = %v, want nil", tc.name, err)
			}
			if out == "" {
				t.Fatalf("%s produced empty stdout", tc.name)
			}
			if !strings.HasPrefix(out, tc.prefix) {
				t.Errorf("%s stdout prefix = %q, want it to start with %q", tc.name, firstLine(out), tc.prefix)
			}
		})
	}
}

// TestGenerateEmitsSecretsBeforeTheCR is the ordering half of decision 6 on Kubernetes,
// end to end through the command rather than through k8s.GenBroker.
//
// `generate secrets broker` and `generate broker` used to be two commands whose outputs had
// to be applied in the right order by hand. One command prints all three documents now, so
// the order is this tool's responsibility: the Namespace before the namespaced objects, and
// a Secret before the CR that names it, or applying the stream to an empty cluster leaves
// the broker referencing something that does not exist yet.
func TestGenerateEmitsSecretsBeforeTheCR(t *testing.T) {
	out, err := runRoot(t, []string{"broker", "generate", "--env", writeStandaloneEnv(t), "--platform", "kubernetes"})
	if err != nil {
		t.Fatalf("broker generate err = %v, want nil", err)
	}
	ns := strings.Index(out, "kind: Namespace")
	secret := strings.Index(out, "kind: Secret")
	cr := strings.Index(out, "kind: \"PubSubPlusEventBroker\"")
	if ns < 0 || secret < 0 || cr < 0 {
		t.Fatalf("broker generate must emit the Namespace, a Secret and the CR, got:\n%s", out)
	}
	if !(ns < secret && secret < cr) {
		t.Errorf("broker generate emitted its documents out of apply order (ns=%d secret=%d cr=%d):\n%s",
			ns, secret, cr, out)
	}
}

// TestCtrWiredDryRun drives every container command that is safe to run against
// the HA sample env over the echo seam: each reaches its real handler and returns
// no error, with the expected "+ <runtime> ..." (or systemctl/mkdir/chown) echo
// landing on stdout. The HA steps (assert-leader, which needs a Local Active
// transcript Echo cannot give, and redundancy-test, which fails over and polls) and
// secret-bearing prep are covered by the guard, standalone, prompt and error tests
// instead, so nothing here blocks on a poll loop. The sample is
// docker compose mode and rootless podman, the default, so status/remove take the
// compose path and podman systemctl carries --user.
func TestCtrWiredDryRun(t *testing.T) {
	cases := []struct {
		name string
		args []string
		want string
	}{
		{"docker check deploy", []string{"validate", "--platform", "docker"}, "+ docker info"},
		{"podman check deploy", []string{"validate", "--platform", "podman"}, "+ podman info"},
		{"docker status broker", []string{"broker", "status", "--platform", "docker"}, "+ docker ps"},
		{"podman status broker", []string{"broker", "status", "--platform", "podman"}, "+ podman ps"},
		{"docker copy from", []string{"broker", "copy", "from", "a.log", "--platform", "docker"}, "+ docker cp"},
		{"docker copy into", []string{"broker", "copy", "into", "a.cli", "--dir", "/tmp", "--platform", "docker"}, "+ docker cp"},
		// --follow is a flag on both platforms now. The container path used to hardcode -f,
		// which made the flag a no-op there and meant a plain `logs` never returned.
		{"docker logs broker", []string{"broker", "logs", "--platform", "docker"}, "+ docker logs solace"},
		{"docker logs broker --follow", []string{"broker", "logs", "--follow", "--platform", "docker"}, "+ docker logs -f"},
		{"docker cli", []string{"broker", "cli", "--platform", "docker"}, "+ docker exec -i -t"},
		{"docker shell", []string{"broker", "shell", "--platform", "docker"}, "+ docker exec -i -t"},
		// The host prerequisites are folded into deploy now, so the mkdir/chown that
		// `prepare host` used to issue must show up on the deploy path itself.
		{"docker deploy makes the data dir", []string{"broker", "deploy", "--pod", "primary", "--platform", "docker"}, "+ mkdir -p"},
		{"docker deploy owns the data dir", []string{"broker", "deploy", "--pod", "primary", "--platform", "docker"}, "+ chown"},
		{"docker deploy broker primary", []string{"broker", "deploy", "--pod", "primary", "--platform", "docker"}, "+ docker compose"},
		{"podman deploy broker primary", []string{"broker", "deploy", "--pod", "primary", "--platform", "podman"}, "+ systemctl --user daemon-reload"},
		{"docker remove broker", []string{"broker", "remove", "--no-prompt", "--platform", "docker"}, "+ docker compose"},
		{"podman remove broker", []string{"broker", "remove", "--no-prompt", "--platform", "podman"}, "+ systemctl"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out, err := runRootWith(t, withEnv(tc.args...), sessionConfigure(tc.args))
			if err != nil {
				t.Fatalf("%s err = %v, want nil", tc.name, err)
			}
			if !strings.Contains(out, tc.want) {
				t.Errorf("%s stdout = %q, want it to contain %q", tc.name, out, tc.want)
			}
		})
	}
}

// TestCtrRoleGuards covers the fail-loud / self-skip role guards on the two HA
// operations under broker perform (assert-leader, redundancy-test). None reach a
// poll loop or the mate SEMP channel: the HA cases are rejected before anything
// runs (wrong node, unknown host, or bad role) and the standalone cases return
// nil via skipIfStandalone, so every case resolves immediately over the echo seam.
// assert-leader on a BACKUP is not a guard any more -- it asks -- and is covered by
// TestAssertLeaderAsksBeforeActingFromABackup.
func TestCtrRoleGuards(t *testing.T) {
	ha := sampleEnv
	standalone := writeCtrStandaloneEnv(t)
	cases := []struct {
		name    string
		env     string
		args    []string
		wantErr string // "" -> expect nil (self-skip path)
	}{
		{"assert-leader on monitor", ha, []string{"broker", "perform", "assert-leader", "--pod", "monitor", "--platform", "docker"}, "invalid operation on the monitor node"},
		{"redundancy-test on monitor", ha, []string{"broker", "perform", "redundancy-test", "--pod", "monitor", "--platform", "docker"}, "this host is the monitor node"},
		{"redundancy-test on backup", ha, []string{"broker", "perform", "redundancy-test", "--pod", "backup", "--platform", "podman"}, "this host is the backup node"},
		{"redundancy-test unknown host", ha, []string{"broker", "perform", "redundancy-test", "--platform", "docker"}, "cannot determine node role"},
		{"assert-leader bad role", ha, []string{"broker", "perform", "assert-leader", "--pod", "bogus", "--platform", "docker"}, "invalid node role"},
		{"assert-leader standalone skip", standalone, []string{"broker", "perform", "assert-leader", "--platform", "docker"}, ""},
		{"redundancy-test standalone skip", standalone, []string{"broker", "perform", "redundancy-test", "--platform", "podman"}, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := runCtr(t, tc.env, tc.args...)
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("%s err = %v, want nil (self-skip path)", tc.name, err)
				}
				return
			}
			if err == nil {
				t.Fatalf("%s err = nil, want an error containing %q", tc.name, tc.wantErr)
			}
			if !strings.Contains(err.Error(), tc.wantErr) {
				t.Errorf("%s err = %q, want it to contain %q", tc.name, err.Error(), tc.wantErr)
			}
		})
	}
}

// TestCtrConfigDryRun covers the post-deploy config steps that run cleanly on a
// container-standalone env over the echo seam: the VPN/user hardening and
// cli-script echo their exec commands, while the cert/key-gated steps self-skip
// (none configured). assert-leader is excluded -- it is HA-only and covered by
// TestCtrRoleGuards and the assert-leader tests. None of these steps polls.
func TestCtrConfigDryRun(t *testing.T) {
	path := writeCtrStandaloneEnv(t)
	writeCLIScript(t, path, "setup.cli") // the only folder cli-script reads from
	cases := []struct {
		name string
		args []string
	}{
		// The disable/remove directions now confirm like every other disruptive
		// `broker configure` leaf, so --no-prompt is what keeps these dry runs
		// actually reaching the handler instead of a silent decline.
		{"config disable default-vpn", []string{"broker", "configure", "default-vpn", "--no-prompt", "--platform", "docker"}},
		{"config disable default-users", []string{"broker", "configure", "default-users", "--no-prompt", "--platform", "docker"}},
		{"config apply domain-certs (skip)", []string{"broker", "configure", "domain-certs", "--platform", "docker"}},
		{"perform cli-script runs a script", []string{"broker", "perform", "cli-script", "setup.cli", "--platform", "docker"}},
		{"config delete domain-certs (skip)", []string{"broker", "configure", "domain-certs", "--remove", "--no-prompt", "--platform", "docker"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := runCtr(t, path, tc.args...); err != nil {
				t.Fatalf("%s (container-standalone) err = %v, want nil", tc.name, err)
			}
		})
	}
}

// TestCtrErrorPaths covers the actionable failures of the container config/check
// steps on a container-standalone env over the echo seam: the cert step demands
// configuration that is absent, and a login over the echo runner cannot succeed
// against a non-existent broker. None polls.
//
// product-keys is deliberately NOT here: with nothing configured it skips, the same
// way domain-certs does (TestProductKeysWithNothingConfiguredSkips).
func TestCtrErrorPaths(t *testing.T) {
	path := writeCtrStandaloneEnv(t)
	cases := []struct {
		name    string
		args    []string
		wantErr string
	}{
		{"config apply server-cert (no tls)", []string{"broker", "configure", "server-certs", "--platform", "docker"}, "must both be set"},
		{"check semp-login (echo runner)", []string{"broker", "perform", "semp-login-check", "--platform", "docker"}, "SEMP login failed"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := runCtr(t, path, tc.args...)
			if err == nil {
				t.Fatalf("%s err = nil, want an error containing %q", tc.name, tc.wantErr)
			}
			if !strings.Contains(err.Error(), tc.wantErr) {
				t.Errorf("%s err = %q, want it to contain %q", tc.name, err.Error(), tc.wantErr)
			}
		})
	}
}

// TestCtrDiagnosticsDryRun is isolated because Diagnostics does an
// os.MkdirAll(diagDir) side-effect; t.Chdir(t.TempDir()) keeps the created dir out
// of the package directory. The container-standalone env's path is absolute, so it
// survives the chdir. Over the echo seam it echoes the node-local gather/download
// sequence without polling.
func TestCtrDiagnosticsDryRun(t *testing.T) {
	path := writeCtrStandaloneEnv(t)
	t.Chdir(t.TempDir())
	out, err := runCtr(t, path, "broker", "perform", "gather-diagnostics", "--platform", "docker")
	if err != nil {
		t.Fatalf("diagnostics err = %v, want nil", err)
	}
	if !strings.Contains(out, "+ docker") {
		t.Errorf("diagnostics stdout = %q, want a '+ docker ...' echo", out)
	}
}

// TestCtrRoleArgCount pins that the role-taking commands reject a second
// positional (cobra.MaximumNArgs(1)). Arg validation runs before PreRunE, so no
// env is loaded.
func TestCtrRoleArgCount(t *testing.T) {
	cases := [][]string{
		{"broker", "perform", "assert-leader", "primary", "extra", "--platform", "docker"},
		{"broker", "perform", "redundancy-test", "primary", "extra", "--platform", "docker"},
	}
	for _, args := range cases {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			if _, err := runCtr(t, sampleEnv, args...); err == nil {
				t.Fatalf("%q err = nil, want a too-many-args error", args)
			}
		})
	}
}

// TestCtrRoleHelp confirms the role-taking commands expose --help (which
// short-circuits before PreRunE, so no env is needed). runRoot discards
// cobra's help output, so the assertion is purely that Execute returns no error.
func TestCtrRoleHelp(t *testing.T) {
	cases := [][]string{
		{"broker", "perform", "assert-leader", "--help", "--platform", "docker"},
		{"broker", "perform", "redundancy-test", "--help", "--platform", "podman"},
	}
	for _, args := range cases {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			if _, err := runRoot(t, args); err != nil {
				t.Errorf("help %q err = %v, want nil", args, err)
			}
		})
	}
}

// TestK8sWiredDryRun drives every k8s command that is safe to run against the HA
// sample env over the echo seam: each reaches its real handler and returns no
// error. wantEcho commands shell out to kubectl (so a `+ kubectl ...` line lands
// on stdout); the skip-path commands (no configured labels / domain certs) return
// cleanly without touching the runner. Steps that need a live cluster to make
// sense on the HA sample (assert-leader -> a Local Active primary, redundancy-test
// -> failover, server-cert/secrets -> absent cert files) are exercised in the
// standalone, assert-leader and error tests instead, and cli-script, which needs a
// real file in broker.cliScriptsDir (the sample's env/cli does not exist), in
// TestCLICommand and TestScriptCommandsUploadFromTheScriptsDir.
func TestK8sWiredDryRun(t *testing.T) {
	cases := []struct {
		name     string
		args     []string
		wantEcho bool
	}{
		{"check deploy", []string{"validate"}, true},
		{"status broker", []string{"broker", "status"}, true},
		{"status broker --all", []string{"broker", "status", "--all"}, true},
		{"status broker --detail", []string{"broker", "status", "--detail"}, true},
		{"logs broker", []string{"broker", "logs"}, true},
		{"cli", []string{"broker", "cli"}, true},
		{"shell", []string{"broker", "shell"}, true},
		{"start broker", []string{"broker", "start"}, true},
		{"stop broker", []string{"broker", "stop"}, true},
		// restart deletes pods, so it takes the same --no-prompt gate remove does.
		{"restart broker (all)", []string{"broker", "restart", "--no-prompt"}, true},
		{"restart broker backup", []string{"broker", "restart", "--pod", "backup", "--no-prompt"}, true},
		// roleWord's remaining two cases (backup is covered above): a swapped case
		// would misname which pod the prompt is about to bounce, so both must
		// actually be reached, not assumed from backup's.
		{"restart broker monitor", []string{"broker", "restart", "--pod", "monitor", "--no-prompt"}, true},
		{"restart broker primary explicit", []string{"broker", "restart", "--pod", "primary", "--no-prompt"}, true},
		{"deploy broker", []string{"broker", "deploy"}, true},
		{"deploy operator", []string{"operator", "deploy"}, true},
		{"restart operator", []string{"operator", "restart"}, true},
		{"status operator", []string{"operator", "status"}, true},
		{"status operator --detail", []string{"operator", "status", "--detail"}, true},
		{"logs operator", []string{"operator", "logs"}, true},
		// disable/remove confirm like every other disruptive `broker configure` leaf, so
		// --no-prompt is what keeps these reaching the handler instead of declining.
		{"config disable default-vpn", []string{"broker", "configure", "default-vpn", "--no-prompt"}, true},
		{"config disable default-users", []string{"broker", "configure", "default-users", "--no-prompt"}, true},
		{"config apply domain-certs", []string{"broker", "configure", "domain-certs"}, false}, // none configured
		{"copy from", []string{"broker", "copy", "from", "somefile", "--pod", "p"}, true},
		{"copy into", []string{"broker", "copy", "into", "somefile", "--pod", "p"}, true},
		{"config delete domain-certs", []string{"broker", "configure", "domain-certs", "--remove", "--no-prompt"}, false}, // none configured
		// Both removes carry --no-prompt so no confirm helper reads os.Stdin. There is one
		// remove per noun now: the secrets and namespace steps are folded into `broker remove`,
		// which deletes what this env file owns and then asks about the namespace only if
		// nothing else is left in it.
		{"remove broker", []string{"broker", "remove", "--no-prompt"}, true},
		{"remove operator", []string{"operator", "remove", "--no-prompt"}, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			args := append([]string{}, tc.args...)
			args = append(args, "--platform", "kubernetes")
			out, err := runRootWith(t, withEnv(args...), sessionConfigure(tc.args))
			if err != nil {
				t.Fatalf("%s err = %v, want nil", tc.name, err)
			}
			if tc.wantEcho && !strings.Contains(out, "+ kubectl") {
				t.Errorf("%s stdout = %q, want a '+ kubectl ...' echo", tc.name, out)
			}
			if !tc.wantEcho && strings.Contains(out, "+ kubectl") {
				t.Errorf("%s stdout = %q, want no kubectl echo (skip path)", tc.name, out)
			}
		})
	}
}

// TestK8sStandaloneDryRun covers the commands whose behavior branches on redundancy:
// on a standalone env the HA-only steps self-skip (assert-leader / redundancy-test)
// and the secret-bearing prepare steps have no TLS to guard, so config/prepare/deploy
// all run clean over the echo seam.
func TestK8sStandaloneDryRun(t *testing.T) {
	path := writeStandaloneEnv(t)
	cases := []struct {
		name     string
		args     []string
		wantEcho bool
	}{
		{"assert-leader (skipped)", []string{"broker", "perform", "assert-leader", "--platform", "kubernetes"}, false},
		{"redundancy-test (skipped)", []string{"broker", "perform", "redundancy-test", "--platform", "kubernetes"}, false},
		{"deploy", []string{"broker", "deploy", "--platform", "kubernetes"}, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out, err := runStandalone(t, path, tc.args...)
			if err != nil {
				t.Fatalf("%s (standalone) err = %v, want nil", tc.name, err)
			}
			if tc.wantEcho && !strings.Contains(out, "+ kubectl") {
				t.Errorf("%s (standalone) stdout = %q, want a '+ kubectl ...' echo", tc.name, out)
			}
			if !tc.wantEcho && strings.Contains(out, "+ kubectl") {
				t.Errorf("%s (standalone) stdout = %q, want no kubectl echo (skip path)", tc.name, out)
			}
		})
	}
}

// TestDeployAllDoesNotApplyOperator pins the deliberate behavior change from the
// old `up`: the operator is cluster-scoped and shared between brokers, so
// `broker deploy` must not install it -- only `operator deploy` does. The operator is
// cluster-scoped, so a broker deploy reaching for it would have one env file silently
// re-applying a controller that other namespaces depend on.
func TestDeployBrokerDoesNotApplyOperator(t *testing.T) {
	path := writeStandaloneEnv(t)
	out, err := runStandalone(t, path, "broker", "deploy", "--platform", "kubernetes")
	if err != nil {
		t.Fatalf("broker deploy err = %v, want nil", err)
	}
	// The marker is the CRD permission probe OperatorApply issues before anything
	// else. The operator's DEPLOYMENT NAME is not usable here: `check deploy` reads
	// it back to report whether the operator is installed, so it appears in the
	// echo of a run that installed nothing.
	if strings.Contains(out, "customresourcedefinitions") {
		t.Errorf("deploy all applied the operator bundle:\n%s", out)
	}
}

// TestCheckDeployWarnsWhenOperatorAbsent covers the operator-install verdict inside
// the check report: `check deploy` is read-only, so a missing operator is a [warn]
// row rather than a failure of the check itself -- a cluster where the operator
// is not installed YET is a reasonable thing to be checking, and installing it is
// the next command. The row stands in for the operator install `deploy all` no
// longer performs.
//
// It cannot go through the echo seam: under Echo the report skips every cluster
// check. This drives opK8sValidate directly with the opFake instead, whose empty
// answer to `get deployment --all-namespaces` is a cluster with no operator, and
// cans the StorageClass answers the check needs to get that far. The verdict is
// read off that one Deployment list: it makes no `get crd` read of its own.
func TestCheckDeployWarnsWhenOperatorAbsent(t *testing.T) {
	cfg := loadDirect(t, "redundancy:\n  enabled: false\n"+
		"image:\n  name: solace-pubsub-standard\n  tag: \"10.10.1.128\"\n"+
		"semp:\n  adminPass: "+smokeAdminPass+"\n"+
		"kubernetes:\n  name: dev-broker\n  namespace: solace\n"+
		"  storage:\n    class: standard\n    msgNodeSize: 30Gi\n", config.K8s)

	rr := opFake(ops{
		output: func(c opCall) []byte {
			// The StorageClass probe reads one custom column at a time; answer both
			// with the values CheckStorageClass demands so it passes and the run
			// reaches the operator probe under test.
			for _, a := range c.args {
				if strings.Contains(a, "volumeBindingMode") {
					return []byte("WaitForFirstConsumer\n")
				}
				if strings.Contains(a, "allowVolumeExpansion") {
					return []byte("true\n")
				}
			}
			return nil
		},
	})
	a := &App{Cfg: cfg, Platform: config.K8s, Runner: rr}

	// The report goes to stdout (it is report content); only the narration is on
	// stderr, so the row is captured here rather than in errOut.
	var err error
	out := captureStdout(t, func() { err = opK8sValidate(a) })
	if err != nil {
		t.Fatalf("check deploy err = %v, want nil: a missing operator warns, it does not fail the check", err)
	}
	if !strings.Contains(out, "[warn] operator install") || !strings.Contains(out, "required -- no operator is installed") {
		t.Errorf("check deploy report = %q, want a WARN verdict saying an operator install is required", out)
	}
	if !strings.Contains(out, "`solace-util operator deploy` installs it") {
		t.Errorf("the verdict should name the command that installs it:\n%s", out)
	}
	if hasCall(rr, "crd") {
		t.Errorf("the verdict reads the operator Deployment, never the CRD:\n%s", dumpCalls(rr))
	}
}

// TestStartStopRestartBroker covers the day-2 start/stop/restart verbs on both
// platform families: Kubernetes scales the statefulset(s), containers start/stop
// the container in place.
func TestStartStopRestartBroker(t *testing.T) {
	t.Run("kubernetes", func(t *testing.T) {
		for _, args := range [][]string{{"broker", "start"}, {"broker", "stop"}} {
			out, err := runRootWith(t, append(withEnv(args...), "--platform", "kubernetes"), echoRunner)
			if err != nil {
				t.Fatalf("%v err = %v, want nil", args, err)
			}
			if !strings.Contains(out, "+ kubectl") {
				t.Errorf("%v stdout = %q, want a kubectl echo", args, out)
			}
		}
		out, err := runRootWith(t, append(withEnv("broker", "restart", "--no-prompt"), "--platform", "kubernetes"), echoRunner)
		if err != nil {
			t.Fatalf("restart broker err = %v, want nil", err)
		}
		if !strings.Contains(out, "+ kubectl") {
			t.Errorf("restart broker stdout = %q, want a kubectl echo", out)
		}
	})
	t.Run("docker", func(t *testing.T) {
		path := writeCtrStandaloneEnv(t)
		for _, args := range [][]string{{"broker", "start"}, {"broker", "stop"}, {"broker", "restart", "--no-prompt"}} {
			full := append(append([]string{}, args...), "--env", path, "--platform", "docker")
			out, err := runRootWith(t, full, echoRunner)
			if err != nil {
				t.Fatalf("%v err = %v, want nil", args, err)
			}
			if !strings.Contains(out, "+ docker") {
				t.Errorf("%v stdout = %q, want a docker echo", args, out)
			}
		}
	})
}

// TestCLICommand covers the two ways into the broker's CLI: `broker cli` opens an
// interactive session, and `broker perform cli-script` uploads and runs a script
// instead -- one command each, where they used to be one command distinguished by a
// retired --input flag.
func TestCLICommand(t *testing.T) {
	t.Run("bare cli opens a session", func(t *testing.T) {
		out, err := runRootWith(t, append(withEnv("broker", "cli"), "--platform", "kubernetes"), echoTerminal)
		if err != nil {
			t.Fatalf("cli err = %v, want nil", err)
		}
		if !strings.Contains(out, "+ kubectl") {
			t.Errorf("cli stdout = %q, want a kubectl exec echo", out)
		}
	})
	// The script runs from broker.cliScriptsDir, which for the repo's env/sample.yaml is a
	// env/cli that does not exist -- so these two run against a temp env holding the file.
	t.Run("cli-script runs a script from the scripts folder", func(t *testing.T) {
		env := writeStandaloneEnv(t)
		writeCLIScript(t, env, "setup.cli")
		out, err := runStandalone(t, env, "broker", "perform", "cli-script", "setup.cli")
		if err != nil {
			t.Fatalf("perform cli-script err = %v, want nil", err)
		}
		if !strings.Contains(out, "+ kubectl") {
			t.Errorf("perform cli-script stdout = %q, want a kubectl exec echo", out)
		}
	})
	// H2 regression, now split across two commands. `cli` used to read [role] and --input
	// through two disconnected branches, so "cli backup --input maint.cli" silently ran the
	// script on the PRIMARY pod: the positional was ignored once --input was set, and --pod
	// was unset. Running a script is its own command now, which removes the branch that
	// caused it -- but the property still has to hold, because both commands resolve their
	// target through the same podRole. writeStandaloneEnv names the broker "dev-broker", as
	// env/sample.yaml does, so its pods are dev-broker-pubsubplus-<p|b|m>-0.
	t.Run("cli-script --pod targets the named pod, not the primary", func(t *testing.T) {
		env := writeStandaloneEnv(t)
		writeCLIScript(t, env, "setup.cli")
		out, err := runStandalone(t, env, "broker", "perform", "cli-script", "setup.cli", "--pod", "backup")
		if err != nil {
			t.Fatalf("perform cli-script --pod backup err = %v, want nil", err)
		}
		if !strings.Contains(out, "dev-broker-pubsubplus-b-0") {
			t.Errorf("perform cli-script --pod backup stdout = %q, want the exec targeting the backup pod", out)
		}
		if strings.Contains(out, "dev-broker-pubsubplus-p-0") {
			t.Errorf("perform cli-script --pod backup stdout = %q, want no primary-pod exec", out)
		}
	})
	t.Run("bare --pod opens the session against the named pod", func(t *testing.T) {
		out, err := runRootWith(t, append(withEnv("broker", "cli", "--pod", "backup"), "--platform", "kubernetes"), echoTerminal)
		if err != nil {
			t.Fatalf("cli --pod backup err = %v, want nil", err)
		}
		if !strings.Contains(out, "dev-broker-pubsubplus-b-0") {
			t.Errorf("cli --pod backup stdout = %q, want the session opened against the backup pod", out)
		}
		if strings.Contains(out, "dev-broker-pubsubplus-p-0") {
			t.Errorf("cli --pod backup stdout = %q, want no primary-pod session", out)
		}
	})
}

// TestResolveScriptPath pins the one rule behind both script commands, called directly:
// the operand is a bare file name in broker.cliScriptsDir and nothing else. Every refusal
// is a usage error naming the command it came from, and the working directory is never
// searched -- not for a bare name, and not when the folder is unset.
func TestResolveScriptPath(t *testing.T) {
	dir := t.TempDir()
	setupPath := filepath.Join(dir, "setup.cli")
	for _, f := range []string{setupPath, filepath.Join(dir, "my script.cli")} {
		if err := os.WriteFile(f, []byte("home\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(filepath.Join(dir, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	appFor := func(dir string) *App { return &App{Cfg: &config.Config{Broker: config.Broker{CLIScriptsDir: dir}}} }
	verbs := []string{"cli-script", "shell-script"}

	for _, verb := range verbs {
		var got string
		var err error
		stderr := captureStderr(t, func() { got, err = resolveScriptPath(appFor(dir), "setup.cli", verb) })
		if err != nil || got != setupPath {
			t.Errorf("%s: resolveScriptPath(setup.cli) = %q, %v; want %q", verb, got, err, setupPath)
		}
		if !strings.Contains(stderr, "script: "+setupPath) {
			t.Errorf("%s: stderr = %q, want the file it found announced", verb, stderr)
		}
	}

	cases := []struct {
		name, dir, file, want string
		notExist              bool
	}{
		{"empty", dir, "", "file name is required", false},
		{"dot slash", dir, "./setup.cli", "not a path", false},
		{"subfolder", dir, "sub/setup.cli", "not a path", false},
		{"parent", dir, "../setup.cli", "not a path", false},
		{"absolute path of a file the folder holds", dir, setupPath, "not a path", false},
		{"windows separator", dir, `.\setup.cli`, "not a path", false},
		{"windows drive path", dir, `C:\setup.cli`, "not a path", false},
		{"a name the folder lacks", dir, "missing.cli", `"missing.cli" is not in broker.cliScriptsDir`, true},
		{"a folder that does not exist", filepath.Join(dir, "no-such-folder"), "setup.cli", "does not exist -- create it", true},
		{"dot", dir, ".", "not a regular file", false},
		{"dot dot", dir, "..", "not a regular file", false},
		{"a folder", dir, "sub", "not a regular file", false},
		{"a name the broker would refuse", dir, "my script.cli", "invalid", false},
		{"stat fails for another reason", dir, "bad\x00name", "cannot use", false},
		{"no folder at all", "", "setup.cli", "broker.cliScriptsDir is empty", false},
	}
	for _, verb := range verbs {
		for _, tc := range cases {
			t.Run(verb+"/"+tc.name, func(t *testing.T) {
				_, err := resolveScriptPath(appFor(tc.dir), tc.file, verb)
				if err == nil || exitcode.Code(err) != exitcode.Usage {
					t.Fatalf("err = %v (exit %d), want a usage refusal", err, exitcode.Code(err))
				}
				if !strings.Contains(err.Error(), tc.want) || !strings.Contains(err.Error(), "broker perform "+verb) {
					t.Errorf("err = %q, want it to contain %q and the command's own name", err, tc.want)
				}
				if got := errors.Is(err, os.ErrNotExist); got != tc.notExist {
					t.Errorf("errors.Is(err, os.ErrNotExist) = %v, want %v", got, tc.notExist)
				}
			})
		}
	}

	t.Run("the working directory is never searched", func(t *testing.T) {
		cwd := t.TempDir()
		if err := os.WriteFile(filepath.Join(cwd, "here.cli"), []byte("home\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		t.Chdir(cwd)
		for _, a := range []*App{appFor(dir), appFor("")} {
			for _, file := range []string{"here.cli", "./here.cli"} {
				if got, err := resolveScriptPath(a, file, "cli-script"); err == nil {
					t.Errorf("resolveScriptPath(%q) with broker.cliScriptsDir %q = %q, want a refusal: the file is "+
						"in the working directory, not the scripts folder", file, a.Cfg.Broker.CLIScriptsDir, got)
				}
			}
		}
	})
}

// TestScriptCommandsUploadFromTheScriptsDir drives both script commands through cobra on a
// Kubernetes pod and a container host, over the echo seam, and pins the exact file that
// reaches `cp`: the one in broker.cliScriptsDir. It is also the first test to run
// shell-script end to end on any platform.
func TestScriptCommandsUploadFromTheScriptsDir(t *testing.T) {
	const p0, b0 = "dev-broker-pubsubplus-p-0", "dev-broker-pubsubplus-b-0"
	k8sCP := func(pod string) func(string) string {
		return func(local string) string {
			return "+ " + runner.Quote("kubectl", "cp", "-n", "solace", local) + " " + pod + ":"
		}
	}
	dockerCP := func(local string) string { return "+ " + runner.Quote("docker", "cp", local) + " solace:" }
	cases := []struct {
		name, verb, file string
		env              func(*testing.T) string
		args             []string
		cp               func(string) string
		exec, notWant    string
	}{
		{"kubernetes cli-script", "cli-script", "setup.cli", writeStandaloneEnv, nil, k8sCP(p0), p0 + " -n solace -- sh -c", ""},
		{"kubernetes cli-script --pod backup", "cli-script", "setup.cli", writeStandaloneEnv,
			[]string{"--pod", "backup"}, k8sCP(b0), b0 + " -n solace -- sh -c", p0},
		{"kubernetes shell-script", "shell-script", "run.sh", writeStandaloneEnv, nil, k8sCP(p0),
			p0 + " -n solace -- bash /usr/sw/jail/.run.sh", ""},
		{"docker cli-script", "cli-script", "setup.cli", writeCtrStandaloneEnv,
			[]string{"--platform", "docker"}, dockerCP, "docker exec solace sh -c", ""},
		{"docker shell-script", "shell-script", "run.sh", writeCtrStandaloneEnv,
			[]string{"--platform", "docker"}, dockerCP, "docker exec solace bash /usr/sw/jail/.run.sh", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			env := tc.env(t)
			local := writeCLIScript(t, env, tc.file)
			args := append([]string{"broker", "perform", tc.verb, tc.file}, tc.args...)
			out, err := runStandalone(t, env, args...)
			if err != nil {
				t.Fatalf("%v err = %v, want nil", args, err)
			}
			if !strings.Contains(out, tc.cp(local)) {
				t.Errorf("stdout = %q, want the upload of %s: %q", out, local, tc.cp(local))
			}
			if !strings.Contains(out, tc.exec) {
				t.Errorf("stdout = %q, want the run to follow: %q", out, tc.exec)
			}
			if tc.notWant != "" && strings.Contains(out, tc.notWant) {
				t.Errorf("stdout = %q, want nothing aimed at %s", out, tc.notWant)
			}
		})
	}
}

// TestScriptCommandsRefuseBeforeAnythingRuns: every way of naming a script that is not a
// file in broker.cliScriptsDir is refused through the real command -- a usage error, exit
// 2 -- before anything reaches the runner (stdout stays empty under Echo). That includes a
// file that exists only in the working directory, and ./name of a file the folder really
// holds: the folder is the only place looked in, and only by name.
func TestScriptCommandsRefuseBeforeAnythingRuns(t *testing.T) {
	type refusal struct {
		name, file, want string
		extra            []string
	}
	targets := []struct {
		name string
		env  func(*testing.T) string
		args []string
		k8s  bool
	}{
		{"kubernetes", writeStandaloneEnv, nil, true},
		{"docker", writeCtrStandaloneEnv, []string{"--platform", "docker"}, false},
	}
	for _, tg := range targets {
		for _, verb := range []string{"cli-script", "shell-script"} {
			t.Run(tg.name+"/"+verb, func(t *testing.T) {
				env := tg.env(t)
				present := writeCLIScript(t, env, "present.cli")
				folder := filepath.Dir(present)
				cwd := t.TempDir()
				if err := os.WriteFile(filepath.Join(cwd, "here.cli"), []byte("home\n"), 0o644); err != nil {
					t.Fatal(err)
				}
				t.Chdir(cwd) // env is an absolute path, so it survives the move
				cases := []refusal{
					{"a path", "sub/dir/x.cli", "not a path", nil},
					{"dot slash on a file the folder holds", "./present.cli", "not a path", nil},
					{"windows separator", `.\present.cli`, "not a path", nil},
					{"the absolute path of a file the folder holds", present, "not a path", nil},
					{"a name only the working directory holds", "here.cli",
						`"here.cli" is not in broker.cliScriptsDir (` + folder + ")", nil},
					{"a name the folder lacks", "missing.cli", `"missing.cli" is not in broker.cliScriptsDir`, nil},
					{"an empty name", "", "file name is required", nil},
				}
				if tg.k8s {
					// --pod picks a pod only on Kubernetes; elsewhere the flag is refused earlier.
					cases = append(cases, refusal{"an unknown --pod", "present.cli", "invalid node role", []string{"--pod", "bogus"}})
				}
				for _, tc := range cases {
					t.Run(tc.name, func(t *testing.T) {
						args := append([]string{"broker", "perform", verb, tc.file}, tc.extra...)
						args = append(append(args, tg.args...), "--env", env)
						out, err := runRootWith(t, args, echoRunner)
						if err == nil || exitcode.Code(err) != exitcode.Usage {
							t.Fatalf("err = %v (exit %d), want a usage refusal (exit %d)", err, exitcode.Code(err), exitcode.Usage)
						}
						if !strings.Contains(err.Error(), tc.want) {
							t.Errorf("err = %q, want it to contain %q", err, tc.want)
						}
						if out != "" {
							t.Errorf("a refused script reached the runner: stdout = %q", out)
						}
					})
				}
			})
		}
	}
}

// TestStatusBrokerFlags covers how --all and --detail compose on `status broker`:
// they widen the report along independent axes (every broker in the cluster vs.
// this env file's one; the static description vs. the running summary) rather
// than one replacing the other.
func TestStatusBrokerFlags(t *testing.T) {
	t.Run("kubernetes --all lists every broker", func(t *testing.T) {
		out, err := runRootWith(t, append(withEnv("broker", "status", "--all"), "--platform", "kubernetes"), echoRunner)
		if err != nil {
			t.Fatalf("status broker --all err = %v, want nil", err)
		}
		if !strings.Contains(out, "+ kubectl") {
			t.Errorf("status broker --all stdout = %q, want a kubectl echo", out)
		}
	})
	t.Run("kubernetes --detail adds the static description", func(t *testing.T) {
		out, err := runRootWith(t, append(withEnv("broker", "status", "--detail"), "--platform", "kubernetes"), echoRunner)
		if err != nil {
			t.Fatalf("status broker --detail err = %v, want nil", err)
		}
		if !strings.Contains(out, "+ kubectl") {
			t.Errorf("status broker --detail stdout = %q, want a kubectl echo", out)
		}
	})
	t.Run("container --detail adds the inspection", func(t *testing.T) {
		path := writeCtrStandaloneEnv(t)
		out, err := runRootWith(t, []string{"broker", "status", "--detail", "--env", path, "--platform", "docker"}, echoRunner)
		if err != nil {
			t.Fatalf("status broker --detail (docker) err = %v, want nil", err)
		}
		if !strings.Contains(out, "+ docker") {
			t.Errorf("status broker --detail (docker) stdout = %q, want a docker echo", out)
		}
	})
}

// TestRemoveBrokerLayerContract covers the retained-layer contract on `remove
// broker`: persistent data is kept unless asked for by name, and --no-prompt alone
// (which only answers the delete-the-broker question) must not also answer the
// delete-the-data question.
func TestRemoveBrokerLayerContract(t *testing.T) {
	path := writeStandaloneEnv(t)
	run := func(configure func(*App), args ...string) string {
		t.Helper()
		full := append(append([]string{}, args...), "--env", path, "--platform", "kubernetes")
		return captureStderr(t, func() {
			_, err := runRootWith(t, full, configure)
			if err != nil {
				t.Fatalf("%v err = %v, want nil", args, err)
			}
		})
	}
	t.Run("--no-prompt keeps data", func(t *testing.T) {
		errOut := run(echoRunner, "broker", "remove", "--no-prompt")
		if !strings.Contains(errOut, "PVCs kept") {
			t.Errorf("remove broker --no-prompt stderr = %q, want data kept", errOut)
		}
	})
	t.Run("--delete-data deletes it", func(t *testing.T) {
		errOut := run(echoRunner, "broker", "remove", "--no-prompt", "--delete-data")
		if !strings.Contains(errOut, "PVCs deleted") {
			t.Errorf("remove broker --delete-data stderr = %q, want data deleted", errOut)
		}
	})
	t.Run("non-interactive keeps data", func(t *testing.T) {
		errOut := run(func(a *App) {
			a.Interactive = func() bool { return false }
			echoRunner(a)
		}, "broker", "remove", "--no-prompt")
		if !strings.Contains(errOut, "PVCs kept") {
			t.Errorf("remove broker --no-prompt stderr = %q, want data kept by default", errOut)
		}
	})
}

// TestRemoveOperatorLayerContract mirrors TestRemoveBrokerLayerContract for the
// operator's CRDs: kept by default (their removal cascades to every broker in the
// cluster), deleted only when named.
func TestRemoveOperatorLayerContract(t *testing.T) {
	path := writeStandaloneEnv(t)
	run := func(args ...string) string {
		t.Helper()
		full := append(append([]string{}, args...), "--env", path, "--platform", "kubernetes")
		return captureStderr(t, func() {
			_, err := runRootWith(t, full, echoRunner)
			if err != nil {
				t.Fatalf("%v err = %v, want nil", args, err)
			}
		})
	}
	t.Run("kept by default", func(t *testing.T) {
		errOut := run("operator", "remove", "--no-prompt")
		if !strings.Contains(errOut, "CRDs kept") {
			t.Errorf("remove operator stderr = %q, want CRDs kept", errOut)
		}
	})
	t.Run("--delete-crd deletes them", func(t *testing.T) {
		errOut := run("operator", "remove", "--no-prompt", "--delete-crd")
		if !strings.Contains(errOut, "CRDs deleted") {
			t.Errorf("remove operator --delete-crd stderr = %q, want CRDs deleted", errOut)
		}
	})
}

// TestRemoveFlagsCompose pins that the two flags answer DIFFERENT questions and so
// must combine rather than conflict: --delete-data says what to do with the data,
// --no-prompt says not to ask about any of it, and a fully unattended removal that
// also drops the data needs both. They were briefly mutually exclusive, which made
// exactly that case impossible to express.
func TestRemoveFlagsCompose(t *testing.T) {
	path := writeStandaloneEnv(t)
	errOut := captureStderr(t, func() {
		_, err := runRootWith(t, []string{"broker", "remove", "--delete-data", "--no-prompt",
			"--env", path, "--platform", "kubernetes"}, func(a *App) {
			a.Interactive = func() bool { return false }
			echoRunner(a)
		})
		if err != nil {
			t.Fatalf("remove broker --delete-data --no-prompt err = %v, want nil", err)
		}
	})
	if !strings.Contains(errOut, "PVCs deleted") {
		t.Errorf("stderr = %q, want the data deleted with nothing asked", errOut)
	}
}

// TestConfirmLayerMatrix pins the whole removal-confirmation contract, which INVERTED
// with the command tree.
//
// It used to be: --delete-data deletes without asking, --no-prompt keeps without asking.
// The layer flag was the destructive one and --no-prompt was always safe.
//
// It is now: the layer flag RAISES a confirmation rather than answering one. Without it
// the layer is kept and nothing is asked; with it you are asked, and --no-prompt is what
// answers yes. So a fully unattended wipe is `--delete-data --no-prompt`, and the two
// flags still compose rather than conflict -- but --no-prompt alone no longer guarantees
// the layer survives, because it now answers every question that IS raised.
//
// All four cells are here because the dangerous one is only dangerous in combination, and
// a matrix with a hole in it is how the wrong cell ships.
func TestConfirmLayerMatrix(t *testing.T) {
	yes := func() bool { return true }
	no := func() bool { return false }
	for _, tc := range []struct {
		name    string
		app     *App
		want    bool
		wantErr string
	}{
		{"no layer flag -> kept, nothing asked",
			&App{Interactive: yes}, false, ""},
		{"no layer flag + --no-prompt -> still kept",
			&App{noPrompt: true, Interactive: yes}, false, ""},
		{"--delete-data + --no-prompt -> deleted unattended",
			&App{deleteLayer: true, noPrompt: true, Interactive: no}, true, ""},
		{"--delete-data, interactive, exact yes -> deleted",
			&App{deleteLayer: true, Interactive: yes, PromptIn: strings.NewReader("yes\n")}, true, ""},
		{"--delete-data, interactive, anything else -> kept",
			&App{deleteLayer: true, Interactive: yes, PromptIn: strings.NewReader("y\n")}, false, ""},
		{"--delete-data, no terminal, no --no-prompt -> error naming the flag",
			&App{deleteLayer: true, Interactive: no}, false, "pass --no-prompt instead"},
		{"--delete-data, end of input at a terminal -> error before anything is deleted",
			&App{deleteLayer: true, Interactive: yes, PromptIn: strings.NewReader("")}, false, "reading input: EOF"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var got bool
			var err error
			_ = captureStderr(t, func() { got, err = confirmLayer(tc.app, layerData) })
			if got != tc.want {
				t.Errorf("confirmLayer = %v, want %v", got, tc.want)
			}
			if tc.wantErr == "" && err != nil {
				t.Errorf("confirmLayer err = %v, want nil", err)
			}
			if tc.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tc.wantErr)) {
				t.Errorf("confirmLayer err = %v, want it to carry %q -- failing silently leaves the "+
					"operator thinking the data went", err, tc.wantErr)
			}
		})
	}
}

// TestConfirmDeleteShortcut covers the other half: --no-prompt confirms the REMOVAL
// itself, which is the question every destructive command asks before it does anything.
// That meaning did not change.
func TestConfirmDeleteShortcut(t *testing.T) {
	if ok, err := confirmDelete(&App{noPrompt: true}, "broker x"); err != nil || !ok {
		t.Errorf("confirmDelete with --no-prompt = (%v, %v), want (true, nil)", ok, err)
	}
}

// TestConfirmNonTTY covers the unattended branches. Stdin is a pipe whose write end is
// CLOSED, which the default terminal test (confirm.StdinIsTerminal) reports as not a
// terminal -- what an unattended run looks like. confirmDelete and confirmLayer both fail
// at once with an error naming --no-prompt, and neither reads the pipe.
func TestConfirmNonTTY(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe: %v", err)
	}
	w.Close()
	defer r.Close()
	old := os.Stdin
	os.Stdin = r
	defer func() { os.Stdin = old }()

	var deleted bool
	var derr error
	_ = captureStderr(t, func() { deleted, derr = confirmDelete(&App{}, "broker x") })
	if deleted {
		t.Error("confirmDelete non-TTY without --no-prompt = true, want false")
	}
	if derr == nil || !strings.Contains(derr.Error(), "pass --no-prompt instead") {
		t.Errorf("confirmDelete non-TTY err = %v, want one naming --no-prompt", derr)
	}
	var purge bool
	var lerr error
	_ = captureStderr(t, func() { purge, lerr = confirmLayer(&App{deleteLayer: true}, layerData) })
	if purge {
		t.Error("confirmLayer non-TTY = true, want false (kept)")
	}
	if lerr == nil || !strings.Contains(lerr.Error(), "pass --no-prompt instead") {
		t.Errorf("confirmLayer non-TTY err = %v, want one naming --no-prompt", lerr)
	}
}

// TestConfirmDowngradeNoPromptApprovesOnlyTheDowngrade pins the decided policy: on
// `operator deploy`, --no-prompt approves an operator downgrade (confirmDowngrade) and
// nothing wider. The watch-widening question (confirmScope) ignores the flag and needs a
// terminal, so the two are exercised side by side.
//
// This is exercised directly rather than through runRootWith/echoRunner: the
// Echo runner's isEcho() short-circuit in k8s.confirmNoDowngrade returns before
// Cluster.Confirm (and so this closure) is ever invoked, so a real downgrade
// cannot be driven to this function from the CLI dispatch layer at all. Direct
// unit coverage of the function itself is what IS reachable.
func TestConfirmDowngradeNoPromptApprovesOnlyTheDowngrade(t *testing.T) {
	yes := func() bool { return true }
	no := func() bool { return false }
	t.Run("no terminal and no --no-prompt fails naming the flag", func(t *testing.T) {
		var proceed bool
		var err error
		_ = captureStderr(t, func() {
			proceed, err = confirmDowngrade(&App{Interactive: no}, "Downgrade the operator?")
		})
		if proceed {
			t.Error("a run that cannot ask must not downgrade")
		}
		if err == nil || !strings.Contains(err.Error(), "confirming the operator downgrade interactively") ||
			!strings.Contains(err.Error(), "pass --no-prompt instead") {
			t.Errorf("err = %v, want the Gate error for the operator downgrade naming --no-prompt", err)
		}
	})
	t.Run("--no-prompt approves the downgrade without asking", func(t *testing.T) {
		ok, err := confirmDowngrade(&App{noPrompt: true, Interactive: no}, "q")
		if err != nil || !ok {
			t.Errorf("confirmDowngrade --no-prompt = (%v, %v), want (true, nil)", ok, err)
		}
	})
	t.Run("--no-prompt does not approve widening the watch", func(t *testing.T) {
		var ok bool
		var err error
		_ = captureStderr(t, func() { ok, err = confirmScope(&App{noPrompt: true, Interactive: no}, "q") })
		if ok {
			t.Error("--no-prompt must never approve widening the operator's watch")
		}
		for _, want := range []string{"--no-prompt does not answer it", "stdin is not a terminal",
			"name the namespaces to watch in kubernetes.operator.watchNamespaces in the env file instead"} {
			if err == nil || !strings.Contains(err.Error(), want) {
				t.Errorf("err = %v, want it to contain %q", err, want)
			}
		}
	})
	t.Run("--no-prompt does not answer a widening question that is asked", func(t *testing.T) {
		a := &App{noPrompt: true, Interactive: yes, PromptIn: strings.NewReader("n\n")}
		var ok bool
		var err error
		_ = captureStderr(t, func() { ok, err = confirmScope(a, "q") })
		if ok || err != nil {
			t.Errorf("confirmScope = (%v, %v), want (false, nil): the terminal's no stands", ok, err)
		}
	})
	t.Run("a yes at the terminal approves widening", func(t *testing.T) {
		a := &App{Interactive: yes, PromptIn: strings.NewReader("y\n")}
		var ok bool
		var err error
		_ = captureStderr(t, func() { ok, err = confirmScope(a, "q") })
		if !ok || err != nil {
			t.Errorf("confirmScope = (%v, %v), want (true, nil)", ok, err)
		}
	})
	t.Run("end of input at the terminal is the same refusal", func(t *testing.T) {
		a := &App{Interactive: yes, PromptIn: strings.NewReader("")}
		var err error
		_ = captureStderr(t, func() { _, err = confirmScope(a, "q") })
		if err == nil || !strings.Contains(err.Error(), "reading input: EOF") ||
			!strings.Contains(err.Error(), "kubernetes.operator.watchNamespaces") {
			t.Errorf("err = %v, want the unanswered refusal naming kubernetes.operator.watchNamespaces", err)
		}
	})
	t.Run("interactive yes proceeds", func(t *testing.T) {
		a := &App{Interactive: yes, PromptIn: strings.NewReader("yes\n")}
		var ok bool
		_ = captureStderr(t, func() { ok, _ = confirmDowngrade(a, "Downgrade the operator?") })
		if !ok {
			t.Error("an interactive yes must let the downgrade through")
		}
	})
	t.Run("interactive no declines quietly", func(t *testing.T) {
		a := &App{Interactive: yes, PromptIn: strings.NewReader("no\n")}
		var ok bool
		var err error
		_ = captureStderr(t, func() { ok, err = confirmDowngrade(a, "Downgrade the operator?") })
		if ok || err != nil {
			t.Errorf("confirmDowngrade = (%v, %v), want (false, nil)", ok, err)
		}
	})
}

// TestDeployOperatorNoPromptApprovesOnlyTheDowngrade pins the flag's registration: it is
// a real flag on `operator deploy` now (it was an unknown flag before), its usage says it
// stops at the downgrade, and a run that passes it is not refused as unknown.
func TestDeployOperatorNoPromptApprovesOnlyTheDowngrade(t *testing.T) {
	root := newRootCmd(&App{})
	cmd, _, err := root.Find([]string{"operator", "deploy"})
	if err != nil {
		t.Fatalf("find operator deploy: %v", err)
	}
	f := cmd.Flags().Lookup("no-prompt")
	if f == nil {
		t.Fatal("operator deploy must register --no-prompt: it approves the operator downgrade")
	}
	if !strings.Contains(f.Usage, "downgrade") || !strings.Contains(f.Usage, "never approves widening the watch") {
		t.Errorf("--no-prompt usage = %q, want it to say it approves a downgrade and never the widening", f.Usage)
	}
	_, err = runRootWith(t, append(withEnv("operator", "deploy", "--no-prompt"), "--platform", "kubernetes"), echoRunner)
	if err != nil && strings.Contains(err.Error(), "unknown flag") {
		t.Errorf("operator deploy --no-prompt err = %v, want the flag accepted", err)
	}
}

func TestErrorPaths(t *testing.T) {
	t.Run("bad env path", func(t *testing.T) {
		// A value with a separator names one file: no env/ retry, so the error
		// lists that single candidate.
		_, err := runRoot(t, []string{"broker", "status", "--env", "/no/such/file.yaml", "--platform", "kubernetes"})
		if err == nil || !strings.Contains(err.Error(), "not found: looked for") {
			t.Fatalf("bad --env err = %v, want a not-found error", err)
		}
	})
	t.Run("bad container generate role via --pod", func(t *testing.T) {
		_, err := runRoot(t, withEnv("broker", "generate", "--pod", "bogus", "--platform", "docker"))
		if err == nil || !strings.Contains(err.Error(), "invalid node role") {
			t.Fatalf("docker broker generate --pod bogus err = %v, want 'invalid node role'", err)
		}
	})
	t.Run("bad container deploy role via --pod", func(t *testing.T) {
		// ParseRole runs in RunE before any host operation, so the bogus role is rejected
		// without the (real) PrepHost/Deploy ever executing. The role is a flag now, but
		// the refusal has to survive the move: --pod is what names this host's role on a
		// container platform, and a typo there must not reach a mkdir or a compose write.
		_, err := runRoot(t, withEnv("broker", "deploy", "--pod", "bogus", "--platform", "docker"))
		if err == nil || !strings.Contains(err.Error(), "invalid node role") {
			t.Fatalf("docker broker deploy --pod bogus err = %v, want 'invalid node role'", err)
		}
	})
	t.Run("bad k8s role leaf", func(t *testing.T) {
		_, err := runRoot(t, withEnv("broker", "logs", "--pod", "bogus", "--platform", "kubernetes"))
		if err == nil || !strings.Contains(err.Error(), "invalid node role") {
			t.Fatalf("k8s logs broker --pod bogus err = %v, want 'invalid node role'", err)
		}
	})
	t.Run("unknown verb under a noun", func(t *testing.T) {
		// The refusal is group()'s own, not cobra's: cobra would print help and
		// exit 0 for an unknown word on a noun that owns verbs.
		_, err := runRoot(t, withEnv("broker", "bogus", "--platform", "kubernetes"))
		if err == nil || !strings.Contains(err.Error(), "bogus") {
			t.Fatalf("generate bogus err = %v, want a refusal naming the unknown word", err)
		}
	})
}

// TestK8sGenSecretsWired covers the Secret manifests `broker generate` emits ahead of the
// CR. It uses the standalone env because the assertions are about the admin Secret, which
// every env has; the sample ships with TLS commented out, so it would render the same one.
func TestK8sGenSecretsWired(t *testing.T) {
	path := writeStandaloneEnv(t)
	out, err := runRoot(t, []string{"broker", "generate", "--env", path, "--platform", "kubernetes"})
	if err != nil {
		t.Fatalf("broker generate err = %v, want nil", err)
	}
	if !strings.HasPrefix(out, "apiVersion: v1") {
		t.Errorf("broker generate should render Secret manifests, got %q", firstLine(out))
	}
	// The manifests carry the value base64-encoded, so the raw password must not
	// appear -- but the rendering is still secret-bearing by design.
	if !strings.Contains(out, "kind: Secret") {
		t.Errorf("broker generate output is not a Secret manifest:\n%s", out)
	}
}

// TestOperatorGenerateIsTheWholeInstallStream pins what `operator generate` emits and, more
// importantly, the ORDER it emits it in.
//
// The `generate secrets operator` split is gone: one command now prints everything the
// install applies -- the namespace document, the image-pull Secret when one is configured,
// then the bundle. The order is the part worth pinning rather than the contents: the Secret
// is namespaced and its namespace only exists inside the bundle, so a stream that put it
// first would not apply to an empty cluster. Splitting it across two commands made that
// ordering the operator's problem; folding it back in makes it ours.
func TestOperatorGenerateIsTheWholeInstallStream(t *testing.T) {
	out, err := runRoot(t, []string{"operator", "generate", "--env", sampleEnv, "--platform", "kubernetes"})
	if err != nil {
		t.Fatalf("operator generate err = %v, want nil", err)
	}
	for _, want := range []string{"kind: Namespace", "kind: Secret", "name: \"regcred\"", ".dockerconfigjson"} {
		if !strings.Contains(out, want) {
			t.Errorf("operator generate should render %q:\n%s", want, out)
		}
	}
	ns := strings.Index(out, "kind: Namespace")
	secret := strings.Index(out, "name: \"regcred\"")
	deployment := strings.Index(out, "kind: Deployment")
	if !(ns < secret && secret < deployment) {
		t.Errorf("operator generate must emit namespace -> regcred -> bundle, got offsets ns=%d secret=%d deployment=%d",
			ns, secret, deployment)
	}

	// With no pull secret configured there is simply no Secret document -- that is a
	// deployable stream, not an error. The split version had to fail here, because
	// `generate secrets operator` had nothing to print and printing nothing would have
	// looked like success.
	path := writeStandaloneEnv(t) // no image registry account and no kubernetes.secrets.imagePull
	bare, err := runRoot(t, []string{"operator", "generate", "--env", path, "--platform", "kubernetes"})
	if err != nil {
		t.Fatalf("operator generate without a pull secret err = %v, want nil", err)
	}
	if strings.Contains(bare, ".dockerconfigjson") {
		t.Error("operator generate emitted a pull secret the env file does not configure")
	}
	if !strings.Contains(bare, "kind: Deployment") {
		t.Error("operator generate without a pull secret must still emit the bundle")
	}
}

// TestGenSecretsRefusesEmptyValue is gone with `generate secrets broker`, and its
// replacement attempt (asserting deploy refuses an empty redundancy.psk) was wrong about what
// deploy does: on a container platform `broker deploy` GENERATES a PSK on the first HA run
// and writes it back to the env file, so an empty one is the normal starting state rather
// than an error.
//
// render.SecretPreflight still refuses an empty secret before one is created from it, and
// internal/render's TestSecretPreflight drives that function directly -- which is the right
// level for it, since the refusal is reached only when nothing generated the value.

// TestGenNeverLeaksSecrets is the container half of decision 6, and it is a one-way
// property now: on docker and podman `broker generate` renders the deploy artifact and
// nothing else, so no secret value can appear in it at all.
//
// Neither engine can carry a value in the artifact -- a quadlet references podman store
// secrets by name, and a compose file names an environment variable -- so there is nothing
// for a secret-bearing render to print that would actually be applyable. The values reach
// the engine from `broker deploy`, which is the only command that handles them.
func TestGenNeverLeaksSecrets(t *testing.T) {
	path := writeCtrStandaloneEnv(t)
	for _, platform := range []string{"docker", "podman"} {
		out, err := runRoot(t, []string{"broker", "generate", "--env", path, "--platform", platform})
		if err != nil {
			t.Fatalf("%s broker generate: %v", platform, err)
		}
		if strings.Contains(out, smokeAdminPass) {
			t.Errorf("%s broker generate leaked the admin password:\n%s", platform, out)
		}
	}
}

// TestConfigStepsDoNotLeakSecrets drives each config apply/disable step against a
// container fixture carrying every optional value (server cert/key, a domain CA, a
// product key) and asserts none of them prints the private key material to
// stdout. `config` no longer aggregates these into one run-everything step (there
// is no re-runnable ordering to assume), so each is exercised through its own
// command instead of one combined call -- replacing the old direct-call coverage
// of the now-deleted opCtrConfigAll.
func TestConfigStepsDoNotLeakSecrets(t *testing.T) {
	dir := t.TempDir()
	certPath := filepath.ToSlash(filepath.Join(dir, "tls.crt"))
	keyPath := filepath.ToSlash(filepath.Join(dir, "tls.key"))
	const keyMaterial = "PRIVATE-KEY-MATERIAL-do-not-log"
	if err := os.WriteFile(certPath, []byte("CERT-PEM\n"), 0o644); err != nil {
		t.Fatalf("write cert: %v", err)
	}
	if err := os.WriteFile(keyPath, []byte(keyMaterial+"\n"), 0o600); err != nil {
		t.Fatalf("write key: %v", err)
	}
	path := filepath.Join(dir, "cfgsteps.yaml")
	content := "redundancy:\n  enabled: false\n" +
		"  primary:\n    name: pri-host\n" +
		"image:\n  name: solace-pubsub-standard\n  tag: \"10.10.1.128\"\n" +
		"semp:\n  adminPass: " + smokeAdminPass + "\n" +
		"tls:\n  cert: " + certPath + "\n  certKey: " + keyPath + "\n" +
		"docker: {}\n" +
		"broker:\n" +
		"  domainCerts:\n    files:\n      myca: " + filepath.ToSlash(filepath.Join(dir, "myca.pem")) + "\n" +
		"  productKeys:\n  - KEY-1\n"
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write env: %v", err)
	}

	for _, args := range [][]string{
		{"broker", "configure", "server-certs"},
		{"broker", "configure", "domain-certs"},
		{"broker", "configure", "product-keys"},
		// default-vpn/default-users now confirm; --no-prompt keeps this exercising
		// the real disable path instead of a silent decline.
		{"broker", "configure", "default-vpn", "--no-prompt"},
		{"broker", "configure", "default-users", "--no-prompt"},
	} {
		full := append(append([]string{}, args...), "--platform", "docker")
		out, err := runCtr(t, path, full...)
		if err != nil {
			t.Fatalf("%v err = %v, want nil", args, err)
		}
		if strings.Contains(out, keyMaterial) {
			t.Errorf("%v leaked the server-certificate private key to stdout", args)
		}
	}
}

// writeK8sDeployAllEnv builds a minimal, valid k8s env with redundancy
// overridable, so opK8sDeployAll's HA-only final Leader() branch can be
// exercised (writeStandaloneEnv is fixed at redundancy.enabled: false).
func writeK8sDeployAllEnv(t *testing.T, redundancy string) *config.Config {
	t.Helper()
	yamlBody := "redundancy:\n  enabled: " + redundancy + "\n" +
		"image:\n  name: solace-pubsub-standard\n  tag: \"10.10.1.128\"\n" +
		"semp:\n  adminPass: " + smokeAdminPass + "\n" +
		"kubernetes:\n" +
		"  name: dev-broker\n" +
		"  namespace: solace\n" +
		"  updateStrategy: automatedRolling\n" +
		"  storage:\n    class: standard\n    msgNodeSize: 30Gi\n"
	return loadDirect(t, yamlBody, config.K8s)
}

// k8sDeployAllOutputHook supplies the canned Output content opK8sDeployAll's
// happy path needs once a fake (non-Echo) Runner is in play:
// k8s.Cluster.isEcho() is a concrete type assertion on runner.Echo, so a fake
// Runner takes CheckStorageClass's real validation branch (unlike runner.Echo,
// which skips it) -- it needs a WaitForFirstConsumer/true StorageClass answer to
// pass. The `show redundancy` answer is a Local Active primary, so that a deploy
// which regressed into asserting the leader would get all the way to the assert and
// trip TestDeployDoesNotAssertLeader's check, rather than stop at Leader's refusal.
func k8sDeployAllOutputHook(c opCall) []byte {
	switch {
	case opArgvMatch(c, "volumeBindingMode"):
		return []byte("WaitForFirstConsumer")
	case opArgvMatch(c, "allowVolumeExpansion"):
		return []byte("true")
	case opArgvMatch(c, ".show-rd.cli"):
		return []byte(healthyShowRD)
	default:
		return nil
	}
}

// TestDeployDoesNotAssertLeader is the inverse of the test that used to live here.
//
// `deploy all` asserted the config-sync leader as its final step. `broker deploy` must NOT:
// asserting the leader overwrites the mate's router and message-VPN configuration with this
// node's, and a deploy has no business making that change unasked. It is `broker perform
// assert-leader` now, the first step `broker configure`'s Long and docs/operations.md
// ("Post-deployment configuration order") put after a deploy on HA.
func TestDeployDoesNotAssertLeader(t *testing.T) {
	cfg := writeK8sDeployAllEnv(t, "true")
	rr := opFake(ops{output: k8sDeployAllOutputHook})
	a := &App{Cfg: cfg, Platform: config.K8s, Runner: rr}
	var deployErr error
	captureStdout(t, func() { deployErr = opK8sDeploy(a) })
	if deployErr != nil {
		t.Fatalf("opK8sDeploy (HA) err = %v, want nil", deployErr)
	}
	if hasCall(rr, "assert-leader") {
		t.Error("broker deploy asserted the config-sync leader; that overwrites the mate's " +
			"configuration and belongs to `broker perform assert-leader`")
	}
}

// TestOpK8sDeployAborts covers opK8sDeploy's error-return arms -- CreateNamespace,
// CreateSecrets, DeployBroker -- each in a sub-test that fails exactly that step and asserts
// no later step's command was issued.
//
// Two arms the `deploy all` version had are gone. There is no Check step: `broker deploy`
// runs the per-operation preflight, not the whole validate report, so a broken StorageClass
// is reported by `validate` rather than re-checked on every deploy. And there is no
// operator-apply step, because the operator is cluster-scoped and has its own noun.
func TestOpK8sDeployAborts(t *testing.T) {
	steps := []string{"create-namespace", "create-secrets", "deploy-broker"}
	for i, step := range steps {
		n := i + 1
		t.Run(step+" fails -> the next step never runs", func(t *testing.T) {
			cfg := writeK8sDeployAllEnv(t, "false")
			rr := opFake(ops{fail: opFailOnCount("apply", n), output: k8sDeployAllOutputHook})
			a := &App{Cfg: cfg, Platform: config.K8s, Runner: rr}
			var err error
			captureStdout(t, func() { err = opK8sDeploy(a) })
			if err == nil {
				t.Fatalf("opK8sDeploy = nil, want the injected %s failure to abort", step)
			}
			if got := callCount(rr, "apply"); got != n {
				t.Errorf("opK8sDeploy issued %d apply command(s) after %s failed, want exactly %d (no later step ran)", got, step, n)
			}
		})
	}
}

// writeK8sTLSEnv is writeK8sDeployAllEnv with a certificate pair on disk, so the
// deploy builds the derived dev-broker-tls Secret this env file owns.
func writeK8sTLSEnv(t *testing.T, redundancy string) *config.Config {
	t.Helper()
	dir := t.TempDir()
	crt, key := filepath.Join(dir, "tls.crt"), filepath.Join(dir, "tls.key")
	for path, body := range map[string]string{
		crt: "-----BEGIN CERTIFICATE-----\nQ0VSVA==\n-----END CERTIFICATE-----\n",
		key: "-----BEGIN PRIVATE KEY-----\nS0VZ\n-----END PRIVATE KEY-----\n",
	} {
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	yamlBody := "redundancy:\n  enabled: " + redundancy + "\n" +
		"image:\n  name: solace-pubsub-standard\n  tag: \"10.10.1.128\"\n" +
		"semp:\n  adminPass: " + smokeAdminPass + "\n" +
		"tls:\n  cert: '" + crt + "'\n  certKey: '" + key + "'\n" +
		"kubernetes:\n" +
		"  name: dev-broker\n" +
		"  namespace: solace\n" +
		"  updateStrategy: automatedRolling\n" +
		"  storage:\n    class: standard\n    msgNodeSize: 30Gi\n"
	return loadDirect(t, yamlBody, config.K8s)
}

// tlsSecretDigest is the digest annotation the rendered TLS Secret carries -- read off
// k8s.TLSSecret rather than recomputed, so these tests follow the one definition.
func tlsSecretDigest(t *testing.T, cfg *config.Config) string {
	t.Helper()
	manifest, err := k8s.TLSSecret(cfg)
	if err != nil {
		t.Fatalf("TLSSecret: %v", err)
	}
	_, rest, ok := strings.Cut(string(manifest), "\""+render.CertDigestLabel+"\": \"")
	if !ok || len(rest) < 64 {
		t.Fatalf("the TLS Secret carries no digest annotation:\n%s", manifest)
	}
	return rest[:64]
}

// isGetPod / isDeletePod pick the two pod calls the certificate restart turns on out of
// a deploy's call stream, by their leading verbs.
func isGetPod(c opCall) bool { return len(c.args) > 1 && c.args[0] == "get" && c.args[1] == "pod" }
func isDeletePod(c opCall) bool {
	return len(c.args) > 1 && c.args[0] == "delete" && c.args[1] == "pod"
}

// TestK8sDeployRestartsForARenewedCertificate: a renewed certificate changes only the
// TLS Secret, which a running pod does not re-read and the operator does not roll out,
// so a Kubernetes deploy takes the consent a container deploy does. The live Secret's
// digest decides whether anything changed; the pods decide whether anything runs.
// Renewed and running restarts every pod in RestartOrder on --restart, --no-prompt or a
// yes, and leaves them running without a terminal and without either flag; unchanged, or
// nothing running, restarts nothing even under --restart.
func TestK8sDeployRestartsForARenewedCertificate(t *testing.T) {
	stale := strings.Repeat("0", 64)
	for _, tc := range []struct {
		name        string
		live        func(current string) string
		pods        bool
		restart     bool
		noPrompt    bool
		answer      string
		wantRestart bool
	}{
		{"renewed, running, --restart", func(string) string { return stale }, true, true, false, "", true},
		{"renewed, running, --no-prompt", func(string) string { return stale }, true, false, true, "", true},
		{"renewed, running, answered yes", func(string) string { return stale }, true, false, false, "y\n", true},
		{"renewed, running, answered no", func(string) string { return stale }, true, false, false, "n\n", false},
		{"renewed, running, no terminal", func(string) string { return stale }, true, false, false, "", false},
		{"renewed, nothing running, --no-prompt", func(string) string { return stale }, false, false, true, "", false},
		{"renewed, nothing running", func(string) string { return stale }, false, true, false, "", false},
		{"unchanged, running, --restart", func(cur string) string { return cur }, true, true, false, "", false},
		{"unchanged, running, --no-prompt", func(cur string) string { return cur }, true, false, true, "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := writeK8sTLSEnv(t, "true")
			current := tlsSecretDigest(t, cfg)
			rr := opFake(ops{output: func(c opCall) []byte {
				switch {
				case opArgvMatch(c, "jsonpath={.metadata.name}"):
					return []byte("dev-broker-tls\n" + tc.live(current))
				case isGetPod(c):
					if tc.pods {
						return []byte("pod/dev-broker-pubsubplus-p-0\n")
					}
					return []byte("")
				}
				return k8sDeployAllOutputHook(c)
			}})
			a := &App{Cfg: cfg, Platform: config.K8s, Runner: rr, restart: tc.restart, noPrompt: tc.noPrompt,
				Interactive: func() bool { return tc.answer != "" }, PromptIn: strings.NewReader(tc.answer)}
			var err error
			captureStdout(t, func() { err = opK8sDeploy(a) })
			if err != nil {
				t.Fatalf("opK8sDeploy: %v", err)
			}
			var deleted []string
			for _, c := range opCalls(rr) {
				if isDeletePod(c) {
					deleted = append(deleted, strings.Join(c.args, " "))
				}
			}
			switch {
			case tc.wantRestart && len(deleted) != 3:
				t.Errorf("want every pod restarted in RestartOrder, got %v", deleted)
			case tc.wantRestart && !strings.Contains(deleted[0], "-m-0"):
				t.Errorf("the monitor restarts first (RestartOrder), got %v", deleted)
			case !tc.wantRestart && len(deleted) != 0:
				t.Errorf("no pod may be restarted, got %v", deleted)
			}
		})
	}
}

// TestConfigureServerCertsHotSwapsWithoutARestart: on Kubernetes the command rewrites
// the TLS Secret FIRST -- what a pod mounts when it next starts -- and then loads the
// certificate over the CLI into every node, which is what the running broker serves.
// It never restarts a pod.
func TestConfigureServerCertsHotSwapsWithoutARestart(t *testing.T) {
	cfg := writeK8sTLSEnv(t, "true")
	rr := opFake(ops{output: k8sDeployAllOutputHook})
	a := &App{Cfg: cfg, Platform: config.K8s, Runner: rr}
	var err error
	captureStdout(t, func() { err = opK8sConfigServerCerts(a) })
	if err != nil {
		t.Fatalf("configure server-certs: %v", err)
	}
	secretAt := -1
	for i, c := range opCalls(rr) {
		if strings.Contains(c.stdin, "kubernetes.io/tls") {
			secretAt = i
			break
		}
	}
	if secretAt < 0 {
		t.Fatalf("the TLS Secret must be rewritten:\n%s", dumpCalls(rr))
	}
	for _, pod := range []string{"dev-broker-pubsubplus-p-0", "dev-broker-pubsubplus-b-0", "dev-broker-pubsubplus-m-0"} {
		var loaded bool
		for _, c := range opCalls(rr)[secretAt+1:] {
			loaded = loaded || opArgvMatch(c, pod)
		}
		if !loaded {
			t.Errorf("the certificate must be loaded into %s after the Secret is rewritten:\n%s", pod, dumpCalls(rr))
		}
	}
	if !hasCall(rr, "apply-server-certs") {
		t.Errorf("the CLI load must run:\n%s", dumpCalls(rr))
	}
	for _, c := range opCalls(rr) {
		if isDeletePod(c) || opArgvMatch(c, "rollout") {
			t.Errorf("a hot-swap must never restart a pod: %v", c.args)
		}
	}
}

// TestPrepLabelsIsInteractiveOnly is gone with the command it pinned. This tool no longer
// labels cluster worker nodes at all: kubernetes.placement.labels are SELECTORS, which
// internal/render puts in the CR as nodeSelector and affinity terms, and whoever owns the
// cluster owns which node carries which label.
//
// That also removed the one prerequisite that could not be folded into an idempotent
// `broker deploy`: the picker needed a human at a terminal and recorded its choice nowhere,
// so a re-run could label a different node than the first run did.

// TestDeployNeverLabelsNodes keeps the property the labelling tests were really about: a
// deploy touches no node. It used to be true because `deploy all` deliberately left the
// picker out; it is now true because nothing in the tool labels nodes at all.
//
// The terminal is still made interactive here on purpose. That is what the old bug looked
// like -- `deploy all` ran the picker when placement was configured and stdin happened to be
// a terminal, so the same command was interactive or not depending on where it ran.
func TestDeployNeverLabelsNodes(t *testing.T) {
	cfg := loadDirect(t, "redundancy:\n  enabled: false\n"+
		"image:\n  name: solace-pubsub-standard\n  tag: \"10.10.1.128\"\n"+
		"semp:\n  adminPass: "+smokeAdminPass+"\n"+
		"kubernetes:\n  name: dev-broker\n  namespace: solace\n"+
		"  storage:\n    class: standard\n    msgNodeSize: 30Gi\n"+
		"  placement:\n    labelsPrimary:\n    - \"solace-node: primary\"\n", config.K8s)
	rr := opFake(ops{output: func(c opCall) []byte {
		for _, a := range c.args {
			if strings.Contains(a, "volumeBindingMode") {
				return []byte("WaitForFirstConsumer\n")
			}
			if strings.Contains(a, "allowVolumeExpansion") {
				return []byte("true\n")
			}
		}
		return nil
	}})
	a := &App{Cfg: cfg, Platform: config.K8s, Runner: rr,
		Interactive: func() bool { return true }}
	var err error
	captureStdout(t, func() { err = opK8sDeploy(a) })
	if err != nil {
		t.Fatalf("broker deploy err = %v, want nil", err)
	}
	for _, c := range opCalls(rr) {
		if len(c.args) > 1 && c.args[0] == "label" {
			t.Errorf("broker deploy labelled a node: %v", c.args)
		}
	}
}

// TestOpK8sPrepAllAborts is gone: `prepare all` is gone. The namespace-then-secrets sequence
// it pinned is the first half of `broker deploy` now, and its abort ordering is covered by
// TestOpK8sDeployAborts above -- one test over one command, rather than the same property
// asserted twice because two commands ran the same steps.

// TestOpK8sRemoveAborts covers opK8sRemoveBroker's error-return arms (DeleteBroker,
// DeleteSecrets). The property is a real one about teardown ORDER, not error forwarding: a
// removal must not go on to ask about the namespace after a broker- or secrets-deletion
// actually failed, because that question is only meaningful once everything this env file
// owns is gone. Getting it wrong would offer to cascade-delete a namespace still holding a
// broker whose deletion had failed.
func TestOpK8sRemoveAborts(t *testing.T) {
	steps := []struct {
		name string
		n    int
	}{
		{"delete-broker", 1},
		{"delete-secrets", 2},
	}
	for _, st := range steps {
		t.Run(st.name+" fails -> the namespace is never inspected", func(t *testing.T) {
			cfg := writeK8sDeployAllEnv(t, "false")
			// The permission probes ask about deleting and delete nothing, and the removal now
			// asks every one of them first -- so the failure is injected on the n-th REAL delete,
			// and only real deletes are counted, or it would land in the probes and prove nothing.
			failNth := opFailOnCount("delete", st.n)
			rr := opFake(ops{fail: func(c opCall) error {
				if opCanI(c) {
					return nil
				}
				return failNth(c)
			}})
			a := &App{Cfg: cfg, Platform: config.K8s, Runner: rr, noPrompt: true, delNS: true}
			var err error
			captureStdout(t, func() { err = opK8sRemoveBroker(a) })
			if err == nil {
				t.Fatalf("opK8sRemoveBroker = nil, want the injected %s failure to abort", st.name)
			}
			deletes := 0
			for _, c := range opCalls(rr) {
				if !opCanI(c) && opArgvMatch(c, "delete") {
					deletes++
				}
				if opArgvMatch(c, "go-template=") {
					t.Errorf("the namespace was inspected after %s failed:\n%s", st.name, dumpCalls(rr))
				}
			}
			if deletes != st.n {
				t.Errorf("opK8sRemoveBroker issued %d delete command(s) after %s failed, want exactly %d",
					deletes, st.name, st.n)
			}
		})
	}
}

// TestRemoveBrokerKeepsTheNamespaceWhileItsPVCsRemain pins, at the command level, the
// invariant that makes "removals keep the expensive layer" hold on Kubernetes: `broker
// remove` without --delete-data keeps the PVCs, and a namespace still holding them is
// never deleted -- not even under --no-prompt --delete-namespace, which answer every question.
// Deleting it would cascade the kept PVCs away. The gate lists PVCs explicitly
// (nsgate.Read) and counts them, which carry no ownerReference to the broker, and
// TestRetainedPVCsKeepTheNamespace pins that; this pins that opK8sRemoveBroker acts on it. The empty arm runs too, so the assertion is
// known to be able to see a namespace delete at all.
func TestRemoveBrokerKeepsTheNamespaceWhileItsPVCsRemain(t *testing.T) {
	hasPair := func(args []string, a, b string) bool {
		for i := 0; i+1 < len(args); i++ {
			if args[i] == a && args[i+1] == b {
				return true
			}
		}
		return false
	}
	run := func(t *testing.T, listing string) (*runnertest.Fake, string) {
		t.Helper()
		cfg := writeK8sDeployAllEnv(t, "false")
		rr := opFake(ops{output: func(c opCall) []byte { return opNsRead(c, listing) }})
		a := &App{Cfg: cfg, Platform: config.K8s, Runner: rr, noPrompt: true, delNS: true}
		var err error
		out := captureStdout(t, func() { err = opK8sRemoveBroker(a) })
		if err != nil {
			t.Fatalf("opK8sRemoveBroker: %v\n%s", err, dumpCalls(rr))
		}
		return rr, out
	}
	deletesNamespace := func(rr *runnertest.Fake) bool {
		for _, c := range opCalls(rr) {
			if hasPair(c.args, "delete", "namespace") {
				return true
			}
		}
		return false
	}

	t.Run("a kept PVC keeps the namespace", func(t *testing.T) {
		rr, out := run(t, opNsList(opNsItem("PersistentVolumeClaim", "data-dev-broker-pubsubplus-p-0")))
		if deletesNamespace(rr) {
			t.Fatalf("the namespace was deleted while a kept PVC was still in it:\n%s", dumpCalls(rr))
		}
		if !strings.Contains(out, "data-dev-broker-pubsubplus-p-0") {
			t.Errorf("the report must name the PVC that kept the namespace:\n%s", out)
		}
		for _, c := range opCalls(rr) {
			if hasPair(c.args, "delete", "pvc") {
				t.Errorf("no --delete-data, so no PVC may be deleted: %+v", c)
			}
		}
	})
	t.Run("an empty namespace is removed", func(t *testing.T) {
		rr, _ := run(t, opNsList())
		if !deletesNamespace(rr) {
			t.Errorf("an empty namespace under --no-prompt --delete-namespace should be deleted; the assertion above "+
				"would otherwise be unable to fail:\n%s", dumpCalls(rr))
		}
	})
}

// operatorManagedK8sCfg is writeK8sDeployAllEnv in the state where the CR names no admin
// Secret: no semp.adminPass and no kubernetes.secrets.credentials.existing, so the operator
// generates dev-broker-pubsubplus-admin-creds.
func operatorManagedK8sCfg(t *testing.T) *config.Config {
	t.Helper()
	cfg := writeK8sDeployAllEnv(t, "false")
	cfg.SEMP.AdminPass = ""
	return cfg
}

// TestDeployRefusesAnOperatorPasswordOverKeptData pins where the guard runs: FIRST, before
// the namespace or any Secret is applied. An earlier broker's data PVC is still here and
// no admin Secret is named, so the operator would generate a new random password the kept
// data ignores -- a deploy that cannot end well is refused before it changes anything.
func TestDeployRefusesAnOperatorPasswordOverKeptData(t *testing.T) {
	rr := opFake(ops{output: func(c opCall) []byte {
		switch {
		case opCanI(c):
			return nil // answered "yes" by the double itself
		case opArgvMatch(c, "pubsubpluseventbrokers"):
			return []byte(`{"items":[]}`)
		case opArgvMatch(c, "pvc"):
			return []byte(`{"items":[{"metadata":{"name":"data-dev-broker-pubsubplus-p-0"}}]}`)
		}
		return nil
	}})
	a := &App{Cfg: operatorManagedK8sCfg(t), Platform: config.K8s, Runner: rr}
	var err error
	captureStdout(t, func() { err = opK8sDeploy(a) })
	if err == nil || !strings.Contains(err.Error(), "data-dev-broker-pubsubplus-p-0") {
		t.Fatalf("opK8sDeploy err = %v, want the refusal naming the kept PVC", err)
	}
	for _, c := range opCalls(rr) {
		if viaRunInput(c.call) {
			t.Errorf("nothing may be applied once the deploy is refused: %+v", c)
		}
	}
}

// TestRemoveBrokerSaysWhereAnOperatorPasswordLives: with no admin Secret named, the only
// copy of the password is the operator's generated Secret, which goes with the broker
// while the data stays. `broker remove` says so -- before it asks -- with the command to
// copy it; with a Secret this tool built, there is nothing to say.
func TestRemoveBrokerSaysWhereAnOperatorPasswordLives(t *testing.T) {
	run := func(cfg *config.Config, liveCR string) string {
		rr := opFake(ops{output: func(c opCall) []byte {
			if !opCanI(c) && liveCR != "" && opArgvMatch(c, "pubsubpluseventbrokers") {
				return []byte(liveCR)
			}
			return nil
		}})
		a := &App{Cfg: cfg, Platform: config.K8s, Runner: rr, noPrompt: true}
		return captureStderr(t, func() {
			captureStdout(t, func() {
				if err := opK8sRemoveBroker(a); err != nil {
					t.Fatalf("opK8sRemoveBroker: %v", err)
				}
			})
		})
	}
	out := run(operatorManagedK8sCfg(t), "")
	for _, want := range []string{"dev-broker-pubsubplus-admin-creds", "semp.adminPass", "kubectl get secret"} {
		if !strings.Contains(out, want) {
			t.Errorf("stderr missing %q:\n%s", want, out)
		}
	}
	// The env file dropped its admin Secret since the deploy: the live CR still names
	// one, which this removal leaves in place -- so that is the Secret to point at, not
	// an operator-generated one that was never made.
	live := `{"items":[{"metadata":{"name":"dev-broker"},"spec":{"adminCredentialsSecret":"dev-broker-admin"}}]}`
	out = run(operatorManagedK8sCfg(t), live)
	if !strings.Contains(out, "kubernetes.secrets.credentials.existing: dev-broker-admin") ||
		strings.Contains(out, "pubsubplus-admin-creds") {
		t.Errorf("with a live CR naming a Secret, the warning must name that Secret:\n%s", out)
	}
	if out := run(writeK8sDeployAllEnv(t, "false"), ""); strings.Contains(out, "pubsubplus-admin-creds") {
		t.Errorf("a Secret this tool built needs no warning:\n%s", out)
	}
}

// TestOpCtrVerifyRedundancyRunsCoordinated covers opCtrVerifyRedundancy's
// actual failover exercise arm (RedundancyCoordinated) rather than only the
// skip/reject arms already covered by TestCtrRoleGuards. It sets this host as
// the primary and supplies a canned `show redundancy` transcript over a fake
// Runner, since runner.Echo's fixed empty output would otherwise send
// RedundancyCoordinated into its real poll loop (broker.New's 2s x 60 budget,
// which the CLI has no seam to shorten).
func TestOpCtrVerifyRedundancyRunsCoordinated(t *testing.T) {
	// A fixed host name rather than os.Hostname: a node name is held to lower-case letters,
	// digits, '-' and '.', which the machine running the suite need not be named in.
	const host = "ctr-coordinated-primary"
	yamlBody := "redundancy:\n  enabled: true\n" +
		"  primary:\n    name: '" + host + "'\n    addr: 10.0.0.11\n" +
		"  backup:\n    name: ctr-coordinated-backup\n    addr: 10.0.0.12\n" +
		"  monitor:\n    name: ctr-coordinated-monitor\n    addr: 10.0.0.13\n" +
		"  psk: SHARED-PRESHARED-KEY\n" +
		"image:\n  name: solace-pubsub-standard\n  tag: \"10.10.1.128\"\n" +
		"semp:\n  adminPass: " + smokeAdminPass + "\n"
	cfg := loadDirect(t, yamlBody, config.Docker)
	rr := opFake(ops{output: func(c opCall) []byte {
		if opArgvMatch(c, ".show-rd.cli") {
			// Non-empty but deliberately unhealthy (no Configuration/Redundancy
			// Status lines): primaryRedundancyUp is false, so RedundancyCoordinated
			// returns its health error immediately -- proving it ran, without ever
			// entering a real poll loop or touching the mate SEMP channel.
			return []byte("Activity Status: Local Active\n")
		}
		return nil
	}})
	a := &App{Cfg: cfg, Platform: config.Docker, Runner: rr}
	a.Hostname = func() (string, error) { return host, nil }
	// No interface addresses, so detection rests on the name alone and not on how the
	// machine running the suite is numbered.
	a.LocalAddrs = func() (map[string]bool, error) { return nil, nil }
	var err error
	captureStdout(t, func() { err = opCtrVerifyRedundancy(a) })
	if err == nil || !strings.Contains(err.Error(), "redundancy configuration/status is not healthy") {
		t.Fatalf("opCtrVerifyRedundancy (primary, active-but-unhealthy) err = %v, want the redundancy-unhealthy error", err)
	}
}

// --- broker perform assert-leader ----------------------------------------------

// leaderRun is one `broker perform assert-leader` driven for real through cobra over
// env/sample.yaml, whose nodes are solace-primary / solace-backup / solace-monitor. The
// runner is an opFake, not Echo: Echo's `show redundancy` is empty, which is never
// Local Active, so it could never reach the assert.
type leaderRun struct {
	stdout, stderr string
	err            error
	reads          int // reads of the prompt source: 0 means the question was never asked
	rr             *runnertest.Fake
}

// runLeader runs it on platform as the host named host, whose broker answers `show
// redundancy` with showRD. answer is what stdin holds if the question is asked; "" is
// EOF, the unattended case.
func runLeader(t *testing.T, platform config.Platform, host, showRD, answer string, extra ...string) leaderRun {
	t.Helper()
	res := leaderRun{rr: opFake(ops{output: func(c opCall) []byte {
		switch {
		case opArgvMatch(c, ".show-rd.cli"):
			return []byte(showRD)
		case opArgvMatch(c, "solace-util-cli-assert-leader"):
			return []byte("Sync Complete\n")
		}
		return nil
	}})}
	args := append([]string{"broker", "perform", "assert-leader", "--env", sampleEnv,
		"--platform", string(platform)}, extra...)
	res.stderr = captureStderr(t, func() {
		res.stdout, res.err = runRootWith(t, args, func(a *App) {
			a.NewRunner = func(*App) runner.Runner { return res.rr }
			a.Hostname = func() (string, error) { return host, nil }
			// No interface addresses, so detection rests on the name alone and not on how
			// the machine running the suite is numbered.
			a.LocalAddrs = func() (map[string]bool, error) { return nil, nil }
			// podman's euid guard is not what these tests are about; -1 skips it, as on
			// Windows, instead of letting the account running the suite decide.
			a.Geteuid = func() int { return -1 }
			a.Interactive = func() bool { return true }
			a.PromptIn = exportconfigReadCounter{Reader: strings.NewReader(answer), n: &res.reads}
		})
	})
	return res
}

// showRDReads counts the `show redundancy` reads: the exec of the uploaded probe, not
// its upload or its removal.
func (r leaderRun) showRDReads() int {
	n := 0
	for _, c := range opCalls(r.rr) {
		if viaOutput(c.call) && opArgvMatch(c, ".show-rd.cli") {
			n++
		}
	}
	return n
}

// asserted reports whether the assert-leader script ran.
func (r leaderRun) asserted() bool { return hasCall(r.rr, "solace-util-cli-assert-leader") }

// backupActiveShowRD / backupStandbyShowRD are the backup's own view: holding activity
// after a failover, and standing by while the primary holds it.
var (
	backupActiveShowRD  = strings.Replace(healthyShowRD, "Role: Primary", "Role: Backup", 1)
	backupStandbyShowRD = strings.Replace(standbyShowRD, "Role: Primary", "Role: Backup", 1)
)

// TestAssertLeaderAsksBeforeActingFromABackup is the docker/podman question: asserting
// from a backup makes ITS configuration the copy config-sync pushes to the primary, so a
// host that is, or looks like, the backup is asked first -- after the one `show
// redundancy` read, and only if that read shows it holds activity. A standby backup
// could not assert anyway, so it fails without a question.
func TestAssertLeaderAsksBeforeActingFromABackup(t *testing.T) {
	const question = "Assert the config-sync leader from this backup node"
	cases := []struct {
		name, host, showRD, answer string
		extra                      []string
		asked, asserted            bool
		wantErr                    string // "" -> nil
		wantStderr                 []string
		noStderr                   []string
	}{
		{name: "yes asserts", host: "solace-backup", showRD: backupActiveShowRD, answer: "y\n",
			asked: true, asserted: true,
			wantStderr: []string{"node role detected: backup", "this host is the backup node", question}},
		{name: "no declines without a word", host: "solace-backup", showRD: backupActiveShowRD, answer: "n\n",
			asked: true, wantStderr: []string{question}, noStderr: []string{"refusing"}},
		{name: "no answer is an error that names the silencer", host: "solace-backup", showRD: backupActiveShowRD,
			asked: true, wantErr: "pass --no-prompt instead", wantStderr: []string{question}},
		{name: "--no-prompt asserts without asking", host: "solace-backup", showRD: backupActiveShowRD,
			answer: "y\n", extra: []string{"--no-prompt"}, asserted: true,
			wantStderr: []string{"this host is the backup node"}, noStderr: []string{question}},
		{name: "a standby backup fails without a question", host: "solace-backup", showRD: backupStandbyShowRD,
			answer: "y\n", wantErr: "normally the primary host", noStderr: []string{question}},
		{name: "--pod primary on the backup host still asks", host: "solace-backup", showRD: backupActiveShowRD,
			answer: "y\n", extra: []string{"--pod", "primary"}, asked: true, asserted: true,
			wantStderr: []string{"this host looks like the backup node", question}},
		{name: "--pod backup on the primary host asks", host: "solace-primary", showRD: backupActiveShowRD,
			answer: "y\n", extra: []string{"--pod", "backup"}, asked: true, asserted: true,
			wantStderr: []string{question}},
	}
	for _, platform := range []config.Platform{config.Docker, config.Podman} {
		for _, tc := range cases {
			t.Run(string(platform)+"/"+tc.name, func(t *testing.T) {
				r := runLeader(t, platform, tc.host, tc.showRD, tc.answer, tc.extra...)
				if tc.wantErr == "" && r.err != nil {
					t.Fatalf("err = %v, want nil\nstderr:\n%s", r.err, r.stderr)
				}
				if tc.wantErr != "" && (r.err == nil || !strings.Contains(r.err.Error(), tc.wantErr)) {
					t.Fatalf("err = %v, want it to contain %q", r.err, tc.wantErr)
				}
				if asked := r.reads > 0; asked != tc.asked {
					t.Errorf("asked = %v (%d reads), want %v\nstderr:\n%s", asked, r.reads, tc.asked, r.stderr)
				}
				if r.asserted() != tc.asserted {
					t.Errorf("asserted = %v, want %v\ncalls:\n%s", r.asserted(), tc.asserted, dumpCalls(r.rr))
				}
				if got := r.showRDReads(); got != 1 {
					t.Errorf("show redundancy was read %d times, want exactly once", got)
				}
				for _, w := range tc.wantStderr {
					if !strings.Contains(r.stderr, w) {
						t.Errorf("stderr = %q, want it to contain %q", r.stderr, w)
					}
				}
				for _, w := range tc.noStderr {
					if strings.Contains(r.stderr, w) {
						t.Errorf("stderr = %q, want no %q", r.stderr, w)
					}
				}
			})
		}
	}
}

// TestAssertLeaderPrimaryAndMonitorNeverAsk: the primary asserts, or refuses, without a
// question; the monitor -- by name or by --pod -- is an invalid operation, refused before
// anything reaches the runner; and a host that matches no node says which command line
// gets out of it.
func TestAssertLeaderPrimaryAndMonitorNeverAsk(t *testing.T) {
	for _, platform := range []config.Platform{config.Docker, config.Podman} {
		t.Run(string(platform)+"/the primary asserts", func(t *testing.T) {
			r := runLeader(t, platform, "solace-primary", healthyShowRD, "y\n")
			if r.err != nil {
				t.Fatalf("err = %v, want nil", r.err)
			}
			if !r.asserted() || r.showRDReads() != 1 || r.reads != 0 {
				t.Errorf("asserted=%v reads of show redundancy=%d prompt reads=%d, want true/1/0\ncalls:\n%s",
					r.asserted(), r.showRDReads(), r.reads, dumpCalls(r.rr))
			}
			if !strings.Contains(r.stdout, "Sync Complete") {
				t.Errorf("stdout = %q, want the assert's own output", r.stdout)
			}
		})
		t.Run(string(platform)+"/a standby primary is refused with the way out", func(t *testing.T) {
			r := runLeader(t, platform, "solace-primary", standbyShowRD, "y\n")
			if r.err == nil || exitcode.Code(r.err) != exitcode.Failure {
				t.Fatalf("err = %v (exit %d), want a failure (exit %d)", r.err, exitcode.Code(r.err), exitcode.Failure)
			}
			for _, w := range []string{"primary node does not hold activity", "redundancy revert-activity", "broker cli"} {
				if !strings.Contains(r.err.Error(), w) {
					t.Errorf("err = %q, want it to contain %q", r.err, w)
				}
			}
			if r.asserted() || r.reads != 0 || r.showRDReads() != 1 {
				t.Errorf("asserted=%v prompt reads=%d reads of show redundancy=%d, want false/0/1",
					r.asserted(), r.reads, r.showRDReads())
			}
			if !strings.Contains(r.stdout, "Mate Active") {
				t.Errorf("stdout = %q, want the transcript it refused on", r.stdout)
			}
		})
		for _, mon := range []struct {
			name, host string
			extra      []string
		}{
			{"the monitor host", "solace-monitor", nil},
			{"--pod monitor on the backup host", "solace-backup", []string{"--pod", "monitor"}},
		} {
			t.Run(string(platform)+"/"+mon.name+" is an invalid operation", func(t *testing.T) {
				r := runLeader(t, platform, mon.host, healthyShowRD, "y\n", mon.extra...)
				if r.err == nil || !strings.Contains(r.err.Error(), "invalid operation on the monitor node") {
					t.Fatalf("err = %v, want the invalid-operation refusal", r.err)
				}
				if len(opCalls(r.rr)) != 0 || r.reads != 0 {
					t.Errorf("the monitor refusal reached the runner or the prompt (prompt reads %d):\n%s",
						r.reads, dumpCalls(r.rr))
				}
			})
		}
		t.Run(string(platform)+"/an unrecognised host names the way out", func(t *testing.T) {
			r := runLeader(t, platform, "somewhere-else", healthyShowRD, "y\n")
			if r.err == nil || !strings.Contains(r.err.Error(), "cannot determine node role") ||
				!strings.Contains(r.err.Error(), "`broker perform assert-leader --pod primary|backup|monitor`") {
				t.Fatalf("err = %v, want the detection failure and this command's --pod hint", r.err)
			}
			if len(opCalls(r.rr)) != 0 || r.reads != 0 {
				t.Errorf("an undetectable host reached the runner or the prompt:\n%s", dumpCalls(r.rr))
			}
		})
	}
}

// TestAssertLeaderStandaloneSkipsBeforeAnyPrompt: standalone is decided before --pod is
// even parsed, as it was, so neither a backup role nor a word that is no role at all
// reaches a question or the runner.
func TestAssertLeaderStandaloneSkipsBeforeAnyPrompt(t *testing.T) {
	env := writeCtrStandaloneEnv(t)
	for _, pod := range []string{"backup", "bogus"} {
		t.Run("--pod "+pod, func(t *testing.T) {
			rr := opFake(ops{})
			reads := 0
			var err error
			stderr := captureStderr(t, func() {
				_, err = runRootWith(t, []string{"broker", "perform", "assert-leader", "--pod", pod,
					"--env", env, "--platform", "docker"}, func(a *App) {
					a.NewRunner = func(*App) runner.Runner { return rr }
					a.Interactive = func() bool { return true }
					a.PromptIn = exportconfigReadCounter{Reader: strings.NewReader("y\n"), n: &reads}
				})
			})
			if err != nil {
				t.Fatalf("err = %v, want the standalone skip", err)
			}
			if !strings.Contains(stderr, "[skip] assert-leader is HA-only") {
				t.Errorf("stderr = %q, want the skip line", stderr)
			}
			if len(opCalls(rr)) != 0 || reads != 0 {
				t.Errorf("standalone reached the runner or the prompt (reads %d):\n%s", reads, dumpCalls(rr))
			}
		})
	}
}

// TestAssertLeaderOnKubernetesTouchesOnlyThePrimaryPod: on Kubernetes the target is not a
// choice. Whether it asserts or refuses, every call goes to the primary pod, the backup
// and the monitor are never touched -- no revert-activity, no SEMP -- and nothing asks.
func TestAssertLeaderOnKubernetesTouchesOnlyThePrimaryPod(t *testing.T) {
	for _, tc := range []struct {
		name, showRD string
		wantErr      bool
	}{
		{"active primary", healthyShowRD, false},
		{"standby primary", standbyShowRD, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rr := opFake(ops{output: func(c opCall) []byte {
				switch {
				case opArgvMatch(c, ".show-rd.cli"):
					return []byte(tc.showRD)
				case opArgvMatch(c, "solace-util-cli-assert-leader"):
					return []byte("Sync Complete\n")
				}
				return nil
			}})
			reads := 0
			_, err := runRootWith(t, withEnv("broker", "perform", "assert-leader", "--platform", "kubernetes"),
				func(a *App) {
					a.NewRunner = func(*App) runner.Runner { return rr }
					a.Interactive = func() bool { return true }
					a.PromptIn = exportconfigReadCounter{Reader: strings.NewReader("y\n"), n: &reads}
				})
			if (err != nil) != tc.wantErr {
				t.Fatalf("err = %v, want error %v", err, tc.wantErr)
			}
			if got := callCount(rr, "dev-broker-pubsubplus-p-0"); got == 0 || got != len(opCalls(rr)) {
				t.Errorf("%d of %d calls named the primary pod, want all of them:\n%s", got, len(opCalls(rr)), dumpCalls(rr))
			}
			for _, never := range []string{"pubsubplus-b-0", "pubsubplus-m-0", "revert-activity", "curl"} {
				if hasCall(rr, never) {
					t.Errorf("a call carried %q:\n%s", never, dumpCalls(rr))
				}
			}
			showReads := 0
			for _, c := range opCalls(rr) {
				if viaOutput(c.call) && opArgvMatch(c, ".show-rd.cli") {
					showReads++
				}
			}
			if showReads != 1 {
				t.Errorf("show redundancy was read %d times, want exactly once", showReads)
			}
			if got := hasCall(rr, "solace-util-cli-assert-leader"); got == tc.wantErr {
				t.Errorf("asserted = %v, want %v", got, !tc.wantErr)
			}
			if reads != 0 {
				t.Errorf("Kubernetes read the prompt source %d times; it never asks", reads)
			}
		})
	}
}

// TestContainerRoleDetectsFromHostname covers M1. `config.ParseRole("")` returns
// Primary whatever the redundancy setting is, so omitting the role on an HA
// BACKUP host used to deploy a second PRIMARY into the group -- silently, and
// while `deploy broker`'s own Short claimed the role was "required in HA", which
// nothing enforced. Two primaries surface much later as a redundancy failure that
// points nowhere near the command that caused it.
//
// containerRole now detects the node from this host's name, says which it chose,
// and fails loud rather than guessing. An explicit role still wins outright.
func TestContainerRoleDetectsFromHostname(t *testing.T) {
	const ha = "redundancy:\n  enabled: true\n" +
		"  primary:\n    name: pri-host\n    addr: 10.0.0.11\n" +
		"  backup:\n    name: bkp-host\n    addr: 10.0.0.12\n" +
		"  monitor:\n    name: mon-host\n    addr: 10.0.0.13\n" +
		"  psk: SHARED-PRESHARED-KEY\n" +
		"image:\n  name: solace-pubsub-standard\n  tag: \"10.10.1.128\"\n" +
		"semp:\n  adminPass: " + smokeAdminPass + "\n"

	appOn := func(t *testing.T, body, host string) *App {
		t.Helper()
		return &App{
			Cfg:      loadDirect(t, body, config.Docker),
			Platform: config.Docker,
			Runner:   runner.Echo{W: io.Discard},
			Hostname: func() (string, error) { return host, nil },
			// No interface addresses: detection's second pass must not depend on how
			// the machine running the suite is numbered. The pass itself is covered in
			// internal/broker (TestDetectRoleByAddress).
			LocalAddrs: func() (map[string]bool, error) { return nil, nil },
		}
	}

	t.Run("an omitted role is detected, and announced", func(t *testing.T) {
		a := appOn(t, ha, "bkp-host")
		var role config.Role
		var err error
		errOut := captureStderr(t, func() { role, err = containerRole(a) })
		if err != nil {
			t.Fatalf("containerRole: %v", err)
		}
		if role != config.Backup {
			t.Errorf("role = %q, want backup -- this host is the backup", role)
		}
		if !strings.Contains(errOut, "backup") {
			t.Errorf("stderr = %q, want the detected role announced", errOut)
		}
	})

	t.Run("an explicit role wins over the hostname, but is checked against it", func(t *testing.T) {
		// The escape hatch stays an escape hatch: --pod is obeyed. It is no longer
		// obeyed SILENTLY, though -- naming the wrong role is how a second primary
		// joins a group, and the mistake is invisible afterwards. A warning, never a
		// prompt: the operator said which node this is, and a scripted deploy across
		// three hosts must not stop to ask.
		a := appOn(t, ha, "bkp-host")
		a.pod = "monitor"
		var role config.Role
		var err error
		errOut := captureStderr(t, func() { role, err = containerRole(a) })
		if err != nil {
			t.Fatalf("containerRole: %v", err)
		}
		if role != config.Monitor {
			t.Errorf("role = %q, want monitor -- an explicit role is the escape hatch for a host whose "+
				"name does not match the env file", role)
		}
		for _, want := range []string{"monitor", "backup", "proceeding"} {
			if !strings.Contains(errOut, want) {
				t.Errorf("stderr = %q, want a mismatch warning naming %q", errOut, want)
			}
		}
	})

	t.Run("an explicit role that agrees with the host says nothing", func(t *testing.T) {
		a := appOn(t, ha, "bkp-host")
		a.pod = "backup"
		var err error
		errOut := captureStderr(t, func() { _, err = containerRole(a) })
		if err != nil {
			t.Fatalf("containerRole: %v", err)
		}
		if strings.Contains(errOut, "proceeding") {
			t.Errorf("stderr = %q, want no warning when --pod and the host agree", errOut)
		}
	})

	t.Run("an unrecognisable host does not turn an explicit role into a warning", func(t *testing.T) {
		// Detection failing is not a mismatch. A host whose name matches nothing is
		// exactly the case --pod exists for, so warning there would fire on every
		// correct use of the flag and teach the operator to ignore it.
		a := appOn(t, ha, "somewhere-else")
		a.pod = "monitor"
		var err error
		errOut := captureStderr(t, func() { _, err = containerRole(a) })
		if err != nil {
			t.Fatalf("containerRole: %v", err)
		}
		if strings.Contains(errOut, "proceeding") {
			t.Errorf("stderr = %q, want silence: undetectable is not disagreement", errOut)
		}
	})

	t.Run("an unrecognised host fails loud", func(t *testing.T) {
		a := appOn(t, ha, "somewhere-else")
		if _, err := containerRole(a); err == nil {
			t.Fatal("a hostname matching no configured node must not silently deploy a second primary")
		} else if !strings.Contains(err.Error(), "primary|backup|monitor") {
			t.Errorf("error = %v, want it to name the roles that can be passed instead", err)
		}
	})

	t.Run("the way out names the command that was run", func(t *testing.T) {
		// The hint is the next command line to type, so it has to be THIS command's: a
		// deploy hint on assert-leader would send the operator off to re-deploy.
		a := appOn(t, ha, "somewhere-else")
		_, err := detectContainerRole(a, "", true, "broker perform assert-leader")
		if err == nil || !strings.Contains(err.Error(), "`broker perform assert-leader --pod primary|backup|monitor`") {
			t.Fatalf("error = %v, want the hint to name `broker perform assert-leader --pod ...`", err)
		}
		if strings.Contains(err.Error(), "broker deploy") {
			t.Errorf("error = %v, want no deploy hint on another command", err)
		}
	})

	t.Run("rendering falls back where deploying refuses", func(t *testing.T) {
		// `generate broker` changes nothing, and the artifact it prints NAMES the
		// node it is for -- so a fallback is visible in the output the operator is
		// already reading. Refusing here would make rendering the backup's artifact
		// on a laptop impossible, which is an ordinary thing to want. The same
		// hostname is fatal for a deploy, which the subtest above pins.
		a := appOn(t, ha, "somewhere-else")
		var role config.Role
		var err error
		errOut := captureStderr(t, func() { role, err = containerRenderRole(a) })
		if err != nil {
			t.Fatalf("containerRenderRole must not refuse to render on an unrecognised host: %v", err)
		}
		if role != config.Primary {
			t.Errorf("role = %q, want primary as the rendering fallback", role)
		}
		if !strings.Contains(errOut, "primary") {
			t.Errorf("stderr = %q, want the fallback stated rather than silent", errOut)
		}
	})

	t.Run("standalone still defaults without detecting", func(t *testing.T) {
		standalone := strings.Replace(ha, "enabled: true", "enabled: false", 1)
		a := appOn(t, standalone, "somewhere-else")
		var role config.Role
		var err error
		errOut := captureStderr(t, func() { role, err = containerRole(a) })
		if err != nil {
			t.Fatalf("containerRole (standalone): %v", err)
		}
		if role != config.Primary {
			t.Errorf("role = %q, want primary: standalone has one node, so the argument means nothing", role)
		}
		if strings.Contains(errOut, "detected") {
			t.Errorf("stderr = %q, want no detection line when there is nothing to detect", errOut)
		}
	})
}

// TestStandaloneRouternameFallsBackToTheHost pins the load-time fill
// (App.fillStandaloneNodeName) end to end: a standalone container env file that names no
// routername must deploy a broker called after the HOST, not one called "".
//
// Through the real command rather than the helper, because the point of doing this at load
// is that every reader agrees -- the rendered artifact's hostname AND its routername here,
// and the check report and DNS check elsewhere, all off one filled value.
func TestStandaloneRouternameFallsBackToTheHost(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nameless.yaml")
	content := "redundancy:\n  enabled: false\n" +
		"image:\n  name: solace-pubsub-standard\n  tag: \"10.10.1.128\"\n" +
		"semp:\n  adminPass: " + smokeAdminPass + "\n" +
		"docker: {}\n"
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write nameless env: %v", err)
	}

	var errOut string
	var out string
	var err error
	errOut = captureStderr(t, func() {
		out, err = runRootWith(t, []string{"broker", "generate", "--env", path, "--platform", "docker"},
			func(a *App) {
				a.Hostname = func() (string, error) { return "host-of-record", nil }
				echoRunner(a)
			})
	})
	if err != nil {
		t.Fatalf("broker generate on a nameless standalone env: %v", err)
	}
	for _, want := range []string{`hostname: "host-of-record"`, `"routername": "host-of-record"`} {
		if !strings.Contains(out, want) {
			t.Errorf("artifact does not contain %s -- the routername did not fall back to the host:\n%s", want, out)
		}
	}
	if !strings.Contains(errOut, "host-of-record") {
		t.Errorf("stderr = %q, want the fallback announced rather than applied silently", errOut)
	}
}

// TestConfiguredRouternameSurvivesTheFallback is the other half: the fill must never
// overwrite a name the env file already carries.
func TestConfiguredRouternameSurvivesTheFallback(t *testing.T) {
	path := writeCtrStandaloneEnv(t) // names the primary "pri-host"
	out, err := runRootWith(t, []string{"broker", "generate", "--env", path, "--platform", "docker"},
		func(a *App) {
			a.Hostname = func() (string, error) { return "host-of-record", nil }
			echoRunner(a)
		})
	if err != nil {
		t.Fatalf("broker generate: %v", err)
	}
	if strings.Contains(out, "host-of-record") {
		t.Errorf("the host's name overwrote the configured routername:\n%s", out)
	}
	if !strings.Contains(out, `hostname: "pri-host"`) {
		t.Errorf("artifact does not carry the configured routername:\n%s", out)
	}
}

// TestK8sSmokeRedundancyUnhealthy covers opK8sVerifyRedundancy's error-return: on
// the HA sample over the echo seam, runner.Echo's empty `show redundancy` output
// makes primaryRedundancyUp false, so Redundancy fails on its first check (no poll).
func TestK8sSmokeRedundancyUnhealthy(t *testing.T) {
	_, err := runRootWith(t, withEnv("broker", "perform", "redundancy-test", "--platform", "kubernetes"), echoRunner)
	if err == nil || !strings.Contains(err.Error(), "redundancy configuration/status is not healthy") {
		t.Fatalf("k8s smoke redundancy (HA sample) err = %v, want the redundancy-unhealthy error", err)
	}
}

// domainCertsK8sPrefix is the env-file boilerplate every domain-certs test below
// shares, up to but not including the broker: section.
const domainCertsK8sPrefix = "redundancy:\n  enabled: false\n" +
	"image:\n  name: solace-pubsub-standard\n  tag: \"10.10.1.128\"\n" +
	"semp:\n  adminPass: " + smokeAdminPass + "\n" +
	"kubernetes:\n" +
	"  name: dev-broker\n" +
	"  namespace: solace\n" +
	"  updateStrategy: automatedRolling\n" +
	"  storage:\n    class: standard\n    msgNodeSize: 30Gi\n"

// TestK8sConfigDeleteDomainCertsConfigured covers domainCANames' loop body: every
// other test's domainCerts.files map is empty, so the map-to-slice conversion
// feeding RemoveDomainCerts is trivially correct by vacuity. This configures one
// explicitly-named CA and asserts `config delete domain-certs` actually issues a
// kubectl exec rather than self-skipping. files values are now full host paths
// (the shape change); --remove needs no real file at that path since it never
// reads or uploads anything, only the CA name.
func TestK8sConfigDeleteDomainCertsConfigured(t *testing.T) {
	path := filepath.Join(t.TempDir(), "domaincerts.yaml")
	content := domainCertsK8sPrefix +
		"broker:\n" +
		"  domainCerts:\n    files:\n      myca: /opt/solace/certs/myca.pem\n"
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write env: %v", err)
	}
	out, err := runRootWith(t, []string{"broker", "configure", "domain-certs", "--remove", "--no-prompt",
		"--env", path, "--platform", "kubernetes"}, echoRunner)
	if err != nil {
		t.Fatalf("config delete domain-certs (configured) err = %v, want nil", err)
	}
	if !strings.Contains(out, "+ kubectl") {
		t.Errorf("config delete domain-certs (configured) stdout = %q, want a '+ kubectl ...' echo", out)
	}
}

// TestK8sConfigDeleteDomainCertsFromDirs is the sibling TestK8sConfigDeleteDomainCertsConfigured
// names as a gap: --remove used to read only domainCerts.files, so a
// dirs-derived CA was silently left on the broker. Both directions now go
// through the same config.ResolveDomainCerts, so a dirs-only file must reach
// the same kubectl exec `--remove` issues for an explicit files entry.
func TestK8sConfigDeleteDomainCertsFromDirs(t *testing.T) {
	dir := t.TempDir()
	// The walk only needs the file to EXIST -- --remove never reads or uploads
	// its content, only its name.
	if err := os.WriteFile(filepath.Join(dir, "ca.pem"), []byte("x"), 0o600); err != nil {
		t.Fatalf("write fixture cert: %v", err)
	}
	path := filepath.Join(t.TempDir(), "domaincerts-dirs.yaml")
	content := domainCertsK8sPrefix +
		"broker:\n" +
		"  domainCerts:\n    dirs:\n    - " + filepath.ToSlash(dir) + "\n"
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write env: %v", err)
	}
	out, err := runRootWith(t, []string{"broker", "configure", "domain-certs", "--remove", "--no-prompt",
		"--env", path, "--platform", "kubernetes"}, echoRunner)
	if err != nil {
		t.Fatalf("config delete domain-certs (dirs) err = %v, want nil", err)
	}
	if !strings.Contains(out, "+ kubectl") {
		t.Errorf("config delete domain-certs (dirs) stdout = %q, want a '+ kubectl ...' echo", out)
	}
}

// bashEnv is a minimal legacy container env file used by the convert tests.
const bashEnv = "#!/bin/bash\n" +
	"SOLBK_IMAGE=\"solace-pubsub-standard\"\n" +
	"SOLBK_IMG_TAG=\"10.10.1.128\"\n" +
	"SOLBK_ADM_PASS=\"" + smokeAdminPass + "\"\n" +
	"SOLBK_REDUNDANCY=\"no\"\n" +
	"SOLBK_NODE_PRI_NAME=\"pri-host\"\n" +
	"DOCKER_MODE=\"compose\"\n" +
	"SOMETHING_UNKNOWN=\"x\"\n"

// writeBashEnv writes bashEnv to a temp file and returns its path.
func writeBashEnv(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "legacy-env")
	if err := os.WriteFile(path, []byte(bashEnv), 0o600); err != nil {
		t.Fatalf("write bash env: %v", err)
	}
	return path
}

// TestConvertToStdout covers the default path: the YAML lands on stdout, and the
// unmapped-variable warning goes to stderr so it never pollutes the artifact.
func TestConvertToStdout(t *testing.T) {
	src := writeBashEnv(t)
	var out string
	errOut := captureStderr(t, func() {
		var err error
		out, err = runRoot(t, []string{"convert", src})
		if err != nil {
			t.Fatalf("convert err = %v, want nil", err)
		}
	})
	for _, want := range []string{"enabled: \"false\"", "name: solace-pubsub-standard", "name: pri-host"} {
		if !strings.Contains(out, want) {
			t.Errorf("converted YAML missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "SOMETHING_UNKNOWN") {
		t.Errorf("the unmapped-variable note must not reach stdout:\n%s", out)
	}
	if !strings.Contains(errOut, "SOMETHING_UNKNOWN") {
		t.Errorf("stderr = %q, want the unmapped-variable warning", errOut)
	}
}

// TestConvertToFile covers -o, including the refusal to clobber an existing file and the
// --no-prompt that answers it. `convert` writes a file carrying the source's secrets
// verbatim, so it asks before replacing one, the same way `examples` and `generate` do.
func TestConvertToFile(t *testing.T) {
	src := writeBashEnv(t)
	dst := filepath.Join(t.TempDir(), "converted.yaml")

	_ = captureStderr(t, func() {
		if _, err := runRoot(t, []string{"convert", src, "-o", dst}); err != nil {
			t.Fatalf("convert -o err = %v, want nil", err)
		}
	})
	body, err := os.ReadFile(dst)
	if err != nil {
		t.Fatalf("read converted file: %v", err)
	}
	if !strings.Contains(string(body), "image:") {
		t.Errorf("converted file looks wrong:\n%s", body)
	}

	_ = captureStderr(t, func() {
		_, err := runRoot(t, []string{"convert", src, "-o", dst})
		if err == nil || !strings.Contains(err.Error(), "pass --no-prompt instead") {
			t.Fatalf("second convert err = %v, want a refusal", err)
		}
	})
	_ = captureStderr(t, func() {
		if _, err := runRoot(t, []string{"convert", src, "-o", dst, "--no-prompt"}); err != nil {
			t.Fatalf("convert --no-prompt err = %v, want nil", err)
		}
	})
}

// TestConvertRoundTrip proves the converter's output is loadable: convert, then
// drive a real command with -e against the result.
func TestConvertRoundTrip(t *testing.T) {
	src := writeBashEnv(t)
	dst := filepath.Join(t.TempDir(), "converted.yaml")
	_ = captureStderr(t, func() {
		if _, err := runRoot(t, []string{"convert", src, "-o", dst}); err != nil {
			t.Fatalf("convert err = %v, want nil", err)
		}
	})
	out, err := runCtr(t, dst, "broker", "status", "--platform", "docker")
	if err != nil {
		t.Fatalf("docker status broker against the converted env err = %v, want nil", err)
	}
	if !strings.Contains(out, "+ docker") {
		t.Errorf("converted env did not drive a real command:\n%s", out)
	}
}

func TestConvertErrorPaths(t *testing.T) {
	src := writeBashEnv(t)
	// convert reads the same --platform every other command does, so the rejection
	// is config.ParsePlatform's own and names the platform rather than the flag --
	// one word, one meaning, whichever command it was typed on.
	t.Run("bad platform", func(t *testing.T) {
		_, err := runRoot(t, []string{"convert", src, "--platform", "bogus"})
		if err == nil || !strings.Contains(err.Error(), "invalid platform") {
			t.Fatalf("err = %v, want an invalid-platform error", err)
		}
	})
	t.Run("missing source file", func(t *testing.T) {
		_, err := runRoot(t, []string{"convert", filepath.Join(t.TempDir(), "nope")})
		if err == nil || !strings.Contains(err.Error(), "read bash env file") {
			t.Fatalf("err = %v, want a read error", err)
		}
	})
	t.Run("no source file", func(t *testing.T) {
		if _, err := runRoot(t, []string{"convert"}); err == nil {
			t.Fatal("convert with no argument should fail")
		}
	})
}

// TestConvertParseError covers runConvert's convert.Convert error return: a
// malformed legacy env file (an unterminated array assignment) is a real,
// actionable failure a migrating user can actually hit.
func TestConvertParseError(t *testing.T) {
	path := filepath.Join(t.TempDir(), "bad-array.env")
	if err := os.WriteFile(path, []byte("SOLBK_TLS_CERTCAS=(\n  \"/a\"\n"), 0o600); err != nil {
		t.Fatalf("write malformed env: %v", err)
	}
	_, err := runRoot(t, []string{"convert", path})
	if err == nil || !strings.Contains(err.Error(), "unterminated array") {
		t.Fatalf("convert (unterminated array) err = %v, want it to name the parse failure", err)
	}
}

// TestConvertWriteError covers the -o write failure: a path in a directory that does not
// exist is a real mistake a migrating user can make. atomicfile's error names the target
// and says the directory is missing.
func TestConvertWriteError(t *testing.T) {
	src := writeBashEnv(t)
	dst := filepath.Join(t.TempDir(), "missing-subdir", "out.yaml")
	_, err := runRoot(t, []string{"convert", src, "-o", dst})
	// atomicfile formats the path with %q, so the expectation is built the same way:
	// a raw path would match on Linux and never on Windows, where %q escapes every
	// separator.
	for _, want := range []string{fmt.Sprintf("for %q", dst), "does not exist"} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("convert -o (missing parent dir) err = %v, want it to contain %s", err, want)
		}
	}
}

// TestVersionPrintsStampedValue: `version` reports whatever the linker (the
// dev scripts' -X flag) set the package var to, verbatim -- the contract the
// release binaries depend on to match the git tag.
func TestVersionPrintsStampedValue(t *testing.T) {
	old := version
	version = "v9.9.9-test"
	t.Cleanup(func() { version = old })

	out, err := runRoot(t, []string{"version"})
	if err != nil {
		t.Fatalf("version: %v", err)
	}
	if !strings.Contains(out, "v9.9.9-test") {
		t.Errorf("output = %q, want it to contain the stamped version", out)
	}
}

// TestVersionDefaultsToDev: an unstamped build -- this package's own `go test`,
// or a plain `go build .` -- reports "dev".
func TestVersionDefaultsToDev(t *testing.T) {
	out, err := runRoot(t, []string{"version"})
	if err != nil {
		t.Fatalf("version: %v", err)
	}
	if !strings.HasPrefix(out, "solace-util dev ") {
		t.Errorf("output = %q, want it to start with %q", out, "solace-util dev ")
	}
}

// TestVersionIncludesToolchainAndPlatform: support triage needs the Go
// toolchain and OS/arch that built the binary alongside the tag.
func TestVersionIncludesToolchainAndPlatform(t *testing.T) {
	out, err := runRoot(t, []string{"version"})
	if err != nil {
		t.Fatalf("version: %v", err)
	}
	for _, want := range []string{runtime.Version(), runtime.GOOS, runtime.GOARCH} {
		if !strings.Contains(out, want) {
			t.Errorf("output = %q, want it to contain %q", out, want)
		}
	}
}

// TestVersionRejectsArgs: NoArgs is enforced like every other bare leaf.
func TestVersionRejectsArgs(t *testing.T) {
	if _, err := runRoot(t, []string{"version", "extra"}); err == nil {
		t.Error("version with an argument: want an error, got nil")
	}
}

// TestBashEnvGivenToEnvFlag is the other half of the migration story: pointing
// -e at a legacy bash file must say it is not YAML and name the converter.
func TestBashEnvGivenToEnvFlag(t *testing.T) {
	src := writeBashEnv(t)
	_, err := runRoot(t, []string{"broker", "status", "-e", src, "--platform", "kubernetes"})
	if err == nil {
		t.Fatal("a bash env file should not load")
	}
	for _, want := range []string{"not valid YAML", "this looks like a legacy bash env file", "solace-util convert"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not mention %q", err.Error(), want)
		}
	}
}

func TestExecute(t *testing.T) {
	oldArgs := os.Args
	defer func() { os.Args = oldArgs }()
	os.Args = []string{"solace-util", "--help"}
	var err error
	captureStdout(t, func() { err = Execute() })
	if err != nil {
		t.Fatalf("Execute(--help) err = %v, want nil", err)
	}
}

// TestK8sConfirmDeclined covers the no-terminal branch of every removal: a run with no
// terminal and no --no-prompt must fail with an error naming the flag and issue zero
// cluster calls -- the actual safety default.
//
// There is one remove per noun now: the secrets and namespace steps that used to be their
// own commands are folded into `broker remove`. The property they were here to protect is
// unchanged and is the single worst outcome in the tree -- an unattended run reaching
// kubectl and deleting a namespace holding more than this env file put there -- but it is
// now guarded structurally as well: the namespace is only offered when nothing else is left
// in it (TestRemoveKeepsAnOccupiedNamespace).
func TestK8sConfirmDeclined(t *testing.T) {
	cases := []struct {
		name string
		args []string
	}{
		{"remove broker declined", []string{"broker", "remove", "--platform", "kubernetes"}},
		{"remove broker --delete-data declined", []string{"broker", "remove", "--delete-data", "--platform", "kubernetes"}},
		{"remove operator declined", []string{"operator", "remove", "--platform", "kubernetes"}},
		{"remove operator --delete-crd declined", []string{"operator", "remove", "--delete-crd", "--platform", "kubernetes"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out, err := runRootWith(t, withEnv(tc.args...), func(a *App) {
				a.Interactive = func() bool { return false }
				echoRunner(a)
			})
			if err == nil || !strings.Contains(err.Error(), "pass --no-prompt instead") {
				t.Fatalf("%s err = %v, want one naming --no-prompt", tc.name, err)
			}
			if strings.Contains(out, "+ kubectl") {
				t.Errorf("%s stdout = %q, want no kubectl echo (refused)", tc.name, out)
			}
		})
	}
}

// TestK8sPromptsNameNamespaceAndContext covers H5. A Kubernetes prompt used to
// name the broker and nothing else, leaving the two facts that decide blast
// radius unsaid: the namespace (in the env file, but not in the question, so an
// operator with several env files open had nothing to check it against) and the
// kubeconfig context, which is not in the env file AT ALL -- it alone decides
// which CLUSTER the call lands in, so a file saying "dev" against a context that
// drifted to prod reads exactly the same.
//
// With no terminal the prompt is never written, so the same facts are read off the Gate
// error that names the target instead. The context is injected here the way the runner
// and the interactive seam are:
// announceKubeContext resolves it from `kubectl config current-context` during
// load, which a test-supplied runner deliberately skips.
func TestK8sPromptsNameNamespaceAndContext(t *testing.T) {
	cases := []struct {
		name string
		args []string
		want []string
	}{
		// The context is QUOTED: it comes from `kubectl config current-context`, not
		// from the env file, and this lands in a prompt an operator reads before
		// destroying something.
		{"remove broker", []string{"broker", "remove"}, []string{"broker dev-broker", "namespace solace", `context "prod-cluster"`}},
		// The operator is cluster-scoped and lives in ITS OWN namespace, so this
		// prompt must not repeat the broker's -- naming the wrong location is
		// worse than naming none.
		{"remove operator", []string{"operator", "remove"}, []string{"operator in namespace pubsubplus-operator-system", `context "prod-cluster"`}},
		{"restart broker", []string{"broker", "restart"}, []string{"namespace solace", `context "prod-cluster"`}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			args := append(append([]string{}, tc.args...), "--platform", "kubernetes")
			_, err := runRootWith(t, withEnv(args...), func(a *App) {
				a.Interactive = func() bool { return false } // refuses, but the error still names the target
				a.kubeContext = "prod-cluster"
				echoRunner(a)
			})
			if err == nil {
				t.Fatalf("%s err = nil, want the no-terminal refusal", tc.name)
			}
			for _, want := range tc.want {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("%s refusal = %q, want it to name %q", tc.name, err, want)
				}
			}
		})
	}
}

// TestK8sPromptsOmitAnUnknownContext pins the other half: when the context could
// not be resolved (no kubeconfig current-context, or a non-Kubernetes run) the
// clause is dropped entirely. A prompt reading "(context )" would be worse than
// one that never mentioned it.
func TestK8sPromptsOmitAnUnknownContext(t *testing.T) {
	_, err := runRootWith(t, withEnv("broker", "remove", "--platform", "kubernetes"), func(a *App) {
		a.Interactive = func() bool { return false }
		echoRunner(a) // leaves kubeContext empty, as a real unresolved lookup does
	})
	if err == nil {
		t.Fatal("remove broker err = nil, want the no-terminal refusal")
	}
	if !strings.Contains(err.Error(), "namespace solace") {
		t.Errorf("refusal = %q, want it to still name the namespace", err)
	}
	if strings.Contains(err.Error(), "context") {
		t.Errorf("refusal = %q, want no context clause when none was resolved", err)
	}
}

// TestK8sRestartRollsOrTargetsOnePod is the regression guard for the CRITICAL
// distinction H2 depends on: opK8sRestart must keep reading app.pod RAW rather
// than through podRole, because podRole's empty-defaults-to-primary would
// silently turn "restart every pod" into "restart the primary pod alone". With
// --pod unset every pod (monitor, backup, primary) is bounced in that order;
// with --pod set, only that one pod is. env/sample.yaml (withEnv) is HA and
// names the broker "dev-broker", so its pods are dev-broker-pubsubplus-<p|b|m>-0.
func TestK8sRestartRollsOrTargetsOnePod(t *testing.T) {
	t.Run("no --pod rolls every pod", func(t *testing.T) {
		out, err := runRootWith(t, append(withEnv("broker", "restart", "--no-prompt"), "--platform", "kubernetes"), echoRunner)
		if err != nil {
			t.Fatalf("restart broker err = %v, want nil", err)
		}
		for _, pod := range []string{"dev-broker-pubsubplus-m-0", "dev-broker-pubsubplus-b-0", "dev-broker-pubsubplus-p-0"} {
			if !strings.Contains(out, pod) {
				t.Errorf("restart broker stdout = %q, want a rolling restart touching %s", out, pod)
			}
		}
	})
	t.Run("--pod backup restarts only that pod", func(t *testing.T) {
		out, err := runRootWith(t, append(withEnv("broker", "restart", "--pod", "backup", "--no-prompt"),
			"--platform", "kubernetes"), echoRunner)
		if err != nil {
			t.Fatalf("restart broker --pod backup err = %v, want nil", err)
		}
		if !strings.Contains(out, "dev-broker-pubsubplus-b-0") {
			t.Errorf("restart broker --pod backup stdout = %q, want the backup pod restarted", out)
		}
		for _, pod := range []string{"dev-broker-pubsubplus-m-0", "dev-broker-pubsubplus-p-0"} {
			if strings.Contains(out, pod) {
				t.Errorf("restart broker --pod backup stdout = %q, want no other pod touched (%s)", out, pod)
			}
		}
	})
}

// TestK8sRestartConfirmGate covers opK8sRestart's confirmation gate: a run with no
// terminal and no --no-prompt must bounce nothing and fail naming the flag, whether
// restarting every pod or a single one, and a bad role is rejected before any prompt is
// even possible.
func TestK8sRestartConfirmGate(t *testing.T) {
	t.Run("restart broker (all) declined (no --no-prompt)", func(t *testing.T) {
		out, err := runRootWith(t, withEnv("broker", "restart", "--platform", "kubernetes"), func(a *App) {
			a.Interactive = func() bool { return false }
			echoRunner(a)
		})
		if err == nil || !strings.Contains(err.Error(), "pass --no-prompt instead") {
			t.Fatalf("restart broker refused err = %v, want one naming --no-prompt", err)
		}
		if strings.Contains(out, "+ kubectl") {
			t.Errorf("restart broker declined stdout = %q, want no kubectl echo", out)
		}
	})
	t.Run("restart broker one role declined (no --no-prompt)", func(t *testing.T) {
		out, err := runRootWith(t, withEnv("broker", "restart", "--pod", "backup", "--platform", "kubernetes"), func(a *App) {
			a.Interactive = func() bool { return false }
			echoRunner(a)
		})
		if err == nil || !strings.Contains(err.Error(), "pass --no-prompt instead") {
			t.Fatalf("restart broker --pod backup refused err = %v, want one naming --no-prompt", err)
		}
		if strings.Contains(out, "+ kubectl") {
			t.Errorf("restart broker --pod backup declined stdout = %q, want no kubectl echo", out)
		}
	})
	t.Run("bad role rejected before any prompt", func(t *testing.T) {
		_, err := runRoot(t, withEnv("broker", "restart", "--pod", "bogus", "--platform", "kubernetes"))
		if err == nil || !strings.Contains(err.Error(), "invalid node role") {
			t.Fatalf("restart broker --pod bogus err = %v, want 'invalid node role'", err)
		}
	})
}

// TestCtrConfirmDeclined covers opCtrRemoveBroker's confirm-declined branch, the
// container-side counterpart of TestK8sConfirmDeclined: a removal with no terminal and
// no --no-prompt must fail naming the flag and issue zero runtime calls.
func TestCtrConfirmDeclined(t *testing.T) {
	path := writeCtrStandaloneEnv(t)
	out, err := runRootWith(t, []string{"broker", "remove", "--env", path, "--platform", "docker"}, func(a *App) {
		a.Interactive = func() bool { return false }
		echoRunner(a)
	})
	if err == nil || !strings.Contains(err.Error(), "pass --no-prompt instead") {
		t.Fatalf("docker remove broker refused err = %v, want one naming --no-prompt", err)
	}
	if strings.Contains(out, "+ docker") {
		t.Errorf("docker remove broker declined stdout = %q, want no docker echo", out)
	}
}

// TestCtrRestartConfirmGate covers opCtrRestartBroker's confirmAction gate, the
// container-side counterpart of TestK8sRestartConfirmGate: a run with no terminal and no
// --no-prompt must bounce nothing and fail naming the flag, and --no-prompt must issue
// the restart, on both docker and podman.
func TestCtrRestartConfirmGate(t *testing.T) {
	path := writeCtrStandaloneEnv(t)
	cases := []struct {
		platform  string
		wantEcho  string
		noPrompt  bool
		wantIssue bool
	}{
		{"docker", "+ docker", false, false},
		{"docker", "+ docker", true, true},
		{"podman", "+ systemctl", false, false},
		{"podman", "+ systemctl", true, true},
	}
	for _, tc := range cases {
		name := fmt.Sprintf("%s restart broker no-prompt=%v", tc.platform, tc.noPrompt)
		t.Run(name, func(t *testing.T) {
			args := []string{"broker", "restart", "--env", path, "--platform", tc.platform}
			if tc.noPrompt {
				args = append(args, "--no-prompt")
			}
			out, err := runRootWith(t, args, func(a *App) {
				a.Interactive = func() bool { return false }
				echoRunner(a)
			})
			if tc.noPrompt && err != nil {
				t.Fatalf("%s err = %v, want nil", name, err)
			}
			if !tc.noPrompt && (err == nil || !strings.Contains(err.Error(), "pass --no-prompt instead")) {
				t.Fatalf("%s err = %v, want one naming --no-prompt", name, err)
			}
			gotIssue := strings.Contains(out, tc.wantEcho)
			if gotIssue != tc.wantIssue {
				t.Errorf("%s stdout = %q, want issued=%v (%q)", name, out, tc.wantIssue, tc.wantEcho)
			}
		})
	}
}

// TestAPipeIsRefusedAndNeverRead is the decided rule, stated end to end on the production
// path (no seams): a stdin that is a pipe is not a terminal, so a destructive
// confirmation without --no-prompt fails at once with an error naming the flag. The
// question is not written and the pipe is not read -- the reply waiting in it is still
// there afterwards -- so a stale `yes |` can never approve anything.
//
// This replaces TestPromptAsksWhenStdinIsNotATTY, which pinned the opposite: that a pipe
// carrying a reply was as good as a console. It stays a non-terminal here for the same
// reason the old code gave up on /dev/tty -- a mintty-style shell hands over a pipe, and
// the operator there passes --no-prompt.
func TestAPipeIsRefusedAndNeverRead(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe: %v", err)
	}
	defer r.Close()
	if _, err := w.WriteString("y\n"); err != nil {
		t.Fatalf("write answer: %v", err)
	}
	w.Close()
	old := os.Stdin
	os.Stdin = r
	defer func() { os.Stdin = old }()

	a := &App{} // no seams: the production path, end to end
	if a.prompter().Terminal() {
		t.Fatal("a pipe on stdin counts as a terminal, want false")
	}

	var ok bool
	var gateErr error
	stderrText := captureStderr(t, func() { ok, gateErr = confirmAction(a, "Overwrite", "overwrite", "out.cli") })
	if ok {
		t.Error(`confirmAction on a pipe holding "y" = true, want false`)
	}
	if gateErr == nil || !strings.Contains(gateErr.Error(), "pass --no-prompt instead") ||
		!strings.Contains(gateErr.Error(), "overwrite out.cli") {
		t.Errorf("err = %v, want the Gate error for the overwrite naming --no-prompt", gateErr)
	}
	if strings.Contains(stderrText, "Overwrite out.cli?") {
		t.Errorf("the question was written to a stream nobody can answer on: %q", stderrText)
	}
	left, err := io.ReadAll(r)
	if err != nil || string(left) != "y\n" {
		t.Errorf("the pipe holds %q (err %v), want the untouched \"y\\n\": a pipe must never be read", left, err)
	}
}

// TestUnansweredPromptStillRefuses covers end of input AT a terminal: the question is
// asked and the input ends before a reply, which is an error with the cause
// "reading input: EOF" and the flag named -- not a quiet "no" and not an exit 0.
func TestUnansweredPromptStillRefuses(t *testing.T) {
	a := &App{Interactive: func() bool { return true }, PromptIn: strings.NewReader("")}
	var ok bool
	var gateErr error
	stderrText := captureStderr(t, func() { ok, gateErr = confirmAction(a, "Overwrite", "overwrite", "out.cli") })
	if ok {
		t.Error("confirmAction with nobody to answer = true, want false")
	}
	if !strings.Contains(stderrText, "Overwrite out.cli?") {
		t.Errorf("the question was not asked before failing: %q", stderrText)
	}
	if gateErr == nil || !strings.Contains(gateErr.Error(), "reading input: EOF") ||
		!strings.Contains(gateErr.Error(), "pass --no-prompt instead") {
		t.Errorf("err = %v, want the unanswered Gate error naming --no-prompt", gateErr)
	}

	// A nil App has always been tolerated by the confirm helpers; keep it that way.
	var nilApp *App
	if nilApp.prompter() == nil {
		t.Error("(*App)(nil).prompter() = nil, want a Prompter over the default seams")
	}
}

// TestPromptKeepsBufferedAnswersForLaterQuestions covers a command that asks TWO
// questions in one run, which `broker remove --delete-data` does.
//
// A fresh bufio.Reader per question would discard every byte it had buffered past the
// newline it returned, and a pipe delivers `y\nyes\n` in ONE read -- so the second question
// would see EOF. The shared Prompter's one reader, memoised on the App, is the fix; this
// asserts the second answer survives the first question. It is kept here, and not left to
// the confirm package's own tests, because the memoisation on the App is this package's.
func TestPromptKeepsBufferedAnswersForLaterQuestions(t *testing.T) {
	// deleteLayer is what RAISES confirmLayer's question at all (see confirmLayer).
	a := &App{
		Interactive: func() bool { return true },
		PromptIn:    strings.NewReader("y\nyes\n"),
		deleteLayer: true,
	}

	var first, second bool
	var err1, err2 error
	_ = captureStderr(t, func() {
		first, err1 = confirmAction(a, "Delete", "delete", "broker x")
		second, err2 = confirmLayer(a, layerData)
	})
	if err1 != nil || err2 != nil {
		t.Fatalf("errs = %v, %v, want nil", err1, err2)
	}
	if !first {
		t.Error(`first question answered "y" = false, want true`)
	}
	if !second {
		t.Error(`second question answered "yes" = false, want true -- the answer was buffered away by the first`)
	}
}

// TestPromptSeamsBeatStdin pins the precedence the ~200 wiring tests depend on: an App
// carrying explicit Interactive/PromptIn seams must never touch os.Stdin, or a test
// would inherit whatever the suite happens to be launched from. TestMain leaves stdin on
// a closed pipe, which is not a terminal, so a Prompter that ignored the seam would
// refuse here.
func TestPromptSeamsBeatStdin(t *testing.T) {
	a := &App{Interactive: func() bool { return true }, PromptIn: strings.NewReader("y\n")}
	if !a.prompter().Terminal() {
		t.Error("prompter ignored App.Interactive: stdin is not a terminal under TestMain")
	}
	var ok bool
	var err error
	_ = captureStderr(t, func() { ok, err = confirmAction(a, "Overwrite", "overwrite", "out.cli") })
	if err != nil || !ok {
		t.Errorf("confirmAction through the App seams = (%v, %v), want (true, nil)", ok, err)
	}
}

// TestCtrManagerConfirmWiring covers confirmRedeploy's wiring into ctrManager: a
// regression here (ctrManager forgetting to set m.Confirm, or the gate losing its
// no-terminal refusal) would silently let a non-interactive deploy bounce a live broker
// container unattended. It drives the closure through the App's Interactive seam rather
// than the ambient os.Stdin, so the outcome is deterministic on any host. With no
// terminal and no --no-prompt the question cannot be asked and is an error naming the
// flag; --no-prompt answers yes without asking.
func TestCtrManagerConfirmWiring(t *testing.T) {
	a := &App{Interactive: func() bool { return false }}
	m := ctrManager(a)
	if m.Confirm == nil {
		t.Fatal("ctrManager did not wire Manager.Confirm")
	}
	yes, err := m.Confirm("restart now?")
	if yes || err == nil || !strings.Contains(err.Error(), "pass --no-prompt instead") ||
		!strings.Contains(err.Error(), "the redeploy") {
		t.Errorf("Confirm (non-interactive) = (%v, %v), want (false, an error naming --no-prompt)", yes, err)
	}
	if code := exitcode.Code(err); code != 1 {
		t.Errorf("the refusal exits %d, want 1", code)
	}

	a = &App{Interactive: func() bool { return false }, noPrompt: true}
	if yes, err := ctrManager(a).Confirm("restart now?"); !yes || err != nil {
		t.Errorf("Confirm (--no-prompt) = (%v, %v), want (true, nil)", yes, err)
	}

	for _, tc := range []struct {
		reply string
		want  bool
	}{{"y\n", true}, {"n\n", false}} {
		a = &App{Interactive: func() bool { return true }, PromptIn: strings.NewReader(tc.reply)}
		var yes bool
		var err error
		captureStdout(t, func() { yes, err = ctrManager(a).Confirm("restart now?") })
		if yes != tc.want || err != nil {
			t.Errorf("Confirm (terminal, %q) = (%v, %v), want (%v, nil)", tc.reply, yes, err, tc.want)
		}
	}
}

// ctrRedeployApp builds an App over a fake runner that reports this deployment's
// container as RUNNING and created from some other deploy: docker's `ps` lists it and its
// `container inspect` carries a stale deploy label, podman's unit is active and the store
// holds no label. Either way a deploy has something to restart, so it must ask.
//
// The Manager is built the way the CLI builds it (ctrManager), then pointed at a temp
// quadlet directory and past the euid guard, so nothing here can touch the real host.
func ctrRedeployApp(t *testing.T, p config.Platform) (*App, *container.Manager, *runnertest.Fake) {
	t.Helper()
	cfg, err := config.Load(writeCtrStandaloneEnv(t), p)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	name := cfg.ContainerBlock(p).Name
	cfg.Podman.QuadletDir = t.TempDir()
	rr := opFake(ops{output: func(c opCall) []byte {
		switch {
		case c.name == "systemctl" && opArgvMatch(c, "is-active"):
			return []byte("active\n")
		case c.name == "systemctl" && opArgvMatch(c, "ExecStart"):
			return []byte("ExecStart={ path=/usr/bin/podman ; argv[]=/usr/bin/podman run ; ignore_errors=no }\n")
		case opArgvMatch(c, "inspect") && p == config.Docker:
			return []byte(`[{"Name": "/` + name + `", "State": {"Running": true}, "Config": {"Image": "i",` +
				` "Labels": {"` + render.DeployDigestLabel + `": "stale"}}}]`)
		case opArgvMatch(c, "status=running"):
			return []byte(name + "\timg\tUp 1 hour\n")
		}
		return nil
	}})
	a := &App{Cfg: cfg, Platform: p, Runner: rr, Interactive: func() bool { return false },
		ProgramResolver: func(program string) (string, error) { return "/usr/bin/" + filepath.Base(program), nil }}
	m := ctrManager(a)
	m.Geteuid = func() int { return -1 }
	return a, m, rr
}

// hostPrepCall is the first recorded call that is part of the host preparation of a deploy
// (mkdir, chmod, chown, podman unshare, loginctl enable-linger, a registry login), or "" when
// there is none: what a refused redeploy question must not have run.
func hostPrepCall(rr *runnertest.Fake) string {
	for _, c := range opCalls(rr) {
		if c.name == "mkdir" || c.name == "chmod" || c.name == "chown" ||
			opArgvMatch(c, "unshare") || opArgvMatch(c, "enable-linger") || slices.Contains(c.args, "login") {
			return c.name + " " + strings.Join(c.args, " ")
		}
	}
	return ""
}

// TestCtrRedeployGate is the redeploy rule through the CLI's own wiring, on both
// platforms: a deploy that would restart or recreate a running broker because something
// changed (1) with no terminal and no flag fails, exit 1, naming --no-prompt, and changes
// nothing; (2) with --no-prompt applies it without asking; (3) at a terminal asks, and a
// "no" changes nothing and is not an error; (4) with --restart applies it without asking.
func TestCtrRedeployGate(t *testing.T) {
	// An exact argument, not a substring: the project directory in a compose argv is a
	// temp path named after the test.
	ran := func(rr *runnertest.Fake, token string) bool {
		for _, c := range opCalls(rr) {
			for _, a := range c.args {
				if a == token {
					return true
				}
			}
		}
		return false
	}
	applied := func(rr *runnertest.Fake, p config.Platform) bool {
		if p == config.Docker {
			return ran(rr, "up")
		}
		return ran(rr, "restart")
	}
	for _, p := range []config.Platform{config.Docker, config.Podman} {
		t.Run(string(p)+" no terminal fails naming --no-prompt", func(t *testing.T) {
			_, m, rr := ctrRedeployApp(t, p)
			var err error
			captureStdout(t, func() { err = m.Deploy(bg(), config.Primary) })
			if err == nil || !strings.Contains(err.Error(), "pass --no-prompt instead") {
				t.Fatalf("Deploy err = %v, want one naming --no-prompt", err)
			}
			if code := exitcode.Code(err); code != 1 {
				t.Errorf("exit code = %d, want 1", code)
			}
			if applied(rr, p) || ran(rr, "create") || ran(rr, "daemon-reload") {
				t.Errorf("a refused question must change nothing:\n%s", dumpCalls(rr))
			}
			if line := hostPrepCall(rr); line != "" {
				t.Errorf("a refused question must leave the host unprepared, but %s ran:\n%s", line, dumpCalls(rr))
			}
			if _, statErr := os.Stat(filepath.Join(m.Cfg.Podman.QuadletDir, m.Cfg.ContainerBlock(p).Name+".container")); statErr == nil {
				t.Error("a refused question must not write the unit")
			}
		})
		t.Run(string(p)+" --no-prompt approves", func(t *testing.T) {
			a, m, rr := ctrRedeployApp(t, p)
			a.noPrompt = true
			var err error
			captureStdout(t, func() { err = m.Deploy(bg(), config.Primary) })
			if err != nil {
				t.Fatalf("Deploy: %v", err)
			}
			if !applied(rr, p) {
				t.Errorf("--no-prompt should apply the change:\n%s", dumpCalls(rr))
			}
		})
		t.Run(string(p)+" a no at the terminal changes nothing", func(t *testing.T) {
			a, m, rr := ctrRedeployApp(t, p)
			a.Interactive = func() bool { return true }
			a.PromptIn = strings.NewReader("n\n")
			var err error
			captureStdout(t, func() { err = m.Deploy(bg(), config.Primary) })
			if !errors.Is(err, engine.ErrDeclined) {
				t.Fatalf("Deploy err = %v, want the declined error", err)
			}
			if applied(rr, p) || ran(rr, "create") || ran(rr, "daemon-reload") {
				t.Errorf("a \"no\" must change nothing:\n%s", dumpCalls(rr))
			}
			if line := hostPrepCall(rr); line != "" {
				t.Errorf("a \"no\" must leave the host unprepared, but %s ran:\n%s", line, dumpCalls(rr))
			}
		})
		t.Run(string(p)+" a yes at the terminal applies", func(t *testing.T) {
			a, m, rr := ctrRedeployApp(t, p)
			a.Interactive = func() bool { return true }
			a.PromptIn = strings.NewReader("y\n")
			var err error
			captureStdout(t, func() { err = m.Deploy(bg(), config.Primary) })
			if err != nil || !applied(rr, p) {
				t.Fatalf("Deploy = %v, applied=%v, want the change applied:\n%s", err, applied(rr, p), dumpCalls(rr))
			}
		})
		t.Run(string(p)+" --restart approves without a terminal", func(t *testing.T) {
			a, m, rr := ctrRedeployApp(t, p)
			a.restart = true
			m.RestartApproved = a.restart // ctrManager has already run; the flag is read when it builds
			var err error
			captureStdout(t, func() { err = m.Deploy(bg(), config.Primary) })
			if err != nil || !applied(rr, p) {
				t.Fatalf("Deploy = %v, applied=%v, want the change applied:\n%s", err, applied(rr, p), dumpCalls(rr))
			}
		})
	}
}

// TestCtrManagerReadsTheRestartFlag: ctrManager hands --restart to the Manager, which is
// what pre-approves a redeploy.
func TestCtrManagerReadsTheRestartFlag(t *testing.T) {
	if ctrManager(&App{}).RestartApproved {
		t.Error("RestartApproved is set without --restart")
	}
	if !ctrManager(&App{restart: true}).RestartApproved {
		t.Error("--restart must reach the Manager as RestartApproved")
	}
}

// TestCtrDeployEchoesTheProjectDirectory: the compose file goes in on stdin, and compose is
// anchored at the env file's own directory, so relative paths resolve the same wherever
// the tool is run from. A preview shows it, asks nothing and writes nothing. The line is
// built with runner.Quote, as the echo builds it, because a Windows temp directory holds
// backslashes and the echo single-quotes it there.
func TestCtrDeployEchoesTheProjectDirectory(t *testing.T) {
	path := writeCtrStandaloneEnv(t)
	out, err := runRootWith(t, []string{"broker", "deploy", "--platform", "docker", "--env", path},
		func(a *App) { a.Interactive = func() bool { return false }; echoRunner(a) })
	if err != nil {
		t.Fatalf("deploy over echo: %v", err)
	}
	want := "+ " + runner.Quote("docker", "compose", "-f", "-", "-p", "solace-event-brokers",
		"--project-directory", filepath.Dir(path), "up", "-d")
	if !strings.Contains(out, want) {
		t.Errorf("echo should show %q:\n%s", want, out)
	}
	if strings.Contains(out, smokeAdminPass) {
		t.Errorf("the echo leaked the admin password:\n%s", out)
	}
}

// TestDeployNoPromptIsRegisteredOnEveryPlatform: --no-prompt answers the redeploy question
// on docker and podman and the restart for a renewed certificate on Kubernetes, so the
// command takes it on every platform and its usage is not scoped to one.
func TestDeployNoPromptIsRegisteredOnEveryPlatform(t *testing.T) {
	cmd := findCmd(t, newRootCmd(&App{}), "broker", "deploy")
	f := cmd.Flags().Lookup("no-prompt")
	if f == nil {
		t.Fatal("broker deploy has no --no-prompt")
	}
	if strings.Contains(f.Usage, "only)") {
		t.Errorf("--no-prompt usage = %q, want it not scoped to a platform", f.Usage)
	}
	path := writePlatformEnv(t, config.K8s, config.Docker, config.Podman)
	for _, p := range []config.Platform{config.K8s, config.Docker, config.Podman} {
		_, err := runRootWith(t, []string{"broker", "deploy", "--no-prompt", "--platform", string(p), "--env", path},
			func(a *App) { a.Interactive = func() bool { return false }; echoRunner(a) })
		if err != nil {
			t.Errorf("--no-prompt on %s deploy err = %v, want it accepted", p, err)
		}
	}
}

// TestAssertLeaderNoPromptIsAcceptedAndIgnoredOnKubernetes: the flag is the silencer of the
// backup-host question on docker and podman; Kubernetes asks nothing there, and takes the
// flag as every command that takes it does -- it changes nothing.
func TestAssertLeaderNoPromptIsAcceptedAndIgnoredOnKubernetes(t *testing.T) {
	path := writePlatformEnv(t, config.K8s, config.Docker, config.Podman)
	run := func(extra ...string) string {
		out, err := runRootWith(t, append([]string{"broker", "perform", "assert-leader", "--platform", "kubernetes",
			"--env", path}, extra...), func(a *App) { a.Interactive = func() bool { return false }; echoRunner(a) })
		if err != nil {
			t.Fatalf("assert-leader %v err = %v, want nil", extra, err)
		}
		return out
	}
	if without, with := run(), run("--no-prompt"); without != with {
		t.Errorf("--no-prompt changed what assert-leader does on kubernetes:\n--- without\n%s\n--- with\n%s", without, with)
	}
}

// TestK8sLoginOutcomes covers k8sLogin's two real, distinct SEMP outcomes -- a
// transport failure (error propagates) vs. a successful login (nil) -- which
// runner.Echo's fixed (nil, nil) OutputInput return can never produce; every
// existing test only reaches the "no HTTP response" failure-but-not-error branch.
func TestK8sLoginOutcomes(t *testing.T) {
	cfg, err := config.Load(writeStandaloneEnv(t), config.K8s)
	if err != nil {
		t.Fatalf("load standalone env: %v", err)
	}
	t.Run("SEMP login succeeds", func(t *testing.T) {
		rr := opFake(ops{output: func(opCall) []byte { return []byte("HTTP/1.1 200 OK\r\n\r\n") }})
		a := &App{Cfg: cfg, Platform: config.K8s, Runner: rr}
		var loginErr error
		captureStdout(t, func() { loginErr = k8sLogin(a, k8sOps(a), config.Primary) })
		if loginErr != nil {
			t.Errorf("k8sLogin (canned 200 OK) err = %v, want nil", loginErr)
		}
	})
	t.Run("SEMP transport failure propagates", func(t *testing.T) {
		rr := opFake(ops{fail: opFailOn("curl")})
		a := &App{Cfg: cfg, Platform: config.K8s, Runner: rr}
		var loginErr error
		captureStdout(t, func() { loginErr = k8sLogin(a, k8sOps(a), config.Primary) })
		if loginErr == nil || !strings.Contains(loginErr.Error(), "SEMP request failed") {
			t.Errorf("k8sLogin (transport failure) err = %v, want it to contain 'SEMP request failed'", loginErr)
		}
	})
	// Without semp.adminPass the password comes back out of the admin Secret the broker
	// uses -- here the one kubernetes.secrets.credentials.existing names -- on stdout, and
	// reaches curl on stdin, never argv.
	t.Run("no semp.adminPass reads the admin Secret", func(t *testing.T) {
		noPass := *cfg
		noPass.SEMP.AdminPass = ""
		noPass.K8s.Secrets.Credentials.Existing = "solace-admin-secret"
		rr := opFake(ops{output: func(c opCall) []byte {
			if strings.Contains(strings.Join(c.args, " "), "jsonpath={.data.username_admin_password}") {
				return []byte("czNjcmV0Cg==") // "s3cret\n"
			}
			return []byte("HTTP/1.1 200 OK\r\n\r\n")
		}})
		a := &App{Cfg: &noPass, Platform: config.K8s, Runner: rr}
		var loginErr error
		captureStdout(t, func() { loginErr = k8sLogin(a, k8sOps(a), config.Primary) })
		if loginErr != nil {
			t.Fatalf("k8sLogin err = %v, want nil", loginErr)
		}
		var read, sent bool
		for _, c := range opCalls(rr) {
			argv := strings.Join(c.args, " ")
			if strings.Contains(argv, "s3cret") {
				t.Errorf("the password reached an argv: %+v", c)
			}
			read = read || strings.Contains(argv, "get secret solace-admin-secret -n solace")
			sent = sent || strings.Contains(c.stdin, "admin:s3cret")
		}
		if !read || !sent {
			t.Errorf("want the Secret read and the password on curl's stdin; read=%v sent=%v:\n%s", read, sent, dumpCalls(rr))
		}
	})
	t.Run("a failed Secret read never reaches curl", func(t *testing.T) {
		noPass := *cfg
		noPass.SEMP.AdminPass = ""
		noPass.K8s.Secrets.Credentials.Existing = "solace-admin-secret"
		rr := opFake(ops{fail: opFailOn("secret")})
		a := &App{Cfg: &noPass, Platform: config.K8s, Runner: rr}
		var loginErr error
		captureStdout(t, func() { loginErr = k8sLogin(a, k8sOps(a), config.Primary) })
		if loginErr == nil || !strings.Contains(loginErr.Error(), "solace-admin-secret") {
			t.Errorf("k8sLogin err = %v, want the failed read naming the Secret", loginErr)
		}
		if hasCall(rr, "curl") {
			t.Errorf("no login may be attempted without a password:\n%s", dumpCalls(rr))
		}
	})
}

// TestCtrLoginOutcomes is ctrLogin's half of TestK8sLoginOutcomes.
func TestCtrLoginOutcomes(t *testing.T) {
	cfg, err := config.Load(writeCtrStandaloneEnv(t), config.Docker)
	if err != nil {
		t.Fatalf("load container standalone env: %v", err)
	}
	t.Run("SEMP login succeeds", func(t *testing.T) {
		rr := opFake(ops{output: func(opCall) []byte { return []byte("HTTP/1.1 200 OK\r\n\r\n") }})
		a := &App{Cfg: cfg, Platform: config.Docker, Runner: rr}
		var loginErr error
		captureStdout(t, func() { loginErr = ctrLogin(a, ctrOps(a)) })
		if loginErr != nil {
			t.Errorf("ctrLogin (canned 200 OK) err = %v, want nil", loginErr)
		}
	})
	t.Run("SEMP transport failure propagates", func(t *testing.T) {
		rr := opFake(ops{fail: opFailOn("curl")})
		a := &App{Cfg: cfg, Platform: config.Docker, Runner: rr}
		var loginErr error
		captureStdout(t, func() { loginErr = ctrLogin(a, ctrOps(a)) })
		if loginErr == nil || !strings.Contains(loginErr.Error(), "SEMP request failed") {
			t.Errorf("ctrLogin (transport failure) err = %v, want it to contain 'SEMP request failed'", loginErr)
		}
	})
}

// TestSecretsNeverEchoed is the S3 smoke check: a secret-bearing command over the
// echo seam must show its stdin as a byte count, never the secret value. `check
// semp-login` puts the admin credential on curl's stdin; the login itself fails
// under Echo (no broker), which is fine -- the assertion is purely that the
// password does not reach stdout.
func TestSecretsNeverEchoed(t *testing.T) {
	path := writeStandaloneEnv(t)
	out, _ := runStandalone(t, path, "broker", "perform", "semp-login-check", "--platform", "kubernetes")
	if !strings.Contains(out, "bytes on stdin") {
		t.Errorf("check semp-login stdout = %q, want a 'bytes on stdin' redaction", out)
	}
	if strings.Contains(out, smokeAdminPass) {
		t.Error("check semp-login leaked the admin password to stdout")
	}
}

// TestK8sGenSecretsMissingCertFile covers emitK8sArtifact's GenSecrets error
// return: tls.cert and tls.certKey are configured, so this tool builds the TLS Secret,
// but the referenced cert file cannot be read -- a real broken-reference case, otherwise
// caught only at real deploy time.
func TestK8sGenSecretsMissingCertFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "badcert.yaml")
	content := "redundancy:\n  enabled: false\n" +
		"image:\n  name: solace-pubsub-standard\n  tag: \"10.10.1.128\"\n" +
		"semp:\n  adminPass: " + smokeAdminPass + "\n" +
		"tls:\n" +
		"  cert: " + filepath.ToSlash(filepath.Join(dir, "missing.crt")) + "\n" +
		"  certKey: " + filepath.ToSlash(filepath.Join(dir, "missing.key")) + "\n" +
		"kubernetes:\n" +
		"  name: dev-broker\n" +
		"  namespace: solace\n" +
		"  updateStrategy: automatedRolling\n" +
		"  storage:\n    class: standard\n    msgNodeSize: 30Gi\n"
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write env: %v", err)
	}
	_, err := runRoot(t, []string{"broker", "generate", "--env", path, "--platform", "kubernetes"})
	if err == nil || !strings.Contains(err.Error(), "read tls.cert") {
		t.Fatalf("k8s broker generate (missing cert file) err = %v, want it to wrap the tls.cert read failure", err)
	}
}

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i]
	}
	return s
}

// fakeBinaryOnPath writes an executable stub named base into a fresh directory, puts
// that directory at the front of PATH for this test, and returns the bare name plus the
// absolute path runner.Resolve will find. It makes the announcement assertions hermetic:
// no test host needs kubectl or docker installed, and the expected path is exact rather
// than "something absolute".
func fakeBinaryOnPath(t *testing.T, base string) (name, path string) {
	t.Helper()
	dir := t.TempDir()
	file, body, mode := base, "#!/bin/sh\nexit 0\n", os.FileMode(0o755)
	if runtime.GOOS == "windows" {
		// LookPath resolves a bare name through PATHEXT, which includes .BAT -- the
		// same assumption engine's TestResolveRefusesCurrentDirectory makes.
		file, body, mode = base+".bat", "@echo off\r\nexit /b 0\r\n", 0o666
	}
	path = filepath.Join(dir, file)
	if err := os.WriteFile(path, []byte(body), mode); err != nil {
		t.Fatalf("write fake binary: %v", err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return base, path
}

// TestAnnounceCommandsNamesResolvedBinaries covers the preamble that replaced the
// per-call `exec:` line: the programs an env file chose are resolved and named ONCE, up
// front, so where they are is visible without repeating itself between report lines on
// every command. A cli key that names a program other than the platform's own adds the
// clients' one info line, "running <program> in place of <standard>".
func TestAnnounceCommandsNamesResolvedBinaries(t *testing.T) {
	t.Run("k8s names the cluster CLI and says it is not kubectl", func(t *testing.T) {
		name, path := fakeBinaryOnPath(t, "solace-fake-kube")
		cfg, err := config.Load(writeStandaloneEnv(t), config.K8s)
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		cfg.K8s.CLI = name
		a := &App{Cfg: cfg, Platform: config.K8s}
		got := captureStderr(t, a.announceCommands)
		if want := "    :: using " + name + ": " + path + "\n"; !strings.HasPrefix(got, want) {
			t.Errorf("announcement =\n%q\nwant it to start with\n%q", got, want)
		}
		if want := "running " + name + " in place of kubectl"; strings.Count(got, want) != 1 {
			t.Errorf("announcement =\n%q\nwant the notice %q exactly once", got, want)
		}
	})
	// docker.compose defaults to the plugin, the runtime's own `compose` subcommand, so
	// argv[0] is one binary announced once -- naming it twice would read as two installs.
	t.Run("docker names one binary when compose is derived", func(t *testing.T) {
		name, path := fakeBinaryOnPath(t, "solace-fake-docker")
		cfg, err := config.Load(writeCtrStandaloneEnv(t), config.Docker)
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		cfg.Docker.CLI = name
		a := &App{Cfg: cfg, Platform: config.Docker}
		got := captureStderr(t, a.announceCommands)
		if want := "    :: using " + name + ": " + path + "\n"; strings.Count(got, "using ") != 1 || !strings.HasPrefix(got, want) {
			t.Errorf("announcement =\n%q\nwant one line starting\n%q", got, want)
		}
		if want := "running " + name + " in place of docker"; !strings.Contains(got, want) {
			t.Errorf("announcement =\n%q\nwant the notice %q", got, want)
		}
	})
	// docker.compose: standalone runs the compose v1 binary, docker-compose, beside the
	// runtime: two different binaries, and both locations matter.
	t.Run("docker names a standalone compose binary too", func(t *testing.T) {
		name, path := fakeBinaryOnPath(t, "solace-fake-docker")
		compose, composePath := fakeBinaryOnPath(t, "docker-compose")
		cfg, err := config.Load(writeCtrStandaloneEnv(t), config.Docker)
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		cfg.Docker.CLI = name
		cfg.Docker.Compose = "standalone"
		a := &App{Cfg: cfg, Platform: config.Docker}
		got := captureStderr(t, a.announceCommands)
		want := "    :: using " + name + ": " + path + "\n" +
			"    :: using " + compose + ": " + composePath + "\n"
		if !strings.HasPrefix(got, want) {
			t.Errorf("announcement =\n%q\nwant it to start with\n%q", got, want)
		}
	})
	// podman.cli is the third cli key, new with the clients: the same notice, in place of podman.
	t.Run("podman names its program and says it is not podman", func(t *testing.T) {
		name, path := fakeBinaryOnPath(t, "solace-fake-podman")
		cfg, err := config.Load(writeCtrStandaloneEnv(t), config.Podman)
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		cfg.Podman.CLI = name
		a := &App{Cfg: cfg, Platform: config.Podman}
		got := captureStderr(t, a.announceCommands)
		if want := "    :: using " + name + ": " + path + "\n"; !strings.HasPrefix(got, want) {
			t.Errorf("announcement =\n%q\nwant it to start with\n%q", got, want)
		}
		if want := "running " + name + " in place of podman"; !strings.Contains(got, want) {
			t.Errorf("announcement =\n%q\nwant the notice %q", got, want)
		}
	})
	// The standard program is said nothing about: the notice is for the exception.
	t.Run("the standard program draws no notice", func(t *testing.T) {
		fakeBinaryOnPath(t, "kubectl")
		cfg, err := config.Load(writeStandaloneEnv(t), config.K8s)
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		a := &App{Cfg: cfg, Platform: config.K8s}
		if got := captureStderr(t, a.announceCommands); strings.Contains(got, "in place of") {
			t.Errorf("announcement = %q, want no notice for kubectl itself", got)
		}
	})
	// A name that resolves nowhere is skipped in silence: this is a report, and turning
	// it into a failure would break a command whose runner the operator never reaches.
	// The first real execution still fails with runner.Resolve's own message. The notice
	// is about the key, not the file, so it is still said.
	t.Run("an unresolvable binary is skipped silently", func(t *testing.T) {
		cfg, err := config.Load(writeStandaloneEnv(t), config.K8s)
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		cfg.K8s.CLI = "solace-absent-kube"
		a := &App{Cfg: cfg, Platform: config.K8s}
		if got := captureStderr(t, a.announceCommands); strings.Contains(got, "using ") {
			t.Errorf("announcement = %q, want no `using` line for a binary that resolves nowhere", got)
		}
	})
}

// TestBinaryAnnouncementWiring drives the preamble through the real command tree. The
// stub is named `kubectl` so it is the schema default and no notice is drawn.
//
// The negative half matters as much as the positive: `generate` is documented to need no
// kubectl/docker/podman installed at all, since it never executes anything, and
// resolving one there would contradict the promise.
func TestBinaryAnnouncementWiring(t *testing.T) {
	const marker = "    :: using "

	t.Run("a real run announces before it works", func(t *testing.T) {
		_, path := fakeBinaryOnPath(t, "kubectl")
		env := writeStandaloneEnv(t)
		// The stub answers every call with empty stdout, so `check deploy` fails at
		// the storage-class assertion -- after the announcement, which is what is
		// asserted.
		got := captureStderr(t, func() {
			_, _ = runRoot(t, []string{"validate", "--env", env, "--platform", "kubernetes"})
		})
		if want := marker + "kubectl: " + path; !strings.Contains(got, want) {
			t.Errorf("stderr = %q, want it to carry %q", got, want)
		}
	})
	t.Run("nothing is announced where nothing executes", func(t *testing.T) {
		fakeBinaryOnPath(t, "kubectl")
		env := writeStandaloneEnv(t)
		for _, args := range [][]string{
			{"broker", "generate"},
			{"operator", "generate"},
		} {
			full := append(append([]string{}, args...), "--env", env, "--platform", "kubernetes")
			got := captureStderr(t, func() { _, _ = runRoot(t, full) })
			if strings.Contains(got, marker) {
				t.Errorf("%v announced a binary it never runs: %q", args, got)
			}
		}
	})
}

// TestVerboseFlagTracesEveryCommand: -v is the opt-in per-call trail that replaced the
// unconditional `exec:` line. It answers "what exactly did this run issue?", which the
// once-per-binary preamble deliberately does not.
func TestVerboseFlagTracesEveryCommand(t *testing.T) {
	fakeBinaryOnPath(t, "kubectl")
	env := writeStandaloneEnv(t)

	traced := captureStderr(t, func() {
		_, _ = runRoot(t, []string{"validate", "-v", "--env", env, "--platform", "kubernetes"})
	})
	if !strings.Contains(traced, "    :: exec: ") || !strings.Contains(traced, "version -o json") {
		t.Errorf("-v stderr = %q, want a `    :: exec: <path> version -o json` line", traced)
	}
	// The default run stays quiet per call: the preamble already named the binary.
	quiet := captureStderr(t, func() {
		_, _ = runRoot(t, []string{"validate", "--env", env, "--platform", "kubernetes"})
	})
	if strings.Contains(quiet, "    :: exec: ") {
		t.Errorf("a run without -v traced its commands: %q", quiet)
	}
	// And it is a no-op with the test-only echo seam installed too, where Echo
	// already prints every command it would run -- passing both must still work
	// rather than fight.
	out, err := runRootWith(t, []string{"validate", "-v", "--env", env, "--platform", "kubernetes"}, echoRunner)
	if err != nil {
		t.Fatalf("echoRunner + -v: %v", err)
	}
	if !strings.Contains(out, "+ kubectl version -o json") {
		t.Errorf("echoRunner + -v stdout = %q, want the echoed command", out)
	}
}

// TestConfigureServerCertsRefusesASecretItDoesNotOwn pins the three-way routing. Keying
// the Secret branch on ManagesTLSSecret sent a bring-your-own deployment down the pod-exec
// CLI path, where it died on a generic "tls.cert and tls.certKey must both be set" --
// pointing the operator at fields that, if they set them, would make this tool overwrite a
// cert-manager Secret. The named Secret is what selects the Secret route; whether we can
// rebuild it is UpdateServerCertSecret's question.
// TestRemoveServerCertsOverTheCLI covers the direction that was a loud placeholder until
// `no ssl server-certificate` was confirmed. Three properties, all of them the reason the
// command was held back:
//
//   - it runs the confirmed form, not something adjacent to it;
//   - it ASKS first, because it takes TLS down on a live broker, and --no-prompt is the
//     one way to answer that unattended;
//   - declining touches the broker in no way at all.
func TestRemoveServerCertsOverTheCLI(t *testing.T) {
	path := writeCtrStandaloneEnv(t)

	t.Run("--no-prompt runs the confirmed CLI form", func(t *testing.T) {
		out, err := runCtr(t, path, "broker", "configure", "server-certs", "--remove",
			"--no-prompt", "--platform", "docker")
		if err != nil {
			t.Fatalf("configure server-certs --remove err = %v, want nil", err)
		}
		if !strings.Contains(out, "remove-server-certs") {
			t.Errorf("output does not show the removal script being run:\n%s", out)
		}
	})

	t.Run("declining changes nothing", func(t *testing.T) {
		out, err := runRootWith(t,
			[]string{"broker", "configure", "server-certs", "--remove", "--env", path, "--platform", "docker"},
			func(a *App) {
				a.Interactive = func() bool { return true }
				a.PromptIn = strings.NewReader("n\n")
				echoRunner(a)
			})
		if err != nil {
			t.Fatalf("declining must not be an error: %v", err)
		}
		if strings.Contains(out, "remove-server-certs") {
			t.Errorf("a declined removal must issue nothing:\n%s", out)
		}
	})

	t.Run("no terminal and no --no-prompt fails and keeps the certificate", func(t *testing.T) {
		out, err := runRootWith(t,
			[]string{"broker", "configure", "server-certs", "--remove", "--env", path, "--platform", "docker"},
			func(a *App) {
				a.Interactive = func() bool { return false }
				echoRunner(a)
			})
		if err == nil || !strings.Contains(err.Error(), "pass --no-prompt instead") {
			t.Fatalf("an unanswerable prompt must fail naming --no-prompt, got %v", err)
		}
		if strings.Contains(out, "remove-server-certs") {
			t.Error("a removal nobody could confirm must not run")
		}
	})
}

// TestRemoveProductKeysOverTheCLI covers the last direction that was a placeholder.
// `no product-key <key>` can leave the broker UNLICENSED -- an outage whose cause points
// nowhere near the command that caused it -- so the same gate the server-certificate
// removal takes applies here, and the same three properties are asserted.
func TestRemoveProductKeysOverTheCLI(t *testing.T) {
	path := filepath.Join(t.TempDir(), "keys.yaml")
	content := "redundancy:\n  enabled: false\n" +
		"image:\n  name: solace-pubsub-standard\n  tag: \"10.10.1.128\"\n" +
		"semp:\n  adminPass: " + smokeAdminPass + "\n" +
		"broker:\n  productKeys:\n  - KEY-ONE\n" +
		"docker: {}\n"
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write env: %v", err)
	}

	t.Run("--no-prompt revokes every configured key", func(t *testing.T) {
		out, err := runCtr(t, path, "broker", "configure", "product-keys", "--remove",
			"--no-prompt", "--platform", "docker")
		if err != nil {
			t.Fatalf("configure product-keys --remove err = %v, want nil", err)
		}
		if !strings.Contains(out, "remove-product-keys") {
			t.Errorf("output does not show the revocation script being run:\n%s", out)
		}
	})

	t.Run("declining changes nothing", func(t *testing.T) {
		out, err := runRootWith(t,
			[]string{"broker", "configure", "product-keys", "--remove", "--env", path, "--platform", "docker"},
			func(a *App) {
				a.Interactive = func() bool { return true }
				a.PromptIn = strings.NewReader("n\n")
				echoRunner(a)
			})
		if err != nil {
			t.Fatalf("declining must not be an error: %v", err)
		}
		if strings.Contains(out, "remove-product-keys") {
			t.Errorf("a declined revocation must issue nothing:\n%s", out)
		}
	})

	// Nothing configured is a no-op on BOTH directions, matching domain-certs: each is
	// reached unconditionally from a config-sourced slice that may legitimately be
	// empty, so an empty one has nothing to say rather than something to refuse.
	t.Run("nothing configured skips on both directions", func(t *testing.T) {
		bare := writeCtrStandaloneEnv(t) // no broker.productKeys at all
		for _, args := range [][]string{
			{"broker", "configure", "product-keys", "--platform", "docker"},
			{"broker", "configure", "product-keys", "--remove", "--no-prompt", "--platform", "docker"},
		} {
			out, err := runCtr(t, bare, args...)
			if err != nil {
				t.Fatalf("%v err = %v, want a skip rather than a refusal", args, err)
			}
			if strings.Contains(out, "product-keys") {
				t.Errorf("%v issued a script with nothing configured:\n%s", args, out)
			}
		}
	})
}

// TestRemoveDomainCertsOverTheCLI covers domain-certs' newly confirmed --remove
// direction: it deletes trust anchors from a live broker, so it now takes the same
// gate server-certs/product-keys already did. Three properties, the same ones those
// two pin: the confirmed form actually runs; declining changes nothing; and a
// run with no terminal and no --no-prompt fails naming the flag and keeps the
// certificates rather than removing them silently.
func TestRemoveDomainCertsOverTheCLI(t *testing.T) {
	path := filepath.Join(t.TempDir(), "domaincerts-ctr.yaml")
	content := "redundancy:\n  enabled: false\n" +
		"  primary:\n    name: pri-host\n" +
		"image:\n  name: solace-pubsub-standard\n  tag: \"10.10.1.128\"\n" +
		"semp:\n  adminPass: " + smokeAdminPass + "\n" +
		"docker: {}\n" +
		"broker:\n  domainCerts:\n    files:\n      myca: /opt/solace/certs/myca.pem\n"
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write env: %v", err)
	}

	t.Run("--no-prompt removes the configured CAs", func(t *testing.T) {
		out, err := runCtr(t, path, "broker", "configure", "domain-certs", "--remove",
			"--no-prompt", "--platform", "docker")
		if err != nil {
			t.Fatalf("configure domain-certs --remove err = %v, want nil", err)
		}
		if !strings.Contains(out, "remove-domain-certs") {
			t.Errorf("output does not show the removal script being run:\n%s", out)
		}
	})

	t.Run("declining changes nothing", func(t *testing.T) {
		out, err := runRootWith(t,
			[]string{"broker", "configure", "domain-certs", "--remove", "--env", path, "--platform", "docker"},
			func(a *App) {
				a.Interactive = func() bool { return true }
				a.PromptIn = strings.NewReader("n\n")
				echoRunner(a)
			})
		if err != nil {
			t.Fatalf("declining must not be an error: %v", err)
		}
		if strings.Contains(out, "remove-domain-certs") {
			t.Errorf("a declined removal must issue nothing:\n%s", out)
		}
	})

	t.Run("no terminal and no --no-prompt fails and keeps the certificates", func(t *testing.T) {
		out, err := runRootWith(t,
			[]string{"broker", "configure", "domain-certs", "--remove", "--env", path, "--platform", "docker"},
			func(a *App) {
				a.Interactive = func() bool { return false }
				echoRunner(a)
			})
		if err == nil || !strings.Contains(err.Error(), "pass --no-prompt instead") {
			t.Fatalf("an unanswerable prompt must fail naming --no-prompt, got %v", err)
		}
		if strings.Contains(out, "remove-domain-certs") {
			t.Error("a removal nobody could confirm must not run")
		}
	})

	t.Run("--apply still runs with no prompt at all", func(t *testing.T) {
		out, err := runCtr(t, path, "broker", "configure", "domain-certs", "--platform", "docker")
		if err != nil {
			t.Fatalf("configure domain-certs err = %v, want nil", err)
		}
		if !strings.Contains(out, "myca.pem") {
			t.Errorf("the apply direction must still run unconfirmed:\n%s", out)
		}
	})
}

// TestDisableDefaultVPNConfirmGate covers default-vpn's newly confirmed disable
// direction: it stops every client connection using the VPN, so it now takes the
// same gate the other disruptive `broker configure` leaves do.
func TestDisableDefaultVPNConfirmGate(t *testing.T) {
	path := writeCtrStandaloneEnv(t)

	t.Run("--no-prompt shuts the VPN down", func(t *testing.T) {
		out, err := runCtr(t, path, "broker", "configure", "default-vpn", "--no-prompt", "--platform", "docker")
		if err != nil {
			t.Fatalf("configure default-vpn err = %v, want nil", err)
		}
		if !strings.Contains(out, "disable-default-vpn") {
			t.Errorf("output does not show the disable script being run:\n%s", out)
		}
	})

	t.Run("declining changes nothing", func(t *testing.T) {
		out, err := runRootWith(t,
			[]string{"broker", "configure", "default-vpn", "--env", path, "--platform", "docker"},
			func(a *App) {
				a.Interactive = func() bool { return true }
				a.PromptIn = strings.NewReader("n\n")
				echoRunner(a)
			})
		if err != nil {
			t.Fatalf("declining must not be an error: %v", err)
		}
		if strings.Contains(out, "disable-default-vpn") {
			t.Errorf("a declined shutdown must issue nothing:\n%s", out)
		}
	})

	t.Run("no terminal and no --no-prompt fails and keeps the VPN up", func(t *testing.T) {
		out, err := runRootWith(t,
			[]string{"broker", "configure", "default-vpn", "--env", path, "--platform", "docker"},
			func(a *App) {
				a.Interactive = func() bool { return false }
				echoRunner(a)
			})
		if err == nil || !strings.Contains(err.Error(), "pass --no-prompt instead") {
			t.Fatalf("an unanswerable prompt must fail naming --no-prompt, got %v", err)
		}
		if strings.Contains(out, "disable-default-vpn") {
			t.Error("a shutdown nobody could confirm must not run")
		}
	})

	t.Run("--enable still runs with no prompt at all", func(t *testing.T) {
		out, err := runCtr(t, path, "broker", "configure", "default-vpn", "--enable", "--platform", "docker")
		if err != nil {
			t.Fatalf("configure default-vpn --enable err = %v, want nil", err)
		}
		if !strings.Contains(out, "enable-default-vpn") {
			t.Errorf("the enable direction must still run unconfirmed:\n%s", out)
		}
	})
}

// TestDisableDefaultUsersConfirmGate covers default-users' newly confirmed disable
// direction: it blocks any client still relying on the default username, so it now
// takes the same gate its default-vpn sibling does. DisableDefaultUsers reads the
// broker's VPN list before it can build the disable script, and the echo seam
// answers that read with nothing, so the script itself never runs either way --
// the property that distinguishes a confirmed run from a declined one is the
// upload-and-run of that "show-vpn" probe, which only a confirmed run reaches.
func TestDisableDefaultUsersConfirmGate(t *testing.T) {
	path := writeCtrStandaloneEnv(t)

	t.Run("--no-prompt reaches the broker", func(t *testing.T) {
		out, err := runCtr(t, path, "broker", "configure", "default-users", "--no-prompt", "--platform", "docker")
		if err != nil {
			t.Fatalf("configure default-users err = %v, want nil", err)
		}
		if !strings.Contains(out, "show-vpn") {
			t.Errorf("output does not show the VPN list being read:\n%s", out)
		}
	})

	t.Run("declining changes nothing", func(t *testing.T) {
		out, err := runRootWith(t,
			[]string{"broker", "configure", "default-users", "--env", path, "--platform", "docker"},
			func(a *App) {
				a.Interactive = func() bool { return true }
				a.PromptIn = strings.NewReader("n\n")
				echoRunner(a)
			})
		if err != nil {
			t.Fatalf("declining must not be an error: %v", err)
		}
		if strings.Contains(out, "show-vpn") {
			t.Errorf("a declined shutdown must issue nothing:\n%s", out)
		}
	})

	t.Run("no terminal and no --no-prompt fails and keeps the users up", func(t *testing.T) {
		out, err := runRootWith(t,
			[]string{"broker", "configure", "default-users", "--env", path, "--platform", "docker"},
			func(a *App) {
				a.Interactive = func() bool { return false }
				echoRunner(a)
			})
		if err == nil || !strings.Contains(err.Error(), "pass --no-prompt instead") {
			t.Fatalf("an unanswerable prompt must fail naming --no-prompt, got %v", err)
		}
		if strings.Contains(out, "show-vpn") {
			t.Error("a shutdown nobody could confirm must not run")
		}
	})

	t.Run("--enable still runs with no prompt at all", func(t *testing.T) {
		out, err := runCtr(t, path, "broker", "configure", "default-users", "--enable", "--platform", "docker")
		if err != nil {
			t.Fatalf("configure default-users --enable err = %v, want nil", err)
		}
		if !strings.Contains(out, "show-vpn") {
			t.Errorf("the enable direction must still run unconfirmed:\n%s", out)
		}
	})
}

// TestRemoveServerCertsRefusedOnASecretManagedDeployment: with kubernetes.secrets.tls.existing
// set, the operator mounts the certificate and would reconcile it straight back -- so a
// CLI removal would report success over a broker that still presents it. The refusal has
// to name the Secret and say what to do instead, since "not supported here" would leave
// an operator with no next move.
func TestRemoveServerCertsRefusedOnASecretManagedDeployment(t *testing.T) {
	path := filepath.Join(t.TempDir(), "secret-managed.yaml")
	content := "redundancy:\n  enabled: false\n" +
		"image:\n  name: solace-pubsub-standard\n  tag: \"10.10.1.128\"\n" +
		"semp:\n  adminPass: " + smokeAdminPass + "\n" +
		"kubernetes:\n" +
		"  name: dev-broker\n" +
		"  namespace: solace\n" +
		"  secrets:\n    tls:\n      existing: byo-tls-secret\n" +
		"  updateStrategy: automatedRolling\n" +
		"  storage:\n    class: standard\n    msgNodeSize: 30Gi\n"
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write env: %v", err)
	}

	_, err := runRootWith(t, []string{"broker", "configure", "server-certs", "--remove",
		"--no-prompt", "--env", path, "--platform", "kubernetes"}, echoRunner)
	if err == nil {
		t.Fatal("a CLI removal on a Secret-managed deployment must be refused, not reported as done")
	}
	for _, want := range []string{"byo-tls-secret", "kubernetes.secrets.tls.existing", "reconcile"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("err = %q, want it to mention %q", err, want)
		}
	}
	// A Secret this env file never built is not the operator's to delete by hand on this
	// tool's say-so: that advice belongs only to the Secret-it-built arm.
	if strings.Contains(err.Error(), "kubectl delete secret") {
		t.Errorf("err = %q tells the operator to delete a Secret this env file does not own", err)
	}
}

// TestRemoveServerCertsRefusedUnderADerivedTLSSecret is the same refusal with no
// kubernetes.secrets.tls.existing at all: tls.cert/certKey alone build <kubernetes.name>-tls
// and the CR mounts it, so the deployment is just as Secret-managed, and the routing has
// to read the resolved name (config.Config.TLSServerSecretName) to know that. Reading the
// raw field would fall through to a CLI removal the operator reconciles straight back.
func TestRemoveServerCertsRefusedUnderADerivedTLSSecret(t *testing.T) {
	dir := t.TempDir()
	for _, f := range []struct{ name, label string }{{"tls.crt", "CERTIFICATE"}, {"tls.key", "PRIVATE KEY"}} {
		body := "-----BEGIN " + f.label + "-----\nc3R1Yg==\n-----END " + f.label + "-----\n"
		if err := os.WriteFile(filepath.Join(dir, f.name), []byte(body), 0o600); err != nil {
			t.Fatalf("write %s: %v", f.name, err)
		}
	}
	path := filepath.Join(dir, "derived.yaml")
	content := "redundancy:\n  enabled: false\n" +
		"image:\n  name: solace-pubsub-standard\n  tag: \"10.10.1.128\"\n" +
		"semp:\n  adminPass: " + smokeAdminPass + "\n" +
		"tls:\n  cert: tls.crt\n  certKey: tls.key\n" + // no kubernetes.secrets.tls.existing
		"kubernetes:\n" +
		"  name: dev-broker\n" +
		"  namespace: solace\n" +
		"  updateStrategy: automatedRolling\n" +
		"  storage:\n    class: standard\n    msgNodeSize: 30Gi\n"
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write env: %v", err)
	}

	_, err := runRootWith(t, []string{"broker", "configure", "server-certs", "--remove",
		"--no-prompt", "--env", path, "--platform", "kubernetes"}, echoRunner)
	if err == nil {
		t.Fatal("a CLI removal under a derived TLS Secret must be refused, not reported as done")
	}
	for _, want := range []string{"dev-broker-tls", "tls.cert", "reconcile", "kubectl delete secret dev-broker-tls -n solace"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("err = %q, want it to mention %q", err, want)
		}
	}
}

func TestConfigureServerCertsRefusesASecretItDoesNotOwn(t *testing.T) {
	path := filepath.Join(t.TempDir(), "byo.yaml")
	content := "redundancy:\n  enabled: false\n" +
		"image:\n  name: solace-pubsub-standard\n  tag: \"10.10.1.128\"\n" +
		"semp:\n  adminPass: " + smokeAdminPass + "\n" +
		"kubernetes:\n" +
		"  name: dev-broker\n" +
		"  namespace: solace\n" +
		"  secrets:\n    tls:\n      existing: byo-tls-secret\n" + // named, but no tls.cert/certKey
		"  updateStrategy: automatedRolling\n" +
		"  storage:\n    class: standard\n    msgNodeSize: 30Gi\n"
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write env: %v", err)
	}

	_, err := runRoot(t, []string{"broker", "configure", "server-certs", "--env", path, "--platform", "kubernetes"})
	if err == nil {
		t.Fatal("rotating a Secret this env file supplies no files for must fail loud")
	}
	// The tailored message, not the CLI path's generic bundle error.
	for _, want := range []string{"byo-tls-secret", "cert-manager"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("err = %q, want it to mention %q", err, want)
		}
	}
	if strings.Contains(err.Error(), "must both be set to build a server certificate") {
		t.Errorf("that is the CLI path's error -- a Secret-backed deployment must not reach it: %v", err)
	}
}

// TestGenerateWritesTheArtifactItself covers the flag's whole reason for existing.
//
// `broker generate > x.yaml` is not portable: Windows PowerShell 5.1 re-encodes this
// tool's plain ASCII as UTF-16LE with a BOM, and kubectl then rejects the file with an
// error pointing at the YAML rather than at the shell. The corruption happens after this
// process exits, so nothing inside it can prevent it -- writing the file here is the only
// fix. The property that matters is therefore byte-for-byte identity between what -o
// writes and what stdout carries, on every platform.
func TestGenerateWritesTheArtifactItself(t *testing.T) {
	env := writeStandaloneEnv(t)
	path := filepath.Join(t.TempDir(), "solace.yaml")

	stdout, err := runRoot(t, []string{"broker", "generate", "--env", env, "--platform", "kubernetes"})
	if err != nil {
		t.Fatalf("broker generate err = %v, want nil", err)
	}
	_ = captureStderr(t, func() {
		if _, err := runRoot(t, []string{"broker", "generate", "--env", env, "--platform", "kubernetes", "-o", path}); err != nil {
			t.Fatalf("broker generate -o err = %v, want nil", err)
		}
	})

	written, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read the written artifact: %v", err)
	}
	if string(written) != stdout {
		t.Errorf("-o wrote something other than what stdout carries:\nfile:\n%s\nstdout:\n%s", written, stdout)
	}
	// Plain ASCII, no BOM: the whole point is that nothing re-encoded it.
	if len(written) > 2 && written[0] == 0xff && written[1] == 0xfe {
		t.Error("the written file carries a UTF-16 BOM")
	}
	for i, b := range written {
		if b == 0 {
			t.Fatalf("the written file has a NUL byte at offset %d -- it is not plain text", i)
		}
	}
}

// TestGenerateToFileConfirmsAnOverwrite: the artifact is a file you keep, so replacing one
// is confirmed like every other destructive step. A test run has no terminal, which is the
// non-interactive branch -- it must keep the file and say which flag would have proceeded.
func TestGenerateToFileConfirmsAnOverwrite(t *testing.T) {
	env := writeStandaloneEnv(t)
	path := filepath.Join(t.TempDir(), "solace.yaml")
	if err := os.WriteFile(path, []byte("keep me\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	var err error
	_ = captureStderr(t, func() {
		_, err = runRoot(t, []string{"broker", "generate", "--env", env, "--platform", "kubernetes", "-o", path})
	})
	if err == nil {
		t.Fatal("an existing -o path must not be replaced without confirmation")
	}
	if body, _ := os.ReadFile(path); string(body) != "keep me\n" {
		t.Error("the refused write still replaced the file")
	}

	_ = captureStderr(t, func() {
		if _, err := runRoot(t, []string{"broker", "generate", "--env", env, "--platform", "kubernetes", "-o", path, "--no-prompt"}); err != nil {
			t.Fatalf("broker generate -o --no-prompt err = %v, want nil", err)
		}
	})
	if body, _ := os.ReadFile(path); string(body) == "keep me\n" {
		t.Error("--no-prompt did not replace the file")
	}
}

// TestGenerateNoPromptWithoutOutIsHarmless: --no-prompt answers the overwrite question, and
// with no -o there is no file and no question. Accepted rather than refused -- a script
// that passes it unconditionally is not making a mistake worth an exit 2, and nothing is
// silently skipped.
func TestGenerateNoPromptWithoutOutIsHarmless(t *testing.T) {
	env := writeStandaloneEnv(t)
	out, err := runRoot(t, []string{"broker", "generate", "--env", env, "--platform", "kubernetes", "--no-prompt"})
	if err != nil {
		t.Fatalf("broker generate --no-prompt err = %v, want nil", err)
	}
	if !strings.Contains(out, "kind: \"PubSubPlusEventBroker\"") {
		t.Errorf("the artifact must still reach stdout:\n%s", out)
	}
}

// TestMousetrapIsDisabled pins that cobra's Windows double-click guard stays off.
//
// It is a behavioural property first: cobra's pre-exec hook decides whether the binary
// was launched from Explorer and, if so, prints "this is a command line application" and
// declines to run. This tool is driven from terminals, scripts and CI, and refusing to
// work because of how the process was started is not a failure mode it should have.
//
// It is also the single largest cost in this package's own test suite. The hook walks the
// OS process table on every Execute() -- Getppid plus a snapshot scan for the parent --
// and a CPU profile measured it at 37% of the whole run, 10.6s of 13.8s, against 1.8s for
// the commands actually under test. Nothing else would notice it coming back: every test
// would still pass, just slower, which is exactly the kind of regression that survives.
func TestMousetrapIsDisabled(t *testing.T) {
	// Built rather than read from the package variable directly, because building the
	// root is what sets it -- a future refactor that moved the assignment out of
	// newRootCmd would leave the variable at its default in a real run.
	cobra.MousetrapHelpText = "put back by this test"
	_ = newRootCmd(&App{})
	if cobra.MousetrapHelpText != "" {
		t.Errorf("cobra.MousetrapHelpText = %q, want empty so the Explorer check is skipped: "+
			"it costs a process-table walk on every Execute and would refuse to run a "+
			"double-clicked binary that should simply work",
			cobra.MousetrapHelpText)
	}
}

// --- the full check and the light one -------------------------------------------

// writeEnvBody writes body as an env file in a fresh temp dir and returns its path.
func writeEnvBody(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "env.yaml")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatalf("write env: %v", err)
	}
	return path
}

// minimalK8sEnv holds only the keys a broker command other than validate, deploy and
// generate reads on Kubernetes: no image, no storage, no admin password. The full check
// refuses it; the light one does not.
const minimalK8sEnv = "redundancy:\n  enabled: false\n" +
	"kubernetes:\n  name: dev-broker\n  namespace: solace\n"

// minimalDockerEnv is minimalK8sEnv's docker counterpart: the platform section, empty.
const minimalDockerEnv = "redundancy:\n  enabled: false\ndocker: {}\n"

// TestFullEnvIsOnExactlyTheCommandsThatReadTheWholeFile walks the built tree: the seven
// commands that read the whole env file -- validate, deploy and generate on the broker, the
// operator and the top level -- carry fullEnvAnnotation and no other command does, so a new
// command loads with the light check unless it is tagged on purpose.
func TestFullEnvIsOnExactlyTheCommandsThatReadTheWholeFile(t *testing.T) {
	root := newRootCmd(&App{})
	var got []string
	walkTree(root, func(c *cobra.Command) {
		if c.Annotations[fullEnvAnnotation] == "true" {
			got = append(got, strings.TrimPrefix(c.CommandPath(), root.Name()+" "))
		}
	})
	// cobra sorts each command's children by name, so the walk order is stable.
	want := []string{"broker deploy", "broker generate", "broker validate",
		"operator deploy", "operator generate", "operator validate", "validate"}
	if strings.Join(got, ", ") != strings.Join(want, ", ") {
		t.Errorf("commands tagged fullEnv = %q, want %q", got, want)
	}
}

// TestNeedsFullEnvTreatsNoCommandAsTheFullCheck: app.load picks the check off the command it
// runs for, and with no command to read it takes the full check, the stricter of the two.
func TestNeedsFullEnvTreatsNoCommandAsTheFullCheck(t *testing.T) {
	root := newRootCmd(&App{})
	for _, tc := range []struct {
		name string
		cmd  *cobra.Command
		want bool
	}{
		{"no command", nil, true},
		{"validate", findCmd(t, root, "validate"), true},
		{"broker deploy", findCmd(t, root, "broker", "deploy"), true},
		{"broker status", findCmd(t, root, "broker", "status"), false},
		{"operator remove", findCmd(t, root, "operator", "remove"), false},
	} {
		if got := needsFullEnv(tc.cmd); got != tc.want {
			t.Errorf("needsFullEnv(%s) = %v, want %v", tc.name, got, tc.want)
		}
	}
}

// TestUnderBrokerIsTheBrokerGroup: underBroker is true for the broker group and every
// command beneath it, at any depth, and false elsewhere. It decides which light commands
// need kubernetes.name and kubernetes.namespace before they run.
func TestUnderBrokerIsTheBrokerGroup(t *testing.T) {
	root := newRootCmd(&App{})
	for _, tc := range []struct {
		name string
		cmd  *cobra.Command
		want bool
	}{
		{"no command", nil, false},
		{"broker", findCmd(t, root, "broker"), true},
		{"broker status", findCmd(t, root, "broker", "status"), true},
		{"broker configure server-certs", findCmd(t, root, "broker", "configure", "server-certs"), true},
		{"operator status", findCmd(t, root, "operator", "status"), false},
		{"validate", findCmd(t, root, "validate"), false},
	} {
		if got := underBroker(tc.cmd); got != tc.want {
			t.Errorf("underBroker(%s) = %v, want %v", tc.name, got, tc.want)
		}
	}
}

// TestLightCommandRunsFromAMinimalEnvFile: a command other than validate, deploy and
// generate checks only the keys it uses, so `broker status` runs from a file that holds just
// those -- one the full check refuses for its missing image.
func TestLightCommandRunsFromAMinimalEnvFile(t *testing.T) {
	for _, tc := range []struct {
		platform config.Platform
		body     string
	}{
		{config.K8s, minimalK8sEnv},
		{config.Docker, minimalDockerEnv},
	} {
		t.Run(string(tc.platform), func(t *testing.T) {
			path := writeEnvBody(t, tc.body)
			if _, err := config.Load(path, tc.platform); err == nil || !strings.Contains(err.Error(), "image.name") {
				t.Fatalf("config.Load err = %v, want the full check to refuse the missing image.name", err)
			}
			_, err := runRootWith(t, []string{"broker", "status", "--platform", string(tc.platform), "--env", path},
				func(a *App) {
					a.Hostname = func() (string, error) { return "light-host", nil }
					echoRunner(a)
				})
			if err != nil {
				t.Errorf("broker status from the minimal file: %v", err)
			}
		})
	}
}

// TestRemoveFromAMinimalEnvFileDeletesOnlyWhatItBuilt: `broker remove` on the light check
// computes its delete set from the file alone -- the broker CR, plus only the Secrets this
// tool builds under derived names. The admin password makes dev-broker-admin one of them;
// the TLS and image-pull Secrets the file only names are never deleted, and `auth can-i
// delete` is asked only for the kinds the removal deletes.
func TestRemoveFromAMinimalEnvFileDeletesOnlyWhatItBuilt(t *testing.T) {
	path := writeEnvBody(t, minimalK8sEnv+
		"  secrets:\n    tls:\n      existing: byo-tls\n    imagePull:\n      existing: byo-pull\n"+
		"semp:\n  adminPass: "+smokeAdminPass+"\n")
	rr := opFake(ops{})
	_, err := runRootWith(t, []string{"broker", "remove", "--no-prompt", "--platform", "kubernetes", "--env", path},
		func(a *App) { a.NewRunner = func(*App) runner.Runner { return rr } })
	if err != nil {
		t.Fatalf("broker remove from the minimal file: %v\n%s", err, dumpCalls(rr))
	}
	var crDeleted, secretsProbed bool
	var deleted []string
	for _, c := range opCalls(rr) {
		switch {
		case opCanI(c):
			for i, a := range c.args {
				if a != "can-i" || i+2 >= len(c.args) {
					continue
				}
				resource := strings.SplitN(c.args[i+2], "/", 2)[0]
				secretsProbed = secretsProbed || resource == "secrets"
				if c.args[i+1] != "delete" || (resource != "secrets" && !strings.HasPrefix(resource, "pubsubpluseventbrokers")) {
					t.Errorf("asked %v: the removal deletes only the broker CR and its own Secrets", c.args)
				}
			}
		case viaRunInput(c.call) && opArgvMatch(c, "delete"):
			crDeleted = crDeleted || strings.Contains(c.stdin, "kind: \"PubSubPlusEventBroker\"")
		case len(c.args) > 2 && c.args[0] == "delete" && c.args[1] == "secret":
			deleted = append(deleted, c.args[2])
		}
	}
	if !crDeleted {
		t.Errorf("the broker CR was not deleted:\n%s", dumpCalls(rr))
	}
	if strings.Join(deleted, " ") != "dev-broker-admin" || !secretsProbed {
		t.Errorf("deleted Secrets %q (secrets probed: %v), want only dev-broker-admin, the one this tool "+
			"builds:\n%s", deleted, secretsProbed, dumpCalls(rr))
	}
}

// TestRemoveWithNoNamespaceIsRefusedBeforeAnyPrompt: a broker command on the light check
// still needs the broker it acts on, so `broker remove` from a Kubernetes file with no
// kubernetes.namespace is refused at load by name -- before the delete question is put and
// before anything runs, even with a terminal ready to answer yes.
func TestRemoveWithNoNamespaceIsRefusedBeforeAnyPrompt(t *testing.T) {
	path := writeEnvBody(t, "redundancy:\n  enabled: false\nkubernetes:\n  name: dev-broker\n")
	rr := opFake(ops{})
	var reads int
	_, err := runRootWith(t, []string{"broker", "remove", "--platform", "kubernetes", "--env", path},
		func(a *App) {
			a.NewRunner = func(*App) runner.Runner { return rr }
			a.Interactive = func() bool { return true }
			a.PromptIn = exportconfigReadCounter{Reader: strings.NewReader("y\n"), n: &reads}
		})
	if err == nil || !strings.Contains(err.Error(), "must not be empty: kubernetes.namespace") {
		t.Fatalf("broker remove err = %v, want the refusal naming kubernetes.namespace", err)
	}
	if reads != 0 {
		t.Errorf("the prompt was read %d time(s); the refusal must come before any question", reads)
	}
	if len(opCalls(rr)) != 0 {
		t.Errorf("nothing may run once the file is refused:\n%s", dumpCalls(rr))
	}
}

// TestExtraHostsOnKubernetesIsRefusedOnALightCommand: what cannot be applied is refused on
// every command, so a light one such as `broker status` refuses extraHosts in a Kubernetes
// file too, rather than dropping it in silence.
func TestExtraHostsOnKubernetesIsRefusedOnALightCommand(t *testing.T) {
	path := writeEnvBody(t, minimalK8sEnv+
		"extraHosts:\n- ip: 10.0.0.5\n  hostnames:\n  - mate.example.com\n")
	rr := opFake(ops{})
	_, err := runRootWith(t, []string{"broker", "status", "--platform", "kubernetes", "--env", path},
		func(a *App) { a.NewRunner = func(*App) runner.Runner { return rr } })
	if err == nil || !strings.Contains(err.Error(), "extraHosts cannot be applied on Kubernetes") {
		t.Fatalf("broker status err = %v, want the extraHosts refusal", err)
	}
	if len(opCalls(rr)) != 0 {
		t.Errorf("nothing may run once the file is refused:\n%s", dumpCalls(rr))
	}
}

// TestHostNameOutsideTheNodeNameRuleFailsOnlyTheFullCheck: a standalone container file with
// no redundancy.primary.name takes this host's name as the routername. A host named outside
// the node-name rule -- here with upper-case letters, which are never lowered -- fails a
// full command naming redundancy.primary.name, without showing the host's name, while a
// light command proceeds.
func TestHostNameOutsideTheNodeNameRuleFailsOnlyTheFullCheck(t *testing.T) {
	path := writeEnvBody(t, "redundancy:\n  enabled: false\n"+
		"image:\n  name: solace-pubsub-standard\n  tag: \"10.10.1.128\"\n"+
		"semp:\n  adminPass: "+smokeAdminPass+"\n"+
		"docker: {}\n")
	upper := func(a *App) {
		a.Hostname = func() (string, error) { return "Broker-Host", nil }
		echoRunner(a)
	}
	_, err := runRootWith(t, []string{"broker", "generate", "--platform", "docker", "--env", path}, upper)
	if err == nil || !strings.Contains(err.Error(), "redundancy.primary.name") {
		t.Errorf("broker generate err = %v, want the full check to name redundancy.primary.name", err)
	} else if strings.Contains(err.Error(), "Broker-Host") {
		t.Errorf("err = %v shows the host's name", err)
	}
	if _, err := runRootWith(t, []string{"broker", "status", "--platform", "docker", "--env", path}, upper); err != nil {
		t.Errorf("broker status err = %v, want the light check to proceed", err)
	}
}

// TestContainerGenerateStopsOnARefusedArtifact: a Config the shared module refuses at render
// (a container name that is not a DNS label, which load would also refuse) makes the render
// command return the module's problems on both engines, and prints nothing.
func TestContainerGenerateStopsOnARefusedArtifact(t *testing.T) {
	for _, p := range []config.Platform{config.Docker, config.Podman} {
		cfg, err := config.Load(writeCtrStandaloneEnv(t), p)
		if err != nil {
			t.Fatalf("load under %s: %v", p, err)
		}
		cfg.Docker.Name, cfg.Podman.Name = "Bad_Name", "Bad_Name"
		a := &App{Cfg: cfg, Platform: p}
		if err := opCtrGenArtifact(a); err == nil || !strings.Contains(err.Error(), "cannot be written") {
			t.Errorf("%s: want the module's problems, got %v", p, err)
		}
	}
}
