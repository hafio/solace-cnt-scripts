package config

import (
	"fmt"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"unicode/utf8"

	"github.com/hafio/go-deploy-utility/charset"
	"github.com/hafio/go-deploy-utility/podman"
	"github.com/hafio/go-deploy-utility/tilde"
)

// A host path is not a command token, and the difference is the whole reason this
// file exists beside the shared module's charset package.
//
// A Command-typed field becomes argv. A host-path field becomes a value
// CONCATENATED into an artifact some other program parses -- a quadlet
// `Volume=<src>:<dst>:ro` line, a compose `- "<src>:<dst>:Z"` entry -- or the
// argument of an os.ReadFile on this machine. Neither ever reaches a shell, so the
// hazard is not injection; it is that a `$` in a compose scalar is interpolated by
// compose, and a `:` in an unquoted quadlet directive changes where the field
// splits. So the two charsets differ, and they differ in one direction only: a
// path admits three characters a token refuses.
//
// The set is DERIVED from charset.UnsafeChars by removal rather than typed out again,
// which is what stops the two drifting apart when one is edited.
// TestHostPathCharsetIsDerivedFromTheTokenCharset pins the derivation itself.
//
// One character is removed: the backslash, because `C:\certs\tls.crt` is a
// legitimate host path on a Windows machine authoring or running this tool. Forcing
// forward slashes there would be a rule with no purpose: the value is never argv[0],
// so the bare-name rule that motivates the token ban does not apply.
//
// The tilde is not removed here, because the token charset does not carry it: a command
// token's tilde is refused POSITIONALLY (the shared token check refuses a leading one
// and admits an embedded one), which is the rule host paths already used. That is what
// lets an 8.3 short name through -- `C:\Users\RUNNER~1\...` is what a GitHub Windows
// runner really hands out.
//
// A colon needs no removal: charset.UnsafeChars never contained one, because
// `--server=https://host:6443` is a legitimate command token. It is called out here
// because a colon in a host path is NOT harmless the way a backslash is -- both
// container artifacts write a mount as `source:target:options`, so a drive-letter
// path adds a field the engine did not expect. That is a rendering problem rather
// than a charset one, and it is handled where the mount line is written.
var hostPathUnsafe = strings.Map(func(r rune) rune {
	if strings.ContainsRune(hostPathAdmits, r) {
		return -1
	}
	return r
}, charset.UnsafeChars)

// hostPathAdmits are the token-charset characters a host path is allowed to carry.
// Named so the test can assert the relationship against one definition instead of
// repeating the list.
//
// It is just the backslash. The tilde is not in charset.UnsafeChars at all -- a command
// token's tilde is refused POSITIONALLY (the shared token check refuses a leading one, admits an 8.3
// short name's embedded one) -- so there is nothing to remove here.
const hostPathAdmits = `\`

// CheckHostPath is the single definition of what a host filesystem path may be in
// an env file. It runs on the value AS WRITTEN, before any base-directory
// rebasing: the rule exists to police what the file says, which is the only thing
// this tool controls. Gating the rebased value would fail every load from a
// checkout whose own directory contains a space, which is not the env file's fault
// and would make this repository's own test suite unrunnable from such a path.
//
// An empty path is accepted here. Whether a given field may be empty is a
// per-field question the mandatory-field checks already answer, and answering it
// twice would produce two different messages for one mistake.
func CheckHostPath(field, p string) error {
	if p == "" {
		return nil
	}
	// First: a host path reaches the compose file as a volume entry, and YAML cannot
	// carry a raw byte that is not UTF-8.
	if !utf8.ValidString(p) {
		return fmt.Errorf("%s = %q is not valid UTF-8; re-save the env file as UTF-8", field, p)
	}
	if j := strings.IndexFunc(p, charset.IsControl); j >= 0 {
		return fmt.Errorf("%s contains a control character (0x%02x) at offset %d: %q", field, p[j], j, p)
	}
	if j := strings.IndexFunc(p, charset.IsInvisible); j >= 0 {
		return fmt.Errorf("%s = %q contains an invisible formatting character at offset %d; it cannot be "+
			"seen in a review or a log line, so it is not allowed in a path", field, p, j)
	}
	// Whitespace is refused for a narrower reason than in a token: both container
	// artifacts write a mount as `<src>:<dst>:<opts>` on one line, the quadlet form
	// unquoted, so a space in the source is a field this tool cannot delimit.
	if j := strings.IndexFunc(p, charset.IsSpace); j >= 0 {
		return fmt.Errorf("%s = %q contains whitespace at offset %d; a mount line is written as "+
			"source:target:options on a single line, so a path with a space in it cannot be delimited",
			field, p, j)
	}
	if j := strings.IndexAny(p, hostPathUnsafe); j >= 0 {
		return fmt.Errorf("%s = %q contains %q, which is not allowed in a path: it is written verbatim into "+
			"the generated compose file or quadlet unit, where that character changes how the engine reads "+
			"the line", field, p, string(p[j]))
	}
	// A LEADING tilde is refused, and this is the FAIL-CLOSED half of the expansion
	// feature rather than a rejection of the syntax: expandHomePaths runs over every
	// host-path field in this schema BEFORE Validate calls this, so an operator who
	// writes `~/solace/data` never reaches here -- the value arriving is already
	// their home directory. One surviving means the field is not in
	// expandHomePaths' list (a new key someone forgot) or the Config never went
	// through Load, and the alternative to failing is a literal `~` reaching a
	// quadlet `Volume=` line, a compose mount source, or the `rm -rf` behind
	// `broker remove --delete-data`, each of which would silently act on a
	// directory named `~` instead. The message therefore names the field.
	//
	// An EMBEDDED tilde is untouched, here and in tilde.Expand: `C:/Users/RUNNER~1/`
	// is an 8.3 short name and a perfectly ordinary path, and it is what expansion
	// itself produces on such a machine.
	if strings.HasPrefix(p, "~") {
		return fmt.Errorf("%s = %q still starts with '~', which no later step expands: it would be written "+
			"verbatim into a mount line or handed to a file operation, naming a directory literally called "+
			"'~'. Every path key in this schema has a leading '~' expanded to the home directory of the user "+
			"running this tool while the env file is loaded, so one surviving here means this configuration "+
			"was not loaded from a file -- write the path out in full", field, p)
	}
	return nil
}

// IsAbsHostPath reports whether p is already absolute for SOME host, not for the
// machine currently running. filepath.IsAbs answers only for this OS, so on Linux
// it calls `C:/certs/tls.crt` relative and on Windows it calls `/opt/solace/data`
// relative -- and both of those are absolute where they will actually be used. An
// env file authored on one OS and run on the other is ordinary here, so the
// question has to be asked for both.
// It deliberately does NOT consult filepath.IsAbs. That would make the answer
// depend on the machine running, which is the opposite of this function's purpose:
// on Windows filepath.IsAbs("1:/certs") is true, because its volume-name check
// accepts any character before the colon, so the same env file would be rebased on
// Linux and left alone on Windows. Every shape filepath.IsAbs recognises is covered
// explicitly below -- a leading separator (posix roots and UNC alike) and a real
// drive letter -- so nothing is lost by answering it here.
func IsAbsHostPath(p string) bool {
	if p == "" {
		return false
	}
	if isPathSep(p[0]) {
		return true
	}
	// A drive-letter root: C:\ or C:/, and the bare C: form, which names a
	// volume-relative path rather than a truly absolute one but is not something to
	// rebase either. The letter is checked: `1:/certs` is not a drive.
	if len(p) >= 2 && p[1] == ':' {
		c := p[0]
		return (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z')
	}
	return false
}

// SafeDataDir reports whether dir may be a container's data directory: the host side of
// a bind mount, and what `remove --delete-data` empties with find on this machine. It is
// an absolute path, so it cannot start with '-'; it is not a file system root, however it
// is spelled (/, //, /a/.., C:\); and it takes a Windows form -- a drive letter or a
// leading '\' -- only on Windows. Elsewhere a:x and \x are relative names, which
// IsAbsHostPath, built for an env file read on either OS, still calls absolute.
func SafeDataDir(dir string) bool { return safeDataDir(dir, runtime.GOOS == "windows") }

// safeDataDir is SafeDataDir with the OS as an argument, so both answers are testable on
// either.
func safeDataDir(dir string, windows bool) bool {
	if !IsAbsHostPath(dir) || strings.HasPrefix(dir, "-") {
		return false
	}
	rest := dir
	if len(dir) >= 2 && dir[1] == ':' {
		// IsAbsHostPath checked the letter. C: alone, or C:x, is relative to the drive's
		// current directory.
		if !windows || len(dir) == 2 || !isPathSep(dir[2]) {
			return false
		}
		rest = dir[2:]
	} else if dir[0] != '/' && !windows {
		return false
	}
	return path.Clean(strings.ReplaceAll(rest, `\`, "/")) != "/"
}

// BaseName returns the last element of a path, splitting on BOTH separators
// regardless of the OS running.
//
// filepath.Base is OS-dependent and path.Base only ever splits on '/', so an env
// file authored on Windows with `certs\tls.crt` produced `certs\tls.crt` as the
// "basename" on Linux and `tls.crt` on Windows -- for the same env file. That
// basename is used as an in-broker filename and as a Secret data key, so the two
// answers are not cosmetically different, they name different objects. Three
// separate rules for this existed in the tree before this helper: path.Base in the
// copy-from paths, filepath.Base in the CLI-script upload, and a hand-rolled
// strings.ContainsAny(file, "/\\") in two command files.
func BaseName(p string) string {
	if i := strings.LastIndexAny(p, charset.PathSeparators); i >= 0 {
		return p[i+1:]
	}
	return p
}

// HasPathSeparator reports whether p carries a directory component under either
// separator. It is the question "did the operator give me a name or a path?",
// which `broker perform cli-script` and `shell-script` answer by refusing a path
// outright -- a name, resolved under broker.cliScriptsDir, is the only form they
// take -- and it must answer the same way on both operating systems for the same
// env file.
func HasPathSeparator(p string) bool {
	return strings.ContainsAny(p, charset.PathSeparators)
}

// isPathSep is the same question about ONE byte, for the callers examining a known
// position rather than searching. Both read the separator set from the one constant
// (charset.PathSeparators), so a path rule and a command rule cannot come to
// disagree about what a separator is.
func isPathSep(b byte) bool { return strings.IndexByte(charset.PathSeparators, b) >= 0 }

// BaseDir is the directory of the env file this Config was loaded from, or empty
// for a Config that never went through Load. Exported for error messages and for
// the tests that assert what the rebase did; nothing needs it to resolve a path,
// because rebaseHostPaths has already rewritten every field in place.
func (c *Config) BaseDir() string { return c.baseDir }

// rebaseHostPaths resolves every relative HOST path in the file against the
// directory the env file itself was found in, and it is the fix for a silent
// failure rather than a convenience.
//
// The one that mattered: podman reads a `Volume=` source with no leading
// separator as the name of a NAMED VOLUME, not as a path. A shipped
// `Volume=certs/tls.crt:...` therefore made podman create an empty volume and
// mount it over the certificate, with no error at any point -- the unit started,
// the broker started, and TLS was simply not what the operator configured. systemd
// starts a unit with no useful working directory, so there was never a cwd that
// would have made the relative form work either.
//
// Choosing the env file's directory over the process working directory is what
// makes a deployment reproducible: the same env file describes the same
// deployment whichever directory it is driven from, which is not true of a
// cwd-relative path.
//
// It runs AFTER Validate, deliberately. Validate's host-path charset gate polices
// what the FILE says, and it is the only thing this tool controls; running it on a
// rebased value would fail every load from a checkout whose own directory contains
// a space. So: validate as written, then normalise.
//
// An empty baseDir is a no-op, which is what keeps internal/convert and every
// hand-built Config behaving as before.
func (c *Config) rebaseHostPaths() {
	if c.baseDir == "" {
		return
	}
	// Every field here is a host path on the machine running this tool. What is
	// deliberately ABSENT matters as much as what is present:
	//
	//   <platform>.dataDir      -- required absolute instead (validateContainer).
	//                              It is the target of a recursive delete on
	//                              `remove broker --delete-data`, and quietly
	//                              moving what gets deleted is not a fix.
	//   kubernetes.contextFile  -- read by the cluster CLI, which resolves a relative
	//                              one against the working directory as it always
	//                              has; it is the same value the command line used.
	//   broker.productKeys      -- Solace licence strings, not paths.
	//
	// broker.domainCerts.files and every broker.domainCerts.dirs[i].path ARE rebased,
	// below, in a loop of their own: a files value is a FULL host path (the CA name,
	// not the value, is the in-broker filename), and map values are not addressable,
	// so they cannot join the []*string loop a struct field can.
	for _, p := range []*string{
		&c.TLS.Cert,
		&c.TLS.CertKey,
		&c.Broker.CLIScriptsDir,
		&c.Broker.HostDiagnosticDir,
	} {
		*p = c.hostPath(*p)
	}
	for i := range c.TLS.CAs {
		c.TLS.CAs[i] = c.hostPath(c.TLS.CAs[i])
	}
	for i := range c.Broker.DomainCerts.Dirs {
		c.Broker.DomainCerts.Dirs[i].Path = c.hostPath(c.Broker.DomainCerts.Dirs[i].Path)
	}
	for ca, p := range c.Broker.DomainCerts.Files {
		c.Broker.DomainCerts.Files[ca] = c.hostPath(p)
	}
}

// hostPath joins one relative path onto the base directory, leaving an empty or
// already-absolute value alone. IsAbsHostPath rather than filepath.IsAbs, because
// an env file authored on Windows and run on Linux (or the reverse) is ordinary
// here and `C:/certs/tls.crt` must not be joined onto anything.
func (c *Config) hostPath(p string) string {
	if p == "" || IsAbsHostPath(p) {
		return p
	}
	return filepath.Join(c.baseDir, p)
}

// expandHomePaths expands a leading `~` in every path key with tilde.Expand, the shared
// module's one expansion: the TLS files, the broker folders, the domain certificates, the
// container data directories and the kubeconfig files of kubernetes.contextFile and each
// replication site's via.kubernetes.contextFile. A `~user` form, and a home directory
// that cannot be resolved or holds whitespace, are refused, and no message shows the
// path.
//
// Order matters twice over, both directions:
//
//   - It runs BEFORE the checks. A directory key must be allowed to be relative to a
//     home directory and still satisfy the checks that require it to be ABSOLUTE:
//     `dataDir: ~/solace/data` is not absolute by IsAbsHostPath, so validated first it
//     would be refused before anything could expand it. Running first means every
//     host-path check -- the charset, the absoluteness of dataDir, and CheckHostPath's
//     own leading-`~` refusal -- sees the value that will actually be used.
//   - It runs BEFORE rebaseHostPaths. An expanded value is already absolute, so
//     IsAbsHostPath leaves it alone in hostPath -- the join can no longer happen.
//     Expanding AFTER the join would look for a leading tilde in "<baseDir>/~/certs",
//     find none, and silently do nothing.
//
// EVERY path key in this schema is covered, which is what makes the rule something an
// operator can hold in their head -- `~` works in a path key, full stop -- and what lets
// CheckHostPath refuse a surviving one. The data directories are this machine's: this
// process creates, chowns and `rm -rf`s them through local subprocesses of its own
// before the locally-invoked engine reads them as a bind-mount source.
func (c *Config) expandHomePaths() error {
	home := c.home()
	fields := []struct {
		field string
		p     *string
	}{
		{"tls.cert", &c.TLS.Cert},
		{"tls.certKey", &c.TLS.CertKey},
	}
	for i := range c.TLS.CAs {
		fields = append(fields, struct {
			field string
			p     *string
		}{fmt.Sprintf("tls.cas[%d]", i), &c.TLS.CAs[i]})
	}
	fields = append(fields, []struct {
		field string
		p     *string
	}{
		{"broker.cliScriptsDir", &c.Broker.CLIScriptsDir},
		{"broker.hostDiagnosticDir", &c.Broker.HostDiagnosticDir},
		{"docker.dataDir", &c.Docker.DataDir},
		{"podman.dataDir", &c.Podman.DataDir},
		{"kubernetes.contextFile", &c.K8s.ContextFile},
	}...)
	for i := range c.Replication.Sites {
		if v := c.Replication.Sites[i].Via.Kubernetes; v != nil {
			fields = append(fields, struct {
				field string
				p     *string
			}{fmt.Sprintf("replication.sites[%d].via.kubernetes.contextFile", i), &v.ContextFile})
		}
	}
	for i := range c.Broker.DomainCerts.Dirs {
		fields = append(fields, struct {
			field string
			p     *string
		}{fmt.Sprintf("broker.domainCerts.dirs[%d]", i), &c.Broker.DomainCerts.Dirs[i].Path})
	}
	for _, f := range fields {
		v, err := tilde.Expand(f.field, *f.p, home)
		if err != nil {
			return err
		}
		*f.p = v
	}
	for ca, p := range c.Broker.DomainCerts.Files {
		v, err := tilde.Expand("broker.domainCerts.files["+ca+"]", p, home)
		if err != nil {
			return err
		}
		c.Broker.DomainCerts.Files[ca] = v
	}
	return nil
}

// resolveQuadletDir fills the rootless podman quadlet directory with podman.QuadletDir:
// $XDG_CONFIG_HOME/containers/systemd, or $HOME/.config/containers/systemd. It is not
// part of ApplyDefaults because it can fail: a relative XDG_CONFIG_HOME, which podman's
// generator cannot use either, and a home directory that cannot be resolved are both
// load errors (podman.QuadletDir words them), and a guess would write the unit where
// systemd never looks. It runs after ApplyDefaults, and only for rootless podman: another
// platform has no quadlet unit, so its load must not depend on this account's home, and
// the rootful directory is fixed (ApplyDefaults).
func (c *Config) resolveQuadletDir(p Platform) error {
	if p != Podman || c.Podman.Rootful {
		return nil
	}
	dir, err := podman.QuadletDir(true, os.Getenv, c.home())
	if err != nil {
		return fmt.Errorf("the rootless quadlet directory cannot be resolved: %w", err)
	}
	c.Podman.QuadletDir = dir
	return nil
}

// home is the home-directory resolver this Config's expansion passes use: the test
// seam when one was installed, os.UserHomeDir otherwise.
func (c *Config) home() func() (string, error) {
	if c.homeDir != nil {
		return c.homeDir
	}
	return os.UserHomeDir
}
