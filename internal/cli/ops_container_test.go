package cli

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hafio/go-deploy-utility/capturetest"
	"github.com/hafio/go-deploy-utility/exitcode"
	"github.com/hafio/go-deploy-utility/runner"
	"github.com/hafio/go-deploy-utility/runner/runnertest"

	"solace/internal/config"
)

// ctrBrokerCommands are the docker/podman commands that reach the engine only through the
// exec transport, in the form that asks a question or goes straight to the broker. Each is
// run on the standalone container env file.
var ctrBrokerCommands = [][]string{
	{"broker", "configure", "server-certs", "--remove"},
	{"broker", "configure", "domain-certs", "--remove"},
	{"broker", "configure", "product-keys", "--remove"},
	{"broker", "configure", "default-vpn"},
	{"broker", "configure", "default-users"},
	{"broker", "perform", "export-config"},
	{"broker", "perform", "gather-diagnostics"},
	{"broker", "perform", "semp-login-check"},
}

// isEngineInfo is the engine check: `<runtime> info`.
func isEngineInfo(c runnertest.Call) bool {
	return (c.Name() == "docker" || c.Name() == "podman") && len(c.Args()) == 1 && c.Args()[0] == "info"
}

// readRecorder is a prompt source that notes how many calls the runner had seen when the
// question was first read, so a test can say what came before the question.
type readRecorder struct {
	io.Reader
	rr   *runnertest.Fake
	seen *[]int
}

func (r readRecorder) Read(p []byte) (int, error) {
	*r.seen = append(*r.seen, len(r.rr.Calls()))
	return r.Reader.Read(p)
}

// TestContainerBrokerCommandsCheckTheEngineOnceFirst: every broker command that goes through
// the exec transport runs `<runtime> info` once, as its first call, and before it asks its
// question: a question answered "no" has had the engine checked, and a run that goes on
// checks it once, not once per exec.
func TestContainerBrokerCommandsCheckTheEngineOnceFirst(t *testing.T) {
	for _, platform := range []config.Platform{config.Docker, config.Podman} {
		for _, args := range ctrBrokerCommands {
			t.Run(string(platform)+" "+strings.Join(args[1:], " "), func(t *testing.T) {
				rr := opFake(ops{})
				var asked []int
				capturetest.Stderr(t, func() {
					// The command's own outcome is not the point (this runner answers nothing, so
					// some end in an error of their own): what ran, and in what order, is.
					_, _ = runRootWith(t, append(append([]string{}, args...), "--platform", string(platform),
						"--env", writeCtrStandaloneEnv(t)), func(a *App) {
						a.NewRunner = func(*App) runner.Runner { return rr }
						a.Geteuid = func() int { return -1 }
						a.Interactive = func() bool { return true }
						a.PromptIn = readRecorder{Reader: strings.NewReader("n\n"), rr: rr, seen: &asked}
					})
				})
				infos := 0
				for _, c := range rr.Calls() {
					if isEngineInfo(c) {
						infos++
					}
				}
				if infos != 1 || !isEngineInfo(rr.Calls()[0]) {
					t.Errorf("want one `info`, as the first call:\n%s", rr.Dump())
				}
				for _, n := range asked {
					if n < 1 {
						t.Errorf("the question was read before the engine check:\n%s", rr.Dump())
					}
				}
			})
		}
	}
}

// TestAContainerBrokerCommandStopsWhenTheEngineDoesNotAnswer: an engine that refuses `info` is
// exit 1 with the engine's own error, and the command asks nothing and makes no other call --
// whatever it would have done to the broker.
func TestAContainerBrokerCommandStopsWhenTheEngineDoesNotAnswer(t *testing.T) {
	down := errors.New("daemon is down")
	standalone := writeCtrStandaloneEnv(t)
	writeCLIScript(t, standalone, "setup.cli")
	runSh := filepath.Join(filepath.Dir(standalone), "cli", "run.sh")
	artifact := filepath.Join(t.TempDir(), "broker.cli")
	for _, f := range []string{runSh, artifact} {
		if err := os.WriteFile(f, []byte("home\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	type command struct {
		env  string
		args []string
	}
	var commands []command
	for _, args := range ctrBrokerCommands {
		commands = append(commands, command{standalone, args})
	}
	// Those that need a file, or a redundancy group, to get as far as the engine.
	commands = append(commands,
		command{standalone, []string{"broker", "perform", "import-config", artifact}},
		command{standalone, []string{"broker", "perform", "cli-script", "setup.cli"}},
		command{standalone, []string{"broker", "perform", "shell-script", "run.sh"}},
		command{standalone, []string{"broker", "configure", "data-replication"}},
		command{standalone, []string{"broker", "perform", "data-replication"}},
		command{sampleEnv, []string{"broker", "perform", "assert-leader", "--pod", "primary"}},
		command{sampleEnv, []string{"broker", "perform", "redundancy-test", "--pod", "primary"}})
	for _, c := range commands {
		args := c.args
		t.Run(strings.Join(args[1:3], " "), func(t *testing.T) {
			rr := opFake(ops{fail: func(c runnertest.Call) error {
				if isEngineInfo(c) {
					return down
				}
				return nil
			}})
			reads := 0
			var err error
			capturetest.Stderr(t, func() {
				_, err = runRootWith(t, append(append([]string{}, args...), "--platform", "docker",
					"--env", c.env), func(a *App) {
					a.NewRunner = func(*App) runner.Runner { return rr }
					a.Interactive = func() bool { return true }
					a.PromptIn = exportconfigReadCounter{Reader: strings.NewReader("y\n"), n: &reads}
				})
			})
			if err == nil || !errors.Is(err, down) {
				t.Fatalf("err = %v, want the engine's own error", err)
			}
			if code := exitcode.Code(err); code != exitcode.Failure {
				t.Errorf("exit code = %d, want %d", code, exitcode.Failure)
			}
			if len(rr.Calls()) != 1 || reads != 0 {
				t.Errorf("a refused engine check must be the only call and ask nothing (prompt reads %d):\n%s",
					reads, rr.Dump())
			}
		})
	}
}

// TestCtrManagerHonoursAnEngineCheckAlreadyMade: a command that checked the engine itself
// (engineUp) builds a Manager that does not check again.
func TestCtrManagerHonoursAnEngineCheckAlreadyMade(t *testing.T) {
	if ctrManager(&App{}).EngineChecked {
		t.Error("a Manager of a command that has not checked the engine must check it")
	}
	if !ctrManager(&App{engineChecked: true}).EngineChecked {
		t.Error("a check the command already made must reach the Manager")
	}
}

// TestACommandThatReachesTheEngineTwiceChecksItOnce: `status --detail` is Status then
// Describe, and a deploy is the compare, the host preparation and the writes; each asks `info`
// once. Under --watch the status command is built again on every refresh and so asks once
// per refresh.
func TestACommandThatReachesTheEngineTwiceChecksItOnce(t *testing.T) {
	for _, tc := range []struct {
		name string
		args []string
	}{
		{"status --detail", []string{"broker", "status", "--detail"}},
		{"deploy", []string{"broker", "deploy", "--pod", "primary"}},
		{"validate", []string{"validate"}},
	} {
		for _, platform := range []config.Platform{config.Docker, config.Podman} {
			t.Run(tc.name+" "+string(platform), func(t *testing.T) {
				out, err := runRootWith(t, append(append([]string{}, tc.args...), "--platform", string(platform),
					"--env", writeCtrStandaloneEnv(t)), func(a *App) {
					a.Interactive = func() bool { return false }
					echoRunner(a)
				})
				if err != nil {
					t.Fatalf("err = %v, want nil", err)
				}
				if n := strings.Count(out, "+ "+string(platform)+" info\n"); n != 1 {
					t.Errorf("%d `info` calls, want 1:\n%s", n, out)
				}
			})
		}
	}
}
