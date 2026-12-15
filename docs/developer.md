# Developer guide

> [!WARNING]
> **Not a supported Solace product.** `solace-util` was created by Solace
> Professional Services and is supported only by Solace Professional Services --
> not by Solace Support. For help with this tool, contact your Solace
> Professional Services representative rather than opening a Solace Support
> case. This notice covers this tool only, not the Solace PubSub+ Event Broker
> or the EventBroker Operator that it deploys and operates.

Building, testing, and releasing `solace-util`. For using the tool see
[README.md](../README.md); for the conventions the code follows see
[CLAUDE.md](../CLAUDE.md).

## Build

Building from source needs Go 1.27 or later ([Toolchain pin](#toolchain-pin)). Quick local
build:

```
go build -o solace-util .
```

Through the dev scripts, which is what CI and the release pipeline use:

```
scripts/dev.ps1 build      # Windows -- the host's target
./scripts/dev.sh build     # Linux/macOS
```

`build` emits `dist/solace-util-<os>-<arch>` (Windows gets a `.exe` suffix). `TARGET_OS` and
`TARGET_ARCH` pick the target; unset means the host. `dist` cross-compiles all four release
targets -- linux/amd64, linux/arm64, darwin/arm64, windows/amd64 -- in one go. Both build
with `CGO_ENABLED=0 -trimpath` and `-ldflags '-s -w -X <a> -X <b>'`, where `<a>` is
`solace/internal/cli.version=<version>` and `<b>` is
`github.com/hafio/go-deploy-utility/internal/libver.value=<libver>`.

`<libver>` is the shared module's version from `go list -m`: the pinned tag in `go.mod`, or
`devel` when `go.work` replaces the module with a local checkout. It is computed once per
run, and the linker ignores it until the binary links `internal/libver`.

`<version>` is `git describe --tags --dirty --always`: on a tag push HEAD is exactly
the pushed tag, so a release binary reports e.g. `v1.2.3`, matching the GitHub
release; a local build between tags reports a pseudo-version like
`v1.2.3-5-gabc1234-dirty`. The quick local `go build` above stamps nothing and reports
`dev`. `solace-util version` prints that value plus the Go toolchain and the OS/arch the
binary was built for.

## Dev script tasks

`scripts/dev.ps1` and `scripts/dev.sh` are behaviourally identical and own every
build/test/scan command. The workflows call task names only, so local runs match CI:

| Task | Does |
| --- | --- |
| `tidy` | `go mod tidy` |
| `vet` | `go vet ./...` |
| `build` | Compile -> `dist/solace-util-<os>-<arch>[.exe]`. See [Build](#build) above |
| `test` | `go test -count=1 ./...` (race on by default on `dev.sh`; opt-in on `dev.ps1` with `SOLACE_RACE=1`). A race run defaults `GORACE` to `atexit_sleep_ms=0` when it is unset, since the race detector's 1s pause before every clean exit -- every test binary, and every helper child `internal/engine` re-runs -- was most of the wall time |
| `regen` | Rewrite the committed goldens -- see [Goldens](#goldens). Deliberately **outside** `all`/`full`, since a gate must not rewrite what it compares against |
| `cov` | Coverage profile -> `coverage/coverage.html` + `.out`, prints the total. Never races, on either script: `test` is the race run, so `cov` does not repeat it just to collect coverage, and the total does not depend on the cover mode |
| `scan` | `go tool govulncheck -format json` (version pinned in `go.mod`/`go.sum`), judged by [internal/tools/vulnjudge](../internal/tools/vulnjudge) -- **fatal** on a fixable vulnerability this module calls, **warns and passes** on one with no released fix. Raw stream kept at `scripts/logs/scan.json` |
| `dist` | Local convenience: cross-compile all four release targets into `dist/`. Also accepted as `binaries` |
| `graphify` | Refresh `graphify-out/`. Local only; skipped when `CI` is set |
| `all` | `build vet test` -- the fast inner loop; CI runs `all scan` |
| `full` | `all` + `cov scan graphify` -- the pre-tag sweep |

## Gates

Run the local gate with `scripts/dev.ps1 all scan` (or `./scripts/dev.sh all scan`), and
`full` before tagging. Per-task logs land in `scripts/logs/<task>.log`, each closing with a
`<timestamp> | <task> | <duration>s | OK|FAILED` footer; coverage HTML in
`coverage/coverage.html`.

Current test coverage is 97.7% as of 2026-11-11 under go1.27.4 (go1.27.0 counted statements
differently and read 97.9% for the same tests; docs/test.md "Coverage"), recorded in
`scripts/logs/cov.log`. **The
previous total is the local floor**: if a change lands lower, either add the missing tests or
say in the change which number moved and why (deleting dead code or a weak test can
legitimately lower it). This is a local mechanism -- a CI runner is a fresh checkout with no
prior cov log, so the pipeline cannot catch a coverage regression and is not expected to.
[test.md](test.md) carries the per-package breakdown behind this total -- update both in the
same change so they cannot drift apart.

## Goldens

Several committed files are generated and byte-compared by the test suite, so `test` fails
while any of them is stale. `regen` is the one task that rewrites them:

| Golden | Generated by |
| --- | --- |
| [commands.md](commands.md) | `TestCommandDocs` in [internal/cli/commanddoc_test.go](../internal/cli/commanddoc_test.go), from the live cobra tree |
| [abbreviation.md](abbreviation.md) | `TestAbbreviationDocs` in [internal/cli/abbrevdoc_test.go](../internal/cli/abbrevdoc_test.go), from the three [abbrev](https://github.com/hafio/go-deploy-utility/tree/main/abbrev) sets plus pflag's shorthands. Shares the same `-update` flag, so one `regen` rewrites both |
| [import.md](import.md) | `TestImportDocs` in [internal/broker/importdoc_test.go](../internal/broker/importdoc_test.go), from the section classification in [internal/broker/sections.go](../internal/broker/sections.go) |
| `internal/render/testdata/*.golden` | the render package's manifest tests |
| `internal/k8s/testdata/*.golden` | the k8s package's manifest tests |
| `internal/convert/testdata/*.golden` | the convert package's conversion tests |
| [../env/sample.yaml](../env/sample.yaml) | `TestSampleYAMLMatchesTheFullExample` in [internal/examples/examples_test.go](../internal/examples/examples_test.go), from `internal/examples/assets/full.yaml` -- the template a bare `solace-util examples` prints. `regen` runs this package **first**, because the render and k8s goldens are rendered from the sample it rewrites |
| the `GEN` block of [../solace-yaml-generator.html](../solace-yaml-generator.html) | `TestGeneratorPageEmbedsTheCLI` in [internal/k8s/generatorpage_test.go](../internal/k8s/generatorpage_test.go), from the embedded operator bundle and `config.ApplyDefaults`. Only the block between its `BEGIN GENERATED` and `END GENERATED` lines is rewritten; the rest of the page is hand-written -- see [The env-file generator page](#the-env-file-generator-page) |

`regen` walks `./internal/examples ./internal/cli ./internal/convert ./internal/render
./internal/k8s ./internal/broker` in that order (both scripts' `task_regen`/`Task-regen`).
Only the first position is load-bearing, for the reason in the row above; `./internal/broker`
is last because it was added last, not because anything downstream depends on it -- unlike
`env/sample.yaml`, `docs/import.md` is generated straight from `sections.go`, so nothing else's
golden is rendered from it.

Never hand-edit one. A stale-golden failure names the file and the first differing line;
the fix is `regen`, then review the diff before committing it. Any command, flag, `Short`
or `Long` change therefore means regenerating `commands.md` in the same change.

## The env-file generator page

[solace-yaml-generator.html](../solace-yaml-generator.html) is one self-contained page,
opened from disk in a browser. Its form covers every env-file key; it writes the env file,
lists what `config.Load` would refuse, and previews the two Kubernetes artifacts:
`solace-util operator generate` and `solace-util broker generate`. For anything the form can
express, both previews are meant to be byte-identical to what the CLI renders from the env
file shown. A value given as an `*Env` reference shows as `<value of $NAME>`, since only the
CLI reads the variable.

Two halves, kept in step differently:

- **What is copied from Go is generated.** The operator bundle and every default the page
  shows sit in its `GEN` block. `TestGeneratorPageEmbedsTheCLI` fails while that block is
  stale -- a bundle bump, a changed default -- and `regen` rewrites it. The test also fails
  when the bundle gains a template action the page's renderer does not implement, which
  regen cannot fix: extend `renderOperatorTemplate`, then the test's `pageOperatorActions`.
- **What is logic is hand-written** -- the env-file emitter and the ports of
  `render.BrokerCR`, `k8s.GenSecrets`/`GenBroker` and `k8s.GenOperator`. Nothing in the
  suite runs the JavaScript, so a change to any of those Go renderers or to the env-file
  schema needs the matching edit in the page, and this cross-check before it ships. The
  page's key names are pinned by no test: after a key move such as the one in
  [migration.md](migration.md), the downloaded `env.yaml` must also pass
  `solace-util validate`, which names any key the page still writes in its old spelling.

The cross-check. Open the page, set up a scenario, download `env.yaml`, then:

```
solace-util operator generate -e env.yaml --platform kubernetes > operator.cli.yaml
solace-util broker generate -e env.yaml --platform kubernetes > broker.cli.yaml
diff operator.cli.yaml operator.yaml        # the page's Download from each panel
diff broker.cli.yaml broker.yaml
solace-util broker generate -e env.yaml --platform docker    # or podman: must load
```

Both diffs must be empty, using literal secrets and the certificate files picked in the TLS section,
except that the page cannot know two build-stamped annotation values: it writes
`deploy.solace.com/lib` as `go-deploy-devel` and no `deploy.solace.com/version` line, so a released
binary's output differs from the page's on those lines alone (the page ports `render.Owner`, the CR
and the Secrets as the shared module writes them). Run it for the form's defaults (no service ports,
so neither CR carries `ports:`); an explicit port list with a service port that differs from its
container port and a `/UDP` entry; HA with TLS files, registry credentials, additional users, a
monitor password and a PSK; existing claims with pod metadata and node and pod affinity; replication
with each kind of `via`; and a rootless podman file.

## Tests

[test.md](test.md) catalogues every test in the repo -- what each one proves, the
per-package fixtures and doubles to reuse, and the injectable seams. Read it before adding a
test, and update it in the same change when you add or remove one.

That suite runs with no cluster, no container engine and no broker, which is what keeps it
fast -- and also what leaves a handful of comments in the code marked `ASSUMED, NOT VERIFIED`
or `NEEDS VERIFICATION`. Each one names what is assumed and what would settle it; they are
checked by hand against real infrastructure, since the behaviour in question belongs to a
container engine or a live broker rather than to this code.

## Toolchain pin

The Go toolchain is pinned by the `toolchain` line in [go.mod](../go.mod), not just the `go`
line: `go 1.27` is a minimum, so a machine with an older Go would otherwise build against
the *oldest* 1.27 patch and ship its unpatched standard library. Both dev scripts export
`GOTOOLCHAIN` from that line unless you set it yourself, so an exported `GOTOOLCHAIN=local`
cannot quietly bypass the pin. `scan` reports standard library vulnerabilities like any
other -- when it does, raise that `toolchain` line to the release that fixes them and
re-run the gate.

## Releases

[.github/workflows/tag.yml](../.github/workflows/tag.yml) is the only automatic pipeline:
pushing a `v*` tag runs the gates on Ubuntu and Windows, cross-compiles the targets in the
`BUILD_TARGETS` repo variable, and creates a GitHub release with the binaries and
`SHA256SUMS.txt` -- only if everything passed.
[.github/workflows/ci.yml](../.github/workflows/ci.yml) runs the gates and is reused by the
tag pipeline; it does **not** run on ordinary pushes or PRs (only on `workflow_dispatch` and
PRs that touch the workflows or the dev scripts), so `full` on a clean checkout before
tagging is what catches a file you never committed.

```
./scripts/dev.sh full          # clean checkout, everything green
git tag v0.1.0 && git push origin v0.1.0
```

## Repository layout

| Path | Contents |
| --- | --- |
| `main.go` | Entry point (`cli.Execute()`). |
| `internal/config` | Env-file schema, loading, defaults, validation, role helpers. The keys shared with solmq-conn-util are the module's `envblock` types, inlined; see [The env file in code](#the-env-file-in-code). |
| `internal/engine` | Wiring over the shared `runner` package: the `--verbose` announcer, `NoEnv` (every holder but compose refuses child environment), `IsEcho`, and the stream helpers `Run`, `Output` and `Interactive`. Exec, echo and quoting are the shared module's. |
| `internal/render` | The broker CR, the compose file and the quadlet unit, each described here and written by the module's `kubernetes.Custom`, `compose.File` and `quadlet.Unit` (`brokercr.go`, `container.go`; `render.go` holds the entry points and the broker's env pairs and secrets). `owner.go` is the ownership identity every artifact carries and `Problems`, which prints the module's refusals as one list. The artifacts are checked with `containerart/artifacttest`. |
| `internal/broker` | Platform-agnostic config/verify operations over an injected transport. |
| `internal/k8s` | Kubernetes cluster/operator operations and the kubectl transport. |
| `internal/container` | Docker/Podman host operations (Manager) and the node-local `<runtime> exec`/`cp` transport. Its engine commands (info, compose on stdin, lifecycle, listing, exec, upload, logs) come from the module's `containercli`, container reads from `containercli/inspect`, and secret labels from `podman`; the Manager compares, asks, then writes (`deployPodman`, `deployDocker`). |
| `internal/convert` | Legacy bash env -> YAML converter behind `solace-util convert`. |
| `internal/output` | The one package that owns every stdout/stderr shape (tags, sections, tables). |
| `internal/cli` | Cobra command tree and handlers. |
| `internal/tools/vulnjudge` | Dev-only judge the `scan` task pipes govulncheck JSON through. |
| `internal/examples` | The embedded env-file templates `examples` prints, and the generator for `env/sample.yaml`. |
| `env/` | Config files. `sample.yaml` is generated -- edit `internal/examples/assets/full.yaml`. |
| `solace-yaml-generator.html` | The browser env-file generator; its `GEN` block is generated (see [The env-file generator page](#the-env-file-generator-page)). |
| `docs/` | [commands.md](commands.md) -- generated CLI reference; [abbreviation.md](abbreviation.md) -- generated glossary of every short form; [configuration.md](configuration.md) -- the env file; [operations.md](operations.md) -- day-2 procedures; [developer.md](developer.md) -- this file; [test.md](test.md) -- the catalogue of every test; [migration.md](migration.md) -- moving an env file from an earlier release; [parity.md](parity.md) -- the Docker, Podman and Kubernetes contract shared with the sibling solmq-conn-util. |
| `scripts/` | `dev.ps1` / `dev.sh` developer tooling. |
| `graphify-out/` | Persistent knowledge graph of the repo. Rebuild with the `graphify` task. |

## The env file in code

`internal/config` does not declare the shared keys itself. `Config`, `DockerConfig`,
`PodmanConfig` and `K8sConfig` inline the shared module's blocks from `envblock` (`Image`,
`Docker`, `Podman`, `Kubernetes`, `Network`, `Resources`, `HealthCheck`, `Secrets`,
`SecurityContext`, `ContainerSecurity`, `Placement`, `Service` and the `extraHosts` entries)
and add this tool's own keys beside them (`monitorCpuset`, `dataDir`, `ulimits`, the
`loadBalancer` keys, the storage and operator blocks, and the rest). The module's other
packages the config package imports are `containerart/workload` (name, port and cpu-set
rules), `kube` (the cluster client's check), `tilde` (a leading `~`), `abbrev`, `charset` (the
character checks, U+0085 included), `envref` and `podman`. `config` still never imports `convert` or `render`.

The load order is the contract (`load` in `internal/config/load.go`):

1. `DecodeStrict`: an unknown key is refused by its full path and line, with a hint naming
   `docs/configuration.md` and `docs/migration.md`; a wrong kind of value is named by its key.
2. `resolveSecretRefs`: the `...Env` references, `image.userEnv` and `image.passEnv` included.
3. `ApplyDefaults` -- this tool's defaults, filled **before** the shared
   check, which fills none of its own. A default that must not be written (`network.mode`) is
   left empty.
4. `expandHomePaths`: `tilde.Expand` on every path key; `resolveQuadletDir`.
5. The check, then `rebaseHostPaths`. `config.Load` runs `Validate`: `refuseUnappliable`
   (`extraHosts` on Kubernetes), then the module's check of the platform's whole key set
   (`sharedProblems`, every problem at once), then `validateOwn`, which stops at the first
   failure. `config.LoadLight` runs `ValidateLight`, which holds only the keys that reach a
   command line to the module's rules.

A command is marked `fullEnv` in `internal/cli/helpers.go` when it reads the whole file
(`validate`, `deploy` and `generate`, on `broker` and `operator`, and the top-level
`validate`); the pre-run hook loads those with `config.Load` and every other command with
`config.LoadLight`, and a broker command on the light check also calls `RequireBrokerTarget`.
A key added to the schema is either in the module's block (add it there first) or one of this
tool's own: decode it with a field, default it in `ApplyDefaults`, check it in `validateOwn`,
and add its row to [configuration.md](configuration.md) and `internal/examples/assets/full.yaml`.
