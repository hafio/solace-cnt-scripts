package container

import (
	"testing"

	"solace/internal/config"
	"solace/internal/render"
)

// mustCompose and mustQuadlet render the artifact the Manager is about to deploy and fail
// the test on the shared module's problems: every Manager test holds a Config the module
// accepts, and the error path has its own tests in the render package.
func mustCompose(t testing.TB, c *config.Config, id config.NodeIdentity) []byte {
	t.Helper()
	b, err := render.Compose(c, id)
	if err != nil {
		t.Fatalf("render.Compose: %v", err)
	}
	return b
}

func mustQuadlet(t testing.TB, c *config.Config, id config.NodeIdentity) []byte {
	t.Helper()
	b, err := render.Quadlet(c, id)
	if err != nil {
		t.Fatalf("render.Quadlet: %v", err)
	}
	return b
}

// mustQuadletDigest is the digest the deploy label of this Config's unit carries, the value a
// running container created from it reports (podman.Changed compares it with the new unit's).
func mustQuadletDigest(t testing.TB, c *config.Config, id config.NodeIdentity) string {
	t.Helper()
	f, err := render.QuadletFile(c, id)
	if err != nil {
		t.Fatalf("render.QuadletFile: %v", err)
	}
	return f.Digest
}
