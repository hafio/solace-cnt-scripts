package k8s

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/hafio/go-deploy-utility/runner"
	"github.com/hafio/go-deploy-utility/runner/runnertest"

	"solace/internal/config"
)

// The namespace gate exists because deleting a Namespace cascades to everything in it,
// including whatever another team put there -- and this tool very often did not create the
// namespace in the first place.
//
// Every test here is really about the DIRECTION of a wrong answer. A namespace wrongly
// reported empty gets cascade-deleted and the mistake is unrecoverable; one wrongly
// reported occupied merely stays. So the gate is built to fail toward "occupied", and
// these pin that it does.

func occCfg() *config.Config {
	c := &config.Config{}
	c.K8s.CLI = "kubectl"
	c.K8s.Namespace = "solace"
	c.K8s.Name = "dev-broker"
	return c
}

// absent is how kubectl's go-template prints a field the object lacks: nsgate.Read reads it
// as empty.
const absent = "%!q(<nil>)"

// nsLine is one object of the listing nsgate.Read asks for: its apiVersion and kind, then the
// name group, then an owner group for each "Kind/name" ownerReference, as the constant
// template prints them (tab-separated, %q-quoted, an absent field as %!q(<nil>)). No object
// here carries a uid, so owners are matched by kind and name.
func nsLine(apiVersion, kind, name string, owners ...string) string {
	line := fmt.Sprintf("%q\t%q\tn\t%q\t%s\t%s", apiVersion, kind, name, absent, absent)
	for _, o := range owners {
		k, n, _ := strings.Cut(o, "/")
		line += fmt.Sprintf("\to\t%q\t%q\t%s", k, n, absent)
	}
	return line
}

// nsItem is a v1 object, except that a kind with a group in its name keeps the group.
func nsItem(kind, name string, owners ...string) string {
	apiVersion := "v1"
	if kind == "PubSubPlusEventBroker" {
		apiVersion = "pubsubplus.solace.com/v1beta1"
	} else if kind == "StatefulSet" || kind == "Deployment" {
		apiVersion = "apps/v1"
	}
	return nsLine(apiVersion, kind, name, owners...)
}

// nsList is the listing nsgate.Read asks for: the quoted List line, one line for each
// object, and the closing `end` line.
func nsList(items ...string) string {
	return strings.Join(append(append([]string{`"List"`}, items...), "end"), "\n") + "\n"
}

// occFake answers the two calls of nsgate.Read: the kinds for api-resources, and listing
// for get.
func occFake(listing string, err error) *runnertest.Fake {
	return &runnertest.Fake{Script: func(_ int, c runnertest.Call) runnertest.Reply {
		if len(c.Argv) > 1 && c.Argv[1] == "api-resources" {
			return runnertest.Reply{Stdout: "pods\nsecrets\nconfigmaps\n"}
		}
		return runnertest.Reply{Stdout: listing, Err: err}
	}}
}

func occCluster(listing string, err error) (*Cluster, *bytes.Buffer) {
	buf := &bytes.Buffer{}
	return &Cluster{R: occFake(listing, err), Cfg: occCfg(), Out: buf,
		Log: func(f string, a ...any) { fmt.Fprintf(buf, f+"\n", a...) }}, buf
}

// TestNamespaceOccupantsDiscountsWhatKubernetesPutsThere is the test without which the
// prompt could never appear at all.
//
// Kubernetes creates a `default` ServiceAccount in every namespace, injects a
// `kube-root-ca.crt` ConfigMap into every namespace, and on a cluster that still mints
// them gives the default ServiceAccount a token Secret. Counting any as occupancy means no
// namespace is ever empty, so the namespace is never offered, so the feature silently does
// nothing -- and it would look like it worked, because "kept" is the safe outcome.
func TestNamespaceOccupantsDiscountsWhatKubernetesPutsThere(t *testing.T) {
	token := nsItem("Secret", "default-token-x7k2p") +
		"\ta\t\"default\"\tt\t\"kubernetes.io/service-account-token\""
	c, _ := occCluster(nsList(nsItem("ServiceAccount", "default"), nsItem("ConfigMap", "kube-root-ca.crt"), token), nil)
	got, answered, err := c.NamespaceOccupants(context.Background())
	if err != nil || !answered {
		t.Fatalf("NamespaceOccupants = %v, answered %v, err %v", got, answered, err)
	}
	if len(got) != 0 {
		t.Errorf("occupants = %v, want empty: a namespace holding only what Kubernetes puts "+
			"in every namespace is empty, or the prompt never appears at all", got)
	}
}

// TestNamespaceOccupantsIgnoresClusterPolicyObjects: a LimitRange or ResourceQuota is
// stamped on by cluster policy without anyone asking, so refusing to remove a namespace
// because one is present would mean never removing one on a cluster that sets quotas.
func TestNamespaceOccupantsIgnoresClusterPolicyObjects(t *testing.T) {
	c, _ := occCluster(nsList(nsItem("LimitRange", "mem-default"), nsItem("ResourceQuota", "compute"),
		nsItem("Event", "something.17")), nil)
	got, _, err := c.NamespaceOccupants(context.Background())
	if err != nil {
		t.Fatalf("NamespaceOccupants: %v", err)
	}
	if len(got) != 0 {
		t.Errorf("occupants = %v, want empty", got)
	}
}

// TestNamespaceOccupantsReportsRealOccupants covers the branch that keeps the namespace:
// another team's objects count, named as lower-case kind/name.
func TestNamespaceOccupantsReportsRealOccupants(t *testing.T) {
	c, _ := occCluster(nsList(nsItem("Deployment", "someone-elses-app"), nsItem("Secret", "their-token"),
		nsItem("ServiceAccount", "default")), nil)
	got, _, err := c.NamespaceOccupants(context.Background())
	if err != nil {
		t.Fatalf("NamespaceOccupants: %v", err)
	}
	want := "deployment/someone-elses-app,secret/their-token"
	if strings.Join(got, ",") != want {
		t.Errorf("occupants = %v, want %s", got, want)
	}
}

// TestNamespaceOccupantsDiscountsTheBrokerAndWhatItOwns: the broker CR is the root of
// what the operator builds, so its StatefulSet, Pods and Service (ownerReferences, followed
// to the end) are the deployment's own leftovers, and so are the Secrets this env file
// builds. Another team's Deployment in the same namespace still keeps it.
func TestNamespaceOccupantsDiscountsTheBrokerAndWhatItOwns(t *testing.T) {
	cfg := occCfg()
	cfg.SEMP.AdminPass = "pw" // the env file builds the admin Secret, <name>-admin
	owned := ownedSecretNames(cfg)
	if len(owned) != 1 {
		t.Fatalf("ownedSecretNames = %v, want the one admin Secret", owned)
	}
	list := nsList(
		nsItem("PubSubPlusEventBroker", "dev-broker"),
		nsItem("StatefulSet", "dev-broker-pubsubplus-p", "PubSubPlusEventBroker/dev-broker"),
		nsItem("Pod", "dev-broker-pubsubplus-p-0", "StatefulSet/dev-broker-pubsubplus-p"),
		nsItem("Service", "dev-broker-pubsubplus", "PubSubPlusEventBroker/dev-broker"),
		nsItem("Secret", owned[0]),
		nsItem("Deployment", "someone-elses-app"),
	)
	c := &Cluster{R: occFake(list, nil), Cfg: cfg, Out: &bytes.Buffer{}}
	got, _, err := c.NamespaceOccupants(context.Background())
	if err != nil {
		t.Fatalf("NamespaceOccupants: %v", err)
	}
	if strings.Join(got, ",") != "deployment/someone-elses-app" {
		t.Errorf("occupants = %v, want only the foreign Deployment", got)
	}

	// A second broker's objects are not this one's: its Pod names another root.
	other := nsList(nsItem("PubSubPlusEventBroker", "other-broker"),
		nsItem("Pod", "other-broker-pubsubplus-p-0", "StatefulSet/other-broker-pubsubplus-p"))
	c = &Cluster{R: occFake(other, nil), Cfg: occCfg(), Out: &bytes.Buffer{}}
	got, _, _ = c.NamespaceOccupants(context.Background())
	if len(got) != 2 {
		t.Errorf("occupants = %v, want a second broker's objects to keep the namespace", got)
	}
}

// TestNamespaceOccupantsErrorMeansOccupied is the safety direction stated directly: being
// unable to see what is in a namespace, or to read the answer, is not permission to delete
// it.
func TestNamespaceOccupantsErrorMeansOccupied(t *testing.T) {
	c, _ := occCluster("", errors.New("forbidden: cannot list secrets"))
	_, _, err := c.NamespaceOccupants(context.Background())
	if err == nil {
		t.Fatal("a failed enumeration must be an error, so the caller keeps the namespace")
	}
	for _, want := range []string{"solace", "kept"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q should name %q -- it has to say the namespace survived", err, want)
		}
	}
	c, _ = occCluster("NAME  READY\npod/x  1/1\n", nil)
	if _, answered, err := c.NamespaceOccupants(context.Background()); err == nil || answered {
		t.Errorf("an answer that is not the listing: answered %v, err %v; want an error, so the namespace is kept", answered, err)
	}
}

// TestNamespaceOccupantsPartialListingMeansOccupied: kubectl prints what it could read when
// one kind is refused and exits non-zero. A listing that is missing a kind cannot say the
// namespace is empty, so the answer is an error naming the namespace and that it is kept,
// and no occupants are judged from the part that came back.
func TestNamespaceOccupantsPartialListingMeansOccupied(t *testing.T) {
	fake := &runnertest.Fake{Script: func(_ int, c runnertest.Call) runnertest.Reply {
		if len(c.Argv) > 1 && c.Argv[1] == "api-resources" {
			return runnertest.Reply{Stdout: "pods\nsecrets\n"}
		}
		return runnertest.Reply{Stdout: nsList(nsItem("ServiceAccount", "default")),
			Stderr: "Error from server (Forbidden): secrets is forbidden", Code: 1}
	}}
	c := &Cluster{R: fake, Cfg: occCfg(), Out: &bytes.Buffer{}}
	got, answered, err := c.NamespaceOccupants(context.Background())
	if err == nil || answered || len(got) != 0 {
		t.Fatalf("NamespaceOccupants = %v, answered %v, err %v; want an error and no verdict", got, answered, err)
	}
	for _, want := range []string{"solace", "kept"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q should name %q", err, want)
		}
	}
}

// TestNamespaceOccupantsSkipsWhenTheRunnerAnswersNothing: Echo returns no listing at all.
// That is not "empty" and not a failure, so the check reports itself skipped and the
// caller keeps the namespace without a warning. A real runner that answers nothing is not
// Echo: it is a question that could not be answered, and an error.
func TestNamespaceOccupantsSkipsWhenTheRunnerAnswersNothing(t *testing.T) {
	buf := &bytes.Buffer{}
	c := &Cluster{R: runner.Echo{W: &bytes.Buffer{}}, Cfg: occCfg(), Out: buf,
		Log: func(f string, a ...any) { fmt.Fprintf(buf, f+"\n", a...) }}
	got, answered, err := c.NamespaceOccupants(context.Background())
	if err != nil || answered || len(got) != 0 {
		t.Fatalf("NamespaceOccupants = %v, answered %v, err %v; want no answer and no error", got, answered, err)
	}
	if !strings.Contains(buf.String(), "namespace") || !strings.Contains(buf.String(), "check skipped (no answer from the runner)") {
		t.Errorf("report = %q, want the skipped-check row", buf.String())
	}

	silent := &Cluster{R: &runnertest.Fake{}, Cfg: occCfg(), Out: &bytes.Buffer{}}
	if _, answered, err := silent.NamespaceOccupants(context.Background()); err == nil || answered {
		t.Errorf("a runner that answered nothing: answered %v, err %v; want an error, so the namespace is kept", answered, err)
	}
}

// TestRetainedPVCsKeepTheNamespace is the hazard the gate makes structurally impossible
// rather than merely documented.
//
// `broker remove` without --delete-data keeps the PVCs. Those PVCs are IN the namespace and
// carry no ownerReference to the broker, so the namespace is not empty, so it is not
// offered -- which means "delete the namespace and take the retained data with it" cannot be
// reached by answering one prompt wrong. There is no flag combination that produces it.
func TestRetainedPVCsKeepTheNamespace(t *testing.T) {
	c, _ := occCluster(nsList(nsItem("PersistentVolumeClaim", "data-dev-broker-pubsubplus-p-0"),
		nsItem("ServiceAccount", "default")), nil)
	got, _, err := c.NamespaceOccupants(context.Background())
	if err != nil {
		t.Fatalf("NamespaceOccupants: %v", err)
	}
	if len(got) != 1 || !strings.HasPrefix(got[0], "persistentvolumeclaim/") {
		t.Fatalf("occupants = %v, want the retained PVC to count as occupancy", got)
	}
}

// TestNamespaceOccupantsReadsMetadataInTwoCalls pins the probe itself, nsgate.Read: the
// listable namespaced kinds, then ONE get of those kinds in the namespace through a constant
// go-template that names no Secret or ConfigMap value. No label is read and no `-o json`
// is asked for, since the JSON of a Secret carries its data.
func TestNamespaceOccupantsReadsMetadataInTwoCalls(t *testing.T) {
	fake := occFake(nsList(), nil)
	c := &Cluster{R: fake, Cfg: occCfg(), Out: &bytes.Buffer{}}
	if _, _, err := c.NamespaceOccupants(context.Background()); err != nil {
		t.Fatalf("NamespaceOccupants: %v", err)
	}
	calls := fake.Calls()
	if len(calls) != 2 {
		t.Fatalf("made %d calls, want exactly 2", len(calls))
	}
	if !calls[0].HasTokens("kubectl", "api-resources", "--verbs=list", "--namespaced") {
		t.Errorf("first call = %s, want the listable namespaced kinds", calls[0])
	}
	if !calls[1].HasTokens("kubectl", "get", "pods,secrets,configmaps", "-n", "solace") || !calls[1].Has("go-template=") {
		t.Errorf("second call = %s, want a get of those kinds in solace through a go-template", calls[1])
	}
	for _, c := range calls {
		if c.HasToken("json") || c.HasToken("-l") || c.HasToken("--selector") || c.Has("--show-labels") {
			t.Errorf("call %s reads JSON or labels, which the gate never does", c)
		}
	}
}

// TestReportNamespaceOccupiedNamesTheObjects: the operator sees this branch most often, so
// it lists what is in the way. "3 objects remain" gives nobody anything to act on.
func TestReportNamespaceOccupiedNamesTheObjects(t *testing.T) {
	buf := &bytes.Buffer{}
	c := &Cluster{Cfg: occCfg(), Out: buf, Log: func(f string, a ...any) { fmt.Fprintf(buf, f+"\n", a...) }}
	c.ReportNamespaceOccupied([]string{"deployment/someone-elses-app", "secret/their-token"})
	out := buf.String()
	for _, want := range []string{"someone-elses-app", "their-token", "kubectl delete namespace solace"} {
		if !strings.Contains(out, want) {
			t.Errorf("report should contain %q:\n%s", want, out)
		}
	}
}
