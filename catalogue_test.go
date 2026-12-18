package main

import (
	"testing"

	"github.com/hafio/go-deploy-utility/cataloguetest"
)

// TestCatalogueMatchesTheTests holds docs/test.md to the test functions under the module
// root. tmp is scratch, not part of the module's tests.
func TestCatalogueMatchesTheTests(t *testing.T) {
	cataloguetest.Assert(t, ".", cataloguetest.Options{Skip: []string{"tmp"}})
}
