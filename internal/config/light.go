package config

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/hafio/go-deploy-utility/containerart/workload"
	"github.com/hafio/go-deploy-utility/envblock"
	"gopkg.in/yaml.v3"
)

// The light load (LoadLight) is every command but validate, deploy and generate. Such a
// command needs only the keys it uses, so a key the file leaves out is not a problem; but
// every value the file holds is still held to its grammar, because a light command writes
// values into artifacts too: `broker remove` and `operator remove` render the manifests
// they pipe into `kubectl delete -f -`, and the container remove renders the compose file
// and the quadlet unit. A value outside its grammar there could add a manifest of its own
// to the deletion. What the light load skips is "state it", the rules across keys and
// this tool's product rules, which Validate asks.

// presentProblems is the module's check of the platform p kept to the values the file
// holds. A problem on a key whose value is empty is the module asking for the key to be
// stated, which the light load does not ask; every other problem is a value outside its
// grammar and is kept. The value is read from the Config at the problem's key: the
// shared keys are the file's own paths (envblocktest pins every key of the module's tree
// to this tool's decoder), so no message text is matched. A key this tool's tree does not
// hold has no value here.
func (c *Config) presentProblems(p Platform) []envblock.Problem {
	ps := c.sharedProblems(p)
	if len(ps) == 0 {
		return nil
	}
	var doc yaml.Node
	if err := doc.Encode(c); err != nil {
		// With no way to tell an empty value, every problem stands.
		return ps
	}
	var out []envblock.Problem
	for _, pr := range ps {
		if present(&doc, pr.Key) {
			out = append(out, pr)
		}
	}
	return out
}

// present reports whether the key path (a.b[2].c) holds a value in the encoded Config: a
// scalar that is neither empty nor null, or a list or mapping with entries.
func present(doc *yaml.Node, key string) bool {
	n := doc
	if n.Kind == yaml.DocumentNode {
		if len(n.Content) == 0 {
			return false
		}
		n = n.Content[0]
	}
	for _, seg := range strings.Split(key, ".") {
		name, rest, _ := strings.Cut(seg, "[")
		if n = child(n, name); n == nil {
			return false
		}
		for rest != "" {
			idx, after, ok := strings.Cut(rest, "]")
			i, err := strconv.Atoi(idx)
			if !ok || err != nil || n.Kind != yaml.SequenceNode || i < 0 || i >= len(n.Content) {
				return false
			}
			n = n.Content[i]
			rest = strings.TrimPrefix(after, "[")
		}
	}
	switch n.Kind {
	case yaml.ScalarNode:
		return n.Value != "" && n.Tag != "!!null"
	case yaml.SequenceNode, yaml.MappingNode:
		return len(n.Content) > 0
	}
	return false
}

// child is the value under name in the mapping n, or nil when n is not a mapping or has
// no such key.
func child(n *yaml.Node, name string) *yaml.Node {
	if n.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(n.Content); i += 2 {
		if n.Content[i].Value == name {
			return n.Content[i+1]
		}
	}
	return nil
}

// validateLightValues is this tool's own grammars over the values the light load holds,
// each one only when present, for the artifacts of the platform p.
func (c *Config) validateLightValues(p Platform) error {
	if p == K8s {
		return c.validateLightK8s()
	}
	return c.validateLightContainer(p)
}

// validateLightK8s holds the values the CR and the operator bundle carry: the operator
// namespace, the two existing Secret names this tool adds, the update strategy, the
// security ids, the Service port names, the values the CR writes bare
// (validateK8sCRValues), every node-affinity operator stated, and the operator image,
// resources, storage sizes and watch namespaces (validateK8sArtifactValues).
func (c *Config) validateLightK8s() error {
	if err := validDNSLabel("kubernetes.operator.namespace", c.K8s.Operator.Namespace); err != nil {
		return err
	}
	if err := c.validateK8sCRValues(); err != nil {
		return err
	}
	if err := validateLightMatchOperators(c.K8s.Placement.NodeAffinity); err != nil {
		return err
	}
	if err := c.validateExistingSecretNames(); err != nil {
		return err
	}
	if s := c.K8s.UpdateStrategy; s != "" {
		if err := validUpdateStrategy(s); err != nil {
			return err
		}
	}
	if err := c.validateK8sIDs(); err != nil {
		return err
	}
	for i, sp := range c.K8s.Service.Ports {
		if sp.Name == "" {
			continue
		}
		if fe := workload.ValidPortName(sp.Name); fe != nil {
			return fe.At("kubernetes.service.ports[" + strconv.Itoa(i) + "].name")
		}
	}
	return c.validateK8sArtifactValues()
}

// validateLightMatchOperators holds every node-affinity operator the file states: the one
// matchExpressions value the CR writes bare (the keys and values are quoted). The rules
// across a term's keys stay with Validate.
func validateLightMatchOperators(na NodeAffinity) error {
	for i, term := range na.Preferred {
		for j, e := range term.Match {
			if e.Operator == "" {
				continue
			}
			field := fmt.Sprintf("kubernetes.placement.nodeAffinity.preferred[%d].match[%d].operator", i, j)
			if err := checkMatchOperator(field, e.Operator); err != nil {
				return err
			}
		}
	}
	for j, e := range na.Required {
		if e.Operator == "" {
			continue
		}
		field := fmt.Sprintf("kubernetes.placement.nodeAffinity.required[%d].operator", j)
		if err := checkMatchOperator(field, e.Operator); err != nil {
			return err
		}
	}
	return nil
}

// validateLightContainer holds the values the compose file and the quadlet unit carry
// beyond the module's keys: the data directory (absolute, which remove --delete-data
// empties), the node names, the monitor's cpuset, the core-dump limit, and the additional
// usernames, which also name the host-side secrets remove deletes.
func (c *Config) validateLightContainer(p Platform) error {
	key := platformKey(p)
	cb := c.ContainerBlock(p)
	if err := validDataDir(key, cb.DataDir); err != nil {
		return err
	}
	for _, f := range []struct{ field, value string }{
		{"redundancy.primary.name", c.Redundancy.Primary.Name},
		{"redundancy.backup.name", c.Redundancy.Backup.Name},
		{"redundancy.monitor.name", c.Redundancy.Monitor.Name},
	} {
		if err := validNodeName(f.field, f.value); err != nil {
			return err
		}
	}
	if s := cb.Resources.MonitorCPUSet; s != "" {
		if fe := workload.ValidCPUSet(s); fe != nil {
			return fe.At(key + ".resources.monitorCpuset")
		}
	}
	for i, u := range c.SEMP.AdditionalUsers {
		if u.Username == "" {
			continue
		}
		if err := checkBrokerUsername(fmt.Sprintf("semp.additionalUsers[%d]", i), u.Username); err != nil {
			return err
		}
	}
	return c.validateContainerArtifactValues(p)
}
