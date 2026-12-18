package container

import (
	"context"
	"io"
	"slices"
	"strings"
	"testing"

	"github.com/hafio/go-deploy-utility/runner"
	"github.com/hafio/go-deploy-utility/runner/runnertest"

	"solace/internal/broker"
	"solace/internal/config"
)

// contextCtrCfg is the docker ctrCfg with docker.context set, which reaches every docker
// command line as `--context <name>` ahead of the call's own arguments -- the one way the
// runtime now carries leading arguments, and what the compose plugin's command line
// derives from too (`docker --context <name> compose`).
func contextCtrCfg() *config.Config {
	cfg := ctrCfg(config.Docker, "true")
	cfg.Docker.Context = "lima-vm"
	return cfg
}

// badCLICtrCfg is the docker ctrCfg with a docker.cli the module's client refuses (two
// words: a program is one token), as an env file that tried to choose its own command line
// would write it. This Config never went through config.Load, which is the executor half of
// the module's check that these tests exercise: every client checks its Config when it is
// built. Which programs are refused is the module's own tests' (containercli, kube).
func badCLICtrCfg() *config.Config {
	cfg := ctrCfg(config.Docker, "true")
	cfg.Docker.CLI = "two words"
	return cfg
}

// TestCtrExecutorRefusesAClientKeyTheModuleRefuses is the container half of layer 5: the
// Manager and the transport are built straight from a *config.Config that never
// went through config.Load, so nothing validated it -- and every path that could
// reach exec must still refuse, handing nothing to the runner.
func TestCtrExecutorRefusesAClientKeyTheModuleRefuses(t *testing.T) {
	calls := []struct {
		name string
		call func(*config.Config, *runnertest.Fake) error
	}{
		{"run", func(cfg *config.Config, rr *runnertest.Fake) error {
			return mgrOver(rr, cfg).Logs(context.Background(), runner.LogOptions{})
		}},
		{"output", func(cfg *config.Config, rr *runnertest.Fake) error {
			return mgrOver(rr, cfg).checkCompose(context.Background())
		}},
		{"compose", func(cfg *config.Config, rr *runnertest.Fake) error {
			return mgrOver(rr, cfg).deleteDocker(context.Background())
		}},
		{"lifecycle", func(cfg *config.Config, rr *runnertest.Fake) error {
			return mgrOver(rr, cfg).Start(context.Background())
		}},
		{"podman deploy", func(cfg *config.Config, rr *runnertest.Fake) error {
			// The unit is rendered before anything runs, and the module refuses an empty
			// podman block, so the block is filled as a load would fill it: the refusal
			// under test is the runtime's, not the renderer's.
			cfg.Podman = ctrCfg(config.Podman, "true").Podman
			cfg.Podman.CLI = cfg.Docker.CLI
			m := NewManager(rr, cfg, config.Podman, nil, io.Discard)
			m.Resolve = func(string) bool { return true }
			return m.deployPodman(context.Background(), cfg.ResolveNode(config.Primary), nil)
		}},
		{"listing", func(cfg *config.Config, rr *runnertest.Fake) error {
			_, err := mgrOver(rr, cfg).listContainers(context.Background())
			return err
		}},
		{"inspect", func(cfg *config.Config, rr *runnertest.Fake) error {
			_, err := mgrOver(rr, cfg).inspectContainer(context.Background(), "solace")
			return err
		}},
		{"deploy compose", func(cfg *config.Config, rr *runnertest.Fake) error {
			return mgrOver(rr, cfg).deployDocker(context.Background(), cfg.ResolveNode(config.Primary))
		}},
		{"deploy", func(cfg *config.Config, rr *runnertest.Fake) error {
			// The standalone compose binary does not derive from docker.cli, so only the
			// runtime is refused: the digest probe and `ps` need it, and must not be
			// reached without it.
			cfg.Docker.Compose = "standalone"
			return mgrOver(rr, cfg).deployDocker(context.Background(), cfg.ResolveNode(config.Primary))
		}},
		{"interactive", func(cfg *config.Config, rr *runnertest.Fake) error {
			return mgrOver(rr, cfg).CLI(context.Background())
		}},
		{"preflight", func(cfg *config.Config, rr *runnertest.Fake) error {
			return mgrOver(rr, cfg).Preflight(context.Background())
		}},
		{"transport exec", func(cfg *config.Config, rr *runnertest.Fake) error {
			return quietTransport(rr, cfg, config.Docker).Run(context.Background(), config.Primary, "ls")
		}},
		{"transport output", func(cfg *config.Config, rr *runnertest.Fake) error {
			_, err := quietTransport(rr, cfg, config.Docker).Output(context.Background(), config.Primary, "ls")
			return err
		}},
		{"transport outputInput", func(cfg *config.Config, rr *runnertest.Fake) error {
			_, err := quietTransport(rr, cfg, config.Docker).OutputInput(context.Background(), config.Primary, []byte("i"), "cat")
			return err
		}},
		{"transport upload", func(cfg *config.Config, rr *runnertest.Fake) error {
			return quietTransport(rr, cfg, config.Docker).Upload(context.Background(), config.Primary, []byte("b"), "/tmp/f")
		}},
		{"transport uploadFile", func(cfg *config.Config, rr *runnertest.Fake) error {
			return quietTransport(rr, cfg, config.Docker).UploadFile(context.Background(), config.Primary, "l", "/tmp/d")
		}},
		{"transport download", func(cfg *config.Config, rr *runnertest.Fake) error {
			return quietTransport(rr, cfg, config.Docker).Download(context.Background(), config.Primary, "/tmp/r", "l")
		}},
	}
	for _, tc := range calls {
		t.Run(tc.name, func(t *testing.T) {
			rr := capFake()
			err := tc.call(badCLICtrCfg(), rr)
			if err == nil {
				t.Fatal("a refused client key reached the runner")
			}
			if strings.Contains(err.Error(), "two words") {
				t.Errorf("error = %v, must not show the value", err)
			}
			if len(rr.Calls()) != 0 {
				t.Errorf("%d call(s) reached the runner before the refusal: %+v", len(rr.Calls()), rr.Calls())
			}
		})
	}
}

// mgrOver builds a Manager over an arbitrary runner and config for the guard tests,
// bypassing newCapMgr's fixed fixture.
func mgrOver(rr *runnertest.Fake, cfg *config.Config) *Manager {
	m := NewManager(rr, cfg, config.Docker, nil, io.Discard)
	m.Resolve = func(string) bool { return true }
	return m
}

// withContext is the argv contextCtrCfg contributes ahead of every subcommand, after
// argv[0].
func withContext(rest ...string) []string {
	return append([]string{"--context=lima-vm"}, rest...)
}

// TestManagerCheckProbesInfoThenCompose: on docker the engine check is `info` and the compose
// command is probed after it, and the compose plugin's command line derives from the
// runtime's -- a docker.context must yield `docker --context <name> compose`, not a
// bare `docker compose` that would reach another engine. `version` is not asked.
func TestManagerCheckProbesInfoThenCompose(t *testing.T) {
	m, rr, _ := newCapMgr(contextCtrCfg(), config.Docker)
	if err := m.Preflight(context.Background()); err != nil {
		t.Fatalf("Preflight: %v", err)
	}
	if err := m.checkCompose(context.Background()); err != nil {
		t.Fatalf("checkCompose: %v", err)
	}
	if len(rr.Calls()) != 2 {
		t.Fatalf("calls = %+v, want the engine check then the compose check", rr.Calls())
	}
	if !slices.Equal(rr.Calls()[0].Args(), withContext("info")) {
		t.Errorf("the engine check should be `info` with the context:\n%+v", rr.Calls())
	}
	if !slices.Equal(rr.Calls()[1].Args(), withContext("compose", "version")) {
		t.Errorf("checkCompose should probe compose with the context:\n%+v", rr.Calls())
	}
	if hasCall(rr, "docker", withContext("version")) {
		t.Errorf("the runtime's `version` is no longer asked:\n%+v", rr.Calls())
	}
}

// TestManagerHonoursRuntime: the manager's own shell-outs run argv[0] from the
// configured runtime with its leading arguments (docker.context) ahead of the
// subcommand.
func TestManagerHonoursRuntime(t *testing.T) {
	cases := []struct {
		name     string
		call     func(*Manager) error
		via      func(runnertest.Call) bool
		wantArgs []string
	}{
		{
			name:     "run",
			call:     func(m *Manager) error { return m.Logs(context.Background(), runner.LogOptions{}) },
			via:      viaRun,
			wantArgs: withContext("logs", "solace"),
		},
		{
			// The compose probe is the last call of Check; the engine check before it is
			// asserted separately in TestManagerCheckProbesInfoThenCompose.
			name:     "output",
			call:     func(m *Manager) error { return m.checkCompose(context.Background()) },
			via:      viaOutput,
			wantArgs: withContext("compose", "version"),
		},
		{
			name:     "cli",
			call:     func(m *Manager) error { return m.CLI(context.Background()) },
			via:      viaAttach,
			wantArgs: withContext("exec", "-i", "-t", "solace", "cli", "-A"),
		},
		{
			name:     "shell",
			call:     func(m *Manager) error { return m.Shell(context.Background()) },
			via:      viaAttach,
			wantArgs: withContext("exec", "-i", "-t", "solace", "bash"),
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m, rr, _ := newCapMgr(contextCtrCfg(), config.Docker)
			if err := tc.call(m); err != nil {
				t.Fatalf("call: %v", err)
			}
			got := rr.Last()
			if !tc.via(got) {
				t.Errorf("%s: the call = %s is not of the kind the row wants", tc.name, got.Kind())
			}
			if got.Name() != "docker" {
				t.Errorf("argv[0] = %q, want docker (docker.cli unset)", got.Name())
			}
			if !slices.Equal(got.Args(), tc.wantArgs) {
				t.Errorf("args = %v, want %v", got.Args(), tc.wantArgs)
			}
		})
	}
}

// TestCtrTransportHonoursRuntime: the node-local broker transport uses the same
// configured command for exec and cp.
func TestCtrTransportHonoursRuntime(t *testing.T) {
	cases := []struct {
		name     string
		call     func(broker.Transport) error
		via      func(runnertest.Call) bool
		wantArgs []string
	}{
		{
			name: "exec",
			call: func(tr broker.Transport) error {
				return tr.Run(context.Background(), config.Primary, "ls")
			},
			via:      viaRun,
			wantArgs: withContext("exec", "solace", "ls"),
		},
		{
			name: "upload rides stdin",
			call: func(tr broker.Transport) error {
				return tr.Upload(context.Background(), config.Primary, []byte("body"), "/tmp/f")
			},
			via:      viaRunInput,
			wantArgs: withContext("exec", "-i", "solace", "sh", "-c"),
		},
		{
			name: "cp out",
			call: func(tr broker.Transport) error {
				return tr.Download(context.Background(), config.Primary, "/tmp/remote", "local")
			},
			via:      viaRun,
			wantArgs: withContext("cp", "solace:/tmp/remote", "local"),
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rr := capFake()
			tr := quietTransport(rr, contextCtrCfg(), config.Docker)
			if err := tc.call(tr); err != nil {
				t.Fatalf("call: %v", err)
			}
			got := rr.Last()
			if !tc.via(got) {
				t.Errorf("%s: the call = %s is not of the kind the row wants", tc.name, got.Kind())
			}
			if got.Name() != "docker" {
				t.Errorf("argv[0] = %q, want docker (docker.cli unset)", got.Name())
			}
			args := got.Args()
			if tc.name == "upload rides stdin" && len(args) > len(tc.wantArgs) {
				args = args[:len(tc.wantArgs)] // the script after -c is the module's
			}
			if !slices.Equal(args, tc.wantArgs) {
				t.Errorf("args = %v, want %v", got.Args(), tc.wantArgs)
			}
		})
	}
}

// TestCtrRuntimeDefaultArgvUnchanged: with a single-token runtime the argv is
// exactly what it was before runtime became a command, so no existing
// `+ docker ...` / `+ podman ...` assertion shifts.
func TestCtrRuntimeDefaultArgvUnchanged(t *testing.T) {
	for _, p := range []config.Platform{config.Docker, config.Podman} {
		m, rr, _ := newCapMgr(ctrCfg(p, "true"), p)
		if err := m.Logs(context.Background(), runner.LogOptions{}); err != nil {
			t.Fatalf("%s Logs: %v", p, err)
		}
		got := rr.Last()
		if got.Name() != string(p) {
			t.Errorf("argv[0] = %q, want %q", got.Name(), p)
		}
		wantName := "solace"
		if p == config.Podman {
			wantName = "sol-pod"
		}
		if !slices.Equal(got.Args(), []string{"logs", wantName}) {
			t.Errorf("%s args = %v, want [logs %s] with no prefix", p, got.Args(), wantName)
		}
	}
}
