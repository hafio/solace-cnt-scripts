package k8s

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/hafio/go-deploy-utility/kube/kubetest"
	"github.com/hafio/go-deploy-utility/kube/rbac"
	"github.com/hafio/go-deploy-utility/runner"
	"github.com/hafio/go-deploy-utility/runner/runnertest"

	"solace/internal/broker"
	"solace/internal/config"
)

// --- scripted answers for a *runnertest.Fake ---------------------------------

// replies is what a test scripts a *runnertest.Fake to answer. It is a description, not a
// runner: fake() turns it into the Script of a runnertest.Fake, which records every call. The
// fields are read when a call arrives, so a test may set one after fake() and before the
// call.
//
// The queues are SeqThen-style: a captured read (kubectl's stdout is read by the caller)
// takes the next entry of outQueue, then out once the queue is drained, and fails with the
// next of outErrQueue, then outErr; a streamed call (its output goes to the terminal)
// fails with the next of runErrQueue, then runErr, and a streamed call that carries stdin
// (an apply or a delete) fails with runInputErr instead. Each kind counts its own calls,
// as runnertest.ByKind does.
type replies struct {
	out         []byte   // answers a captured read when outQueue is exhausted
	outQueue    [][]byte // consumed in order by successive captured reads (for multi-read ops)
	outErr      error    // error of a captured read (nil = success)
	outErrQueue []error  // popped per captured read; falls back to outErr once drained
	runErr      error    // error of a streamed call (nil = success); for best-effort paths
	runErrQueue []error  // popped per streamed call; falls back to runErr once drained
	runInputErr error    // error of a streamed call that carries stdin (nil = success)

	// stderr is what a FAILING call writes to the stderr writer it was given, the way
	// kubectl's refusal reaches the terminal and the tee the steps that tell a refusal
	// (kube.Forbidden) from other failures read it through. Queue entries are consumed
	// per call that fails, in order, then stderr applies.
	stderr      string
	stderrQueue []string

	// Cluster.Preflight runs `auth can-i` before every mutating operation, so it is
	// answered out of band: the reply never comes from out/outQueue, which keeps every
	// scripted read aligned with the call it was written for. Empty canI means "yes" --
	// the permitted case, which is what almost every test is about. A test that
	// exercises a refusal sets canI="no"; one that exercises an unreachable server sets
	// canIErr. A refusal ("no" for everything, a verb or a resource) goes to
	// kubetest.CanI as a kubetest.Probe; any other answer text is returned as it is.
	canI    string
	canIErr error
	// canIByVerb answers the probes for one verb differently from the rest, keyed on the
	// verb `auth can-i` is asked about: the escalation preflight needs `create` answered
	// yes and `escalate` answered no in the same run. A verb it does not name falls back
	// to canI.
	canIByVerb map[string]string
	// canIByResource answers the probes about one resource differently, keyed on the
	// resource word `auth can-i` is asked about with a named probe's `/name` dropped: a
	// run that may list a namespace's contents but not delete the namespace needs
	// `namespaces` refused while every namespaced probe is permitted. It wins over
	// canIByVerb; a resource it does not name falls back to that, then to canI.
	canIByResource map[string]string
}

// fakeFrom builds the Fake a test hands to NewCluster, scripted by p.
func fakeFrom(p replies) *runnertest.Fake { return p.fake() }

// fake is the runnertest.Fake scripted by p. p is read live, so a test that keeps the
// pointer can change a field before the call it is about.
func (p *replies) fake() *runnertest.Fake { return &runnertest.Fake{Script: p.script()} }

// defaultScript chains M's default answers to the commands the kube clients send on their
// own: every `auth can-i` is yes except the probes named in refuse, and `version -o json`
// is a healthy cluster. Every other call goes to rest, and with a nil rest gets the zero
// Reply. A test queues the answers it cares about in front, as
// runnertest.SeqThen(defaultScript(nil), replies...); a test that relies on an existing
// namespace chains kubetest.Namespaces itself.
func defaultScript(rest runnertest.Script, refuse ...kubetest.Probe) runnertest.Script {
	return kubetest.CanI(kubetest.Version(rest), refuse...)
}

// script is the Script of p: `auth can-i` out of band, then the captured and the streamed
// kinds each counting its own calls.
func (p *replies) script() runnertest.Script {
	version := kubetest.Version(nil)
	captured := func(n int, c runnertest.Call) runnertest.Reply {
		if c.Stdin != nil { // a captured call with stdin never reads the queue of bodies
			return runnertest.Reply{Stdout: string(p.out), Err: p.nextOutErr()}
		}
		r := runnertest.Reply{Stdout: string(p.nextOut()), Err: p.nextOutErr()}
		if r.Stdout == "" {
			// The client reads the API server's version out of this reply, so an
			// unscripted one is a healthy cluster rather than an empty answer.
			r.Stdout = version(n, c).Stdout
		}
		r.Stderr = p.failText(r.Err, c)
		return r
	}
	streamed := func(_ int, c runnertest.Call) runnertest.Reply {
		var err error
		if c.Stdin != nil {
			err = p.runInputErr
		} else {
			err = p.nextRunErr()
		}
		return runnertest.Reply{Err: err, Stderr: p.failText(err, c)}
	}
	return p.canIScript(runnertest.ByKind(captured, streamed, nil))
}

// canIScript answers a probe from the can-i fields and every other call from rest.
func (p *replies) canIScript(rest runnertest.Script) runnertest.Script {
	return func(n int, c runnertest.Call) runnertest.Reply {
		if !isCanI(c.Argv[1:]) {
			return rest(n, c)
		}
		if refuse, ok := p.refusals(); ok {
			return kubetest.CanI(nil, refuse...)(n, c)
		}
		answer, err := p.canIAnswer(c.Argv[1:])
		return runnertest.Reply{Stdout: string(answer), Err: err}
	}
}

// refusals expresses the can-i fields as kubetest probes when they only ever say yes or
// no: canI "no" refuses every probe, an entry of canIByVerb or canIByResource refuses
// that verb or resource. ok is false for an answer kubetest does not give (another text,
// an error from kubectl, a yes that overrides a no), which canIAnswer then gives as it is.
func (p *replies) refusals() (refuse []kubetest.Probe, ok bool) {
	if p.canIErr != nil || (p.canI != "" && p.canI != "no") {
		return nil, false
	}
	if p.canI == "no" {
		refuse = append(refuse, kubetest.Probe{})
	}
	for verb, answer := range p.canIByVerb {
		if answer != "no" {
			return nil, false
		}
		refuse = append(refuse, kubetest.Probe{Verb: verb})
	}
	for resource, answer := range p.canIByResource {
		if answer != "no" {
			return nil, false
		}
		refuse = append(refuse, kubetest.Probe{Resource: resource})
	}
	return refuse, true
}

// failText is what a failing call writes to its stderr writer: the next queued text, then
// stderr. A call that does not fail, or has no stderr writer, consumes nothing.
func (p *replies) failText(err error, c runnertest.Call) string {
	if err == nil || c.Stderr == nil {
		return ""
	}
	if len(p.stderrQueue) > 0 {
		text := p.stderrQueue[0]
		p.stderrQueue = p.stderrQueue[1:]
		return text
	}
	return p.stderr
}

// isCanI reports whether an argv is the Preflight probe. Matched on the token
// rather than a position so a configured kubernetes.runtime with leading arguments still
// resolves to the same answer.
func isCanI(args []string) bool {
	for _, a := range args {
		if a == "can-i" {
			return true
		}
	}
	return false
}

// canIAnswer is the scripted Preflight reply, defaulting to the permitted case.
func (r *replies) canIAnswer(args []string) ([]byte, error) {
	answer := r.canI
	if v, ok := r.canIByVerb[canIVerb(args)]; ok {
		answer = v
	}
	if v, ok := r.canIByResource[canIResource(args)]; ok {
		answer = v
	}
	if answer == "" {
		return []byte("yes\n"), r.canIErr
	}
	return []byte(answer + "\n"), r.canIErr
}

// canIVerb is the verb an `auth can-i` argv asks about: the token after can-i, found by
// token rather than position for the same reason isCanI is.
func canIVerb(args []string) string {
	for i, a := range args {
		if a == "can-i" && i+1 < len(args) {
			return args[i+1]
		}
	}
	return ""
}

// canIResource is the resource an `auth can-i` argv asks about, the token after the
// verb, with a named probe's `/name` dropped so one entry answers both shapes.
func canIResource(args []string) string {
	for i, a := range args {
		if a == "can-i" && i+2 < len(args) {
			res, _, _ := strings.Cut(args[i+2], "/")
			return res
		}
	}
	return ""
}

// nextOut returns the next queued Output body, falling back to out once the queue
// is drained, so a test can script differing results for sequential kubectl reads.
func (r *replies) nextOut() []byte {
	if len(r.outQueue) > 0 {
		o := r.outQueue[0]
		r.outQueue = r.outQueue[1:]
		return o
	}
	return r.out
}

// nextRunErr returns the next queued Run error, falling back to runErr once the
// queue is drained, so a test can fail one specific call in a multi-step op (e.g.
// let a scale succeed but the rollout that follows it fail).
func (r *replies) nextRunErr() error {
	if len(r.runErrQueue) > 0 {
		e := r.runErrQueue[0]
		r.runErrQueue = r.runErrQueue[1:]
		return e
	}
	return r.runErr
}

// nextOutErr returns the next queued Output/OutputInput error, falling back to
// outErr once the queue is drained -- the Output-side mirror of nextRunErr, so a
// test can fail one specific read in a multi-step op (e.g. let the RBAC precheck
// succeed but the node listing that follows it fail).
func (r *replies) nextOutErr() error {
	if len(r.outErrQueue) > 0 {
		e := r.outErrQueue[0]
		r.outErrQueue = r.outErrQueue[1:]
		return e
	}
	return r.outErr
}

// afterPreflight asserts the FIRST call rr recorded is the read-only permission probe
// for verb/resource, and returns everything recorded after it. Every mutating
// Cluster operation must ask before it acts, so this does double duty: it pins that
// ordering, and it lets the call-shape assertions below keep counting only the work
// they are actually about. A test that expects no probe simply reads rr.Calls().
func afterPreflight(t *testing.T, rr *runnertest.Fake, verb, resource string) []runnertest.Call {
	t.Helper()
	calls := rr.Calls()
	if len(calls) == 0 {
		t.Fatalf("no calls recorded: the read-only `auth can-i %s %s` probe must run before anything else", verb, resource)
	}
	first := calls[0]
	// A cluster-scoped resource is probed with --all-namespaces, never -n. Passing
	// -n made kubectl fail with an unrelated NotFound when the namespace did not
	// exist yet; but merely OMITTING it is not enough either, because kubectl then
	// falls back to the kubeconfig context's namespace -- which both prints
	// "resource X is not namespace scoped" and puts a namespace in the access
	// review, where RBAC would also evaluate namespaced Roles and could answer yes
	// for a permission the cluster-scoped action does not actually have.
	want := []string{"auth", "can-i", verb, resource}
	if rbac.ClusterScoped(resource) {
		want = append(want, "--all-namespaces")
	} else {
		want = append(want, "-n", "solace")
	}
	if !viaOutput(first) || !eqArgs(argsOf(first), want) {
		t.Fatalf("first call = %+v, want the preflight probe Output %v", first, want)
	}
	return calls[1:]
}

// lastCall is the call rr recorded last, or the zero Call when it recorded none.
func lastCall(rr *runnertest.Fake) runnertest.Call {
	calls := rr.Calls()
	if len(calls) == 0 {
		return runnertest.Call{}
	}
	return calls[len(calls)-1]
}

// argsOf is a call's argv without the program: what the recorded calls used to call args.
func argsOf(c runnertest.Call) []string {
	if len(c.Argv) == 0 {
		return nil
	}
	return c.Argv[1:]
}

// The five ways a call used to be named. A call is streamed when its stdout is the
// process's own (Call.Streamed) and attached when it went through Attach; a call that
// carries stdin is the Input form of its kind.

// viaOutput is a captured call with no stdin (Output).
func viaOutput(c runnertest.Call) bool { return !c.Attach && !c.Streamed() && c.Stdin == nil }

// viaOutputInput is a captured call that carries stdin (OutputInput).
func viaOutputInput(c runnertest.Call) bool { return !c.Attach && !c.Streamed() && c.Stdin != nil }

// viaRun is a streamed call with no stdin (Run).
func viaRun(c runnertest.Call) bool { return c.Streamed() && c.Stdin == nil }

// viaRunInput is a streamed call that carries stdin (RunInput): an apply or a delete.
func viaRunInput(c runnertest.Call) bool { return c.Streamed() && c.Stdin != nil }

// viaAttach is an attached session (RunInteractive).
func viaAttach(c runnertest.Call) bool { return c.Attach }

// wantCall is the shape a transport test expects of the call it made: how it ran (kind),
// the whole argv and the stdin it carried.
type wantCall struct {
	kind  string // Run | RunInput | RunInteractive | Output | OutputInput
	argv  []string
	stdin string
}

// shapeOf reads a recorded call as a wantCall.
func shapeOf(c runnertest.Call) wantCall {
	kind := "Run"
	switch {
	case viaAttach(c):
		kind = "RunInteractive"
	case viaOutputInput(c):
		kind = "OutputInput"
	case viaOutput(c):
		kind = "Output"
	case viaRunInput(c):
		kind = "RunInput"
	}
	return wantCall{kind, c.Argv, string(c.Stdin)}
}

// sameShape reports whether got is the call want describes.
func sameShape(got, want wantCall) bool {
	return got.kind == want.kind && eqArgs(got.argv, want.argv) && got.stdin == want.stdin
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

// --- exec argv (Run / Output / OutputInput), no -c ever --------------------

func TestTransportExecArgs(t *testing.T) {
	cfg := haCfg()
	rr := fakeFrom(replies{})
	tr := NewTransport(rr, cfg)
	ctx := context.Background()

	cases := []struct {
		name string
		call func()
		want wantCall
	}{
		{
			"Run primary",
			func() { _ = tr.Run(ctx, config.Primary, "show", "version") },
			wantCall{"Run", []string{"kubectl", "exec", "dev-broker-pubsubplus-p-0", "-n", "solace", "--", "show", "version"}, ""},
		},
		{
			"Output backup",
			func() { _, _ = tr.Output(ctx, config.Backup, "hostname") },
			wantCall{"Output", []string{"kubectl", "exec", "dev-broker-pubsubplus-b-0", "-n", "solace", "--", "hostname"}, ""},
		},
		{
			"OutputInput monitor adds -i and rides stdin",
			func() { _, _ = tr.OutputInput(ctx, config.Monitor, []byte("user = \"a:b\"\n"), "curl", "-K", "-") },
			wantCall{"OutputInput", []string{"kubectl", "exec", "-i", "dev-broker-pubsubplus-m-0", "-n", "solace", "--", "curl", "-K", "-"}, "user = \"a:b\"\n"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tc.call()
			got := shapeOf(lastCall(rr))
			if !sameShape(got, tc.want) {
				t.Errorf("%s\n got: %+v\nwant: %+v", tc.name, got, tc.want)
			}
			for _, a := range got.argv {
				if a == "-c" {
					t.Error("broker pods are single-container: -c must never appear")
				}
			}
		})
	}
}

// --- Upload: body on stdin via `sh -c 'cat > <dest>'`, never in argv --------

func TestTransportUpload(t *testing.T) {
	cfg := haCfg()
	rr := fakeFrom(replies{})
	tr := NewTransport(rr, cfg)

	secret := "PRIVATE-KEY-MATERIAL"
	dest := "/usr/sw/jail/certs/tls-2026-07-31.crt.key"
	if err := tr.Upload(context.Background(), config.Primary, []byte(secret), dest); err != nil {
		t.Fatalf("Upload: %v", err)
	}
	got := shapeOf(lastCall(rr))
	want := wantCall{
		"RunInput",
		[]string{"kubectl", "exec", "-i", "dev-broker-pubsubplus-p-0", "-n", "solace", "--", "sh", "-c", "cat > '" + dest + "'"},
		secret,
	}
	if !sameShape(got, want) {
		t.Errorf("Upload\n got: %+v\nwant: %+v", got, want)
	}
	if strings.Contains(strings.Join(got.argv, " "), secret) {
		t.Error("secret body leaked into the Upload argv")
	}
}

// TestTransportUploadQuotesDest guards the defensive single-quote escaping so a
// metacharacter in a path cannot break out of the `cat >` redirect.
func TestTransportUploadQuotesDest(t *testing.T) {
	rr := fakeFrom(replies{})
	tr := NewTransport(rr, haCfg())
	if err := tr.Upload(context.Background(), config.Primary, []byte("x"), "/tmp/a'b"); err != nil {
		t.Fatalf("Upload: %v", err)
	}
	last := lastCall(rr)
	shArg := last.Argv[len(last.Argv)-1]
	if shArg != `cat > '/tmp/a'\''b'` {
		t.Errorf("dest quoting = %q", shArg)
	}
}

// --- kubectl cp, both directions, with -n <ns> ------------------------------

func TestTransportCopy(t *testing.T) {
	cfg := haCfg()
	rr := fakeFrom(replies{})
	tr := NewTransport(rr, cfg)
	ctx := context.Background()

	if err := tr.UploadFile(ctx, config.Primary, "local/in.cli", "/usr/sw/jail/cliscripts/.x.cli"); err != nil {
		t.Fatalf("UploadFile: %v", err)
	}
	up := lastCall(rr)
	wantUp := []string{"cp", "-n", "solace", "local/in.cli", "dev-broker-pubsubplus-p-0:/usr/sw/jail/cliscripts/.x.cli"}
	if !viaRun(up) || up.Argv[0] != "kubectl" || !eqArgs(argsOf(up), wantUp) {
		t.Errorf("UploadFile argv\n got: %+v\nwant cp %v", up, wantUp)
	}

	if err := tr.Download(ctx, config.Monitor, "/usr/sw/jail/logs/diag.tgz", "out/diag.tgz"); err != nil {
		t.Fatalf("Download: %v", err)
	}
	dn := lastCall(rr)
	wantDn := []string{"cp", "-n", "solace", "dev-broker-pubsubplus-m-0:/usr/sw/jail/logs/diag.tgz", "out/diag.tgz"}
	if !viaRun(dn) || dn.Argv[0] != "kubectl" || !eqArgs(argsOf(dn), wantDn) {
		t.Errorf("Download argv\n got: %+v\nwant cp %v", dn, wantDn)
	}
}

// --- end-to-end: a real broker.Ops over runner.Echo never echoes the body ---

func TestTransportEchoHidesUploadBody(t *testing.T) {
	buf := &bytes.Buffer{}
	cfg := haCfg()
	tr := NewTransport(runner.Echo{W: buf}, cfg)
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
	// The exec itself is still echoed as a normal command against the primary pod.
	// RunCLI now sends one `sh -c <skeleton>` rather than a bare `cli -Apes`, so the
	// anchors are the pod and the shell it is handed -- the skeleton's own body is
	// multi-line and shell-quoted, and matching a fragment of it would break on any
	// whitespace change without protecting anything.
	if !strings.Contains(out, "dev-broker-pubsubplus-p-0 -n solace -- sh -c ") {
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

// afterPreflights is afterPreflight's counterpart for an operation that probes SEVERAL
// permissions. It consumes every leading `auth can-i` call, asserts the set contains
// each wanted verb/resource, and returns the calls that follow.
//
// The single-probe helper cannot serve here: it asserts calls[0] is the only probe and
// returns calls[1:], so an operation that legitimately asks about seven kinds would
// look like six stray calls before its real work.
func afterPreflights(t *testing.T, rr *runnertest.Fake, want ...rbac.Probe) []runnertest.Call {
	t.Helper()
	calls := rr.Calls()
	got := map[string]bool{}
	i := 0
	for ; i < len(calls); i++ {
		a := argsOf(calls[i])
		if len(a) < 4 || a[0] != "auth" || a[1] != "can-i" {
			break
		}
		got[a[2]+" "+a[3]] = true
	}
	if i == 0 {
		t.Fatal("no leading `auth can-i` probe: every mutating operation must ask before it acts")
	}
	for _, p := range want {
		// target, not resource: a named probe's argv carries `resource/name`.
		target := p.Resource
		if p.Name != "" {
			target += "/" + p.Name
		}
		if !got[p.Verb+" "+target] {
			t.Errorf("no probe for %q %q -- an operation must ask about every kind it touches, or it passes "+
				"the check and fails halfway through the work", p.Verb, target)
		}
	}
	return calls[i:]
}

// withoutNamespaceStage drops the namespace planning a deploy does before its first write
// -- the by-name read of ns and the `auth can-i create namespaces` that may follow it -- so
// a test about the rest of the sequence keeps counting only the calls it was written for.
// TestOperatorApplyPlansItsNamespace and the CreateNamespace tests pin the stage itself.
func withoutNamespaceStage(calls []runnertest.Call, ns string) []runnertest.Call {
	read := []string{"get", "namespace", ns, "--ignore-not-found", "-o", "name"}
	out := make([]runnertest.Call, 0, len(calls))
	for _, c := range calls {
		if eqArgs(argsOf(c), read) || (isCanI(argsOf(c)) && canIVerb(argsOf(c)) == "create" && canIResource(argsOf(c)) == "namespaces") {
			continue
		}
		out = append(out, c)
	}
	return out
}

// probedNamespace returns the -n value of the leading probe for verb/resource, or ""
// when it carried none. It exists because a probe asking about the wrong namespace is
// silent: it answers, it just answers a question nobody asked.
func probedNamespace(rr *runnertest.Fake, verb, resource string) (string, bool) {
	for _, c := range rr.Calls() {
		a := argsOf(c)
		if len(a) < 4 || a[0] != "auth" || a[1] != "can-i" || a[2] != verb || a[3] != resource {
			continue
		}
		for j := 4; j+1 < len(a); j++ {
			if a[j] == "-n" {
				return a[j+1], true
			}
		}
		return "", true
	}
	return "", false
}

// TestTransportOutputKeepsStdoutBesideAnError: a command that exits non-zero still hands back
// what it printed, so a caller that reads a CLI's own error text (the broker CLI prints its
// refusal on stdout) sees it beside the error.
func TestTransportOutputKeepsStdoutBesideAnError(t *testing.T) {
	rr := fakeFrom(replies{out: []byte("ERROR: no such command\n"), outErr: errFake})
	tr := NewTransport(rr, haCfg())
	out, err := tr.Output(context.Background(), config.Primary, "bogus")
	if err == nil {
		t.Fatal("a failing command must return its error")
	}
	if !strings.Contains(string(out), "no such command") {
		t.Errorf("stdout = %q, want the command's own text beside the error", out)
	}
}
