package k8s

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/hafio/go-deploy-utility/runner"
	"github.com/hafio/go-deploy-utility/runner/runnertest"

	"solace/internal/config"
)

// replSite is a kubernetes-reached replication site, with the cluster carried in its own
// cli and context keys the way a DR mate in another cluster has to be.
func replSite() config.ReplSite {
	return config.ReplSite{
		VirtualRouterName: "v:sol-dr",
		RouterNames:       []string{"sol-dr1"},
		Endpoints:         []config.ReplEndpoint{{Host: "10.0.1.1", Port: 55443, Transport: config.TransportSSL}},
		Via: config.ReplVia{Kubernetes: &config.ReplViaKube{
			CLI:       "kubectl",
			Context:   "dr",
			Namespace: "solace-dr",
			// Deliberately unlike the local deployment's name and namespace: if the
			// two matched, an assertion that the SITE's values were used could not fail.
			Name: "dr-broker",
		}},
	}
}

// replCfg is a valid local config that also declares the DR pair, so SiteCommand has
// something to look up.
func replCfg(t *testing.T) *config.Config {
	t.Helper()
	c := loadK8s(t)
	c.Replication = config.Replication{
		Sites: []config.ReplSite{
			{
				VirtualRouterName: "v:sol-local",
				RouterNames:       []string{"sol-local1"},
				Endpoints: []config.ReplEndpoint{
					{Host: "10.0.0.1", Port: 55443, Transport: config.TransportSSL},
				},
			},
			replSite(),
		},
		VPNs: []config.ReplVPN{{Name: "ORDERS", ActiveAt: "v:sol-local"}},
	}
	return c
}

// unconfiguredReplication is the smallest reply that carries a software banner and a
// parseable (empty) mate report, which is all Preflight needs.
const unconfiguredReplication = "Solace Event Broker Software Enterprise Version 10.26.0.8827\n" +
	"license-software\n\nReplication Interface:\nReplication Mate:\n\nConfigSync:\n"

// TestNewMateChannelArgv pins the exact kubectl argv, which is the whole point of this
// file living in internal/k8s rather than internal/broker.
//
// Three things it holds. The SITE's own command, namespace and broker name are used --
// not this env file's, because a DR mate is a different deployment in a different
// cluster. The pod is named with the role's LETTER (`-p-0`), the way podName builds it;
// spelling the word would name a pod that does not exist. And the script is uploaded on
// stdin and then run by its RELATIVE name, because the CLI's working directory is the
// scripts folder -- the same pair Ops.RunCLI has always used.
func TestNewMateChannelArgv(t *testing.T) {
	r := fakeFrom(replies{out: []byte(unconfiguredReplication)})
	c, err := NewMateChannel(r, replCfg(t), replSite(), nil)
	if err != nil {
		t.Fatalf("NewMateChannel: %v", err)
	}
	if err := c.Preflight(context.Background()); err != nil {
		t.Fatalf("Preflight: %v", err)
	}
	if len(r.Calls()) != 3 {
		t.Fatalf("made %d calls, want an upload, an exec and a cleanup: %+v", len(r.Calls()), r.Calls())
	}

	upload, exec := r.Calls()[0], r.Calls()[1]

	wantUpload := []string{"--context=dr", "exec", "-i", "dr-broker-pubsubplus-p-0", "-n", "solace-dr", "--", "sh", "-c"}
	if upload.Argv[0] != "kubectl" || !hasPrefixArgv(upload.Args(), wantUpload) {
		t.Errorf("upload = %s %v,\nwant kubectl %v ...", upload.Argv[0], upload.Args(), wantUpload)
	}
	wantExec := []string{"--context=dr", "exec", "dr-broker-pubsubplus-p-0", "-n", "solace-dr", "--",
		"/usr/sw/loads/currentload/bin/cli", "-Apes", ".repl-show-replication.cli"}
	if exec.Argv[0] != "kubectl" || strings.Join(exec.Args(), " ") != strings.Join(wantExec, " ") {
		t.Errorf("exec = %s %v,\nwant kubectl %v", exec.Argv[0], exec.Args(), wantExec)
	}
	if strings.Contains(strings.Join(exec.Args(), " "), "-primary-0") {
		t.Error("the pod is named with the role LETTER; `-primary-0` names a pod that does not exist")
	}

	// The script body rides stdin, never argv -- the transport's rule, and not worth a
	// local exception just because this particular script carries no secret.
	if !strings.Contains(string(upload.Stdin), "show replication") {
		t.Errorf("the script must be uploaded on stdin, got %q", string(upload.Stdin))
	}
	if strings.Contains(strings.Join(upload.Args(), " "), "show replication") {
		t.Error("the script body must never reach argv")
	}
	// And it opens the way every generated script does.
	if !strings.HasPrefix(string(upload.Stdin), "home\nno paging\n") {
		t.Errorf("the script must turn paging off after home, got %q", string(upload.Stdin))
	}
}

// TestNewMateChannelUsesTheSiteNotTheLocalDeployment is the mistake this design exists
// to prevent: reaching a DR mate with THIS env file's namespace and broker name, which
// would quietly drive the local broker while reporting on the remote one.
func TestNewMateChannelUsesTheSiteNotTheLocalDeployment(t *testing.T) {
	cfg := replCfg(t)
	r := fakeFrom(replies{out: []byte(unconfiguredReplication)})
	c, err := NewMateChannel(r, cfg, replSite(), nil)
	if err != nil {
		t.Fatalf("NewMateChannel: %v", err)
	}
	if err := c.Preflight(context.Background()); err != nil {
		t.Fatalf("Preflight: %v", err)
	}
	// Matched as the exact operand of `-n`, not by substring: the local namespace here
	// is "solace", which IS a substring of the site's "solace-dr", so a containment
	// check would pass no matter which one the code used.
	ns := operandOf((r.Calls()[1]).Args(), "-n")
	if ns != "solace-dr" {
		t.Errorf("argv %v passed -n %q, want the SITE's namespace; the local one is %q",
			(r.Calls()[1]).Args(), ns, cfg.K8s.Namespace)
	}
	// Same for the pod, built from the SITE's broker name rather than cfg.K8s.Name.
	pod := (r.Calls()[1]).Args()[indexOf((r.Calls()[1]).Args(), "-n")-1]
	if pod != "dr-broker-pubsubplus-p-0" {
		t.Errorf("pod = %q, want one named from the site's broker name %q, not the local %q",
			pod, "dr-broker", cfg.K8s.Name)
	}
}

// pinnedFake is the Fake p scripts, with `config current-context` answered by pin.
func pinnedFake(p *replies, pin runnertest.Reply) *runnertest.Fake {
	rest := p.script()
	return &runnertest.Fake{Script: func(n int, c runnertest.Call) runnertest.Reply {
		if c.HasToken("current-context") {
			return pin
		}
		return rest(n, c)
	}}
}

// TestNewMateChannelPinsTheContextTheMateNames: a site that sets no context has its own
// kubeconfig asked once for the current one, and every call of the channel carries it. A
// kubeconfig with none goes on unpinned, and a preview asks nothing.
func TestNewMateChannelPinsTheContextTheMateNames(t *testing.T) {
	// The site's keys are read from the env file by its name, so the context is cleared there.
	site := replSite()
	cfg := replCfg(t)
	cfg.Replication.Sites[1].Via.Kubernetes.Context = ""

	r := pinnedFake(&replies{out: []byte(unconfiguredReplication)}, runnertest.Reply{Stdout: "dr-ctx\n"})
	c, err := NewMateChannel(r, cfg, site, nil)
	if err != nil {
		t.Fatalf("NewMateChannel: %v", err)
	}
	if err := c.Preflight(context.Background()); err != nil {
		t.Fatalf("Preflight: %v", err)
	}
	if got := strings.Join(r.Calls()[0].Args(), " "); got != "config current-context" {
		t.Errorf("first call = kubectl %s, want `config current-context`", got)
	}
	if len(r.Calls()) != 4 {
		t.Fatalf("made %d calls, want the pin, an upload, an exec and a cleanup: %+v", len(r.Calls()), r.Calls())
	}
	for _, call := range r.Calls()[1:] {
		if call.Args()[0] != "--context=dr-ctx" {
			t.Errorf("call %v is not pinned to the context the mate's kubeconfig names", call.Args())
		}
	}

	r = pinnedFake(&replies{out: []byte(unconfiguredReplication)},
		runnertest.Reply{Stderr: "error: current-context is not set\n", Code: 1})
	c, err = NewMateChannel(r, cfg, site, nil)
	if err != nil {
		t.Fatalf("NewMateChannel: %v", err)
	}
	if err := c.Preflight(context.Background()); err != nil {
		t.Fatalf("Preflight with no context: %v", err)
	}
	for _, call := range r.Calls()[1:] {
		if strings.HasPrefix(call.Args()[0], "--context") {
			t.Errorf("call %v is pinned although the mate's kubeconfig has no context", call.Args())
		}
	}

	var preview strings.Builder
	if _, err := NewMateChannel(runner.Echo{W: &preview}, cfg, site, nil); err != nil {
		t.Fatalf("NewMateChannel (preview): %v", err)
	}
	if preview.Len() != 0 {
		t.Errorf("a preview must not ask for the current context, echoed %q", preview.String())
	}
}

// TestNewMateChannelRemovesTheScriptItUploaded is the leak this leg shipped with.
//
// The LOCAL leg has always deleted its uploaded scripts (Ops.removeCLI); this one did
// not, so every `configure dr` and `perform dr` over kubectl left a `.cli` file inside a
// broker belonging to the OTHER site. That is the one place this tool writes into
// somebody else's cluster, which is where a leak is least defensible -- and the comment
// justifying the upload says the script carries no secret TODAY, which is the word that
// makes leaving files behind expensive later.
//
// The cleanup is DEFERRED, so it must also run when the script itself failed: a run that
// was rejected is exactly the one an operator re-runs, and the first attempt's file must
// not still be sitting there.
func TestNewMateChannelRemovesTheScriptItUploaded(t *testing.T) {
	for _, tc := range []struct {
		name     string
		runFails bool
	}{
		{"clean run", false},
		{"failed run", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := &replies{out: []byte(unconfiguredReplication)}
			if tc.runFails {
				// Fail the EXEC, not the upload: a script that never landed has
				// nothing to clean up, but one that ran and was refused does. The
				// queue is popped per Output call, so nil lets the upload through
				// and the error lands on the run that follows it.
				p.outErrQueue = []error{nil, errors.New("the broker refused the script")}
			}
			r := p.fake()
			c, err := NewMateChannel(r, replCfg(t), replSite(), nil)
			if err != nil {
				t.Fatalf("NewMateChannel: %v", err)
			}
			_ = c.Preflight(context.Background())

			last := r.Calls()[len(r.Calls())-1]
			joined := strings.Join(last.Args(), " ")
			if !strings.Contains(joined, "rm -f") {
				t.Fatalf("the uploaded script was left on the MATE's broker; last call was %s %v",
					last.Argv[0], last.Args())
			}
			// Removed by its ABSOLUTE path: the cleanup is its own exec and does not
			// inherit the CLI's working directory the way `-Apes` does.
			if !strings.Contains(joined, "/usr/sw/jail/cliscripts/.repl-show-replication.cli") {
				t.Errorf("cleanup names %q, want the script's absolute in-broker path", joined)
			}
			// And against the SITE, not this deployment.
			if operandOf(last.Args(), "-n") != "solace-dr" {
				t.Errorf("cleanup went to namespace %q, want the site's", operandOf(last.Args(), "-n"))
			}
		})
	}
}

// TestPodNameForIsTheOneSpelling pins that the mate channel names its pod through the
// shared rule rather than rebuilding it. names.go exists so this rule lives once, and
// the mate leg could not call podName because a DR site is described by its own
// `via.kubernetes` block rather than a *config.Config -- so it spelled the rule out by
// hand, which is how two spellings of one rule start drifting apart.
func TestPodNameForIsTheOneSpelling(t *testing.T) {
	if got := podNameFor("dr-broker", config.Primary); got != "dr-broker-pubsubplus-p-0" {
		t.Errorf("podNameFor = %q", got)
	}
	// podName is the same rule for THIS deployment, and must stay that way.
	cfg := replCfg(t)
	if podName(cfg, config.Backup) != podNameFor(cfg.K8s.Name, config.Backup) {
		t.Error("podName must be podNameFor for the local deployment, not a second spelling")
	}
}

// operandOf returns the token after flag, or "" when the flag is absent or last.
func operandOf(argv []string, flag string) string {
	i := indexOf(argv, flag)
	if i < 0 || i+1 >= len(argv) {
		return ""
	}
	return argv[i+1]
}

func indexOf(argv []string, want string) int {
	for i, a := range argv {
		if a == want {
			return i
		}
	}
	return -1
}

// TestNewMateChannelGuardsTheSiteCommand proves the execution guard runs when the
// channel is BUILT, not only in Validate.
//
// The channel is constructed straight from a *config.Config and must not assume Validate
// ever ran -- the same reason Cluster.cmd and kubectlTransport.cmd re-check their own
// command on every call.
func TestNewMateChannelGuardsTheSiteCommand(t *testing.T) {
	cfg := replCfg(t)
	bad := replSite()
	bad.Via.Kubernetes.CLI = "sudo"
	cfg.Replication.Sites[1] = bad

	_, err := NewMateChannel(fakeFrom(replies{}), cfg, bad, nil)
	if err == nil {
		t.Fatal("a site command that is a privilege-escalation wrapper must be refused at construction")
	}
	if !strings.Contains(err.Error(), "privilege-escalation wrapper") {
		t.Errorf("the refusal should be the client's of a privilege-escalation wrapper, got: %v", err)
	}
}

// TestNewMateChannelRefusesANonKubeSite proves a site reached another way is refused
// here rather than silently driven over the wrong mechanism.
func TestNewMateChannelRefusesANonKubeSite(t *testing.T) {
	cfg := replCfg(t)
	s := replSite()
	s.Via = config.ReplVia{SEMP: &config.ReplViaSEMP{Host: "h", Port: 1943, Pass: "p"}}
	cfg.Replication.Sites[1] = s
	if _, err := NewMateChannel(fakeFrom(replies{}), cfg, s, nil); err == nil {
		t.Error("a site declaring via.semp must not be built as a kubernetes channel")
	}
}

// sempSite is a site reached over SEMP whose password lives in a cluster -- the case
// ReadSecretKey exists for, and the one that has no via.kubernetes to borrow a command
// from.
func sempSite() config.ReplSite {
	s := replSite()
	s.Via = config.ReplVia{SEMP: &config.ReplViaSEMP{Host: "10.0.1.1", Port: 1943,
		PassSecret: &config.ReplPassSecret{Namespace: "solace-dr", Name: "dr-creds", Key: "username_admin_password"}}}
	return s
}

// TestReadSecretKeyArgvAndDecoding pins the read: the SITE's own cluster CLI, one key
// fetched by jsonpath, and the value base64-decoded with the trailing newline dropped.
//
// The newline matters more than it looks. `kubectl create secret --from-file` keeps the
// one at the end of the file and `echo` adds one; either way it is part of the stored
// value, and sending it as part of the password fails the login with nothing on screen
// to say why.
func TestReadSecretKeyArgvAndDecoding(t *testing.T) {
	// "s3cret\n" -- the stored value carries the trailing newline the read must drop.
	r := fakeFrom(replies{out: []byte("czNjcmV0Cg==\n")})
	site := replSite()
	ref := &config.ReplPassSecret{Namespace: "solace-dr", Name: "dr-creds", Key: "adminpass"}

	got, err := ReadSecretKey(r, replCfg(t), site, ref)
	if err != nil {
		t.Fatalf("ReadSecretKey: %v", err)
	}
	if got != "s3cret" {
		t.Errorf("password = %q, want the decoded value with no trailing newline", got)
	}
	if len(r.Calls()) != 1 {
		t.Fatalf("made %d calls, want exactly one read: %+v", len(r.Calls()), r.Calls())
	}
	c := r.Calls()[0]
	want := []string{"--context=dr", "get", "secret", "dr-creds", "-n", "solace-dr",
		"--ignore-not-found", "-o", "jsonpath={.data.adminpass}"}
	if c.Argv[0] != "kubectl" || strings.Join(c.Args(), " ") != strings.Join(want, " ") {
		t.Errorf("read = %s %v,\nwant kubectl %v", c.Argv[0], c.Args(), want)
	}
	// `get -o yaml` would pull every key of the Secret through this process, and a
	// redirect of it into a file would leave them on disk.
	if strings.Contains(strings.Join(c.Args(), " "), "-o yaml") {
		t.Error("only the one key is fetched; -o yaml would carry every other one with it")
	}
}

// TestAContextThatCannotBeReadFailsTheSitesCluster: a Pin failure other than "no current
// context" fails the mate channel and the secret read of a site's own cluster with the same
// cause and hint, and nothing is sent to that cluster.
func TestAContextThatCannotBeReadFailsTheSitesCluster(t *testing.T) {
	cfg := replCfg(t)
	cfg.Replication.Sites[1].Via.Kubernetes.Context = ""
	site := replSite()
	ref := &config.ReplPassSecret{Namespace: "solace-dr", Name: "dr-creds", Key: "adminpass"}
	broken := runnertest.Reply{Stderr: "error: kubeconfig is unreadable\n", Code: 1}
	check := func(what string, r *runnertest.Fake, err error) {
		t.Helper()
		for _, want := range []string{"the kubeconfig context could not be read",
			"set kubernetes.context in env.yaml, or fix the kubeconfig"} {
			if err == nil || !strings.Contains(err.Error(), want) {
				t.Errorf("%s: err = %v, want it to say %q", what, err, want)
			}
		}
		if len(r.Calls()) != 1 {
			t.Errorf("%s: made %d calls, want only the failed context read: %+v", what, len(r.Calls()), r.Calls())
		}
	}
	r := pinnedFake(&replies{}, broken)
	_, err := NewMateChannel(r, cfg, site, nil)
	check("mate channel", r, err)
	r = pinnedFake(&replies{}, broken)
	_, err = ReadSecretKey(r, cfg, site, ref)
	check("secret read", r, err)
}

// TestReadSecretKeyPinsTheContextOfTheSitesOwnCluster: a site with its own cluster and no
// context has that kubeconfig asked once for its current one, and the read carries it; a site
// with no cluster of its own reads through this env file's client, pinned by the run, so no
// extra call is made.
func TestReadSecretKeyPinsTheContextOfTheSitesOwnCluster(t *testing.T) {
	ref := &config.ReplPassSecret{Namespace: "solace-dr", Name: "dr-creds", Key: "adminpass"}
	site := replSite()
	cfg := replCfg(t)
	cfg.Replication.Sites[1].Via.Kubernetes.Context = ""
	r := pinnedFake(&replies{out: []byte("czNjcmV0\n")}, runnertest.Reply{Stdout: "dr-ctx\n"})
	if _, err := ReadSecretKey(r, cfg, site, ref); err != nil {
		t.Fatalf("ReadSecretKey: %v", err)
	}
	if len(r.Calls()) != 2 || strings.Join(r.Calls()[0].Args(), " ") != "config current-context" ||
		r.Calls()[1].Args()[0] != "--context=dr-ctx" {
		t.Errorf("calls = %+v, want the pin, then a read carrying --context=dr-ctx", r.Calls())
	}

	r = fakeFrom(replies{out: []byte("czNjcmV0\n")})
	if _, err := ReadSecretKey(r, replCfg(t), sempSite(), sempSite().Via.SEMP.PassSecret); err != nil {
		t.Fatalf("ReadSecretKey (no own cluster): %v", err)
	}
	if len(r.Calls()) != 1 {
		t.Errorf("made %d calls, want the one read: this env file's own context is pinned by the run", len(r.Calls()))
	}
}

// TestReadSecretKeyEscapesADottedKey is the silent-failure case: a jsonpath member with
// an unescaped dot is read as a PATH STEP, so `{.data.tls.key}` looks for `key` inside
// `tls` -- which does not exist -- and kubectl exits 0 printing nothing. The empty
// reading is then indistinguishable from an absent key.
func TestReadSecretKeyEscapesADottedKey(t *testing.T) {
	r := fakeFrom(replies{out: []byte("czNjcmV0Cg==")})
	ref := &config.ReplPassSecret{Namespace: "ns", Name: "n", Key: "tls.key"}
	if _, err := ReadSecretKey(r, replCfg(t), replSite(), ref); err != nil {
		t.Fatalf("ReadSecretKey: %v", err)
	}
	got := operandOf((r.Calls()[0]).Args(), "-o")
	if got != `jsonpath={.data.tls\.key}` {
		t.Errorf("jsonpath = %q, want the dot escaped so it names one key", got)
	}
}

// TestReadSecretKeyFallsBackToThisClusterCLI proves a SEMP-reached site can still keep
// its password in a cluster: with no via.kubernetes to borrow a command from, the read
// uses THIS env file's cluster command (kubernetes.cli).
func TestReadSecretKeyFallsBackToThisClusterCLI(t *testing.T) {
	r := fakeFrom(replies{out: []byte("czNjcmV0Cg==")})
	site := sempSite()
	cfg := replCfg(t)
	cfg.Replication.Sites[1] = site

	if _, err := ReadSecretKey(r, cfg, site, site.Via.SEMP.PassSecret); err != nil {
		t.Fatalf("ReadSecretKey: %v", err)
	}
	if strings.Contains(strings.Join((r.Calls()[0]).Args(), " "), "--context dr") {
		t.Error("a site with no via.kubernetes has no cluster command to borrow; " +
			"the read must fall back to this env file's runtime")
	}
	if want := "kubectl"; r.Calls()[0].Argv[0] != want {
		t.Errorf("read ran %q, want this env file's command %q", r.Calls()[0].Argv[0], want)
	}
}

// TestReadSecretKeyRefusesAnEmptyReading is why the empty check exists at all: kubectl
// exits 0 and prints NOTHING for a key the Secret does not carry, so without this the
// mate would be dialled with an empty password and the failure would surface as a login
// refusal against a broker that is perfectly healthy.
func TestReadSecretKeyRefusesAnEmptyReading(t *testing.T) {
	r := fakeFrom(replies{out: []byte("\n")})
	ref := &config.ReplPassSecret{Namespace: "solace-dr", Name: "dr-creds", Key: "absent"}
	_, err := ReadSecretKey(r, replCfg(t), replSite(), ref)
	if err == nil {
		t.Fatal("an empty reading must fail loudly; kubectl exits 0 for a key that is not there")
	}
	for _, want := range []string{"dr-creds", "absent"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not name %q, so it cannot be acted on", err, want)
		}
	}
}

// TestReadSecretKeyRefusesNonBase64 keeps a hand-made Secret from becoming a password
// of decoded garbage. `.data` is always base64; `.stringData` is write-only and never
// read back, so a value that does not decode means the wrong field was read.
func TestReadSecretKeyRefusesNonBase64(t *testing.T) {
	r := fakeFrom(replies{out: []byte("not base64 at all !!")})
	ref := &config.ReplPassSecret{Namespace: "ns", Name: "n", Key: "k"}
	if _, err := ReadSecretKey(r, replCfg(t), replSite(), ref); err == nil {
		t.Error("a value that is not base64 must be refused, not decoded to garbage")
	}
}

// TestReadSecretKeyGuardsTheCommand holds the execution guard on this path too: the read
// is built from a *config.Config and must not assume Validate ever ran.
func TestReadSecretKeyGuardsTheCommand(t *testing.T) {
	cfg := replCfg(t)
	bad := replSite()
	bad.Via.Kubernetes.CLI = "sudo"
	cfg.Replication.Sites[1] = bad

	r := fakeFrom(replies{out: []byte("czNjcmV0Cg==")})
	if _, err := ReadSecretKey(r, cfg, bad, &config.ReplPassSecret{Namespace: "n", Name: "n", Key: "k"}); err == nil {
		t.Fatal("a site command that is a privilege-escalation wrapper must be refused before the read")
	}
	if len(r.Calls()) != 0 {
		t.Errorf("the guard must stop before exec, but %d call(s) ran: %+v", len(r.Calls()), r.Calls())
	}
}

// TestReadSecretKeyRefusesAControlCharacter: a value read from a cluster has not been
// through config's credential checks, and it goes on to a `curl -K -` config where an
// embedded line break starts a new directive. Refused naming the position, never the value.
func TestReadSecretKeyRefusesAControlCharacter(t *testing.T) {
	// "ab\ncd" -- a newline INSIDE the value, which trimming the trailing one cannot fix.
	r := fakeFrom(replies{out: []byte("YWIKY2Q=")})
	ref := &config.ReplPassSecret{Namespace: "ns", Name: "creds", Key: "k"}
	_, err := ReadSecretKey(r, replCfg(t), replSite(), ref)
	if err == nil {
		t.Fatal("a password carrying a control character must be refused")
	}
	if !strings.Contains(err.Error(), "control character at byte 2") {
		t.Errorf("error %q should name the position", err)
	}
	if strings.Contains(err.Error(), "ab") || strings.Contains(err.Error(), "cd") {
		t.Errorf("the error must not carry any of the value: %q", err)
	}
}

// TestReadSecretKeyRefusesALineBreakOnlyValue: a value that was only a line break --
// `--from-file` of a blank line -- decodes to nothing once the trailing newline is
// dropped. That is no password, and sending an empty one fails a login for a reason in
// the Secret while counting towards the broker's lockout.
func TestReadSecretKeyRefusesALineBreakOnlyValue(t *testing.T) {
	r := fakeFrom(replies{out: []byte("Cg==")}) // "\n"
	ref := &config.ReplPassSecret{Namespace: "ns", Name: "creds", Key: "k"}
	_, err := ReadSecretKey(r, replCfg(t), replSite(), ref)
	if err == nil || !strings.Contains(err.Error(), "empty once its trailing line break is dropped") {
		t.Errorf("err = %v, want an empty value refused rather than returned", err)
	}
}

// TestReadSecretKeyRefusesAMalformedReference is the sink half of the passSecret grammar.
// The reader is handed a *config.Config straight from code and must not assume Load ran,
// so a value kubectl would parse as a flag, or one that would close the jsonpath, is
// refused before argv is built -- no call at all, rather than a call that fails. The
// grammar's legal edges still read.
func TestReadSecretKeyRefusesAMalformedReference(t *testing.T) {
	cases := []struct{ field, value string }{
		{"namespace", "-A"},
		{"namespace", "--kubeconfig=/x"},
		{"namespace", "Solace-DR"},
		{"namespace", "a/b"},
		{"namespace", "}"},
		{"namespace", "ns\nx"},
		{"namespace", ""},
		{"name", "-A"},
		{"name", "--kubeconfig=/x"},
		{"name", "DR-Creds"},
		{"name", "a/b"},
		{"name", "}"},
		{"name", "creds\nx"},
		{"name", ""},
		{"key", "k}"},
		{"key", "a/b"},
		{"key", "k\nx"},
		{"key", ""},
	}
	for _, tc := range cases {
		t.Run(fmt.Sprintf("%s %q", tc.field, tc.value), func(t *testing.T) {
			ref := config.ReplPassSecret{Namespace: "solace-dr", Name: "dr-creds", Key: "adminpass"}
			switch tc.field {
			case "namespace":
				ref.Namespace = tc.value
			case "name":
				ref.Name = tc.value
			case "key":
				ref.Key = tc.value
			}
			r := fakeFrom(replies{out: []byte("czNjcmV0Cg==")})
			_, err := ReadSecretKey(r, replCfg(t), replSite(), &ref)
			if err == nil {
				t.Fatalf("secret %s %q must be refused", tc.field, tc.value)
			}
			if len(r.Calls()) != 0 {
				t.Errorf("the refusal must come before exec, but %d call(s) ran: %+v", len(r.Calls()), r.Calls())
			}
			want := []string{"secret " + tc.field, `replication site "v:sol-dr"`}
			if tc.value != "" {
				want = append(want, fmt.Sprintf("secret %s %q is invalid", tc.field, tc.value))
			}
			for _, w := range want {
				if !strings.Contains(err.Error(), w) {
					t.Errorf("error = %q, want it to name %q", err, w)
				}
			}
		})
	}

	t.Run("legal edges", func(t *testing.T) {
		r := fakeFrom(replies{out: []byte("czNjcmV0Cg==")})
		ref := &config.ReplPassSecret{Namespace: "solace-dr", Name: "prod.dr-creds", Key: "-Admin_pass.v2"}
		if _, err := ReadSecretKey(r, replCfg(t), replSite(), ref); err != nil {
			t.Fatalf("a dotted name and a dash-led, mixed-case key are legal Kubernetes: %v", err)
		}
		if len(r.Calls()) != 1 {
			t.Fatalf("made %d calls, want exactly one read: %+v", len(r.Calls()), r.Calls())
		}
		if got := operandOf((r.Calls()[0]).Args(), "secret"); got != "prod.dr-creds" {
			t.Errorf("secret name = %q, want the dotted name passed through", got)
		}
		if got := operandOf((r.Calls()[0]).Args(), "-o"); got != `jsonpath={.data.-Admin_pass\.v2}` {
			t.Errorf("jsonpath = %q, want the key verbatim with its dot escaped", got)
		}
	})
}

func hasPrefixArgv(got, want []string) bool {
	if len(got) < len(want) {
		return false
	}
	for i := range want {
		if got[i] != want[i] {
			return false
		}
	}
	return true
}

// TestNewMateChannelRefusesASiteTheEnvFileDoesNotName: the site's own client keys are read from
// this env file by its virtual router name, so a site it never declared has none to read, and
// neither the channel nor the secret read goes any further.
func TestNewMateChannelRefusesASiteTheEnvFileDoesNotName(t *testing.T) {
	cfg := replCfg(t)
	stranger := replSite()
	stranger.VirtualRouterName = "v:not-declared"
	r := fakeFrom(replies{})
	if _, err := NewMateChannel(r, cfg, stranger, nil); err == nil {
		t.Error("a site the env file does not declare must be refused")
	}
	ref := &config.ReplPassSecret{Namespace: "n", Name: "n", Key: "k"}
	if _, err := ReadSecretKey(r, cfg, stranger, ref); err == nil {
		t.Error("a secret read for a site the env file does not declare must be refused")
	}
	if len(r.Calls()) != 0 {
		t.Errorf("nothing may run for an undeclared site: %+v", r.Calls())
	}
}

// TestMateChannelFailuresNameTheStep: a failed upload and a failed run each say which step of the
// script failed and on which site, and a failed cleanup is a warning that does not fail the run.
func TestMateChannelFailuresNameTheStep(t *testing.T) {
	ctx := context.Background()
	t.Run("upload", func(t *testing.T) {
		r := fakeFrom(replies{runInputErr: errFake})
		c, err := NewMateChannel(r, replCfg(t), replSite(), nil)
		if err != nil {
			t.Fatal(err)
		}
		if err := c.Preflight(ctx); err == nil || !strings.Contains(err.Error(), "upload cli script") {
			t.Errorf("Preflight = %v, want the upload failure named", err)
		}
	})
	t.Run("run", func(t *testing.T) {
		r := fakeFrom(replies{outErrQueue: []error{errFake}})
		c, err := NewMateChannel(r, replCfg(t), replSite(), nil)
		if err != nil {
			t.Fatal(err)
		}
		if err := c.Preflight(ctx); err == nil || !strings.Contains(err.Error(), "run cli script") {
			t.Errorf("Preflight = %v, want the run failure named", err)
		}
	})
	t.Run("cleanup", func(t *testing.T) {
		r := fakeFrom(replies{out: []byte(unconfiguredReplication), outErrQueue: []error{nil, errFake}})
		log, buf := logBuf()
		c, err := NewMateChannel(r, replCfg(t), replSite(), log)
		if err != nil {
			t.Fatal(err)
		}
		if err := c.Preflight(ctx); err != nil {
			t.Fatalf("a failed cleanup must not fail the run: %v", err)
		}
		if !strings.Contains(buf.String(), "cleanup of cli script") {
			t.Errorf("the failed cleanup must be warned about:\n%s", buf)
		}
	})
}
