// Command solace is a single CLI for deploying and operating Solace PubSub+
// Event Brokers on Kubernetes (via the EventBroker Operator), Docker, or Podman.
// It presents the same lifecycle verbs on every platform. Not a supported Solace
// product: supported only by Solace Professional Services.
package main

import (
	"os"

	"github.com/hafio/go-deploy-utility/exitcode"
	"github.com/hafio/go-deploy-utility/output"

	"solace/internal/cli"
)

// main reports, then exits with the code exitcode.Code chose: 0 it worked, 2 the
// command line or the env file was wrong, 1 anything else. The classification
// lives in the shared exitcode package, which has tests; the errors it classifies
// are marked in internal/cli -- main stays the one line that cannot be tested. An error
// is printed as the closing line `[fail] <reason>` unless a summary already said it.
func main() {
	err := cli.Execute()
	if err != nil && !output.Printed(err) {
		output.New(os.Stderr).Result("", err)
	}
	os.Exit(exitcode.Code(err))
}
