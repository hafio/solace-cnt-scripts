package container

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"strings"
	"testing"

	"github.com/hafio/go-deploy-utility/exitcode"
	"github.com/hafio/go-deploy-utility/rootless"
	"github.com/hafio/go-deploy-utility/runner"
	"github.com/hafio/go-deploy-utility/runner/runnertest"

	"solace/internal/broker"
	"solace/internal/config"
)

// --- scripted runnertest.Fake -------------------------------------------------
//
// Every test holds a plain *runnertest.Fake. capFake builds one that answers every call with
// nothing and success (bar the unit program below); a test shapes the answers by layering
// them with capOutFor, capOutErr, capOutFail and capFail, each of which wraps the Fake's
// Script and changes only its own part of the answer. A captured read is a call whose
// stdout is not a file, a streamed one a call whose stdout is a file (the process's own),
// and an attached session is an Attach; the last layer set for a part wins, as the last
// assignment to a field did before.

// capCall is one recorded call, split into the parts the assertions read.
type capCall struct {
	call  runnertest.Call // the recorded call; the via* predicates take it
	name  string
	args  []string
	stdin string
	env   []string // the extra "KEY=value" pairs given to the child
}

func capCallOf(c runnertest.Call) capCall {
	return capCall{call: c, name: c.Argv[0], args: c.Argv[1:], stdin: string(c.Stdin), env: c.Env}
}

// capCalls is every call rr recorded, in order.
func capCalls(rr *runnertest.Fake) []capCall {
	var out []capCall
	for _, c := range rr.Calls() {
		out = append(out, capCallOf(c))
	}
	return out
}

// lastCall is the last call rr recorded, the zero capCall when there is none.
func lastCall(rr *runnertest.Fake) capCall {
	calls := capCalls(rr)
	if len(calls) == 0 {
		return capCall{}
	}
	return calls[len(calls)-1]
}

// The kind of a call, the way the retired five-method Runner interface told them apart: a
// captured stdout is Output (OutputInput with stdin), a streamed one is Run (RunEnv with an
// environment, RunInput with stdin) and an attached session is Attach.
func viaOutput(c runnertest.Call) bool      { return !c.Attach && !c.Streamed() && c.Stdin == nil }
func viaOutputInput(c runnertest.Call) bool { return !c.Attach && !c.Streamed() && c.Stdin != nil }
func viaRun(c runnertest.Call) bool         { return c.Streamed() && c.Env == nil && c.Stdin == nil }
func viaRunEnv(c runnertest.Call) bool      { return c.Streamed() && c.Env != nil }
func viaRunInput(c runnertest.Call) bool    { return c.Streamed() && c.Env == nil && c.Stdin != nil }
func viaAttach(c runnertest.Call) bool      { return c.Attach }

// captured is a call that answers with its stdout, which an Attach never does.
func captured(c runnertest.Call) bool { return !c.Attach && !c.Streamed() }

// unitProgram is the answer to systemd's reading of the unit's program, which a podman deploy
// holds podman.cli to: the quadlet generator's podman unless a test says otherwise.
func unitProgram(out []byte, c runnertest.Call) []byte {
	if !strings.Contains(string(out), "ExecStart=") && c.Argv[0] == "systemctl" && c.HasToken("show") && c.HasToken("ExecStart") {
		return []byte(unitExecStart + "\n")
	}
	return out
}

// capFake is a Fake that answers every call with nothing and success.
func capFake() *runnertest.Fake {
	return &runnertest.Fake{Script: func(_ int, c runnertest.Call) runnertest.Reply {
		if captured(c) {
			return runnertest.Reply{Stdout: string(unitProgram(nil, c))}
		}
		return runnertest.Reply{}
	}}
}

// capLayer wraps rr's Script: f is handed the call and the reply the layers beneath it gave.
func capLayer(rr *runnertest.Fake, f func(c runnertest.Call, r runnertest.Reply) runnertest.Reply) {
	under := rr.Script
	rr.Script = func(n int, c runnertest.Call) runnertest.Reply { return f(c, under(n, c)) }
}

// capOutFor makes a captured read answer what fn returns for its command name and args; nil
// answers nothing.
func capOutFor(rr *runnertest.Fake, fn func(name string, args []string) []byte) {
	capLayer(rr, func(c runnertest.Call, r runnertest.Reply) runnertest.Reply {
		if captured(c) {
			r.Stdout = string(unitProgram(fn(c.Argv[0], c.Argv[1:]), c))
		}
		return r
	})
}

// capOutOver is capOutFor with the answer the layers beneath gave, so a layer can change one
// answer and leave the rest.
func capOutOver(rr *runnertest.Fake, fn func(under []byte, name string, args []string) []byte) {
	capLayer(rr, func(c runnertest.Call, r runnertest.Reply) runnertest.Reply {
		if captured(c) {
			var under []byte
			if r.Stdout != "" {
				under = []byte(r.Stdout)
			}
			r.Stdout = string(unitProgram(fn(under, c.Argv[0], c.Argv[1:]), c))
		}
		return r
	})
}

// capAnswers is what rr answers a captured read with as its layers stand now, as a function of
// the command name and args; nil when it answers nothing. Later layers do not change it.
func capAnswers(rr *runnertest.Fake) func(name string, args []string) []byte {
	under := rr.Script
	return func(name string, args []string) []byte {
		c := runnertest.Call{Argv: append([]string{name}, args...), Stdout: &bytes.Buffer{}}
		if out := under(0, c).Stdout; out != "" {
			return []byte(out)
		}
		return nil
	}
}

// capOut makes every captured read answer out.
func capOut(rr *runnertest.Fake, out []byte) {
	capOutFor(rr, func(string, []string) []byte { return out })
}

// capOutErr makes every captured read fail with err (none when nil), after its answer is
// written, as a command that ran and failed does.
func capOutErr(rr *runnertest.Fake, err error) {
	capOutFail(rr, func(string, []string) error { return err })
}

// capOutFail is the same for the captured reads fn names: the error fn returns, none when
// it returns nil. It exists because capOutErr fails every captured command, which cannot
// single out one of two probes in the same call (the engine version probe vs the compose
// one).
func capOutFail(rr *runnertest.Fake, fn func(name string, args []string) error) {
	capLayer(rr, func(c runnertest.Call, r runnertest.Reply) runnertest.Reply {
		if captured(c) {
			r.Err = fn(c.Argv[0], c.Argv[1:])
		}
		return r
	})
}

// capFail makes the streamed calls and the attached sessions fn names fail with the error fn
// returns, none when it returns nil, so a test can drive the manager's error-wrap branches
// for a specific command.
func capFail(rr *runnertest.Fake, fn func(name string, args []string) error) {
	capLayer(rr, func(c runnertest.Call, r runnertest.Reply) runnertest.Reply {
		if !captured(c) {
			r.Err = fn(c.Argv[0], c.Argv[1:])
		}
		return r
	})
}

// injected is the error failOn hands back: it carries an exit status, the way the runner's
// error for a command that ran and failed does, so the clients classify it as a failure of a
// command that ran (and word it) rather than as one that never started.
type injected struct{ msg string }

func (e injected) Error() string { return e.msg }
func (injected) ExitCode() int   { return 1 }

// failOn builds a capFail hook that errors when the command name or any of
// its args contains substr, so a test can target one command (e.g. "daemon-reload",
// "chown", "compose") and assert the manager wraps its failure.
func failOn(substr string) func(name string, args []string) error {
	return func(name string, args []string) error {
		if strings.Contains(name, substr) {
			return injected{fmt.Sprintf("injected failure for %q", name)}
		}
		for _, a := range args {
			if strings.Contains(a, substr) {
				return injected{fmt.Sprintf("injected failure for %q", substr)}
			}
		}
		return nil
	}
}

func eqArgs(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func dockerCfg() *config.Config {
	c := &config.Config{}
	c.Docker.Name = "solace"
	return c
}

func podmanCfg() *config.Config {
	c := &config.Config{}
	c.Podman.Name = "sol-pod"
	return c
}

// --- exec argv: `<runtime> exec [-i] <name> argv...`, never a `--` -----------

func TestTransportExecArgs(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		name string
		cfg  *config.Config
		p    config.Platform
		call func(tr broker.Transport)
		via  func(runnertest.Call) bool // the kind of call the transport must make
		want capCall
	}{
		{
			"docker Run has no -- and no -i",
			dockerCfg(), config.Docker,
			func(tr broker.Transport) { _ = tr.Run(ctx, config.Primary, "show", "version") },
			viaRun,
			capCall{name: "docker", args: []string{"exec", "solace", "show", "version"}},
		},
		{
			"docker Output ignores role (node-local)",
			dockerCfg(), config.Docker,
			func(tr broker.Transport) { _, _ = tr.Output(ctx, config.Backup, "hostname") },
			viaOutput,
			capCall{name: "docker", args: []string{"exec", "solace", "hostname"}},
		},
		{
			"podman OutputInput adds -i and rides stdin",
			podmanCfg(), config.Podman,
			func(tr broker.Transport) {
				_, _ = tr.OutputInput(ctx, config.Monitor, []byte("user = \"a:b\"\n"), "curl", "-K", "-")
			},
			viaOutputInput,
			capCall{name: "podman",
				args:  []string{"exec", "-i", "sol-pod", "curl", "-K", "-"},
				stdin: "user = \"a:b\"\n"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rr := capFake()
			tr := quietTransport(rr, tc.cfg, tc.p)
			tc.call(tr)
			got := lastCall(rr)
			if !tc.via(got.call) || got.name != tc.want.name || !eqArgs(got.args, tc.want.args) || got.stdin != tc.want.stdin {
				t.Errorf("%s\n got: %+v\nwant: %+v", tc.name, got, tc.want)
			}
			for _, a := range got.args {
				if a == "--" {
					t.Error("`--` must never appear in a container exec (docker exec rejects it)")
				}
			}
		})
	}
}

// --- Upload: body on stdin via `sh -c 'cat > <dest>'`, never in argv ---------

func TestTransportUpload(t *testing.T) {
	rr := capFake()
	tr := quietTransport(rr, podmanCfg(), config.Podman)

	secret := "PRIVATE-KEY-MATERIAL"
	dest := "/usr/sw/jail/certs/tls-2026-08-03.crt.key"
	if err := tr.Upload(context.Background(), config.Primary, []byte(secret), dest); err != nil {
		t.Fatalf("Upload: %v", err)
	}
	got := lastCall(rr)
	want := capCall{
		name:  "podman",
		args:  []string{"exec", "-i", "sol-pod", "sh", "-c", "cat > '" + dest + "'"},
		stdin: secret,
	}
	if !viaRunInput(got.call) || got.name != want.name || !eqArgs(got.args, want.args) || got.stdin != want.stdin {
		t.Errorf("Upload\n got: %+v\nwant: %+v", got, want)
	}
	if strings.Contains(strings.Join(got.args, " "), secret) {
		t.Error("secret body leaked into the Upload argv")
	}
}

// TestTransportUploadQuotesDest guards the defensive single-quote escaping so a
// metacharacter in a path cannot break out of the `cat >` redirect.
func TestTransportUploadQuotesDest(t *testing.T) {
	rr := capFake()
	tr := quietTransport(rr, dockerCfg(), config.Docker)
	if err := tr.Upload(context.Background(), config.Primary, []byte("x"), "/tmp/a'b"); err != nil {
		t.Fatalf("Upload: %v", err)
	}
	shArg := lastCall(rr).args[len(lastCall(rr).args)-1]
	if shArg != `cat > '/tmp/a'\''b'` {
		t.Errorf("dest quoting = %q", shArg)
	}
}

// --- `<runtime> cp`, both directions, container-name-prefixed ----------------

func TestTransportCopy(t *testing.T) {
	rr := capFake()
	tr := quietTransport(rr, dockerCfg(), config.Docker)
	ctx := context.Background()

	if err := tr.UploadFile(ctx, config.Primary, "local/in.cli", "/usr/sw/jail/cliscripts/.x.cli"); err != nil {
		t.Fatalf("UploadFile: %v", err)
	}
	up := lastCall(rr)
	wantUp := []string{"cp", "local/in.cli", "solace:/usr/sw/jail/cliscripts/.x.cli"}
	if !viaRun(up.call) || up.name != "docker" || !eqArgs(up.args, wantUp) {
		t.Errorf("UploadFile argv\n got: %+v\nwant cp %v", up, wantUp)
	}

	if err := tr.Download(ctx, config.Monitor, "/usr/sw/jail/logs/diag.tgz", "out/diag.tgz"); err != nil {
		t.Fatalf("Download: %v", err)
	}
	dn := lastCall(rr)
	wantDn := []string{"cp", "solace:/usr/sw/jail/logs/diag.tgz", "out/diag.tgz"}
	if !viaRun(dn.call) || dn.name != "docker" || !eqArgs(dn.args, wantDn) {
		t.Errorf("Download argv\n got: %+v\nwant cp %v", dn, wantDn)
	}
}

// --- end-to-end: a real broker.Ops over runner.Echo never echoes the body ----

func TestTransportEchoHidesUploadBody(t *testing.T) {
	buf := &bytes.Buffer{}
	cfg := podmanCfg()
	tr := NewTransport(runner.Echo{W: buf}, cfg, config.Podman)
	o := broker.New(tr, cfg, nil)

	body := "SECRET-CLI-BODY\n"
	if _, err := o.RunCLI(context.Background(), config.Primary, "probe", body); err != nil {
		t.Fatalf("RunCLI over Echo: %v", err)
	}
	out := buf.String()
	if strings.Contains(out, "SECRET-CLI-BODY") {
		t.Errorf("Echo leaked the uploaded body:\n%s", out)
	}
	if !strings.Contains(out, "bytes on stdin") {
		t.Errorf("Echo should show the upload as a byte count:\n%s", out)
	}
	// The exec is still echoed as a normal command against the container (no `--`).
	// RunCLI now sends one `sh -c <skeleton>` rather than a bare `cli -Apes`, so the
	// anchors are the container and the shell it is handed -- the skeleton's own body
	// is multi-line and shell-quoted, and matching a fragment of it would break on any
	// whitespace change without protecting anything.
	if !strings.Contains(out, "sol-pod sh -c ") {
		t.Errorf("Echo missing the cli exec line:\n%s", out)
	}
	// The shell still runs the CLI, and runs THIS call's script: the broker-side
	// filenames are derived from the script name RunCLI was given, and they are the
	// only part of the traced line that is. Dropping this would leave the whole
	// assertion satisfiable by constant skeleton text, so a RunCLI that stopped
	// threading the name through would pass.
	if !strings.Contains(out, broker.CLIBinary) || !strings.Contains(out, "-Apes") {
		t.Errorf("Echo's exec line does not invoke the CLI:\n%s", out)
	}
	if !strings.Contains(out, "solace-util-cli-probe") {
		t.Errorf("Echo's exec line does not name this script's own broker-side files:\n%s", out)
	}
}

// TestTransportEchoHidesSEMPConfig mirrors TestTransportEchoHidesUploadBody for
// the mate SEMP channel: the curl config carrying the admin credentials rides
// OutputInput's stdin, so an echoed command must show a byte count, never the
// password. BackupSEMPPreflight is the exported path that reaches the channel
// (redundancy-test is its production caller); its error (Echo's empty output
// carries no 2xx) is expected -- by then the request has been echoed, which is
// the point. The mate's SEMP port is read from the Ops' own platform's network block,
// so the Ops is set to podman as production sets it (cli's ops_container.go), and that
// block is host: an empty network.mode is the engine's bridge, and a bridge with no
// SEMP port in network.ports is refused before anything is sent.
func TestTransportEchoHidesSEMPConfig(t *testing.T) {
	buf := &bytes.Buffer{}
	cfg := podmanCfg()
	cfg.Podman.Network.Mode = "host"
	cfg.Redundancy.Enabled = "true"
	cfg.SEMP = config.SEMP{AdminPass: "SECRET-ADMIN-PW"}
	cfg.Redundancy.Backup.Addr = "10.0.0.12"
	tr := NewTransport(runner.Echo{W: buf}, cfg, config.Podman)
	o := broker.New(tr, cfg, nil)
	o.Platform = config.Podman

	if err := o.BackupSEMPPreflight(context.Background()); err == nil {
		t.Fatal("BackupSEMPPreflight over Echo should fail (empty output carries no 2xx)")
	}
	out := buf.String()
	if !strings.Contains(out, "curl") || !strings.Contains(out, "bytes on stdin") {
		t.Errorf("Echo should show the SEMP curl with its stdin as a byte count:\n%s", out)
	}
	if strings.Contains(out, "SECRET-ADMIN-PW") {
		t.Errorf("Echo leaked the admin password:\n%s", out)
	}
}

// TestTransportRefusesWhatContainercliRefuses: the exec and upload argv come from
// containercli, which refuses an exec with no command, one with no container name and an
// upload with no destination. A transport built over a config with no container name, or
// asked for an empty command, must fail before anything reaches the runner.
func TestTransportRefusesWhatContainercliRefuses(t *testing.T) {
	ctx := context.Background()
	rr := capFake()
	tr := quietTransport(rr, dockerCfg(), config.Docker)
	if err := tr.Run(ctx, config.Primary); err == nil || !strings.Contains(err.Error(), "no command to run in the container") {
		t.Errorf("Run with no command err = %v, want containercli's refusal", err)
	}
	if _, err := tr.Output(ctx, config.Primary); err == nil {
		t.Error("Output with no command must be refused")
	}
	if _, err := tr.OutputInput(ctx, config.Primary, []byte("x")); err == nil {
		t.Error("OutputInput with no command must be refused")
	}
	if err := tr.Upload(ctx, config.Primary, []byte("x"), ""); err == nil || !strings.Contains(err.Error(), "destination") {
		t.Errorf("Upload with no destination err = %v, want containercli's refusal", err)
	}
	nameless := dockerCfg()
	nameless.Docker.Name = ""
	if err := quietTransport(rr, nameless, config.Docker).Run(ctx, config.Primary, "ls"); err == nil ||
		!strings.Contains(err.Error(), "container name") {
		t.Errorf("Run with no container name err = %v, want containercli's refusal", err)
	}
	if len(capCalls(rr)) != 0 {
		t.Errorf("a refused command must not reach the runner: %+v", capCalls(rr))
	}
}

// quietTransport is NewTransport with no POSIX euid, so a rootless podman transport reads no
// user session from the machine the test runs on.
func quietTransport(r runner.Runner, cfg *config.Config, p config.Platform) broker.Transport {
	t := NewTransport(r, cfg, p).(*containerTransport)
	t.euid = func() int { return -1 }
	return t
}

// TestTransportOutputKeepsStdoutBesideAnError: a command that ran and exited non-zero returns
// the stdout it wrote beside the error, which the import driver reads to learn why a CLI
// script stopped (broker.Ops.runDriver). The error is still the error.
func TestTransportOutputKeepsStdoutBesideAnError(t *testing.T) {
	rr := capFake()
	capOut(rr, []byte("chunk 3 FAILED\n"))
	capOutErr(rr, exitcode.Exited("docker", 1))
	tr := quietTransport(rr, dockerCfg(), config.Docker)
	out, err := tr.Output(context.Background(), config.Primary, "sh", "driver")
	if err == nil {
		t.Fatal("a non-zero exit must be an error")
	}
	if string(out) != "chunk 3 FAILED\n" {
		t.Errorf("stdout beside the error = %q, want what the command wrote", out)
	}
}

// TestTransportCarriesTheRootlessSessionInEnv: rootless podman needs the user session
// variables the environment may lack, and they ride the client's Env on the call, never this
// process's environment. A session the host cannot give adds none, and an echoed preview
// reads nothing.
func TestTransportCarriesTheRootlessSessionInEnv(t *testing.T) {
	cfg := podmanCfg() // rootless: Rootful is false
	t.Run("derived variables ride the call", func(t *testing.T) {
		rr := capFake()
		tr := NewTransport(rr, cfg, config.Podman).(*containerTransport)
		tr.host = fakeHostFor(map[string]string{})
		tr.euid = func() int { return 1000 }
		if err := tr.Run(context.Background(), config.Primary, "ls"); err != nil {
			t.Fatalf("Run: %v", err)
		}
		got := lastCall(rr)
		if !viaRunEnv(got.call) || !slices.Contains(got.env, "XDG_RUNTIME_DIR=/run/user/1000") ||
			!slices.Contains(got.env, "DBUS_SESSION_BUS_ADDRESS=unix:path=/run/user/1000/bus") {
			t.Errorf("the session variables must ride the call's Env: %+v", got)
		}
	})
	t.Run("a session that cannot be repaired adds none", func(t *testing.T) {
		rr := capFake()
		tr := NewTransport(rr, cfg, config.Podman).(*containerTransport)
		h := fakeHostFor(map[string]string{})
		tr.host = h
		tr.euid = func() int { return 1000 }
		h2 := tr.host
		h2.Stat = func(string) (fs.FileInfo, error) { return nil, fs.ErrNotExist }
		tr.host = h2
		if err := tr.Run(context.Background(), config.Primary, "ls"); err != nil {
			t.Fatalf("Run: %v", err)
		}
		if got := lastCall(rr); len(got.env) != 0 {
			t.Errorf("no session, no variables: %+v", got)
		}
	})
	t.Run("a preview reads nothing", func(t *testing.T) {
		buf := &bytes.Buffer{}
		tr := NewTransport(runner.Echo{W: buf}, cfg, config.Podman).(*containerTransport)
		tr.host = fakeHostFor(nil)
		tr.host.Stat = func(string) (fs.FileInfo, error) { t.Error("a preview must not stat"); return nil, nil }
		tr.euid = func() int { return 1000 }
		if err := tr.Run(context.Background(), config.Primary, "ls"); err != nil {
			t.Fatalf("Run: %v", err)
		}
	})
}

// fakeHostFor is a rootless.Host whose runtime directory exists and whose environment is env.
func fakeHostFor(env map[string]string) rootless.Host {
	return rootless.Host{
		Getenv:   func(k string) string { return env[k] },
		Stat:     func(string) (fs.FileInfo, error) { return dirInfo{}, nil },
		ReadFile: func(string) ([]byte, error) { return nil, fs.ErrNotExist },
		LookupID: func(int) (string, error) { return "solace", nil },
		Linux:    true,
	}
}

// TestTransportOutputUnderEchoIsAPreview: under the Echo runner a read has no answer to give
// (runner.ErrUnanswered by construction), and the transport lets the preview carry on: the
// command is echoed, nothing comes back and no error. A failure that is not the preview's is
// still the caller's.
func TestTransportOutputUnderEchoIsAPreview(t *testing.T) {
	buf := &bytes.Buffer{}
	tr := NewTransport(runner.Echo{W: buf}, dockerCfg(), config.Docker)
	out, err := tr.Output(context.Background(), config.Primary, "hostname")
	if err != nil || len(out) != 0 {
		t.Fatalf("Output over Echo = %q, %v, want nothing and no error", out, err)
	}
	if !strings.Contains(buf.String(), "docker exec solace hostname") {
		t.Errorf("the preview should echo the command:\n%s", buf.String())
	}
	rr := capFake()
	capOutErr(rr, errors.New("boom"))
	if _, err := quietTransport(rr, dockerCfg(), config.Docker).Output(context.Background(), config.Primary, "x"); err == nil {
		t.Error("a failure that is not the preview's must be returned")
	}
}
