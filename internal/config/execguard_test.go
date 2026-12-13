package config

import (
	"errors"
	"strings"
	"testing"

	"github.com/hafio/go-deploy-utility/execguard"
	"gopkg.in/yaml.v3"
)

// decodeStrict runs a document through the same strict decoder Load uses, so the
// schema tests below exercise the real load path. It returns the raw decode error;
// DecodeStrict (load.go) is the same decode with the operator's wording.
func decodeStrict(doc string, c *Config) error {
	dec := yaml.NewDecoder(strings.NewReader(doc))
	dec.KnownFields(true)
	return dec.Decode(c)
}

// guardConfig builds a config that passes Validate on p with everything EXCEPT the
// client keys already correct, so a Validate failure in these tests can only have come
// from the module's check of those keys or from the execution guard. Defaults are
// applied first, exactly as config.Load does, so the other fields hold their real
// defaults unless a case overrides them.
func guardConfig(p Platform) *Config {
	c := &Config{Redundancy: Redundancy{Enabled: "false"}}
	c.Image.Name = "solace/solace-pubsub-standard"
	c.Image.Tag = "10.10.1.35"
	c.SEMP.AdminPass = "s3cret-not-a-real-password"
	c.K8s.Name = "broker"
	c.K8s.Namespace = "solace"
	c.K8s.Storage.MsgNodeSize = "30Gi"
	c.Redundancy.Primary.Name = "primary-host"
	c.ApplyDefaults(p)
	return c
}

// TestGuardConfigIsValid guards the fixture itself: every case below reads a
// Validate failure as "a client key was refused", which is only sound while
// the untouched fixture validates cleanly on every platform. It walks Platforms()
// rather than a literal, so a fourth platform is covered the day it is declared
// instead of the day someone remembers this loop.
func TestGuardConfigIsValid(t *testing.T) {
	for _, p := range Platforms() {
		if err := guardConfig(p).Validate(p); err != nil {
			t.Errorf("guardConfig(%s) must validate cleanly before any client key is overridden: %v", p, err)
		}
	}
}

// TestExecBinariesCoversEveryPlatform pins the allowlist against Platforms(). A
// missing key is not a compile error and not an obvious runtime one either:
// rulesFor would hand execguard an empty Allowed, so Check would refuse every
// command that platform names with a wiring error, and the "allowed" list in the
// error would be empty -- a confusing refusal rather than a loud wiring failure.
// This is the test that turns that into a build-time answer.
func TestExecBinariesCoversEveryPlatform(t *testing.T) {
	for _, p := range Platforms() {
		names, ok := execBinaries[p]
		if !ok {
			t.Errorf("execBinaries has no entry for platform %s: every command it names would be refused", p)
			continue
		}
		if len(names) == 0 {
			t.Errorf("execBinaries[%s] is empty: no command could ever be allowed on that platform", p)
		}
	}
	if len(execBinaries) != len(Platforms()) {
		t.Errorf("execBinaries has %d entries but there are %d platforms: an entry for a platform that does not exist is dead allowlist",
			len(execBinaries), len(Platforms()))
	}
}

// --- layer 5: the validator and the executor share one definition -------------

// guardKeys are the client keys of one platform a guard case sets: kubernetes.cli,
// contextFile and context on k8s; docker.cli, context and compose on docker.
type guardKeys struct {
	cli         string
	contextFile string
	context     string
	compose     string
}

// TestValidatorAndExecutorAgree is the shared-definition test. For every case in the
// matrix it drives BOTH enforcement points -- Validate (which config.Load runs) and the
// accessor every executor calls immediately before building argv -- and requires that
// the validator never accepts what the executor refuses. The module's check of the
// client keys runs inside Validate too and is narrower than the guard (kubernetes.cli is
// kubectl or oc, docker.cli is docker), so a row whose same flag is set must agree
// exactly, and a row where the module is the stricter one pins only the one direction
// that matters: a hostile env file must be inert on a path that never reached Validate.
func TestValidatorAndExecutorAgree(t *testing.T) {
	cases := []struct {
		name    string
		p       Platform
		keys    guardKeys
		allowed []string
		wantOK  bool
		same    bool
	}{
		{"nothing set is kubectl", K8s, guardKeys{}, nil, true, true},
		{"kubectl accepted", K8s, guardKeys{cli: "kubectl"}, nil, true, true},
		{"oc accepted", K8s, guardKeys{cli: "oc"}, nil, true, true},
		{"kubectl with a context file and context", K8s,
			guardKeys{cli: "kubectl", contextFile: "/home/op/kc", context: "prod"}, nil, true, true},
		{"a windows context file", K8s, guardKeys{contextFile: `C:\Users\op\.kube\config`}, nil, true, true},
		{"kubectl.exe passes the guard, not the module", K8s, guardKeys{cli: "kubectl.exe"}, nil, true, false},
		{"approved lima passes the guard, not the module", K8s, guardKeys{cli: "lima"}, []string{"lima"}, true, false},

		{"curl rejected", K8s, guardKeys{cli: "curl"}, nil, false, true},
		{"relative path rejected", K8s, guardKeys{cli: "./kubectl"}, nil, false, true},
		{"absolute path rejected", K8s, guardKeys{cli: "/usr/bin/kubectl"}, nil, false, true},
		{"metachar rejected", K8s, guardKeys{cli: "kubectl;rm"}, nil, false, true},
		{"unapproved lima rejected", K8s, guardKeys{cli: "lima"}, nil, false, true},
		{"escalation rejected even with the hatch", K8s, guardKeys{cli: "sudo"}, []string{"lima"}, false, true},
		{"context starting with a dash passes the guard, not the module", K8s,
			guardKeys{context: "--all-namespaces"}, nil, true, false},
		{"context with whitespace rejected", K8s, guardKeys{context: "my context"}, nil, false, false},

		// The shared guard's additions over the old local one: C1 control characters
		// and invalid UTF-8 in a token, and the eight escalators it gained.
		{"C1 character rejected", K8s, guardKeys{context: "pr\u009bod"}, nil, false, false},
		{"invalid UTF-8 rejected", K8s, guardKeys{context: "pr\x9bod"}, nil, false, false},
		{"runuser rejected", K8s, guardKeys{cli: "runuser"}, nil, false, true},

		{"nothing set is docker", Docker, guardKeys{}, nil, true, true},
		{"docker accepted", Docker, guardKeys{cli: "docker"}, nil, true, true},
		{"docker with a context", Docker, guardKeys{cli: "docker", context: "lima"}, nil, true, true},
		{"standalone compose", Docker, guardKeys{compose: "standalone"}, nil, true, true},
		{"plugin compose", Docker, guardKeys{compose: "plugin"}, nil, true, true},
		{"docker-compose passes the guard, not the module", Docker, guardKeys{cli: "docker-compose"}, nil, true, false},
		{"curl rejected on docker", Docker, guardKeys{cli: "curl"}, nil, false, true},
		{"podman is not docker", Docker, guardKeys{cli: "podman"}, nil, false, false},
		{"chroot rejected even with the hatch", Docker, guardKeys{cli: "chroot"}, []string{"lima"}, false, true},
		{"docker context with a newline", Docker, guardKeys{context: "lima\n--all"}, nil, false, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			// The validator's verdict.
			vc := guardConfig(tc.p)
			if err := vc.AllowCommands(tc.allowed); err != nil {
				t.Fatalf("AllowCommands(%q) = %v", tc.allowed, err)
			}
			setGuardCommand(vc, tc.p, tc.keys)
			validatorErr := vc.Validate(tc.p)

			// The executor's verdict, from a config that never saw Validate.
			ec := guardConfig(tc.p)
			if err := ec.AllowCommands(tc.allowed); err != nil {
				t.Fatalf("AllowCommands(%q) = %v", tc.allowed, err)
			}
			setGuardCommand(ec, tc.p, tc.keys)
			_, executorErr := guardCommandOf(ec, tc.p)
			if executorErr == nil && tc.p == Docker {
				_, executorErr = ec.ComposeCommand()
			}

			if gotOK := executorErr == nil; gotOK != tc.wantOK {
				t.Errorf("executor check(%+v) accepted = %v, want %v (err: %v)", tc.keys, gotOK, tc.wantOK, executorErr)
			}
			if executorErr != nil && validatorErr == nil {
				t.Errorf("validator accepted %+v, which the executor refuses (%v)", tc.keys, executorErr)
			}
			if tc.same && (validatorErr == nil) != (executorErr == nil) {
				t.Errorf("validator and executor disagree on %+v: validator=%v executor=%v",
					tc.keys, validatorErr, executorErr)
			}
		})
	}
}

// setGuardCommand writes the client keys k into the section the platform p executes:
// kubernetes.cli, contextFile and context on k8s; docker.cli, context and compose on
// docker. Podman has no client key, so there is nothing to set.
func setGuardCommand(c *Config, p Platform, k guardKeys) {
	switch p {
	case Docker:
		c.Docker.CLI = k.cli
		c.Docker.Context = k.context
		c.Docker.Compose = k.compose
	case Podman:
	default:
		c.K8s.CLI = k.cli
		c.K8s.ContextFile = k.contextFile
		c.K8s.Context = k.context
	}
}

// guardCommandOf reads the command back through the executor's accessor.
func guardCommandOf(c *Config, p Platform) (Command, error) {
	if p.IsContainer() {
		return c.RuntimeCommand(p)
	}
	return c.ClusterCommand()
}

// TestExecutorRejectsWithoutValidate pins the reason the check runs twice: a
// Config built in code -- which is what every executor is handed, and what a test
// or a future caller may construct without config.Load -- must still be refused, and
// the refusal names the key the bad token came from.
func TestExecutorRejectsWithoutValidate(t *testing.T) {
	c := &Config{}
	c.K8s.CLI = "./evil"
	c.Docker.CLI = "curl"
	c.Replication.Sites = []ReplSite{{
		VirtualRouterName: "v:dr",
		Via:               ReplVia{Kubernetes: &ReplViaKube{CLI: "curl"}},
	}}

	cases := []struct {
		name string
		get  func() (Command, error)
		want string
	}{
		{"ClusterCommand", c.ClusterCommand, "kubernetes.cli"},
		{"RuntimeCommand(Docker)", func() (Command, error) { return c.RuntimeCommand(Docker) }, "docker.cli"},
		{"ComposeCommand", c.ComposeCommand, "docker.cli"},
		{"SiteCommand", func() (Command, error) { return c.SiteCommand("v:dr") }, "replication.sites[0].via.kubernetes.cli"},
	}
	for _, tc := range cases {
		_, err := tc.get()
		if err == nil {
			t.Errorf("%s accepted a refused program on a config that never ran Validate", tc.name)
			continue
		}
		if !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s error = %v, want it to name %q", tc.name, err, tc.want)
		}
	}
}

// TestNewEscalatorsAreNeverApproved: the eight wrappers the shared guard added to
// the escalation ban are refused as the program of a client key and as an --allow-command
// value, with the message that names running solace-util itself under the wrapper. A sample
// of the old list is not repeated here -- the shared module's own tests carry it.
func TestNewEscalatorsAreNeverApproved(t *testing.T) {
	for _, name := range []string{"runuser", "sg", "chroot", "gosu", "su-exec", "setuidgid", "s6-setuidgid", "chpst"} {
		t.Run(name, func(t *testing.T) {
			c := &Config{}
			c.K8s.CLI = name
			c.Docker.CLI = name
			if _, err := c.ClusterCommand(); err == nil || !strings.Contains(err.Error(), "privilege-escalation wrapper") {
				t.Errorf("ClusterCommand with kubernetes.cli %q = %v, want the privilege-escalation refusal", name, err)
			}
			if _, err := c.RuntimeCommand(Docker); err == nil || !strings.Contains(err.Error(), "privilege-escalation wrapper") {
				t.Errorf("RuntimeCommand with docker.cli %q = %v, want the privilege-escalation refusal", name, err)
			}

			err := (&Config{}).AllowCommands([]string{name})
			if err == nil {
				t.Fatalf("AllowCommands(%q) approved a privilege-escalation wrapper", name)
			}
			for _, want := range []string{"--allow-command " + name + " is never permitted", name + " solace-util ..."} {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("AllowCommands(%q) = %v\n  want it to contain %q", name, err, want)
				}
			}
		})
	}
}

// TestAllowCommandWidensOnlyTheClientPrograms: what --allow-command still does now that the
// env file supplies no command line. The only value that reaches argv[0] from the file is
// kubernetes.cli, a site's via.kubernetes.cli and docker.cli (docker.compose standalone is
// the fixed word docker-compose, podman is the fixed word podman), so an approval widens
// those and nothing else. The module's check holds kubernetes.cli to kubectl or oc and
// docker.cli to docker, so the guard alone accepts an approved program and Validate still
// refuses it by key: the approval cannot make a full load accept an unusual program.
func TestAllowCommandWidensOnlyTheClientPrograms(t *testing.T) {
	build := func() *Config {
		c := &Config{}
		c.K8s.CLI = "lima"
		c.Docker.CLI = "lima"
		c.Replication.Sites = []ReplSite{{
			VirtualRouterName: "v:dr",
			Via:               ReplVia{Kubernetes: &ReplViaKube{CLI: "lima"}},
		}}
		return c
	}
	accessors := []struct {
		name string
		get  func(*Config) (Command, error)
		want string
	}{
		{"ClusterCommand", func(c *Config) (Command, error) { return c.ClusterCommand() }, "lima"},
		{"RuntimeCommand(Docker)", func(c *Config) (Command, error) { return c.RuntimeCommand(Docker) }, "lima"},
		{"ComposeCommand", func(c *Config) (Command, error) { return c.ComposeCommand() }, "lima compose"},
		{"SiteCommand", func(c *Config) (Command, error) { return c.SiteCommand("v:dr") }, "lima"},
	}

	refused := build()
	approved := build()
	if err := approved.AllowCommands([]string{"lima"}); err != nil {
		t.Fatalf("AllowCommands(lima) = %v", err)
	}
	for _, a := range accessors {
		if _, err := a.get(refused); err == nil {
			t.Errorf("%s accepted lima with no approval", a.name)
		}
		got, err := a.get(approved)
		if err != nil {
			t.Errorf("%s refused an approved lima: %v", a.name, err)
			continue
		}
		if got.String() != a.want {
			t.Errorf("%s = %q, want %q", a.name, got, a.want)
		}
	}

	// An approval is a bare name: it never makes the path form of the same program legal.
	path := build()
	if err := path.AllowCommands([]string{"lima"}); err != nil {
		t.Fatalf("AllowCommands(lima) = %v", err)
	}
	path.K8s.CLI = "./lima"
	if _, err := path.ClusterCommand(); err == nil || !strings.Contains(err.Error(), "bare binary name") {
		t.Errorf("an approved lima let ./lima through: %v", err)
	}

	// Podman has no key that reaches argv[0], so an approval changes nothing there.
	pod, err := approved.RuntimeCommand(Podman)
	if err != nil || pod.String() != "podman" {
		t.Errorf("RuntimeCommand(Podman) = %q, %v, want podman", pod, err)
	}

	// The module still holds the keys: a full load refuses the approved program by key.
	vc := guardConfig(K8s)
	if err := vc.AllowCommands([]string{"lima"}); err != nil {
		t.Fatalf("AllowCommands(lima) = %v", err)
	}
	vc.K8s.CLI = "lima"
	if err := vc.Validate(K8s); err == nil || !strings.Contains(err.Error(), "kubernetes.cli") {
		t.Errorf("Validate with an approved kubernetes.cli lima = %v, want the module's refusal naming the key", err)
	}
}

// TestPodmanRuntimeCommandIsFixed: podman has no client key, so its command is the word
// podman whatever the docker keys hold, and none of those keys is guarded on podman.
func TestPodmanRuntimeCommandIsFixed(t *testing.T) {
	c := &Config{}
	c.Docker.CLI = "curl"
	c.Docker.Context = "lima\n--all"
	got, err := c.RuntimeCommand(Podman)
	if err != nil {
		t.Fatalf("RuntimeCommand(Podman) = %v", err)
	}
	argvIs(t, got, "podman")
}

// TestRuntimeCommandRefusesAPlatformWithoutARuntime: k8s and an unknown platform have no
// container runtime, which is a programming error and says so rather than returning an
// empty command.
func TestRuntimeCommandRefusesAPlatformWithoutARuntime(t *testing.T) {
	for _, p := range []Platform{K8s, Platform("lxc")} {
		got, err := (&Config{}).RuntimeCommand(p)
		if err == nil {
			t.Errorf("RuntimeCommand(%q) = %q, want an error", p, got)
			continue
		}
		if !strings.Contains(err.Error(), "has no container runtime") {
			t.Errorf("RuntimeCommand(%q) error = %v, want it to say the platform has no container runtime", p, err)
		}
	}
}

// --- the key a refusal names ---------------------------------------------------

// TestClientKeysAreGuardedByKey: a refusal by the guard names the key the offending token
// came from -- kubernetes.contextFile, docker.context, a replication site's own key -- and
// never a position (`kubernetes[2]`) in a list the env file never wrote.
func TestClientKeysAreGuardedByKey(t *testing.T) {
	badSite := func(c *Config) {
		c.Replication.Sites = []ReplSite{{
			VirtualRouterName: "v:dr",
			Via:               ReplVia{Kubernetes: &ReplViaKube{ContextFile: "/k/a\nb"}},
		}}
	}
	cases := []struct {
		name string
		set  func(*Config)
		get  func(*Config) (Command, error)
		want []string
	}{
		{"a context file with whitespace", func(c *Config) { c.K8s.ContextFile = "/tmp/my kc" },
			func(c *Config) (Command, error) { return c.ClusterCommand() },
			[]string{"kubernetes.contextFile", "whitespace"}},
		{"a context with a newline", func(c *Config) { c.K8s.Context = "a\nb" },
			func(c *Config) (Command, error) { return c.ClusterCommand() },
			[]string{"kubernetes.context", "control character"}},
		{"a program off the allowlist", func(c *Config) { c.K8s.CLI = "curl" },
			func(c *Config) (Command, error) { return c.ClusterCommand() },
			[]string{"kubernetes.cli", "kubectl, oc"}},
		{"a docker context with a newline", func(c *Config) { c.Docker.Context = "a\nb" },
			func(c *Config) (Command, error) { return c.RuntimeCommand(Docker) },
			[]string{"docker.context", "control character"}},
		{"a docker program off the allowlist", func(c *Config) { c.Docker.CLI = "curl" },
			func(c *Config) (Command, error) { return c.RuntimeCommand(Docker) },
			[]string{"docker.cli", "docker, docker-compose"}},
		{"the compose line names the docker keys it was built from", func(c *Config) { c.Docker.Context = "a\nb" },
			func(c *Config) (Command, error) { return c.ComposeCommand() },
			[]string{"docker.context", "control character"}},
		{"a site's context file with a newline", badSite,
			func(c *Config) (Command, error) { return c.SiteCommand("v:dr") },
			[]string{"replication.sites[0].via.kubernetes.contextFile", "control character"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := &Config{}
			tc.set(c)
			_, err := tc.get(c)
			if err == nil {
				t.Fatal("the guard accepted a refused key")
			}
			for _, want := range tc.want {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("error = %v\n  want it to contain %q", err, want)
				}
			}
			for _, positional := range []string{"kubernetes[", "docker[", "docker.compose[", "via.kubernetes["} {
				if strings.Contains(err.Error(), positional) {
					t.Errorf("error = %v\n  names a position (%q), not a key", err, positional)
				}
			}
		})
	}
}

// TestKeyedGuardErrorRewritesOnlyItsOwnPositions: `<field>[i]` becomes the key token i came
// from; an index past the keys is left as written; another field's brackets and a field
// that only looks like this one (the dot is a dot) are left alone; a field with brackets of
// its own is matched literally.
func TestKeyedGuardErrorRewritesOnlyItsOwnPositions(t *testing.T) {
	keys := []string{"docker.cli", "docker.context", "docker.context"}
	got := keyedGuardError("docker", keys, errors.New(`docker[1] = "x" bad; docker[2] too; docker[9] is past; other[0] stays`))
	want := `docker.context = "x" bad; docker.context too; docker[9] is past; other[0] stays`
	if got.Error() != want {
		t.Errorf("keyedGuardError =\n  %q\nwant\n  %q", got, want)
	}

	got = keyedGuardError("a.b", []string{"x.key"}, errors.New("a.b[0] and aXb[0]"))
	if got.Error() != "x.key and aXb[0]" {
		t.Errorf("keyedGuardError = %q, want only the literal field rewritten", got)
	}

	field := "replication.sites[1].via.kubernetes"
	got = keyedGuardError(field, []string{field + ".cli"}, errors.New(field+"[0] is bad"))
	if got.Error() != field+".cli is bad" {
		t.Errorf("keyedGuardError = %q, want the site's own key", got)
	}
}

// --- every command line the guard covers ---------------------------------------

// TestValidateExecCommandsPerPlatform: the guard covers the cluster command on every
// platform (a replication passSecret is read with it whatever platform the broker runs
// on), the runtime and compose commands on a container platform, and each site that
// reaches its mate over kubernetes. A key of another platform's runtime is not guarded.
func TestValidateExecCommandsPerPlatform(t *testing.T) {
	site := func(v ReplVia) func(*Config) {
		return func(c *Config) { c.Replication.Sites = []ReplSite{{VirtualRouterName: "v:dr", Via: v}} }
	}
	cases := []struct {
		name  string
		p     Platform
		setup func(*Config)
		want  string
	}{
		{"k8s: a bad kubernetes.cli", K8s, func(c *Config) { c.K8s.CLI = "curl" }, "kubernetes.cli"},
		{"k8s: docker.cli is not this platform's", K8s, func(c *Config) { c.Docker.CLI = "curl" }, ""},
		{"docker: a bad kubernetes key is still guarded", Docker, func(c *Config) { c.K8s.ContextFile = "/a b" },
			"kubernetes.contextFile"},
		{"docker: a bad docker.cli", Docker, func(c *Config) { c.Docker.CLI = "curl" }, "docker.cli"},
		{"docker: a bad docker.context", Docker, func(c *Config) { c.Docker.Context = "a\nb" }, "docker.context"},
		{"docker: standalone compose", Docker, func(c *Config) { c.Docker.Compose = "standalone" }, ""},
		{"podman: a bad kubernetes key is still guarded", Podman, func(c *Config) { c.K8s.CLI = "curl" },
			"kubernetes.cli"},
		{"podman: docker keys are not this platform's", Podman, func(c *Config) { c.Docker.CLI = "curl" }, ""},
		{"podman: nothing set", Podman, func(c *Config) {}, ""},
		{"a site's bad cli on k8s", K8s, site(ReplVia{Kubernetes: &ReplViaKube{CLI: "curl"}}),
			"replication.sites[0].via.kubernetes.cli"},
		{"a site's bad cli on docker", Docker, site(ReplVia{Kubernetes: &ReplViaKube{CLI: "curl"}}),
			"replication.sites[0].via.kubernetes.cli"},
		{"a site's bad cli on podman", Podman, site(ReplVia{Kubernetes: &ReplViaKube{CLI: "curl"}}),
			"replication.sites[0].via.kubernetes.cli"},
		{"a site reached over semp has no command line", K8s, site(ReplVia{SEMP: &ReplViaSEMP{Host: "mate"}}), ""},
		{"a site with no via has no command line", K8s, site(ReplVia{}), ""},
		{"a good site", K8s, site(ReplVia{Kubernetes: &ReplViaKube{CLI: "oc", ContextFile: "/k/dr", Context: "dr"}}), ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := &Config{}
			tc.setup(c)
			err := c.validateExecCommands(tc.p)
			if tc.want == "" {
				if err != nil {
					t.Errorf("validateExecCommands(%s) = %v, want accepted", tc.p, err)
				}
				return
			}
			if err == nil {
				t.Fatalf("validateExecCommands(%s) accepted a refused key", tc.p)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error = %v, want it to name %q", err, tc.want)
			}
		})
	}
}

// TestSiteCommandSelectsBySiteName covers SiteCommand's three outcomes beside the guarded
// one: the command line built from the site's own keys, a name no site carries, and a site
// that is not reached over kubernetes (it says which mechanism it does declare). The site
// in a refusal is named by its position in replication.sites, which a file with a missing
// virtualRouterName still has.
func TestSiteCommandSelectsBySiteName(t *testing.T) {
	c := &Config{}
	c.Replication.Sites = []ReplSite{
		{VirtualRouterName: "v:a", Via: ReplVia{Kubernetes: &ReplViaKube{CLI: "oc", ContextFile: `C:\k\dr`, Context: "dr"}}},
		{VirtualRouterName: "v:b", Via: ReplVia{SEMP: &ReplViaSEMP{Host: "mate"}}},
		{VirtualRouterName: "v:c"},
		{VirtualRouterName: "v:d", Via: ReplVia{Kubernetes: &ReplViaKube{CLI: "curl"}}},
	}

	got, err := c.SiteCommand("v:a")
	if err != nil {
		t.Fatalf("SiteCommand(v:a) = %v", err)
	}
	argvIs(t, got, "oc", "--kubeconfig", "C:/k/dr", "--context", "dr")

	for _, tc := range []struct{ name, want string }{
		{"v:b", `"v:b" is not reached over kubernetes: it declares via.semp`},
		{"v:c", `"v:c" is not reached over kubernetes: it declares no via block at all`},
		{"v:none", `replication.sites declares no site with virtualRouterName "v:none"`},
		{"v:d", "replication.sites[3].via.kubernetes.cli"},
	} {
		_, err := c.SiteCommand(tc.name)
		if err == nil {
			t.Errorf("SiteCommand(%q) = nil, want an error", tc.name)
			continue
		}
		if !strings.Contains(err.Error(), tc.want) {
			t.Errorf("SiteCommand(%q) error = %v\n  want it to contain %q", tc.name, err, tc.want)
		}
	}
}

// --- the compose derivation ---------------------------------------------------

// TestComposeCommandDerivation: docker.compose defaults to the runtime's own `compose`
// subcommand, carrying docker.context between the two, and standalone is the one word
// docker-compose. ComposeCommand owns that derivation so what Validate approved and what
// Manager.compose runs are the same expression.
func TestComposeCommandDerivation(t *testing.T) {
	c := &Config{}
	got, err := c.ComposeCommand()
	if err != nil {
		t.Fatalf("ComposeCommand = %v", err)
	}
	argvIs(t, got, "docker", "compose")

	c.Docker.Context = "prod"
	got, err = c.ComposeCommand()
	if err != nil {
		t.Fatalf("ComposeCommand with a context = %v", err)
	}
	argvIs(t, got, "docker", "--context", "prod", "compose")

	c.Docker.Compose = "standalone"
	got, err = c.ComposeCommand()
	if err != nil {
		t.Fatalf("ComposeCommand standalone = %v", err)
	}
	argvIs(t, got, "docker-compose")

	// Defaults leave the derivation as it was.
	d := &Config{}
	d.ApplyDefaults(Docker)
	derived, err := d.ComposeCommand()
	if err != nil {
		t.Fatalf("ComposeCommand after defaults = %v", err)
	}
	argvIs(t, derived, "docker", "compose")
}

// TestComposeDerivationInheritsRejection: an unapproved docker program or a bad context
// cannot become an approved compose command by way of the derivation, and the refusal
// names the docker key. The standalone form reads neither, so it stays usable.
func TestComposeDerivationInheritsRejection(t *testing.T) {
	c := &Config{}
	c.Docker.CLI = "curl"
	if _, err := c.ComposeCommand(); err == nil || !strings.Contains(err.Error(), "docker.cli") {
		t.Errorf("a compose command derived from an unlisted program = %v, want a refusal naming docker.cli", err)
	}

	d := &Config{}
	d.Docker.Context = "a\nb"
	if _, err := d.ComposeCommand(); err == nil || !strings.Contains(err.Error(), "docker.context") {
		t.Errorf("a compose command derived from a bad context = %v, want a refusal naming docker.context", err)
	}

	c.Docker.Compose = "standalone"
	got, err := c.ComposeCommand()
	if err != nil {
		t.Fatalf("standalone compose = %v, want docker-compose whatever docker.cli holds", err)
	}
	argvIs(t, got, "docker-compose")
}

// --- the schema cannot reach the hatch ----------------------------------------

// TestAllowCommandIsNotASchemaKey is the structural half of "the config author has
// no say": strict decoding (KnownFields) means any key attempting to name the
// escape hatch is a load error, not a silently ignored one. The field backing it is
// unexported, so yaml.v3 could not write it even without strict mode.
func TestAllowCommandIsNotASchemaKey(t *testing.T) {
	for _, key := range []string{"allowCommand", "allow-command", "allowCommands", "approvals"} {
		doc := "redundancy:\n  enabled: false\n" + key + ": [lima]\n"
		var c Config
		if err := decodeStrict(doc, &c); err == nil {
			t.Errorf("an env file key %q was accepted; the allowlist must not be settable from config", key)
		}
		if err := execguard.Check(runtimeRules(Podman), Command{"lima", "podman"}, c.approvals); err == nil {
			t.Errorf("an env file key %q reached the allowlist: `lima podman` was accepted", key)
		}
	}
}

// --- home-directory expansion reaches the guard --------------------------------

// TestExpandedContextFileReachesTheGuard: kubernetes.contextFile and a site's
// via.kubernetes.contextFile are path keys, expanded by expandHomePaths before the guard
// runs. The two halves are one feature: expansion has to produce something the guard
// accepts, which is what makes `contextFile: ~/solace/kubecontext` work end to end, and a
// '~' that was never expanded is refused by the guard naming the key. An 8.3 short name
// (an embedded tilde) and a backslash path both reach the command line.
func TestExpandedContextFileReachesTheGuard(t *testing.T) {
	const home = "/home/op"
	build := func(contextFile string) *Config {
		c := &Config{homeDir: func() (string, error) { return home, nil }}
		c.K8s.ContextFile = contextFile
		c.Replication.Sites = []ReplSite{{
			VirtualRouterName: "v:dr",
			Via:               ReplVia{Kubernetes: &ReplViaKube{ContextFile: contextFile}},
		}}
		return c
	}

	c := build("~/solace/kubecontext")
	if _, err := c.ClusterCommand(); err == nil || !strings.Contains(err.Error(), "kubernetes.contextFile") {
		t.Errorf("an unexpanded '~' reached the guard = %v, want a refusal naming kubernetes.contextFile", err)
	}
	if _, err := c.SiteCommand("v:dr"); err == nil ||
		!strings.Contains(err.Error(), "replication.sites[0].via.kubernetes.contextFile") {
		t.Errorf("an unexpanded '~' in a site reached the guard = %v, want a refusal naming the site's key", err)
	}

	if err := c.expandHomePaths(); err != nil {
		t.Fatalf("expandHomePaths = %v", err)
	}
	got, err := c.ClusterCommand()
	if err != nil {
		t.Fatalf("ClusterCommand after expansion = %v, want accepted", err)
	}
	argvIs(t, got, "kubectl", "--kubeconfig", home+"/solace/kubecontext")
	got, err = c.SiteCommand("v:dr")
	if err != nil {
		t.Fatalf("SiteCommand after expansion = %v, want accepted", err)
	}
	argvIs(t, got, "kubectl", "--kubeconfig", home+"/solace/kubecontext")

	const short = `C:\Users\RUNNER~1\.kube\config`
	s := build(short)
	if err := s.expandHomePaths(); err != nil {
		t.Fatalf("expandHomePaths = %v, want an 8.3 short name left alone", err)
	}
	got, err = s.ClusterCommand()
	if err != nil {
		t.Fatalf("ClusterCommand with an 8.3 short name = %v, want accepted", err)
	}
	argvIs(t, got, "kubectl", "--kubeconfig", "C:/Users/RUNNER~1/.kube/config")
}
