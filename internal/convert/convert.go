package convert

import (
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/hafio/go-deploy-utility/containercli"
	kubeclient "github.com/hafio/go-deploy-utility/kube"

	"solace/internal/config"
)

// Result is a completed conversion: the YAML env file, the platform section it
// was written for, and every assumption or dropped value worth telling the user
// about.
type Result struct {
	YAML     []byte
	Platform config.Platform
	Warnings []string
}

// Detection markers. A legacy env file has no platform field, so the platform is
// inferred from variables only one bootstrap ever defined. Variables both
// bootstraps share (image, admin, tls, cli scripts, diag dir) are deliberately
// absent from both lists -- they say nothing about the target.
var (
	k8sMarkers = []string{
		"KUBE",
		"SOLBK_NAME", "SOLBK_NS", "SOLBK_STORAGE_MSGNODE", "SOLBK_STORAGE_MONNODE",
		"SOLBK_STORAGECLASS", "SOLBK_MSGNODE_CPU", "SOLBK_MSGNODE_MEM",
		"SOLBK_UPDATE_STRATEGY", "SOLBK_ANTIAFFINITY_NS", "SOLBK_SVR_SECRET",
		"SOLOP_IMAGE", "SOLOP_NS", "SOLOP_CPU", "SOLOP_MEM", "SOLOP_WATCH_NS",
	}
	containerMarkers = []string{
		"SOLBK_NODE_PRI_NAME", "SOLBK_NODE_BKP_NAME", "SOLBK_NODE_MON_NAME",
		"SOLBK_DATA_DIR", "SOLBK_NETWORK_MODE", "SOLBK_SPOOL_MAXUSAGE",
		// SOLBK_SHM_SIZE stays here although its key was removed: this list only
		// detects the platform and never marks a variable mapped, and a file setting
		// it is still unambiguously a container file.
		"SOLBK_REDUNDANCY_PSK", "SOLBK_RUN_USER", "SOLBK_TZ", "SOLBK_SHM_SIZE",
		"CONTAINER_NAME", "CONTAINER_RUNTIME",
		"DOCKER_MODE", "DOCKER_COMPOSE_FILE", "PODMAN_ROOTLESS", "QUADLET_DIR",
	}
	dockerMarkers = []string{"DOCKER_MODE", "DOCKER_COMPOSE_FILE"}
	podmanMarkers = []string{"PODMAN_ROOTLESS", "QUADLET_DIR"}
)

// bashOnly are variables the bootstraps used for their own plumbing. They have
// no YAML equivalent by design, so they are consumed silently rather than
// reported as unmapped.
var bashOnly = []string{
	"ENV_FILE", "EXDIR", "PARAMS", "PARM", "GENONLY", "EMPTY_VAR",
	"RUNTIME_DEFAULT", "SOLBK_IMAGE_REF", "SOLOP_DERIVED_NS", "SYSTEMCTL_USER",
	"QUADLET_WANTEDBY", "SELECT_ENV_FILE", "THIS_HOSTNAME", "THIS_NODETYPE",
	"THIS_ACTIVESTANDBY",
}

// legacyAdminSecretDefault is the admin Secret name the bash tool fell back to when
// SOLBK_USR_SECRET was unset -- the name every legacy Kubernetes deployment that relied
// on the default was built under.
const legacyAdminSecretDefault = "solace-admin-secret"

// secretBehindNote is how a warning ends when the source names a Kubernetes Secret and
// also holds the material it was built from: this tool builds its own Secret from the
// material under a derived name, and the Secret the source names is left in the cluster.
const secretBehindNote = " stays behind in the cluster: delete it by hand once the broker runs on the Secret " +
	"this tool builds"

// Convert parses a legacy bash env file and returns the equivalent YAML.
//
// platform selects which section the platform-specific variables land in; an
// empty platform is detected from the variables present. The conversion never
// fails on an unrecognised variable -- it is reported as a warning so nothing is
// lost silently -- but a malformed array assignment is a hard error, since the
// rest of the file cannot be trusted after one.
func Convert(src []byte, source string, platform config.Platform) (Result, error) {
	v, err := parse(string(src))
	if err != nil {
		return Result{}, fmt.Errorf("parse %s: %w", source, err)
	}
	v.ignore(bashOnly...)

	p, warns := resolvePlatform(v, platform)
	body, mapWarns := emitYAML(v, p, source)
	warns = append(warns, mapWarns...)

	if names := v.unmapped(); len(names) > 0 {
		warns = append(warns, fmt.Sprintf("no YAML equivalent, dropped: %s", strings.Join(names, ", ")))
	}
	if err := validateOutput(body, p); err != nil {
		// "will not load as-is" rather than "is incomplete": the failure is usually a
		// mandatory field the source never set, but it can equally be another value the
		// shared module's check refuses. Both are the same thing to the user -- edit the file
		// before running it -- and the wrapped error names which one it was. (KUBE and
		// CONTAINER_RUNTIME never cause it: a value the client rules refuse is dropped with
		// its own warning.)
		warns = append(warns, fmt.Sprintf("the converted file will not load as-is: %v", err))
	}
	return Result{YAML: []byte(body), Platform: p, Warnings: warns}, nil
}

// resolvePlatform honours an explicit platform, or infers one from the marker
// variables. Every inference that was not clear-cut comes back as a warning, so
// the user can re-run with --platform rather than discover it later.
func resolvePlatform(v *vars, want config.Platform) (config.Platform, []string) {
	if want != "" {
		return want, nil
	}
	k8s, ctr := countMarkers(v, k8sMarkers), countMarkers(v, containerMarkers)
	switch {
	case ctr > 0 && k8s == 0:
		dkr, pod := countMarkers(v, dockerMarkers), countMarkers(v, podmanMarkers)
		switch {
		case pod > 0 && dkr == 0:
			return config.Podman, nil
		case dkr > 0 && pod == 0:
			return config.Docker, nil
		case dkr > 0 && pod > 0:
			return config.Docker, []string{"file carries both docker and podman settings; wrote the docker section (re-run with --platform podman for the other)"}
		}
		return config.Docker, []string{"container env file with no docker- or podman-specific variable; assumed docker (re-run with --platform podman if that is wrong)"}
	case k8s > 0 && ctr == 0:
		return config.K8s, nil
	case k8s > 0 && ctr > 0:
		if ctr > k8s {
			return config.Docker, []string{"file mixes kubernetes and container variables; wrote the docker section (re-run with --platform kubernetes or podman to pick another)"}
		}
		return config.K8s, []string{"file mixes kubernetes and container variables; wrote the kubernetes section (re-run with --platform docker or podman to pick another)"}
	}
	return config.K8s, []string{"no platform-specific variable found; assumed kubernetes (re-run with --platform docker or podman if that is wrong)"}
}

func countMarkers(v *vars, names []string) int {
	n := 0
	for _, name := range names {
		if v.has(name) {
			n++
		}
	}
	return n
}

// validateOutput decodes what was emitted and runs the platform's own defaults
// and validation, so an env file that was already missing mandatory values says
// so at conversion time instead of at the next command.
//
// It decodes STRICTLY, the way config.Load does. A plain yaml.Unmarshal accepts keys
// the real loader rejects, so a converted file carrying one would pass here and fail
// at the operator's next command -- which is the opposite of what this check is for.
func validateOutput(body string, p config.Platform) error {
	c, err := config.DecodeStrict([]byte(body))
	if err != nil {
		return fmt.Errorf("re-reading the generated YAML failed: %w", err)
	}
	c.ApplyDefaults(p)
	return c.Validate(p)
}

// emitYAML writes the YAML document. It reads the parsed variables directly
// rather than round-tripping a config.Config, so a value the source file never
// set stays absent instead of appearing as a zero.
func emitYAML(v *vars, p config.Platform, source string) (string, []string) {
	var warns []string
	// num and boolean take the destination doc because the value has to be
	// looked up (and a bad one warned about) before anything is written.
	num := func(d *doc, key, name string) {
		raw := v.s(name)
		if raw == "" {
			return
		}
		n, err := strconv.Atoi(raw)
		if err != nil {
			warns = append(warns, fmt.Sprintf("%s=%q is not a number, dropped", name, raw))
			return
		}
		d.raw(key + ": " + strconv.Itoa(n))
	}
	boolean := func(d *doc, key, name string) {
		raw := v.s(name)
		if raw == "" {
			return
		}
		b, ok := boolOf(raw)
		if !ok {
			warns = append(warns, fmt.Sprintf("%s=%q is neither true/yes nor false/no, dropped", name, raw))
			return
		}
		d.raw(key + ": " + strconv.FormatBool(b))
	}

	d := &doc{}
	// The source name is the only free-form text in the document. It lands in a
	// comment, where a newline would end the comment and let the rest become
	// document structure, so strip control characters first.
	d.raw("# Generated by `solace-util convert` from " + commentSafe(source) + ".")
	d.raw("# Review before use: secrets are carried over verbatim, and any value the")
	d.raw("# bash bootstrap defaulted rather than the env file setting is absent here")
	d.raw("# (the Go defaults apply instead). See env/sample.yaml for the full schema.")
	d.b.WriteString("\n")

	// The warning has to be appended outside the emit branch: the case worth
	// telling the user about is precisely the one that emits nothing.
	r, redWarns := redundancy(v, p)
	warns = append(warns, redWarns...)
	// One block: the on/off switch, the node table, and the key the group authenticates
	// with. Emitted here rather than split across the document because that is the order
	// the schema reads in, and a converted file should look like one somebody wrote.
	nodeVars := []string{
		"SOLBK_NODE_PRI_NAME", "SOLBK_NODE_PRI_IP", "SOLBK_NODE_BKP_NAME", "SOLBK_NODE_BKP_IP",
		"SOLBK_NODE_MON_NAME", "SOLBK_NODE_MON_IP", "SOLBK_REDUNDANCY_PSK",
	}
	anyNode := false
	for _, name := range nodeVars {
		if v.s(name) != "" {
			anyNode = true
			break
		}
	}
	if r != "" || anyNode {
		d.section("redundancy", func(d *doc) {
			d.kv("enabled", r)
			d.block("primary", func(d *doc) {
				d.kv("name", v.s("SOLBK_NODE_PRI_NAME"))
				d.kv("addr", v.s("SOLBK_NODE_PRI_IP"))
			})
			d.block("backup", func(d *doc) {
				d.kv("name", v.s("SOLBK_NODE_BKP_NAME"))
				d.kv("addr", v.s("SOLBK_NODE_BKP_IP"))
			})
			d.block("monitor", func(d *doc) {
				d.kv("name", v.s("SOLBK_NODE_MON_NAME"))
				d.kv("addr", v.s("SOLBK_NODE_MON_IP"))
			})
			d.kv("psk", v.s("SOLBK_REDUNDANCY_PSK"))
		})
	}
	// SOLBK_TZ was the container timezone; the YAML schema has one cross-platform
	// key, so it lands at the top level for every platform.
	d.kv("timezone", v.s("SOLBK_TZ"))

	// image.registry is a registry host alone now. IMAGEREPO_HOST could carry a path
	// after the host (ghcr.io/solace), which moves to the front of image.name, so the
	// reference stays the same image.
	registry, prefix, _ := strings.Cut(v.s("IMAGEREPO_HOST"), "/")
	name := v.s("SOLBK_IMAGE")
	if prefix != "" && name != "" {
		name = prefix + "/" + name
		warns = append(warns, "IMAGEREPO_HOST carried a path after the registry host; image.registry is the host "+
			"alone, so the path was moved to the front of image.name")
	}
	if prefix != "" && name == "" {
		warns = append(warns, "IMAGEREPO_HOST carried a path after the registry host, but SOLBK_IMAGE is empty, so "+
			"the path was dropped: image.registry is the host alone and the path belongs in front of image.name; "+
			"set image.name to the full path and image name")
	}
	d.section("image", func(d *doc) {
		d.kv("registry", registry)
		d.kv("name", name)
		d.kv("tag", v.s("SOLBK_IMG_TAG"))
		d.kv("user", v.s("IMAGEREPO_USER"))
		d.kv("pass", v.s("IMAGEREPO_PASS"))
	})

	// SOLBK_USR_PASS was a flat "user=password" list with no access level, so the
	// converted users get the least-privileged one and a warning naming the choice --
	// the schema requires the level explicitly, and guessing "admin" here would hand
	// out rights the source never granted.
	converted := 0
	d.section("semp", func(d *doc) {
		// SOLBK_ADM_USER is read so it counts as mapped rather than resurfacing in the
		// unmapped list, but it is never emitted: the schema has no username field. The
		// broker's admin user is `admin` on every platform -- Kubernetes always required
		// it, since the operator reads the fixed username_admin_password key, and the
		// container platforms no longer diverge. A source that named something else gets
		// told, because that IS a behaviour change for the deployment it describes.
		if u := v.s("SOLBK_ADM_USER"); u != "" && u != "admin" {
			warns = append(warns, `SOLBK_ADM_USER="`+u+`" was dropped: the broker admin user is `+
				`always "admin". Any script or client logging in as "`+u+`" must be updated`)
		}
		d.kv("adminPass", v.s("SOLBK_ADM_PASS"))
		d.kv("monitorPass", v.s("SOLBK_MON_PASS"))
		// The list's dashes sit at the key's own indent, as every list this writes.
		for i, entry := range v.l("SOLBK_USR_PASS") {
			user, pass, ok := strings.Cut(entry, "=")
			if !ok || user == "" {
				// The entry is reported by position, never by value: a malformed one
				// is most likely a bare password pasted without its "user=" prefix,
				// so the text itself is the secret: no value in a log line.
				warns = append(warns, fmt.Sprintf("SOLBK_USR_PASS entry %d is not user=password (value withheld), dropped", i))
				continue
			}
			if converted == 0 {
				d.raw("additionalUsers:")
			}
			d.raw("- username: " + scalar(user))
			d.raw("  accessLevel: none")
			d.raw("  password: " + scalar(pass))
			converted++
		}
	})
	if converted > 0 {
		warns = append(warns, "SOLBK_USR_PASS became semp.additionalUsers with accessLevel: none -- "+
			"the bash flow set no access level; give each user the level it actually needs")
	}

	d.section("tls", func(d *doc) {
		d.kv("cert", v.s("SOLBK_TLS_CERT"))
		d.kv("certKey", v.s("SOLBK_TLS_CERTKEY"))
		d.list("cas", v.l("SOLBK_TLS_CERTCAS"))
	})

	d.section("scaling", func(d *doc) {
		num(d, "maxConnections", "SOLBK_SCALING_MAXCONN")
		num(d, "maxQueueMessages", "SOLBK_SCALING_MAXQMSG")
		// One key now, two legacy names for it: the container bootstrap spelled the
		// spool size SOLBK_SPOOL_MAXUSAGE and the k8s one SOLBK_SCALING_MAXPOOL.
		// Read this platform's own first so a file carrying both converts to the
		// value its bootstrap actually used, and say so rather than picking in
		// silence.
		spoolVars := []string{"SOLBK_SPOOL_MAXUSAGE", "SOLBK_SCALING_MAXPOOL"}
		if p == config.K8s {
			spoolVars = []string{"SOLBK_SCALING_MAXPOOL", "SOLBK_SPOOL_MAXUSAGE"}
		}
		pick := spoolVars[1]
		if v.s(spoolVars[0]) != "" {
			pick = spoolVars[0]
			if v.s(spoolVars[1]) != "" {
				warns = append(warns, spoolVars[0]+" and "+spoolVars[1]+" map to the single key "+
					"scaling.maxSpoolUsageMB; "+spoolVars[0]+" was used, the other dropped")
			}
		}
		num(d, "maxSpoolUsageMB", pick)
		num(d, "maxKafkaBridge", "SOLBK_SCALING_MAXKAFKABRIDGE")
		num(d, "maxKafkaConnections", "SOLBK_SCALING_MAXKAFKACONN")
		num(d, "maxBridges", "SOLBK_SCALING_MAXBRIDGE")
		num(d, "maxSubscriptions", "SOLBK_SCALING_MAXSUB")
		num(d, "maxGuaranteedMsgMB", "SOLBK_SCALING_MAXGMSSIZE")
	})

	// The replication: block was rebuilt from scratch for `broker configure
	// data-replication` and describes BOTH sites of a DR pair -- two sites keyed by
	// virtual-router-name, their endpoints, how to reach each one, and which site each
	// VPN is active at. None of that is derivable from three bash variables describing
	// one mate, so carrying them over would emit a block that cannot validate.
	//
	// All three are read into locals FIRST, unconditionally. Reading is what marks a
	// variable as mapped, and folding the reads into the `||` below would short-circuit
	// past the last two whenever REPL_MATE is set -- landing them in the generic
	// "no YAML equivalent, dropped" list instead of the warning that explains them.
	// The warning names all three, since dropping a configured mate silently is exactly
	// the case an operator must not miss.
	replMate, replConnSSL, replPSK := v.s("REPL_MATE"), v.l("REPL_CONN_SSL"), v.s("REPL_PSK")
	if replMate != "" || len(replConnSSL) > 0 || replPSK != "" {
		warns = append(warns, "REPL_MATE/REPL_CONN_SSL/REPL_PSK were NOT carried over: the replication: "+
			"block describes both sites of the pair and needs values this file does not hold. "+
			"Write it by hand -- see the replication: section of `solace-util examples --platform full`")
	}

	// The broker section is platform-neutral: every platform applies these over
	// the broker CLI after deployment, so it is written whatever the target is.
	d.section("broker", func(d *doc) {
		d.kv("cliScriptsDir", v.s("SOLBK_CLISCRIPTS_FOLDER"))
		d.kv("hostDiagnosticDir", v.s("SOLBK_DIAG_DIR"))
		d.list("productKeys", v.l("SOLBK_PRODUCTKEYS"))
		// SOLBK_DOMAINCERT_FOLDER + SOLBK_DOMAINCERT_FILES[CA]=filename named an
		// explicit CA per file, relative to one folder -- exactly what
		// broker.domainCerts.files now holds directly, as CA-NAME: full host
		// path. There is no `dirs` equivalent to emit instead: `dirs` walks a
		// directory and DERIVES a name per file, which would rename every
		// certificate the bash pair named explicitly and would also load any
		// OTHER file the folder happens to contain. Joining folder+filename here
		// keeps both the exact file set and the exact names the source
		// configured.
		if folder, files := v.s("SOLBK_DOMAINCERT_FOLDER"), v.m("SOLBK_DOMAINCERT_FILES"); len(files) > 0 {
			joined := make(map[string]string, len(files))
			for ca, file := range files {
				joined[ca] = joinDomainCertPath(folder, file)
			}
			d.block("domainCerts", func(d *doc) {
				d.pairs("files", joined)
			})
			if folder != "" {
				warns = append(warns, "SOLBK_DOMAINCERT_FOLDER was joined onto each SOLBK_DOMAINCERT_FILES "+
					"entry to make broker.domainCerts.files, whose values are full host paths; "+
					"broker.domainCerts.dirs was left unset")
			}
		} else if folder != "" {
			// A folder with no files named anything to join it onto; nothing was
			// ever read from it, so there is nothing faithful to emit.
			warns = append(warns, "SOLBK_DOMAINCERT_FOLDER was set with no SOLBK_DOMAINCERT_FILES entries, "+
				"so nothing loaded any certificate from it; dropped")
		}
	})

	// KUBE is read on every platform even though only the kubernetes section can
	// carry it. Reading it is what marks it mapped, so a container env file that
	// still defines one -- a leftover, harmless -- converts without reporting it as
	// dropped (TestConvertKubeSilentOnContainerPlatform). Its warnings are about keys only
	// the kubernetes section writes, so they are kept for that platform alone.
	kube, kubeWarns := kubeClient(v)
	if p == config.K8s {
		warns = append(warns, kubeWarns...)
	}

	if p == config.K8s {
		secrets, secretWarns := kubeSecrets(v)
		warns = append(warns, secretWarns...)
		ports, portWarns := servicePorts(v.l("SOLBK_PORTS"))
		warns = append(warns, portWarns...)
		annotations, annWarns := lbAnnotations(v.l("SOLBK_LOADBALANCER_ANOTN"))
		warns = append(warns, annWarns...)
		opImage, opWarns := operatorImage(v.s("SOLOP_IMAGE"))
		warns = append(warns, opWarns...)
		d.sectionMarker("kubernetes", func(d *doc) {
			d.kv("cli", kube.cli)
			d.kv("contextFile", kube.contextFile)
			d.kv("context", kube.context)
			d.kv("name", v.s("SOLBK_NAME"))
			d.kv("namespace", v.s("SOLBK_NS"))
			d.block("secrets", func(d *doc) {
				for _, k := range []struct{ key, name string }{
					{"credentials", secrets.credentials},
					{"tls", secrets.tls},
					{"imagePull", secrets.imagePull},
				} {
					d.block(k.key, func(d *doc) { d.kv("existing", k.name) })
				}
			})
			d.kv("updateStrategy", v.s("SOLBK_UPDATE_STRATEGY"))
			d.kv("serviceAccount", v.s("SOLBK_SVC_ACCOUNT"))
			d.block("storage", func(d *doc) {
				d.kv("class", v.s("SOLBK_STORAGECLASS"))
				d.kv("msgNodeSize", v.s("SOLBK_STORAGE_MSGNODE"))
				d.kv("monNodeSize", v.s("SOLBK_STORAGE_MONNODE"))
			})
			d.block("resources", func(d *doc) {
				// cpu has no key, so carrying the value over would only fail the load
				// later; it is dropped here with the reason named. The read still happens
				// so the variable counts as mapped rather than resurfacing in the
				// unmapped list.
				if v.s("SOLBK_MSGNODE_CPU") != "" {
					warns = append(warns, `SOLBK_MSGNODE_CPU is not supported: broker CPU is fixed by the scaling `+
						`tier and derived from scaling.maxConnections, so it was omitted. `+
						`Check that SOLBK_SCALING_MAXCONN names the tier you sized for`)
				}
				d.kv("memory", v.s("SOLBK_MSGNODE_MEM"))
			})
			d.block("operator", func(d *doc) {
				d.block("image", func(d *doc) {
					d.kv("name", opImage.name)
					d.kv("tag", opImage.tag)
				})
				d.kv("namespace", v.s("SOLOP_NS"))
				d.kv("watchNamespaces", v.s("SOLOP_WATCH_NS"))
				boolean(d, "watchBrokerNamespace", "SOLOP_WATCH_SOLBK_NS")
				d.block("resources", func(d *doc) {
					d.kv("cpu", v.s("SOLOP_CPU"))
					d.kv("memory", v.s("SOLOP_MEM"))
				})
			})
			d.block("placement", func(d *doc) {
				d.list("tolerationsPrimary", v.l("SOLBK_NODETOL_PRI"))
				d.list("tolerationsBackup", v.l("SOLBK_NODETOL_BKP"))
				d.list("tolerationsMonitor", v.l("SOLBK_NODETOL_MON"))
				d.list("labelsPrimary", v.l("SOLBK_NODELABEL_PRI"))
				d.list("labelsBackup", v.l("SOLBK_NODELABEL_BKP"))
				d.list("labelsMonitor", v.l("SOLBK_NODELABEL_MON"))
				d.list("antiAffinityNamespaces", v.l("SOLBK_ANTIAFFINITY_NS"))
				num(d, "antiAffinityWeight", "SOLBK_ANTIAFFINITY_WT")
			})
			// The Service: its MetalLB keys, its annotations and its ports. SOLBK_PORTS
			// means "name=containerPort[:servicePort][/proto]" for k8s and
			// "host:container" for the container platforms, so it is read under exactly
			// one of them.
			d.block("service", func(d *doc) {
				d.block("loadBalancer", func(d *doc) {
					d.kv("ip", v.s("SOLBK_LOADBALANCER_IP"))
					d.kv("ipPool", v.s("SOLBK_IPPOOL"))
				})
				d.pairs("annotations", annotations)
				if len(ports) > 0 {
					d.raw("ports:")
					for _, sp := range ports {
						d.raw("- name: " + scalar(sp.name))
						d.raw("  port: " + strconv.Itoa(sp.port))
						if sp.targetPort != 0 {
							d.raw("  targetPort: " + strconv.Itoa(sp.targetPort))
						}
						d.kv("  protocol", sp.protocol)
					}
				}
			})
		})
	}

	if p.IsContainer() {
		// IMAGEREPO_SECRET and SOLBK_SVR_SECRET named Kubernetes Secret objects,
		// which have no container analog (registry login uses image.user/pass; TLS
		// is delivered as files). Reading them here is what marks a leftover in a
		// container env file as mapped, so it is dropped with the reason named
		// instead of resurfacing in the generic unmapped list.
		for _, sec := range []struct{ name, target string }{
			{"IMAGEREPO_SECRET", "kubernetes.secrets.imagePull.existing"},
			{"SOLBK_SVR_SECRET", "kubernetes.secrets.tls.existing"},
		} {
			if v.s(sec.name) != "" {
				warns = append(warns, sec.name+" names a Kubernetes Secret ("+sec.target+
					"), which has no "+string(p)+" equivalent -- dropped")
			}
		}
		// CONTAINER_RUNTIME named the engine binary. docker.cli and podman.cli take any single
		// program, so a value that is one is written as the platform's cli. The name of the
		// other engine, or a value the client rules refuse (two words, a wrapper such as sudo),
		// has no home: the default is left and the warning says what to do.
		cli := ""
		if rt := strings.TrimSpace(v.s("CONTAINER_RUNTIME")); rt != "" {
			engine := containercli.Docker
			if p == config.Podman {
				engine = containercli.Podman
			}
			other := containercli.Podman
			if p == config.Podman {
				other = containercli.Docker
			}
			switch err := (containercli.Config{Engine: engine, CLI: rt}).Check(); {
			case rt == string(other):
				warns = append(warns, fmt.Sprintf("CONTAINER_RUNTIME=%q names the %s engine, but this file is "+
					"converted for %s, so it was dropped -- the %s key takes the program of %s's own commands",
					rt, other, p, string(p)+".cli", p))
			case err != nil:
				warns = append(warns, fmt.Sprintf("CONTAINER_RUNTIME=%q cannot be the %s.cli key (one program, "+
					"no arguments, no privilege-escalation wrapper), so it was dropped -- put a program on PATH "+
					"that runs what you need (a link, or a two-line script)", rt, p))
			default:
				cli = rt
			}
		}
		d.sectionMarker(string(p), func(d *doc) {
			d.kv("cli", cli)
			if p == config.Docker {
				// docker.mode was removed along with run mode: docker deploys through
				// compose and nothing else, so there is no key left to carry the value
				// into. The read still happens so the variable counts as mapped rather
				// than resurfacing in the unmapped list.
				if strings.EqualFold(strings.TrimSpace(v.s("DOCKER_MODE")), "run") {
					warns = append(warns, `DOCKER_MODE="run" is not supported: docker deploys through compose only, `+
						`so it was dropped. Set docker.compose if this host uses the standalone docker-compose binary`)
				}
				// docker.composeFile was retired the same way: the compose file goes to
				// compose on stdin and is never written, so there is no path to carry. The
				// read still happens so the variable counts as mapped, and a value says
				// that it is no longer used.
				if f := strings.TrimSpace(v.s("DOCKER_COMPOSE_FILE")); f != "" {
					warns = append(warns, fmt.Sprintf("DOCKER_COMPOSE_FILE=%q is not used: the compose file is "+
						"fed to compose on stdin and never written to disk, so it was dropped", f))
				}
			} else {
				// podman.rootless became podman.rootful and the default flipped with it:
				// rootless is the default now, and the legacy default was rootful. So a
				// converted file asks for the rootful engine whenever the source did,
				// by saying PODMAN_ROOTLESS=false or by leaving it unset, and says
				// nothing for PODMAN_ROOTLESS=true. Either way it keeps its meaning.
				rootless := false
				if raw := v.s("PODMAN_ROOTLESS"); raw != "" {
					b, ok := boolOf(raw)
					if !ok {
						warns = append(warns, fmt.Sprintf("PODMAN_ROOTLESS=%q is neither true/yes nor false/no, "+
							"read as false (rootful)", raw))
					}
					rootless = b
				}
				if !rootless {
					d.raw("rootful: true")
				}
				// The quadlet directory follows from podman.rootful now, and has no key.
				if dir := strings.TrimSpace(v.s("QUADLET_DIR")); dir != "" {
					warns = append(warns, fmt.Sprintf("QUADLET_DIR=%q has no key: the quadlet directory follows "+
						"from podman.rootful (/etc/containers/systemd rootful, ~/.config/containers/systemd "+
						"rootless), so it was dropped", dir))
				}
			}
			d.kv("name", v.s("CONTAINER_NAME"))
			d.kv("runAs", v.s("SOLBK_RUN_USER"))
			d.block("network", func(d *doc) {
				d.kv("mode", v.s("SOLBK_NETWORK_MODE"))
				d.list("ports", v.l("SOLBK_PORTS"))
			})
			d.kv("dataDir", v.s("SOLBK_DATA_DIR"))
			// No cpuset: nothing in the bootstraps named one, so a converted file
			// takes the scaling tier's default range.
			//
			// ulimits.core is the one limit still configurable, so it carries over
			// as written; Load then holds it to -1 or a byte count, naming the key.
			d.block("ulimits", func(d *doc) {
				d.kv("core", v.s("SOLBK_ULIMIT_CORE"))
			})
			// shmSize and the nofile and memlock ulimits became fixed constants, so
			// there is no key left to carry a value into -- emitting one would produce
			// a file that fails to load naming a key this tool had just written. Each
			// variable is still READ so it counts as mapped rather than resurfacing in
			// the generic unmapped list, the same shape as DOCKER_MODE above.
			for _, r := range []struct{ name, key, fixed string }{
				{"SOLBK_SHM_SIZE", "shmSize", config.ContainerShmSize},
				{"SOLBK_ULIMIT_NOFILE", "ulimits.nofile", config.ContainerNoFile()},
				{"SOLBK_ULIMIT_MEMLOCK", "ulimits.memlock", config.ContainerMemLock},
			} {
				if got := v.s(r.name); got != "" {
					warns = append(warns, fmt.Sprintf("%s is not supported: %s has no key and is fixed "+
						"at %s, so it was dropped (the source set %q)", r.name, r.key, r.fixed, got))
				}
			}
		})

	}
	return d.b.String(), warns
}

// kubeCLI is the kubernetes client block a KUBE value converts to: the program, the
// kubeconfig file and the context.
type kubeCLI struct{ cli, contextFile, context string }

// kubeClient resolves the bash KUBE variable to kubernetes.cli, contextFile and context.
// KUBE was the cluster CLI, expanded unquoted so it could carry a whole profile
// (`kubectl --kubeconfig <file>`, bash/env/customer-sample:7) rather than just a binary
// name. The schema now has the three keys, and answer 7A maps KUBE to them:
//
//	oc                            cli: oc
//	kubectl --kubeconfig <file>   cli: kubectl, contextFile: <file>
//	kubectl --context <name>      cli: kubectl, context: <name>
//	/opt/bin/kubectl              cli: /opt/bin/kubectl
//	anything else                 cli: kubectl, and a warning naming what was dropped
//
// The program is any single one the client rules take (`oc`, `/opt/bin/kubectl`); a
// privilege-escalation wrapper (`sudo kubectl`) is refused, as is a wrapper that was two
// words (`microk8s kubectl`), and another flag has no key either: the file then gets the
// plain kubectl and the warning says to put a kubectl on PATH that does what the old value
// did.
//
// It is read unconditionally, even on a container platform, so the variable is
// consumed silently there instead of being reported unmapped.
//
// KUBE="echo" (bash/env/sample:7) was the bash trick for seeing what would run.
// Carried over it would turn every cluster call into a no-op whose stdout the
// output-parsing steps then misread -- worse than dropping it -- so it yields a warning
// and no value. The replacement is `generate`, which renders the artifact a command would
// apply instead of faking the command away.
func kubeClient(v *vars) (kubeCLI, []string) {
	kube := strings.TrimSpace(v.s("KUBE"))
	if kube == "" {
		return kubeCLI{}, nil
	}
	if strings.EqualFold(kube, "echo") {
		return kubeCLI{}, []string{`KUBE="echo" was the bash trick for previewing commands, dropped -- ` +
			`use "solace-util generate <target>" to see the artifact a command would apply`}
	}
	words := strings.Fields(kube)
	out := kubeCLI{cli: words[0]}
	// Any single program the client rules take is the cli; two words such as
	// `microk8s kubectl` fail below, where the second word is no flag.
	ok := (kubeclient.Config{CLI: words[0]}).Check() == nil
	for i := 1; ok && i < len(words); i++ {
		flag, val, inline := strings.Cut(words[i], "=")
		if !inline {
			if i+1 >= len(words) {
				ok = false
				break
			}
			i++
			val = words[i]
		}
		switch {
		case flag == "--kubeconfig" && out.contextFile == "":
			out.contextFile = val
		case flag == "--context" && out.context == "":
			out.context = val
		default:
			ok = false
		}
	}
	if !ok {
		// The value is a command line from the operator's own file, not a secret, so it is
		// named: the warning is only useful if it says what to rebuild.
		return kubeCLI{cli: "kubectl"}, []string{fmt.Sprintf("KUBE=%q has no home in kubernetes.cli, contextFile "+
			"and context: wrote cli: kubectl and dropped the rest -- put a kubectl on PATH that does what the old "+
			"value did (a link, or a two-line script for a wrapper such as microk8s kubectl)", kube)}
	}
	return out, nil
}

// legacySecrets is what kubeSecrets resolves the three Secret-name variables to: the
// names written as kubernetes.secrets.<kind>.existing, each empty when the file holds the
// material instead.
type legacySecrets struct{ credentials, tls, imagePull string }

// kubeSecrets maps the three Secret names of the bash file -- SOLBK_USR_SECRET (or its
// alias SOLBK_ADM_SECRET) for the admin credentials, SOLBK_SVR_SECRET for TLS,
// IMAGEREPO_SECRET for the image pull -- to kubernetes.secrets.<kind>.existing.
//
// This tool builds each Secret from the material in the file under a derived name, or
// uses the one named in existing, never both. So a source that holds the material as well
// as a name keeps the material, and the name is dropped with a warning that the Secret the source names
// stays behind in the cluster (answer C2). A name with no material behind it is the
// Secret the broker runs with, and is written as existing.
//
// The admin name has one more case: the bash tool defaulted it to solace-admin-secret
// when SOLBK_USR_SECRET was unset. A legacy deployment that relied on it was built under
// that name, so with no admin password in the file the converted one keeps pointing at it.
func kubeSecrets(v *vars) (legacySecrets, []string) {
	var out legacySecrets
	var warns []string
	adminSecret := v.s("SOLBK_USR_SECRET")
	if alias := v.s("SOLBK_ADM_SECRET"); alias != "" {
		if adminSecret == "" {
			adminSecret = alias
		} else if alias != adminSecret {
			warns = append(warns, fmt.Sprintf("SOLBK_ADM_SECRET=%q and SOLBK_USR_SECRET=%q disagree; "+
				"kept SOLBK_USR_SECRET (the canonical name)", alias, adminSecret))
		}
	}
	if v.s("SOLBK_ADM_PASS") != "" {
		if adminSecret == "" {
			adminSecret = legacyAdminSecretDefault
		}
		warns = append(warns, fmt.Sprintf("SOLBK_ADM_PASS was written as semp.adminPass, so this tool builds the "+
			"credentials Secret as <kubernetes.name>-admin; the Secret the source names %q%s", adminSecret, secretBehindNote))
	} else {
		if adminSecret == "" {
			adminSecret = legacyAdminSecretDefault
		}
		out.credentials = adminSecret
	}
	if name := v.s("SOLBK_SVR_SECRET"); name != "" {
		if v.s("SOLBK_TLS_CERT") != "" || v.s("SOLBK_TLS_CERTKEY") != "" {
			warns = append(warns, fmt.Sprintf("SOLBK_TLS_CERT and SOLBK_TLS_CERTKEY were written as tls.cert and "+
				"tls.certKey, so this tool builds the TLS Secret as <kubernetes.name>-tls; the Secret the source names %q%s",
				name, secretBehindNote))
		} else {
			out.tls = name
		}
	}
	if name := v.s("IMAGEREPO_SECRET"); name != "" {
		if v.s("IMAGEREPO_USER") != "" || v.s("IMAGEREPO_PASS") != "" {
			warns = append(warns, fmt.Sprintf("IMAGEREPO_USER and IMAGEREPO_PASS were written as image.user and "+
				"image.pass, so this tool builds the image-pull Secret as <kubernetes.name>-image-pull; the old "+
				"Secret %q%s", name, secretBehindNote))
		} else {
			out.imagePull = name
		}
	}
	return out, warns
}

// servicePort is one kubernetes.service.ports entry as the converter writes it.
type servicePort struct {
	name             string
	port, targetPort int
	protocol         string
}

// servicePorts converts the k8s SOLBK_PORTS entries, "name=containerPort[:servicePort]
// [/proto]", to kubernetes.service.ports: port is the Service's port (the servicePort, or
// the container port when there is none) and targetPort the container's, written only
// when it differs. The protocol is upper-cased, the one spelling the schema takes. An
// entry that is not that shape is dropped by position with a warning.
func servicePorts(entries []string) ([]servicePort, []string) {
	var out []servicePort
	var warns []string
	for i, entry := range entries {
		name, rest, ok := strings.Cut(entry, "=")
		proto := ""
		if j := strings.LastIndex(rest, "/"); j >= 0 {
			proto = strings.ToUpper(rest[j+1:])
			rest = rest[:j]
		}
		container, service, split := strings.Cut(rest, ":")
		if !split {
			service = container
		}
		c, errC := strconv.Atoi(container)
		sp, errS := strconv.Atoi(service)
		if !ok || name == "" || errC != nil || errS != nil {
			warns = append(warns, fmt.Sprintf("SOLBK_PORTS entry %d is not name=containerPort[:servicePort][/proto], "+
				"dropped", i))
			continue
		}
		e := servicePort{name: name, port: sp, protocol: proto}
		if c != sp {
			e.targetPort = c
		}
		out = append(out, e)
	}
	return out, warns
}

// lbAnnotations converts SOLBK_LOADBALANCER_ANOTN's "key: value" entries to the
// kubernetes.service.annotations map. An entry with no key is dropped by position.
func lbAnnotations(entries []string) (map[string]string, []string) {
	out := map[string]string{}
	var warns []string
	for i, entry := range entries {
		k, val, ok := strings.Cut(entry, ":")
		k = strings.TrimSpace(k)
		if !ok || k == "" {
			warns = append(warns, fmt.Sprintf("SOLBK_LOADBALANCER_ANOTN entry %d is not \"key: value\", dropped", i))
			continue
		}
		out[k] = strings.TrimSpace(val)
	}
	return out, warns
}

// imageRef is a kubernetes.operator.image block as the converter writes it. The registry
// is read from SOLOP_IMAGE only to be reported: the operator has no registry key, and its
// image is always behind image.registry.
type imageRef struct{ registry, name, tag string }

// operatorImage splits SOLOP_IMAGE, one reference string, into the registry, name and tag.
// The first path part is the registry when it holds a '.' or a ':' or is localhost, the rule
// docker itself applies; a digest becomes the tag, which the schema reads as a digest when
// it starts with sha256:. Only the name and the tag are written (kubernetes.operator.image
// has no registry key), so a registry is dropped with a warning that says where it goes.
func operatorImage(ref string) (imageRef, []string) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return imageRef{}, nil
	}
	var out imageRef
	var warns []string
	rest := ref
	if first, after, ok := strings.Cut(rest, "/"); ok &&
		(strings.ContainsAny(first, ".:") || first == "localhost") {
		out.registry, rest = first, after
		warns = append(warns, "SOLOP_IMAGE names the registry "+first+", which was omitted: the operator image is "+
			"always pulled from image.registry, so state that registry there (the broker image's, with its "+
			"account) and keep kubernetes.operator.image to the name and the tag")
	}
	if name, digest, ok := strings.Cut(rest, "@"); ok {
		out.name, out.tag = name, digest
		return out, warns
	}
	if j := strings.LastIndex(rest, ":"); j >= 0 {
		out.name, out.tag = rest[:j], rest[j+1:]
		return out, warns
	}
	out.name = rest
	return out, append(warns, "SOLOP_IMAGE has no tag; kubernetes.operator.image.tag was left unset, so this tool's "+
		"default operator tag applies")
}

// redundancy normalises the two bash spellings: the k8s bootstrap wrote
// true/false, the container bootstrap yes/no. Anything else passes through
// unchanged so Validate rejects it loudly rather than the converter guessing.
//
// An unset value emits no key, so this CLI's own default (standalone) applies.
// That matches the legacy k8s bootstrap, which also defaulted to standalone, but
// it inverts the container bootstrap, which defaulted to HA -- so a container
// source with the variable unset gets that divergence called out rather than
// quietly converting a three-broker group into a single broker.
func redundancy(v *vars, p config.Platform) (string, []string) {
	raw := strings.TrimSpace(v.s("SOLBK_REDUNDANCY"))
	switch strings.ToLower(raw) {
	case "":
		if p.IsContainer() {
			return "", []string{"SOLBK_REDUNDANCY is unset: the container bootstrap defaulted it to yes (HA), " +
				"but this CLI defaults to standalone -- set `redundancy.enabled: true` in the output if this host is part of a redundancy group"}
		}
		return "", nil
	}
	// boolOf owns the true/false spellings the bootstraps used, so this cannot come to
	// accept a word the rest of the converter does not.
	if b, ok := boolOf(raw); ok {
		return strconv.FormatBool(b), nil
	}
	return raw, []string{fmt.Sprintf("SOLBK_REDUNDANCY=%q is neither yes/true nor no/false; copied as-is", raw)}
}

// boolOf parses the true/false spellings the bootstraps used.
func boolOf(s string) (bool, bool) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "true", "yes":
		return true, true
	case "false", "no":
		return false, true
	}
	return false, false
}

// --- YAML emitter -----------------------------------------------------------

// doc builds the YAML document. Every writer skips an empty value, and a block
// whose body came out empty is omitted entirely, so the output carries only what
// the source file actually set.
type doc struct {
	b      strings.Builder
	indent int
}

func (d *doc) pad() string { return strings.Repeat("  ", d.indent) }

func (d *doc) raw(line string) { d.b.WriteString(d.pad() + line + "\n") }

func (d *doc) kv(key, val string) {
	if val == "" {
		return
	}
	d.raw(key + ": " + scalar(val))
}

func (d *doc) list(key string, vals []string) {
	if len(vals) == 0 {
		return
	}
	d.raw(key + ":")
	for _, val := range vals {
		d.raw("- " + scalar(val))
	}
}

func (d *doc) pairs(key string, m map[string]string) {
	if len(m) == 0 {
		return
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys) // deterministic output from a Go map
	d.raw(key + ":")
	for _, k := range keys {
		d.raw("  " + scalar(k) + ": " + scalar(m[k]))
	}
}

// block writes a nested mapping, or nothing when it has no content.
func (d *doc) block(key string, fill func(*doc)) {
	sub := &doc{indent: d.indent + 1}
	fill(sub)
	if sub.b.Len() == 0 {
		return
	}
	d.raw(key + ":")
	d.b.WriteString(sub.b.String())
}

// section is a top-level block, separated from what precedes it by a blank line.
func (d *doc) section(key string, fill func(*doc)) { d.topBlock(key, fill, false) }

// sectionMarker is section for the target platform's own block, which is written
// even when the source set nothing under it. The platform sections are what
// config.DetectPlatforms reads to decide which platform an env file describes, so
// omitting an empty one would convert a working bash file into a YAML file the
// tool then refuses to load for want of a platform.
func (d *doc) sectionMarker(key string, fill func(*doc)) { d.topBlock(key, fill, true) }

// topBlock writes one top-level section; block, just above, is the nested-key writer.
// keepEmpty is the whole difference between the two callers above: an ordinary section
// with nothing in it is omitted, while the target platform's own section is written as
// `key: {}`.
func (d *doc) topBlock(key string, fill func(*doc), keepEmpty bool) {
	sub := &doc{indent: d.indent + 1}
	fill(sub)
	if sub.b.Len() == 0 && !keepEmpty {
		return
	}
	if s := d.b.String(); s != "" && !strings.HasSuffix(s, "\n\n") {
		d.b.WriteString("\n")
	}
	if sub.b.Len() == 0 {
		d.raw(key + ": {}")
		return
	}
	d.raw(key + ":")
	d.b.WriteString(sub.b.String())
}

// bareRE matches the values safe to emit unquoted: a letter, then letters,
// digits, and the separators that carry no YAML meaning.
var bareRE = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_.-]*$`)

// ambiguous are the plain scalars a YAML reader could take for a bool or null.
var ambiguous = map[string]bool{
	"y": true, "n": true, "yes": true, "no": true, "true": true, "false": true,
	"on": true, "off": true, "null": true, "nil": true,
}

// commentSafe makes a value safe to embed in a YAML comment line by replacing
// every control character with a space, so nothing can break out of the comment.
func commentSafe(s string) string {
	return strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return ' '
		}
		return r
	}, s)
}

// joinDomainCertPath joins the legacy SOLBK_DOMAINCERT_FOLDER onto one
// SOLBK_DOMAINCERT_FILES filename, in the shape the bash CLI script actually
// read it: folder + "/" + filename (bash/052-load-domain-certs.sh). Forward
// slash always, never filepath.Join -- the bash variables carry no notion of
// which OS conversion runs on, and every other path this converter emits is
// forward-slash already.
func joinDomainCertPath(folder, file string) string {
	if folder == "" {
		return file
	}
	return strings.TrimRight(folder, "/") + "/" + file
}

// scalar renders a string value, quoting anything a YAML reader could misread as
// a number, bool, null, comment, or structure.
func scalar(s string) string {
	if bareRE.MatchString(s) && !ambiguous[strings.ToLower(s)] {
		return s
	}
	return `"` + scalarEscaper.Replace(s) + `"`
}

// scalarEscaper escapes what a YAML double-quoted scalar cannot carry raw: the quote
// and backslash, and EVERY control character -- not only the three with a short
// spelling. A bash file can hold an ANSI escape inside a password, and passed through
// unescaped it is invalid YAML at best and a terminal control sequence at worst.
var scalarEscaper = func() *strings.Replacer {
	pairs := []string{`\`, `\\`, `"`, `\"`, "\n", `\n`, "\t", `\t`, "\r", `\r`}
	for r := rune(0); r < 0x20; r++ {
		if r == '\n' || r == '\t' || r == '\r' {
			continue
		}
		pairs = append(pairs, string(r), fmt.Sprintf(`\x%02x`, r))
	}
	pairs = append(pairs, "\x7f", `\x7f`)
	return strings.NewReplacer(pairs...)
}()
