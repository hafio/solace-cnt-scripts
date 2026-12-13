package config

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/hafio/go-deploy-utility/envblock"
	"github.com/hafio/go-deploy-utility/podman"
	"gopkg.in/yaml.v3"
)

// DecodeStrict decodes env-file YAML into a Config with unknown keys REFUSED, which is
// the only decode of this schema anything should do. Exported so `convert` can check its
// own output against the same rule Load applies: a plain yaml.Unmarshal accepts keys Load
// rejects, so the two disagreeing let convert promise a file loads that then does not.
//
// A refused key or a value of the wrong kind is worded by decodeError: the full key path
// and the line, never the value or a Go type.
func DecodeStrict(raw []byte) (*Config, error) {
	var c Config
	dec := yaml.NewDecoder(bytes.NewReader(raw))
	dec.KnownFields(true) // fail loud on typo'd keys
	if err := dec.Decode(&c); err != nil {
		return nil, decodeError(err, raw)
	}
	return &c, nil
}

// Load reads the YAML env file at path and runs the full check, for the commands that
// need the whole env file: validate, deploy and generate. The order is the adoption
// round's: decode strictly, resolve the ...Env references, fill this tool's defaults,
// expand a leading '~' in the path keys, the shared module's check (every problem at
// once), then this tool's own rules (the first one fails). Validate has both halves.
//
// allowCommands carries the operator's --allow-command approvals. It is variadic
// so every caller that has none stays unchanged, and it is applied BEFORE Validate
// so the execution guard sees the same allowlist the executors will (execguard.go).
// It arrives as a function argument rather than a schema field on purpose: nothing
// in the file being read can put a value here.
func Load(path string, p Platform, allowCommands ...string) (*Config, error) {
	return load(path, p, (*Config).Validate, false, allowCommands)
}

// LoadLight reads the YAML env file at path for every command but validate, deploy
// and generate. It decodes strictly, resolves the ...Env references, fills the
// defaults and expands the path keys as Load does, then runs ValidateLight instead of
// Validate: the guards on the keys that reach a command line, and every value present
// held to its grammar. A file holding only the keys a command uses loads, and a
// variable an ...Env key names may be unset (UnsetSecret).
func LoadLight(path string, p Platform, allowCommands ...string) (*Config, error) {
	return load(path, p, (*Config).ValidateLight, true, allowCommands)
}

// load is Load and LoadLight, with the check and the reading of an unset variable that
// differ between them.
func load(path string, p Platform, check func(*Config, Platform) error, light bool,
	allowCommands []string) (*Config, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read env file %q: %w", path, err)
	}
	c, err := DecodeStrict(raw)
	if err != nil {
		return nil, parseError(path, raw, err)
	}
	// Before defaults and validation: a secret referenced through the environment
	// must look exactly like a literal one to everything downstream.
	if err := c.resolveSecretRefs(light); err != nil {
		return nil, err
	}
	if err := c.AllowCommands(allowCommands); err != nil {
		return nil, err
	}
	c.ApplyDefaults(p)
	// Home-directory expansion runs BEFORE the checks: a leading '~' is a form the
	// checks are supposed to see RESOLVED, not a form they are supposed to accept.
	// `dataDir: ~/solace/data` is not absolute by IsAbsHostPath, so validating first
	// would refuse it before anything could expand it.
	if err := c.expandHomePaths(); err != nil {
		return nil, err
	}
	if err := c.resolveQuadletDir(p); err != nil {
		return nil, err
	}
	if err := check(c, p); err != nil {
		return nil, err
	}
	// The rebase, and only now that the file has been accepted as written.
	// Validate's host-path gate polices what the FILE says; rebasing first would put
	// the operator's own checkout directory through a charset check it never agreed
	// to, and a path with a space in it would fail a load for a reason the env file
	// did not cause. An expanded '~' is already absolute, so the rebase leaves it
	// alone rather than joining the env file's directory onto it.
	// filepath.Abs so the result does not depend on the working directory a moment
	// later, and so an absolutized `Volume=` source is genuinely absolute -- a
	// base of "." would otherwise leave every path relative and reintroduce
	// podman's named-volume trap. A failure here means the working directory is
	// unreadable, which is worth reporting rather than silently skipping.
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, fmt.Errorf("resolve the directory of env file %q: %w", path, err)
	}
	c.baseDir = filepath.Dir(abs)
	c.rebaseHostPaths()
	return c, nil // c is already *Config: DecodeStrict allocates it
}

// unknownFieldRE is yaml.v3's line for a key the strict decode found no field for. It
// names the Go type the key was decoded into, which means nothing to an operator, so
// decodeError rewrites it.
var unknownFieldRE = regexp.MustCompile(`line (\d+): field (\S+) not found in type \S+`)

// typeErrorRE is yaml.v3's line for a value of the wrong kind: the line, the value's YAML
// tag and the Go type it was decoded into. It names a Go type and echoes the start of the
// value, which may be a secret written under the wrong key, so decodeError rewrites every
// one by its key.
var typeErrorRE = regexp.MustCompile("line (\\d+): cannot unmarshal !!(\\w+)(?: `(?s:.*?)`)? into (\\S+)")

// decodeError words a decode failure for the operator. Each unknown key is named by its
// full key path and line, with the two pages that list the keys (an old key of an earlier
// release is an unknown one now); each value of the wrong kind is named by its key path
// and the kind of value the key takes. Neither shows the value or a Go type. Any other
// error -- a file that is not YAML -- is returned as it is.
func decodeError(err error, raw []byte) error {
	msg := err.Error()
	if !unknownFieldRE.MatchString(msg) && !typeErrorRE.MatchString(msg) {
		return err
	}
	var doc yaml.Node
	_ = yaml.Unmarshal(raw, &doc) // it parsed for the typed decode that failed
	root := documentRoot(&doc)
	msg = typeErrorRE.ReplaceAllStringFunc(msg, func(m string) string {
		sub := typeErrorRE.FindStringSubmatch(m)
		key := "the value"
		if n, err := strconv.Atoi(sub[1]); err == nil {
			if p := valuePathAt(root, n, "!!"+sub[2]); p != "" {
				key = p
			}
		}
		return "line " + sub[1] + ": " + key + " takes " + kindOfType(sub[3])
	})
	unknown := false
	msg = unknownFieldRE.ReplaceAllStringFunc(msg, func(m string) string {
		sub := unknownFieldRE.FindStringSubmatch(m)
		unknown = true
		key := sub[2]
		if n, err := strconv.Atoi(sub[1]); err == nil {
			if p := keyPathAt(root, n, sub[2]); p != "" {
				key = p
			}
		}
		return "line " + sub[1] + ": the key " + key + " is not one this tool reads"
	})
	if unknown {
		msg += "\n  A key this tool does not read is refused: check its spelling and its place against " +
			"docs/configuration.md; a key renamed or removed in this release is listed in docs/migration.md"
	}
	return errors.New(msg)
}

// kindOfType is the kind of YAML value a Go type decodes from, in the operator's words: a
// list for a slice, a block for a map or a struct, a number, true or false, or text.
func kindOfType(into string) string {
	t := strings.TrimLeft(into, "*")
	switch {
	case strings.HasPrefix(t, "[]"):
		return "a list"
	case t == "bool":
		return "true or false"
	case t == "string":
		return "text"
	case strings.HasPrefix(t, "int"), strings.HasPrefix(t, "uint"), strings.HasPrefix(t, "float"):
		return "a number"
	default:
		return "a block"
	}
}

// documentRoot is the top node of a parsed document: its mapping, or the node itself
// when it is not a document.
func documentRoot(doc *yaml.Node) *yaml.Node {
	if doc.Kind == yaml.DocumentNode && len(doc.Content) > 0 {
		return doc.Content[0]
	}
	return doc
}

// walkKeys calls visit for every mapping key under n with its full key path, a list entry
// written path[i] as the module's messages write one. An alias is not followed.
func walkKeys(n *yaml.Node, path string, visit func(key, value *yaml.Node, path string)) {
	switch n.Kind {
	case yaml.MappingNode:
		for i := 0; i+1 < len(n.Content); i += 2 {
			p := n.Content[i].Value
			if path != "" {
				p = path + "." + p
			}
			visit(n.Content[i], n.Content[i+1], p)
			walkKeys(n.Content[i+1], p, visit)
		}
	case yaml.SequenceNode:
		for i, item := range n.Content {
			walkKeys(item, path+"["+strconv.Itoa(i)+"]", visit)
		}
	}
}

// keyPathAt returns the full path of the key spelled key on line, or "" when none is.
func keyPathAt(root *yaml.Node, line int, key string) string {
	found := ""
	walkKeys(root, "", func(k, _ *yaml.Node, path string) {
		if found == "" && k.Line == line && k.Value == key {
			found = path
		}
	})
	return found
}

// valuePathAt returns the key path of the value written on line with the YAML tag tag,
// the deepest when several start there, or "" when none does. A list entry holding the
// value itself is named by its index.
func valuePathAt(root *yaml.Node, line int, tag string) string {
	found, depth := "", -1
	var walk func(n *yaml.Node, path string, d int)
	walk = func(n *yaml.Node, path string, d int) {
		if path != "" && n.Line == line && n.ShortTag() == tag && d > depth {
			found, depth = path, d
		}
		switch n.Kind {
		case yaml.MappingNode:
			for i := 0; i+1 < len(n.Content); i += 2 {
				p := n.Content[i].Value
				if path != "" {
					p = path + "." + p
				}
				walk(n.Content[i+1], p, d+1)
			}
		case yaml.SequenceNode:
			for i, item := range n.Content {
				walk(item, path+"["+strconv.Itoa(i)+"]", d+1)
			}
		}
	}
	walk(root, "", 0)
	return found
}

// bashAssignRE matches a shell variable assignment at the start of a line -- the
// shape of the legacy bash env files, which are the one thing users are likely
// to hand to -e by mistake.
var bashAssignRE = regexp.MustCompile(`(?m)^\s*(declare\s+(-[Aa]\s+)?|export\s+)?[A-Z][A-Z0-9_]*=`)

// parseError turns a decode failure into an actionable one. A file that is not
// YAML at all is the interesting case: say so plainly, and point at `solace
// convert` when it looks like a legacy bash env file. A file that *is* valid
// YAML but carries an unknown key keeps the plain strict-decoding error, since
// the schema, not the format, is the problem.
func parseError(path string, raw []byte, err error) error {
	var probe map[string]any
	if yaml.Unmarshal(raw, &probe) == nil {
		return fmt.Errorf("parse env file %q: %w", path, err)
	}
	if bashAssignRE.Match(raw) || bytes.HasPrefix(raw, []byte("#!")) {
		return fmt.Errorf("parse env file %q: not valid YAML -- this looks like a legacy bash env file: %w\n"+
			"  convert it first:  solace-util convert %s -o <name>.yaml", path, err, path)
	}
	return fmt.Errorf("parse env file %q: not valid YAML: %w\n"+
		"  the env file must be YAML -- see env/sample.yaml for the schema.\n"+
		"  converting a legacy bash env file:  solace-util convert <bash-env-file> -o <name>.yaml", path, err)
}

// EnvFileDefault is the env file name used when -e/--env is omitted.
const EnvFileDefault = "env.yaml"

// ResolveEnvPath finds the env file named by -e/--env and returns its path. The
// name is taken literally -- no extension is ever inferred, so "dev" and
// "dev.yaml" name different files. A bare file name is searched in baseDir, then
// in baseDir/env (the layout the bash scripts hard-wired). A value carrying a
// directory component is used exactly as typed and never falls back to env/, so
// `-e env/dev.yaml` reads that one file and `-e ../shared/prod.yaml` leaves the
// project tree deliberately.
func ResolveEnvPath(baseDir, name string) (string, error) {
	if name == "" {
		name = EnvFileDefault
	}
	// The resolved path is echoed to the terminal, so reject control characters
	// at the boundary rather than printing them.
	if strings.ContainsFunc(name, func(r rune) bool { return r < 0x20 || r == 0x7f }) {
		return "", fmt.Errorf("invalid env file name %q: control characters are not allowed", name)
	}
	var candidates []string
	if name != filepath.Base(name) {
		candidates = []string{name} // has a directory component -> verbatim, no env/ fallback
	} else {
		base := baseDir
		if base == "" {
			base = "."
		}
		candidates = []string{filepath.Join(base, name), filepath.Join(base, "env", name)}
	}
	for _, p := range candidates {
		if st, err := os.Stat(p); err == nil && st.Mode().IsRegular() {
			return p, nil
		}
	}
	quoted := make([]string, len(candidates))
	for i, p := range candidates {
		quoted[i] = fmt.Sprintf("%q", p)
	}
	// Actionable: name every place that was tried.
	return "", fmt.Errorf("env file %q not found: looked for %s", name, strings.Join(quoted, " then "))
}

// ApplyDefaults fills unset optional fields, applying the platform's defaults. It runs
// before the shared module's check, which fills no default of its own. Only fields that
// are safe to default are touched; mandatory fields are left empty so the checks can flag
// them. Secrets are never defaulted to a literal.
func (c *Config) ApplyDefaults(p Platform) {
	// Unset means a single standalone broker on every platform. HA provisions three
	// brokers (and, on k8s, three PVCs), so it is the choice that has to be made
	// explicitly -- the safe default is the smaller deployment. It also matches the
	// legacy k8s bootstrap, whose SOLBK_REDUNDANCY defaulted to false.
	if c.Redundancy.Enabled == "" {
		c.Redundancy.Enabled = "false"
	}

	// kubernetes.cli is not filled: empty is kubectl (kubeCommand), which is what the
	// module's client takes it to mean too.

	// The broker-ops folders apply to every platform: `broker perform cli-script` reads the
	// one and verify diagnostics writes the other, on kubernetes and containers
	// alike. Defaulted unconditionally so neither branch has to remember to.
	setDefault(&c.Broker.HostDiagnosticDir, "diag-configs")
	setDefault(&c.Broker.CLIScriptsDir, "cli")
	// broker.domainCerts.dirs is deliberately NOT defaulted: dirs/files empty is the
	// no-op `broker configure domain-certs` has always logged ("No domain certificate
	// authorities configured -- skipping"), and an unreadable dir is a hard failure
	// rather than a skip -- so defaulting a dir that a deployment configuring no domain
	// certificates never created would turn that no-op into a failure.

	if p == K8s {
		c.applyK8sDefaults()
	}
	if p.IsContainer() {
		c.applyContainerDefaults(p)
	}

	// Last, because it reads scaling.maxConnections: the branches above are where
	// that value gets its platform default (100 on k8s, 1000 on containers), so a
	// tier lookup any earlier would read a zero (scaling.go).
	c.applyScalingTierDefaults(p)
}

// The operator image this tool deploys when kubernetes.operator.image names none.
const (
	DefaultOperatorImageName = "solace/pubsubplus-eventbroker-operator"
	DefaultOperatorImageTag  = "1.4.2"
)

func (c *Config) applyK8sDefaults() {
	setDefault(&c.K8s.UpdateStrategy, "automatedRolling")
	// The pull policy the CR has always carried when the key was unset.
	setDefault(&c.K8s.ImagePullPolicy, "IfNotPresent")
	// The Secret names are deliberately NOT defaulted here: each depends on whether this
	// env file supplies the material to build the Secret from, which is a read-time
	// question (Config.AdminSecretName and its siblings).
	setDefault(&c.K8s.Storage.MonNodeSize, "5Gi")
	// kubernetes.resources.memory is not defaulted here: it defaults from the scaling
	// tier in applyScalingTierDefaults, once maxConnections below has resolved
	// (scaling.go). CPU is fixed by the tier and has no key.

	setDefault(&c.K8s.Operator.Image.Name, DefaultOperatorImageName)
	setDefault(&c.K8s.Operator.Image.Tag, DefaultOperatorImageTag)
	setDefault(&c.K8s.Operator.Resources.CPU, "500m")
	setDefault(&c.K8s.Operator.Resources.Memory, "512Mi")

	// The Service the CR has always asked for, and the spread the built-in anti-affinity
	// below has always given. Both are checked now; the spread reaches the CR from step 2
	// of the adoption round.
	setDefault(&c.K8s.Service.Type, "LoadBalancer")
	setDefault(&c.K8s.Placement.Spread, "preferred")

	c.applyScalingDefaults(100, 10000)

	if len(c.K8s.Placement.AntiAffinityNS) > 0 {
		setDefaultInt(&c.K8s.Placement.AntiAffinityWeight, 100)
	}
	// If no anti-affinity namespace is given, default to the broker's own.
	if len(c.K8s.Placement.AntiAffinityNS) == 0 && c.K8s.Namespace != "" {
		c.K8s.Placement.AntiAffinityNS = []string{c.K8s.Namespace}
		setDefaultInt(&c.K8s.Placement.AntiAffinityWeight, 100)
	}

	// kubernetes.service.ports is deliberately NOT defaulted either. Unset, the CR carries
	// no spec.service.ports and the operator's CRD default applies (the bundled 1.4.2 list
	// is in internal/k8s/assets/operator-1.4.2.yaml.tmpl and, commented out, in
	// internal/examples/assets/full.yaml).

	// The four security ids are not filled: unset writes no securityContext block, and
	// the operator applies its own 1000001/1000002. The module takes an unset pair as
	// stating none.
}

// The default compose project name (docker.projectName). Checked now; the compose file
// takes it from step 2 of the adoption round.
const DefaultProjectName = "solace-event-brokers"

func (c *Config) applyContainerDefaults(p Platform) {
	// The run user is the one container knob whose default depends on the platform
	// AND, for podman, on rootless. Rootful is read straight from YAML, so it is
	// already settled here even though the knobs derived from it are filled below.
	setDefault(&c.Docker.Name, "solace")
	setDefault(&c.Podman.Name, "solace")
	// The module's word `default` (the image's own user) is this tool's default user:
	// both artifacts always carry a user (see ImageRunUser below), and the data directory
	// is chowned to it, so the word is read as the uid:gid this tool would fill.
	for _, ra := range []*string{&c.Docker.RunAs, &c.Podman.RunAs} {
		if *ra == "default" {
			*ra = ""
		}
	}
	setDefault(&c.Docker.RunAs, ImageRunUser)
	setDefault(&c.Podman.RunAs, podmanRunUser(!c.Podman.Rootful))
	// readOnlyRoot false: this tool supports no read-only root (docs/container-security.md,
	// rule 6), and the module refuses the key unstated. restart always is what both
	// artifacts have always written; missing is the engines' own pull default.
	for _, ro := range []**bool{&c.Docker.ReadOnlyRoot, &c.Podman.ReadOnlyRoot} {
		if *ro == nil {
			off := false
			*ro = &off
		}
	}
	setDefault(&c.Docker.Restart, "always")
	setDefault(&c.Podman.Restart, "always")
	setDefault(&c.Docker.ImagePullPolicy, "missing")
	setDefault(&c.Podman.ImagePullPolicy, "missing")
	setDefault(&c.Docker.ProjectName, DefaultProjectName)
	applyEngineDefaults(&c.Docker.Engine)
	applyEngineDefaults(&c.Podman.Engine)

	// network.mode is NOT filled: empty is the engine's own default network, and host
	// networking is an opt-in widening (docs/container-security.md, rule 1). The
	// renderers write bridge for anything but host until step 2 of the adoption round.
	// network.ports is passed through as written and never defaulted, so an empty list
	// publishes nothing.

	c.applyScalingDefaults(1000, 100000)

	if p == Podman {
		// The rootless quadlet directory is NOT filled here: it needs the environment and
		// a home directory, which can fail, and a default that can fail is not an
		// ApplyDefaults job -- resolveQuadletDir fills it, with an error.
		if !c.Podman.Rootful {
			c.Podman.SystemctlUser = "--user"
			c.Podman.WantedBy = "default.target"
		} else {
			c.Podman.QuadletDir = podman.SystemQuadletDir
			c.Podman.SystemctlUser = ""
			c.Podman.WantedBy = "multi-user.target"
		}
	}
}

// The two run-user defaults. Both artifacts always carry a `-u` equivalent (quadlet
// `User=`/`Group=`, compose `user:`), so this value overrides whatever USER the image
// declares -- which is why the default has to be chosen rather than left blank.
//
// ImageRunUser is the uid the Solace broker image runs as, and is what a PRIVILEGED
// engine gets: rootful podman and docker both map container uids straight onto host
// uids, so container uid 0 would be host root and the broker would run as root on the
// host for no reason.
//
// RootlessRunUser is a low uid on purpose, and NOT ImageRunUser. A rootless container's
// uids come out of this user's subuid range, and reaching 1000001 would need a range of
// 1000002 entries against a 65536 default -- so the image's own uid is simply not
// available there. 1000 needs 1001 entries, which the default allocation covers.
//
// BOTH name gid 0, which is the group the broker image expects. It is also the one gid
// that costs nothing on either side: rootful maps it to the root group, and rootless
// maps container gid 0 to the invoking user's OWN primary group, so a rootless
// deployment needs a subuid allocation but no subgid one.
//
// Neither is 0:0 any more. In rootless that was safe (container uid 0 maps to the
// invoking user, not to host root) and it is what a bind-mounted data dir readable from
// the host wants, so the change buys in-container isolation at the cost of host-side
// readability -- an operator who wants the old behaviour sets runAs: "0:0" back.
const (
	ImageRunUser    = "1000001:0"
	RootlessRunUser = "1000:0"
)

// podmanRunUser picks between them. Docker has no rootless mode in this schema, so it
// always takes ImageRunUser.
func podmanRunUser(rootless bool) string {
	if rootless {
		return RootlessRunUser
	}
	return ImageRunUser
}

// applyEngineDefaults fills the node keys docker and podman share. TZ is deliberately
// absent: the timezone is optional on every platform, so an unset value emits no TZ
// setting at all rather than silently pinning one.
//
// memory and cpuset are not here: their defaults are the scaling tier's, settled only
// once maxConnections has been defaulted (applyScalingTierDefaults, scaling.go).
func applyEngineDefaults(e *Engine) {
	setDefault(&e.DataDir, "/opt/solace/data")
	setDefault(&e.Ulimits.Core, ContainerCore)
	// Not the tier path: the monitor's footprint is fixed (MonitorCPUs/MonitorMem),
	// so only WHICH cpu it takes is defaulted, and it does not move with the tier.
	setDefault(&e.Resources.MonitorCPUSet, "0")
	// Health-check timings only reach an artifact when the block is enabled, so
	// defaulting them unconditionally keeps a disabled block inert. The built-in cmd is
	// handed to the module's check only (sharedHealth), so an empty cmd still means the
	// built-in probe to the version gate and the renderers.
	setDefault(&e.HealthCheck.Interval, "5s")
	setDefault(&e.HealthCheck.Timeout, "5s")
	setDefault(&e.HealthCheck.StartPeriod, "60s")
	setDefaultInt(&e.HealthCheck.Retries, 3)
}

// ContainerRuntime returns the runtime command line for the container platform p,
// unguarded, for display: docker's from docker.cli and docker.context, and podman.
// Executors go through RuntimeCommand, which guards it.
func (c *Config) ContainerRuntime(p Platform) Command {
	switch p {
	case Docker:
		return c.dockerCommand().argv
	case Podman:
		return Command{"podman"}
	default:
		return nil
	}
}

// ContainerBlock returns the container settings of the platform p as one view: the name
// and user of its module block and the shared Engine keys.
func (c *Config) ContainerBlock(p Platform) Container {
	if p == Podman {
		return Container{Name: c.Podman.Name, RunAs: c.Podman.RunAs, Engine: c.Podman.Engine}
	}
	return Container{Name: c.Docker.Name, RunAs: c.Docker.RunAs, Engine: c.Docker.Engine}
}

// NetworkBlock returns the network settings for the platform p.
func (c *Config) NetworkBlock(p Platform) envblock.Network {
	if p == Podman {
		return c.Podman.Network
	}
	return c.Docker.Network
}

// HostNetwork reports whether the platform p shares the host's network (network.mode
// host). Every other mode, the empty one included, is written as today's bridge until
// step 2 of the adoption round.
func (c *Config) HostNetwork(p Platform) bool { return c.NetworkBlock(p).Mode == "host" }

func setDefault(p *string, v string) {
	if *p == "" {
		*p = v
	}
}

func setDefaultInt(p *int, v int) {
	if *p == 0 {
		*p = v
	}
}
