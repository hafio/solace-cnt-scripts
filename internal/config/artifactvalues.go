package config

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/hafio/go-deploy-utility/envblock"
)

// The values in this file reach a rendered artifact as they were written: a quadlet
// unit line, a compose scalar, or the operator bundle and the broker CR. None of those
// sinks can carry a newline -- in a unit file it starts a new key or a new section, so
// `[Service]` plus `ExecStartPre=` becomes a command systemd runs as root; in YAML it
// starts a new key, or with `---` a new document `broker deploy` applies. So each value is
// held to the grammar its consumer actually accepts, which excludes every character that
// could restructure the artifact, rather than to a denylist of the ones known today.
//
// The shared keys -- the image, the time zone, the network ports, the health-check times,
// the memory and the cpuset -- are the shared module's to check (shared.go); what is left
// here is this tool's own keys.

// coreLimitRE is ulimits.core: -1 for unlimited, or a byte count as a plain decimal
// whole number with no sign, unit or leading zero.
var coreLimitRE = regexp.MustCompile(`^(?:-1|0|[1-9][0-9]*)$`)

// validCoreLimit checks ulimits.core against the one spelling docker, podman and
// systemd's LimitCORE= all take -- the -1 is rewritten to infinity for systemd
// (Container.SystemdCoreLimit) -- and that fits the int64 each of them parses it
// into. Anything else -- `unlimited`, a unit suffix, a newline carrying a key of
// its own -- is refused here rather than by the engine at deploy.
func validCoreLimit(field, value string) error {
	if coreLimitRE.MatchString(value) {
		if _, err := strconv.ParseInt(value, 10, 64); err == nil {
			return nil
		}
	}
	return fmt.Errorf("%s is invalid: it must be -1 for unlimited core dumps (the default, and Solace's "+
		"recommendation) or a size in bytes as a plain whole number, such as 0 to write none. It is written "+
		"into the quadlet unit and the compose file as-is", field)
}

// validateContainerArtifactValues checks the core-dump limit, which the quadlet and
// compose renderers write as-is.
func (c *Config) validateContainerArtifactValues(p Platform) error {
	// Empty is what a Config built in code carries; the renderers take ContainerCore
	// for it (Container.CoreLimit).
	if v := c.ContainerBlock(p).Ulimits.Core; v != "" {
		if err := validCoreLimit(platformKey(p)+".ulimits.core", v); err != nil {
			return err
		}
	}
	return nil
}

// k8sQuantityRE is a Kubernetes resource quantity in its everyday spelling: a
// decimal number with an optional decimal (m, k, M, G, T, P, E) or binary (Ki-Ei)
// suffix. Narrower than Kubernetes' own grammar, which also takes a sign and an
// exponent: neither is a size anyone means, and 1e3 is a YAML float besides.
var k8sQuantityRE = regexp.MustCompile(`^(?:[0-9]+(?:\.[0-9]+)?|\.[0-9]+)(?:m|k|M|G|T|P|E|Ki|Mi|Gi|Ti|Pi|Ei)?$`)

// validateK8sArtifactValues checks the Kubernetes values of this tool's own keys written
// as-is into YAML: the operator bundle's image, cpu, memory and watch list (text/template
// substitutes them raw into the manifests `operator deploy` applies alongside the
// operator's cluster-wide RBAC), and the CR's two storage sizes. The operator image is a
// module image reference, held to the module's rules for one.
func (c *Config) validateK8sArtifactValues() error {
	op := c.K8s.Operator
	// The operator has no registry of its own (image.registry is the broker image's, held
	// by the module), so the reference is checked as a name and a tag.
	if ps := (envblock.ImageRef{Name: op.Image.Name, Tag: op.Image.Tag}).Check("kubernetes.operator.image"); len(ps) > 0 {
		return ps[0]
	}
	for _, f := range []struct{ field, value string }{
		{"kubernetes.operator.resources.cpu", op.Resources.CPU},
		{"kubernetes.operator.resources.memory", op.Resources.Memory},
		{"kubernetes.storage.msgNodeSize", c.K8s.Storage.MsgNodeSize},
		{"kubernetes.storage.monNodeSize", c.K8s.Storage.MonNodeSize},
	} {
		if f.value != "" && !k8sQuantityRE.MatchString(f.value) {
			return fmt.Errorf("%s is not a Kubernetes quantity: write a number with an optional unit, like "+
				"500m, 2, 512Mi or 30Gi (no sign, no exponent). It is written into the manifest as-is, where "+
				"anything else would be misread or restructure it", f.field)
		}
	}
	// The same trimming k8s.splitWatch applies, so what is checked is what reaches
	// WATCH_NAMESPACE. Each entry is a namespace, so it is held to the same label
	// rule kubernetes.namespace is.
	for i, ns := range strings.Split(op.WatchNamespaces, ",") {
		if err := validDNSLabel(fmt.Sprintf("kubernetes.operator.watchNamespaces entry %d", i+1),
			strings.TrimSpace(ns)); err != nil {
			return err
		}
	}
	return nil
}
