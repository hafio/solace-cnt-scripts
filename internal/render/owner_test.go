package render

import (
	"errors"
	"strings"
	"testing"

	"github.com/hafio/go-deploy-utility/containerart/workload"
)

// TestOwnerIsTheToolsIdentity pins the five ownership values every artifact carries and that
// the version is cleaned to the label grammar the annotation needs.
func TestOwnerIsTheToolsIdentity(t *testing.T) {
	id := Owner("dev-broker", "v1.2.3")
	if id.Tool != "solace-util" || id.Instance != "dev-broker" || id.Solution != "accelerator" ||
		id.DevelopedBy != "apac-psg" || id.Version != "v1.2.3" {
		t.Errorf("Owner = %+v", id)
	}
	cases := map[string]string{
		"":                    "",
		"v1.2.3-4-gabc+dirty": "v1.2.3-4-gabc-dirty",
		"+build":              "build",
		"--":                  "",
		"dev":                 "dev",
		"1.0.0 (local build)": "1.0.0--local-build",
	}
	cases[strings.Repeat("a", 70)] = strings.Repeat("a", 63)
	cases[strings.Repeat("a", 62)+"-b"] = strings.Repeat("a", 62)
	for in, want := range cases {
		if got := Owner("x", in).Version; got != want {
			t.Errorf("Owner version %q = %q, want %q", in, got, want)
		}
	}
}

// TestProblemsPrintsOneLinePerProblem: the module's joined errors become one header naming
// the artifact and the count, then one indented line each; nil stays nil, a single error is
// "1 problem", and the cause chain stays reachable for errors.As.
func TestProblemsPrintsOneLinePerProblem(t *testing.T) {
	if Problems("compose file", nil) != nil {
		t.Error("no error must stay no error")
	}
	one := Problems("quadlet unit", errors.New("name: bad"))
	if got := one.Error(); !strings.HasPrefix(got, "the quadlet unit cannot be written: the shared module found 1 problem;") ||
		!strings.HasSuffix(got, "\n  name: bad") {
		t.Errorf("one problem = %q", got)
	}

	f := workload.CheckName("Bad_Name")
	joined := errors.Join(errors.New("a"), errors.Join(errors.New("b"), f))
	err := Problems("compose file", joined)
	lines := strings.Split(err.Error(), "\n")
	if len(lines) != 4 || !strings.Contains(lines[0], "found 3 problems;") {
		t.Fatalf("three problems should be a header and three lines:\n%s", err)
	}
	for _, l := range lines[1:] {
		if !strings.HasPrefix(l, "  ") {
			t.Errorf("a problem line must be indented: %q", l)
		}
	}
	var fe *workload.FieldError
	if !errors.As(err, &fe) {
		t.Error("the module's own error must stay reachable through Problems")
	}
}
