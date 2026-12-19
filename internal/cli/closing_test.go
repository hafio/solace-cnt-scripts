package cli

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/hafio/go-deploy-utility/capturetest"
	"github.com/hafio/go-deploy-utility/exitcode"
	"github.com/hafio/go-deploy-utility/output"
	"github.com/hafio/go-deploy-utility/runner"
	"github.com/spf13/cobra"

	"solace/internal/config"
	"solace/internal/engine"
	"solace/internal/k8s"
)

// runCtrStderr runs args against the container-standalone env over the echo seam and returns
// the stderr, the stdout and the error.
func runCtrStderr(t *testing.T, configure func(*App), args ...string) (errOut, out string, err error) {
	t.Helper()
	path := writeCtrStandaloneEnv(t)
	errOut = capturetest.Stderr(t, func() {
		out, err = runRootWith(t, append(args, "--env", path), func(a *App) {
			echoRunner(a)
			if configure != nil {
				configure(a)
			}
		})
	})
	return errOut, out, err
}

// TestACommandThatChangesSomethingEndsWithOneClosingLine: a successful deploy ends with
// `[ ok ] deploy <platform>` on stderr, and a failing one returns its error wrapped as
// `<command> <platform>: <reason>`, which main prints as the `[fail]` line.
func TestACommandThatChangesSomethingEndsWithOneClosingLine(t *testing.T) {
	errOut, _, err := runCtrStderr(t, nil, "broker", "deploy", "--platform", "docker", "--pod", "primary")
	if err != nil {
		t.Fatalf("deploy err = %v", err)
	}
	if !strings.HasSuffix(errOut, "[ ok ] deploy docker\n") || strings.Count(errOut, "[ ok ] deploy docker") != 1 {
		t.Errorf("stderr = %q, want it to end with exactly one `[ ok ] deploy docker`", errOut)
	}

	_, err = runRootWith(t, []string{"broker", "start", "--env", writeCtrStandaloneEnv(t), "--platform", "docker"},
		func(a *App) {
			a.NewRunner = func(*App) runner.Runner {
				return runFails(errors.New("daemon is down"))
			}
		})
	if err == nil || !strings.HasPrefix(err.Error(), "start docker: ") || !strings.Contains(err.Error(), "daemon is down") {
		t.Errorf("a failing start err = %v, want it wrapped as `start docker: <reason>`", err)
	}
	if got := exitcode.Code(err); got != exitcode.Failure {
		t.Errorf("a failing start exit = %d, want %d", got, exitcode.Failure)
	}
}

// TestTheClosingLineNamesTheCommandWithoutTheBrokerNoun: `broker configure server-certs`
// is `configure server-certs`, and the operator's commands keep their noun.
func TestTheClosingLineNamesTheCommandWithoutTheBrokerNoun(t *testing.T) {
	root := newRootCmd(&App{})
	for path, want := range map[string]string{
		"broker deploy":                 "deploy",
		"broker configure server-certs": "configure server-certs",
		"operator deploy":               "operator deploy",
	} {
		c := findCmd(t, root, strings.Fields(path)...)
		if got := commandWhat(c); got != want {
			t.Errorf("commandWhat(%s) = %q, want %q", path, got, want)
		}
	}
}

// TestADeclinedQuestionEndsWithAnInfoLineAndExitZero: an answer of no is one info line on
// stderr, no closing line, exit 0, and the run changed nothing.
func TestADeclinedQuestionEndsWithAnInfoLineAndExitZero(t *testing.T) {
	errOut, _, err := runCtrStderr(t, opsK8sAnswer("n\n"), "broker", "remove", "--platform", "docker")
	if err != nil {
		t.Fatalf("a declined remove err = %v, want nil (exit 0)", err)
	}
	if !strings.Contains(errOut, "[info] cancelled; nothing was changed\n") {
		t.Errorf("stderr = %q, want the cancelled info line", errOut)
	}
	if strings.Contains(errOut, "[ ok ] remove") || strings.Contains(errOut, "[fail]") {
		t.Errorf("stderr = %q, want no closing line after a decline", errOut)
	}
}

// TestADeclinedErrorEndsAnyKindOfCommand drives closeCommand with each kind of ending: a
// decline is the info line and nil whatever the kind, and wrapped declines count.
func TestADeclinedErrorEndsAnyKindOfCommand(t *testing.T) {
	root := newRootCmd(&App{})
	for _, path := range [][]string{{"broker", "deploy"}, {"validate"}, {"broker", "logs"}, {"broker", "perform", "import-config"}} {
		c := findCmd(t, root, path...)
		var err error
		errOut := capturetest.Stderr(t, func() {
			err = (&App{Platform: config.Docker}).closeCommand(c, errors.Join(errors.New("ctx"), engine.ErrDeclined))
		})
		if err != nil || !strings.Contains(errOut, "[info] cancelled; nothing was changed") {
			t.Errorf("%v: err = %v, stderr = %q, want nil and the info line", path, err, errOut)
		}
	}
}

// TestEachKindOfEndingClosesAsDeclared covers closeCommand's kinds without a platform: the
// summary of a list, an own ending, an artifact that is the stdout, a stream, and an error
// the screen already carries (not wrapped, so main does not print it twice).
func TestEachKindOfEndingClosesAsDeclared(t *testing.T) {
	root := newRootCmd(&App{})
	validate := findCmd(t, root, "validate")
	logs := findCmd(t, root, "broker", "logs")
	imp := findCmd(t, root, "broker", "perform", "import-config")
	gen := findCmd(t, root, "broker", "generate")

	var tally output.Tally
	var failed output.Tally
	probe := output.New(io.Discard).Counting(&failed)
	probe.Fail("x")

	a := &App{Platform: config.Docker, tally: &tally}
	out := capturetest.Stdout(t, func() { _ = a.closeCommand(validate, nil) })
	if !strings.Contains(out, "--- summary") || !strings.Contains(out, "[ ok ] validate: 0 ok, 0 warn, 0 skip, 0 fail") {
		t.Errorf("a summarized command printed %q, want the summary of its tally", out)
	}
	a.tally = &failed
	var err error
	out = capturetest.Stdout(t, func() { err = a.closeCommand(validate, nil) })
	if !output.Printed(err) || !strings.Contains(out, "[fail] validate: 0 ok, 0 warn, 0 skip, 1 fail") {
		t.Errorf("a failed list: err = %v, stdout = %q, want the Printed error and the fail line", err, out)
	}
	if err := a.closeCommand(validate, err); !output.Printed(err) || strings.Contains(err.Error(), "validate docker:") {
		t.Errorf("a Printed error came back %v, want it untouched", err)
	}
	a.watch = true
	if out := capturetest.Stdout(t, func() { _ = a.closeCommand(validate, nil) }); out != "" {
		t.Errorf("under --watch the command printed %q, want nothing: every frame drew its own summary", out)
	}
	a.watch = false

	if errOut := capturetest.Stderr(t, func() { err = a.closeCommand(imp, nil) }); err != nil || errOut != "" {
		t.Errorf("a self-closed command: err %v, stderr %q, want neither", err, errOut)
	}
	boom := errors.New("boom")
	if errOut := capturetest.Stderr(t, func() { err = a.closeCommand(logs, boom) }); err != boom || errOut != "" {
		t.Errorf("a stream: err %v, stderr %q, want its error untouched and no line", err, errOut)
	}
	if errOut := capturetest.Stderr(t, func() { err = a.closeCommand(gen, nil) }); err != nil || errOut != "" {
		t.Errorf("an artifact on stdout: err %v, stderr %q, want no closing line", err, errOut)
	}
	a.out = "x.yaml"
	if errOut := capturetest.Stderr(t, func() { _ = a.closeCommand(gen, nil) }); !strings.Contains(errOut, "[ ok ] generate docker") {
		t.Errorf("an artifact written to a file: stderr %q, want the closing line", errOut)
	}
	// An error whose cause is already on the screen ends with the bare closing line, once.
	cause := alreadyReported{runner.ErrTimedOut}
	if errOut := capturetest.Stderr(t, func() { err = a.closeCommand(gen, cause) }); errOut != "[fail] generate docker\n" ||
		!output.Printed(err) || !errors.Is(err, runner.ErrTimedOut) || exitcode.Code(err) != 1 {
		t.Errorf("an error already reported: stderr %q, err %v, want the bare closing line, printed, cause kept, exit 1", errOut, err)
	}
}

// TestAnUnreadableContextEndsTheRunBeforeItsCommand: a kubeconfig context that could not be
// read (App.contextErr) ends the command through the usual closing path -- the verb and the
// platform, the cause, the way on, exit 1 -- and the command itself is never run.
func TestAnUnreadableContextEndsTheRunBeforeItsCommand(t *testing.T) {
	ran := false
	cmd := &cobra.Command{Use: "remove", RunE: func(*cobra.Command, []string) error { ran = true; return nil }}
	a := &App{Platform: config.K8s, contextErr: k8s.ContextUnreadable(errors.New("kubectl is broken"))}
	wireClosing(a, cmd)
	err := cmd.RunE(cmd, nil)
	if ran {
		t.Error("the command ran although the context could not be read")
	}
	for _, want := range []string{"remove kubernetes: the kubeconfig context could not be read: kubectl is broken",
		"set kubernetes.context in env.yaml, or fix the kubeconfig"} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("err = %v, want it to say %q", err, want)
		}
	}
	if got := exitcode.Code(err); got != 1 {
		t.Errorf("exit code = %d, want 1", got)
	}
	a.contextErr = nil
	if err := cmd.RunE(cmd, nil); err != nil || !ran {
		t.Errorf("with a readable context: err = %v, ran = %v, want the command run", err, ran)
	}
}

// TestAValidateEndsWithItsSummary: the whole check of a container host over the echo seam
// counts its skipped rows and ends with the summary on stdout, and exits 0.
func TestAValidateEndsWithItsSummary(t *testing.T) {
	_, out, err := runCtrStderr(t, nil, "validate", "--platform", "docker")
	if err != nil {
		t.Fatalf("validate err = %v", err)
	}
	if !strings.Contains(out, "--- summary") || !strings.Contains(out, "validate: 0 ok, 0 warn, 3 skip, 0 fail") {
		t.Errorf("stdout = %q, want a summary counting the three preview skips", out)
	}
	if !strings.Contains(out, "[info] container       :") || !strings.Contains(out, "[skip] engine") {
		t.Errorf("stdout = %q, want the echoes tagged [info] and the preview rows [skip]", out)
	}
}

// TestASessionNeedsATerminal: cli and shell refuse to start without one, naming the form
// that runs a single command, and exit 1.
func TestASessionNeedsATerminal(t *testing.T) {
	for use, want := range map[string]string{"cli": "broker perform cli-script <file>", "shell": "broker perform shell-script <file>"} {
		_, _, err := runCtrStderr(t, nil, "broker", use, "--platform", "docker")
		if err == nil || !strings.Contains(err.Error(), "needs a terminal") || !strings.Contains(err.Error(), want) {
			t.Errorf("broker %s err = %v, want a refusal naming %q", use, err, want)
		}
		if got := exitcode.Code(err); got != exitcode.Failure {
			t.Errorf("broker %s exit = %d, want %d", use, got, exitcode.Failure)
		}
	}
}

// TestALogFollowEndedByCtrlCSucceeds: a cancelled follow is exit 0, any other error stays,
// and a read that is not a follow is never cancelled.
func TestALogFollowEndedByCtrlCSucceeds(t *testing.T) {
	boom := errors.New("boom")
	ctx, cancel := context.WithCancel(context.Background())
	if err := endedByInterrupt(ctx, boom); err != boom {
		t.Errorf("an error with a live context = %v, want it unchanged", err)
	}
	cancel()
	if err := endedByInterrupt(ctx, boom); err != nil {
		t.Errorf("an error after Ctrl-C = %v, want nil", err)
	}
	if err := endedByInterrupt(ctx, nil); err != nil {
		t.Errorf("no error after Ctrl-C = %v, want nil", err)
	}

	ctx, stop := followContext(&App{})
	defer stop()
	if ctx.Err() != nil {
		t.Error("a read with no --follow is cancelled before it starts")
	}
	ctx, stop = followContext(&App{follow: true})
	if ctx.Err() != nil {
		t.Error("a follow is cancelled before Ctrl-C")
	}
	stop()
	if ctx.Err() == nil {
		t.Error("a follow's context outlives its stop function")
	}
}

// TestThePlatformMenuIsTheSharedChoose: several platforms and a terminal ask through
// confirm's Choose; a reply that is no choice, and an answer that never comes, both end with
// the way out for a script.
func TestThePlatformMenuIsTheSharedChoose(t *testing.T) {
	cases := []struct {
		name, reply, want string
		wantErr           bool
	}{
		{"a number picks the platform", "2\n", "docker", false},
		{"a reply that is no choice", "x\n", "not a choice", true},
		{"no reply", "", "pass --platform kubernetes, docker, podman instead", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var p config.Platform
			var err error
			errOut := capturetest.Stderr(t, func() {
				a := &App{EnvName: sampleEnv}
				opsK8sAnswer(tc.reply)(a)
				p, err = resolvePlatform(a)
			})
			if tc.wantErr {
				if err == nil || !strings.Contains(err.Error(), tc.want) || !strings.Contains(err.Error(), "pass --platform") {
					t.Errorf("err = %v, want it to say %q and give the way out", err, tc.want)
				}
				return
			}
			if err != nil || string(p) != tc.want {
				t.Errorf("platform = %q, err = %v, want %q", p, err, tc.want)
			}
			if !strings.Contains(errOut, ":: platform: docker (selected)") {
				t.Errorf("stderr = %q, want the platform step line", errOut)
			}
		})
	}
}

// TestVersionPrintsTheSharedNotice: the version command prints the shared block, the
// support notice under a blank line.
func TestVersionPrintsTheSharedNotice(t *testing.T) {
	out, err := runRoot(t, []string{"version"})
	if err != nil {
		t.Fatalf("version: %v", err)
	}
	lines := strings.Split(strings.TrimSuffix(out, "\n"), "\n")
	if len(lines) != 3 || lines[1] != "" || lines[2] != "Supported by Solace Professional Services only" {
		t.Errorf("version printed %q, want the version line, a blank line and the support line", out)
	}
}

// TestAConvertThatDoesNotConvertIsAUsageError: the source is the operator's argument, so a
// file that does not convert exits 2 (auto-complete with no shell is a row of
// TestExitCodeContract).
func TestAConvertThatDoesNotConvertIsAUsageError(t *testing.T) {
	src := filepath.Join(t.TempDir(), "empty-env")
	if err := os.WriteFile(src, []byte("SOLACE_NODES=(a b\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := runRoot(t, []string{"convert", src})
	if got := exitcode.Code(err); got != exitcode.Usage {
		t.Errorf("a source that does not convert: exit %d (err %v), want %d", got, err, exitcode.Usage)
	}
}

// TestEveryContainerQuestionAnsweredNoIsADecline: each destructive question of the container
// handlers, answered no, ends with the info line, exit 0 and not one call to the engine beyond
// the engine check (`<runtime> info`) that runs before the question.
func TestEveryContainerQuestionAnsweredNoIsADecline(t *testing.T) {
	for _, args := range [][]string{
		{"broker", "restart"},
		{"broker", "configure", "server-certs", "--remove"},
		{"broker", "configure", "domain-certs", "--remove"},
		{"broker", "configure", "product-keys", "--remove"},
		{"broker", "configure", "default-vpn"},
		{"broker", "configure", "default-users"},
		{"broker", "remove"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			errOut, out, err := runCtrStderr(t, opsK8sAnswer("n\n"), append(args, "--platform", "docker")...)
			if err != nil {
				t.Fatalf("err = %v, want nil (exit 0)", err)
			}
			if !strings.Contains(errOut, "[info] cancelled; nothing was changed\n") {
				t.Errorf("stderr = %q, want the cancelled info line", errOut)
			}
			for _, line := range strings.Split(out, "\n") {
				if strings.HasPrefix(line, "+ docker") && line != "+ docker info" {
					t.Errorf("a declined question reached the engine: %q\n%s", line, out)
				}
			}
		})
	}
}

// TestTheHelpCompletionOffersTheTopicsOfACommand: B's own help command completes the words
// of a command, and offers nothing under a topic that is not one.
func TestTheHelpCompletionOffersTheTopicsOfACommand(t *testing.T) {
	root := newRootCmd(&App{})
	help := newHelpCmd()
	root.AddCommand(help) // cobra adds it only while executing
	names, _ := help.ValidArgsFunction(help, []string{"broker"}, "de")
	if !slices.ContainsFunc(names, func(n string) bool { return strings.HasPrefix(n, "deploy\t") }) {
		t.Errorf("completion under `help broker` = %v, want deploy offered", names)
	}
	if none, _ := help.ValidArgsFunction(help, []string{"bogus"}, ""); len(none) != 0 {
		t.Errorf("completion under an unknown topic = %v, want nothing", none)
	}
}
