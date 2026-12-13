package config

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hafio/go-deploy-utility/execguard"
)

// TestHostPathCharsetIsDerivedFromTheTokenCharset is the reason hostPathUnsafe is
// built by strings.Map rather than typed out: two hand-written charsets drift, and
// the drift is invisible until an operator hits the one character that is in one
// list and not the other. This asserts the relationship, not the contents -- adding
// a character to execguard.UnsafeChars must widen the path set too, automatically.
func TestHostPathCharsetIsDerivedFromTheTokenCharset(t *testing.T) {
	for _, r := range hostPathAdmits {
		if strings.ContainsRune(hostPathUnsafe, r) {
			t.Errorf("hostPathUnsafe must not contain %q: a host path is not argv, and this character is "+
				"legitimate in one (Windows separator, 8.3 short name)", string(r))
		}
		// Each admitted character must actually be in the set it is removed FROM,
		// or the removal is decoration. A colon belongs in neither list: the token
		// charset never refused one, so "admitting" it here would assert nothing.
		if !strings.ContainsRune(execguard.UnsafeChars, r) {
			t.Errorf("hostPathAdmits lists %q, but execguard.UnsafeChars does not refuse it, so removing it is a "+
				"no-op that makes the derivation look stricter than it is", string(r))
		}
	}
	// Everything the token charset refuses and the path charset is not explicitly
	// forgiven must still be refused. This is the half that catches a new character
	// added to execguard.UnsafeChars alone.
	for _, r := range execguard.UnsafeChars {
		if strings.ContainsRune(hostPathAdmits, r) {
			continue
		}
		if !strings.ContainsRune(hostPathUnsafe, r) {
			t.Errorf("execguard.UnsafeChars contains %q but hostPathUnsafe does not, and it is not one of the "+
				"deliberately admitted characters: the two sets have drifted", string(r))
		}
	}
	if len(hostPathUnsafe) != len(execguard.UnsafeChars)-len(hostPathAdmits) {
		t.Errorf("hostPathUnsafe has %d characters, want %d (the token set minus exactly %q)",
			len(hostPathUnsafe), len(execguard.UnsafeChars)-len(hostPathAdmits), hostPathAdmits)
	}
	// A colon passes both gates, and that is deliberate rather than an oversight:
	// it is legitimate in a command token (`--server=https://host:6443`) and in a
	// Windows path (`C:\certs`). What a colon does to a mount LINE is a rendering
	// problem, handled where the line is written, not here.
	if strings.ContainsRune(hostPathUnsafe, ':') || strings.ContainsRune(execguard.UnsafeChars, ':') {
		t.Error("neither charset should refuse ':': it is legitimate in a flag value and in a Windows path")
	}
	// The dollar sign is the one worth naming individually: compose interpolates it
	// across the whole document, including a volume source.
	if !strings.ContainsRune(hostPathUnsafe, '$') {
		t.Error("hostPathUnsafe must refuse '$': compose interpolates it in a volume source")
	}
}

// TestCheckHostPathAccepts covers the shapes an operator legitimately writes,
// including the two Windows forms that a command token may not carry and an
// EMBEDDED tilde. A LEADING one is not here: it belongs to
// TestCheckHostPathRejects, because expandHomePaths runs over every host-path key
// BEFORE Validate reaches this gate, so a `~` still arriving is a wiring failure
// rather than a shape an operator writes (hostpath.go states the argument).
func TestCheckHostPathAccepts(t *testing.T) {
	for _, p := range []string{
		"",                        // empty is a per-field question, not this one
		"certs/tls.crt",           // relative, the common case
		"/opt/solace/data",        // absolute posix
		`C:\certs\tls.crt`,        // absolute windows, backslash and colon
		"C:/certs/tls.crt",        // absolute windows, forward slashes
		`C:\Users\RUNNER~1\certs`, // 8.3 short name: tilde, not leading
		"../shared/certs/tls.crt", // above the env file
		"diag-configs",            // a bare directory name
		"a.b_c-d/e.pem",           // punctuation a name grammar would refuse
	} {
		if err := CheckHostPath("tls.cert", p); err != nil {
			t.Errorf("CheckHostPath(%q) = %v, want accepted", p, err)
		}
	}
}

// TestCheckHostPathRejects covers each refusal with its own reason, so a message
// that stops naming the cause fails here rather than confusing an operator.
func TestCheckHostPathRejects(t *testing.T) {
	cases := []struct {
		path string
		want string // substring the message must carry
	}{
		{"certs/$HOME/tls.crt", "compose file or quadlet unit"},
		{"certs/tls$.crt", "compose file or quadlet unit"},
		{"certs/a;b.crt", "compose file or quadlet unit"},
		{"certs/a|b.crt", "compose file or quadlet unit"},
		{"certs/a*.crt", "compose file or quadlet unit"},
		{"certs/`cmd`.crt", "compose file or quadlet unit"},
		{"my certs/tls.crt", "source:target:options"},
		// U+00A0, a non-breaking space: unicode.IsSpace, but NOT a control
		// character (execguard.IsControl is C0, DEL and C1 less NEL) and not a Cf formatting character. It is the case that proves
		// the whitespace branch handles more than the ASCII space. Written as an
		// escape so this source file stays plain ASCII.
		{"certs/\u00a0tls.crt", "source:target:options"},
		// A tab is caught one branch earlier, as a control character, because
		// execguard.IsControl covers C0. Pinned so the branch order is deliberate.
		{"certs/tls\t.crt", "control character"},
		{"certs/tls\n.crt", "control character"},
		// C1 is a control character too: U+009B is a CSI to a terminal that honours
		// C1, so a path carrying one could rewrite the log line it is printed in.
		{"certs/tls\u009b.crt", "control character"},
		// An invisible formatting character (execguard.IsInvisible) is not a control
		// character, so it has its own refusal: a review cannot see it in the path.
		{"certs/tls​.crt", "invisible formatting character"},
		{"certs/‮tls.crt", "invisible formatting character"},
		// Every LEADING-tilde shape, and the message is the whole point: this is
		// the fail-closed half of the expansion feature, not a rejection of the
		// syntax an operator writes. expandHomePaths has already run by the time
		// Validate reaches here, so one arriving means the field is missing from
		// its list or the Config never came from a file -- which is what the
		// message has to say, rather than "a tilde is not allowed in a path".
		{"~", "not loaded from a file"},
		{"~/certs/tls.crt", "not loaded from a file"},
		{`~\certs\tls.crt`, "not loaded from a file"},
		// The unsupported ~user form is refused BY NAME at expand time
		// (TestExpandHomePathsTildeForms); reaching this gate it is just another leading tilde.
		{"~bob/certs", "not loaded from a file"},
		// A raw byte that is not UTF-8 would reach compose.Quote as a volume entry
		// and come out as a different code point; refused first, before the rune checks
		// see U+FFFD in its place.
		{"certs/tls\xff.crt", "not valid UTF-8"},
	}
	for _, tc := range cases {
		err := CheckHostPath("tls.cert", tc.path)
		if err == nil {
			t.Errorf("CheckHostPath(%q) = nil, want refused", tc.path)
			continue
		}
		if !strings.Contains(err.Error(), tc.want) {
			t.Errorf("CheckHostPath(%q) error %q must explain the refusal (want substring %q)",
				tc.path, err, tc.want)
		}
		if !strings.Contains(err.Error(), "tls.cert") {
			t.Errorf("CheckHostPath(%q) error %q must name the field", tc.path, err)
		}
	}
}

// expandOne runs expandHomePaths over a config holding only tls.cert = in, with home as the
// home-directory seam, so no case depends on the environment the test happens to run in.
func expandOne(in string, home func() (string, error)) (string, error) {
	c := &Config{homeDir: home}
	c.TLS.Cert = in
	err := c.expandHomePaths()
	return c.TLS.Cert, err
}

// TestExpandHomePathsTildeForms covers the forms of a leading tilde that tilde.Expand
// answers through expandHomePaths, and the three refusals: another user's home, a home
// directory that cannot be resolved, and one that holds whitespace or nothing. A refusal
// names the key and never the path, which may be a secret pasted into the wrong key.
func TestExpandHomePathsTildeForms(t *testing.T) {
	home := func() (string, error) { return "/home/op", nil }

	accept := []struct{ in, want string }{
		{"", ""},
		{"certs/tls.crt", "certs/tls.crt"}, // no leading tilde: untouched
		{"~", "/home/op"},                  // bare tilde
		{"~/certs/tls.crt", "/home/op/certs/tls.crt"},
		// The backslash form, normalised to forward slashes -- and this row asserts
		// the SAME answer on both operating systems, which is the whole point of it.
		// The env file is authored on one OS and run on the other routinely, so one
		// answer is the requirement.
		{`~\certs\tls.crt`, "/home/op/certs/tls.crt"},
		// An embedded tilde -- an 8.3 short name -- is not a LEADING one and must
		// survive completely untouched, backslashes included.
		{`C:\Users\RUNNER~1\AppData\Local\Temp`, `C:\Users\RUNNER~1\AppData\Local\Temp`},
	}
	for _, tc := range accept {
		got, err := expandOne(tc.in, home)
		if err != nil {
			t.Errorf("expandOne(%q) = %v, want accepted", tc.in, err)
			continue
		}
		if got != tc.want {
			t.Errorf("expandOne(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}

	t.Run("a value with no leading tilde never asks for the home directory", func(t *testing.T) {
		asked := func() (string, error) {
			t.Error("the home directory was asked for a value with no leading tilde")
			return "", nil
		}
		if _, err := expandOne("certs/tls.crt", asked); err != nil {
			t.Errorf("expandOne = %v, want accepted", err)
		}
	})

	t.Run("another user's home is refused, not guessed at", func(t *testing.T) {
		_, err := expandOne("~bob/certs", home)
		if err == nil {
			t.Fatal("~bob/certs must be refused: this tool has no notion of another account's home")
		}
		for _, want := range []string{"tls.cert", "another account's home"} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("error %q must contain %q", err, want)
			}
		}
		if strings.Contains(err.Error(), "bob") {
			t.Errorf("error %q must not show the path", err)
		}
	})

	t.Run("an unresolvable home directory is an error", func(t *testing.T) {
		broken := func() (string, error) { return "", fmt.Errorf("no HOME set") }
		_, err := expandOne("~/secret-dir", broken)
		if err == nil {
			t.Fatal("an unresolvable home directory must fail rather than silently keep the literal ~")
		}
		for _, want := range []string{"tls.cert", "no HOME set"} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("error %q must contain %q", err, want)
			}
		}
		if strings.Contains(err.Error(), "secret-dir") {
			t.Errorf("error %q must not show the path", err)
		}
	})

	t.Run("an empty home directory is refused", func(t *testing.T) {
		empty := func() (string, error) { return "  ", nil }
		_, err := expandOne("~/certs", empty)
		if err == nil || !strings.Contains(err.Error(), "is empty") {
			t.Errorf("expandOne with an empty home = %v, want the empty-home refusal", err)
		}
	})

	t.Run("a home directory containing whitespace is refused", func(t *testing.T) {
		// The real-world case: a Windows home like C:\Users\John Smith. The expanded
		// value would reach a compose/quadlet mount line this tool cannot delimit.
		spaced := func() (string, error) { return `C:\Users\John Smith`, nil }
		_, err := expandOne("~/secret-dir", spaced)
		if err == nil {
			t.Fatal("an expanded value containing whitespace must be refused")
		}
		for _, want := range []string{"tls.cert", "whitespace"} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("error %q must contain %q", err, want)
			}
		}
		if strings.Contains(err.Error(), "secret-dir") {
			t.Errorf("error %q must not show the path", err)
		}
	})
}

// TestIsAbsHostPath asks the question for both operating systems at once, which is
// the point: filepath.IsAbs alone answers only for the machine running the test, so
// the same env file would be judged differently depending on where it was loaded.
func TestIsAbsHostPath(t *testing.T) {
	for _, p := range []string{
		"/opt/solace/data",
		`\\server\share\certs`,
		`C:\certs`,
		"C:/certs",
		"c:/certs",
		"Z:/data",
	} {
		if !IsAbsHostPath(p) {
			t.Errorf("IsAbsHostPath(%q) = false, want true regardless of host OS", p)
		}
	}
	for _, p := range []string{
		"",
		"certs/tls.crt",
		"certs",
		"../certs",
		"./certs",
		"1:/certs", // not a drive letter
	} {
		if IsAbsHostPath(p) {
			t.Errorf("IsAbsHostPath(%q) = true, want false", p)
		}
	}
}

// TestSafeDataDir: the data directory remove --delete-data empties with find is an
// absolute path below the file system root however that is spelled, and takes a Windows
// form -- a drive letter with its separator, a leading '\' -- only on Windows. Both
// answers are asked on every OS through safeDataDir.
func TestSafeDataDir(t *testing.T) {
	for _, tc := range []struct {
		dir            string
		linux, windows bool
	}{
		{"/opt/solace/data", true, true},
		{"/srv/a/../data", true, true},
		{"/", false, false},
		{"//", false, false},
		{"/opt/..", false, false},
		{"/./", false, false},
		{"", false, false},
		{"data/solace", false, false},
		{"-delete", false, false},
		{"a:x", false, false},
		{"C:", false, false},
		{"C:/", false, false},
		{`C:\`, false, false},
		{`\`, false, false},
		{`C:\solace\data`, false, true},
		{"C:/solace/data", false, true},
		{`\opt\data`, false, true},
		{`\\server\share\data`, false, true},
	} {
		if got := safeDataDir(tc.dir, false); got != tc.linux {
			t.Errorf("safeDataDir(%q) off Windows = %v, want %v", tc.dir, got, tc.linux)
		}
		if got := safeDataDir(tc.dir, true); got != tc.windows {
			t.Errorf("safeDataDir(%q) on Windows = %v, want %v", tc.dir, got, tc.windows)
		}
	}
	if SafeDataDir("/") || !SafeDataDir("/opt/solace/data") {
		t.Error("SafeDataDir must refuse / and accept /opt/solace/data on every OS")
	}
}

// TestBaseNameSplitsOnBothSeparators is the cross-platform agreement test. The
// value it returns becomes an in-broker filename and a Secret data key, so two
// answers for one env file name two different objects rather than differing
// cosmetically.
func TestBaseNameSplitsOnBothSeparators(t *testing.T) {
	cases := map[string]string{
		"certs/tls.crt":       "tls.crt",
		`certs\tls.crt`:       "tls.crt",
		`C:\certs\tls.crt`:    "tls.crt",
		"/opt/certs/ca.pem":   "ca.pem",
		"tls.crt":             "tls.crt",
		"":                    "",
		`mixed/sep\file.p12`:  "file.p12",
		`trailing/backslash\`: "",
	}
	for in, want := range cases {
		if got := BaseName(in); got != want {
			t.Errorf("BaseName(%q) = %q, want %q", in, got, want)
		}
	}
}

// TestHasPathSeparator pins the name-or-path question a CLI/shell script argument
// rests on (resolveScriptPath, behind opK8sExecCLI/opCtrExecCLI and their
// shell-script siblings): a bare name resolves under broker.cliScriptsDir, and a
// separator of either kind marks a path, which those commands refuse.
func TestHasPathSeparator(t *testing.T) {
	for _, p := range []string{"a/b", `a\b`, "/abs", `C:\x`, "./x"} {
		if !HasPathSeparator(p) {
			t.Errorf("HasPathSeparator(%q) = false, want true", p)
		}
	}
	for _, p := range []string{"setup.cli", "", "name.with.dots", "name-with-dashes"} {
		if HasPathSeparator(p) {
			t.Errorf("HasPathSeparator(%q) = true, want false", p)
		}
	}
}

// TestValidateHostPathsChecksEveryPlatformsFields walks each platform and asserts
// the gate actually fires for every field it is supposed to cover. (kubernetes.contextFile
// is gated by the module's own check, TestKubernetesContextFileIsGated.) It uses a
// character the path charset refuses ('$') so a failure can only come from
// CheckHostPath, and it sets one field at a time so a message naming the wrong
// field is caught rather than being masked by a neighbour.
func TestValidateHostPathsChecksEveryPlatformsFields(t *testing.T) {
	// field name -> the setter that puts a bad value on that field.
	perPlatform := map[Platform]map[string]func(*Config){
		K8s: {
			"tls.cert":                     func(c *Config) { c.TLS.Cert = "certs/$bad.crt" },
			"tls.certKey":                  func(c *Config) { c.TLS.CertKey = "certs/$bad.key" },
			"tls.cas[0]":                   func(c *Config) { c.TLS.CAs = []string{"certs/$bad.pem"} },
			"broker.cliScriptsDir":         func(c *Config) { c.Broker.CLIScriptsDir = "cli$x" },
			"broker.hostDiagnosticDir":     func(c *Config) { c.Broker.HostDiagnosticDir = "diag$x" },
			"broker.domainCerts.dirs[0]":   func(c *Config) { c.Broker.DomainCerts.Dirs = []CertDir{{Path: "certs$x"}} },
			"broker.domainCerts.files[ca]": func(c *Config) { c.Broker.DomainCerts.Files = map[string]string{"ca": "certs$x.pem"} },
		},
		Docker: {
			"docker.dataDir": func(c *Config) { c.Docker.DataDir = "/opt/sol$ace" },
		},
		Podman: {
			"podman.dataDir": func(c *Config) { c.Podman.DataDir = "/opt/sol$ace" },
		},
	}
	for p, fields := range perPlatform {
		for name, set := range fields {
			c := guardConfig(p)
			set(c)
			err := c.validateHostPaths(p)
			if err == nil {
				t.Errorf("%s: validateHostPaths accepted a '$' in %s, so that field is not gated", p, name)
				continue
			}
			if !strings.Contains(err.Error(), name) {
				t.Errorf("%s: validateHostPaths error %q must name the field %s", p, err, name)
			}
		}
	}
}

// TestValidateHostPathsMatchesTheRebaseList is the drift test between the two
// halves of the host-path story: a field that is rebased must also be gated. The
// reverse is allowed and deliberate -- <platform>.dataDir is gated but never
// rebased, because it is required absolute instead.
func TestValidateHostPathsMatchesTheRebaseList(t *testing.T) {
	for _, p := range Platforms() {
		// Every rebased field, given a value the gate refuses, must make
		// validateHostPaths fail. If a field gains a rebase without a gate entry,
		// the bad value survives into an artifact instead.
		c := guardConfig(p)
		c.baseDir = "" // isolate: this test is about the gate, not the join
		rebased := map[string]func(*Config){
			"tls.cert":                     func(c *Config) { c.TLS.Cert = "a/$b" },
			"tls.certKey":                  func(c *Config) { c.TLS.CertKey = "a/$b" },
			"tls.cas[0]":                   func(c *Config) { c.TLS.CAs = []string{"a/$b"} },
			"broker.cliScriptsDir":         func(c *Config) { c.Broker.CLIScriptsDir = "a/$b" },
			"broker.hostDiagnosticDir":     func(c *Config) { c.Broker.HostDiagnosticDir = "a/$b" },
			"broker.domainCerts.dirs[0]":   func(c *Config) { c.Broker.DomainCerts.Dirs = []CertDir{{Path: "a/$b"}} },
			"broker.domainCerts.files[ca]": func(c *Config) { c.Broker.DomainCerts.Files = map[string]string{"ca": "a/$b"} },
		}
		for name, set := range rebased {
			fresh := guardConfig(p)
			set(fresh)
			if err := fresh.validateHostPaths(p); err == nil {
				t.Errorf("%s: %s is rebased by rebaseHostPaths but not gated by validateHostPaths, so a "+
					"refused character would reach an artifact", p, name)
			}
		}
	}
}

// TestRebaseResolvesAgainstTheEnvFileDirectory covers the join itself: relative
// values move, absolute ones do not, and an empty value stays empty rather than
// becoming the base directory.
func TestRebaseResolvesAgainstTheEnvFileDirectory(t *testing.T) {
	c := guardConfig(Docker)
	c.baseDir = filepath.FromSlash("/srv/solace/env")
	c.TLS.Cert = "certs/tls.crt"
	c.TLS.CertKey = filepath.FromSlash("/abs/tls.key") // already absolute
	c.TLS.CAs = []string{"certs/ca.pem", filepath.FromSlash("/abs/ca2.pem")}
	c.Broker.HostDiagnosticDir = "diag-configs"
	// The script commands read ONLY from here, so where a relative value lands is the
	// whole rule for which file they run.
	c.Broker.CLIScriptsDir = "cli"
	c.Broker.DomainCerts.Dirs = []CertDir{{Path: "prod-cas"}, {Path: filepath.FromSlash("/abs/partner-cas")}}
	c.Broker.DomainCerts.Files = map[string]string{"my-ca": "certs/my-ca.pem"}

	c.rebaseHostPaths()

	want := map[string]string{
		"tls.cert":                   filepath.Join("/srv/solace/env", "certs/tls.crt"),
		"tls.certKey":                filepath.FromSlash("/abs/tls.key"),
		"tls.cas[0]":                 filepath.Join("/srv/solace/env", "certs/ca.pem"),
		"tls.cas[1]":                 filepath.FromSlash("/abs/ca2.pem"),
		"broker.hostDiagnosticDir":   filepath.Join("/srv/solace/env", "diag-configs"),
		"broker.cliScriptsDir":       filepath.Join("/srv/solace/env", "cli"),
		"broker.domainCerts.dirs[0]": filepath.Join("/srv/solace/env", "prod-cas"),
		"broker.domainCerts.dirs[1]": filepath.FromSlash("/abs/partner-cas"),
		"broker.domainCerts.files":   filepath.Join("/srv/solace/env", "certs/my-ca.pem"),
	}
	got := map[string]string{
		"tls.cert":                   c.TLS.Cert,
		"tls.certKey":                c.TLS.CertKey,
		"tls.cas[0]":                 c.TLS.CAs[0],
		"tls.cas[1]":                 c.TLS.CAs[1],
		"broker.hostDiagnosticDir":   c.Broker.HostDiagnosticDir,
		"broker.cliScriptsDir":       c.Broker.CLIScriptsDir,
		"broker.domainCerts.dirs[0]": c.Broker.DomainCerts.Dirs[0].Path,
		"broker.domainCerts.dirs[1]": c.Broker.DomainCerts.Dirs[1].Path,
		"broker.domainCerts.files":   c.Broker.DomainCerts.Files["my-ca"],
	}
	for k, w := range want {
		if got[k] != w {
			t.Errorf("after rebase %s = %q, want %q", k, got[k], w)
		}
	}
}

// TestRebaseIsANoOpWithoutABaseDir is the property internal/convert and every
// hand-built Config depend on: ApplyDefaults and Validate are called directly, with
// no path to derive a base from, and those paths must behave exactly as before.
func TestRebaseIsANoOpWithoutABaseDir(t *testing.T) {
	c := guardConfig(Docker)
	c.baseDir = ""
	c.TLS.Cert = "certs/tls.crt"
	c.Broker.HostDiagnosticDir = "diag-configs"
	c.rebaseHostPaths()
	if c.TLS.Cert != "certs/tls.crt" || c.Broker.HostDiagnosticDir != "diag-configs" {
		t.Errorf("with no base dir the paths must be untouched, got tls.cert=%q hostDiagnosticDir=%q",
			c.TLS.Cert, c.Broker.HostDiagnosticDir)
	}
	if c.BaseDir() != "" {
		t.Errorf("BaseDir() = %q, want empty", c.BaseDir())
	}
}

// TestQuadletDirDataDirsAndContextFilesAreNotRebased pins the deliberate exclusions, each
// for its own reason: the unit must live where systemd scans, the data dir is what a
// recursive delete points at, and a kubeconfig file is read by the cluster CLI, which
// resolves a relative one against the working directory as it always has.
func TestQuadletDirDataDirsAndContextFilesAreNotRebased(t *testing.T) {
	c := guardConfig(Podman)
	c.baseDir = filepath.FromSlash("/srv/solace/env")
	c.Podman.QuadletDir = "relative/quadlet"
	c.Podman.DataDir = "relative/data"
	c.Docker.DataDir = "relative/docker-data"
	c.K8s.ContextFile = "relative/kubeconfig"
	c.Replication.Sites = []ReplSite{{
		VirtualRouterName: "v:dr",
		Via:               ReplVia{Kubernetes: &ReplViaKube{ContextFile: "relative/dr-kubeconfig"}},
	}}
	c.rebaseHostPaths()
	if c.Podman.QuadletDir != "relative/quadlet" {
		t.Errorf("podman quadlet directory must not be rebased, got %q: systemd only reads its own scan "+
			"directories, so resolving a relative value would invent a location it never reads", c.Podman.QuadletDir)
	}
	if c.Podman.DataDir != "relative/data" {
		t.Errorf("podman.dataDir must not be rebased, got %q: it is required absolute instead, because it "+
			"is the target of `remove broker --delete-data`", c.Podman.DataDir)
	}
	if c.Docker.DataDir != "relative/docker-data" {
		t.Errorf("docker.dataDir must not be rebased, got %q: it is required absolute instead", c.Docker.DataDir)
	}
	if c.K8s.ContextFile != "relative/kubeconfig" {
		t.Errorf("kubernetes.contextFile must not be rebased, got %q: the cluster CLI resolves it against "+
			"the working directory", c.K8s.ContextFile)
	}
	if got := c.Replication.Sites[0].Via.Kubernetes.ContextFile; got != "relative/dr-kubeconfig" {
		t.Errorf("a site's via.kubernetes.contextFile must not be rebased, got %q", got)
	}
}

// TestKubernetesContextFileIsGated: kubernetes.contextFile is a host path the module's own
// check holds to the path charset (a '$' would be read by compose and a quadlet unit), on
// the full check and on the light check every other command runs, naming the key.
func TestKubernetesContextFileIsGated(t *testing.T) {
	c := guardConfig(K8s)
	c.K8s.ContextFile = "kube/$config"
	for name, check := range map[string]func(*Config, Platform) error{
		"Validate":      (*Config).Validate,
		"ValidateLight": (*Config).ValidateLight,
	} {
		err := check(c, K8s)
		if err == nil {
			t.Errorf("%s accepted a '$' in kubernetes.contextFile", name)
			continue
		}
		if !strings.Contains(err.Error(), "kubernetes.contextFile") {
			t.Errorf("%s error %q must name the key", name, err)
		}
	}
}

// TestRetiredContainerPathKeysAreUnknown: the keys of the old container sub-block and the
// podman directories that are derived now are unknown keys, refused by their full path.
// podman.baseDir held nothing since the certificate rode podman's secret store, and
// podman.quadletDir follows from podman.rootful.
func TestRetiredContainerPathKeysAreUnknown(t *testing.T) {
	cases := []struct {
		name string
		doc  string
		want string
	}{
		{"podman.baseDir", "podman:\n  baseDir: /opt/solace\n", "the key podman.baseDir is not one this tool reads"},
		{"podman.quadletDir", "podman:\n  quadletDir: /etc/containers/systemd\n",
			"the key podman.quadletDir is not one this tool reads"},
		{"docker.container", "docker:\n  container:\n    dataDir: /opt/solace/data\n",
			"the key docker.container is not one this tool reads"},
		{"podman.container", "podman:\n  container:\n    name: solace\n",
			"the key podman.container is not one this tool reads"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := DecodeStrict([]byte(tc.doc))
			if err == nil {
				t.Fatalf("%s decoded; it is not a key of this schema", tc.name)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error = %v, want it to contain %q", err, tc.want)
			}
		})
	}
}

// TestDataDirMustBeAbsolute pins the one host path that is REQUIRED absolute rather
// than resolved, and the message has to explain both halves of why: it is a bind
// mount source (podman reads a bare one as a named volume) and it is what
// `remove broker --delete-data` empties.
func TestDataDirMustBeAbsolute(t *testing.T) {
	for _, p := range []Platform{Docker, Podman} {
		// The default is absolute, so an untouched fixture must pass.
		if err := guardConfig(p).Validate(p); err != nil {
			t.Errorf("%s: the default dataDir must satisfy the absolute rule: %v", p, err)
		}
		for _, bad := range []string{"data", "relative/data", "./data"} {
			c := guardConfig(p)
			if p == Docker {
				c.Docker.DataDir = bad
			} else {
				c.Podman.DataDir = bad
			}
			err := c.Validate(p)
			if err == nil {
				t.Errorf("%s: dataDir %q must be refused: a relative bind-mount source is a named volume to "+
					"podman, and it is the target of a recursive delete", p, bad)
				continue
			}
			if !strings.Contains(err.Error(), "dataDir") {
				t.Errorf("%s: dataDir %q error %q must name the field", p, bad, err)
			}
			if !strings.Contains(err.Error(), "--delete-data") {
				t.Errorf("%s: dataDir %q error %q must say what makes this dangerous, not just that it is "+
					"invalid -- the recursive delete is the reason it is a refusal and not a rebase", p, bad, err)
			}
		}
	}
}

// TestContainerDataDirsExpandATilde replaces TestContainerHostDirsExpandATilde, which also
// pinned podman.quadletDir and podman.baseDir: the first is derived from podman.rootful now
// (resolveQuadletDir) and the second is gone. <platform>.dataDir names a path on the machine
// running the TOOL -- this process creates, chowns and `rm -rf`s it through local
// subprocesses -- so it expands like every other path key.
//
// Two things are pinned per field, and the second is what forced load.go's ordering: the
// value expands, and the EXPANDED value then satisfies Validate's own absoluteness
// requirement. `dataDir: ~/solace/data` is not absolute by IsAbsHostPath, so a Validate that
// ran first refused it before anything could expand it.
func TestContainerDataDirsExpandATilde(t *testing.T) {
	const home = "/home/op"
	for _, tc := range []struct {
		field string
		p     Platform
		set   func(*Config)
		get   func(*Config) string
	}{
		{"podman.dataDir", Podman,
			func(c *Config) { c.Podman.DataDir = "~/solace/data" },
			func(c *Config) string { return c.Podman.DataDir }},
		{"docker.dataDir", Docker,
			func(c *Config) { c.Docker.DataDir = "~/solace/data" },
			func(c *Config) string { return c.Docker.DataDir }},
	} {
		t.Run(tc.field, func(t *testing.T) {
			c := guardConfig(tc.p)
			c.homeDir = func() (string, error) { return home, nil }
			tc.set(c)
			if err := c.expandHomePaths(); err != nil {
				t.Fatalf("%s: expandHomePaths: %v", tc.field, err)
			}
			got := tc.get(c)
			if strings.HasPrefix(got, "~") {
				t.Fatalf("%s = %q: the leading tilde survived, so this field is not in "+
					"expandHomePaths' list", tc.field, got)
			}
			if !strings.HasPrefix(got, home+"/") {
				t.Errorf("%s = %q, want it under %q", tc.field, got, home)
			}
			// The absoluteness interaction, stated as its own assertion rather than
			// left implicit in the Validate call below: this is the requirement the
			// unexpanded value could not meet.
			if !IsAbsHostPath(got) {
				t.Errorf("%s = %q must be absolute after expansion -- Validate requires it, and "+
					"an unexpanded '~/...' is not", tc.field, got)
			}
			if err := c.Validate(tc.p); err != nil {
				t.Errorf("%s: an expanded '~' must validate: %v", tc.field, err)
			}
		})
	}
	// And the fail-closed half, for these fields like every other: a Config that never
	// went through the expansion pass is refused by CheckHostPath ITSELF.
	c := guardConfig(Podman)
	c.Podman.DataDir = "~/solace/data"
	err := c.validateHostPaths(Podman)
	if err == nil {
		t.Fatal("an unexpanded leading '~' must still be refused, not left as a literal segment " +
			"for a quadlet Volume= line")
	}
	if !strings.Contains(err.Error(), "podman.dataDir") {
		t.Errorf("error %q must name the field", err)
	}
	if !strings.Contains(err.Error(), "not loaded from a file") {
		t.Errorf("error %q must say what a surviving '~' actually means (the Config did not "+
			"come through Load), not that the field is unexpandable", err)
	}
}

// TestDomainCertsDirsAreNotDefaulted replaces TestDomainCertsFolderIsDefaulted: the
// `folder` key it pinned defaulted to "certs", but its replacement, `dirs`,
// deliberately does NOT inherit that default. broker.configure domain-certs' own
// no-op ("no domain certificate authorities configured -- skipping") depends on
// dirs and files both being empty for a file that configures neither; defaulting
// dirs would turn that no-op into a hard failure -- an unreadable configured dir is
// an error -- for every deployment that has no ./certs directory beside its
// env file.
func TestDomainCertsDirsAreNotDefaulted(t *testing.T) {
	for _, p := range Platforms() {
		c := &Config{}
		c.ApplyDefaults(p)
		if len(c.Broker.DomainCerts.Dirs) != 0 {
			t.Errorf("%s: broker.domainCerts.dirs = %+v, want empty -- an unconfigured file must stay a no-op",
				p, c.Broker.DomainCerts.Dirs)
		}
		if len(c.Broker.DomainCerts.Files) != 0 {
			t.Errorf("%s: broker.domainCerts.files = %+v, want empty", p, c.Broker.DomainCerts.Files)
		}
	}
	// An explicit value still survives ApplyDefaults untouched.
	c := &Config{}
	c.Broker.DomainCerts.Dirs = []CertDir{{Path: "my-cas"}}
	c.ApplyDefaults(Docker)
	if len(c.Broker.DomainCerts.Dirs) != 1 || c.Broker.DomainCerts.Dirs[0].Path != "my-cas" {
		t.Errorf("an explicit dirs entry must not be overwritten, got %+v", c.Broker.DomainCerts.Dirs)
	}
}

// TestRetiredBrokerKeysAreUnknown pins the three broker keys an earlier release renamed
// (the three .runtime keys have their own pin, TestRetiredRuntimeKeysAreUnknown, in
// command_test.go): each is an unknown key now, named by its full path, with the page that
// lists the renames. The replacement key is not guessed at by this tool.
func TestRetiredBrokerKeysAreUnknown(t *testing.T) {
	cases := []struct {
		name string
		doc  string
		want string
	}{
		{"cliScriptsFolder", "broker:\n  cliScriptsFolder: cli\n",
			"the key broker.cliScriptsFolder is not one this tool reads"},
		{"diagDir", "broker:\n  diagDir: diag-configs\n", "the key broker.diagDir is not one this tool reads"},
		{"domainCerts.folder", "broker:\n  domainCerts:\n    folder: certs\n",
			"the key broker.domainCerts.folder is not one this tool reads"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := DecodeStrict([]byte(tc.doc))
			if err == nil {
				t.Fatal("the old key must be refused")
			}
			for _, want := range []string{tc.want, "docs/migration.md"} {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("error = %v, want it to contain %q", err, want)
				}
			}
		})
	}
}

// TestExpandHomePathsRunsBeforeRebaseAndDoesNotDependOnBaseDir is the regression
// pin for the whole feature: expandHomePaths must run so that a `~` value is
// already absolute by the time rebaseHostPaths sees it, and it must run even
// with baseDir == "" (the internal/convert / hand-built Config case), or the
// old bug -- a literal '~' segment joined onto the env file's directory --
// comes back.
func TestExpandHomePathsRunsBeforeRebaseAndDoesNotDependOnBaseDir(t *testing.T) {
	home := "/home/operator"
	for _, baseDir := range []string{"", filepath.FromSlash("/srv/solace/env")} {
		c := &Config{homeDir: func() (string, error) { return home, nil }}
		c.TLS.Cert = "~/certs/tls.crt"
		c.baseDir = baseDir

		if err := c.expandHomePaths(); err != nil {
			t.Fatalf("baseDir=%q: expandHomePaths: %v", baseDir, err)
		}
		c.rebaseHostPaths()

		want := "/home/operator/certs/tls.crt"
		if c.TLS.Cert != want {
			t.Errorf("baseDir=%q: tls.cert = %q, want %q", baseDir, c.TLS.Cert, want)
		}
		if strings.Contains(c.TLS.Cert, "~") {
			t.Errorf("baseDir=%q: tls.cert = %q still carries a literal '~'", baseDir, c.TLS.Cert)
		}
		if baseDir != "" && strings.Contains(c.TLS.Cert, baseDir) {
			t.Errorf("baseDir=%q: tls.cert = %q was joined onto baseDir; an expanded (absolute) "+
				"value must not be rebased", baseDir, c.TLS.Cert)
		}
	}
}

// TestContainerCertRequiresKey pins a deliberate TIGHTENING: an env file setting
// tls.cert without tls.certKey loads today and will stop loading on docker and
// podman.
//
// The reason it should stop is not tidiness. Until the server certificate moved onto
// a real delivery path, the container renderers mounted tls.cert ALONE and never
// read tls.certKey at all -- so a broker-owned TLS listener could only ever have
// worked if that single file already carried the key. Failing at load names the
// missing field; the previous behaviour produced a running broker whose TLS quietly
// did not work.
//
// Kubernetes now enforces the same pairing, for a different reason and from a different
// check -- see TestTLSCertAndKeyMustBeSetTogetherOnKubernetes. It used to be exempt only
// because applyK8sDefaults filled both fields together, so one could not arrive alone;
// that defaulting is gone.
func TestContainerCertRequiresKey(t *testing.T) {
	for _, p := range []Platform{Docker, Podman} {
		c := guardConfig(p)
		c.TLS.Cert = "certs/tls.crt" // no certKey
		err := c.Validate(p)
		if err == nil {
			t.Errorf("%s: tls.cert without tls.certKey must be refused: the container mounts ONE file "+
				"containing both halves", p)
			continue
		}
		if !strings.Contains(err.Error(), "tls.certKey") {
			t.Errorf("%s: error %q must name the missing field", p, err)
		}

		// And the reverse. Every container site keys on TLS.Cert alone -- the compose
		// secret, the quadlet Volume=, the configsync/matelink pairs -- so a lone certKey
		// used to pass validation and deploy a broker with TLS silently off: the same
		// failure this check exists to end, arrived at from the other side.
		rev := guardConfig(p)
		rev.TLS.CertKey = "certs/tls.key" // no cert
		err = rev.Validate(p)
		if err == nil {
			t.Errorf("%s: tls.certKey without tls.cert must be refused too, or TLS is silently off", p)
		} else if !strings.Contains(err.Error(), "tls.cert") {
			t.Errorf("%s: error %q must name the missing field", p, err)
		}

		// Both set is accepted.
		c2 := guardConfig(p)
		c2.TLS.Cert, c2.TLS.CertKey = "certs/tls.crt", "certs/tls.key"
		if err := c2.Validate(p); err != nil {
			t.Errorf("%s: both halves set must be accepted: %v", p, err)
		}

		// Neither set is accepted: TLS is optional, and a broker with no server
		// certificate is a legitimate deployment.
		if err := guardConfig(p).Validate(p); err != nil {
			t.Errorf("%s: no TLS at all must stay legal: %v", p, err)
		}
	}
}

// TestKubernetesNameIsBoundedByItsDerivedNames covers a name that passes on its own and
// still produces an object the cluster refuses.
//
// kubernetes.name is a DNS-1123 label, so 63 characters is legal for the name ITSELF.
// But the operator suffixes it into every object it creates, and Kubernetes copies a
// pod's name into the statefulset.kubernetes.io/pod-name label -- whose values stop at
// 63. So a 63-character name yields a 78-character pod name and a rejection naming a
// label the operator never wrote.
func TestKubernetesNameIsBoundedByItsDerivedNames(t *testing.T) {
	limit := maxDNSLabelLen - len(brokerPodSuffixShape)

	// Exactly at the limit is accepted.
	c := validK8sConfig()
	c.K8s.Name = strings.Repeat("a", limit)
	if err := c.Validate(K8s); err != nil {
		t.Errorf("a name of exactly %d characters must be accepted: %v", limit, err)
	}

	// One over is refused, and the message has to explain the derivation rather than
	// just asserting a number -- the operator did not choose the suffix.
	c2 := validK8sConfig()
	c2.K8s.Name = strings.Repeat("a", limit+1)
	err := c2.Validate(K8s)
	if err == nil {
		t.Fatalf("a name of %d characters must be refused: the derived pod name would exceed %d",
			limit+1, maxDNSLabelLen)
	}
	for _, want := range []string{"kubernetes.name", "pod name", "label"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q must mention %q so the cause is findable", err, want)
		}
	}

	// A 63-character name is a legal DNS-1123 label and must still be refused here,
	// which is the whole point: the label check alone was not enough.
	c3 := validK8sConfig()
	c3.K8s.Name = strings.Repeat("a", maxDNSLabelLen)
	if err := c3.Validate(K8s); err == nil {
		t.Error("a 63-character name passes the DNS-1123 label rule but must still be refused: its derived " +
			"pod name does not fit")
	}
}

// TestContainerNameIsADNSLabel replaces TestContainerNameMustBeAnEngineName: the module holds
// <platform>.name to the grammar of a name this tool gives a container -- a DNS label of 1 to
// 63 lower-case letters, digits and '-', starting and ending with a letter or digit -- and
// this tool keeps no grammar of its own. The earlier rule let upper case, '.' and '_' through
// and bounded nothing but the length; both engines refuse a leading '-', '.' or '_', and a
// leading dash reads as a flag on a command line.
func TestContainerNameIsADNSLabel(t *testing.T) {
	for _, p := range []Platform{Docker, Podman} {
		key := platformKey(p) + ".name"
		for _, bad := range []string{"-broker", ".broker", "_broker", "-", ".", "Solace", "sol.broker_1", "broker-"} {
			c := validContainerConfig(p, "false")
			setContainerName(c, p, bad)
			err := c.Validate(p)
			if err == nil {
				t.Errorf("%s: %s %q must be refused: it is not a DNS label, and a leading dash reads as a "+
					"flag on a command line", p, key, bad)
				continue
			}
			if !strings.Contains(err.Error(), key) {
				t.Errorf("%s: error %q must name the key %s", p, err, key)
			}
		}
		for _, good := range []string{"solace", "s", "0broker", "sol-broker-1", strings.Repeat("a", 63)} {
			c := validContainerConfig(p, "false")
			setContainerName(c, p, good)
			if err := c.Validate(p); err != nil {
				t.Errorf("%s: %s %q must be accepted: %v", p, key, good, err)
			}
		}
		// Bounded at 63: the name is the stem of every derived name.
		c := validContainerConfig(p, "false")
		setContainerName(c, p, strings.Repeat("a", 64))
		if err := c.Validate(p); err == nil {
			t.Errorf("%s: a %s longer than 63 characters must be refused: it is the stem of every "+
				"derived name", p, key)
		}
	}
}

// setContainerName writes <platform>.name into whichever platform block p names.
func setContainerName(c *Config, p Platform, name string) {
	if p == Podman {
		c.Podman.Name = name
		return
	}
	c.Docker.Name = name
}

// TestLoadExpandsATildeThroughTheWholePipeline is the WIRING test for the expansion pass, and
// it is the one that was missing: every other tilde test calls expandHomePaths directly, so
// deleting the call from Load left the whole suite green.
//
// That is a real gap rather than a stylistic one. The behaviour this feature replaced --
// CheckHostPath's outright refusal of a leading '~' -- was reached through Validate, whose
// wiring into Load is itself pinned. Swapping a refusal for an expansion without pinning
// the new path would have traded a tested behaviour for an untested one.
//
// It drives the REAL os.UserHomeDir rather than the injectable seam, because the seam is
// unexported and Load builds its own Config -- and because the seam is exactly what this
// test must not use: the thing under test is that Load calls the expansion at all.
// os.UserHomeDir reads HOME on unix and USERPROFILE on Windows, so both are set.
func TestLoadExpandsATildeThroughTheWholePipeline(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)

	path := writeTempYAML(t, `redundancy:
  enabled: "false"
image:
  name: solace/broker
  tag: latest
semp:
  adminPass: s3cret
broker:
  cliScriptsDir: ~/scripts
kubernetes:
  contextFile: ~/kc
  name: mybroker
  namespace: sol-ns
  storage:
    msgNodeSize: 30Gi
`)

	c, err := Load(path, K8s)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	// HasPrefix, not Contains: the question is whether the LEADING tilde survived, and
	// only a leading one was ever going to be expanded. Contains asked a different
	// question and got a false answer for it on a Windows GitHub runner, where the home
	// directory this test sets is a t.TempDir under `C:\Users\RUNNER~1\...` -- an 8.3
	// short name whose own tilde is embedded. The expansion had worked perfectly and the
	// assertion failed on the substring it introduced. That is the same leading-vs-
	// everywhere-else line tilde.Expand and CheckHostPath are both built around, so the
	// test has to draw it too.
	if strings.HasPrefix(c.Broker.CLIScriptsDir, "~") {
		t.Fatalf("broker.cliScriptsDir = %q: the leading tilde survived Load, so nothing expanded it",
			c.Broker.CLIScriptsDir)
	}
	// And it expanded to the HOME above rather than being rebased onto the env file's
	// own directory -- which is precisely what the refusal this replaced existed to
	// prevent, and what would happen again if expansion ran after the rebase.
	if !strings.HasPrefix(filepath.ToSlash(c.Broker.CLIScriptsDir), filepath.ToSlash(home)) {
		t.Errorf("broker.cliScriptsDir = %q, want it under the home directory %q -- a value "+
			"rebased onto the env file's directory instead is the original bug",
			c.Broker.CLIScriptsDir, home)
	}
	if !strings.HasSuffix(filepath.ToSlash(c.Broker.CLIScriptsDir), "/scripts") {
		t.Errorf("broker.cliScriptsDir = %q, want it to keep the path after the tilde",
			c.Broker.CLIScriptsDir)
	}
	// kubernetes.contextFile is the key an operator writes `~/solace/kubecontext` under,
	// loaded exactly as they load it. Two things have to hold at once and only a full Load
	// shows both -- the key expanded, and the command line the guard builds from it carries
	// the expanded path. tilde.Expand turns a Windows home's backslashes into '/', which
	// the guard's token charset accepts.
	kc := c.K8s.ContextFile
	if strings.HasPrefix(kc, "~") {
		t.Fatalf("kubernetes.contextFile = %q: the leading tilde survived Load, so expandHomePaths "+
			"does not cover it", kc)
	}
	if !strings.HasPrefix(kc, filepath.ToSlash(home)) {
		t.Errorf("kubernetes.contextFile = %q, want it under the home directory %q", kc, home)
	}
	if !strings.HasSuffix(kc, "/kc") {
		t.Errorf("kubernetes.contextFile = %q, want it to keep the path after the tilde", kc)
	}
	cmd, err := c.ClusterCommand()
	if err != nil {
		t.Fatalf("ClusterCommand after Load = %v", err)
	}
	if len(cmd) != 3 || cmd[1] != "--kubeconfig" || cmd[2] != kc {
		t.Errorf("ClusterCommand = %q, want kubectl --kubeconfig %s", cmd, kc)
	}
}

// TestExpandHomePathsCoversEveryFieldItClaims walks EVERY field expandHomePaths lists,
// which is the only way to catch the failure this pass is most likely to have.
//
// The risk is not a wrong expansion; it is a MISSING one. The function is a hand-written
// list of fields, so a field added to the schema later -- or one dropped from this list in
// a refactor -- simply never expands, and the value reaches the filesystem with a literal
// '~' in it. That surfaces as a missing file somewhere far from the env file, which is
// precisely the failure the refusal this feature replaced existed to prevent.
//
// Setting every field at once also pins the loops: the CA list, the replication sites, the
// certificate directory list and the files map are each iterated separately, and a loop that
// expanded only its first element would pass any test that set one value per field. A value
// that is not a path key (a context, a password) keeps its '~', which only a path key may
// have expanded.
func TestExpandHomePathsCoversEveryFieldItClaims(t *testing.T) {
	const home = "/home/op"
	c := &Config{homeDir: func() (string, error) { return home, nil }}
	c.TLS.Cert = "~/tls/cert.pem"
	c.TLS.CertKey = "~/tls/key.pem"
	c.TLS.CAs = []string{"~/tls/ca1.pem", "~/tls/ca2.pem"}
	c.Broker.CLIScriptsDir = "~/scripts"
	c.Broker.HostDiagnosticDir = "~/diag"
	// The two data directories. They are listed unconditionally by expandHomePaths -- not
	// per platform -- so they are set unconditionally here: a per-platform list there
	// would be a second enumeration of the schema, and a per-platform loop here would not
	// notice one appearing.
	c.Docker.DataDir = "~/solace/docker-data"
	c.Podman.DataDir = "~/solace/podman-data"
	c.K8s.ContextFile = "~/kube/config"
	c.K8s.Context = "~ctx"
	c.SEMP.AdminPass = "~pw"
	c.Replication.Sites = []ReplSite{
		{VirtualRouterName: "v:a", Via: ReplVia{Kubernetes: &ReplViaKube{ContextFile: "~/kube/a"}}},
		{VirtualRouterName: "v:b", Via: ReplVia{SEMP: &ReplViaSEMP{Host: "mate"}}},
		{VirtualRouterName: "v:c"},
		{VirtualRouterName: "v:d", Via: ReplVia{Kubernetes: &ReplViaKube{ContextFile: "~/kube/d"}}},
	}
	c.Broker.DomainCerts.Dirs = []CertDir{{Path: "~/cas/a"}, {Path: "~/cas/b"}}
	c.Broker.DomainCerts.Files = map[string]string{
		"first":  "~/cas/one.pem",
		"second": "~/cas/two.pem",
	}

	if err := c.expandHomePaths(); err != nil {
		t.Fatalf("expandHomePaths: %v", err)
	}

	for _, f := range []struct{ field, v string }{
		{"tls.cert", c.TLS.Cert},
		{"tls.certKey", c.TLS.CertKey},
		{"tls.cas[0]", c.TLS.CAs[0]},
		{"tls.cas[1]", c.TLS.CAs[1]},
		{"broker.cliScriptsDir", c.Broker.CLIScriptsDir},
		{"broker.hostDiagnosticDir", c.Broker.HostDiagnosticDir},
		{"docker.dataDir", c.Docker.DataDir},
		{"podman.dataDir", c.Podman.DataDir},
		{"kubernetes.contextFile", c.K8s.ContextFile},
		{"replication.sites[0].via.kubernetes.contextFile", c.Replication.Sites[0].Via.Kubernetes.ContextFile},
		{"replication.sites[3].via.kubernetes.contextFile", c.Replication.Sites[3].Via.Kubernetes.ContextFile},
		{"broker.domainCerts.dirs[0]", c.Broker.DomainCerts.Dirs[0].Path},
		{"broker.domainCerts.dirs[1]", c.Broker.DomainCerts.Dirs[1].Path},
		{"broker.domainCerts.files[first]", c.Broker.DomainCerts.Files["first"]},
		{"broker.domainCerts.files[second]", c.Broker.DomainCerts.Files["second"]},
	} {
		if strings.Contains(f.v, "~") {
			t.Errorf("%s = %q: the tilde survived, so this field is not in expandHomePaths' list",
				f.field, f.v)
		}
		if !strings.HasPrefix(filepath.ToSlash(f.v), home) {
			t.Errorf("%s = %q, want it under %q", f.field, f.v, home)
		}
	}
	if c.K8s.Context != "~ctx" {
		t.Errorf("kubernetes.context = %q, want it untouched: it is not a path key", c.K8s.Context)
	}
	if c.SEMP.AdminPass != "~pw" {
		t.Error("semp.adminPass was expanded: a secret is never a path key")
	}
}

// TestExpandHomePathsReportsWhichFieldFailed pins that a failure names the field, for each
// SHAPE of field the pass holds -- a plain one, a list element, a site, and a map entry --
// and never shows the path.
//
// The field name is the whole value of the error here. An operator sees the message, not
// the struct, and "starts with '~'" on its own would leave them searching an env file for
// which of a dozen path keys caused it.
func TestExpandHomePathsReportsWhichFieldFailed(t *testing.T) {
	// "~zed" is the unsupported another-user's-home form, which is refused by name
	// rather than guessed at -- so it is the shape that drives the error path.
	for _, tc := range []struct {
		name, wantField string
		set             func(c *Config)
	}{
		{"a plain field", "broker.cliScriptsDir", func(c *Config) { c.Broker.CLIScriptsDir = "~zed/x" }},
		{"a data directory", "docker.dataDir", func(c *Config) { c.Docker.DataDir = "~zed/data" }},
		{"the kubeconfig file", "kubernetes.contextFile", func(c *Config) { c.K8s.ContextFile = "~zed/kc" }},
		{"a list element", "tls.cas[1]", func(c *Config) {
			c.TLS.CAs = []string{"/fine/ca.pem", "~zed/ca.pem"}
		}},
		{"a replication site's kubeconfig file", "replication.sites[1].via.kubernetes.contextFile", func(c *Config) {
			c.Replication.Sites = []ReplSite{
				{VirtualRouterName: "v:a"},
				{VirtualRouterName: "v:b", Via: ReplVia{Kubernetes: &ReplViaKube{ContextFile: "~zed/kc"}}},
			}
		}},
		{"a certificate dir", "broker.domainCerts.dirs[0]", func(c *Config) {
			c.Broker.DomainCerts.Dirs = []CertDir{{Path: "~zed/cas"}}
		}},
		{"a map entry, named by its CA name", "broker.domainCerts.files[my-ca]", func(c *Config) {
			c.Broker.DomainCerts.Files = map[string]string{"my-ca": "~zed/ca.pem"}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := &Config{homeDir: func() (string, error) { return "/home/op", nil }}
			tc.set(c)
			err := c.expandHomePaths()
			if err == nil {
				t.Fatal("an unsupported ~user form must be refused rather than guessed at")
			}
			if !strings.Contains(err.Error(), tc.wantField) {
				t.Errorf("err = %v, want it to name the field %q -- an operator reads the message, "+
					"not the struct", err, tc.wantField)
			}
			if strings.Contains(err.Error(), "zed") {
				t.Errorf("err = %v, must not show the path", err)
			}
		})
	}
}

// TestExpandHomePathsSurfacesAnUnresolvableHome pins the remaining branch: when the home
// directory itself cannot be determined, that is an error naming the field and carrying the
// cause, rather than a silent fallthrough leaving the tilde in place.
func TestExpandHomePathsSurfacesAnUnresolvableHome(t *testing.T) {
	c := &Config{homeDir: func() (string, error) { return "", fmt.Errorf("no home for this user") }}
	c.Broker.CLIScriptsDir = "~/scripts"

	err := c.expandHomePaths()
	if err == nil {
		t.Fatal("an unresolvable home must fail rather than leave the tilde in the value")
	}
	for _, want := range []string{"broker.cliScriptsDir", "no home for this user"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("err = %v, want it to contain %q", err, want)
		}
	}
}
