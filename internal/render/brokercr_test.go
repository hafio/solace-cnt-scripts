package render

import (
	"strings"
	"testing"

	"github.com/hafio/go-deploy-utility/containerart/artifacttest"
	"github.com/hafio/go-deploy-utility/envblock"

	"solace/internal/config"
)

// clearIDs leaves all four security ids unset, as an env file that states none does.
func clearIDs(c *config.Config) {
	c.K8s.SecurityContext = config.PodSecurity{}
	c.K8s.ContainerSecurity = config.ContainerSecurity{}
}

// TestUnsetSecurityIdsAreFilled: an env file that states no id gets the operator's own pair
// written out, 1000001 and 1000002, in both blocks, so the artifact states what the pods run
// as. The word default on a pair writes no block (TestSecurityIdsWrittenAsDefaultAreOmitted).
func TestUnsetSecurityIdsAreFilled(t *testing.T) {
	c := load(t, config.K8s)
	clearIDs(c)
	cr := string(mustCR(t, c))
	for _, want := range []string{
		"  securityContext:\n    runAsUser: 1000001\n    fsGroup: 1000002\n",
		"  brokerContainerSecurity:\n    runAsUser: 1000001\n    runAsGroup: 1000002\n",
	} {
		if !strings.Contains(cr, want) {
			t.Errorf("an unset pair should be filled, want %q in:\n%s", want, cr)
		}
	}
}

// TestSpreadSetsTheBuiltInAntiAffinityTerm: kubernetes.placement.spread none writes no term,
// preferred (the default) a preferred term with the weight, and required a required term
// with none; both name the broker label and the namespaces the file holds.
func TestSpreadSetsTheBuiltInAntiAffinityTerm(t *testing.T) {
	render := func(spread string) string {
		c := load(t, config.K8s)
		c.K8s.Placement.Spread = spread
		c.K8s.Placement.AntiAffinityNS = []string{"solace"}
		c.K8s.Placement.AntiAffinityWeight = 100
		return string(mustCR(t, c))
	}

	none := render("none")
	for _, unwanted := range []string{"podAntiAffinity", "nodeAssignment"} {
		if strings.Contains(none, unwanted) {
			t.Errorf("spread none must write no %s:\n%s", unwanted, none)
		}
	}

	preferred := render("preferred")
	for _, want := range []string{
		"podAntiAffinity:\n",
		"preferredDuringSchedulingIgnoredDuringExecution:\n",
		"weight: 100\n",
		"topologyKey: \"kubernetes.io/hostname\"\n",
		"\"app.kubernetes.io/name\": \"pubsubpluseventbroker\"\n",
		"namespaces:\n",
	} {
		if !strings.Contains(preferred, want) {
			t.Errorf("spread preferred should carry %q:\n%s", want, preferred)
		}
	}
	if strings.Contains(preferred, "requiredDuringScheduling") {
		t.Errorf("spread preferred must write no required term:\n%s", preferred)
	}

	required := render("required")
	if !strings.Contains(required, "requiredDuringSchedulingIgnoredDuringExecution:\n") ||
		strings.Contains(required, "preferredDuringScheduling") || strings.Contains(required, "weight:") {
		t.Errorf("spread required should write one required term and no weight:\n%s", required)
	}
	if !strings.Contains(required, "topologyKey: \"kubernetes.io/hostname\"\n") {
		t.Errorf("spread required should spread across hosts:\n%s", required)
	}
}

// TestSpreadNoneKeepsTheConfiguredTerms: with spread none the env file's own pod anti-affinity
// terms are the only ones written, and the nodeAssignment block still appears for them.
func TestSpreadNoneKeepsTheConfiguredTerms(t *testing.T) {
	c := load(t, config.K8s)
	c.K8s.Placement.Spread = "none"
	c.K8s.Placement.PodAntiAffinity = []config.PodAffinityTerm{{
		TopologyKey: "topology.kubernetes.io/zone",
		MatchLabels: map[string]string{"app": "gateway"},
	}}
	cr := string(mustCR(t, c))
	if !strings.Contains(cr, "topologyKey: \"topology.kubernetes.io/zone\"\n") ||
		strings.Contains(cr, "kubernetes.io/hostname") {
		t.Errorf("only the configured term should be written under spread none:\n%s", cr)
	}
}

// TestBrokerCRCarriesOwnership: the CR carries the module's ownership labels with the
// instance kubernetes.name, the lib annotation, and the tool's version annotation when the
// command line stamped one; the version is left out when none was.
func TestBrokerCRCarriesOwnership(t *testing.T) {
	c := load(t, config.K8s)
	cr := string(mustCR(t, c))
	artifacttest.AssertKubernetesOwnership(t, "broker CR", cr, Owner(c.K8s.Name, ""))
	if strings.Contains(cr, "deploy.solace.com/version") {
		t.Errorf("no tool version stamped, so no version annotation:\n%s", cr)
	}

	c.SetToolVersion("v1.2.3")
	cr = string(mustCR(t, c))
	artifacttest.AssertKubernetesOwnership(t, "broker CR with a version", cr, Owner(c.K8s.Name, "v1.2.3"))
	if !strings.Contains(cr, "\"deploy.solace.com/version\": \"v1.2.3\"") {
		t.Errorf("the stamped version should be the annotation:\n%s", cr)
	}
}

// TestBrokerRefsNamesTheResourceAlone: a delete is the resource by kind, name and namespace,
// with none of the keys of its spec.
func TestBrokerRefsNamesTheResourceAlone(t *testing.T) {
	c := load(t, config.K8s)
	got, err := BrokerRefs(c)
	if err != nil {
		t.Fatalf("BrokerRefs: %v", err)
	}
	s := string(got)
	for _, want := range []string{"kind: \"PubSubPlusEventBroker\"\n", "name: \"" + c.K8s.Name + "\"\n",
		"namespace: \"" + c.K8s.Namespace + "\"\n"} {
		if !strings.Contains(s, want) {
			t.Errorf("the refs should carry %q:\n%s", want, s)
		}
	}
	for _, unwanted := range []string{"spec:", "image:", c.SEMP.AdminPass} {
		if unwanted != "" && strings.Contains(s, unwanted) {
			t.Errorf("the refs must not carry %q:\n%s", unwanted, s)
		}
	}
}

// TestBrokerCRReturnsTheModulesProblems: a resource name the module refuses stops the render
// with the problems as one list, and nothing is written.
func TestBrokerCRReturnsTheModulesProblems(t *testing.T) {
	c := load(t, config.K8s)
	c.K8s.Name = "Bad_Name"
	got, err := BrokerCR(c)
	if err == nil || got != nil {
		t.Fatalf("a bad kubernetes.name must be refused, got %q, %v", got, err)
	}
	if !strings.HasPrefix(err.Error(), "the broker custom resource cannot be written: the shared module found ") {
		t.Errorf("the error should lead with the artifact and the count:\n%v", err)
	}
	if refs, err := BrokerRefs(c); err == nil || refs != nil {
		t.Errorf("a delete of a bad name must be refused too, got %q, %v", refs, err)
	}
}

// TestSecurityIdNodeIsANumberWhenItCanBe: an id that is a plain number is written as one;
// anything else (only a Config built in code gets here) is written as text for the cluster
// to refuse, never dropped.
func TestSecurityIdNodeIsANumberWhenItCanBe(t *testing.T) {
	c := load(t, config.K8s)
	c.K8s.SecurityContext = config.PodSecurity{
		SecurityContext: envblock.SecurityContext{RunAsUser: "1000", FSGroup: "twelve"},
	}
	c.K8s.ContainerSecurity = config.ContainerSecurity{}
	cr := string(mustCR(t, c))
	if !strings.Contains(cr, "    runAsUser: 1000\n    fsGroup: \"twelve\"\n") {
		t.Errorf("a number is a number and anything else is text:\n%s", cr)
	}
}

// TestBrokerCRDefaults: an unset pull policy is the IfNotPresent this renderer has always
// written, a node selector entry with no colon is a key with an empty value, and a role with
// nothing to say is just its name.
func TestBrokerCRDefaults(t *testing.T) {
	c := load(t, config.K8s)
	c.K8s.ImagePullPolicy = ""
	cr := string(mustCR(t, c))
	if !strings.Contains(cr, "    pullPolicy: \"IfNotPresent\"\n") {
		t.Errorf("an unset pull policy should be IfNotPresent:\n%s", cr)
	}

	c.K8s.Placement.Spread = "none"
	c.K8s.Placement.LabelsPrimary = []string{"nodetype"}
	cr = string(mustCR(t, c))
	if !strings.Contains(cr, "nodeSelector:\n") || !strings.Contains(cr, "\"nodetype\": \"\"\n") {
		t.Errorf("a selector entry with no colon should be a key with an empty value:\n%s", cr)
	}
	if !strings.Contains(cr, "- name: \"Backup\"\n") || strings.Contains(cr, "- name: \"Backup\"\n      spec:") {
		t.Errorf("a role with no placement should be written as its name alone:\n%s", cr)
	}
}
