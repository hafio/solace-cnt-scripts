package config

import (
	"strings"
	"testing"
)

// TestCheckFilledNodeName: a standalone file may leave redundancy.primary.name out and
// take the host's own name as the routername (FillStandaloneNodeName); the name is never
// lower-cased, so a host whose name breaks the node-name rule is refused, naming
// redundancy.primary.name and not showing the host name; the module's RFC 1123 host-name
// rule counts too, so a label starting or ending with '-' is refused. A host name that keeps the rule,
// and a name the file wrote itself, pass.
func TestCheckFilledNodeName(t *testing.T) {
	for _, good := range []string{"solace-host-7", "mq1.example.com", "host7"} {
		c := validContainerConfig(Docker, "false")
		c.Redundancy.Primary.Name = ""
		if !c.FillStandaloneNodeName(good) {
			t.Fatalf("host %q: the empty name must be filled", good)
		}
		if err := c.CheckFilledNodeName(); err != nil {
			t.Errorf("host %q keeps the node-name rule and must pass: %v", good, err)
		}
	}

	for _, bad := range []string{"Solace-Host-7", "host_7", "host 7", "-host7", "host7-", "a..b"} {
		c := validContainerConfig(Docker, "false")
		c.Redundancy.Primary.Name = ""
		if !c.FillStandaloneNodeName(bad) {
			t.Fatalf("host %q: the empty name must be filled", bad)
		}
		err := c.CheckFilledNodeName()
		if err == nil {
			t.Errorf("host %q breaks the node-name rule and must be refused", bad)
			continue
		}
		for _, want := range []string{"redundancy.primary.name", "lower-case letters, digits"} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("host %q: error %q should mention %q", bad, err, want)
			}
		}
		if strings.Contains(err.Error(), bad) {
			t.Errorf("host %q: the error must not show the host name: %v", bad, err)
		}
		if c.Redundancy.Primary.Name != bad {
			t.Errorf("host %q: the routername became %q; a name is refused, never lower-cased", bad, c.Redundancy.Primary.Name)
		}
	}

	// A name the file wrote is not filled, and passes the same check.
	c := validContainerConfig(Docker, "false")
	c.Redundancy.Primary.Name = "chosen-name"
	if c.FillStandaloneNodeName("Solace-Host-7") {
		t.Fatal("a configured routername must win over the host name")
	}
	if err := c.CheckFilledNodeName(); err != nil {
		t.Errorf("a configured, well-formed name must pass: %v", err)
	}

	// Nothing filled (the host name could not be read) is nothing to check.
	c.Redundancy.Primary.Name = ""
	if err := c.CheckFilledNodeName(); err != nil {
		t.Errorf("an empty routername must pass: %v", err)
	}
}
