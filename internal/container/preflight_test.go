package container

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/hafio/go-deploy-utility/runner"
	"github.com/hafio/go-deploy-utility/runner/runnertest"

	"solace/internal/config"
	"solace/internal/render"
)

// TestPreflightRunsBeforeAnything is the layer-7 ordering guarantee on the
// container side: `<runtime> info` is the FIRST thing every mutating operation
// does. Anything that ran before it -- a compose file written, a secret loaded into
// podman's store -- would be host state left behind by a deploy that then failed on
// a stopped daemon.
func TestPreflightRunsBeforeAnything(t *testing.T) {
	cases := []engineEntry{
		{"docker deploy", config.Docker, func(m *Manager) error { return m.Deploy(context.Background(), config.Primary) }},
		{"podman deploy", config.Podman, func(m *Manager) error { return m.Deploy(context.Background(), config.Primary) }},
		{"docker delete", config.Docker, func(m *Manager) error { return m.Delete(context.Background(), false) }},
		{"podman delete", config.Podman, func(m *Manager) error { return m.Delete(context.Background(), false) }},
		{"prep host", config.Docker, func(m *Manager) error { return m.PrepHost(context.Background()) }},
		{"docker start", config.Docker, func(m *Manager) error { return m.Start(context.Background()) }},
		{"podman start", config.Podman, func(m *Manager) error { return m.Start(context.Background()) }},
		{"docker stop", config.Docker, func(m *Manager) error { return m.Stop(context.Background()) }},
		{"podman stop", config.Podman, func(m *Manager) error { return m.Stop(context.Background()) }},
		{"docker restart", config.Docker, func(m *Manager) error { return m.Restart(context.Background()) }},
		{"podman restart", config.Podman, func(m *Manager) error { return m.Restart(context.Background()) }},
	}
	cases = append(cases, readEntries()...)
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Chdir(t.TempDir()) // keep any written artifact out of the repo
			cfg := ctrCfg(tc.p, "false")
			cfg.Podman.QuadletDir = t.TempDir()
			m, rr, _ := newCapMgr(cfg, tc.p)
			m.Geteuid = func() int { return 0 }
			_ = tc.call(m) // the operation's own outcome is asserted elsewhere

			if len(capCalls(rr)) == 0 {
				t.Fatal("no calls recorded: the read-only `info` probe must run first")
			}
			first := capCalls(rr)[0]
			if !viaOutput(first.call) || !eqArgs(first.args, []string{"info"}) {
				t.Fatalf("first call = %+v, want the Output `info` probe", first)
			}
			if first.name != string(tc.p) {
				t.Errorf("probe ran %q, want the configured runtime %q", first.name, tc.p)
			}
		})
	}
}

// TestPreflightFailureStopsTheDeploy: when the engine cannot be reached, Deploy
// stops nonzero with the engine's own error passed through and one actionable hint
// -- and runs nothing else. Without the "runs nothing" half the probe would be
// decoration. The message is containercli.InfoError's, shared with solmq-conn-util, and
// the engine's own output is not repeated in it (stderr already streamed it).
func TestPreflightFailureStopsTheDeploy(t *testing.T) {
	cfg := ctrCfg(config.Docker, "false")
	m, rr, _ := newCapMgr(cfg, config.Docker)
	capOutFail(rr, failOn("info"))

	err := m.Deploy(context.Background(), config.Primary)
	if err == nil {
		t.Fatal("Deploy must fail when the engine cannot be reached")
	}
	msg := err.Error()
	for _, want := range []string{"cannot talk to the Docker engine", "start the daemon", "docker` group"} {
		if !strings.Contains(msg, want) {
			t.Errorf("error = %v, want it to contain %q", msg, want)
		}
	}
	// The engine's own failure is carried, not replaced.
	if !strings.Contains(msg, "injected failure") {
		t.Errorf("error = %v, want it to carry the engine's own error", msg)
	}
	// Nothing else run: no compose, no probe, no secret.
	if len(capCalls(rr)) != 1 {
		t.Errorf("%d calls made after a failed preflight, want only the probe: %+v", len(capCalls(rr)), capCalls(rr))
	}
}

// TestPreflightFailureStopsLifecycle: an unreachable engine must stop Start, Stop
// and Restart before they touch systemd or the runtime -- the same ordering
// guarantee Deploy/Delete/PrepHost already have (TestPreflightFailureStopsTheDeploy).
// These act on an already-deployed broker rather than writing anything, so the
// only postcondition worth pinning is that nothing beyond the probe ran.
func TestPreflightFailureStopsLifecycle(t *testing.T) {
	cases := []struct {
		name string
		call func(*Manager) error
	}{
		{"start", func(m *Manager) error { return m.Start(context.Background()) }},
		{"stop", func(m *Manager) error { return m.Stop(context.Background()) }},
		{"restart", func(m *Manager) error { return m.Restart(context.Background()) }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m, rr, _ := newCapMgr(ctrCfg(config.Docker, "false"), config.Docker)
			capOutFail(rr, failOn("info"))
			if err := tc.call(m); err == nil {
				t.Fatalf("%s must fail when the engine cannot be reached", tc.name)
			}
			if len(capCalls(rr)) != 1 {
				t.Errorf("%d call(s) made after a failed preflight, want only the probe: %+v", len(capCalls(rr)), capCalls(rr))
			}
		})
	}
}

// TestPreflightHintIsPlatformShaped: rootless podman's usual failure is a missing
// user session, and telling that operator to `sudo systemctl start` would start the
// engine their deploy is not using. The tool never starts anything itself.
func TestPreflightHintIsPlatformShaped(t *testing.T) {
	cases := []struct {
		name     string
		p        config.Platform
		rootless bool
		want     []string
		reject   string
	}{
		{"docker", config.Docker, false, []string{"sudo systemctl start docker", "newgrp docker"}, ""},
		{"rootful podman", config.Podman, false, []string{"sudo systemctl start podman.socket"}, ""},
		{"rootless podman", config.Podman, true,
			[]string{"systemctl --user start podman.socket", "enable-linger", "do NOT use sudo"}, "sudo systemctl"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := ctrCfg(tc.p, "false")
			cfg.Podman.Rootful = !tc.rootless
			m, rr, _ := newCapMgr(cfg, tc.p)
			capOutFail(rr, failOn("info"))

			err := m.Preflight(context.Background())
			if err == nil {
				t.Fatal("Preflight must fail when the engine cannot be reached")
			}
			for _, want := range tc.want {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("hint = %v, want it to contain %q", err, want)
				}
			}
			if tc.reject != "" && strings.Contains(err.Error(), tc.reject) {
				t.Errorf("hint = %v, must not suggest %q for a rootless deploy", err, tc.reject)
			}
			// Never an offer to do it for them.
			for _, forbidden := range []string{"starting it for you", "logging in"} {
				if strings.Contains(err.Error(), forbidden) {
					t.Errorf("hint = %v, must not offer to act on the operator's behalf", err)
				}
			}
		})
	}
}

// TestPreflightIsPreviewableUnderDryRun: previewing must stay usable with no engine
// installed at all, so the probe is echoed and its assertion skipped -- the same
// arrangement checkDNS and checkPodmanEUID already use. This is why there is no
// skip flag: the one legitimate reason to skip already has one.
func TestPreflightIsPreviewableUnderDryRun(t *testing.T) {
	m, buf := newEchoMgr(ctrCfg(config.Docker, "false"), config.Docker)
	if err := m.Preflight(context.Background()); err != nil {
		t.Fatalf("Preflight under the Echo runner must not fail: %v", err)
	}
	out := buf.String()
	if !strings.Contains(out, "+ docker info") {
		t.Errorf("dry-run should still show the probe it would run:\n%s", out)
	}
	if !strings.Contains(out, "skipped (preview)") {
		t.Errorf("dry-run should say the assertion was skipped:\n%s", out)
	}
}

// TestComposeSecretEnvNamesCannotBeSystemVars is the config-side half of the
// child-environment rule (engine's TestChildEnvNamesAreNotSystemVariables is the
// other). docker's compose secrets are the ONE place this tool adds variables to a
// child process, and their names are built from config text -- the container name
// and each additional user's name. This proves the fixed literal suffix always
// survives that folding, so no config value can produce a bare PATH, LD_PRELOAD or
// any other name the child's loader reads.
func TestComposeSecretEnvNamesCannotBeSystemVars(t *testing.T) {
	// Names chosen to attack the folding: the exact target, its case variants, and
	// separators that fold to '_'.
	hostile := []string{"PATH", "path", "LD_PRELOAD", "ld.preload", "ld-preload", "IFS", "BASH_ENV"}

	for _, name := range hostile {
		cfg := ctrCfg(config.Docker, "true")
		cfg.Docker.Name = name
		cfg.SEMP.AdditionalUsers = []config.AdditionalUser{
			{Username: name + "-x", Password: "p", AccessLevel: "read-only"},
		}
		// TLS set so the server-certificate secret is in the list too: it is built
		// from the container name like every other name here, so leaving it out would
		// have left the newest variable name uncovered.
		cfg.TLS.Cert, cfg.TLS.CertKey = "certs/tls.crt", "certs/tls.key"
		m, _, _ := newCapMgr(cfg, config.Docker)

		// preview: this test is about NAMES, and a name does not depend on the value.
		// Reading the certificate would need real files for no benefit.
		env, err := m.composeSecretEnv(true)
		if err != nil {
			t.Fatalf("composeSecretEnv: %v", err)
		}
		for _, pair := range env {
			varName, _, _ := strings.Cut(pair, "=")
			for _, bad := range hostile {
				if strings.EqualFold(varName, bad) {
					t.Errorf("docker.name %q produced the child variable %q, which the loader reads", name, varName)
				}
			}
			// The structural reason it cannot: a fixed literal suffix always
			// remains, so the name is never only config text.
			if !strings.Contains(varName, "_PASSWORD") && !strings.Contains(varName, "_PSK") &&
				!strings.Contains(varName, "_PASSPHRASE") && !strings.Contains(varName, "_SERVERCERTIFICATE") {
				t.Errorf("child variable %q carries no fixed suffix; the collision guarantee rests on that suffix", varName)
			}
		}
	}
}

// TestComposeSecretEnvIsTheOnlyChildEnvironment guards the assumption the two tests
// above rest on: if a second code path ever starts adding variables to a child, it
// must be audited the same way. render.ContainerSecrets is that single source: one
// variable per secret. The deploy digest is added by deployDocker alone, under the
// fixed name render.DeployDigestEnvVar.
func TestComposeSecretEnvIsTheOnlyChildEnvironment(t *testing.T) {
	cfg := ctrCfg(config.Docker, "true")
	m, _, _ := newCapMgr(cfg, config.Docker)
	env, err := m.composeSecretEnv(false)
	if err != nil {
		t.Fatalf("composeSecretEnv: %v", err)
	}
	if got, want := len(env), len(render.ContainerSecrets(cfg, config.Docker)); got != want {
		t.Errorf("composeSecretEnv built %d variables from %d secrets; it must pass through exactly the "+
			"secrets render declares, adding none of its own", got, want)
	}
	// And every value is masked in any display path.
	raw, err := m.composeSecretEnv(false)
	if err != nil {
		t.Fatalf("composeSecretEnv: %v", err)
	}
	masked := runner.MaskEnv(raw)
	if strings.Contains(masked, "secret-pass") || strings.Contains(masked, "test-psk") {
		t.Errorf("MaskEnv leaked a secret value: %q", masked)
	}
	// With a certificate, exactly the variables render names: each EnvVar.
	cfg.TLS.Cert, cfg.TLS.CertKey = "certs/tls.crt", "certs/tls.key"
	var names []string
	for _, s := range render.ContainerSecrets(cfg, config.Docker) {
		names = append(names, s.EnvVar())
	}
	withCert, err := m.composeSecretEnv(true)
	if err != nil {
		t.Fatalf("composeSecretEnv: %v", err)
	}
	var got []string
	for _, pair := range withCert {
		name, _, _ := strings.Cut(pair, "=")
		got = append(got, name)
	}
	if !slices.Equal(got, names) {
		t.Errorf("child variables = %v, want exactly %v", got, names)
	}
}

// engineEntry is one Manager entry that reaches the engine, run on a platform.
type engineEntry struct {
	name string
	p    config.Platform
	call func(*Manager) error
}

// readEntries is every entry that reaches the engine without changing the host -- the
// status, log, session, copy and validate entries -- on both platforms, so they ask the
// engine first like the mutating ones.
func readEntries() []engineEntry {
	ctx := context.Background()
	var out []engineEntry
	for _, p := range []config.Platform{config.Docker, config.Podman} {
		for _, e := range []struct {
			name string
			call func(*Manager) error
		}{
			{"status", func(m *Manager) error { return m.Status(ctx) }},
			{"status all", func(m *Manager) error { return m.StatusAll(ctx, true) }},
			{"logs", func(m *Manager) error { return m.Logs(ctx, runner.LogOptions{}) }},
			{"cli", func(m *Manager) error { return m.CLI(ctx) }},
			{"shell", func(m *Manager) error { return m.Shell(ctx) }},
			{"describe", func(m *Manager) error { return m.Describe(ctx) }},
			{"copy from", func(m *Manager) error { return m.CopyFrom(ctx, []string{"/tmp/a.log"}) }},
			{"copy into", func(m *Manager) error { return m.CopyInto(ctx, []string{"a.cli"}, "/tmp") }},
			{"check", func(m *Manager) error { return m.Check(ctx) }},
		} {
			out = append(out, engineEntry{string(p) + " " + e.name, p, e.call})
		}
	}
	return out
}

// TestAnEngineThatDoesNotAnswerRunsNothingElse: every entry that reaches the engine stops at
// a refused `<runtime> info` with that error, and makes no other call -- not a listing, not an
// exec, not a copy, not a compose or systemd command -- so a stopped daemon is one error
// and never a half-run command.
func TestAnEngineThatDoesNotAnswerRunsNothingElse(t *testing.T) {
	ctx := context.Background()
	entries := readEntries()
	for _, p := range []config.Platform{config.Docker, config.Podman} {
		entries = append(entries,
			engineEntry{string(p) + " deploy", p, func(m *Manager) error { return m.Deploy(ctx, config.Primary) }},
			engineEntry{string(p) + " prep host", p, func(m *Manager) error { return m.PrepHost(ctx) }})
	}
	for _, tc := range entries {
		t.Run(tc.name, func(t *testing.T) {
			t.Chdir(t.TempDir())
			cfg := ctrCfg(tc.p, "false")
			cfg.Podman.QuadletDir = t.TempDir()
			m, rr, _ := newCapMgr(cfg, tc.p)
			m.Geteuid = func() int { return 0 }
			capOutErr(rr, errors.New("daemon is down"))
			err := tc.call(m)
			if err == nil || !strings.Contains(err.Error(), "daemon is down") {
				t.Fatalf("err = %v, want the engine's own error", err)
			}
			if len(capCalls(rr)) != 1 || !eqArgs(capCalls(rr)[0].args, []string{"info"}) {
				t.Errorf("calls = %+v, want `info` alone", capCalls(rr))
			}
			if m.EngineChecked {
				t.Error("a refused check must not count as made")
			}
		})
	}
}

// TestTheEngineIsAskedOncePerManager: a command that reaches the engine through two entries
// (status --detail is Status then Describe) asks `info` once, a caller that has already asked
// is believed, and a check that failed is asked again by the next entry.
func TestTheEngineIsAskedOncePerManager(t *testing.T) {
	ctx := context.Background()
	infos := func(rr *runnertest.Fake) int {
		n := 0
		for _, c := range capCalls(rr) {
			if eqArgs(c.args, []string{"info"}) {
				n++
			}
		}
		return n
	}
	t.Run("two entries, one check", func(t *testing.T) {
		m, rr, _ := newCapMgr(ctrCfg(config.Docker, "false"), config.Docker)
		if err := m.Status(ctx); err != nil {
			t.Fatalf("Status: %v", err)
		}
		if err := m.Describe(ctx); err != nil {
			t.Fatalf("Describe: %v", err)
		}
		if n := infos(rr); n != 1 {
			t.Errorf("%d `info` calls, want 1:\n%+v", n, capCalls(rr))
		}
	})
	t.Run("a deploy checks once however many steps need it", func(t *testing.T) {
		t.Chdir(t.TempDir())
		m, rr, _ := newCapMgr(ctrCfg(config.Docker, "false"), config.Docker)
		if err := m.Deploy(ctx, config.Primary); err != nil {
			t.Fatalf("Deploy: %v", err)
		}
		if n := infos(rr); n != 1 {
			t.Errorf("%d `info` calls, want 1:\n%+v", n, capCalls(rr))
		}
	})
	t.Run("a check the caller already made is not made again", func(t *testing.T) {
		m, rr, _ := newCapMgr(ctrCfg(config.Docker, "false"), config.Docker)
		m.EngineChecked = true
		if err := m.Describe(ctx); err != nil {
			t.Fatalf("Describe: %v", err)
		}
		if n := infos(rr); n != 0 {
			t.Errorf("%d `info` calls, want none:\n%+v", n, capCalls(rr))
		}
	})
	t.Run("a failed check is asked again", func(t *testing.T) {
		m, rr, _ := newCapMgr(ctrCfg(config.Docker, "false"), config.Docker)
		capOutErr(rr, errors.New("daemon is down"))
		if err := m.Status(ctx); err == nil {
			t.Fatal("Status should fail on a refused check")
		}
		capOutErr(rr, nil)
		if err := m.Status(ctx); err != nil {
			t.Fatalf("Status after the daemon came up: %v", err)
		}
		if n := infos(rr); n != 2 {
			t.Errorf("%d `info` calls, want 2 (one refused, one answered):\n%+v", n, capCalls(rr))
		}
	})
}
