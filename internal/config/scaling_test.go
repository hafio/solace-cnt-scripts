package config

import (
	"fmt"
	"strconv"
	"strings"
	"testing"

	"github.com/hafio/go-deploy-utility/containerart/workload"
	"gopkg.in/yaml.v3"
)

// tierOrder is the ascending key order scalingTierList claims. Keeping it here
// rather than sorting the map lets TestScalingTierListMatchesTable catch both a
// list that drifts from the table and a tier added to one but not the other.
var tierOrder = []int{100, 1000, 10000, 100000, 200000}

func TestScalingTiers(t *testing.T) {
	cases := []struct {
		maxConnections int
		cpu, mem       string
	}{
		{100, "2", "3410Mi"},
		{1000, "2", "6898Mi"},
		{10000, "4", "12435Mi"},
		{100000, "8", "30925Mi"},
		{200000, "12", "52581Mi"},
	}
	if len(cases) != len(scalingTiers) {
		t.Fatalf("scalingTiers has %d entries, this test pins %d", len(scalingTiers), len(cases))
	}
	for _, tc := range cases {
		got, ok := tierFor(tc.maxConnections)
		if !ok {
			t.Errorf("tierFor(%d) reported no tier", tc.maxConnections)
			continue
		}
		if got.cpu != tc.cpu || got.mem != tc.mem {
			t.Errorf("tierFor(%d) = {cpu:%q mem:%q}, want {cpu:%q mem:%q}",
				tc.maxConnections, got.cpu, got.mem, tc.cpu, tc.mem)
		}
	}
}

// TestTierForRejectsOffTierValues covers the deliberate absence of rounding: a
// value between tiers has no published sizing, so it resolves to nothing rather
// than to the neighbour above or below it.
func TestTierForRejectsOffTierValues(t *testing.T) {
	for _, v := range []int{0, 1, 99, 101, 500, 999, 5000, 50000, 150000, 200001, -100} {
		if _, ok := tierFor(v); ok {
			t.Errorf("tierFor(%d) resolved a tier; only %s are tiers", v, scalingTierList)
		}
	}
}

func TestScalingTierListMatchesTable(t *testing.T) {
	if len(tierOrder) != len(scalingTiers) {
		t.Fatalf("scalingTiers has %d entries, tierOrder has %d", len(scalingTiers), len(tierOrder))
	}
	parts := make([]string, len(tierOrder))
	for i, v := range tierOrder {
		if i > 0 && v <= tierOrder[i-1] {
			t.Fatalf("tierOrder is not ascending at index %d", i)
		}
		if _, ok := scalingTiers[v]; !ok {
			t.Errorf("tierOrder names %d, which is not in scalingTiers", v)
		}
		parts[i] = strconv.Itoa(v)
	}
	if want := strings.Join(parts, ", "); scalingTierList != want {
		t.Errorf("scalingTierList = %q, want %q", scalingTierList, want)
	}
}

// TestContainerMem pins the one rewrite between the two memory spellings this
// schema carries: Kubernetes' Mi against the bare m docker and podman accept.
func TestContainerMem(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{"3410Mi", "3410m"},
		{"6898Mi", "6898m"},
		{"12435Mi", "12435m"},
		{"30925Mi", "30925m"},
		{"52581Mi", "52581m"},
		{"4Gi", "4g"},
		{"512m", "512m"}, // already a container value: untouched
		{"", ""},
	} {
		if got := containerMem(tc.in); got != tc.want {
			t.Errorf("containerMem(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
	// Every tier's rewrite must satisfy the module's check the same value would face
	// coming from an env file -- otherwise the default itself would be rejected.
	for _, v := range tierOrder {
		mem := containerMem(scalingTiers[v].mem)
		if f := workload.ValidMemory(workload.SinkCompose, mem); f != nil {
			t.Errorf("tier %d default memory %q is refused by the module's compose check: %v", v, mem, f)
		}
		if f := workload.ValidMemory(workload.SinkQuadlet, mem); f != nil {
			t.Errorf("tier %d default memory %q is refused by the module's quadlet check: %v", v, mem, f)
		}
	}
}

func TestApplyScalingTierDefaultsK8s(t *testing.T) {
	c := &Config{}
	c.Scaling.MaxConnections = 10000
	c.ApplyDefaults(K8s)

	if c.Scaling.CPU != "4" {
		t.Errorf("Scaling.CPU = %q, want 4", c.Scaling.CPU)
	}
	if c.K8s.Resources.Memory != "12435Mi" {
		t.Errorf("Resources.Memory = %q, want 12435Mi", c.K8s.Resources.Memory)
	}
}

// TestApplyScalingTierDefaultsMemOverride pins the asymmetry the whole change
// rests on: memory is a default, CPU is not.
func TestApplyScalingTierDefaultsMemOverride(t *testing.T) {
	c := &Config{}
	c.Scaling.MaxConnections = 200000
	c.K8s.Resources.Memory = "64Gi"
	c.ApplyDefaults(K8s)

	if c.K8s.Resources.Memory != "64Gi" {
		t.Errorf("Resources.Memory = %q, want the explicit 64Gi to survive", c.K8s.Resources.Memory)
	}
	if c.Scaling.CPU != "12" {
		t.Errorf("Scaling.CPU = %q, want the tier's 12 regardless of the memory override", c.Scaling.CPU)
	}

	// Same for a container block.
	d := &Config{}
	d.Scaling.MaxConnections = 100000
	d.Docker.Resources.Memory = "32g"
	d.Docker.Resources.CPUSet = "8-15"
	d.ApplyDefaults(Docker)
	if d.Docker.Resources.Memory != "32g" {
		t.Errorf("Docker.Resources.Memory = %q, want the explicit 32g to survive", d.Docker.Resources.Memory)
	}
	// Which cpus is the operator's too: the tier says how many, not which.
	if d.Docker.Resources.CPUSet != "8-15" {
		t.Errorf("Docker.Resources.CPUSet = %q, want the explicit 8-15 to survive", d.Docker.Resources.CPUSet)
	}
	if d.Scaling.CPU != "8" {
		t.Errorf("Scaling.CPU = %q, want 8", d.Scaling.CPU)
	}
}

// TestApplyScalingTierDefaultsContainerBlocks mirrors applyContainerDefaults'
// existing parity: both blocks are filled whichever container platform is active.
func TestApplyScalingTierDefaultsContainerBlocks(t *testing.T) {
	for _, p := range []Platform{Docker, Podman} {
		c := &Config{}
		c.Scaling.MaxConnections = 10000
		c.ApplyDefaults(p)
		if c.Docker.Resources.Memory != "12435m" || c.Podman.Resources.Memory != "12435m" {
			t.Errorf("%s: resources.memory = docker %q / podman %q, want 12435m for both",
				p, c.Docker.Resources.Memory, c.Podman.Resources.Memory)
		}
		if c.Docker.Resources.CPUSet != "0-3" || c.Podman.Resources.CPUSet != "0-3" {
			t.Errorf("%s: resources.cpuset = docker %q / podman %q, want 0-3 for both",
				p, c.Docker.Resources.CPUSet, c.Podman.Resources.CPUSet)
		}
		// Still derived, and now read by the Kubernetes CR alone.
		if c.Scaling.CPU != "4" {
			t.Errorf("%s: Scaling.CPU = %q, want 4", p, c.Scaling.CPU)
		}
	}
}

// TestApplyScalingTierDefaultsOffTier pins the fail-safe: an unresolvable tier
// derives nothing rather than inventing a footprint, so validateScalingTier's
// error is what the operator sees instead of a plausible-looking artifact.
func TestApplyScalingTierDefaultsOffTier(t *testing.T) {
	c := &Config{}
	c.Scaling.MaxConnections = 12345
	c.ApplyDefaults(K8s)
	if c.Scaling.CPU != "" || c.K8s.Resources.Memory != "" {
		t.Errorf("off-tier derived cpu=%q memory=%q, want both empty", c.Scaling.CPU, c.K8s.Resources.Memory)
	}
	// The tier error is this tool's own rule, reached once the module's check has passed,
	// so it is read from a file that is otherwise complete.
	v := validK8sConfig()
	v.Scaling.MaxConnections = 12345
	if err := v.Validate(K8s); err == nil || !strings.Contains(err.Error(), "scaling.maxConnections must be one of") {
		t.Errorf("expected the tier error, got: %v", err)
	}

	// Same on a container platform: no cpuset rather than an invalid one.
	d := &Config{}
	d.Scaling.MaxConnections = 12345
	d.ApplyDefaults(Docker)
	if d.Docker.Resources.Memory != "" || d.Docker.Resources.CPUSet != "" {
		t.Errorf("off-tier derived memory=%q cpuset=%q, want both empty",
			d.Docker.Resources.Memory, d.Docker.Resources.CPUSet)
	}
}

func TestValidateScalingTierRejectsOffTier(t *testing.T) {
	for _, v := range []int{0, 500, 5000, 200001} {
		c := validK8sConfig()
		c.Scaling.MaxConnections = v
		err := c.Validate(K8s)
		if err == nil || !strings.Contains(err.Error(), "scaling.maxConnections must be one of") {
			t.Errorf("maxConnections %d: expected the tier error, got: %v", v, err)
		}
		if err != nil && !strings.Contains(err.Error(), scalingTierList) {
			t.Errorf("maxConnections %d: error should list the tiers, got: %v", v, err)
		}
		// Every platform reads this value, so every platform rejects it.
		for _, p := range []Platform{Docker, Podman} {
			cc := validContainerConfig(p, "true")
			cc.Scaling.MaxConnections = v
			if err := cc.Validate(p); err == nil || !strings.Contains(err.Error(), "scaling.maxConnections must be one of") {
				t.Errorf("%s maxConnections %d: expected the tier error, got: %v", p, v, err)
			}
		}
	}
}

// TestValidateScalingMaxGuaranteedMsgMBIsTenOrThirty: the broker takes exactly 10 or 30, so
// anything else fails at load on every platform, naming both sizes -- it used to load clean
// and fail only at the broker, after the deploy had started.
func TestValidateScalingMaxGuaranteedMsgMBIsTenOrThirty(t *testing.T) {
	for _, v := range []int{10, 30} {
		c := validK8sConfig()
		c.Scaling.MaxGuaranteedMsgMB = v
		if err := c.Validate(K8s); err != nil {
			t.Errorf("maxGuaranteedMsgMB %d rejected on k8s: %v", v, err)
		}
		for _, p := range []Platform{Docker, Podman} {
			cc := validContainerConfig(p, "true")
			cc.Scaling.MaxGuaranteedMsgMB = v
			if err := cc.Validate(p); err != nil {
				t.Errorf("maxGuaranteedMsgMB %d rejected on %s: %v", v, p, err)
			}
		}
	}
	for _, v := range []int{-10, 1, 20, 31, 100} {
		const want = "scaling.maxGuaranteedMsgMB must be 10 or 30"
		c := validK8sConfig()
		c.Scaling.MaxGuaranteedMsgMB = v
		if err := c.Validate(K8s); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("maxGuaranteedMsgMB %d on k8s: want %q, got: %v", v, want, err)
		}
		for _, p := range []Platform{Docker, Podman} {
			cc := validContainerConfig(p, "true")
			cc.Scaling.MaxGuaranteedMsgMB = v
			if err := cc.Validate(p); err == nil || !strings.Contains(err.Error(), want) {
				t.Errorf("maxGuaranteedMsgMB %d on %s: want %q, got: %v", v, p, want, err)
			}
		}
	}
}

func TestValidateScalingTierAcceptsEveryTier(t *testing.T) {
	for _, v := range tierOrder {
		c := validK8sConfig()
		c.Scaling.MaxConnections = v
		// Re-derive: the fixture defaulted at 100, and its memory would stay under a
		// larger tier's floor, which validateTierMemory refuses.
		c.K8s.Resources.Memory = ""
		c.ApplyDefaults(K8s)
		if err := c.Validate(K8s); err != nil {
			t.Errorf("k8s tier %d rejected: %v", v, err)
		}
		for _, p := range []Platform{Docker, Podman} {
			cc := validContainerConfig(p, "true")
			cc.Scaling.MaxConnections = v
			// Both tier-derived container fields are setDefault fields, so the
			// fixture's tier-1000 values would survive and the cpuset would then be
			// the wrong SIZE for the new tier -- which validateContainer refuses, by
			// design. A real load never hits this: ApplyDefaults runs once, on a
			// config where both are still empty.
			clearTierDerived(cc)
			cc.ApplyDefaults(p)
			if err := cc.Validate(p); err != nil {
				t.Errorf("%s tier %d rejected: %v", p, v, err)
			}
		}
	}
}

// TestValidateContainerMem: the memory limit is the module's to check; what is pinned
// here is that the refusal reaches Validate naming <platform>.resources.memory, so the
// Kubernetes spelling copied across (Mi/Gi) and a number without a unit are caught, and
// that the tier's own default passes in every unit.
func TestValidateContainerMem(t *testing.T) {
	for _, p := range []Platform{Docker, Podman} {
		field := platformKey(p) + ".resources.memory"
		// The likely mistake: the Kubernetes spelling copied across.
		c := validContainerConfig(p, "true")
		setContainerMem(c, p, "3410Mi")
		err := c.Validate(p)
		if err == nil || !strings.Contains(err.Error(), field) {
			t.Fatalf("%s: expected a %s format error, got: %v", p, field, err)
		}

		for _, bad := range []string{"6898mb", "6g b", "-1g", "1.5g", "lots", "6898"} {
			c := validContainerConfig(p, "true")
			setContainerMem(c, p, bad)
			if err := c.Validate(p); err == nil || !strings.Contains(err.Error(), field) {
				t.Errorf("%s: %s %q: err = %v, want a refusal naming the key", p, field, bad, err)
			}
		}
		// A bare number is the module's to refuse: it has no unit.
		c = validContainerConfig(p, "true")
		setContainerMem(c, p, "6898")
		if err := c.Validate(p); err == nil || !strings.Contains(err.Error(), field+": ") ||
			!strings.Contains(err.Error(), "has no unit") {
			t.Errorf("%s: %s \"6898\": err = %v, want the module's no-unit problem on the key", p, field, err)
		}
		// At or above the tier's floor (validateTierMemory), so only the unit is tested.
		for _, good := range []string{"6898m", "6898M", "7g", "8G", "7063552k", "7233077248b", ""} {
			c := validContainerConfig(p, "true")
			setContainerMem(c, p, good)
			if err := c.Validate(p); err != nil {
				t.Errorf("%s: %s %q was rejected: %v", p, field, good, err)
			}
		}
	}
}

// TestValidateTierMemoryFloor: a stated memory below the tier's default is refused on
// every platform, naming the key, the tier and the floor in the key's own units; the
// floor itself and more pass, compared in bytes whatever the suffix.
func TestValidateTierMemoryFloor(t *testing.T) {
	for _, tc := range []struct {
		ps          []Platform
		tier        int
		floor       string
		pass, below []string
	}{
		{[]Platform{K8s}, 100, "3410Mi",
			[]string{"3410Mi", "3575644160", "3.4Gi", "36e8", "64Gi"},
			[]string{"3409Mi", "3575644159", "3.33Gi", "3.5G", "0"}},
		{[]Platform{K8s}, 10000, "12435Mi",
			[]string{"12435Mi", "13039042560", "13.1G", "1Ti"},
			[]string{"12434Mi", "12Gi", "13G", "3410Mi"}},
		{[]Platform{Docker, Podman}, 1000, "6898m",
			[]string{"6898m", "6898M", "7063552k", "7233077248b", "64g"},
			[]string{"6897m", "6g", "7233077247b", "7063551K"}},
		{[]Platform{Docker, Podman}, 10000, "12435m",
			[]string{"12435m", "13g", "1024G"},
			[]string{"12434m", "12g", "6898m"}},
	} {
		for _, p := range tc.ps {
			key := "kubernetes.resources.memory"
			if p.IsContainer() {
				key = platformKey(p) + ".resources.memory"
			}
			for _, v := range tc.pass {
				c := tierConfig(p, tc.tier)
				setMem(c, p, v)
				if err := c.Validate(p); err != nil {
					t.Errorf("%s tier %d: %s %q was refused: %v", p, tc.tier, key, v, err)
				}
			}
			for _, v := range tc.below {
				c := tierConfig(p, tc.tier)
				setMem(c, p, v)
				err := c.Validate(p)
				want := fmt.Sprintf("%s is below %s, the tier's memory for scaling.maxConnections %d: raise it "+
					"to at least %s, or leave the key out to take the tier's default", key, tc.floor, tc.tier, tc.floor)
				if err == nil || err.Error() != want {
					t.Errorf("%s tier %d: %s %q: err = %v, want %q", p, tc.tier, key, v, err, want)
				}
			}
		}
	}

	// An off-tier count, a value the module refuses and an unknown platform are not this
	// rule's to report.
	if err := (&Config{}).validateTierMemory(K8s); err != nil {
		t.Errorf("no tier: err = %v, want nil", err)
	}
	c := tierConfig(Docker, 1000)
	c.Docker.Resources.Memory = "lots"
	if err := c.validateTierMemory(Docker); err != nil {
		t.Errorf("an unparsed value: err = %v, want nil", err)
	}
	c.Docker.Resources.Memory = "6898"
	if err := c.validateTierMemory(Docker); err != nil {
		t.Errorf("a number without a unit: err = %v, want nil", err)
	}
	if err := c.validateTierMemory(Platform("nope")); err != nil {
		t.Errorf("an unknown platform: err = %v, want nil", err)
	}
}

// TestMemoryBytes pins the two readers the tier floor compares with: every suffix of
// each grammar in bytes, and false for what the grammar does not take.
func TestMemoryBytes(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{"0", "0"}, {"512", "512"}, {"1.5", "3/2"}, {"1.5Gi", "1610612736"}, {"3410Mi", "3575644160"},
		{"1k", "1000"}, {"1M", "1000000"}, {"1G", "1000000000"}, {"1T", "1000000000000"},
		{"1P", "1000000000000000"}, {"1E", "1000000000000000000"},
		{"1Ki", "1024"}, {"1Mi", "1048576"}, {"1Gi", "1073741824"}, {"1Ti", "1099511627776"},
		{"1Pi", "1125899906842624"}, {"1Ei", "1152921504606846976"},
		{"1e0", "1"}, {"1e6", "1000000"}, {"2.5e3", "2500"},
	} {
		if got, ok := kubeBytes(tc.in); !ok || got.RatString() != tc.want {
			t.Errorf("kubeBytes(%q) = %v, %v, want %s", tc.in, got, ok, tc.want)
		}
	}
	for _, bad := range []string{"", "Mi", ".5Gi", "1.Gi", "1.2.3", "512m", "1u", "1n", "1ki", "1MI", "1e",
		"1e100", "1Mb", "-1", "+1"} {
		if _, ok := kubeBytes(bad); ok {
			t.Errorf("kubeBytes(%q) read a value, want false", bad)
		}
	}

	for _, tc := range []struct{ in, want string }{
		{"6291456b", "6291456"}, {"512b", "512"}, {"512B", "512"}, {"1k", "1024"}, {"1K", "1024"},
		{"1m", "1048576"}, {"1M", "1048576"}, {"1g", "1073741824"}, {"1G", "1073741824"},
		{"6898m", "7233077248"},
	} {
		if got, ok := engineBytes(tc.in); !ok || got.RatString() != tc.want {
			t.Errorf("engineBytes(%q) = %v, %v, want %s", tc.in, got, ok, tc.want)
		}
	}
	for _, bad := range []string{"", "m", "6898", "1.5g", "1Mi", "1mb", "-1g", "+1", "lots", "1t"} {
		if _, ok := engineBytes(bad); ok {
			t.Errorf("engineBytes(%q) read a value, want false", bad)
		}
	}
}

// tierConfig is a valid config on p re-derived for tier, its memory at the tier's
// default.
func tierConfig(p Platform, tier int) *Config {
	c := validK8sConfig()
	if p.IsContainer() {
		c = validContainerConfig(p, "true")
	}
	c.Scaling.MaxConnections = tier
	c.K8s.Resources.Memory = ""
	clearTierDerived(c)
	c.ApplyDefaults(p)
	return c
}

func setMem(c *Config, p Platform, mem string) {
	if p == K8s {
		c.K8s.Resources.Memory = mem
		return
	}
	setContainerMem(c, p, mem)
}

func setContainerMem(c *Config, p Platform, mem string) {
	if p == Podman {
		c.Podman.Resources.Memory = mem
		return
	}
	c.Docker.Resources.Memory = mem
}

// clearTierDerived empties the two container fields the tier defaults, so a test
// that changes maxConnections after ApplyDefaults can re-derive them rather than
// keeping the previous tier's.
func clearTierDerived(c *Config) {
	c.Docker.Resources.Memory, c.Docker.Resources.CPUSet = "", ""
	c.Podman.Resources.Memory, c.Podman.Resources.CPUSet = "", ""
}

func setContainerCPUSet(c *Config, p Platform, set string) {
	if p == Podman {
		c.Podman.Resources.CPUSet = set
		return
	}
	c.Docker.Resources.CPUSet = set
}

// TestCPUSetRange pins the tier-count -> cpuset rewrite, including the fail-safe:
// anything that is not a positive integer yields "", which setDefault reads as no
// default at all rather than as an invalid cpuset the engine would reject.
func TestCPUSetRange(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{"2", "0-1"}, {"4", "0-3"}, {"8", "0-7"}, {"12", "0-11"},
		{"1", "0"}, {" 4 ", "0-3"},
		{"0", ""}, {"-1", ""}, {"", ""}, {"500m", ""}, {"two", ""},
	} {
		if got := cpuSetRange(tc.in); got != tc.want {
			t.Errorf("cpuSetRange(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
	// Every tier's own default must satisfy the module's check an env file value faces,
	// or the default itself would be refused. This is what catches a tier added to
	// the table with a cpu this cannot turn into a cpuset.
	for _, v := range []int{100, 1000, 10000, 100000, 200000} {
		set := cpuSetRange(scalingTiers[v].cpu)
		if f := workload.ValidCPUSet(set); f != nil {
			t.Errorf("tier %d derives cpuset %q, which the module would refuse: %v", v, set, f)
		}
	}
}

func setMonitorCPUSet(c *Config, p Platform, set string) {
	if p == Podman {
		c.Podman.Resources.MonitorCPUSet = set
		return
	}
	c.Docker.Resources.MonitorCPUSet = set
}

// TestValidateContainerMonitorCPUSet: the monitor takes exactly one cpu whatever
// the tier, because it arbitrates quorum rather than carrying the load. Which cpu
// is the operator's, the same split resources.cpuset has. The key is this tool's own,
// held to the module's cpu-list grammar (workload.ValidCPUSet) and then to one cpu.
func TestValidateContainerMonitorCPUSet(t *testing.T) {
	for _, p := range []Platform{Docker, Podman} {
		for _, good := range []string{"0", "3", "11", "2-2", ""} {
			c := validContainerConfig(p, "true")
			setMonitorCPUSet(c, p, good)
			if err := c.Validate(p); err != nil {
				t.Errorf("%s: resources.monitorCpuset %q was rejected: %v", p, good, err)
			}
		}
		// More than one cpu is the mistake this catches: the tier's set belongs
		// under resources.cpuset, not here.
		for _, many := range []string{"0-1", "0,2", "0-3"} {
			c := validContainerConfig(p, "true")
			setMonitorCPUSet(c, p, many)
			err := c.Validate(p)
			if err == nil {
				t.Errorf("%s: resources.monitorCpuset %q names more than one cpu and was accepted", p, many)
				continue
			}
			if !strings.Contains(err.Error(), platformKey(p)+".resources.monitorCpuset") ||
				!strings.Contains(err.Error(), "exactly 1") {
				t.Errorf("%s: the error should name the full key and the one-cpu rule, got: %v", p, err)
			}
		}
		for _, bad := range []string{"-1", "one", "0-", ",0", "$(id -u)"} {
			c := validContainerConfig(p, "true")
			setMonitorCPUSet(c, p, bad)
			err := c.Validate(p)
			if err == nil || !strings.Contains(err.Error(), platformKey(p)+".resources.monitorCpuset") {
				t.Errorf("%s: resources.monitorCpuset %q: err = %v, want a refusal naming the key", p, bad, err)
			}
		}
		// A backwards range is refused on the grammar's own terms, ahead of the count
		// check -- which would also reject it, less clearly. The value is not shown.
		c := validContainerConfig(p, "true")
		setMonitorCPUSet(c, p, "3-0")
		err := c.Validate(p)
		if err == nil || !strings.Contains(err.Error(), "low to high") ||
			!strings.Contains(err.Error(), platformKey(p)+".resources.monitorCpuset") {
			t.Errorf("%s: expected the backwards-range error naming the key, got: %v", p, err)
		}
		if err != nil && strings.Contains(err.Error(), "3-0") {
			t.Errorf("%s: the error must not show the value: %v", p, err)
		}
	}
}

// TestCPUSetCount is the arithmetic behind the size check: ranges are inclusive
// and a comma-separated list sums.
func TestCPUSetCount(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want int
	}{
		{"0", 1}, {"0-1", 2}, {"0-11", 12}, {"2-2", 1},
		{"0,2,4", 3}, {"0-3,8", 5}, {"0-1,4-5", 4},
	} {
		if got := cpuSetCount(tc.in); got != tc.want {
			t.Errorf("cpuSetCount(%q) = %d, want %d", tc.in, got, tc.want)
		}
	}
	// Every tier's own default must satisfy the size check it would face.
	for _, v := range []int{100, 1000, 10000, 100000, 200000} {
		cpu := scalingTiers[v].cpu
		n, _ := strconv.Atoi(cpu)
		if got := cpuSetCount(cpuSetRange(cpu)); got != n {
			t.Errorf("tier %d derives a cpuset of %d cpus, want %s", v, got, cpu)
		}
	}
}

// TestApplyScalingTierDefaultsCPUSetPerTier drives the published table through the
// real ApplyDefaults, on both container platforms, and checks it disturbs neither
// Scaling.CPU (the Kubernetes CR still renders from it) nor the k8s memory default.
func TestApplyScalingTierDefaultsCPUSetPerTier(t *testing.T) {
	for _, tc := range []struct {
		conns  int
		cpu    string
		cpuset string
	}{
		{100, "2", "0-1"}, {1000, "2", "0-1"}, {10000, "4", "0-3"},
		{100000, "8", "0-7"}, {200000, "12", "0-11"},
	} {
		for _, p := range []Platform{Docker, Podman} {
			c := &Config{}
			c.Scaling.MaxConnections = tc.conns
			c.ApplyDefaults(p)
			if got := c.ContainerBlock(p).Resources.CPUSet; got != tc.cpuset {
				t.Errorf("%s tier %d: cpuset = %q, want %q", p, tc.conns, got, tc.cpuset)
			}
			if c.Scaling.CPU != tc.cpu {
				t.Errorf("%s tier %d: Scaling.CPU = %q, want %q", p, tc.conns, c.Scaling.CPU, tc.cpu)
			}
			if c.K8s.Resources.Memory != "" {
				t.Errorf("%s tier %d: a container platform filled K8s.Resources.Memory = %q",
					p, tc.conns, c.K8s.Resources.Memory)
			}
		}
	}
}

func TestValidateContainerCPUSet(t *testing.T) {
	for _, p := range []Platform{Docker, Podman} {
		// The two likely mistakes: a core count, and a memlock-style -1.
		for _, bad := range []string{"-1", "4 cores", "0-", ",0", "0,,1", "0 - 3", "0-3,", "all", "1.5", "0x1", "$(id -u)"} {
			c := validContainerConfig(p, "true")
			setContainerCPUSet(c, p, bad)
			if err := c.Validate(p); err == nil {
				t.Errorf("%s: resources.cpuset %q was accepted", p, bad)
			}
		}
		// A backwards range is refused by the module's grammar, which says so.
		c := validContainerConfig(p, "true")
		setContainerCPUSet(c, p, "3-0")
		err := c.Validate(p)
		if err == nil || !strings.Contains(err.Error(), "low to high") {
			t.Errorf("%s: expected the backwards-range error, got: %v", p, err)
		}

		c = validContainerConfig(p, "true")
		setContainerCPUSet(c, p, "4 cores")
		if err := c.Validate(p); err == nil || !strings.Contains(err.Error(), platformKey(p)+".resources.cpuset") {
			t.Fatalf("%s: expected a resources.cpuset error naming the full key, got: %v", p, err)
		}

		// The fixture is the container default tier, 1000 connections -> 2 cores, so
		// every accepted value names exactly two cpus. WHICH two is the operator's --
		// that is a host fact the tier cannot know -- but how many is not.
		for _, good := range []string{"0-1", "2-3", "8-9", "0,2", "3,7", ""} {
			c := validContainerConfig(p, "true")
			setContainerCPUSet(c, p, good)
			if err := c.Validate(p); err != nil {
				t.Errorf("%s: resources.cpuset %q was rejected: %v", p, good, err)
			}
		}
		// A set of the wrong SIZE silently resizes the broker, which is the one
		// mistake the tier exists to prevent.
		for _, wrong := range []struct {
			set  string
			cpus int
		}{{"0", 1}, {"0-3", 4}, {"0-11", 12}, {"0,2,4", 3}} {
			c := validContainerConfig(p, "true")
			setContainerCPUSet(c, p, wrong.set)
			err := c.Validate(p)
			if err == nil {
				t.Errorf("%s: resources.cpuset %q names %d cpus at a 2-core tier and was accepted",
					p, wrong.set, wrong.cpus)
				continue
			}
			if !strings.Contains(err.Error(), "sizes this broker for 2") ||
				!strings.Contains(err.Error(), platformKey(p)+".resources.cpuset") {
				t.Errorf("%s: the error should name the full key and the tier's core count, got: %v", p, err)
			}
		}
	}
}

// --- Scaling.UnmarshalYAML: the dual-spelling allowlist ----------------------

// decodeScaling runs a document through the same strict decoder Load uses, up
// to but NOT including ApplyDefaults/Validate -- so an explicit 0 is still
// visible here, the same reason decodeCommand (command_test.go) stops short
// of the full Load pipeline. Every case below exercises the real schema path,
// including Scaling.UnmarshalYAML, rather than a bare Scaling built in Go.
func decodeScaling(t *testing.T, doc string) (*Config, error) {
	t.Helper()
	var c Config
	dec := yaml.NewDecoder(strings.NewReader(doc))
	dec.KnownFields(true)
	err := dec.Decode(&c)
	return &c, err
}

// TestScalingDualSpellingAliasesTheSameField pins rule B: a friendly name and
// its destination broker setting both write the one typed field -- and an
// explicit 0 survives decode (defaulting is ApplyDefaults' job, not the
// decoder's), the same property TestScalingReachesContainersAsEnv pins at the
// render layer.
func TestScalingDualSpellingAliasesTheSameField(t *testing.T) {
	for _, tc := range []struct {
		name string
		doc  string
		get  func(*Scaling) int
		want int
	}{
		{"friendly maxConnections", "scaling:\n  maxConnections: 1000\n",
			func(s *Scaling) int { return s.MaxConnections }, 1000},
		{"destination maxConnections", "scaling:\n  system_scaling_maxconnectioncount: 1000\n",
			func(s *Scaling) int { return s.MaxConnections }, 1000},
		{"friendly maxBridges", "scaling:\n  maxBridges: 25\n",
			func(s *Scaling) int { return s.MaxBridges }, 25},
		{"destination maxBridges", "scaling:\n  system_scaling_maxbridgecount: 25\n",
			func(s *Scaling) int { return s.MaxBridges }, 25},
		{"explicit zero survives decode", "scaling:\n  maxKafkaBridge: 0\n",
			func(s *Scaling) int { return s.MaxKafkaBridge }, 0},
		{"omitted key decodes to zero", "scaling:\n  maxConnections: 1000\n",
			func(s *Scaling) int { return s.MaxBridges }, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, err := decodeScaling(t, tc.doc)
			if err != nil {
				t.Fatalf("decode %q: %v", tc.doc, err)
			}
			if got := tc.get(&c.Scaling); got != tc.want {
				t.Errorf("got %d, want %d", got, tc.want)
			}
		})
	}
}

// TestScalingUnknownKeyFailsAtLoad is the property the custom decoder is most
// likely to have silently destroyed: a custom UnmarshalYAML takes over
// decoding for the whole struct, and yaml.v3's KnownFields(true) never
// reaches inside it, so without Scaling.UnmarshalYAML doing its own policing,
// BOTH cases here would decode clean, leave the real field at zero, and
// ApplyDefaults would silently size the broker at the default tier. The
// second case is a REAL broker setting this tool does not map
// (system_scaling_maxtransactedsessioncount), not a typo -- proving the
// allowlist is closed rather than open passthrough for anything
// system_scaling_*-shaped.
func TestScalingUnknownKeyFailsAtLoad(t *testing.T) {
	for _, tc := range []struct{ name, doc, want string }{
		{"typo", "scaling:\n  maxConections: 1000\n", "scaling.maxConections is not a scaling setting"},
		{"unmapped real broker setting", "scaling:\n  system_scaling_maxtransactedsessioncount: 500\n",
			"scaling.system_scaling_maxtransactedsessioncount is not a scaling setting"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := writeTempYAML(t, tc.doc)
			_, err := Load(path, K8s)
			if err == nil {
				t.Fatalf("%s: expected an error, got none", tc.name)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("%s: error = %v, want it to contain %q", tc.name, err, tc.want)
			}
			// Stays a schema error, the same shape TestLoadUnknownFieldHasNoConvertHint
			// pins for a top-level typo -- this is the same failure, one level deeper.
			if !strings.Contains(err.Error(), "parse env file") {
				t.Errorf("%s: error should keep the schema-error shape, got: %v", tc.name, err)
			}
		})
	}
}

// TestScalingBothSpellingsAtOnceFails pins rule D: a file naming a setting
// under both its friendly and destination spelling is refused rather than
// silently letting the second win, and the error names both keys.
func TestScalingBothSpellingsAtOnceFails(t *testing.T) {
	path := writeTempYAML(t, "scaling:\n  maxConnections: 1000\n  system_scaling_maxconnectioncount: 1000\n")
	_, err := Load(path, K8s)
	if err == nil {
		t.Fatal("setting both spellings of one setting should fail to load")
	}
	for _, want := range []string{"scaling.system_scaling_maxconnectioncount", "scaling.maxConnections"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error should name %q, got: %v", want, err)
		}
	}
}

// TestScalingSameKeyTwiceFails covers the collateral cost of walking the
// mapping by hand: yaml.v3's own duplicate-key rejection (uniqueKeys) never
// runs on content a custom UnmarshalYAML reads itself, so this is now this
// method's job, with its own wording distinct from the two-spellings case.
func TestScalingSameKeyTwiceFails(t *testing.T) {
	_, err := decodeScaling(t, "scaling:\n  maxConnections: 1000\n  maxConnections: 2000\n")
	if err == nil {
		t.Fatal("the same scaling key set twice should fail to decode")
	}
	if !strings.Contains(err.Error(), "scaling.maxConnections is set twice") {
		t.Errorf("error should say the key is set twice, got: %v", err)
	}
}

// TestScalingDeniesDerivedFields pins the denylist: scaling.cpu is fixed by
// the maxConnections tier, so neither spelling belongs in this schema, and the
// operator gets a reason rather than the generic unknown-key message.
func TestScalingDeniesDerivedFields(t *testing.T) {
	for _, tc := range []struct{ name, doc, want string }{
		{"cpu", "scaling:\n  cpu: \"4\"\n", "scaling.cpu is fixed by the maxConnections tier"},
		{"messagingNodeCpu", "scaling:\n  messagingNodeCpu: \"4\"\n", "messagingNodeCpu is fixed by the maxConnections tier"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := writeTempYAML(t, tc.doc)
			_, err := Load(path, K8s)
			if err == nil {
				t.Fatalf("%s: expected an error, got none", tc.name)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("%s: error = %v, want it to contain %q", tc.name, err, tc.want)
			}
		})
	}
}

// TestScalingMustBeAMapping covers the one non-mapping-kind branch:
// Scaling.UnmarshalYAML must refuse a scalar or sequence the same way
// Command.UnmarshalYAML refuses a kind it does not accept, rather than
// panicking on value.Content.
func TestScalingMustBeAMapping(t *testing.T) {
	for _, tc := range []struct{ name, doc string }{
		{"scalar", "scaling: oops\n"},
		{"sequence", "scaling:\n  - 1\n  - 2\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := writeTempYAML(t, tc.doc)
			_, err := Load(path, K8s)
			if err == nil || !strings.Contains(err.Error(), "scaling must be a mapping") {
				t.Errorf("%s: expected the mapping error, got: %v", tc.name, err)
			}
		})
	}
}

// TestScalingValueTypeErrorIsActionable: a value of the wrong type still
// surfaces yaml's own decode error, naming the offending key, rather than
// falling through to a zero value with nothing said about it.
func TestScalingValueTypeErrorIsActionable(t *testing.T) {
	path := writeTempYAML(t, "scaling:\n  maxConnections: not-a-number\n")
	_, err := Load(path, K8s)
	if err == nil {
		t.Fatal("a non-numeric scaling value should fail to load")
	}
	if !strings.Contains(err.Error(), "scaling.maxConnections") {
		t.Errorf("error should name the offending key, got: %v", err)
	}
}

// TestScalingMaxPoolIsAnUnknownKey: scaling.maxPool is no longer decoded at all, so a
// file carrying it is refused by the scaling block's own closed allowlist, naming the
// key, instead of by a removal message.
func TestScalingMaxPoolIsAnUnknownKey(t *testing.T) {
	path := writeTempYAML(t, "scaling:\n  maxPool: 10000\n")
	_, err := Load(path, K8s)
	if err == nil || !strings.Contains(err.Error(), "scaling.maxPool is not a scaling setting") {
		t.Fatalf("expected the unknown scaling key error through Load, got: %v", err)
	}
	if strings.Contains(err.Error(), "was removed") {
		t.Errorf("the removal message is gone with the key, got: %v", err)
	}
	if !strings.Contains(err.Error(), "docs/migration.md") {
		t.Errorf("an unknown scaling key should point at docs/migration.md like every unknown key, got: %v", err)
	}
}

// TestRetiredContainerLimitKeysAreUnknownKeys: shmSize, ulimits.nofile and ulimits.memlock
// are fixed by this tool and have no key, and the old docker.container and podman.container
// block is gone, so each is an unknown key refused at decode naming its full path -- not a
// retired key with its own message.
func TestRetiredContainerLimitKeysAreUnknownKeys(t *testing.T) {
	for _, tc := range []struct{ name, doc, want string }{
		{"docker.shmSize", "docker:\n  shmSize: 1g\n", "the key docker.shmSize is not one this tool reads"},
		{"docker.ulimits.nofile", "docker:\n  ulimits:\n    nofile: \"1024:1024\"\n",
			"the key docker.ulimits.nofile is not one this tool reads"},
		{"podman.ulimits.memlock", "podman:\n  ulimits:\n    memlock: \"-1\"\n",
			"the key podman.ulimits.memlock is not one this tool reads"},
		{"docker.container block", "docker:\n  container:\n    dataDir: /opt/solace/data\n",
			"the key docker.container is not one this tool reads"},
		{"podman.container block", "podman:\n  container:\n    dataDir: /opt/solace/data\n",
			"the key podman.container is not one this tool reads"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := DecodeStrict([]byte(tc.doc))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("err = %v, want it to contain %q", err, tc.want)
			}
		})
	}
}

// TestContainerCoreLimitIsLive: ulimits.core decodes, loads and reaches the config as
// written through the whole pipeline -- defaulting to Solace's recommended unlimited when
// omitted -- and a malformed one is refused naming <platform>.ulimits.core.
func TestContainerCoreLimitIsLive(t *testing.T) {
	doc := func(core string) string {
		return "image:\n  name: solace/solace-pubsub-standard\n  tag: 10.10.1.35\nsemp:\n  adminPass: s3cret\n" +
			"redundancy:\n  enabled: \"false\"\ndocker:\n  dataDir: /opt/solace/data\n" + core
	}
	c, err := Load(writeTempYAML(t, doc("  ulimits:\n    core: \"0\"\n")), Docker)
	if err != nil {
		t.Fatalf("ulimits.core must load: %v", err)
	}
	if got := c.Docker.Ulimits.Core; got != "0" {
		t.Errorf("ulimits.core = %q, want 0 as written", got)
	}
	c, err = Load(writeTempYAML(t, doc("")), Docker)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if got := c.Docker.Ulimits.Core; got != ContainerCore {
		t.Errorf("omitted ulimits.core = %q, want the default %q", got, ContainerCore)
	}
	_, err = Load(writeTempYAML(t, doc("  ulimits:\n    core: unlimited\n")), Docker)
	if err == nil || !strings.Contains(err.Error(), "docker.ulimits.core") {
		t.Errorf("a malformed core limit must be refused naming the key, got: %v", err)
	}
}
