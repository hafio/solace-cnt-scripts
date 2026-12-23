package container

import (
	"context"
	"slices"
	"strings"
	"testing"

	"solace/internal/config"
)

// dataDirRun is the argv, after `docker`, of the short-lived container that works on ctrCfg's
// data directory: what it may do (grant) and what it runs are the caller's, and the rest is
// the posture every such container has.
func dataDirRun(pull string, grant []string, program string, args ...string) []string {
	argv := []string{"run", "--rm", "--pull", pull, "--network", "none", "--read-only", "--cap-drop", "ALL",
		"--security-opt", "no-new-privileges", "--security-opt", "label=disable"}
	argv = append(argv, grant...)
	argv = append(argv, "--mount", "type=bind,source=/opt/solace/data,target=/var/lib/solace",
		"--entrypoint", program, "solace/solace-pubsub-standard:latest")
	return append(argv, args...)
}

// TestPrepHostOwnsTheDockerDataDirInAContainer: a user in the docker group has no root on the
// host, so docker's data directory gets its owner from a container of the broker image, with
// CHOWN and nothing else. No chown runs on the host, and the login comes first, because the
// container may be the first pull of the image.
func TestPrepHostOwnsTheDockerDataDirInAContainer(t *testing.T) {
	cfg := ctrCfg(config.Docker, "false")
	cfg.Docker.RunAs = "1000001:0"
	cfg.Image.User, cfg.Image.Pass = "repo-user", "repo-pass"
	m, rr, _ := newCapMgr(cfg, config.Docker)
	if err := m.PrepHost(context.Background()); err != nil {
		t.Fatalf("PrepHost: %v", err)
	}
	want := dataDirRun("missing", []string{"--user", "0:0", "--cap-add", "CHOWN"}, "chown", "1000001:0", "/var/lib/solace")
	own := callIndex(rr, "docker", want)
	if own < 0 {
		t.Fatalf("PrepHost should set the owner in a container, want %v:\n%+v", want, rr.Calls())
	}
	mkdir := callIndex(rr, "mkdir", []string{"-p", "/opt/solace/data"})
	login := callIndex(rr, "docker", []string{"login", "--username", "repo-user", "--password-stdin"})
	if mkdir < 0 || login < 0 || own < mkdir || own < login {
		t.Errorf("want mkdir and login before the container, got mkdir %d, login %d, container %d:\n%+v",
			mkdir, login, own, rr.Calls())
	}
	for _, c := range rr.Calls() {
		if c.Name() == "chown" {
			t.Errorf("docker must not chown on the host: %v", c.Args())
		}
	}
}

// TestDockerDataDirContainerPullPolicy: `never` forbids the pull here as it does in compose;
// every other word leaves the pull to compose and takes the image only when it is missing.
func TestDockerDataDirContainerPullPolicy(t *testing.T) {
	for policy, want := range map[string]string{"never": "never", "missing": "missing", "always": "missing", "daily": "missing", "": "missing"} {
		cfg := ctrCfg(config.Docker, "false")
		cfg.Docker.ImagePullPolicy = policy
		m, rr, _ := newCapMgr(cfg, config.Docker)
		if err := m.PrepHost(context.Background()); err != nil {
			t.Fatalf("%q: PrepHost: %v", policy, err)
		}
		if !hasCall(rr, "docker", dataDirRun(want, []string{"--user", "0:0", "--cap-add", "CHOWN"}, "chown", "0:0", "/var/lib/solace")) {
			t.Errorf("imagePullPolicy %q: want --pull %s:\n%+v", policy, want, rr.Calls())
		}
	}
}

// TestDockerDataDirContainerNeverWidens: neither container is privileged, joins a host
// namespace, relabels the directory (a private label would take it from a running broker) or
// adds a capability other than CHOWN, and the one that removes files adds none.
func TestDockerDataDirContainerNeverWidens(t *testing.T) {
	m, rr, _ := newCapMgr(ctrCfg(config.Docker, "false"), config.Docker)
	if err := m.PrepHost(context.Background()); err != nil {
		t.Fatalf("PrepHost: %v", err)
	}
	if err := m.Delete(context.Background(), true); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	runs := 0
	for _, c := range rr.Calls() {
		args := c.Args()
		if !slices.Contains(args, "run") {
			continue
		}
		runs++
		line := strings.Join(args, " ")
		for _, bad := range []string{"--privileged", "--pid", "--ipc", "--userns", "--network host", "-v ", "--volume", ":Z", ":z", "seccomp="} {
			if strings.Contains(line, bad) {
				t.Errorf("the container must not carry %q: %s", bad, line)
			}
		}
		if caps, chown := strings.Count(line, "--cap-add"), slices.Contains(args, "chown"); chown && caps != 1 || !chown && caps != 0 {
			t.Errorf("want one added capability for chown and none otherwise, got %d: %s", caps, line)
		}
	}
	if runs != 2 {
		t.Errorf("want one container for the owner and one for the purge, got %d:\n%+v", runs, rr.Calls())
	}
}

// TestDeleteDockerPurgeNeedsTheImageBeforeItRemovesAnything: a remove needs only the keys it
// uses, and with --delete-data on docker the image is one of them. Without it the command
// stops before the broker is taken down; a remove that keeps the data does not ask for it.
func TestDeleteDockerPurgeNeedsTheImageBeforeItRemovesAnything(t *testing.T) {
	for _, drop := range []func(*config.Config){
		func(c *config.Config) { c.Image.Name = "" },
		func(c *config.Config) { c.Image.Tag = "" },
	} {
		cfg := ctrCfg(config.Docker, "false")
		drop(cfg)
		m, rr, _ := newCapMgr(cfg, config.Docker)
		err := m.Delete(context.Background(), true)
		if err == nil || !strings.Contains(err.Error(), "image.name and image.tag") {
			t.Errorf("Delete with purge and no image = %v, want an error naming the two keys", err)
		}
		if line := hostChange(rr); line != "" {
			t.Errorf("nothing may be removed before the refusal, got %q", line)
		}
		if err := m.Delete(context.Background(), false); err != nil {
			t.Errorf("a remove that keeps the data needs no image, got %v", err)
		}
	}
}

// TestDockerDataDirContainerRefusedClient: a docker.cli the module refuses stops both steps
// before a container runs.
func TestDockerDataDirContainerRefusedClient(t *testing.T) {
	cfg := ctrCfg(config.Docker, "false")
	cfg.Docker.CLI = "two words"
	m, rr, _ := newCapMgr(cfg, config.Docker)
	for name, step := range map[string]func(context.Context) error{
		"owner": m.ownDockerDataDir, "purge": m.emptyDockerDataDir,
	} {
		if err := step(context.Background()); err == nil {
			t.Errorf("%s: a refused docker.cli must fail the step", name)
		}
	}
	if len(rr.Calls()) != 0 {
		t.Errorf("nothing may run with a refused client: %+v", rr.Calls())
	}
}

// TestBindMountQuotesAsCSV: the engine reads --mount as one CSV record, so a comma or a
// quote in the path cannot add a field to it.
func TestBindMountQuotesAsCSV(t *testing.T) {
	for source, want := range map[string]string{
		"/opt/solace/data":    "type=bind,source=/opt/solace/data,target=/data",
		"/opt/my data":        "type=bind,source=/opt/my data,target=/data",
		"/opt/a,readonly":     `type=bind,"source=/opt/a,readonly",target=/data`,
		`/opt/a",target=/etc`: `type=bind,"source=/opt/a"",target=/etc",target=/data`,
	} {
		if got := bindMount(source, "/data"); got != want {
			t.Errorf("bindMount(%q) = %q, want %q", source, got, want)
		}
	}
}
