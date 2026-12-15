package container

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/hafio/go-deploy-utility/exitcode"
	"github.com/hafio/go-deploy-utility/rootless"
	"github.com/hafio/go-deploy-utility/runner"

	"solace/internal/broker"
	"solace/internal/config"
)

// --- capturing fake runner.Runner ------------------------------------------

type capCall struct {
	method string // Run | RunInput | RunEnv | RunInteractive | Output | OutputInput
	name   string
	args   []string
	stdin  string
	env    []string // RunEnv only: the extra "KEY=value" pairs given to the child
}

type capRunner struct {
	calls  []capCall
	out    []byte
	outErr error
	// fail, when set, is consulted by the Run-family methods after recording the
	// call: a non-nil return is propagated as the command's error, so a test can
	// drive the manager's error-wrap branches for a specific command. nil (the
	// default) always succeeds, leaving existing tests unchanged.
	fail func(name string, args []string) error
	// outFail is the same hook for the Output family. It exists because outErr
	// fails every captured command, which cannot single out one of two probes in
	// the same call (the engine version probe vs the compose one).
	outFail func(name string, args []string) error
	// outFor is that idea again for the Output family's RESULT rather than its
	// error: one probe has to answer differently from another, which a single
	// static out cannot express. stopAndRemove is why -- it asks `ps --all`
	// whether the container exists and then `ps --filter status=running` whether
	// it is still up, and the confirmed-stopped case needs the container present
	// in the first listing and absent from the second. nil falls back to out, so
	// every existing test is unchanged.
	outFor func(name string, args []string) []byte

	// unitDigest, when set, is the deploy digest label of the running container a podman
	// host answers `container inspect` with (podmanHost): the container was created from
	// the unit with this digest. Empty answers nothing, so the container is not found.
	unitDigest string
}

// outputFor prefers the targeted outFor hook, falling back to the static out.
func (r *capRunner) outputFor(name string, args []string) []byte {
	var out []byte
	if r.outFor != nil {
		out = r.outFor(name, args)
	} else {
		out = r.out
	}
	// systemd's reading of the unit's program, which a podman deploy holds podman.cli to: the
	// quadlet generator's podman unless a test says otherwise.
	if !strings.Contains(string(out), "ExecStart=") && name == "systemctl" && slices.Contains(args, "show") && slices.Contains(args, "ExecStart") {
		return []byte(unitExecStart + "\n")
	}
	return out
}

// legacyMethod names a call the way the retired five-method Runner interface did, so the
// recorded sequences and their assertions keep reading as they always have: a captured
// stdout is Output (OutputInput with stdin), a streamed one is Run (RunEnv with env,
// RunInput with stdin), and an attached session is RunInteractive.
func legacyMethod(c runner.Cmd, stdout io.Writer) string {
	switch {
	case stdout != io.Writer(os.Stdout) && c.Stdin != nil:
		return "OutputInput"
	case stdout != io.Writer(os.Stdout):
		return "Output"
	case c.Env != nil:
		return "RunEnv"
	case c.Stdin != nil:
		return "RunInput"
	}
	return "Run"
}

// Run records the call under its legacy method name and answers it as that method did: a
// streamed call fails through fail, a captured one answers out and fails through outFail,
// writing the answer to the stdout it was handed.
func (r *capRunner) Run(_ context.Context, c runner.Cmd, stdout, _ io.Writer) error {
	call := capCall{method: legacyMethod(c, stdout), name: c.Argv[0], args: c.Argv[1:], stdin: string(c.Stdin), env: c.Env}
	r.calls = append(r.calls, call)
	if call.method == "Output" || call.method == "OutputInput" {
		if stdout != nil { // a probe drops stdout: the clients pass no writer for it
			_, _ = stdout.Write(r.outputFor(call.name, call.args))
		}
		return r.outFailFor(call.name, call.args)
	}
	return r.failFor(call.name, call.args)
}
func (r *capRunner) Attach(c runner.Cmd, _, _, _ *os.File) (int, error) {
	call := capCall{method: "RunInteractive", name: c.Argv[0], args: c.Argv[1:]}
	r.calls = append(r.calls, call)
	return 0, r.failFor(call.name, call.args)
}
func (r *capRunner) failFor(name string, args []string) error {
	if r.fail == nil {
		return nil
	}
	return r.fail(name, args)
}

// outFailFor prefers the targeted outFail hook, falling back to the blanket
// outErr so every existing caller keeps its behaviour.
func (r *capRunner) outFailFor(name string, args []string) error {
	if r.outFail != nil {
		return r.outFail(name, args)
	}
	return r.outErr
}
func (r *capRunner) last() capCall {
	if len(r.calls) == 0 {
		return capCall{}
	}
	return r.calls[len(r.calls)-1]
}

// injected is the error failOn hands back: it carries an exit status, the way the runner's
// error for a command that ran and failed does, so the clients classify it as a failure of a
// command that ran (and word it) rather than as one that never started.
type injected struct{ msg string }

func (e injected) Error() string { return e.msg }
func (injected) ExitCode() int   { return 1 }

// failOn builds a capRunner.fail hook that errors when the command name or any of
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
		want capCall
	}{
		{
			"docker Run has no -- and no -i",
			dockerCfg(), config.Docker,
			func(tr broker.Transport) { _ = tr.Run(ctx, config.Primary, "show", "version") },
			capCall{method: "Run", name: "docker", args: []string{"exec", "solace", "show", "version"}},
		},
		{
			"docker Output ignores role (node-local)",
			dockerCfg(), config.Docker,
			func(tr broker.Transport) { _, _ = tr.Output(ctx, config.Backup, "hostname") },
			capCall{method: "Output", name: "docker", args: []string{"exec", "solace", "hostname"}},
		},
		{
			"podman OutputInput adds -i and rides stdin",
			podmanCfg(), config.Podman,
			func(tr broker.Transport) {
				_, _ = tr.OutputInput(ctx, config.Monitor, []byte("user = \"a:b\"\n"), "curl", "-K", "-")
			},
			capCall{method: "OutputInput", name: "podman",
				args:  []string{"exec", "-i", "sol-pod", "curl", "-K", "-"},
				stdin: "user = \"a:b\"\n"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rr := &capRunner{}
			tr := quietTransport(rr, tc.cfg, tc.p)
			tc.call(tr)
			got := rr.last()
			if got.method != tc.want.method || got.name != tc.want.name || !eqArgs(got.args, tc.want.args) || got.stdin != tc.want.stdin {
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
	rr := &capRunner{}
	tr := quietTransport(rr, podmanCfg(), config.Podman)

	secret := "PRIVATE-KEY-MATERIAL"
	dest := "/usr/sw/jail/certs/tls-2026-08-03.crt.key"
	if err := tr.Upload(context.Background(), config.Primary, []byte(secret), dest); err != nil {
		t.Fatalf("Upload: %v", err)
	}
	got := rr.last()
	want := capCall{
		method: "RunInput", name: "podman",
		args:  []string{"exec", "-i", "sol-pod", "sh", "-c", "cat > '" + dest + "'"},
		stdin: secret,
	}
	if got.method != want.method || got.name != want.name || !eqArgs(got.args, want.args) || got.stdin != want.stdin {
		t.Errorf("Upload\n got: %+v\nwant: %+v", got, want)
	}
	if strings.Contains(strings.Join(got.args, " "), secret) {
		t.Error("secret body leaked into the Upload argv")
	}
}

// TestTransportUploadQuotesDest guards the defensive single-quote escaping so a
// metacharacter in a path cannot break out of the `cat >` redirect.
func TestTransportUploadQuotesDest(t *testing.T) {
	rr := &capRunner{}
	tr := quietTransport(rr, dockerCfg(), config.Docker)
	if err := tr.Upload(context.Background(), config.Primary, []byte("x"), "/tmp/a'b"); err != nil {
		t.Fatalf("Upload: %v", err)
	}
	shArg := rr.last().args[len(rr.last().args)-1]
	if shArg != `cat > '/tmp/a'\''b'` {
		t.Errorf("dest quoting = %q", shArg)
	}
}

// --- `<runtime> cp`, both directions, container-name-prefixed ----------------

func TestTransportCopy(t *testing.T) {
	rr := &capRunner{}
	tr := quietTransport(rr, dockerCfg(), config.Docker)
	ctx := context.Background()

	if err := tr.UploadFile(ctx, config.Primary, "local/in.cli", "/usr/sw/jail/cliscripts/.x.cli"); err != nil {
		t.Fatalf("UploadFile: %v", err)
	}
	up := rr.last()
	wantUp := []string{"cp", "local/in.cli", "solace:/usr/sw/jail/cliscripts/.x.cli"}
	if up.method != "Run" || up.name != "docker" || !eqArgs(up.args, wantUp) {
		t.Errorf("UploadFile argv\n got: %+v\nwant cp %v", up, wantUp)
	}

	if err := tr.Download(ctx, config.Monitor, "/usr/sw/jail/logs/diag.tgz", "out/diag.tgz"); err != nil {
		t.Fatalf("Download: %v", err)
	}
	dn := rr.last()
	wantDn := []string{"cp", "solace:/usr/sw/jail/logs/diag.tgz", "out/diag.tgz"}
	if dn.method != "Run" || dn.name != "docker" || !eqArgs(dn.args, wantDn) {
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
	rr := &capRunner{}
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
	if len(rr.calls) != 0 {
		t.Errorf("a refused command must not reach the runner: %+v", rr.calls)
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
	rr := &capRunner{out: []byte("chunk 3 FAILED\n"), outErr: exitcode.Exited("docker", 1)}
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
		rr := &capRunner{}
		tr := NewTransport(rr, cfg, config.Podman).(*containerTransport)
		tr.host = fakeHostFor(map[string]string{})
		tr.euid = func() int { return 1000 }
		if err := tr.Run(context.Background(), config.Primary, "ls"); err != nil {
			t.Fatalf("Run: %v", err)
		}
		got := rr.last()
		if got.method != "RunEnv" || !slices.Contains(got.env, "XDG_RUNTIME_DIR=/run/user/1000") ||
			!slices.Contains(got.env, "DBUS_SESSION_BUS_ADDRESS=unix:path=/run/user/1000/bus") {
			t.Errorf("the session variables must ride the call's Env: %+v", got)
		}
	})
	t.Run("a session that cannot be repaired adds none", func(t *testing.T) {
		rr := &capRunner{}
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
		if got := rr.last(); len(got.env) != 0 {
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
	rr := &capRunner{outErr: errors.New("boom")}
	if _, err := quietTransport(rr, dockerCfg(), config.Docker).Output(context.Background(), config.Primary, "x"); err == nil {
		t.Error("a failure that is not the preview's must be returned")
	}
}
