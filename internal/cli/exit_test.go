package cli

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hafio/go-deploy-utility/capturetest"
	"github.com/hafio/go-deploy-utility/exitcode"
	"github.com/hafio/go-deploy-utility/exitcode/exitcodetest"
	"github.com/hafio/go-deploy-utility/runner"
	"github.com/hafio/go-deploy-utility/runner/runnertest"
	"github.com/spf13/cobra"
)

// k8sEnv appends the sample env plus --platform kubernetes. The sample declares all
// three platform sections, so an invocation that named none would be refused as
// ambiguous -- which is itself exit 2, and would make every case below pass for the
// wrong reason.
func k8sEnv(args ...string) []string {
	return append(withEnv(args...), "--platform", "kubernetes")
}

// TestExitCodeContract drives real invocations through the tree and asserts the code
// each produces. Classifying an error handed straight to exitcode.Code would prove only
// that the switch works; these prove the markers are actually in the paths an
// operator reaches.
//
// The rows of the shared contract are held again, row by row, by
// TestTheExitCodesFollowTheContract; the rows here are the ones this tool adds.
func TestExitCodeContract(t *testing.T) {
	k8sOnly := writeStandaloneEnv(t) // declares kubernetes: and nothing else

	cases := []struct {
		name string
		args []string
		want int
	}{
		{"unknown flag", k8sEnv("broker", "status", "--nope"), exitcode.Usage},
		{"flag missing its value", k8sEnv("broker", "status", "--pod"), exitcode.Usage},
		{"too many positionals", k8sEnv("validate", "extra"), exitcode.Usage},
		{"unknown noun under a verb", k8sEnv("broker", "bogus"), exitcode.Usage},
		{"role positional where none is taken", k8sEnv("broker", "logs", "primary"), exitcode.Usage},
		{"unknown word where none is taken", k8sEnv("broker", "logs", "bogus"), exitcode.Usage},
		{"bad --pod value", k8sEnv("broker", "status", "--pod", "nope"), exitcode.Usage},
		{"--tail given the word all", k8sEnv("broker", "logs", "--tail", "all"), exitcode.Usage},
		{"unparseable --since value", k8sEnv("broker", "logs", "--since", "half an hour"), exitcode.Usage},
		{"bad --platform value", withEnv("broker", "status", "--platform", "nope"), exitcode.Usage},
		{"--platform naming an undeclared section",
			[]string{"broker", "status", "--env", k8sOnly, "--platform", "docker"}, exitcode.Usage},
		{"env file that does not exist",
			[]string{"broker", "status", "--env", "no/such/file.yaml"}, exitcode.Usage},
		{"env file declaring no platform section",
			[]string{"broker", "status", "--env", writeNoPlatformEnv(t)}, exitcode.Usage},
		{"--allow-command, which no command takes any more",
			k8sEnv("broker", "generate", "--allow-command", "kubectl"), exitcode.Usage},
		{"kubernetes-only command on a container platform",
			[]string{"operator", "status", "--env", writeCtrStandaloneEnv(t), "--platform", "docker"}, exitcode.Usage},
		{"kubernetes-only flag on a container platform",
			[]string{"broker", "logs", "--previous", "--env", writeCtrStandaloneEnv(t), "--platform", "docker"}, exitcode.Usage},
		{"unknown example platform", []string{"examples", "--platform", "bogus"}, exitcode.Usage},
		// A script is a NAME in broker.cliScriptsDir: a path, or a name that folder does
		// not hold, is a command line to fix, not a broker to retry.
		{"cli script named by a path", k8sEnv("broker", "perform", "cli-script", "./setup.cli"), exitcode.Usage},
		{"shell script named by a path", k8sEnv("broker", "perform", "shell-script", "scripts/run.sh"), exitcode.Usage},
		{"script whose scripts folder does not exist",
			[]string{"broker", "perform", "cli-script", "setup.cli", "--env", k8sOnly}, exitcode.Usage},
		{"a noun run bare prints help and is a usage error", k8sEnv("broker"), exitcode.Usage},
		{"--help", []string{"broker", "status", "--help"}, exitcode.OK},
		{"mistyped top-level command", []string{"depoy", "broker"}, exitcode.Usage},
		{"no command", nil, exitcode.Usage},
		{"help for an unknown topic", []string{"help", "bogus"}, exitcode.Usage},
		{"help for a known topic", []string{"help", "broker", "deploy"}, exitcode.OK},
		{"auto-complete with no shell", []string{"auto-complete"}, exitcode.Usage},
		{"a session with no terminal", k8sEnv("broker", "cli"), exitcode.Failure},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			// echoRunner throughout: the cases that get as far as a handler must not
			// reach a real kubectl, and installing it also skips the binary
			// resolution in App.load, so the suite does not depend on what is
			// installed on the machine running it.
			_, err := runRootWith(t, tc.args, echoRunner)
			if got := exitcode.Code(err); got != tc.want {
				t.Fatalf("`solace-util %s`: exit %d, want %d (err: %v)",
					strings.Join(tc.args, " "), got, tc.want, err)
			}
		})
	}
}

// writeNoPlatformEnv writes a syntactically valid env file that declares no platform
// section at all -- the "add kubernetes:, docker: or podman:" refusal, which is a
// wrong FILE rather than a wrong command line and is classified 2 for the same
// reason: no retry of the same invocation can fix it.
func writeNoPlatformEnv(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "no-platform.yaml")
	if err := os.WriteFile(path, []byte("redundancy:\n  enabled: false\n"), 0o644); err != nil {
		t.Fatalf("write env: %v", err)
	}
	return path
}

// TestEveryArgValidatorIsAUsageError is the drift guard behind markUsageArgs. The
// Args declarations are spread across four files; this walks the BUILT tree rather
// than trusting that the next one added was remembered.
//
// Each validator is offered nothing and then far too much. Every validator in this
// tree refuses one of those, and whichever it refuses must be a usage error. One
// that accepts both is reported too -- not because the command is wrong, but because
// this test has stopped saying anything about it.
func TestEveryArgValidatorIsAUsageError(t *testing.T) {
	root := newRootCmd(&App{})
	tooMany := []string{"a", "b", "c", "d", "e", "f", "g", "h", "i"}

	var checked int
	walkTree(root, func(c *cobra.Command) {
		if c.Args == nil {
			return
		}
		var refused bool
		for _, args := range [][]string{nil, tooMany} {
			err := c.Args(c, args)
			if err == nil {
				continue
			}
			refused = true
			if !exitcode.IsUsage(err) {
				t.Errorf("%s: Args refused %d arguments with a non-usage error: %v",
					c.CommandPath(), len(args), err)
			}
		}
		if !refused {
			t.Errorf("%s: Args accepted both 0 and %d arguments, so this test proves nothing about it",
				c.CommandPath(), len(tooMany))
			return
		}
		checked++
	})
	if checked == 0 {
		t.Fatal("no argument validators found: the walk is not reaching the tree")
	}
}

// TestTheRootRefusesAWordThatIsNoCommand pins how the root ends a run: it is runnable, so
// cobra no longer answers a mistyped command with its own error (an exit 1 before any hook
// of ours runs), and its Args and RunE do, as usage errors -- with a suggestion for a near
// miss, and the help on stderr for no command at all.
func TestTheRootRefusesAWordThatIsNoCommand(t *testing.T) {
	_, err := runRootWith(t, []string{"depoy", "broker"}, echoRunner)
	if !exitcode.IsUsage(err) || !strings.Contains(err.Error(), `unknown command "depoy"`) {
		t.Fatalf("a mistyped top-level command err = %v, want a usage error naming the word", err)
	}
	_, err = runRootWith(t, []string{"brokr"}, echoRunner)
	if err == nil || !strings.Contains(err.Error(), "did you mean broker") {
		t.Errorf("a near miss err = %v, want it to suggest broker", err)
	}

	var help bytes.Buffer
	var runErr error
	stdout := capturetest.Stdout(t, func() {
		root := newRootCmd(&App{})
		root.SetArgs([]string{}) // not nil: cobra then reads the test binary's own arguments
		root.SetOut(io.Discard)
		root.SetErr(&help)
		runErr = root.Execute()
	})
	if !exitcode.IsUsage(runErr) || !strings.Contains(runErr.Error(), "needs a command") {
		t.Errorf("no command err = %v, want a usage error saying it needs one", runErr)
	}
	if stdout != "" || !strings.Contains(help.String(), "Usage:") {
		t.Errorf("no command: stdout %q, stderr %q; want help on stderr and nothing on stdout", stdout, help.String())
	}
}

// TestHelpForAnUnknownTopicIsAUsageError: B's own help command looks the topic up, so the
// refusal does not depend on cobra's wording, and a known topic still prints its help.
func TestHelpForAnUnknownTopicIsAUsageError(t *testing.T) {
	for _, args := range [][]string{{"help", "bogus"}, {"help", "broker", "bogus"}} {
		_, err := runRootWith(t, args, echoRunner)
		if !exitcode.IsUsage(err) || !strings.Contains(err.Error(), "is not a help topic") {
			t.Errorf("%v err = %v, want a usage error saying it is not a help topic", args, err)
		}
	}
	var help bytes.Buffer
	root := newRootCmd(&App{})
	root.SetArgs([]string{"help", "broker", "deploy"})
	root.SetOut(&help)
	root.SetErr(io.Discard)
	if err := root.Execute(); err != nil || !strings.Contains(help.String(), "Applies every prerequisite") {
		t.Errorf("help broker deploy err = %v, help %q, want the command's help", err, help.String())
	}
}

// TestTheExitCodesFollowTheContract runs the shared contract (exitcodetest) over this
// tool's tree, every row, with the echo runner behind it so nothing real runs.
func TestTheExitCodesFollowTheContract(t *testing.T) {
	run := func(args []string) int {
		_, err := runRootWith(t, args, echoRunner)
		return exitcode.Code(err)
	}
	exitcodetest.Assert(t, run, exitcodetest.Cases{
		exitcodetest.NoCommand:          {{"broker"}, {"operator"}},
		exitcodetest.UnknownCommand:     {{"depoy", "broker"}, {"broker", "bogus"}},
		exitcodetest.UnknownFlag:        {{"broker", "status", "--nope"}},
		exitcodetest.UnknownValue:       {k8sEnv("broker", "status", "--pod", "nope"), {"broker", "status", "--platform", "nope"}},
		exitcodetest.WrongArgCount:      {{"validate", "extra"}, {"version", "extra"}},
		exitcodetest.HelpUnknownCommand: {{"help", "bogus"}},
		exitcodetest.Help:               {{"--help"}, {"broker", "status", "--help"}},
		exitcodetest.EnvFileMissing:     {{"broker", "status", "--env", "no/such/file.yaml"}},
	})
}

// attachExits is a Fake whose Attach reports the session status code. Every other call
// answers empty and succeeds, as under the plain Echo runner, so the preflight and the
// argv assertions behave as they do there and only the handed-over session fails. Nothing
// here depends on the command line Echo prints.
func attachExits(code int) *runnertest.Fake {
	return &runnertest.Fake{Script: runnertest.ByKind(nil, nil,
		func(int, runnertest.Call) runnertest.Reply { return runnertest.Reply{Code: code} })}
}

// runFails is a Fake whose streamed Run fails with err -- the non-interactive counterpart
// of attachExits, for proving that the SAME status from a command that is not a handed-over
// session is an ordinary failure. A captured read still answers empty, so a preflight probe
// does not trip it.
func runFails(err error) *runnertest.Fake {
	return &runnertest.Fake{Script: runnertest.ByKind(nil,
		func(int, runnertest.Call) runnertest.Reply { return runnertest.Reply{Err: err} }, nil)}
}

// TestChildExitStatusIsScopedToInteractiveSessions is the property that matters
// about the passthrough: the same child status becomes this tool's exit code from
// `shell` and does NOT from `logs broker`.
//
// Without the scoping, every command would start reporting whatever kubectl or the
// engine happened to exit with, which is neither documentable nor usable in a
// script. Testing both halves against one status is what pins that. The status is
// scripted: a session's Attach reports the code, and a streamed Run fails with the
// same one as an exitcode.Exited error.
func TestChildExitStatusIsScopedToInteractiveSessions(t *testing.T) {
	env := writeStandaloneEnv(t)

	_, err := runRootWith(t, []string{"broker", "shell", "--env", env}, func(a *App) {
		a.Interactive = func() bool { return true }
		a.NewRunner = func(*App) runner.Runner {
			return attachExits(7)
		}
	})
	if got := exitcode.Code(err); got != 7 {
		t.Errorf("shell over a session that exited 7: got %d, want 7 (err: %v)", got, err)
	}

	_, err = runRootWith(t, []string{"broker", "logs", "--env", env}, func(a *App) {
		a.NewRunner = func(*App) runner.Runner {
			return runFails(exitcode.Exited("kubectl", 7))
		}
	})
	if got := exitcode.Code(err); got != exitcode.Failure {
		t.Errorf("logs broker over the same status: got %d, want %d -- the engine's status must not "+
			"escape a command that is not a handed-over session (err: %v)", got, exitcode.Failure, err)
	}
}

// walkTree visits c and every command beneath it.
func walkTree(c *cobra.Command, fn func(*cobra.Command)) {
	fn(c)
	for _, sub := range c.Commands() {
		walkTree(sub, fn)
	}
}
