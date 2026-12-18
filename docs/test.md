# Test catalogue

> [!WARNING]
> **Not a supported Solace product.** `solace-util` was created by Solace
> Professional Services and is supported only by Solace Professional Services --
> not by Solace Support. For help with this tool, contact your Solace
> Professional Services representative rather than opening a Solace Support
> case. This notice covers this tool only, not the Solace PubSub+ Event Broker
> or the EventBroker Operator that it deploys and operates.

Every Go test in this repository, grouped by package and file, with a one-line statement of
what each one proves. Use it to find existing coverage before adding a test, and to spot
what is *not* covered.

This file is maintained by hand. When you add, rename, or delete a test, update the matching
row in the same change as the test.

## Running the tests

Tests are run through the mirrored dev scripts, never with a bare `go test` in CI:

| Want | Windows | Linux/macOS |
| --- | --- | --- |
| Run everything | `scripts\dev.ps1 test` | `./scripts/dev.sh test` |
| Coverage profile + total | `scripts\dev.ps1 cov` | `./scripts/dev.sh cov` |
| Build + vet + test (CI's gate) | `scripts\dev.ps1 all` | `./scripts/dev.sh all` |

- The `test` task runs `go test -count=1 ./...`. Race detection is on by default in `dev.sh`;
  on `dev.ps1` it is opt-in with `SOLACE_RACE=1`. A race run defaults `GORACE` to
  `atexit_sleep_ms=0` when unset: the race detector otherwise pauses 1s before every clean
  exit. Running `go test -race` by hand without it pays that pause again.
- `cov` writes `coverage/coverage.out` and `coverage/coverage.html` and prints the total. It
  never races -- `test` is the race run -- so it is the faster of the two. The
  previous total in `scripts/logs/cov.log` is the local floor -- an unexplained drop is a
  failed gate. CI is a fresh checkout with no prior log, so it cannot catch a coverage
  regression; that check is local only.
- Per-task logs land in `scripts/logs/<task>.log`.

Narrowing a run during development (not a substitute for the gate):

```
go test ./internal/config -run TestResolveEnvPath -v
```

Four packages carry golden files and accept `-update` to regenerate them. The `regen` task
does all four; only run it after eyeballing the diff, since the committed goldens ARE the
reviewed expected output:

```
./scripts/dev.sh regen        # or: .\scripts\dev.ps1 regen
```

`regen` is deliberately absent from `all` and `full`: those gate, and a gate that rewrote
the thing it compares against could never fail. `test` is what reports a stale golden.
The individual invocations behind it, when only one package needs rewriting:

```
go test ./internal/render -update
go test ./internal/k8s -update
go test ./internal/convert -update
go test ./internal/cli -update      # rewrites docs/commands.md
```

Every fixture a test reads must be committed. `bash/` is gitignored in its entirety, so no
test may point at it -- a fresh CI checkout has no such files.

## Summary

101 test files, 1820 test functions. `TestMain` in `internal/cli` is not counted: it takes
`*testing.M`, so it is not a test, and it points `os.Stdin` at an already-closed pipe for the
whole package. That pipe is not a terminal under `confirm.StdinIsTerminal`, so a test that
reaches a confirm helper without injecting `App.Interactive` gets the "pass --no-prompt instead"
error at once instead of blocking on the console the suite was launched from. No test in
`internal/engine` starts a child process any more: running commands is the shared `runner`
package's, and its own tests carry the os/exec helper-process shim.

The counts are the shared module's `cataloguetest` rules, which `TestCatalogueMatchesTheTests`
(`catalogue_test.go`) holds this file to: every `_test.go` file counts, even behind a build
constraint, and every top-level `Test` function with one `*testing.T` parameter, no receiver and
no result counts. `tmp`, `testdata`, `vendor` and dot or underscore directories are not walked.

| Package | Files | Tests |
| --- | --- | --- |
| root (`solace`) | 1 | 1 |
| internal/k8s | 19 | 324 |
| internal/broker | 24 | 510 |
| internal/cli | 16 | 297 |
| internal/config | 19 | 276 |
| internal/container | 12 | 251 |
| internal/convert | 1 | 51 |
| internal/render | 5 | 77 |
| internal/engine | 2 | 12 |
| internal/tools/vulnjudge | 1 | 11 |
| internal/examples | 1 | 10 |
| **Total** | **101** | **1820** |


## Coverage

Last recorded run, from `scripts/logs/cov.log` (2026-11-11), total **97.7%**. Re-run `cov`
after any change; these figures go stale the moment tests move, and the previous total is
the floor the next run has to hold.

**The follow-up to step 4, measured at 98.1%, the new floor.** The engine check before every
docker and podman command, the permission probes of `broker start`, `stop` and `restart`, the
redeploy question before the host preparation, and `--no-prompt` on every platform. The first
`cov` read 97.9%: the refused engine check of seven commands and a failed host preparation had no
test. Rows in `TestAContainerBrokerCommandStopsWhenTheEngineDoesNotAnswer` and
`TestAHostPreparationThatFailsStopsTheDeployBeforeItsFirstWrite` cover them.

**Step 4 of the adoption round, measured at 98.0%, unchanged: printing and exit codes.**
`internal/output` left with its 16 tests, since the shared module's `output` prints every line.
The new paths are tested: the one ending of every command (`closing_test.go`), the exit code
contract (`TestTheExitCodesFollowTheContract` over the module's table), the declined question,
a follow ended by Ctrl-C, the pod reasons that need a person, and the tagged docker and podman
status (`judged_test.go`).

**Step 3 of the adoption round, measured at 98.0%, the new floor: the shared clients.** Every
engine, podman, systemd and kubectl call goes through the module's clients built from
`engine.Setup`; `internal/config/execguard.go` and `--allow-command` left with their tests,
and the podman session rides the clients' `Env` in place of `os.Setenv`. The new paths are
tested: the namespace gate on `nsgate`, the three-key `status --all` find on docker and podman
and the forbidden fallback on Kubernetes, podman remove from the deployed unit's `Secret=`
lines, and the `podman.cli` program check before any secret is written. Lines left uncovered
on purpose: about twelve `c.Kube()` error branches in `internal/k8s` that follow a preflight
which already built the same client.

**Step 2 of the adoption round, measured at 97.8%, unchanged: the artifacts on the shared
module's renderers.** The compose file, the quadlet unit, the broker resource and the Secrets
are written by `compose.File`, `quadlet.Unit` and `kubernetes.Manifest`; the hand-written
writers left with their tests. The first `cov` read 97.6%: 21 new statements had no test,
most of them a caller's path for a renderer's refusal. Tests for 18 of them brought the total
back to 97.8%. Three stay uncovered on purpose: the `Spec` error in `containerSpec` after
`Check` found nothing (the module's `Spec` fails only on a problem `Check` reports), the parse
of the constant memlock limit, and a refused podman program in `checkExtraHostsFloor` (the
program is always `podman`).

**97.9% -> 97.7%, from the toolchain bump to go1.27.4, not from tests.** The same commit
measured 97.9% under `GOTOOLCHAIN=go1.27.0` and 97.7% under go1.27.4. The two profiles cover
exactly the same blocks and leave the same 217 statements uncovered; what changed is the
statement count, 10148 under go1.27.0 and 9085 under go1.27.4. go1.27.0 gave some covered
blocks the statement count of a neighbouring block, so it overstated the total. 97.7% is
the floor from here.

**watch.LoopFrames, measured at 97.9%, unchanged.** `watchLoop` now calls the shared
`watch.LoopFrames` (go-deploy-utility v0.1.2), so a refresh is collected before the screen is
cleared. `App.collectInto` points the report sink (`App.stdout`), the progress line sink
(`App.lineSink`) and, through the new `engine.Redirect`, the stdout and stderr of every command
the report runs at the frame for one refresh; `engine.Run`, `Output`, `RunTee` and `OutputTee`
ask the runner for those streams instead of naming `os.Stdout` and `os.Stderr`.
`TestWatchDrawsTheRefreshAsOneFrame`, `TestWatchDrawsNothingForARefreshCutShort`,
`TestRedirectSendsTheChildsStreamsToItsWriters` and `TestRedirectIsSeenThrough` cover the new
lines, and the total holds the floor.

**S9, measured at 97.9%, unchanged: kube, rbac and nsgate adopted from the shared module.** Every `apply`,
`delete -f -`, namespace read and delete, `scale`, `rollout`, `exec`, upload, `logs`, the
matching `get`s and every `auth can-i` argv is built by the shared `kube` and `kube/rbac`
packages, and the namespace gate is `kube/nsgate`. Code that moved took its tests with it, so the
total can move either way: the local probe type, `canIAnswer`, `canIRefused`, `canIArgs` and
`errNotAllowed` (shared: `rbac.TestAnswer`, `rbac.TestRefused`, `rbac.TestCheck*`), `occupancyKinds`,
`alwaysPresent`, `ignoredKinds`, `bareKind`, `NamespaceContents`' parser,
`NamespaceIsProtected`/`protectedNamespaces` (shared: `nsgate.TestProtected`,
`nsgate.TestOccupants*`), `execArgs` and `shSingleQuote` are gone, and with them
`TestCanIAnswerReadsTheLastLine`, `TestCanIRefusedReadsEveryRefusalSpelling`, the four
`TestNamespaceContents*` tests, `TestNamespaceIsProtectedSharesDeleteNamespacesList`,
`TestDeleteNamespaceProtected` and `TestDeleteNamespaceStopsOnPreflightFailure`. Every new branch
arrived with a test: a refused rollout wait warns and succeeds at `RestartPod`, `RestartRolling`,
`ReplicasStart` and `OperatorScale` while a timeout still fails; a refused read-back in
`ConfirmBrokerApplied` and a refused claims read in `AdminPasswordPreflight` warn; the read probes
(`get` on the broker, claims and Secrets, the cluster-wide broker `list`) are gone and pinned
absent; the namespace gate probes `delete namespaces` before the question and keeps the namespace,
with the removal succeeding, on a refusal, a decline, no terminal, a failed delete, an occupant, an
unreadable or empty answer (`TestOpsK8sRemoveNamespaceIfEmptyKeepsTheNamespaceInDoubt`, now a case
per way out); the CR, what it owns by `ownerReferences`, this env file's Secrets and the default
service account's token Secret are discounted while a retained PVC or a second broker's objects
keep the namespace; `engine.RunTee`/`OutputTee`. The first `cov` read 97.8%, under the 97.9% floor:
the moved code was well covered, and the new command helpers' guard branches were not. Three tests
cover those -- `TestKubeHelpersGuardTheCommand` (every `Cluster` helper over the guarded argv, and
the missing-namespace hint), `TestCreateNamespaceRefusesANamespaceThatIsNotALabel` and
`TestGenBrokerRefusesANamespaceThatIsNotALabel` -- and with them the total is back at 97.9%. Two
error branches in `NewMateChannel` stay uncovered on purpose: `kube.Upload` and `kube.Exec` refuse
only an empty pod or command, and the mate channel always passes both.

**S8, measured at 97.9%, unchanged: the watch loop adopted from the shared module.** `watchLoop` now calls
`watch.Loop`; the screen-clear and section-line formats, the retry on a failed refresh and the
quiet end on Ctrl-C are unchanged (the appended section line is the same 60-column `===` line
`output.Section` printed). `stdoutIsTerminal`, `(*App).sleep`, `enableVT`
(`watch_other.go`, `watch_windows.go`) and the two constants are gone, and with them
`TestWatchSleepHonoursCtrlC` (shared: `watch.TestDefaultSleepHonoursCancel`), so the total can
move either way. New: `--interval` above 1h is refused, covered by the new case and the 1s/1h
bounds in `TestWatchIntervalIsValidated`.

**S7, measured at 97.9%, unchanged: containercli and inspect adopted.** The compose file goes to compose
on stdin and is never written, the deploy digest label replaces the per-certificate one, every
podman secret is compared by reading its stored value back (4.7+), and a deploy asks before it restarts or recreates a running
broker (`--no-prompt` approves; no terminal fails with exit 1). Code that moved to the shared
module took its tests with it, so the total can move either way: B's decoder
(`decodeInspect`, `containerState`, `healthState`), `printable`, `engineNameRE`, `exactName`,
`psHasName`, `stopAndRemove`, `containerExists`, `dockerCertChanged`, `certSecretHash`,
`engineHint`, `shSingleQuote` and the compose-file writer are gone, and with them
`TestInspectNameLosesDockersLeadingSlash`, `TestInspectRejectsAnEmptyReply` (shared:
`inspect.TestDecode*`), `TestPrintableStripsControlCharacters` (shared: `inspect.TestPrintable`),
the four `TestManagerStopAndRemove*`/`...StopTolerated` tests, `TestDockerCertChangedEdges` and
`TestManagerDeployDockerComposeWriteError`. Every new branch arrived with a test: the redeploy
gate on both platforms (no terminal, `--no-prompt`, a "no", `--restart`, a rotated password, an
unlabelled or uninspectable container), the per-secret read-back skip and the below-4.7 path, `containercli` and `inspect`
refusals on each path, `docker.composeFile` refused at load, `DOCKER_COMPOSE_FILE` warned in
`convert`. Two small branches have no test because they cannot be reached: the error from
`composeSecretEnv(true)` in `deleteDocker` (a preview resolve never fails) and the guarded
`m.base()` errors in `changedSecrets`/`inspectContainer` after a preflight that already resolved
the runtime -- the latter are reached directly through the refused-client-key table. The goldens and
`docs/commands.md` moved too (`./scripts/dev.sh regen`).

**S6, not yet re-measured: podman, systemd and rootless adopted from the shared module.** The
covered duplicates went with the move, and the shared module carries their tests under their own
names: `TestParseLimit` (its function is `rootless.ParseLimit`), and the private `parseLimit`,
`limitText`, `limitUnbounded`, `idMapCovers`, `subIDFloor`/`subIDBlock`, `xdgConfigHome`,
`sessionCoreScript` and `stoppedStates` have no remaining statements here, so the total can move
either way. Every new branch arrived with a test: `resolveQuadletDir` and its refusals, the retired
`podman.rootless` key, the `--replace` and remove-then-create secret paths, a `reloading` unit, the
session probe's exit-status split, and `podman.rootful` in the euid guard. The sample and the
podman starter leave `podman.rootful` unset, so the podman goldens render the rootless default;
the rootful framing moved to `podman_quadlet_rootful.golden`, which replaces
`podman_quadlet_rootless.golden`. Run `cov` and record the new total here against the 97.9% floor.

**97.9% held through `--watch`.** `internal/cli` 97.5% -> 97.6% from `watch_test.go`; the
Windows-only `enableVT` (`watch_windows.go`) is not in a Linux profile.

**93.5% -> 97.9%, a coverage pass with no production change.** 162 tests across 16 files,
aimed at the largest uncovered blocks the previous profile listed. `internal/cli` 85.3% ->
97.5%: the data-replication switch path in `replication.go`, at 26% since the feature
landed -- the close the 92.9% entry below left open -- is now driven end to end through
`opPerformReplication`'s mate-channel seam with a scripted mate, and every confirmation and
pre-write refusal in `ops_k8s.go` has its own test. `internal/broker` 92.1% -> 98.7%: the
nested-object clears, `ExecShellScript`, the import driver's failure branches and both mate
channels' read paths. `internal/k8s` 94.8% -> 99.0%: the operator's scale, delete and render
failures and the status and validate builders. What stays uncovered is mostly defensive
error returns no input can reach without a production change -- the regcred builder's error
behind a constant name, a second unmarshal of bytes `rpc` has already parsed -- plus
`main.go`.

**93.4% -> 93.5%, and `internal/k8s` 94.0% -> 94.8%, from the operator-lookup fallback.**
The namespace fallback, the error naming both failed reads, the escalation probes and the
scoped `unknown` verdict each arrived with their tests. The move would have been larger but
for a deletion: `installedOperatorImage` was covered, and went -- with the fold that let a
failed read skip the downgrade gate -- once `OperatorApply` read the operator once and
stopped on a read nobody could make.

**93.3% -> 93.4%, and `internal/k8s` 93.3% -> 94.0%, from the operator-install verdict.**
`validate`'s single `operator install` row replaced the `installed` and `operator watch`
rows, and every answer it gives -- unknown, required with each kind of advice, not required,
stopped, installed in another namespace -- is table-tested, where the old coverage row had no
test of its own. Deleting the built-in Kubernetes port list removed covered code
(`defaultK8sPorts` and its test) while the new omit-the-ports branch of `render.BrokerCR`
arrived tested both ways, so `internal/config` and `internal/render` held.

**93.1% -> 93.3%, and `internal/cli` 83.6% -> 85.3%, from assert-leader's backup question
and the script-name rule.** Every new branch arrived with its test: the backup-host prompt
in each of its answers, the standby backup that fails without a question, the monitor
refusal, the way-out hint naming the command, and every refusal of `resolveScriptPath` --
which also gave `shell-script` its first coverage on any platform. `internal/broker`
92.2% -> 92.1% is a deletion rather than a regression: `LeaderLocal`, the old Leader's
revert-and-poll path, `revertActivityScript` and `showRedundancyDetailScript` were fully
covered and went with their tests, and the new `ValidScriptName` is reached only from the
cli tests, as `ValidVPNName` is. Three commits landed between the 2026-09-28 record and this
run without refreshing it, so not every 0.1 point is this change's.

**92.9% held when `cov` stopped racing.** `cov` now runs without `-race` and with
`-covermode=count` instead of `atomic`, and every per-package figure came out identical,
which is the evidence that the floor stays comparable across the switch. The same change
defaulted `GORACE` to `atexit_sleep_ms=0` on race runs: `test` went from 20s to 4s and
`cov` from 20s to 5s, `internal/engine` from 17.3s to 0.3s.

**93.0% -> 93.1%, and `internal/cli` 83.1% -> 83.6%, `internal/container` 95.5% -> 95.6%,
`internal/render` 98.6% -> 98.7%, from the certificate's deploy and hot-swap paths.** Every
new branch arrived with its test: the Kubernetes digest annotation, the change check and the
pods check, the deploy's restart consent in each of its answers, the hot-swap order on
Kubernetes, podman's store update and its two failures, and docker's label check including
the preview and unreadable-file answers. A first run read `internal/container` at 95.1%
because those last error branches had none; the tests that closed it are in this change.
86 files and 1447 functions.

**93.0% held, and `internal/config` 96.6% -> 96.7%, from holding the values written as-is
into an artifact to their consumer's grammar.** The new `artifactvalues.go` (image
reference, container port entries, health-check timings) arrived with a test per branch
and every injection case, and the CR's quoted image lines with
`TestBrokerCRQuotesTheImageReference`; every other package held. A second run after the
operator bundle's values and the CR's storage sizes joined it
(`TestValidateK8sArtifactValues`) held every figure. 86 files and 1438 functions.

**92.9% -> 93.0%, from podman's certificate moving into its secret store, the Kubernetes
security-id check and the quadlet memory key.** Every per-package figure held against the
run below -- `internal/config` 96.6%, `internal/render` 98.6%, `internal/container` 95.5%,
`internal/cli` 83.1%, `internal/k8s` 93.3% -- while the total moved: the deleted host-file
writer (`writeCertBundle`, `removeCertBundle`, `prepBaseDir`) went with its tests, and its
replacement arrived with a test per branch -- the digest label's three outcomes, the fatal
certificate-secret removal, the legacy-file clean-up on both commands and its preview and
error paths, the report's certificate source and `baseDir` row -- plus
`TestValidateK8sSecurityIDs` and `TestQuadletKeysAreWithinTheFloor`. 85 files and 1433
functions. The per-package table below is refreshed from this run.

**92.8% -> 92.9%, and `internal/k8s` 92.9% -> 93.3%, `internal/cli` 82.9% -> 83.1%,
`internal/config` 96.5% -> 96.6%, from the admin Secret's three states.** The new
`adminsecret.go` arrived with a test per branch: the deploy guard's two refusals, its
permission probes, the unreadable-CR fallback and the silent-runner skip, and the login
read-back in both states it serves. `cli` gained the deploy guard's wiring, the remove-time
warning's two arms and the password source for `semp-login-check`; `config` gained the
resolver and all three refusals, less the required-field entry it lost. `internal/render`
held at 98.6%, `internal/broker` at 92.2%, `internal/convert` at 97.4%. 85 files and 1427
functions.

**92.8% held, and `internal/cli` 82.7% -> 82.9% and `internal/k8s` 92.8% -> 92.9%, from
the TLS Secret resolver and the monitor-field change.** The `cli` rise is the two command-level
tests: `removeNamespaceIfEmpty`'s occupied and empty arms had no CLI test before, and the
`server-certs --remove` refusal's new owned/not-owned advice is covered on both arms. The `k8s`
rise is `monitorPassState`'s two arms and the derived-name paths through `UpdateServerCertSecret`
and `DeleteSecrets`. `internal/config` held at 96.5% while losing the refused-without-a-name
branch in `validateK8s` and gaining `TLSServerSecretName`, whose every arm is pinned.
`internal/render` held at 98.6%. 83 files and 1400 functions.

**92.7% -> 92.8%, and `internal/render` 97.7% -> 98.6%, from the privilege posture
change.** The four new statements -- `privileged: false` and the `security_opt:` list in
`Compose`, `NoNewPrivileges=true` in `Quadlet` -- are reached by every golden, but they are
not what moved the package. `containerArtifacts`, the helper both new tests share, renders
bridge networking on both engines, and no render test had done so before: the `ports:` list
in `Compose` and the `PublishPort=` loop in `Quadlet` are covered for the first time. There
is still no bridge golden pinning their exact output. `internal/config`, `internal/container`,
`internal/cli` and `internal/convert` held at their last recorded figures. 83 files and 1393
functions, `internal/render` 38 -> 40.

**92.7% held, and `internal/cli` 82.6% -> 82.7%, from moving the podman euid guard to
`cli.prepare`.** `internal/container` held at 95.2% despite losing two branches
(`checkPodmanHost`'s five skip rows and `checkLimits`' mismatch predicate) and their
two tests: `TestGuardPodmanEUID`'s new docker, Echo and non-POSIX rows reach the same
statements through the one definition that two copies used to.

**92.7% held, and `internal/container` 95.0% -> 95.2%, from the delegation and
cpuset work.** The new branches -- the `DelegateControllers` check, an unparseable
`systemctl` property, and the session row's empty and garbled answers -- are each
covered rather than declared. The intermediate run that landed at 94.6% was those
same branches before their tests existed, not a behaviour going untested.

**92.6% -> 92.7%, from the podman directory change**, and `internal/container`
94.6% -> 95.0%. Three of those statements are new -- the baseDir `mkdir`/`chmod`
returns and the data dir's `chmod 775` -- and one is not: fixing
`TestManagerPrepHostRootlessUnshareChownError` to install the healthy readiness
fixture means the `unshare chown` error branch is reached for the first time.
Without it the id-mapping row refused first, so that test had never exercised the
path it is named for.

**92.5% -> 92.6%, from the container resource change**, and the only per-package figure
with a recorded predecessor is `internal/container`, 94.2% -> 94.6%: `splitLimit` and the
old `checkNoFile` went, and `limits.go` arrived with a test per branch, including the two
gate skips and both empty-answer cases. This run reads `internal/config` 96.5%,
`internal/render` 97.7% and `internal/convert` 97.4%; treat those as the new floor rather
than as deltas, since `scripts/logs/cov.log` is local-only and carried no prior run to
compare them against. 82 files and 1370 functions, `internal/container` 7/165 -> 8/174,
`internal/config` 214 -> 220, `internal/render` 33 -> 36, `internal/convert` 37 -> 38.

**93.0% -> 92.5%, and the 0.5pp is the rootless-podman work landing after 93.0% was
recorded, not a behaviour going untested.** That commit added the host-readiness block,
the linger and id-mapping probes and the run-as-image-user switch, and the denominator
moved with them: `internal/container` 95.5% -> 94.2%. The Summary table above was left on
its pre-rootless figures by the same commit and is corrected here -- 81 files and 1350
functions, `internal/container` 6/133 -> 7/165, `internal/config` 213 -> 214.

The bash-completion fallback in this change is +3 statements in
`internal/cli/completion.go` (94.6%, 3 uncovered). The `GenBashCompletionV2` error check
and the `io.WriteString` after it are both covered by the four completion-script tests;
the `return err` that check guards is the one new statement nothing reaches, because
`completionShell` hands the generator `os.Stdout` and making that write fail needs a seam
the command has no other reason to carry. `internal/cli` 82.63% -> 82.60% and the total
92.49% -> 92.48% from that single statement -- the other two uncovered lines in the file
(`base = "."` and the registration `panic`) predate it.

**92.9% -> 93.0%, and the move is a consolidation in both directions.** The shrink pass
deleted dead code and collapsed duplicated bodies onto one definition. That raises the
ratio where the surviving definition was already covered and lowers it where a deleted
function carried tests of its own, and both show up: `internal/container` 94.7% -> 95.5%
and `internal/convert` 97.2% -> 97.4% from the collapsed probe, copy and writer bodies,
against `internal/config` 96.5% -> 96.4% and `internal/cli` 82.9% -> 82.8% where a
removed branch took its own coverage with it. No test was added or removed across the
shrink and the brevity pass -- 80 files and 1315 functions on both sides of them -- so
every move here is the denominator changing, not a behaviour going untested.

**94.5% -> 92.9%, and the 1.6pp is code that landed after 94.5% was recorded, not a
regression in it.** The data-replication feature (commit 18854f0, 2026-09-14) added
`internal/cli/replication.go` and the broker's `matechannel.go`, `sempmate.go`,
`switchplan.go`, `replication.go` and `replicationops.go` -- roughly 2500 lines -- three
days after the 2026-09-11 run this supersedes. Ten of `replication.go`'s fifteen functions
have no coverage at all, which is `internal/cli`'s 90.1% -> 82.9% on its own; the broker's
95.0% -> 93.2% is the same feature's other half. Adding uncovered code lowers the ratio
exactly as the export/import import-then-close below did, and the close has not been done
for this one. It is its own piece of work: those files are the DR switchover path, which
needs a fake mate channel on both legs before any of it can be driven.

The bug-fix pass this run gated is net neutral. Every function it changed reads at or near
100% -- `RunCLI`, `readCLI`, `DecodeStrict`, `checkFlagShape`, `MaskEnv`, `scalar`,
`anyKnownCondition`, `installedOperatorImage`, `solaceRows`, `ProductKeys` -- and the
branches it added came with tests of their own (`parseVPNNames`'s repeated-rule skip,
`printable`, `record`'s type-map clear). What it leaves uncovered is `emitOrWrite`'s
temp-file error paths and its symlink refusal, which needs a symlink the test process may
not be permitted to create on Windows.

**94.1%/94.2% -> 94.5%, and the move is a coverage-import-then-close, not a regression.**
The config-export/import feature added roughly 2300 lines of new code to `internal/broker`
(`blocks.go`, `annotate.go`, `sections.go`, `inject.go`, `diff.go`, `importops.go`) with no
tests yet behind them, which briefly took that package to 52.0% and the total to 84.7% --
adding uncovered code lowers the ratio the same way deleting covered code does (see the
96.1% note below). Seven new test files (`blocks_test.go`, `sections_test.go`,
`inject_test.go`, `diff_test.go`, `annotate_test.go`, `importops_test.go`,
`importdoc_test.go`) then closed it, taking `internal/broker` to 95.0% and the total to
94.5%, above the previous floor either doc had recorded. `internal/cli` moved the same way
on a smaller scale: `exportconfig.go`'s two new leaves (`broker perform
export-config`/`import-config`) plus their wiring in `commands.go`/`flags.go`/
`ops_k8s.go`/`ops_container.go`/`aliases.go` took it to 84.9% before
`exportconfig_test.go`'s 13 tests brought it to 90.1%. docs/developer.md last recorded
94.1% and this file 94.2% -- 94.5% supersedes both.

**One dip along the way, and what it caught.** A run during the hostname-fallback work came
in at 94.1%, 0.1pp under the 94.2% floor, and `internal/config` was 0.4pp of that: a
`Config.node(Role)` helper an earlier design of that work read the node table through, which
the shipped version does not call at all. `go vet` does not flag an unused method, so nothing
but the coverage number noticed. Deleting it put `internal/config` back to 97.8%, which is
the whole argument for treating an unexplained drop as a failed gate rather than a rounding
error -- the number was the only thing reporting dead code.

The other 0.1pp was two defensive branches in `defaultLocalAddrs` (a failed
`net.InterfaceAddrs` read, and the non-`*net.IPNet` address form) and stays uncovered
deliberately: faking either means faking the stdlib, and `TestDefaultLocalAddrs` covers the
path that actually runs.

| Package | Coverage |
| --- | --- |
| internal/tools/vulnjudge | 98.9% |
| internal/render | 98.7% |
| internal/convert | 97.4% |
| internal/config | 96.7% |
| internal/container | 95.7% |
| internal/k8s | 99.0% |
| internal/broker | 98.7% |
| internal/cli | 97.2% |
| internal/examples | 90.0% |
| internal/engine | 100.0% |

**Adopting the shared module's `exitcode`, `notice`, `paritydoc` and `abbrev` left the total at
97.9%.** `internal/abbrev` (100.0%, 8 tests) and the covered code of `internal/cli/exit.go` (with
the four tests that exercised it) moved to `github.com/hafio/go-deploy-utility`, which tests them
there. They were too small a share of the statements to move the rounded total.

**97.9% held through adopting the shared module's `execguard` and `envref`.** About 340 lines
of guard left `internal/config/execguard.go`, and `secretref.go` lost its own reference
parsing; nearly every statement in them was covered, and they are now
tested in `github.com/hafio/go-deploy-utility/execguard` and `envref`. Eleven tests went with
them (`internal/config` 241 -> 231 tests, the total 1670 -> 1660, after the one new
`TestNewEscalatorsAreNeverApproved`). What stays uncovered in `internal/config` -- the
`viaDescription` cases and the nil-site skip in `expandCommandHomes` (execguard.go), the
`expandHomePaths` error returns (hostpath.go), and defensive branches in `load.go` and
`validate.go` -- is unchanged and became a larger share of a smaller package, so the first run
read 97.8% (`internal/config` 96.6%). The one uncovered branch S3 touched, the
invisible-character refusal in `CheckHostPath`, then gained two cases in
`TestCheckHostPathRejects`, which put `internal/config` at 96.7% and the total back to 97.9%.

`internal/cli` reads 97.2% against the 97.6% last tabled. S3 changed no `internal/cli` source
and removed no case from its tests, so that move dates from the confirm adoption, which
shrank `confirm.go` and recorded only the total. `internal/container` 95.6% -> 95.7% predates
S3 too: S3 changed only comments there.

**The total is down from 96.1%, and the reason is recorded rather than absorbed.** The
noun-first command-tree overhaul added two substantial mechanics -- the operator watch-list
reconciliation (`internal/k8s/watch.go`) and the namespace occupancy gate
(`internal/k8s/namespace.go`) -- and deleted a lot of well-covered code with it: the
node-labelling surface, `render.SecretScript`, and the `deploy all` / `remove all`
orchestration. Deleting covered code lowers the ratio on its own; adding uncovered code
lowers it twice.

`watch_test.go` and `namespace_test.go` closed the worst of it -- `namespace.go` went from
0% to covered and `internal/k8s` from 84.2% to 90.5%. The redundancy-block reshape then added
the deploy read-back (`ConfirmBrokerApplied`) and the custom-volume-mount skip in
`DeleteBroker`, both of which shipped uncovered; `deploy_test.go`'s seven new cases closed
them and took `internal/k8s` to 92.1% and the total back over its floor.

**94.3% -> 94.2%, and the 0.1pp is a deletion rather than a regression.** Applying
`semp.additionalUsers` declaratively on Kubernetes retired the broker-CLI route it
replaced: `broker.AdditionalUsers`, `additionalUsersScript`, `validCLIPassword` and both
copies of `cliForbiddenPassword` are gone, along with their six tests. That code was
well covered, so removing it lowers the ratio on its own -- `internal/broker` 93.3% ->
92.9% is almost all of the move. The code that replaced it is smaller and fully covered:
`AdditionalUsersSecret` and its four cases, plus the two username rules.

What remains uncovered is concentrated in `internal/cli/ops_k8s.go`, the thin handlers
wiring these mechanics to commands, and in the error arms of `internal/k8s/operator.go`,
`internal/k8s/checkreport.go` and `internal/k8s/prep.go`. **That is the gap to close before
the next feature**, and 94.2% is the floor until it is.

**`internal/engine` is measurable again.** It used to report `0.0%` in some runs and `100.0%` in
others, with every test passing both times, because its `Exec` tests re-executed the test
binary as a child process (`TestHelperProcess`) and a coverage-instrumented child could clobber
the parent's profile. The package no longer runs anything of its own -- execution, resolution,
quoting and the echo runner moved to the shared `runner` package -- and its tests drive
`runnertest.Fake`, so no test starts a child, and the first `cov` after the move read 100.0%.

**97.9% held through adopting the shared runner.** `Exec`, `Echo`, `Resolve`, `MaskEnv` and
`Quote` left `internal/engine` with the 22 tests that exercised them, and are tested in
`github.com/hafio/go-deploy-utility/runner`. What stayed is wiring, covered in full. Every other
package read the same as in the table before the move.

`main.go` reports `0.0%` and always will: it is three statements -- call `Execute`, print
what came back, exit with `exitcode.Code`'s answer -- and no test can drive them, which is
exactly why the classification lives in the shared `exitcode` package, which tests it, rather than in main.

---


## Module root

### catalogue_test.go

| Test | What it pins |
| --- | --- |
| `TestCatalogueMatchesTheTests` | `cataloguetest.Assert` over the module root with `tmp` skipped: every test function has its row in this file, the summary sentence and the package table hold the counts of the tree, and a renamed or removed test fails the gate until this file follows |

## internal/config

Config loading, defaults, validation, and env-file resolution, plus the shared module's
check of the keys both tools share, the client keys that make each command line and the
client rules that decide what one may run, the scaling block that sizes the broker on
every platform, the platform vocabulary the CLI resolves against, the host-path rules every
file-valued key is held to, the grammar every value written as-is into an artifact is held
to, this tool's own rules, and the two storage stories a Kubernetes deployment may tell.
276 tests across 19 files.

### clients_test.go

The client keys (`cli`, `contextFile`, `context`, `compose`) and the clients built from them: the module holds them to its rules and every client checks them again when built.

| Test | What it covers |
| --- | --- |
| `TestGuardConfigIsValid` | Guards the fixture itself: every case below reads a Validate failure as "a client key was refused", which is only sound while the untouched fixture validates cleanly on every platform. It walks Platforms() rather than a literal, so a fourth platform is covered the day it is declared instead of the day someone remembers this loop. |
| `TestClientConfigsBuildFromTheClientKeys` | Pins what the accessors hand the shared module's clients: the kubernetes section's three keys, docker's cli, compose and context, and podman's cli with Rootless following podman.rootful. An empty key stays empty, which each client reads as the standard program. |
| `TestContainerProgramNamesTheProgramInReports` | The program a report names is the cli key as written, else the engine's own name. |
| `TestCLINoticesSayNothingForTheStandardPrograms` | A file that leaves every client key empty has nothing to say aloud, on every platform. |
| `TestCLINoticesNameEveryNonStandardProgram` | Each client key that names a program other than the standard one adds one sentence -- the kubernetes section's on every platform, the container platform's own, and each replication site's -- and a program that is a standard name (oc) says nothing. |
| `TestContainerRuntimeShowsTheProgramAndTheDockerContext` | The runtime line a report shows is the program, with docker's --context when set; podman has no context and another platform has no line. |

### config_test.go

| Test | What it covers |
| --- | --- |
| `TestPlatformIsContainer` | `Platform.IsContainer` is true for docker/podman, false for k8s |
| `TestPlatformConstantsMatchSchemaSections` | Each `Platform` constant value is also a top-level section key in `Config`, reflected off the yaml tags. The subtree name and `--platform` read the constant, but the tag is a separate literal, so this is the only thing tying the word an operator types to the block they edit |
| `TestRedundancyEnabled` | Only the literal `true` enables HA; `false`, empty, junk, and the old `yes` spelling do not -- the last one matters, since a file carrying it must fail validation rather than quietly deploy a standalone broker |
| `TestImageRef` | `Image.Ref` joins repo:tag, prefixing the registry only when set |
| `TestParseRole` | Long and short role spellings parse, empty defaults to primary, junk errors |
| `TestRoleNames` | Pins the shell-completion suggestion list to the parser: every name `RoleNames` offers parses, no two name the same role, and all three roles are covered. Both now read the same abbrev set, so what is left to catch is a `Role` constant that never reached `roleTable` and is therefore unreachable from the CLI |
| `TestRoleAbbrevIsTheRoleValue` | Why roles need no reverse table: the approved short form IS the `Role` constant, so `p` cannot come to mean anything but `Primary`, and an entry carrying some other letter would hand the CLI a spelling the pod-name suffixes do not use |
| `TestRoleErrorTeachesBothSpellings` | The rejection is rendered from the set rather than typed beside it, and names every letter and every long name |
| `TestRoleLetter` | Role -> `p`/`b`/`m` letter used in resource names |
| `TestResolveNodeStandalone` | Standalone ignores the role and always resolves the primary as a message-routing node |
| `TestResolveNodeHA` | HA resolves each role to its host name, with the monitor typed `monitoring` |
| `TestContainerRuntime` | Runtime command comes from the platform's block, leading args included; k8s has none |
| `TestContainerBlock` | The view carries the name and run user of the platform's own block and its engine keys: podman reads its own, everything else docker's |
| `TestNetworkBlock` | Network block is selected per platform |
| `TestApplyDefaultsK8s` | Every k8s default lands: redundancy, update strategy, diag dir, CLI folder, storage, operator image/resources, scaling, anti-affinity -- and no Secret name is defaulted, since its default depends on whether a password is there to build it from (`AdminSecretName`, `adminsecret_test.go`). Nor is `kubernetes.service.ports`: it stays empty, so the CR leaves `spec.service.ports` to the operator's CRD default. Broker resources come from the scaling tier: the CPU has no key and lands on `Scaling.CPU` (2), and `kubernetes.resources.memory` takes the tier-100 default (`3410Mi`). The shared keys `imagePullPolicy`, `service.type` and `placement.spread` are filled too, while every `kubernetes.secrets.<kind>.existing` name stays unset |
| `TestApplyDefaultsDocker` | Docker defaults (runtime, compose mode, the compose command derived from the runtime, bridge network -- host is an opt-in widening, never the default -- admin user, container name) plus the shared `kubernetes.*` fields containers reuse. Through `assertContainerBlockDefaults`, also the container block's: `ulimits.core` takes the default `-1`, while the retired `shmSize`, `ulimits.nofile` and `ulimits.memlock` stay empty, since their refusal reads any value as the operator's own |
| `TestApplyDefaultsPodmanRootful` | `podman.rootful: true` gets bridge networking, the system quadlet dir, no `--user`, `multi-user.target` |
| `TestApplyDefaultsPodmanRootlessXDG` | The default is rootless; `ApplyDefaults` leaves its quadlet dir to `resolveQuadletDir`, which derives it from an absolute `XDG_CONFIG_HOME`, with `--user`, `default.target` and the `1000:0` run user from `ApplyDefaults` |
| `TestApplyDefaultsPodmanRootlessHomeDir` | Empty `XDG_CONFIG_HOME` makes `resolveQuadletDir` use `<home>/.config/containers/systemd`, through the `homeDir` seam; `ApplyDefaults` itself leaves the directory empty |
| `TestResolveQuadletDirRefusals` | A rootless quadlet directory that cannot be resolved is a load error, never a guess: a relative `XDG_CONFIG_HOME`, an unresolvable home and an empty home are each refused naming the cause and the way out, leaving the field unset. The directory is no key of the env file (`podman.quadletDir` is an unknown one) |
| `TestResolveQuadletDirOnlyForRootlessPodman` | A rootful config keeps the system directory `ApplyDefaults` gave it and a docker config is untouched, even with a relative `XDG_CONFIG_HOME` set -- only a rootless podman load depends on the account's home |
| `TestValidateK8sValid` | A fully populated k8s config validates clean |
| `TestValidateK8sMissingMandatory` | Every missing mandatory k8s field is named in one message, exact wording pinned. `semp.adminPass` is not among them on Kubernetes |
| `TestValidateK8sBadUpdateStrategy` | `kubernetes.updateStrategy` enum is rejected loud |
| `TestValidateContainerHA` | A valid HA container config validates for both docker and podman |
| `TestValidateContainerStandalone` | Standalone requires NO node field at all: one node, always this host, and an omitted `redundancy.primary.name` is answered by the host's own hostname. A configured name still wins |
| `TestValidateContainerMissingMandatory` | The BULK missing-fields message: one run names every empty mandatory field (image, admin, all three node name/addr pairs) rather than making the operator fix them one at a time. `redundancy.psk` is deliberately NOT in that list and is set in the fixture so it does not fire -- it gets its own error ahead of this one, because it is the single field nothing else will fill in and it needs the `openssl` command rather than a place in a list (see `TestPSKIsMandatoryOnContainers`) |
| `TestValidateContainerBridge` | `network.mode=bridge` validates with or without ports on both engines: an empty list publishes nothing, which is the operator's call. It used to be refused, back when `config.Load` filled a default set that a hand-built config lacked |
| `TestValidateContainerIdentifiers` | Container and node names that reach the compose/quadlet artifact in structural positions are format-checked, so a colon, '=', space or newline is an error instead of a broken artifact. Empty backup/monitor names stay legal in standalone |
| `TestValidateContainerRunUser` | `<platform>.runAs` on both engines is the shared module's form -- a numeric `uid:gid`, or the word `default` for this tool's own default user |
| `TestRootlessRunUserFitsAStockSubuidRange` | The arithmetic behind the rootless/privileged split, pinned rather than left in a comment: a subuid range must reach the id itself, so `RootlessRunUser` needs 1001 entries (inside the 65536 `useradd` allocates) while `ImageRunUser` would need 1000002. It also pins gid 0 on both -- the group the image expects, and the only gid needing no subgid allocation since rootless maps container gid 0 to the invoking user's own group -- and fails if `ImageRunUser` ever becomes small enough to fit, since the split would then be unnecessary. Both constants are parsed through one helper, after an earlier version `Atoi`'d the whole `uid:gid` string, discarded the error and silently compared against 0 |
| `TestValidateK8sKeyValueEntries` | The "key: value" fragments (loadBalancer.annotations, placement.labels*) must carry a key; a value holding a colon is fine because the renderer quotes both halves |
| `TestValidatePullPolicy` | `kubernetes.imagePullPolicy` enum, including the empty case that keeps the renderer's own IfNotPresent |
| `TestValidateK8sSecurityIDs` | The four pod security ids (`securityContext.runAsUser`/`fsGroup`, `containerSecurity.runAsUser`/`runAsGroup`) are the shared module's, checked as pairs: a bad spelling on either side is refused naming the key, only an over-ceiling number is ever shown, and an id stated alone, or beside `default`, is refused as not stated |
| `TestLoadSecurityIDsAsWritten` | The same check through `Load`: yaml hands a scalar to a string field verbatim, so unquoted `1000001` loads, while unquoted `1e6` and `010` (each stated with its pair) reach the check as typed and are refused naming the key |
| `TestValidateK8sDNSLabels` | The two DNS-1123 shapes Kubernetes really enforces: `kubernetes.namespace`/`name`/`operator.namespace` must be a single LABEL (no dot, 63-char cap), while the four secret-name fields (`kubernetes.secrets.<kind>.existing` for `credentials`, `imagePull`, `tls` and `additionalUsers`) get the looser SUBDOMAIN rule (dots allowed, 253-char cap) that lets `prod.solace-admin-secret` -- accepted by kubectl today -- keep validating; a shared bad-case set (uppercase, leading hyphen, an embedded YAML document separator, colon, space) is rejected by both |
| `TestValidateK8sOptionalSecretNamesStayOptional` | The regression the DNS-1123 hardening could have introduced: the three secret-name fields and `operator.namespace` were never mandatory, so leaving one blank must still validate exactly as before |
| `TestValidatePlacementAffinity` | The additive affinity blocks: unknown operator (named without its value), missing key, In without values, and a pod term with no topologyKey each fail naming the field (the anti-affinity cases state `spread: none`, since `podAntiAffinity` is refused beside any other spread); a full valid set passes |
| `TestBridgePortsArePassThrough` | The container port list is never defaulted (nor is `kubernetes.ports`, where the operator's own default fills in): on both engines the default bridge mode with no list publishes nothing, an explicit list -- an address-bound entry and a protocol suffix included -- is kept exactly as written, and an explicit host mode is kept with nothing published |
| `TestContainerCoreLimitSpellings` | `Container.CoreLimit` and `SystemdCoreLimit`: the one configured `ulimits.core` in the engines' spelling and in systemd's (`-1` becomes `infinity`, a byte count stays as written), and an empty value -- a Config built in code without `ApplyDefaults` -- falling back to the default rather than rendering an empty `Ulimit=core=` |
| `TestImageTagVersion` | Tag parsing behind the health-check gate: dotted versions, a `-rc1` suffix, and a two-part tag parse; `latest`, empty, a bare major and a non-numeric tag report *unknown* rather than guessing; `AtLeast` compares major before minor |
| `TestValidateHealthCheck` | The opt-in probe: with no cmd it uses the built-in readiness endpoint, so 10.26+ is accepted while an older tag and an unidentifiable one are both refused (naming the explicit-cmd escape hatch); an explicit cmd skips the version gate but keeps the exec-boundary check; disabled stays legal on any tag |
| `TestValidateContainerBadNetworkMode` | Unknown network mode is rejected loud |
| `TestValidateDockerComposeCommand` | `docker.compose` takes empty, `plugin` or `standalone`: `docker-compose` is refused at `docker.compose`, and `standalone` beside a `docker.context` is refused at `docker.context` |
| `TestValidateUnknownPlatform` | An unrecognised platform fails rather than validating nothing |
| `TestValidateBadRedundancy` | The `redundancy.enabled` enum is rejected loud, naming the two values it takes |
| `TestResolveEnvPath` | Env-file lookup over a real temp tree: base dir first, `env/` fallback, base dir shadows `env/`, default name, no extension inference, a path used verbatim with no `env/` retry, a directory is not a match, both candidates named in the not-found error, control characters rejected |
| `TestResolveEnvPathEmptyBaseDir` | An empty base dir means the current directory, for both candidates |
| `TestResolveEnvPathDefaultInBaseDir` | The default name resolves in the base dir before the `env/` fallback is tried |
| `TestLoadSuccess` | A valid file loads, and defaults are applied during `Load` |
| `TestLoadReadError` | A missing file errors with `read env file` |
| `TestLoadParseError` | Malformed YAML errors with `parse env file` |
| `TestLoadRejectsTheOldK8sSection` | A `k8s:` section is not accepted as an alias for `kubernetes:`: it fails as an ordinary unknown key, so a stale env file cannot half-work |
| `TestLoadUnknownField` | Strict decoding turns a typo'd key into a hard error |
| `TestLoadBashEnvFileHint` | A legacy bash env file is reported as not-YAML and points at `solace-util convert` |
| `TestLoadNotYAMLHint` | Any other non-YAML file says the env file must be YAML and names the schema and the converter |
| `TestLoadUnknownFieldHasNoConvertHint` | A valid-YAML file with an unknown key stays a schema error, without the convert hint |
| `TestLoadValidationError` | A file that parses but fails validation surfaces the missing-fields message |
| `TestLoadResolvesSecretRefs` | An env file carrying no secret at all -- `passEnv` plus a per-user `passwordEnv` -- loads into a fully populated config |
| `TestLoadSecretRefErrors` | Every way a reference fails: unset variable, exported-but-empty variable, both keys set, a `${...}` value where a NAME belongs (the shared "holds a variable reference" message), an invalid name (refused and not echoed back, since the likeliest such name is the secret pasted into the wrong key), and the same on a per-user entry. No message echoes a value |
| `TestSecretRefsLeaveLiteralsAlone` | A literal `${VAR}` password stays exactly that: only the dedicated `*Env` key resolves anything |
| `TestAdditionalUserNameFollowsTheBrokerRule` | The broker's OWN grammar, checked on every platform: start with a letter or `_`, 1-32 characters. Both boundaries are pinned (a leading underscore and exactly 32 characters are legal; 33 is not). Checked at load because the broker would otherwise reject it at CREATE time -- on a running deployment, after everything else has been applied |
| `TestAdditionalUserNameIsStricterOnKubernetes` | The one rule that differs by platform. The users reach a Kubernetes broker through `spec.extraEnvVarsSecret`, projected with `envFrom` -- and the kubelet SILENTLY DROPS keys that are not valid environment variable names, so a username carrying `.` or `-` yields a user with no password, or none at all, with nothing in the deploy to say so. The same name stays legal on docker/podman, which mount the password as a file, and the error has to say "DROPS" so the silence is the thing being explained |
| `TestAdditionalUserPasswordCharsAreFreeOnKubernetes` | A restriction this change LIFTED. Kubernetes used to create these users over the broker CLI, so their passwords could not carry the characters the CLI rejects in a quoted value. They go into a Secret now, base64-encoded and never interpolated into a CLI line, so a password that was refused before must load |
| `TestValidateAdditionalUsers` | On k8s and docker alike: a valid entry passes, and missing/invalid/duplicate usernames, the built-in `admin`/`monitor` names, a missing or invalid access level, and an empty password all fail |
| `TestAdditionalUserNamesCollideOnDocker` | Two usernames differing only in `.`/`_`/`-` fold to ONE docker host variable name, which would feed one user's password to both. Docker-specific for a reason: on Kubernetes the stricter username rule rejects a `-` or `.` outright, so the pair can never be formed there. It used to live in the shared table and stopped meaning anything on the k8s half |
| `TestAdditionalUserNamesDoNotCollideOnKubernetes` | The fold rule is containers only: on Kubernetes `svc-a` and `svc.a` are refused by the username rule (no '.' or '-' there), not as a collision, and `svca` and `svcb` pass |
| `TestValidateAdditionalUserClashesWithABuiltIn` | `admin` and `monitor` are the broker's own accounts, with their own keys (`semp.adminPass`, `semp.monitorPass`), so listing one under additionalUsers would produce two secrets feeding a single broker setting. It used to test a name matching a CONFIGURED `admin.user`; that key is gone, so the clash is against a fixed pair -- and it also pins that a name like `operator`, which only collided because the key could be set to it, is now an ordinary username |
| `TestValidateCredentialControlChars` | `semp.adminPass`/`semp.monitorPass`/`redundancy.psk`/`tls.certPassphrase` each reject a control character (naming the field, never echoing the value), driven off the shared `controlCharCases` table |
| `TestValidateAdditionalUserControlChars` | The same control-character rule for `semp.additionalUsers[].password`. A control character in a credential is a malformed value on every platform -- it reaches a mounted file on containers and a Secret data value on Kubernetes -- so this one is not platform-scoped |
| `TestHostNetwork` | `HostNetwork(p)` is true only when that platform's own `network.mode` is `host`; an empty mode is bridge |
| `TestToolVersionIsStampedAfterLoad` | The tool's version is not an env-file key: a Config never stamped has none, and `SetToolVersion` is what `ToolVersion` returns |
| `TestWatchBrokerNSEnabledDefaultsToTrue` | An unset `watchBrokerNamespace` watches the broker namespace, and only an explicit false opts out |
| `TestStatedID` | An id counts as stated when it is set and is not exactly the word `default`; `Default` and `0` count as stated |
| `TestSecurityConfiguredWithTheWordDefault` | A `securityContext` or `containerSecurity` block counts as configured only when an id is stated; `default` on every id states none |
| `TestApplyDefaultsFillsTheSharedKeys` | `ApplyDefaults` fills every shared key this tool defaults, on each platform, and keeps a stated value: `docker.projectName`, name, `runAs` (by rootful), `readOnlyRoot` (a stated false), restart, pull policy, health-check retries, the Kubernetes pull policy, Service type and placement spread |
| `TestDefaultsLandBeforeTheSharedCheck` | The docker and podman starter files on their own fail the shared module's check, naming `projectName`, `name` and `readOnlyRoot`; through `Load` they pass, because the defaults are filled before the check |
| `TestLoadIgnoresTheOldSecretNameKeys` | `kubernetes.adminSecret`, `tlsServerSecret` and `imagePullSecret` are read and ignored by both `Load` and `LoadLight`, with no warning; each Secret name comes from the material or from `kubernetes.secrets.<kind>.existing` |
| `TestLoadResolvesTheImageAccountFromTheEnvironment` | `image.userEnv` and `image.passEnv` are resolved at load |
| `TestLoadLightTakesAFileWithOnlyTheKeysItUses` | `LoadLight` accepts a file holding only the keys a command uses and fills the defaults, while `Load` refuses the same file |
| `TestLoadLightHoldsTheClientKeysAndNames` | The light check holds each platform's client keys, names and every other shared value the file holds to the shared module's rules, in the counted list (`kubernetes.imagePullPolicy`, `image.name`, `docker.restart`, `podman.restart` included); an empty `kubernetes.name` or `namespace` is skipped, since a value left out is asked only by the full check |
| `TestLoadLightHoldsTheClientKeys` | The light check holds every client key to the module's client rules, the kubernetes one included on docker, since a replication passSecret is read with it. A program is one token: two words are refused on every platform, and any one token is accepted. |
| `TestRequireBrokerTarget` | A kubernetes file missing `kubernetes.name` or `kubernetes.namespace` is refused with both keys named; docker and podman pass |
| `TestValidateLightKeepsTheSecretAndReplicationRules` | The light check refuses a control character in `semp.adminPass` without showing the value, and a one-site replication block |
| `TestDecodeStrictRefusesAnUnknownKeyInEverySection` | An unknown key under every section (35 places, and scaling) is refused with its full path, its line and the two docs pages, docs/configuration.md and docs/migration.md |
| `TestDecodeStrictRefusesOldKeysAsUnknown` | The 31 old keys docs/migration.md lists as gone are plain unknown keys, each refused by its full path, among them `kubernetes.operator.image.registry`, `kubernetes.operator.watchBrokerNs` and `redundancy.sameHost` |
| `TestDecodeStrictNamesTheKindOfAWrongValue` | A value of the wrong kind is refused as `<path> takes a list`, `text`, `a number`, `a block` or `true or false`, with no value, Go type or yaml.v3 wording |
| `TestDecodeErrorFallbacks` | `decodeError` returns any other error unchanged and falls back to the bare key or "the value"; `documentRoot` handles a mapping node and an empty document |

### shared_test.go

The keys this tool shares with solmq-conn-util, handed to the shared module's check (shared.go).

| Test | What it covers |
| --- | --- |
| `TestConfigFollowsTheSharedEnvKeys` | `envblocktest.Assert`: `Config` decodes every shared key the module defines, at the module's paths and with its types, and refuses an unknown key in each of its blocks |
| `TestSharedImageLeavesALiteralOutBesideItsVariable` | The image block handed to the module drops a literal user or pass when its `...Env` variable is also set |
| `TestSharedHealthHandsTheBuiltinProbe` | An enabled health check with no `cmd` is handed to the module with the built-in probe |
| `TestSharedEnvsCarryTheirBlocks` | `DockerEnv`, `PodmanEnv` and `KubernetesEnv` hand the module this tool's own blocks |
| `TestProblemsErrorCountsTheProblems` | The first line counts "1 problem" or "N problems", and each problem follows on its own indented line |
| `TestRefuseUnappliable` | `extraHosts` on Kubernetes is refused naming the key; docker and podman pass |
| `TestExtraHostsRefusedOnKubernetes` | `Validate` and `ValidateLight` both refuse `extraHosts` on Kubernetes |
| `TestExtraHostsCheckedOnContainers` | On docker and podman the module checks the `extraHosts` entries |
| `TestValidateReportsEverySharedProblemAtOnce` | `Validate` reports every shared-module problem together, in one counted list |
| `TestValidateReportsOnlyTheSharedProblems` | While a shared-module problem remains, this tool's own rules do not run |
| `TestValidateOwnRulesStopAtTheFirst` | This tool's own rules stop at the first failure (a bad `monitorCpuset`) |
| `TestValidateMovedSharedKeys` | About 60 keys whose checks moved to the module (image, timezone, docker, podman, kubernetes) are refused in its list, each naming the new full key path |

### platform_test.go

The platform vocabulary and the env-file probe behind it. These matter more than their
size suggests: the platform is never typed as a subcommand, so `DetectPlatforms` is what
decides which system every later step talks to.

| Test | What it covers |
| --- | --- |
| `TestPlatforms` | The enumerator's contents and order -- the order is what a prompt lists and what an error names, so it is contract, not an accident of the literal |
| `TestParsePlatform` | Every accepted spelling (canonical plus `kube`/`dk`/`pm`), empty meaning "not specified", and the rejections -- `k8s` and `k8` are both listed explicitly among them, so reinstating either silently would fail |
| `TestParsePlatformErrorTeachesCanonical` | A rejection names the canonical words the env file's own sections use, not only the abbreviations -- and is the set's own `List()` rendering, so the sentence cannot outlive the table it describes the way the hand-written one beside the map could |
| `TestEveryPlatformHasExactlyOneShortForm` | The set is built by walking `Platforms()`, so a platform added there arrives with no short form rather than missing from `--platform`'s vocabulary; this is what says the entry is still incomplete |
| `TestDetectPlatforms` | The whole resolution input space: none, one, several sections; `docker: {}` and a null section both count as declared; results come back in `Platforms()` order regardless of the order in the file |
| `TestDetectPlatformsMissingFile` | A bad path fails here rather than reaching `Load` with an empty platform list |
| `TestDetectPlatformsBashFileHint` | The legacy-bash-env mistake keeps its `solace-util convert` hint. `DetectPlatforms` is now the first thing to read the file, so without this the message would degrade to a bare decode error |

### domaincerts_test.go

Covers the NAME a domain certificate authority is created under, for certificates found by
walking `broker.domainCerts.dirs`. The name does three jobs at once -- the operand of the
broker's `create domain-certificate-authority`, the filename the certificate is uploaded
under inside the broker, and the key `--remove` deletes by -- which is why its charset and
length rules are as strict as they are, and why it has to be STABLE: a name that changed
between runs would create a second authority beside the first rather than update it.

| Test | What it covers |
| --- | --- |
| `TestDeriveCAName` | The derivation itself: the sanitised last directory element, an underscore, and the sanitised filename with its extension. Covers a real certificate name with spaces, a run of unsafe characters collapsing to ONE underscore (one-for-one substitution would make visibly different files look alike), legal separators like a dash being PRESERVED rather than tidied away -- collapsing across them would make a-b.pem and a_b.pem one CA name and silently merge two certificates -- the directory component keeping two identically-named certificates apart, a trailing separator, Windows separators splitting the same way on either OS, and a Windows short name whose tilde is not in the safe set. Every case also asserts the result is usable as all three of the things it has to be |
| `TestDeriveCANameShortensTheStemOnly` | Which part gives way when a name would exceed the broker's 64-character limit: the file STEM. The directory component is never dropped, because it is what disambiguates two same-named certificates, and the extension stays because it is what makes the name recognisable. The stem keeps a leading slice rather than becoming a hash, so the result still reads as the file it came from |
| `TestDeriveCANameRefusesWhatItCannotName` | The refusals, which exist so nothing is silently dropped or silently merged: a directory or file with no usable characters, and a directory name so long nothing is left to shorten. Each error must also name the explicit `files:` entry, since that is how an operator gets past a name this cannot derive |
| `TestMatchesCertExt` | Which files in a directory are offered to the broker. A filter rather than every file is the safe default, because a certificate directory routinely also holds a README, a private key or an editor backup -- uploading one of those as a certificate authority fails at best and installs something unintended at worst. Also covers case-insensitivity, a caller's own extension set REPLACING the default, and the dot being optional |

### domaincerts_resolve_test.go

Covers `ResolveDomainCerts` (the merge of `broker.domainCerts.dirs` and `.files` into the set
actually uploaded) and `CertDir.UnmarshalYAML` (the two-shape `dirs` entry). `fakeReader`
builds a `DirReader` over an in-memory `map[string][]os.DirEntry`, so the walk is exercised
with no directory needing to exist on the machine running the test -- `fakeDirEntry` is the
minimal `os.DirEntry` that lets it.

| Test | What it covers |
| --- | --- |
| `TestResolveDomainCertsWalksOneDirDefaultExtensions` | One dir, default extensions: matching files are found, a non-matching extension and a subdirectory (rule B: never walked) are skipped, names come back sorted by filename, and the path is joined under the dir |
| `TestResolveDomainCertsFileExtOverridesDefault` | A dir's own `fileExt` REPLACES the default rather than adding to it: a `.crt` file in a dir configured for `der` alone is excluded |
| `TestResolveDomainCertsUnreadableDirFailsLoudBeforeUpload` | Rule F: a dir that cannot be read is a hard failure naming the field and the dir, not a skip |
| `TestResolveDomainCertsFilesTakeFullPathVerbatim` | A `files` entry's name and path pass through unchanged -- no join, no derivation |
| `TestResolveDomainCertsEmptyIsANoOp` | Neither `dirs` nor `files` configured resolves to an empty set with no error, which is what keeps `broker configure domain-certs`'s no-op alive |
| `TestResolveDomainCertsDuplicateAcrossDirs` | The likely real-world collision: `DeriveCAName` uses only a dir's last path element, so two dirs sharing one collide on every shared filename. The error names both source paths and the colliding CA name |
| `TestResolveDomainCertsDuplicateAgainstExplicitFile` | The third collision shape: a directory-derived name colliding with an operator-chosen `files` key |
| `TestResolveDomainCertsRefusesDotDot` | The gap `DeriveCAName`'s own charset does not close: `.` is CA-name-safe, so a stem ending in one derives a name containing `..`, which `broker.validName` (the in-broker-filename guard) would otherwise refuse at upload time. Caught here so the error names the source file |
| `TestValidExplicitCANameRejects` | An explicit `files` key held to the same charset, length and `..` rules a derived name already satisfies by construction |
| `TestValidExplicitCANameAccepts` | An explicit `files` key held to the same charset, length and `..` rules a derived name already satisfies by construction |
| `TestSplitFileExt` | The comma-separated `fileExt` parses into `MatchesCertExt`'s `[]string` form, and empty means "no override" (nil, not an empty non-nil slice, which would match nothing) |
| `TestDefaultDirReaderReadsARealDirectory` | The one test touching a real filesystem, and it creates its own `t.TempDir()` rather than depending on one already existing |
| `TestCertDirUnmarshalScalar` | The two accepted shapes: a bare path, or `{path, fileExt}` |
| `TestCertDirUnmarshalMapping` | The two accepted shapes: a bare path, or `{path, fileExt}` |
| `TestCertDirUnmarshalMappingNeedsPath` | A mapping with no `path` fails to decode rather than silently walking nothing |
| `TestCertDirUnmarshalRejectsUnknownKey` | The strictness `Command.UnmarshalYAML` does not need: a custom `UnmarshalYAML` takes over decoding for the node, so `KnownFields(true)` never reaches inside it -- a typo'd `fileExts:` must fail loud rather than silently keep the default extensions |
| `TestCertDirUnmarshalRejectsOtherKinds` | A `dirs` entry that is neither a scalar nor a mapping (e.g. a nested list) fails to decode |
| `TestCertDirUnmarshalMapping` | A `dirs` entry accepts either shape -- a plain scalar path, or a mapping carrying `path` and an optional `fileExt` -- following the precedent `config.Command` already sets for a field with two spellings. The mapping form takes a CLOSED key set, so a typo inside an entry fails rather than being ignored, which is the same rule the rest of this schema follows |
| `TestValidExplicitCANameAccepts` | An operator-chosen name under `files:` is held to the same charset and length as a derived one. It has to be: the name is the operand of the broker's `create domain-certificate-authority` AND the filename the certificate lands under inside the broker, so a name that is legal in neither place would fail at the broker rather than at load |
| `TestDomainCertsNamesAreCheckedAtLoadNotAtUpload` | The TIMING, which is the whole point of it. `ResolveDomainCerts` runs at the OP rather than at load because it READS DIRECTORIES -- a certificate directory that does not exist on this machine must not fail a `deploy` or `generate` that never touches domain certificates. The cost was that everything else about the block waited too, so a `files` key that was never a legal CA name survived generate, deploy and verify and surfaced only at the one command that uploads. A key and an empty value are pure string facts about the env file, needing no filesystem, so they moved to `validateDomainCerts` at load; this is what stops them drifting back. Checked through both `Validate` (on `validK8sConfig`) and `ValidateLight` |
| `TestDomainCertsFolderIsAnUnknownKey` | The retired `broker.domainCerts.folder` is refused by `DecodeStrict` as an unknown key, before the new block is checked at all |
| `TestResolveDomainCertsSameFileReachedTwice` | The case the general duplicate-name message described badly. When one file is reached by two entries -- a `dirs` path listed twice, or a `files` entry naming a certificate a `dirs` entry already walks -- `prev` and `path` are the SAME string, so that message printed one path twice and sent an operator hunting for a second certificate that does not exist. Asserts the entry-duplication message fires and the two-certificate one does not |
| `TestValidExplicitCANameRejects` | See the test. |
| `TestCertDirUnmarshalScalar` | See the test. |

### scaling_test.go

The scaling-tier table: `scaling.maxConnections` fixes how many cores the broker gets
on every platform and defaults its memory (also the least a stated one may be) and, on
the container platforms, its `cpuset`. These cover the table itself, the derivation, and
the keys the change removed or added. Also `Scaling.UnmarshalYAML`'s
dual-spelling allowlist -- the custom decoder every scaling setting goes through
now that it is settable under either its friendly name or its destination broker
setting.

| Test | What it covers |
| --- | --- |
| `TestScalingTiers` | All five tiers resolve to the published cores and memory, and the case count is asserted against the table so a tier added to one and not the other fails |
| `TestTierForRejectsOffTierValues` | The deliberate absence of rounding: values between, below and above the tiers (including 0 and a negative) resolve to nothing rather than to a neighbour |
| `TestScalingTierListMatchesTable` | The error message's tier list cannot drift from the table -- every listed value is a key, the list is ascending, and its rendering is exact. The package avoids `sort`, so the order is a literal that needs pinning |
| `TestContainerMem` | The one rewrite between the schema's two memory spellings: Kubernetes' `Mi`/`Gi` to the bare `m`/`g` docker and podman accept, leaving an already-container value untouched. Every tier's rewritten default is checked against the validator it would face from an env file, so a default cannot be one the loader rejects |
| `TestApplyScalingTierDefaultsK8s` | A non-default tier derives its cores into `Scaling.CPU` and its memory into `kubernetes.resources.memory` (10000 connections -> 4 cores, `12435Mi`); the CPU has no key, so nothing else holds it |
| `TestApplyScalingTierDefaultsMemOverride` | The asymmetry the change rests on: an explicit memory AND an explicit `cpuset` both survive defaulting on both k8s and container, while how many cores is the tier's regardless |
| `TestApplyScalingTierDefaultsContainerBlocks` | Both container blocks are filled -- `mem` and `cpuset` alike -- whichever container platform is active, matching `applyContainerDefaults`' existing parity |
| `TestApplyScalingTierDefaultsOffTier` | The fail-safe on both k8s and container: an unresolvable tier derives nothing rather than inventing a footprint (no `cpuset` rather than an invalid one), and `Validate` is what the operator hears from |
| `TestCPUSetRange` | The tier-count to cpuset rewrite (`"2"` -> `"0-1"`, `"1"` -> `"0"`) and its fail-safe: anything not a positive integer yields `""`, which `setDefault` reads as no default rather than as an invalid cpuset. Every tier's own derived cpuset is checked against `cpuSetRE`, so a tier added with a cpu this cannot convert fails here |
| `TestApplyScalingTierDefaultsCPUSetPerTier` | The published cpuset column, driven through the real `ApplyDefaults` on both container platforms, while `Scaling.CPU` keeps the tier's count (the CR still renders from it) and the k8s memory default stays untouched |
| `TestValidateContainerCPUSet` | `<platform>.resources.cpuset` is a list or range of host cpu ids: a core count, a memlock-style `-1`, a shell substitution and every malformed separator are refused naming the key, a backwards range is refused on its own terms, and the SIZE must match the tier: at the 2-core default `0-1`, `2-3` and `0,2` pass while `0`, `0-3` and `0,2,4` are refused naming the tier's core count. Which cpus is the operator's -- a host fact the tier cannot know -- how many is not |
| `TestValidateContainerMonitorCPUSet` | The monitor takes exactly one cpu whatever the tier: single ids and the unset case pass, a multi-cpu set is refused naming the key and the one-cpu rule (the tier's set belongs under `<platform>.resources.cpuset`), and malformed values are refused as they are for `cpuset`. The key is `<platform>.resources.monitorCpuset`, and the value is never echoed |
| `TestCPUSetCount` | The arithmetic behind that size check: inclusive ranges, comma-separated sums, and every tier's own derived cpuset counting to its own core number |
| `TestRetiredContainerLimitKeysAreUnknownKeys` | `docker.shmSize`, `docker.ulimits.nofile`, `podman.ulimits.memlock` and the old `docker.container` and `podman.container` blocks are unknown keys, each named by its full path |
| `TestContainerCoreLimitIsLive` | `ulimits.core` was un-retired, so through the whole `Load` pipeline an explicit `core: 0` loads and reaches the config as written, an omitted one takes the default `-1`, and a malformed `unlimited` is refused naming the key -- where it used to be refused as removed |
| `TestValidateScalingTierRejectsOffTier` | An off-tier value fails on all three platforms with a message listing the five tiers -- the check sits ahead of the platform switch because every platform now renders a CPU limit from it |
| `TestValidateScalingMaxGuaranteedMsgMBIsTenOrThirty` | `10` and `30` validate on all three platforms and anything else (`-10`, `1`, `20`, `31`, `100`) fails naming both sizes -- the broker accepts only those, and an off value used to load clean and fail at the broker after the deploy began |
| `TestValidateScalingTierAcceptsEveryTier` | Every tier validates cleanly on every platform, so the enum cannot be narrower than the table |
| `TestValidateContainerMem` | `<docker\|podman>.resources.memory` takes docker's and podman's own `b\|k\|m\|g` suffix: the likely mistake (a `Mi` quantity copied from `kubernetes.resources.memory`) is refused naming that trap, alongside bare numbers (the module's no-unit problem), decimals and unknown suffixes, while every legal form at or above the tier's memory and the unset case pass |
| `TestValidateTierMemoryFloor` | A stated memory below the tier's default is refused on every platform, compared in bytes whatever the unit, with one message naming the key, `scaling.maxConnections` and the tier's memory in the key's own units (tiers 100 and 10000 on Kubernetes, 1000 and 10000 on docker and podman); the floor itself and larger values pass, and an off-tier count or a value the module refuses is not this rule's to report |
| `TestMemoryBytes` | The two readers that floor compares with: every Kubernetes suffix (decimal, binary, an exponent, a fraction) and every engine unit in bytes, and false for what each grammar does not take, a bare engine number included |
| `TestScalingDualSpellingAliasesTheSameField` | Every scaling setting is settable under EITHER its friendly name or its destination broker setting, both writing the one typed field, and an explicit 0 survives decode (defaulting is `ApplyDefaults`' job, not the decoder's) |
| `TestScalingUnknownKeyFailsAtLoad` | The property a custom `UnmarshalYAML` is most likely to have silently destroyed: a typo (`maxConections`) and a REAL broker setting this tool does not map (`system_scaling_maxtransactedsessioncount`) both still fail at load, keeping the `parse env file` schema-error shape rather than becoming open passthrough |
| `TestScalingBothSpellingsAtOnceFails` | Setting one setting under both its friendly and destination spelling in the same file fails to load naming both keys, rather than letting the second silently win |
| `TestScalingSameKeyTwiceFails` | Walking the mapping by hand gives up yaml.v3's own duplicate-key rejection for this block, so `Scaling.UnmarshalYAML` re-implements it, with wording distinct from the two-spellings case |
| `TestScalingDeniesDerivedFields` | `cpu` and `messagingNodeCpu` are refused by name under either spelling: `scaling.cpu` is fixed by the `maxConnections` tier and derived, so there is no key for it in this schema |
| `TestScalingMustBeAMapping` | A scalar or sequence `scaling:` value is refused loud rather than panicking on `value.Content` |
| `TestScalingValueTypeErrorIsActionable` | A wrong-typed scaling value still surfaces yaml's own decode error, prefixed with the offending key, rather than a bare unmarshal message with no field named |
| `TestScalingMaxPoolIsAnUnknownKey` | `scaling.maxPool` is refused at decode as "is not a scaling setting" |

### duration_test.go

| Test | What it covers |
| --- | --- |
| `TestCanonicalDuration` | The round-trip that keeps a free-form string out of an argv: what comes back is produced by `time.Duration.String()`, so it is provably digits plus unit letters and no consumer downstream has to police it |

### artifactvalues_test.go

The values a renderer writes as-is -- the image reference into the quadlet unit, the
compose file and the CR, the port list and health-check timings into the two container
artifacts, the operator bundle's image, limits and watch list, the CR's storage sizes --
where a newline would add a unit key, a `[Service]` command or a YAML document. Each is held to the grammar its consumer accepts. `artifactInjections` is the
shared table of values that would restructure an artifact, run against every field.

| Test | What it covers |
| --- | --- |
| `TestValidateK8sOperatorImage` | Each part of `kubernetes.operator.image` (name, tag or digest; no registry) has accepted and refused rows, injections among them; a refusal names `kubernetes.operator.image.<part>` |
| `TestValidateContainerArtifactValues` | The one value this tool still writes as-is into a compose file or quadlet unit: `<platform>.ulimits.core` is -1 or a byte count that fits an int64, injections are refused, and the message names the key without echoing the value. Ports and health-check times are the shared module's |
| `TestValidateK8sArtifactValues` | The Kubernetes values substituted raw: `kubernetes.operator.resources.cpu`/`memory` and `storage.msgNodeSize`/`monNodeSize` as Kubernetes quantities, and each `operator.watchNamespaces` entry; a refusal names the full path and does not echo the value |
| `TestOperatorImage` | `config.Config.OperatorImage`: always behind `image.registry`, the bare name when that is empty; a `sha256:` tag joins with `@`; the defaults give the bundled image |

### hostpath_test.go

Every file-valued key an env file carries becomes a host path this process reads, joins
or hands to a container engine. These cover the charset those paths are held to, the
cross-platform answers (`IsAbsHostPath`, `BaseName`) that must not depend on which OS
loaded the file, the rebasing of relative paths against the env file's own directory,
and the keys deliberately exempt from it.

| Test | What it covers |
| --- | --- |
| `TestHostPathCharsetIsDerivedFromTheTokenCharset` | Why `hostPathUnsafe` is built by `strings.Map` rather than typed out: two hand-written charsets drift, and the drift is invisible until an operator hits the one character in one list and not the other. It asserts the relationship, not the contents -- widening `execguard.UnsafeChars` widens the path set automatically |
| `TestCheckHostPathAccepts` | The shapes an operator legitimately writes, including the two Windows forms a command token may not carry and an EMBEDDED tilde (`C:\Users\RUNNER~1\certs`, an 8.3 short name). A LEADING one is deliberately NOT here -- it sits in the rejects table, because `expandHomePaths` runs over every host-path key before `Validate` reaches this gate, so a `~` still arriving is a wiring failure rather than a shape anyone writes |
| `TestCheckHostPathRejects` | Each refusal with its own reason, so a message that stops naming the cause fails here rather than confusing an operator -- and that includes all four leading-`~` shapes (`~`, `~/...`, `~\...`, `~user/...`), whose message must say the Config was not loaded from a file rather than that a tilde is disallowed in a path. That is the fail-closed half of the expansion feature: the alternative to failing is a literal `~` reaching a quadlet `Volume=` line, a compose mount source, or the `rm -rf` behind `broker remove --delete-data`. A C1 control character (U+009B, a CSI to a terminal that honours C1) is refused as a control character too, since the host-path gate now reads `execguard.IsControl`. An invisible formatting character (U+200B, U+202E) has its own refusal, through `execguard.IsInvisible`. A byte that is not UTF-8 (`\xff`) is refused first, because a host path reaches `compose.Quote` as a volume entry and YAML cannot carry the raw byte |
| `TestExpandHomePathsTildeForms` | Every `tilde.Expand` form through `expandHomePaths`, over an injected home-directory func: bare `~`, `~/...`, `~\...`, a non-tilde value untouched, an embedded tilde (8.3 short name) untouched; `~user`, an unresolvable home and an empty or whitespace home are refused naming the key and never showing the path, and the home is not asked for when no value starts with `~` |
| `TestIsAbsHostPath` | The question asked for both operating systems at once, which is the point -- `filepath.IsAbs` alone answers only for the machine running the test, so one env file would be judged differently depending on where it was loaded |
| `TestSafeDataDir` | The data directory `remove --delete-data` empties: absolute, below the file system root however it is spelled (`/`, `//`, `/opt/..`, `C:\`), and in a Windows form (a drive letter with its separator, a leading `\`) only on Windows, both answers asked on every OS |
| `TestBaseNameSplitsOnBothSeparators` | The cross-platform agreement test. The value becomes an in-broker filename AND a Secret data key, so two answers for one env-file name two different objects rather than differing cosmetically |
| `TestHasPathSeparator` | The name-or-path question a CLI/shell script argument rests on: a bare name resolves under `broker.cliScriptsDir`, and a separator of either kind marks a path, which `cli-script`/`shell-script` refuse |
| `TestValidateHostPathsChecksEveryPlatformsFields` | The gate fires for every field it covers, on every platform. It uses a character the path charset refuses (`$`) so a failure can only have come from `CheckHostPath`, and sets one field at a time so a message naming the wrong field is caught rather than masked by a neighbour. Covers `broker.domainCerts.dirs[0]` and `.files[ca]` alongside `cliScriptsDir`/`hostDiagnosticDir`, and `docker.dataDir`/`podman.dataDir` on their platforms |
| `TestValidateHostPathsMatchesTheRebaseList` | The drift test between the two halves of the host-path story: a rebased field must also be gated. The reverse is allowed and deliberate -- the rebased list is `tls.cert`, `tls.certKey`, `tls.cas[0]`, the `broker.*` directories and the domain-cert paths; `podman.quadletDir` is no key any more (the directory follows from `podman.rootful`), so nothing about it is gated |
| `TestRebaseResolvesAgainstTheEnvFileDirectory` | The join itself: relative values move, absolute ones do not. Covers `broker.domainCerts.dirs[].path` and `.files{}` (a map, so its own write-back loop) alongside the renamed folder fields, including `broker.cliScriptsDir` -- the only folder the script commands read, so where a relative value lands is their whole rule |
| `TestRebaseIsANoOpWithoutABaseDir` | The property `internal/convert` and every hand-built `Config` depend on -- `ApplyDefaults` and `Validate` are called directly, with no path to derive a base from, and those paths behave exactly as before |
| `TestQuadletDirDataDirsAndContextFilesAreNotRebased` | The deliberate exclusions from the rebase: the quadlet directory (the unit must live where systemd scans), `docker.dataDir` and `podman.dataDir` (what a recursive delete points at), and `kubernetes.contextFile` and a site's context file |
| `TestKubernetesContextFileIsGated` | A `$` in `kubernetes.contextFile` fails both `Validate` and `ValidateLight`, naming the key |
| `TestRetiredContainerPathKeysAreUnknown` | `podman.baseDir`, `podman.quadletDir`, `docker.container` and `podman.container` are unknown keys, refused by the strict decoder |
| `TestDataDirMustBeAbsolute` | The one host path REQUIRED absolute rather than resolved, with a message explaining both halves of why: it is a bind-mount source (podman reads a bare one as a named volume) and it is what `broker remove --delete-data` empties |
| `TestContainerDataDirsExpandATilde` | `docker.dataDir` and `podman.dataDir` have a leading `~` expanded and then validate as absolute; one left unexpanded fails `validateHostPaths` naming the key |
| `TestDomainCertsDirsAreNotDefaulted` | Replaces `TestDomainCertsFolderIsDefaulted`: the retired `folder` key defaulted to `certs`, but its replacement, `dirs`, deliberately does NOT -- an unconfigured file must stay the documented no-op, and defaulting a dir that does not exist would turn that no-op into a hard failure under rule F (an unreadable configured dir is an error) |
| `TestRetiredBrokerKeysAreUnknown` | `broker.cliScriptsFolder`, `broker.diagDir` and `broker.domainCerts.folder` are plain unknown keys, refused with the `docs/migration.md` hint |
| `TestExpandHomePathsRunsBeforeRebaseAndDoesNotDependOnBaseDir` | The regression pin for the whole tilde-expansion feature: `expandHomePaths` must run before `rebaseHostPaths` (an expanded value is already absolute, so it is never joined onto `baseDir`) AND with `baseDir == ""` (the `internal/convert`/hand-built-`Config` case) -- either gap reintroduces the literal `~` segment the old refusal existed to prevent |
| `TestContainerCertRequiresKey` | A deliberate tightening: `tls.cert` without `tls.certKey` now fails to load on docker and podman. Until the server certificate got a real delivery path the container renderers mounted `tls.cert` ALONE and never read the key, so broker-owned TLS could only have worked if that one file already carried it. Failing at load names the missing field; the old behaviour produced a running broker whose TLS quietly did not work. Kubernetes is unaffected -- the operator assembles both halves from a Secret |
| `TestKubernetesNameIsBoundedByItsDerivedNames` | A name that passes on its own and still produces an object the cluster refuses: `kubernetes.name` is a DNS-1123 label, so 63 characters is legal for the name itself, but the operator suffixes it into every object it creates and Kubernetes copies a pod's name into the `statefulset.kubernetes.io/pod-name` label, whose values stop at 63 |
| `TestContainerNameIsADNSLabel` | `docker.name` and `podman.name` are held to the shared module's DNS-label rule (1 to 63 lower-case letters, digits and `-`, alphanumeric at both ends): an upper-case letter, a `.` or a `_` is now refused, where the old engine-name rule took them |
| `TestLoadExpandsATildeThroughTheWholePipeline` | The WIRING of the pass, which nothing else pinned: every other tilde test calls `expandHomePaths` directly, so deleting the call from `Load` would leave the suite green. Drives the real home-directory lookup through a full `Load` of a minimal kubernetes file with `kubernetes.contextFile: ~/kc`, and asserts both that the tilde is gone and that the result sits under the home directory rather than being rebased onto the env file's own directory -- and that the expanded file reaches the `ClusterCommand` argv as `--kubeconfig` |
| `TestExpandHomePathsCoversEveryFieldItClaims` | Every key the pass lists, set at once, because the failure this shape is most likely to have is a MISSING expansion rather than a wrong one: `expandHomePaths` is a hand-written list, so a key added to the schema later -- or dropped from the list in a refactor -- reaches the filesystem with a literal `~` in it. Setting two CAs, two certificate dirs, two map entries and two kubernetes sites among semp and no-via ones also pins the loops. Includes `docker.dataDir`, `podman.dataDir` and `kubernetes.contextFile`, set unconditionally as the pass sets them, and checks that `kubernetes.context` and `semp.adminPass` are left alone |
| `TestExpandHomePathsReportsWhichFieldFailed` | The error names the field, for each SHAPE the pass holds -- a plain field, a list element, a certificate dir and a map entry keyed by CA name. The field name is the whole value of the message here: an operator sees it, not the struct, and "starts with '~'" alone would leave them searching a dozen path keys. Driven by the `~user/...` form, which is refused by name rather than guessed at. Includes `docker.dataDir`, `kubernetes.contextFile` and `replication.sites[1].via.kubernetes.contextFile`, and checks the path is never echoed |
| `TestExpandHomePathsSurfacesAnUnresolvableHome` | The remaining branch, through the `homeDir` seam: when the home directory itself cannot be determined, that is an error naming the field rather than a silent fallthrough that leaves the tilde in the value |

### storage_test.go

A broker node gets its data volume one of two ways: provisioned by the operator from a
StorageClass, or mounted from a PersistentVolumeClaim that already exists. These pin the
rules that keep those two stories from being told at once, and the reason each errs the
way it does. `storageCfg(class, redundancy, mounts)` is the shared fixture.

| Test | What it covers |
| --- | --- |
| `TestStorageClassAndCustomMountAreMutuallyExclusive` | The headline rule. Both fields describe where the data volume comes from, the CRD does not say which wins, and a tool that picked for you would be guessing about persistent data. The error names both keys and the offending class |
| `TestCustomMountMustCoverEveryNode` | A half-covered HA group is far likelier to be a mistyped key than a deliberate mix, and the failure mode is silent -- the uncovered node provisions from the cluster default and nothing says so. The error names the MISSING role rather than saying the set is wrong |
| `TestCustomMountIgnoresRolesOutsideTheGroup` | A `backup` entry in a standalone file names a node that does not exist. Harmless, and exactly what a file switched from HA to standalone looks like -- refusing it would make the switch a two-step edit for no gain |
| `TestCustomMountRejectsAnUnknownRoleKey` | The dangerous typo. A key that is not a role (`primry`, `p`, `Primary`) would leave the node it was meant for on default provisioning, quietly, on a broker whose storage someone deliberately took control of -- so it is refused, listing the roles it does accept |
| `TestCustomMountRejectsAnEmptyClaim` | A key with no value is a half-finished edit, and rendering it would emit a `claimName` the CRD requires and Kubernetes would reject |
| `TestMsgNodeSizeIsOptionalOnlyWithCustomMounts` | A size is what the operator asks a StorageClass to provision. With every node custom-mounted the volumes already exist, so demanding one would be demanding a number that changes nothing -- but without them it is still the one storage field that cannot be defaulted |
| `TestRoleWordAndTitleAgree` | The two spellings of one concept pinned against each other: the env file keys on the lowercase role word, the CRD constrains `customVolumeMount[].name` to a capitalised enum. They are derived rather than typed twice, and this is what says so |

### tlssecret_test.go

A TLS Secret can come from either side: this tool builds it from files the env file names,
or the operator created it and the env file only says which one the broker should use. What
tells them apart is whether `tls.cert`/`tls.certKey` are supplied; `kubernetes.secrets.tls.existing`
names a Secret someone else made (it is for the no-files state), and with the files supplied the
Secret is built, since `Config.TLSServerSecretName` then derives `<kubernetes.name>-tls` -- the three states
`imagepullsecret_test.go` pins for the pull secret. `tlsCfg(secret, cert, key)` is the shared
fixture.

| Test | What it covers |
| --- | --- |
| `TestNamingTheTLSSecretDoesNotInventCertPaths` | The regression the split exists for. `applyK8sDefaults` used to fill `tls.cert`/`tls.certKey` with `certs/tls.crt`/`certs/tls.key` whenever the Secret was named, so "the Secret already exists" turned into a read of a file the operator had never mentioned -- and `broker generate` failed on a path that appears nowhere in their env file |
| `TestSuppliedCertsMakeTheSecretOurs` | The other half: files present means this tool builds it, which is what `broker generate` renders and `broker remove` cleans up |
| `TestTLSCertAndKeyMustBeSetTogetherOnKubernetes` | The pairing was enforced only on docker and podman while defaulting filled both fields at once, so one could not arrive alone. Without the defaulting it can, and it would build a Secret carrying a certificate and no key -- which the operator mounts and the broker cannot start a listener over. The error names the way out as well as the fault |
| `TestSuppliedCertsDeriveASecretName` | Files with no name used to be refused, since the Secret had nowhere to be created and the CR no `tls` block; they now validate and get the derived `<kubernetes.name>-tls`, so the certificate is used rather than silently dropped |
| `TestTLSServerSecretNameFollowsTheStates` | Every state of the resolver the CR, the Secret builder, the delete set and the server-certs routing all read: files always derive `<kubernetes.name>-tls`, a stated `kubernetes.secrets.tls.existing` is read only without them, and neither names nothing -- a default is never invented for an unnamed Secret with no files behind it, nor derived from an empty `kubernetes.name` |
| `TestNoTLSAtAllStaysValid` | TLS is opt-in on every platform, and the pairing check above must not have made the plainest deployment fail |
| `TestTLSMaterialAndExistingNameAreRefused` | `tls.cert` and `tls.certKey` beside `kubernetes.secrets.tls.existing` are refused, naming the keys and `<kubernetes.name>-tls` |
| `TestTLSExistingNameFollowsTheSecretNameRule` | A malformed `kubernetes.secrets.tls.existing` is refused naming the key, the value not shown; a good one passes |

### imagepullsecret_test.go

The image-pull Secret follows the identical two-sided rule `tlssecret_test.go` pins for
TLS: this tool builds it from `image.user`/`image.pass`, or the operator -- or a cluster
admin, or external-secrets -- created it themselves, and `kubernetes.secrets.imagePull.existing` only
says which one the broker CR should reference. `pullSecretCfg(name, user, pass)` is the
shared fixture.

| Test | What it covers |
| --- | --- |
| `TestManagesImagePullSecretNeedsBothCredentials` | All four corners of `image.user` x `image.pass`: only the pair together makes the Secret this tool's to build, the same AND `ManagesTLSSecret` uses for `tls.cert`/`tls.certKey` -- a lone username or a lone password cannot build a `dockerconfigjson` Secret, so it must read as bring-your-own rather than half a credential |
| `TestImagePullSecretNameDerivedEvenWhenANameIsGiven` | A registry account always derives `<kubernetes.name>-image-pull`, whatever `kubernetes.secrets.imagePull.existing` says -- the existing name is read only when there is no account |
| `TestImagePullSecretNameDerivedWhenCredentialsButNoName` | The common case: credentials with no configured name derive `<kubernetes.name>-image-pull`, the same `<name>-<suffix>` shape `AdditionalUsersSecretName` already uses for the extra-users Secret |
| `TestImagePullSecretNameBringYourOwn` | The subtle middle state a future reader would otherwise "fix" into a validation error: a name with NO credentials behind it. `ManagesImagePullSecret` comes back false so nothing here builds, applies or deletes it, `ImagePullSecretName` still returns the configured name so the CR can reference it, and `Validate` accepts it as a legal deployment |
| `TestImagePullSecretNameEmptyWithNeither` | Neither a name nor credentials: `ImagePullSecretName` returns `""` rather than inventing one for a Secret that will never exist, which is what keeps every reference site a plain `if n := ...; n != ""` check instead of also asking `ManagesImagePullSecret`, and `Validate` still accepts it |
| `TestImagePullSecretDerivedSuffixFitsWhereAdditionalUsersAlreadyFits` | Pins "no new length bound needed" as a RELATIONSHIP rather than a re-typed constant: `-image-pull` need only stay shorter than the `-additional-users` suffix `AdditionalUsersSecretName` already fits within `kubernetes.name`'s own bound, for that same bound to cover the new suffix without a dedicated test |
| `TestImagePullSecretCredentialsResolveFromPassEnv` | Pins "or equivalent" through a full `Load`, not a hand-built `Config`: `image.passEnv` resolves into `Image.Pass` during load (`resolveSecretRefs`), so credentials supplied only as an env-var reference must still make `ManagesImagePullSecret` true and derive the same default name a literal `image.pass` would |
| `TestImagePullSecretNameAndRegistryAccountAreRefused` | The shared module refuses `kubernetes.secrets.imagePull.existing` beside a registry account (user and pass, user only, pass only), naming the keys and never showing the account |
| `TestImagePullSecretNameFollowsTheSecretNameRule` | A malformed existing name is refused naming the key, the value not shown |
| `TestImagePullSecretNameMustNotCollide` | A TLS Secret name equal to the derived image-pull name is refused, naming both Secrets |


### adminsecret_test.go

The broker's admin credentials Secret has the same three states, keyed on
`semp.adminPass`: this tool builds it (always as `<kubernetes.name>-admin`),
the CR only references a Secret someone else made, or the CR names none and the operator
generates one. `adminCfg(name, pass)` is the shared fixture.

| Test | What it covers |
| --- | --- |
| `TestAdminSecretNameFollowsTheStates` | Every state of the resolver the CR, the Secret builder, the delete set, the report and the login read-back read: a password always derives `<kubernetes.name>-admin`, a stated `kubernetes.secrets.credentials.existing` is read only without one, neither names nothing, and nothing is derived from an empty `kubernetes.name`. Ownership (`ManagesAdminSecret`) follows the password, never the name |
| `TestKubernetesValidatesWithoutAnAdminPassword` | The referenced and operator-generated states both validate: the requirement they replace guarded against a hardcoded default password, and neither has one |
| `TestContainersStillRequireTheAdminPassword` | None of the Kubernetes states reaches docker or podman: with no operator to generate a password and no Secret to reference, `semp.adminPass` stays mandatory there |
| `TestMonitorPasswordAndKeyNeedTheAdminPassword` | `semp.monitorPass` and `redundancy.psk` -- literal or by `*Env` name -- are refused without `semp.adminPass` in both remaining states, naming the key and both ways out, since they are entries of the Secret only the password builds; beside the password both validate |
| `TestAdminSecretRefusesTheOperatorsOwnNames` | A `kubernetes.secrets.credentials.existing` in `<kubernetes.name>-pubsubplus-...` is refused with or without a password: the operator owns and deletes those Secrets with the broker. Another broker's generated name is just a name |
| `TestSecretNamesMustNotCollide` | Two Secrets the CR names resolving to one name are refused, with the derived one labelled as derived -- a derived admin name against an explicit TLS name, and the admin name against the additional users' Secret -- while distinct names pass |
| `TestOperatorAdminSecretName` | The name the operator generates, `<kubernetes.name>-pubsubplus-admin-creds`, which the report, the remove warning, the deploy guard and the login read-back all name |
| `TestPSKConfiguredCountsBothSpellings` | The one pre-shared-key predicate the CR, the report and the refusal share counts a literal and a variable name alike |
| `TestOldSecretNameFieldsAreNeverRead` | `kubernetes.adminSecret`, `tlsServerSecret` and `imagePullSecret` are read and ignored: they never change a resolved Secret name and never fail validation |
| `TestAdminSecretMaterialAndExistingNameAreRefused` | `semp.adminPass` beside `kubernetes.secrets.credentials.existing` is refused, naming both keys and the derived name, without echoing the password |
| `TestSecretRefusalWithNoBrokerNameShowsThePlaceholder` | With `kubernetes.name` empty the same refusal names the derived Secret as `<kubernetes.name>-admin`, since there is no real name to show |
| `TestAdditionalUsersSecretNameFollowsTheStates` | `AdditionalUsersSecretName` in every state: derived `<kubernetes.name>-additional-users` with users, the existing name without, nothing with neither or with no `kubernetes.name`; users beside `secrets.additionalUsers.existing` refused; a bad name refused without echo |
### replication_test.go

| Test | What it covers |
| --- | --- |
| `TestValidateReplicationValid` | The complete DR-pair fixture passes, so every rejection below fails for the reason it names rather than because the baseline was broken |
| `TestValidateReplicationAbsent` | The whole `replication:` section is optional: most deployments have no DR pair, and an omitted block must not make every other command fail to load |
| `TestValidateReplicationRejects` | Every way the block can be wrong, each message naming the field: not exactly 2 sites, a missing or duplicated `virtualRouterName`, missing/empty/overlapping `routerNames`, no endpoints, an empty host, a port outside 1-65535, `transport: encrypted` (refused by name, pointing at `ssl`), an unknown transport, three endpoints on one transport, a `via` declaring both mechanisms, each missing `via.kubernetes` field, `via.semp` without a host or with a bad port, zero or two credential sources, an incomplete `passSecret`, a nameless or duplicated VPN, and an `activeAt` naming nothing or naming a ROUTER name instead of a virtual-router name |
| `TestValidateReplicationPassSecretGrammar` | `passSecret`'s three values become kubectl argv and a jsonpath, so each is held to its Kubernetes grammar at load: a dash-led, flag-shaped, uppercase, slashed, brace or control-character value is refused (a dotted namespace too, since a namespace is one label), as are a key of `.`, one starting with `..` and one over 253 characters, each message naming the field path, the value and the rule. The legal edges load -- a dotted name, a dash-led mixed-case key, a 253-character key |
| `TestValidateReplicationEmptyViaAccepted` | A site with no `via` still loads. The block says how to reach a site when it is the MATE and only the switch command needs it, so requiring it at load would refuse a file that configures replication perfectly well for the local-only command |
| `TestReplicationLocate` | A broker finds itself by ANY of its site's router names -- the HA backup node reports its own name, not the primary's -- and both non-happy paths are errors: no match prints what was read beside every declared name, and an overlap refuses rather than resolving to whichever site came first |
| `TestSiteKubeConfig` | A site's cluster client is built from the site's own three client keys and nothing else, found by its virtualRouterName, and a site that is not reached over kubernetes or does not exist is refused naming what it does declare. |
| `TestReplicationPassEnvResolves` | The mate's admin password resolves through the one `secretRefs` list. Without an entry there a `passEnv` would stay an unexpanded variable NAME and be sent to the mate as the password |
| `TestReplicationCredentialChars` | The mate password gets the same charset check as every other credential -- it reaches a curl config on stdin where a newline breaks out of its line -- and the error never echoes the value |
| `TestValidateReplViaKubernetesClientKeys` | `validateReplVia` maps `kube.Config.Check`'s refusals of `cli`, `contextFile` and `context` to `replication.sites[0].via.kubernetes.<key>`, never `Config.` and never the value; `oc`, a kubeconfig and a context pass |
| `TestSiteClientErrorNamesTheSiteKey` | `siteClientError` renames the three module fields to the site's keys, and wraps an error that names none |

### redundancy_test.go

The pre-shared key is the one credential whose requirement differs by platform, and the
asymmetry is the operator's rather than a preference. `pskCfg(p, psk, pskEnv)` builds a
valid HA config with the key under the caller's control.

| Test | What it covers |
| --- | --- |
| `TestPSKIsMandatoryOnContainers` | An HA group with no key is refused on docker and podman -- and the error carries the WHOLE instruction, asserted piece by piece: the field, `openssl rand -base64 32`, the same-value-on-all-three-hosts rule, the platform refusing, and that Kubernetes does not need it. This tool used to generate the key and rewrite the env file; with that gone the error is the only place an operator is told how, and "must not be empty" would leave them guessing a format for a credential that has to match on two other machines |
| `TestPSKWhitespaceIsNotAKey` | A psk of blanks is what a half-finished edit leaves behind, and it would satisfy a bare non-empty check while giving the group a key that cannot match anything typed on another host |
| `TestNothingGeneratesThePSK` | The deletion's own guard: the error must not promise generation. The generator was unreachable once the key became mandatory at load -- load rejected the file before the deploy that would have filled it in could run -- so it was removed rather than left as dead code the docs kept promising. If "we will make one for you" ever comes back, the contradiction surfaces here |
| `TestPSKEnvSatisfiesTheContainerRequirement` | The reference form is a configured key: `Load` resolves `pskEnv` into `PSK` before validation, but a config that never went through `Load` carries only the variable name, and "a key was configured" is what the rule asks |
| `TestPSKIsNotRequiredStandalone` | With no group there is nothing to authenticate to |
| `TestFillStandaloneNodeNameUsesTheHost` | An empty standalone `redundancy.primary.name` is filled from the host: one node, always this host, so the host's own name is the answer rather than a guess |
| `TestFillStandaloneNodeNameKeepsAConfiguredName` | A configured routername wins over the hostname |
| `TestFillStandaloneNodeNameNeverFillsHA` | The guard that matters: an HA name is never defaulted. Each one keys that node's entry in the group table EVERY host renders, and a host knows its own name and no other machine's -- filling one in would have three hosts render three different tables and the group would never form, so the field is left empty for validation to refuse |
| `TestFillStandaloneNodeNameIgnoresAnEmptyHostname` | `os.Hostname` can return `""`; writing that in would swap a missing routername for a blank one |
| `TestPSKIsOptionalOnKubernetes` | The other half: the operator invents and distributes a key when the CR names no Secret, so refusing an empty one would demand a value that changes nothing -- which is why the requirement lives in `validateContainer` rather than the shared set. An explicit key is equally valid, and is then honoured rather than ignored |

### validate_test.go

This tool's own rules, which run only on a file the shared module's check accepted
(`validateOwn`). The secret-name rules are in adminsecret_test.go, imagepullsecret_test.go and
tlssecret_test.go, the site keys in replication_test.go and the cpuset rules in
scaling_test.go.

| Test | What it covers |
| --- | --- |
| `TestOwnRuleNodeNames` | `redundancy.<role>.name` holds lower-case letters, digits, '-' and '.': an upper-case letter, an underscore, a space, a slash, a non-ASCII letter, or a label that starts or ends with '-' or is empty (the module's host-name rule) is refused naming the key, never echoed and never lower-cased; standalone holds a written name to the same rules; Kubernetes never reads the names |
| `TestOwnRuleAdditionalUsername` | The username shape on all three platforms (32 characters accepted, 33 refused), a blank name is "must be set", and '.' or '-' pass on docker but are refused on Kubernetes |
| `TestOwnRuleK8sService` | `kubernetes.service.ports`: a name is required and held to the Kubernetes port-name rule; no two entries share a container port (targetPort, or port when it is 0, across protocols); `loadBalancer.ip` and `ipPool` only with type LoadBalancer; an empty annotation key is refused |
| `TestOwnRuleK8sSecurityIDs` | An id of 0 is refused for each of the four security ids, since the operator reads 0 as its default; `default` on both ids of a pair, and plain numbers, pass |
| `TestOwnRuleImageTagIsNotADigest` | An `image.tag` starting `sha256:` is refused on all three platforms, naming `image.tag`, the digest not shown |
| `TestOwnRuleDataDirHoldsTheSinkGrammar` | A `:` after the root of `<platform>.dataDir` is refused by the module's mount-source rule for the sink (compose on docker, quadlet on podman), naming the key without the path |
| `TestRefusedWhenItCannotBeApplied` | `readOnlyRoot: true` on docker and podman is refused naming the key and saying to remove it or set false (false passes, the other platform is not asked); `podAntiAffinity` beside a spread of `preferred`, `required` or the empty default is refused naming both keys, and passes with spread `none` |
| `TestOwnRuleDataDirIsAbsolute` | A relative `<platform>.dataDir` is refused without echoing the path, and so is the file system root however it is spelled; an empty one is a missing key |
| `TestK8sCRValuesHoldTheirGrammar` | The values of this tool's own keys the CR writes bare -- `kubernetes.serviceAccount`, `storage.class`, the `customVolumeMount` claims and `service.loadBalancer.ipPool` (DNS-1123 subdomains), `placement.antiAffinityNamespaces` entries (DNS-1123 labels), and `service.loadBalancer.ip` (one IP address, or one IPv4 and one IPv6 joined by a comma, no zone) -- refuse a newline and a second document through both `Validate` and `LoadLight`, naming the key without the value, while the legal forms pass |
| `TestOwnRuleHealthCheckVersionGate` | The built-in probe is refused for a tag older than 10.26 or one with no readable version, naming `<platform>.healthCheck` and its `.cmd`; an explicit cmd skips the gate; a disabled check passes on any tag |
| `TestOwnRulesWaitForTheModule` | A shared-module problem hides the own rules, the module's problems are listed together, and once they are fixed the own rule speaks |

### roles_test.go

| Test | What it covers |
| --- | --- |
| `TestCheckFilledNodeName` | A routername taken from the host name (`FillStandaloneNodeName`) is held to the node-name rule: one that keeps it passes; one that breaks it (upper case, underscore, space, a label starting or ending with '-', an empty label) is refused naming `redundancy.primary.name`, without the host name and without lower-casing; a name the file wrote, and an empty one, pass |

### light_test.go

| Test | What it covers |
| --- | --- |
| `TestPresentProblemsKeepTheValuesPresent` | The light check keeps the module's problems on the values a Config holds per platform (`kubernetes.cli` and `name`; `docker.compose`, `name` and `restart`; `podman.name` and `restart`) and drops the ones on empty values such as `image.name`; the full check finds more, and an unknown platform none |
| `TestPresentReadsTheKeyPath` | `present` follows mappings and list indexes; a non-empty scalar, list or mapping is present, and an empty or null value, a missing key, a bad index or a path through a scalar is not |
| `TestLoadLightRefusesAnInjectedPullPolicy` | A `kubernetes.imagePullPolicy` carrying a second manifest (a Namespace) is refused by the light load `broker remove` uses, naming the key and never showing the value |
| `TestLoadLightHoldsThisToolsOwnValues` | The light load holds this tool's own values when present: `kubernetes.operator.namespace`, `updateStrategy`, a Service port name, `secrets.tls.existing`, `docker.ulimits.core`, an additional username on podman, a node name (also the module's host-name rule), `<platform>.dataDir` with a `:` (the module's mount-source rule), `readOnlyRoot: true` and a `podAntiAffinity` beside the default spread, each refused naming its key |
| `TestLoadLightRequiresAnAbsoluteDataDir` | The light load refuses a `docker.dataDir` of `-delete`, a relative one or the file system root, which `remove --delete-data` would hand to find |
| `TestLoadLightHoldsTheNodeAffinityOperator` | The light load refuses a node-affinity operator outside the enum, required or preferred, naming the key without the value, since the CR writes it bare and the light remove pipes the CR into `kubectl delete`; an operator in the enum loads without the values `Validate` asks for |
| `TestLoadLightLeavesAnUnsetVariableEmpty` | A `semp.adminPassEnv` naming an unset variable loads light with the field empty; `UnsetSecret` names the key, the admin and image-pull Secrets still count as built from `*Env` material, and the full load refuses the file |
| `TestLoadLightKeepsTheFilesOwnReferenceMistakes` | Both keys of a secret set, or a `$NAME` reference, is still refused by the light load, naming `semp.adminPassEnv` |

---

## internal/cli

Command-tree wiring, global flags, confirm prompts, and end-to-end passes over the
sample env, plus command aliases, platform resolution, the generated command and
abbreviation references, shell completion, and the end-to-end behaviour of the
`cli` keys.

`echoRunner`, a test-only helper (`cli_test.go`) that installs `runner.Echo` via the
`App.NewRunner` seam (`internal/cli/context.go`), is how a test asserts the exact argv a
command would issue. Reach for `runRootWith(t, args, echoRunner)` (or the
`runStandalone`/`runCtr` wrappers built on it) for that.

`exportconfig_test.go` adds its own doubles for `broker perform export-config`/
`import-config`: `exportconfigTransportOutput` cans `opFake`'s (`cli_test.go`) output
hook to answer the three probes the CLI-over-exec channel makes (the login banner, which
carries the broker type; `show message-vpn *`; and the broker-generated teardown script)
without a live broker;
`writeExportconfigArtifact` and the `exportconfigNoVPNArtifact`/`exportconfigOneVPNArtifact`
fixtures stand in for a captured `show current-config` transcript; and
`exportconfigReadCounter` wraps `App.PromptIn` to prove a confirmation prompt was never
actually read, not merely that the command did not block.
281 tests across 15 files.

Because the platform is a flag rather than the first word of a command, the
invocations here name it explicitly (`--platform docker`) rather than relying on
detection: `env/sample.yaml` declares all three sections, so an invocation without it
would hit the ambiguity error instead of the behaviour under test. Detection itself is
covered in `platform_test.go`, against fixtures written for that purpose.

### cli_test.go

| Test | What it covers |
| --- | --- |
| `TestEnvFileLookup` | `-e`/`--env` as the CLI wires it: `env/` fallback, base dir shadowing, no extension inference, the `:: env file:` echo, and long/short flag parity |
| `TestEmit` | `emit` writes bytes to stdout unchanged |
| `TestWarnAndStep` | `warn` and `step` write `[warn]` / `    :: ` lines to stderr, by delegating to the shared module's `output` Sink rather than formatting the prefixes themselves |
| `TestAnnounceCommandsNamesResolvedBinaries` | The preamble that replaced the per-call `exec:` line: each program the env file names is resolved and printed once as `:: using <name>: <path>`, and a `cli` key that names a program other than the platform's own adds the clients' one info line `running <program> in place of <standard>`. k8s announces the cluster CLI and its notice; docker announces one line when `compose` is the runtime's own subcommand and two when `docker.compose: standalone` is configured; podman announces `podman.cli` and its notice; the standard program draws no notice; a name that resolves nowhere is skipped in silence, since a report must not invent a failure the first real execution already reports. Hermetic -- a stub binary is written into a temp dir put at the front of `PATH`, so the expected path is exact and no test host needs kubectl, docker or podman |
| `TestBinaryAnnouncementWiring` | The same through the real command tree, with the stub named `kubectl` so it is the schema default and no notice is drawn. A real run (`validate`) announces before it works; the render-only `broker generate` and `operator generate` announce nothing, since neither one ever runs a binary |
| `TestVerboseFlagTracesEveryCommand` | `-v` prints `:: exec: <path> <args>` per call, a run without it prints none, and pairing `-v` with the test-only echo seam still works rather than fighting it, since Echo already echoes every command |
| `TestTreeStructure` | A representative set of command paths exists in the one unified tree, covering a top-level leaf, a group's child, and each applicability class |
| `TestEveryRunnableCommandIsWired` | The wiring that replaced the two `PersistentPreRunE` hooks: every command with a `RunE` (bar `convert`, `examples`, `version`, `completion`) carries the shared pre-run. Missing it is invisible until that one command is run, so it is checked structurally |
| `TestGroupCommandsPrintHelpAndDoNothing` | The no-implicit-actions rule: a verb that owns objects (`check`, `smoke`, `prepare`, `deploy`, `config`, `start`, `stop`, `restart`, `status`, `logs`, `copy`, `generate`, `remove`, and `config`'s own `apply`/`delete`/`disable`) carries no work of its own, so running it bare prints its help on stderr, writes nothing to stdout and is a usage error (exit 2) -- proven with no `--env` at all, since a runnable leaf would instead fail resolving the missing default env file |
| `TestFlagsRegistered` | Per-command flags are registered where expected: `--restart`, `--no-prompt` and `--pod` on `broker deploy` (`--no-prompt` answers the docker/podman redeploy question); `--delete-data`/`--delete-namespace`/`--no-prompt` on `broker remove`; `--delete-crd`/`--no-prompt` on `operator remove`; `--days`/`--encrypt` on `broker perform gather-diagnostics`; `--pod`/`--no-prompt` on `broker perform assert-leader` (the silencer for the backup-host question); `--pod` on `broker cli`, `broker perform cli-script` and `broker perform shell-script`; `--pod` on `broker copy from`; `--pod`/`--dir` on `broker copy into`; `--all`/`--detail`/`--pod`/`--watch`/`--interval` on `broker status`; `--detail`/`--watch`/`--interval` on `operator status`; `--out`/`--no-prompt` on `examples`, `broker generate`, `operator generate` and `convert` -- every command whose output is an artifact you keep takes the same pair; `--apply`/`--remove`/`--no-prompt` on `broker configure server-certs` and `broker configure product-keys`, the two `configure` leaves with an outage on the other side of their removal (TLS down, and an unlicensed broker) and therefore the two that ask |
| `TestOpsGatherDiagnosticsRefusesDaysBelowOne` | `--days` 0 or -1 is a usage error naming the value on both platforms, before anything runs and before the diagnostics dir is created -- the broker's own refusal is invisible, since `cli -Apes` exits 0 over it |
| `TestHelpNoConfig` | `--help` short-circuits before config load, so no env file is needed |
| `TestGenerateWired` | `generate`'s leaves, none of which contact the cluster or the container engine: `broker generate` renders what `broker deploy` would apply on EITHER family (the CR's `apiVersion:` on kubernetes, `services:`/`[Unit]` on docker/podman), plus `broker generate` on both and `operator generate` on kubernetes. A plain `runRoot` with no echo seam is enough since nothing here executes |
| `TestCtrWiredDryRun` | Every container command safe to run against the HA sample drives clean over the echo seam, echoing the expected runtime/systemctl/mkdir command; the sample's podman is rootless, the default, so deploy echoes `systemctl --user daemon-reload`, docker deploy echoes `compose`, and the sessions echo `exec -i -t` |
| `TestCtrRoleGuards` | The HA guards under `broker perform`: redundancy-test rejects backup and monitor hosts, assert-leader refuses the monitor as an invalid operation (a backup host is asked instead -- see `TestAssertLeaderAsksBeforeActingFromABackup`), bad roles error, and standalone self-skips -- all before any poll or SEMP call |
| `TestCtrConfigDryRun` | Container config steps run clean on a standalone env; cert/product-key-gated steps self-skip. The cli-script row's file is written into the env's own `cli` folder first (`writeCLIScript`), the only place the command reads |
| `TestRemoveServerCertsOverTheCLI` | The direction that was a loud placeholder until `no ssl server-certificate` was confirmed. Three properties, each one a reason it was held back: `--no-prompt` runs the confirmed form; an interactive `n` changes nothing; and a run with no terminal and no `--no-prompt` keeps the certificate rather than failing. It asks at all because removing the certificate a broker is presenting takes TLS down immediately |
| `TestRemoveProductKeysOverTheCLI` | The last direction that was a placeholder. `--no-prompt` revokes every configured key; an interactive `n` issues nothing; and an env file with no `broker.productKeys` is refused rather than reported as done. It asks at all because revoking every key can leave the broker UNLICENSED -- an outage whose cause points nowhere near the command |
| `TestRemoveServerCertsRefusedOnASecretManagedDeployment` | With `kubernetes.secrets.tls.existing` set the operator mounts the certificate and would reconcile it straight back, so a CLI removal would report success over a broker that still presents it. The refusal names the Secret, the key to clear and the reconcile that would undo it -- "not supported here" would leave an operator with no next move. It must NOT tell the operator to delete that Secret by hand: it is not this env file's |
| `TestRemoveServerCertsRefusedUnderADerivedTLSSecret` | The same refusal with no `kubernetes.secrets.tls.existing`: `tls.cert`/`tls.certKey` alone now build `<kubernetes.name>-tls` and the CR mounts it, so the routing must read the resolved name -- the raw field would fall through to a CLI removal the operator reconciles straight back. The error names the derived Secret, the files to clear, and -- since clearing them ends this env file's ownership, so `broker remove` would not delete it -- the `kubectl delete secret` to run after the redeploy |
| `TestConfigureServerCertsRefusesASecretItDoesNotOwn` | The three-way routing. Keying the Secret branch on `ManagesTLSSecret` sent a bring-your-own deployment down the pod-exec CLI path, where it died on a generic "tls.cert and tls.certKey must both be set" -- pointing the operator at fields that, if they set them, would make this tool overwrite a cert-manager Secret. The named Secret is what selects the Secret route; whether we can rebuild it is `UpdateServerCertSecret`'s question, and its tailored refusal was unreachable until this |
| `TestCtrErrorPaths` | Container `config apply` failures are actionable: no TLS configured for server-cert, and a failed `broker perform semp-login-check`. product-keys is deliberately absent -- with nothing configured it SKIPS, like its domain-certs sibling |
| `TestCtrDiagnosticsDryRun` | Container `diagnostics` echoes its node-local gather/download sequence over the echo seam (isolated because it creates a diag dir) |
| `TestCtrRoleArgCount` | Role-taking commands reject a second positional argument |
| `TestCtrRoleHelp` | Role-taking commands expose `--help` without loading an env |
| `TestK8sWiredDryRun` | Every k8s command safe to run against the HA sample drives clean over the echo seam, with `+ kubectl` echoed on the acting paths and absent on the skip paths. cli-script is not here: the sample's `env/cli` does not exist, so its wiring lives in `TestCLICommand` and `TestScriptCommandsUploadFromTheScriptsDir` |
| `TestK8sStandaloneDryRun` | Redundancy-branching commands on a standalone env: the HA-only `broker perform assert-leader`/`broker perform redundancy-test` self-skip, while `broker deploy` runs clean |
| `TestDeployBrokerDoesNotApplyOperator` | `broker deploy` never installs the operator: it is cluster-scoped and shared, so one env file reaching for it would silently re-apply a controller other namespaces depend on |
| `TestDeployDoesNotAssertLeader` | The inverse of a property `deploy all` had. Asserting the config-sync leader overwrites the mate's router and message-VPN configuration with this node's, and a deploy has no business making that change unasked -- it is `broker perform assert-leader` now. The canned `show redundancy` is a Local Active primary, so a deploy that regressed into asserting would reach the assert and trip the check rather than stop at Leader's refusal |
| `TestDeployNeverLabelsNodes` | A deploy touches no node. It used to be true because `deploy all` deliberately left the interactive picker out; it is now true because nothing in the tool labels nodes at all. The terminal is made interactive on purpose here, since that is what the old bug looked like |
| `TestCheckDeployWarnsWhenOperatorAbsent` | `opK8sValidate`'s operator-install verdict: `validate` is read-only, so a cluster with no operator (an empty `get deployment --all-namespaces`) gets a `[warn] operator install` saying an install is required and naming `solace-util operator deploy`, rather than failing the check itself |
| `TestStartStopRestartBroker` | The day-2 `start`/`stop`/`broker restart` verbs on both platform families: Kubernetes scales the statefulset(s) via a kubectl echo, containers start/stop/restart the container in place via a docker echo |
| `TestCLICommand` | The two ways into the broker's CLI: `broker cli` opens an interactive session, `broker perform cli-script` uploads and runs a script (once one command distinguished by a retired `--input` flag). Two H2 regression subtests pin `--pod` steering EITHER onto the named pod: `cli-script --pod backup` must not fall back to the primary (the old bug, where `[role]` and `--pod` were two disconnected branches), and bare `--pod backup` opens the session against that pod. The script subtests run against a temp env holding the file in its `cli` folder |
| `TestResolveScriptPath` | The one rule behind both script commands, called directly for each verb: the operand is a bare file name in `broker.cliScriptsDir` and nothing else, and the file found is announced. Refused, each as a usage error naming the command: an empty name, every path shape (`./x`, `sub/x`, `../x`, an absolute path to the very file, `.\x`, `C:\x`), a name the folder lacks (naming it, and `errors.Is` `os.ErrNotExist`), a missing folder (said as such), `.`, `..` and a directory, a name `broker.ValidScriptName` refuses, a stat that fails for another reason, and an empty `broker.cliScriptsDir`. A file present only in the working directory is never found, with the folder set or unset |
| `TestScriptCommandsUploadFromTheScriptsDir` | Both script commands through cobra on a Kubernetes pod (including `--pod backup`) and a docker host, over the echo seam: the exact `cp` argv uploads the file from `broker.cliScriptsDir`, and the run follows on the right pod. The first end-to-end coverage `shell-script` has had on any platform |
| `TestScriptCommandsRefuseBeforeAnythingRuns` | Both script commands on Kubernetes and docker refuse, as exit 2 with empty stdout (nothing reached the runner): a path, `./name` and `.\name` of a file the folder holds, its absolute path, a name only the working directory holds (naming the folder it looked in), a name the folder lacks, an empty name, and on Kubernetes an unknown `--pod` |
| `TestStatusBrokerFlags` | How `--all` and `--detail` compose on `broker status`: they widen the report along independent axes (every broker in the cluster vs. this env file's one; the static description vs. the running inspection) rather than one replacing the other, on both kubernetes and a container platform |
| `TestRemoveBrokerLayerContract` | The retained-layer contract on `broker remove`: persistent data is kept by default, `--no-prompt` proceeds while still keeping it, `--delete-data` deletes it, and a non-interactive run keeps it. Losing data always takes an explicit `--delete-data`, whatever else is on the command line |
| `TestRemoveOperatorLayerContract` | Mirrors `TestRemoveBrokerLayerContract` for the operator's CRDs: kept by default, since deleting them cascades to every broker in the cluster, and deleted only when `--delete-crd` names them |
| `TestRemoveFlagsCompose` | `--delete-data` and `--no-prompt` answer DIFFERENT questions -- what to do with the data, and whether to ask about anything -- so they must combine, not conflict. A fully unattended removal that also drops the data needs both |
| `TestSecretsNeverEchoed` | `broker perform semp-login-check` over the echo seam shows stdin as a byte count and never the admin password |
| `TestConfirmLayerMatrix` | The whole removal-confirmation contract, which INVERTED with the tree. The `--delete-*` flag no longer answers the question, it RAISES it: without it the layer is kept and nothing is asked; with it, a terminal needs an exact `yes`, `--no-prompt` answers yes, no terminal without `--no-prompt` is an error naming the flag (`pass --no-prompt instead`), and end of input at a terminal is an error with "reading input: EOF" -- both before anything is deleted. Every cell, because the dangerous one is only dangerous in combination and a matrix with a hole in it is how the wrong cell ships |
| `TestConfirmDeleteShortcut` | The half that did NOT change: `--no-prompt` confirms the removal itself, the question every destructive command asks before it does anything |
| `TestConfirmNonTTY` | On the production path, with stdin a closed pipe (not a terminal): `confirmDelete` and `confirmLayer` (with `--delete-*` set) both fail at once with an error naming `--no-prompt`, with nothing read |
| `TestConfirmDowngradeNoPromptApprovesOnlyTheDowngrade` | The decided policy for `operator deploy`: `confirmDowngrade` with no terminal and no flag fails with the Gate error for "the operator downgrade" naming `--no-prompt`; `--no-prompt` approves it without asking; an interactive `yes` proceeds and `no` declines with no error. Beside it `confirmScope` ignores `--no-prompt`: with no terminal it is an error saying `--no-prompt does not answer it` and ending `name the namespaces to watch in kubernetes.operator.watchNamespaces in the env file instead`, the terminal's own `n` stands under `--no-prompt`, a `y` approves, and end of input is the same refusal with "reading input: EOF" |
| `TestDeployOperatorNoPromptApprovesOnlyTheDowngrade` | `--no-prompt` is a registered flag on `operator deploy` (it was an unknown flag), its usage says it approves a downgrade and never approves widening the watch to every namespace, and passing it is not refused as unknown |
| `TestErrorPaths` | Global rejections: unresolvable env file, an invalid role via `--pod` on both container and k8s leaves (`broker deploy`, `broker generate`, `broker logs`), and an unknown verb under a noun |
| `TestK8sGenSecretsWired` | The Secret manifests render through `broker generate`, on the standalone env rather than the HA sample whose `tls.cert`/`tls.certKey` point at cert files absent from a checkout |
| `TestGenNeverLeaksSecrets` | End-to-end: `broker generate` output on both container platforms omits the admin password, while `broker generate` carries it (it is what creates the secret) |
| `TestGenerateWritesTheArtifactItself` | The `-o` flag's whole reason for existing. `broker generate > x.yaml` is not portable: Windows PowerShell 5.1 re-encodes this tool's plain ASCII as UTF-16LE with a BOM and kubectl then rejects the file, blaming the YAML rather than the shell. The corruption happens after the process exits, so writing the file from inside is the only fix -- and the property that matters is byte-for-byte identity between what `-o` writes and what stdout carries, asserted alongside no-BOM and no-NUL |
| `TestGenerateToFileConfirmsAnOverwrite` | The artifact is a file you keep, so replacing one is confirmed like every other destructive step. A test run has no terminal, which is the non-interactive branch: it must keep the file and name the flag that would have proceeded |
| `TestGenerateNoPromptWithoutOutIsHarmless` | `--no-prompt` answers the overwrite question, and with no `-o` there is no file and no question. Accepted rather than refused -- a script passing it unconditionally is not making a mistake worth an exit 2, and nothing is silently skipped |
| `TestGenerateEmitsSecretsBeforeTheCR` | End to end through the command: the Namespace, then a Secret, then the CR. The ordering half of the generate consolidation on Kubernetes. Two commands used to print these and the operator applied them in the right order by hand; one command prints all three now, so the order is this tool's responsibility -- the Namespace before the namespaced objects, and a Secret before the CR that names it, or applying the stream to an empty cluster leaves the broker referencing something that does not exist yet |
| `TestOperatorGenerateIsTheWholeInstallStream` | `operator generate` emits namespace -> regcred -> bundle, and the ORDER is what is pinned rather than the contents: the Secret is namespaced and its namespace only exists inside the bundle, so a stream that put it first would not apply to an empty cluster. With no pull secret configured there is simply no Secret document -- a deployable stream, not an error |
| `TestContainerGenerateStopsOnARefusedArtifact` | A Config the module refuses at render makes the container render command return its problems on both engines |
| `TestConfigStepsDoNotLeakSecrets` | Drives each `config apply`/`config disable` step individually against a container fixture carrying every optional value (server cert/key, a domain CA, a product key) and asserts none prints the private key material to stdout -- `config` does not aggregate these steps into a re-runnable ordering, so each needs its own direct coverage |
| `TestConvertToStdout` | `convert` writes YAML to stdout and its warnings to stderr, so the artifact stays clean |
| `TestConvertToFile` | `-o` writes the file, a second run refuses to clobber it, and `--no-prompt` answers the overwrite question. The converted file carries the source's secrets verbatim, which is why replacing one is worth confirming |
| `TestConvertRoundTrip` | A converted file loads: `-e` against it drives a real command |
| `TestConvertErrorPaths` | Bad `--platform`, a missing source file, and a missing argument all fail loud |
| `TestVersionPrintsStampedValue` | `version` reports whatever the dev scripts' `-X` flag (or a test) set the package var to, verbatim -- the contract that aligns a release binary with its git tag |
| `TestVersionDefaultsToDev` | An unstamped build (plain `go build .` or `go test`) reports "dev" |
| `TestVersionIncludesToolchainAndPlatform` | Output carries `runtime.Version()` and GOOS/GOARCH, for support triage |
| `TestVersionRejectsArgs` | `version` takes no arguments |
| `TestBashEnvGivenToEnvFlag` | Pointing `-e` at a legacy bash file reports not-valid-YAML and names `solace-util convert` |
| `TestExecute` | `Execute()` builds the tree and runs `--help` without error |
| `TestK8sConfirmDeclined` | Every removal fails unattended: `broker remove`/`operator remove`, with and without their `--delete-*` flag, without `--no-prompt` return an error naming `--no-prompt` and make zero cluster calls, using the App.Interactive seam instead of ambient stdin |
| `TestK8sPromptsNameNamespaceAndContext` | Table-driven over `broker remove`, `operator remove` and `broker restart`, with `a.kubeContext` set directly (the same seam as `App.Interactive`): with no terminal the prompt is never written, so the Gate error names the target instead -- the namespace and the `(context "<name>")` clause, quoted since the value comes from kubectl rather than the env file -- except `operator remove`, which names the OPERATOR's own namespace (`k8s.OperatorNamespace`) instead of the broker's |
| `TestK8sPromptsOmitAnUnknownContext` | The other half: with `kubeContext` left empty, as an unresolved `announceKubeContext` lookup leaves it, `broker remove`'s Gate error still names the namespace but drops the context clause entirely rather than rendering an empty `(context )` |
| `TestK8sRestartRollsOrTargetsOnePod` | H2 regression guard: `opK8sRestart` must keep reading `app.pod` RAW rather than through `podRole`, whose empty-defaults-to-primary would silently turn "restart every pod" into "restart the primary pod alone" -- no `--pod` rolls monitor/backup/primary in order, `--pod backup` touches only that one pod |
| `TestK8sRestartConfirmGate` | a `broker restart` with no terminal and no `--no-prompt` (rolling, or one `--pod` role) bounces nothing and fails naming `--no-prompt`, and a bad `--pod` role is rejected before any prompt |
| `TestCtrRestartConfirmGate` | `opCtrRestartBroker`'s new `confirmDelete` gate, the container-side counterpart of `TestK8sRestartConfirmGate`: a run with no terminal bounces nothing and fails naming `--no-prompt`, and `--no-prompt` issues the restart, on both docker and podman -- `broker restart` used to run unconditionally on containers |
| `TestCtrConfirmDeclined` | a `broker remove` on docker with no terminal and without `--no-prompt` fails naming `--no-prompt` and issues zero runtime calls |
| `TestAPipeIsRefusedAndNeverRead` | The decided rule on the production path: stdin is a pipe already holding `y`, which is not a terminal, so `confirmAction` fails with the Gate error naming `--no-prompt`, writes no question, and leaves the pipe unread (the `y` is still in it afterwards). Replaces `TestPromptAsksWhenStdinIsNotATTY`, which pinned the opposite |
| `TestUnansweredPromptStillRefuses` | End of input AT a terminal: the question is asked, then the Gate error carries "reading input: EOF" and names `--no-prompt` -- not a quiet no and not exit 0. Also pins that a nil `*App` still yields a Prompter |
| `TestPromptSeamsBeatStdin` | an App carrying `Interactive`/`PromptIn` never touches `os.Stdin` (the App's Prompter is a terminal under the seam although `TestMain`'s stdin is not), which is what keeps the ~200 wiring tests independent of what the suite was launched from |
| `TestPromptKeepsBufferedAnswersForLaterQuestions` | A command asking TWO questions in one run (`broker remove --delete-data`) gets both answers: a pipe delivering `y\nyes\n` in one read must not lose the second to the first question's reader. Kept here although the `confirm` package has its own reader tests, because the one-Prompter-per-App memoisation is this package's |
| `TestCtrManagerConfirmWiring` | `ctrManager` wires `Manager.Confirm` to `confirmRedeploy`, which is the shared `Gate`: with no terminal and no `--no-prompt` it is `(false, an error naming --no-prompt)` that exits 1, `--no-prompt` approves without asking, and at a terminal `y` approves and `n` declines with no error |
| `TestCtrRedeployGate` | The redeploy rule through the CLI's own wiring, on docker and podman over a fake runner that reports the container running and stale: no terminal and no flag fails exit 1 naming `--no-prompt` and changes nothing (no `up`/`create`/`daemon-reload`, no unit written, and none of the host preparation -- mkdir, chmod, chown, unshare, enable-linger, registry login -- run); `--no-prompt` applies without asking; a terminal `n` changes nothing and is not an error; a terminal `y` applies; `--restart` applies without a terminal |
| `TestCtrManagerReadsTheRestartFlag` | `ctrManager` hands `--restart` to the Manager as `RestartApproved`, which is what pre-approves a redeploy |
| `TestCtrDeployEchoesTheProjectDirectory` | A docker deploy over Echo shows `compose -f - --project-directory <the env file's directory> up -d`, asks nothing and leaks no password |
| `TestDeployNoPromptIsRegisteredOnEveryPlatform` | `--no-prompt` is a `broker deploy` flag on every platform -- its usage is not scoped to one, and Kubernetes accepts it as docker and podman do (it answers the redeploy question there and the restart for a renewed certificate on Kubernetes) |
| `TestAssertLeaderNoPromptIsAcceptedAndIgnoredOnKubernetes` | `broker perform assert-leader --no-prompt` is accepted on Kubernetes, which asks nothing there, and does exactly what the command does without it |
| `TestK8sLoginOutcomes` | a transport failure propagates as an error and a canned 200 OK response returns nil, the two real SEMP outcomes runner.Echo's fixed (nil,nil) can never produce; without `semp.adminPass` the password is read back from the admin Secret the broker uses (`kubernetes.secrets.credentials.existing`) and reaches curl on stdin, never argv, and a failed read never reaches curl |
| `TestCtrLoginOutcomes` | same as TestK8sLoginOutcomes for the container login path |
| `TestOpK8sDeployAborts` | `opK8sDeploy`'s error-return arms (CreateNamespace, CreateSecrets, DeployBroker), each failed in its own sub-test with no later step's command issued afterward. Two arms the `deploy all` version had are gone: no Check step, since a deploy runs the per-operation preflight rather than the whole validate report, and no operator-apply step, since the operator has its own noun |
| `TestK8sDeployRestartsForARenewedCertificate` | A renewed certificate changes only the TLS Secret, which a running pod does not re-read and the operator does not roll out, so a Kubernetes deploy takes the container deploy's consent. The live Secret's digest decides whether anything changed and the primary pod whether anything runs: renewed and running restarts all three pods in `RestartOrder` (monitor first) on `--restart`, `--no-prompt` or a yes, and not on a no or with no terminal and no flag; nothing running, or an unchanged digest, restarts nothing even under `--restart` |
| `TestConfigureServerCertsHotSwapsWithoutARestart` | On Kubernetes the TLS Secret is rewritten FIRST -- what a pod mounts when it next starts -- and then the certificate is loaded over the CLI into all three pods, which is what the running broker serves; no pod is deleted and nothing is rolled out |
| `TestOpK8sRemoveAborts` | `opK8sRemoveBroker`'s two error-return arms (DeleteBroker, DeleteSecrets): a failed broker- or secrets-deletion stops before the namespace is even inspected (run under both namespace flags, so the gate would otherwise reach the listing). The failure is injected on the n-th REAL delete and only real deletes are counted -- the removal's up-front `auth can-i delete` probes delete nothing. That question is only meaningful once everything this env file owns is gone -- getting it wrong would offer to cascade-delete a namespace still holding a broker whose deletion had failed |
| `TestRemoveBrokerKeepsTheNamespaceWhileItsPVCsRemain` | The command-level half of `TestRetainedPVCsKeepTheNamespace`: `broker remove --no-prompt --delete-namespace` without `--delete-data`, with the namespace listing (`nsgate.Read`'s two calls) returning a kept PVC, which carries no ownerReference to the broker, issues no `delete namespace` and no PVC delete, and the report names the PVC. Both flags answer every question, so the listing is the only thing standing between kept data and a cascade. The empty-listing arm DOES delete the namespace, which proves the assertion can fail |
| `TestDeployRefusesAnOperatorPasswordOverKeptData` | The deploy guard runs FIRST: with no admin Secret named and an earlier broker's data PVC present, `broker deploy` is refused naming the PVC and nothing is applied |
| `TestRemoveBrokerSaysWhereAnOperatorPasswordLives` | With no admin Secret named, `broker remove` warns that the password is only in `<kubernetes.name>-pubsubplus-admin-creds`, with the configured cluster command to print it and `semp.adminPass` as where to put it; when the live CR still names an admin Secret the env file dropped, the warning names that Secret and how to keep using it instead; with a Secret this tool built there is no warning |
| `TestOpCtrVerifyRedundancyRunsCoordinated` | When this host is the primary, `opCtrVerifyRedundancy` actually calls `RedundancyCoordinated` instead of only ever hitting the skip/reject arms `TestCtrRoleGuards` already covers -- driven over a fake Runner seeded with an active-but-unhealthy `show redundancy` transcript so the health check fails immediately, before any poll loop or mate SEMP call |
| `TestAssertLeaderAsksBeforeActingFromABackup` | The docker/podman question, on both platforms through `runLeader`. On a backup host that holds activity: `y` asserts, `n` declines silently, no answer is an error naming `--no-prompt`, and `--no-prompt` asserts without reading stdin (the warning still prints). A standby backup fails WITHOUT a question; `--pod primary` on a host that looks like the backup still asks, as does `--pod backup` on the primary host. Every case reads `show redundancy` exactly once |
| `TestAssertLeaderPrimaryAndMonitorNeverAsk` | On both container platforms: the primary asserts without reading stdin; a standby primary fails (exit 1) with the revert-activity remedy and the transcript on stdout; the monitor host, and `--pod monitor` on the backup host, are an invalid operation with zero runner calls; an unrecognised host names `broker perform assert-leader --pod ...` as the way out |
| `TestAssertLeaderStandaloneSkipsBeforeAnyPrompt` | Standalone is decided before `--pod` is parsed: `--pod backup` and `--pod bogus` both just skip, with no runner call and no prompt read |
| `TestAssertLeaderOnKubernetesTouchesOnlyThePrimaryPod` | On Kubernetes, asserting or refusing, every call names the primary pod -- never the backup or monitor pod, never a revert-activity or SEMP call -- `show redundancy` is read once, and nothing reads the prompt |
| `TestContainerRoleDetectsFromHostname` | `containerRole` (how `broker deploy` and `broker generate` resolve which node THIS host is) over the injected `App.Hostname` seam. An omitted `--pod` in HA is detected from the hostname against `redundancy.*` and announced on stderr; an explicit `--pod` still wins; an unrecognised hostname fails loud naming `primary\|backup\|monitor` as the way out (closing the old silent-second-primary bug, since `config.ParseRole("")` alone always returned Primary); standalone keeps defaulting to primary with no detection announced; the way-out hint names the command that was run (`broker perform assert-leader --pod ...`, not `broker deploy`). An explicit `--pod` is also CHECKED against what the host looks like: disagreement WARNS and proceeds (never prompts -- a three-host scripted deploy must not stall), agreement and an undetectable host both stay silent, since undetectable is the very case `--pod` exists for |
| `TestStandaloneRouternameFallsBackToTheHost` | The load-time fill (`App.fillStandaloneNodeName`) end to end: a standalone container env file naming no routername renders an artifact whose `hostname` AND `routername` are the HOST's name, announced on stderr. Through the real command, because the point of filling at load is that every reader agrees -- the artifact here, the check report and the DNS check elsewhere, all off one value |
| `TestConfiguredRouternameSurvivesTheFallback` | The other half: a configured routername is never overwritten by the host's name |
| `TestK8sSmokeRedundancyUnhealthy` | `broker perform redundancy-test` fails on its first check rather than polling: over the echo seam, `runner.Echo`'s empty `show redundancy` output makes `primaryRedundancyUp` false, so `opK8sVerifyRedundancy` returns the redundancy-unhealthy error before any SEMP login |
| `TestK8sConfigDeleteDomainCertsConfigured` | With one explicitly-named CA configured (`domainCerts.files`, now a full host path), `broker configure domain-certs --remove` issues a kubectl exec instead of self-skipping -- every other test's `files` map is empty, so `domainCANames`'s conversion was correct only by vacuity until this one configures a CA |
| `TestK8sConfigDeleteDomainCertsFromDirs` | The gap the test above alone would miss: `--remove` now resolves `domainCerts.dirs` too (`config.ResolveDomainCerts`), sharing the resolver with the apply direction, so a directory-derived CA is not silently left on the broker the way it would be if `--remove` read only `.files` |
| `TestConvertParseError` | a malformed legacy env file (unterminated array assignment) surfaces the parser's own error through the CLI |
| `TestConvertWriteError` | an -o path whose parent directory is absent fails with a wrapped write error naming the path |
| `TestK8sGenSecretsMissingCertFile` | A `tls.cert`/`tls.certKey` pair (which makes this tool build the TLS Secret) with an unreadable `tls.cert` fails loud naming the read failure through `broker generate`, instead of only being caught at real deploy time |
| `TestRemoveDomainCertsOverTheCLI` | `domain-certs --remove` now confirms like its `server-certs`/`product-keys` siblings: `--no-prompt` runs the removal, an interactive `n` issues nothing, no terminal and no `--no-prompt` keeps the certificates, and `--apply` (the enable direction) still runs unconfirmed |
| `TestDisableDefaultVPNConfirmGate` | `default-vpn`'s newly confirmed disable direction: it stops every client connection using the VPN, so it takes the same four-way gate (`--no-prompt` shuts it down, decline changes nothing, no terminal keeps it up, `--enable` runs unconfirmed) |
| `TestDisableDefaultUsersConfirmGate` | `default-users`' matching disable gate. `DisableDefaultUsers` reads the broker's VPN list before it can build the disable script, so the echo seam's canned empty reply means the script itself never runs either way -- the property distinguishing a confirmed run from a declined one is the upload-and-run of the `show-vpn` probe, which only a confirmed (or `--enable`) run reaches |
| `TestMousetrapIsDisabled` | Cobra's Windows double-click guard stays off. Behaviourally it must: the hook prints "this is a command line application" and DECLINES to run when it decides the binary came from Explorer, which is not a failure mode a tool driven from terminals, scripts and CI should have. It is also the largest single cost in this package's suite -- the check walks the OS process table on every `Execute`, measured at 37% of the whole run, 10.6s of 13.8s, against 1.8s for the commands under test. Nothing else would notice it returning: every test would still pass, only slower |
| `TestFullEnvIsOnExactlyTheCommandsThatReadTheWholeFile` | Walking the tree, exactly the seven commands that read the whole env file -- `validate`, `deploy` and `generate` on `broker` and `operator`, and the top-level `validate` -- carry `fullEnvAnnotation` |
| `TestNeedsFullEnvTreatsNoCommandAsTheFullCheck` | `needsFullEnv(nil)` is true, the stricter check; it is true for a tagged command and false for a light one |
| `TestUnderBrokerIsTheBrokerGroup` | `underBroker` is true for `broker` and anything under it at any depth, false for nil, the operator commands and the top-level `validate` |
| `TestLightCommandRunsFromAMinimalEnvFile` | `broker status` runs on kubernetes and docker from a minimal env file that `config.Load` would refuse for `image.name` |
| `TestRemoveFromAMinimalEnvFileDeletesOnlyWhatItBuilt` | `broker remove` from a minimal kubernetes file deletes the CR and only the Secret this tool builds under its derived name (`dev-broker-admin`); the Secrets the file only names (`secrets.tls.existing`, `secrets.imagePull.existing`) are never deleted, and `can-i delete` is asked only for the CR and Secrets |
| `TestRemoveWithNoNamespaceIsRefusedBeforeAnyPrompt` | With no `kubernetes.namespace`, `broker remove` is refused naming it before the prompt is read, and nothing runs |
| `TestExtraHostsOnKubernetesIsRefusedOnALightCommand` | `broker status` refuses `extraHosts` in a kubernetes file -- the light check refuses what cannot be applied too -- and nothing runs |
| `TestHostNameOutsideTheNodeNameRuleFailsOnlyTheFullCheck` | With an upper-case host name and no `redundancy.primary.name`, `broker generate` fails naming `redundancy.primary.name` without showing the host name, while `broker status` proceeds |

### aliases_test.go

Command abbreviations (`internal/cli/aliases.go`): an [abbrev](https://github.com/hafio/go-deploy-utility/tree/main/abbrev) set
keyed by a command's NAME, applied by a tree walk, panicking at construction on a
sibling collision. What these tests protect is not the individual words but the two
properties that make them safe to hand out -- an alias resolves to exactly the command
its long form does, and no alias can ever be ambiguous with a sibling -- plus the
deliberate absences (`start`/`stop` get none, and no verb that owns objects gets a
bare-alias shortcut to acting). The charset and shorter-than rules are the set's own
and are covered in the shared module's `abbrev` package.

| Test | What it covers |
| --- | --- |
| `TestAliasesResolveToTheCanonicalCommand` | Pins equivalence by resolution rather than by running anything: cobra's own `Find` -- what dispatch itself uses -- resolves both an alias path (e.g. `rm br`) and its canonical form (`broker remove`) to the same `*cobra.Command`. Covers every verb/noun alias plus the standalone ones (`diag`, `cv`, `ver`, `sh`) |
| `TestAliasesDoNotCollide` | Walks the real tree and proves no two siblings answer to the same word (name or alias). `applyAliases` already panics on a collision at construction, so this is the second line of defence -- the one that would also catch a collision introduced by a command's own hand-written `Aliases` rather than by the table |
| `TestEveryAliasEntryIsLive` | Catches the quiet failure mode of a name-keyed table: every canonical name in `commandAbbrev` must be a command actually present in the tree, so a renamed command's alias cannot silently stop applying while the set still claims to provide it |
| `TestNounGroupsRunNothing` | The safety property behind offering short forms at all, inverted with the tree. It used to be the VERB that had to run nothing, because `rm` was reachable at the top level; the tree is noun-first now, so `rm` only exists under a noun and the NOUN is what must be inert. `broker`, `operator`, `broker copy`, `broker configure` and `broker perform` all carry subcommands and no `RunE`, so `br` and `op` act on nothing. A `RunE` added to one later fails here |
| `TestGroupsRejectAnUnknownVerb` | Why a group is runnable at all. Cobra answers a NON-runnable command by printing help and exiting 0 whatever arguments it got, so `broker remvoe` would report success having done nothing and a script would never notice. The mistyped word is the VERB now the tree is noun-first. Bare still prints help and succeeds; an unknown verb fails loudly |
| `TestStartStopHaveNoAlias` | Pins the one deliberate omission: `start` and `stop` get no two-letter form at all, in the set and on the actual tree commands, because any short spelling would be ambiguous with the other (and with `status`) at the exact place where guessing wrong costs an outage. Both must be DECLARED with no short form and with a note saying why -- an omission and a decision read the same otherwise, and the note is what a later reader finds when they wonder |

### cliprogram_test.go

The `cli` keys and the flags that went with them -- flag parsing, `config.Load`, `Validate`
and the executors -- driven through the real command tree.

| Test | What it covers |
| --- | --- |
| `TestAllowCommandIsGone` | No command in the tree registers `--allow-command`, and passing it is a usage error (exit 2) on a command that executes, on one that only renders and on `convert` alike: a `cli` key names any program, so there is nothing left to approve |
| `TestEscalationIsRefusedEndToEnd` | An env file naming `sudo` as `kubernetes.cli` is refused by `status`, `validate` and `remove --no-prompt`, whatever else is on the command line |
| `TestSmuggledSubcommandIsRefused` | A `kubernetes.cli` carrying a subcommand (`kubectl delete`, `kubectl delete ns prod`) or a literal `--` is refused: `cli` is one token, and this tool appends its own subcommand |
| `TestGenPathNeverExecutes` | Backs the trust-model promise that rendering an untrusted env file is safe: `broker generate` issues no external command at all |
| `TestAnnounceKubeContext` | The context every kubectl call lands in is read through the client's `Pin` and named before any prompt: a configured `kubernetes.context` is named without running anything, otherwise `config current-context` is read from a stub `kubectl` on `PATH`, and a non-Kubernetes platform names nothing |
| `TestClusterCLILine` | The cluster command shown in a warning is the program, then the kubeconfig file (a backslash read as `/`) and context the env file names, `kubectl` by default |
| `TestDeleteNamespaceIsAKubernetesFlagOfBrokerRemove` | `--delete-namespace` is registered on `broker remove` and on no other command, and on docker and podman is a usage error naming the flag |
| `TestConfirmHelpersNameTheirWayOut` | Every confirmation helper `--no-prompt` answers fails without a terminal with an error ending `pass --no-prompt instead`, and `--no-prompt` approves it; `confirmLayer` asks nothing without its own `--delete-*` flag |

### platform_test.go

Platform resolution and the one-tree consequences of it. This is where the CLI's
central decision is pinned: the platform is inferred from the env file (or `--platform`)
rather than typed as the first word of a command, so what it resolves to, and what happens
when a command does not apply to it, are the behaviours most worth holding still.

Fixtures: `writePlatformEnv(t, platforms...)` writes a minimal but VALID env declaring
exactly the given sections (the kubernetes and container schemas need different
mandatory fields, so it emits both shapes); `runPlatform` runs `broker status` over
the echo seam, the cheapest command that still goes all the way through resolution
and config loading.
The prompt branches are driven through `App.Interactive`/`App.PromptIn`, the same seams
the destructive-confirmation tests use.

| Test | What it covers |
| --- | --- |
| `TestResolvesSinglePlatformSilently` | The everyday case on all three platforms: one declared section is used with nothing said on the command line, proven by which binary the echo seam names |
| `TestNoPlatformSectionIsRefused` | The marker requirement. A container env file needs no `docker:` keys at all -- they all default -- so without the section it would be indistinguishable from a kubernetes one; the error names all three sections |
| `TestMultiPlatformNonInteractiveIsRefused` | With no terminal to ask, guessing is the one thing that must not happen: the error names the declared platforms and points at `--platform` |
| `TestMultiPlatformPromptSelects` | The interactive branch: a numbered answer selects that platform |
| `TestMultiPlatformPromptRejectsBadAnswer` | Empty, out-of-range, zero, and a platform name typed instead of a number all stop the run rather than falling through to a default |
| `TestPlatformFlagSilencesThePrompt` | `--platform` is what makes an ambiguous file usable from a script |
| `TestPlatformFlagAcceptsAbbreviations` | `kube`/`dk`/`pm` survive the whole resolution path, not just the parser |
| `TestPlatformFlagRejectsUndeclaredSection` | Naming a platform the file does not describe is refused, naming both what was asked for and what the file declares -- the alternative is deploying from defaults nobody wrote down |
| `TestPlatformFlagRejectsUnknownValue` | Keeps `k8s` and `k8` out, along with other near-misses (`swarm`) |
| `TestUnsupportedCommandFailsLoud` | The other half of the one-tree decision: since the tree shows every command everywhere, the refusal is what tells an operator a command does not apply -- and it names where it does apply, so the message is not a dead end. Covers both directions (kubernetes-only commands on docker, container-only on kubernetes) |
| `TestScopedFlagFailsLoud` | `--pod` and `--previous` are refused where they mean nothing rather than accepted and ignored -- a `--previous` that did nothing would read as "no earlier run" -- and so is `--pod` on Kubernetes `assert-leader`, which always acts on the primary pod. (`--no-prompt` there is accepted and ignored: `TestAssertLeaderNoPromptIsAcceptedAndIgnoredOnKubernetes`.) `--restart` left the table when it came to mean something on Kubernetes too (`TestK8sDeployRestartsForARenewedCertificate`) |
| `TestUnusableRoleFailsLoud` | A role that was TYPED must never be silently dropped. No command takes a `[role]` positional any more, so every case is the one migration error (`noRolePositional`), on both platforms -- `broker logs backup`, `broker cli backup`, `broker shell monitor`, `broker status backup`, `broker restart backup`, `broker deploy backup`. The two refusal kinds collapsed into one when `rejectRole` went with the positional; the platform half of the guard is now `--pod` being scoped per command, which `TestScopedFlagFailsLoud` covers |
| `TestRolePositionalTeachesPodFlag` | The likelier half of the H2 migration: an operator on KUBERNETES typing the OLD documented spelling (`shell backup`, `broker logs monitor`, `cli primary`, `broker status backup`, `broker restart backup`, `broker perform semp-login-check backup`) gets an error naming both `--pod` and the role typed, rather than cobra's bare "unknown command" hiding the fact that it merely moved. A `shell typo` subtest pins the other side: a word that is not a role keeps cobra's own wording and never offers the `--pod` hint, since a typo is not a migration |
| `TestPlatformIsAnnouncedInThePreamble` | The platform is inferred rather than typed by the operator, so it is stated in the preamble -- otherwise the one fact the operator does not type themselves would also be the one they cannot see |
| `TestCompletionNeverReadsTheEnvFile` | The invariant that decided where the pre-run hook lives. Cobra runs the NEAREST ancestor's `PersistentPreRunE` and `__complete` is root's own child, so a hook on root would parse an untrusted env file on every TAB press; keeping it per-command prevents that, proven by completing with an env file that does not exist |
| `TestPlatformFlagIsOnRoot` | `--platform` is a root persistent flag inherited by every command including `convert`, which is what lets one word mean one thing across the whole CLI |
| `TestScopedCommandsSaySoInHelp` | The tree is one static shape, so help text is the only place to learn a command does not apply before running it; a command that applies everywhere carries no scope tail |
| `TestPlatformOpsCoversEveryPlatform` | The builder pinned against `Platforms()`. Every other consumer of an ops map already walks `Platforms()`, so `platformOps` is the one place a fourth platform would be dropped silently: with both halves non-nil it would still return three entries, `supported()` would omit the new name, `onlyOn` would tag the command for three platforms, and the new one would refuse every command that has a perfectly good implementation -- and the refusal would look deliberate |
| `TestLogOptionsBuildsOneSetForBothPlatforms` | The shared log-flag builder. The platforms must not disagree about what a flag means, which is why the `kube.LogOptions` are produced once rather than assembled per platform: no flags is the zero options, `--since` is canonicalised (`90m` becomes `1h30m0s`), an unparseable one is refused, and `--previous` is not in the shared set |
| `TestPlatformAnnotationsMatchDispatch` | Every applicability annotation in the tree parses, so a malformed one cannot silently widen or empty a command's platform set |

### commanddoc_test.go

| Test | What it covers |
| --- | --- |
| `TestCommandDocs` | Renders the command reference from the live tree and fails while `docs/commands.md` is stale -- the drift gate for every command path, positional, flag, `Short`/`Long` string, alias, and platform/render-only annotation. This file is also the generator: `-update` rewrites the doc |
| `TestEveryDocCarriesTheSupportNotice` | Every doc -- the README and every file under `docs/`, generated or not -- opens with its title and then the support notice exactly as `supportNotice` (built by the shared `notice` package) renders it (not a supported Solace product; supported only by Solace Professional Services). The three generated docs get it from their generators, `internal/broker`'s import.md one from a copy this test keeps honest. Skipped under `-update`, since regen rewrites import.md after this package runs |
| `TestParityDocMatchesTheSharedBody` | `docs/parity.md` carries the canonical parity body from the shared module's `paritydoc` package unchanged, below this tool's own support notice. `paritydoc.Check` names the first line where the copy drifted |

### abbrevdoc_test.go

The abbreviation glossary. The short forms the tool accepts come from four places that
never meet at run time -- the command set, the role set, the platform set and pflag's
shorthands -- so a hand-written glossary would go stale at whichever of them changed
first. This renders it from all four. The `-update` flag is `commanddoc_test.go`'s, so
one `regen` rewrites both goldens.

| Test | What it covers |
| --- | --- |
| `TestAbbreviationDocs` | Renders `docs/abbreviation.md` from the three abbrev sets plus the live tree's flag shorthands, and fails while the committed file is stale. Also the generator: `-update` rewrites the doc. It renders the verbs that have NO entry too, so a new command shows up as unabbreviated-and-unexplained rather than silently absent |
| `TestFlagShorthandsAreConsistent` | The one rule `abbrev` cannot enforce, because pflag owns shorthand registration: pflag rejects a duplicate within one flag set, but nothing stops `-o` meaning `--out` on one command and `--output` on another. A letter that means two things is the failure the whole scheme exists to avoid, so it is checked across the whole tree |

### completion_test.go

Shell completion end to end. The value tests drive cobra's hidden `__complete`
endpoint through the real tree -- the same request a loaded completion script makes
on every TAB press -- via the `runComplete` helper, which cannot reuse `runRoot`
because that discards cobra's own writer. `runCompleteVia` is the same helper through
a named request, for the `__completeNoDesc` alias the default scripts call. Nothing here loads an env file: the
per-command `PreRunE` never runs for `__complete`, which is what keeps a TAB press
from parsing config or executing anything. (`TestCompletionNeverReadsTheEnvFile` in
`platform_test.go` pins that invariant directly, by completing against an env file
that does not exist.)

Three tests go the other way and inspect the emitted SCRIPT rather than the completer.
`bashInitFallback` and `bashFiledirFallback` are appended after cobra's bash script
because cobra calls the `bash-completion` package in two places that a host without
that package cannot satisfy -- its own "minimal" fallback init, and the `_filedir -d`
behind the directory directive. Two of the three drive real `bash` to prove the
replacements agree with the shell; they are the only tests here that shell out, gated
on `exec.LookPath("bash")` rather than on GOOS so a Windows runner carrying Git Bash
still runs them.

| Test | What it covers |
| --- | --- |
| `TestCompletionScriptsGenerate` | Each of bash/zsh/fish/powershell emits its own script, matched on the line that actually binds the completer to `solace-util`, so a script that generated but wired up nothing still fails |
| `TestCompletionDescriptionsAreOptIn` | Every shell's script lists bare names by default: it requests `__completeNoDesc`, and requests `__complete` only with `--descriptions`. Then drives that default request through `runCompleteVia` to prove it answers with names alone -- `broker` is offered and no candidate carries a tab-separated description |
| `TestBashScriptDoesNotNeedBashCompletion` | The bash script completes on a host without the `bash-completion` package, which cobra's script needs in two places: its fallback init is only a call to `_get_comp_words_by_ref`, and the directory directive is answered with `_filedir -d`. Asserts the init positionally -- the LAST `__solace-util_init_completion` in the file is the one bash keeps, and that definition must need nothing from the package, so emitting our text first (where cobra's copy would override it) fails. `_filedir` is asserted to exist AND to sit behind a `declare -F` guard, since that name belongs to the package and a host that has it must keep its own. Also that the other three scripts are untouched |
| `TestBashInitFallbackRejoinsSplitWords` | The replacement fills `cur`/`prev`/`words`/`cword` and rejoins what readline split on `=` and `:` -- the reason cobra passes `-n =:`, since `--platform=docker` reaches the completer as three words and leaving them split completes `--platform docker` while offering nothing for `--platform=d`. Drives real `bash`, because the emitted text says nothing about whether the shell agrees; calls the function directly, so the result turns on neither the host having `bash-completion` nor a built `solace-util` being on PATH for the `__complete` round trip. Both bash tests go through `driveBash`, which feeds the script on STDIN rather than as a `-c` argument: as one argv element Go quotes it by MSVCRT rules while Git Bash re-parses by MSYS rules, and the Windows runner then sees an unterminated quote in a script that is valid |
| `TestBashFiledirFallbackCompletesDirsOnly` | The `_filedir` stand-in answers `-d` with the directories and not the files beside them, which is all `--base-dir` and `broker copy into --dir` ask for. The fixture carries a directory whose name holds a space -- what an unquoted `$(compgen -d)` splits in half, and why the fallback reads with `readarray` -- and two files, which are what `-d` has to exclude. Drives real `bash` in a `t.TempDir()`, dropping `compopt`'s output since it refuses outside a live completion |
| `TestCompletionNeedsAShell` | An unsupported shell, or none at all, fails loud with nothing on stdout -- the reason the parent carries a `RunE`, since cobra answers a non-runnable command by printing help to stdout and exiting 0, which would put help text into `solace-util completion tcsh > solace-util.ps1` and call it a success |
| `TestCompletionHelpStillWorks` | `--help` short-circuits ahead of that `RunE`, so asking how to use the command is not itself an error |
| `TestEnvFlagCompletesEnvFiles` | `-e` is completed from the two directories `config.ResolveEnvPath` searches, by bare name: base dir first, the shadowed `env/` copy of the same name offered once, and a non-YAML file not suggested |
| `TestEnvFlagPrefixFilters` | A partial name narrows the suggestions instead of returning every env file |
| `TestEnvFlagWithPathDefersToShell` | A value carrying a directory resolves verbatim, so completion returns the default directive and hands back to the shell rather than offering bare names that would resolve elsewhere |
| `TestPodFlagCompletesRoles` | The role completer, now the only one: `--pod` offers `primary`/`backup`/`monitor` and not filenames, table-driven over every command that takes it -- `copy from`/`copy into` (which always did), plus the six the flag moved onto: `cli`, `shell`, `broker logs`, `broker perform semp-login-check`, `broker status`, `broker restart`. `TestRoleArgsComplete` is gone with the positional it completed: one flag, one completer, registered next to where the flag is declared |
| `TestPlatformFlagCompletes` | The root `--platform` flag, and `convert` inheriting the same one, offer exactly the three canonical platform names. The empty detect value is left out (omitting the flag is how you ask for it); so are `kube`/`dk`/`pm` -- the abbreviations save typing something you already know, which is what a completion does anyway, and offering both would put two names for one platform in front of the user -- and so are `k8s` and `k8` |
| `TestDirFlagCompletesDirectories` | `--dir` asks the shell to filter to directories |
| `TestNoArgsLeafOffersNoFiles` | A command built by `leaf` offers nothing, stopping cobra's filename fallback across the tree. The file-path commands (`broker copy from`/`into`, `convert`) are excluded, since a path is exactly what they take; `cli-script`/`shell-script` take a name and have their own test (`TestScriptCommandsOfferNoFiles`) |
| `TestScriptCommandsOfferNoFiles` | `broker perform cli-script` and `shell-script` offer nothing and the no-file directive: their operand is a name in `broker.cliScriptsDir`, which completion cannot read, and the shell's working-directory listing would coach the refused form |
| `TestFlagCompletionsRegistered` | The drift gate: every flag that should have a completion function still has one (`--interval` on both status commands among them), since a renamed flag silently reverts to filename completion at a TAB press and no other test would notice |
| `TestCompletionHelpKeepsTheLoadingInstructions` | The one thing this command exists to tell you, which has gone missing before: a completion script is useless without the line that loads it, and that line differs per shell in a way nobody remembers. Pins that each shell shows BOTH the current-shell one-liner and the permanent form, that each actually shows a command rather than just promising one (the powershell help said "source it from your profile" for a while without giving the line), and that the parent lists the permanent form for all four so one help screen is enough. No other completion test would notice: they drive the generator and check the SCRIPT, which is unaffected by the help around it |

### examples_test.go

`examples` is the one command that must work before an env file exists, so these run it
with no `--env` at all (and once with a deliberately missing one). It writes files, so the
`--out` cases all target `t.TempDir()`.

| Test | What it covers |
| --- | --- |
| `TestExamplesBareEmitsTheFullSchema` | With no `--platform`, the complete annotated schema goes to STDOUT. There is no name list to print any more -- the templates are selected by `--platform`, which completion already enumerates, so a listing would be a second vocabulary for the same three words |
| `TestExamplesEmitsToStdout` | The default sink for each name, emitting the package's own bytes and nothing else -- the artifact is this command's only stdout, exactly like `generate` |
| `TestExamplesAcceptsAPlatformAbbreviation` | The CLI-wide rule that an abbreviation works wherever the word does. It is the same `--platform` every other command reads, but it resolves differently here and that is the point: everywhere else it must name a section the env file declares, while `examples` has no env file to check against and expands the word with `config.ParsePlatform` alone |
| `TestExamplesWritesOutFile` | The `--out` branch: the file lands on disk and the confirmation goes to stderr, so stdout stays empty and pipe-safe |
| `TestExamplesRefusesToOverwrite` | The destructive-path guard: an existing `--out` path is CONFIRMED rather than requiring a second flag. `--force` is gone -- the question is asked the way every other destructive question in this tree is, `--no-prompt` is the one silencer, and a run with no terminal keeps the file. It also asserts `--force` is now an UNKNOWN flag rather than a silent no-op |
| `TestOutRefusesWhatCannotBeWritten` | `--out` over a symbolic link (even under `--no-prompt`, and the link's target is left alone) or a directory is refused with the reason before anything is asked; into a missing directory it fails saying so and creates none |
| `TestExamplesRejectsAnUnknownPlatform` | The error boundary: an unknown word is refused naming every alternative and nothing is written. `k8s` is the interesting value -- the spelling people reach for, deliberately accepted nowhere, so the refusal has to list what is |
| `TestExamplesNeedsNoEnvFile` | Why this command is a bare cobra literal rather than a `leaf`: it emits an env file, so it must work before one exists. A `wireExec` added here later fails this instead of failing a first-time user |

### exportconfig_test.go

Fixtures and doubles for `broker perform export-config`/`import-config`
(`exportconfig.go`, plus the wiring in `commands.go`/`flags.go`/`ops_k8s.go`/
`ops_container.go`). Both commands talk to the broker over the CLI-over-exec channel
(`broker.Ops`, `internal/broker/importops.go`): upload a script, run `cli -Apes`, read
stdout. `exportconfigTransportOutput` cans `opFake`'s (`cli_test.go`) output hook to
answer the three probes that channel makes -- the CLI login banner (target broker type,
read by `bannerType`), `show message-vpn *` (target's VPN list), and the broker-generated
teardown script -- so
`ImportPlan`/`ImportApply` run against real business logic with no live broker; anything
uncanned falls through to `(nil, nil)`, the same empty answer `runner.Echo` gives, which is
what makes an uncanned step fail exactly the way an unanswered real probe would.
`writeExportconfigArtifact` and the `exportconfigNoVPNArtifact`/`exportconfigOneVPNArtifact`
fixtures (the latter carrying `exportconfigFixtureSecret`, a fake credential-shaped value)
stand in for a captured `show current-config` transcript, and `exportconfigReadCounter`
wraps `App.PromptIn` to prove a confirmation prompt was never actually READ, not merely that
the command did not block.

| Test | What it covers |
| --- | --- |
| `TestExportConfigScopeConflictIsUsageError` | `--vpn`/`--broker-only` together is a usage error end to end through the command, and the flag conflict never reaches the transport -- S5: bad input rejected AND the downstream call not made |
| `TestExportConfigLeafRunsOnAllPlatforms` | The leaf reaches its real per-platform handler on kubernetes, docker and podman: under `runner.Echo` the capture is necessarily empty, so all three fail identically on `runCapture`'s own "no output" refusal, which is itself the proof the wiring is not platform-specific |
| `TestImportConfigLeafRunsOnAllPlatforms` | `import-config`'s counterpart, failing the same way for the same reason: reading a well-formed artifact succeeds, but the first thing `ImportPlan` asks the TARGET for is its own capture, and under `runner.Echo` that answer is empty -- so the empty-capture refusal comes back identically on all three platforms. It used to be the unknown-target-type refusal, from a dedicated banner probe that ran first; that probe is gone, so the empty capture is caught one refusal earlier |
| `TestExportImportPodFlagPlatformScope` | `--pod` is accepted on Kubernetes (names the pod) and refused as a usage error on docker/podman (one container per host, so an accepted-and-ignored flag would be worse than a refused one), for both leaves |
| `TestExportConfigWithoutOutWritesOnlyArtifactToStdout` | With no `--out` the artifact IS stdout: no report `"==="` section header may appear there (it would corrupt anything piping the output into `import-config` or a file), while narration still reaches stderr unconditionally |
| `TestExportConfigWithOutWritesFileAndReportsOnStdout` | With `--out`, the report (Section + KVBlock) goes to stdout instead and the artifact -- as sensitive as the env file -- is written to a file that takes the umask's mode, as a shell redirect does (compared with a file made with 0666 beside it; POSIX only) |
| `TestExportConfigOutOverwriteGate` | `--out` over an existing path, all four cases: refused (file left untouched) when there is nobody to ask, naming `--no-prompt`; replaced when the question is ASKED and answered yes; replaced under `--no-prompt`; and the replaced file takes the umask's mode, not the mode of the file it replaced (POSIX only) |
| `TestImportConfigMissingFileIsUsageError` | A bad artifact path is the operator's own mistake: reading it fails as a usage error naming the read failure, and nothing is attempted against the broker over a file that was never read |
| `TestImportConfigFailedApplySkipsVerification` | The sequencing rule: a rejected chunk stops the apply, reports, and the verification diff does NOT run -- asserted by the absence of the `.verify-export.cli` call. Diffing after a failure lists every chunk the run never reached as missing, which is true and useless, burying the one line naming the actual failure. It also pins that the broker's own words on the rejection reach the report |
| `TestExportConfigRejectsABadVPNNameAsUsage` | An empty, whitespace or quote-bearing `--vpn` exits 2 (usage), not 1, and reaches the broker not at all. `--vpn "$VPN"` with VPN unset is a typo, and the name was validated only inside `broker.ExportConfig`, whose error came back unwrapped -- so a wrapper retrying on 1 retried a typo forever |
| `TestImportConfigConfirmationMatrix` | `confirmImport`'s whole contract: a lenient `y` proceeds over a NEW VPN but is refused by the strict gate over an EXISTING one (which an import would tear down, destroying every message spooled in its queues); only an exact `yes` proceeds there; `--no-prompt` proceeds either way; and a non-interactive run with no `--no-prompt` warns and touches the broker not at all -- proceeding is judged by whether the teardown/re-capture call was actually attempted, never by whether the whole import finishes cleanly |
| `TestImportConfigBrokerScopeNeverPrompts` | An artifact with no message-VPN at all asks nothing and never even READS the prompt (counted via `exportconfigReadCounter`), because which broker-level sections apply is a fixed classification (docs/import.md), not a per-run decision |
| `TestExportImportSecretsNeverEchoed` | The S3 smoke check for both leaves over the echo seam: export-config's env-carried admin password and import-config's artifact-carried `exportconfigFixtureSecret` never reach stdout or stderr |
| `TestExportScopeFlagCombination` | `exportScope` directly: both flags pass through unchanged when at most one is set, and the conflict is a usage error -- the same pair-reading shape `wantRemove`/`wantEnable` already use |
| `TestPluralVPNWording` | `pluralVPN`'s one piece of variable English in the confirmation sentence: `1 -> "it"`, `2 -> "them"` |

### replication_test.go

| Test | What it covers |
| --- | --- |
| `TestMateChannelPicksTheMechanismTheSiteDeclares` | The dispatch this package owns: `via` holds exactly one child and the key present IS the mechanism, so a kubernetes site is built as a kubernetes channel and a SEMP site as a SEMP one. The fixture's two sites deliberately differ, so a dispatch that always took one branch fails on the other rather than passing on both |
| `TestMateChannelRefusesASiteWithNoVia` | `via` is optional at LOAD and mandatory here: an env file that only ever runs the local-only `configure` must still load, but a switch writes the role at BOTH sites, so an unreachable mate is refused before anything is touched |
| `TestMateSEMPPasswordUsesTheLiteral` | A declared password is used as-is and costs no cluster round trip |
| `TestMateSEMPPasswordIsTheMatesNotThisBrokers` | The misconfiguration the resolution exists to prevent. A DR site is a DIFFERENT broker: sending this deployment's `semp.adminPass` would fail at best and, if the two happened to match, hide the mistake until the day they diverged |
| `TestMateSEMPPasswordReadsTheNamedSecret` | The `passSecret` branch: the value comes back base64-decoded, and the read names the MATE's Secret rather than this deployment's admin Secret -- asserted against the resolved name (`AdminSecretName`; the fixture sets none, so it is the derived `<kubernetes.name>-admin`), since the raw `kubernetes.secrets.credentials.existing` is empty there and a check against it would always pass |
| `TestMateSEMPPasswordRefusesASiteWithNoPassword` | All three ways to supply one are named in the error. There is deliberately no stdin prompt: the shared prompt echoes, and a no-echo read is a dependency decision this feature does not need to take |
| `TestConfirmReplicationConfigNamesTheBiggerHammer` | The gate states the bigger of its two hazards even though it is asked BEFORE `ConfigureReplication` has read anything: phase 1, when it turns out to run, stops replication on EVERY VPN this broker is replicating, not only the listed ones the per-VPN lines name below the warning |
| `TestConfirmReplicationConfigIsStrictAndRefusalStopsTheApply` | The other side of that gate, table-driven: an exact `yes` proceeds, a lenient `y` does NOT (this takes the `--delete-data` bar, because a habitual y should not reach a command whose phase 1 stops replication on every VPN the broker replicates), an explicit `no` refuses, and an unanswerable prompt refuses. Every case also asserts the transport recorded NO call, so a refusal is judged by the broker being untouched rather than by the command merely returning nil |
| `TestReportReplicationConfigMateSkippedSaysNothingWasWritten` | The report never claims the mate was applied when phase 1 was skipped -- `res.Mate` is what WOULD have been sent, not what was, and printing it unconditionally would misdescribe a run that wrote nothing and stopped no VPN |
| `TestReportReplicationConfigMateAppliedNamesWhatPhase1Stopped` | When phase 1 DID run, the report names every VPN it stopped -- the half of the blast radius `res.Enabled` cannot show, since phase 1's shutdown covers unlisted VPNs too |
| `TestResolveSitesRefusesAFileWithNoReplication` | The refusal lands before the broker is asked anything -- with no `replication:` section, a router name matched against an empty list is a round trip whose answer cannot matter |
| `TestResolveSitesIsDecidedByWhatTheBrokerReports` | The byte-identical block resolves by what the BROKER reports, never by the file's order: a broker answering `sg1` is site `v:sg1` with `v:dr1` as its mate, and the very same env file run at the DR broker (`dr1`) resolves to the opposite pair. The read goes to the node the role names (a backup role reads the backup pod, never the primary's) and the name the broker reported is narrated |
| `TestResolveSitesRefusesAnUnreadableOrUnknownRouterName` | The two ways the broker's answer can fail to identify it, neither falling back to a guess: a router name that cannot be read stops the run with the read's own error, and a name that is in neither site's `routerNames` is refused with what was read printed beside every declared name |
| `TestOpPerformReplicationMovesTheRoleDemoteFirst` | The whole switch through the op, over the REAL local channel (an `opFake` that answers each script by name) and a scripted mate: ORDERS is demoted at the MATE and only then promoted at THIS broker, proved by one write log shared by both sites; the mate channel is requested once and for the mate; every read names exactly the listed VPN; a VPN the file does not list, active at both sites, is ignored rather than refused as a split brain; the question and each move are narrated and both sites' status pages print in name order |
| `TestOpPerformReplicationAsksNothingWhenThePairAlreadyMatches` | The no-op: a pair already where the file says it should be names the VPNs it found already correct, says nothing is left to move, prints both status pages, writes nothing and never asks the exact-`yes` question -- a destructive question about a run that destroys nothing teaches an operator to answer without reading |
| `TestOpPerformReplicationDeclinedConfirmationWritesNothing` | The op honours the gate it asks: a lenient `y` and an explicit `no` return clean, and a stdin that ends unanswered is an error ("reading input: EOF", naming `--no-prompt`); all three leave no role written at either site and no status page. Judged by the mate's call log, the local runner and the shared write log, not by the return value |
| `TestOpPerformReplicationNoPromptSkipsOnlyTheQuestion` | `--no-prompt` answers the confirmation and nothing else: the switch proceeds without reading stdin, but a site running on its backup is still refused with nothing written -- an unattended run is not an unchecked one |
| `TestOpPerformReplicationStopsWhenTheMateChannelCannotBeBuilt` | A mate this tool cannot reach (no `via:` block, say): the builder's own error comes back unchanged, the channel was requested for the MATE, and the local broker was asked nothing beyond its own router name -- no preflight read, no VPN state, no write, no question |
| `TestOpPerformReplicationRefusesBeforeTheFirstWrite` | The preflight's four refusals through the op -- the mate on its backup, this site on its backup, an unreachable mate, and brokers that disagree with the file about which pair this is -- each naming what to do and each leaving the pair untouched: nothing written at either site, no question asked, and no VPN state even read |
| `TestOpPerformReplicationRefusesAnUnusablePlan` | What the op does with the state it reads: a VPN active at both sites, missing at the mate, or with replication shut down there is refused naming the VPN and the site (and `configure data-replication` where that is the fix), and a site whose roles cannot be read cannot be planned against. Each leaves nothing written and nothing asked |
| `TestOpPerformReplicationStopsWhenTheSwitchFailsPartway` | The three ways the ordered write breaks after the preflight passed: the mate refuses the demotion (this broker is never promoted), the mate's state moves between the confirmation and the promotion (refused rather than promoted against stale state), and this broker rejects the promotion in its transcript (the VPN is left standby at BOTH sites -- unavailable, not corrupted) |
| `TestOpPerformReplicationFailsWhenAFinalReadDisagreesWithTheFile` | The end state is the exit code, through the op: every write takes, but the verification read finds ORDERS active at the mate again, so the run fails naming `ORDERS at v:dr1 reads active, want standby` -- a failure and not a warning -- after both status pages were printed |
| `TestOpPerformReplicationAddressesTheNodeTheRoleNames` | The role handed to the op reaches every read and write of the local site: with the backup role no call strays to the primary pod, because the replication role config-syncs and the node chosen is the node written to |
| `TestVerifyReplicationSwitchMakesTheEndStateTheExitCode` | The verification's branches, driven directly over two scripted sites: a converged pair passes with both pictures printed; a pair still where it started fails after the picture, listing every disagreement sorted; a VPN that vanished during the run is named at its site and the correct site is not blamed; a site that cannot be read, or a status page that cannot be read, fails the verdict |
| `TestReportReplicationStatusPrintsEachSiteInNameOrderAndStopsAtTheFirstFailure` | The status report prints sites in name order whatever order the map held them in, each followed by the broker's own text; a site whose picture cannot be read stops the report there rather than being skipped, and later sites are not even asked |
| `TestConfirmReplicationSwitchNamesEveryMoveAndIsStrict` | The switch's own gate with two VPNs, which the single-VPN end-to-end runs cannot show: every move is named, sorted, in the narration and the question (`2 message-VPN(s): ORDERS, PAYMENTS`); only an exact `yes` passes, a lenient `y` and an unanswered stdin are refused (the latter naming `--no-prompt`); and the broker is untouched whichever way it answers |
| `TestMateChannelRefusesASEMPSiteWithNoPassword` | The production builder's half of the password rule: a SEMP site whose password cannot be resolved yields no channel at all, as a usage error naming the site and `passSecret`, rather than dialling the mate with an empty credential, and costs no cluster round trip |
| `TestReportReplicationConfigNamesWhatWasClearedAndShutDown` | The two report rows the other report tests leave out: the mate addresses a convergence CLEARED beside the ones it applied, and every replicating VPN the file does not list named as shut down. No stopped-for-the-mate or newly-enabled row appears for something that did not happen, and the broker's own report follows the table |
| `TestOpConfigureReplicationAppliesTheRoleTheBrokersSiteDerives` | The byte-identical block at work through the op: the same env file hands the broker the OPPOSITE role at each end (`state active` at `sg1`, `state standby` at `dr1`) because the broker decides which site it is; a mate that already matches skips phase 1 so nothing is stopped; and configure never builds a channel to the mate or sends a `curl` |
| `TestOpConfigureReplicationConvergesTheMateAndReportsWhatItStopped` | The disruptive half: a broker holding a different mate runs phase 1 -- clearing the old address and virtual-router-name and applying the OTHER site's, never this broker's own (what a swapped self/mate pair would render) -- then phase 2, and the report names the cleared and applied addresses, every VPN stopped for the mate, and the unlisted VPN that was shut down |
| `TestOpConfigureReplicationDeclinedLeavesTheBrokerUntouched` | A lenient `y` or an unanswered stdin stops the apply before the broker is read: the router-name read that precedes the question is the only thing the broker saw and there is no report; the lenient `y` exits clean and the unanswered case is an error naming `--no-prompt` |
| `TestOpConfigureReplicationRefusesAnUnknownBrokerBeforeAsking` | A broker the file does not describe (the env file of the wrong deployment) is refused with the router name beside every declared name, before the operator is asked to confirm anything and having been asked only its own name |
| `TestOpConfigureReplicationFailureReportsNothingApplied` | An error from the apply is returned as is and not buried under a report: a listed VPN the broker does not have is refused before anything is written, names the VPN, prints no applied page and sends no configuration script. The question was asked first, so this is the refusal an operator reads after saying yes |
| `TestOpK8sReplicationOpsReadThePodFromTheFlag` | Both Kubernetes entry points resolve `--pod` before anything is asked of a cluster: an unknown word is a usage error naming it with no command issued, and `--pod backup` reaches every call the op makes (no call strays to the primary pod) |
| `TestOpCtrReplicationOpsRunOnTheContainerEngine` | Both docker/podman entry points are the node-local op over the container engine: the router name is read through `docker`, never a cluster CLI, and a broker the file does not describe is refused by name before anything else |

### euid_test.go

The one place the DECLARED `podman.rootful` (unset is rootless) is checked against the account running the
command (`container.GuardPodmanEUID`, called by `cli.prepare`). It lives at the CLI boundary
rather than in the Manager because fifteen container commands -- every `broker configure *`
and `broker perform *` -- reach the broker over `podman exec` and never build a Manager at
all, and because the engine check (`podman info`) would otherwise already have run as the
wrong account.

Every case drives a NON-Echo `opFake`, since the property under test is that the runner is
never reached; an Echo runner would pass the guard for its own reason and prove nothing. That
is also why `App.Geteuid` exists -- without it these would pass or fail on whichever account
runs `go test`. `writeRootlessPodmanEnv` is the podman-only fixture that leaves `podman.rootful` unset (rootless) so the
guard has something to disagree with; the shared standalone fixture asks for `rootful: true`.

| Test | What it covers |
| --- | --- |
| `TestPodmanEUIDGuardRefusesBeforeAnyCommand` | Six invocations across both paths -- `broker remove --delete-data`, `status` and `validate` (Manager) and `configure product-keys` and `perform semp-login-check` (transport, no Manager) -- each refused with the phrase that names the mismatch, at exit 2, with ZERO runner calls and empty stdout. `remove --delete-data` is the case that motivated the change: under `sudo` against a rootless deployment it used to stop nothing, remove nothing, then clear the data directory as root |
| `TestPodmanEUIDGuardSkips` | The three passes, each asserting the runner was REACHED rather than a clean exit (these commands go on to fail for their own reasons against a runner that answers nothing): the Echo preview still echoes `+ podman ps`, a non-POSIX euid has nothing to compare, and docker has no rootless mode in this schema |
| `TestGenerateIgnoresTheEUID` | The exemption, and the reason the guard sits in `prepare` rather than in `ctrManager`/`ctrOps`: a constructor-level guard would have caught the `Ops` that `detectContainerRole` builds for role detection -- which issues no podman command -- and broken `generate`. A rootless file renders under root and a rootful one renders as a user, both with zero runner calls |

### exit_test.go

The exit-code contract -- 0 success, 1 operational failure, 2 usage error, and a child's
own status passed through from the interactive commands. The status is scripted on the
fake runner (`Attach` reports the code, a streamed `Run` fails with an `exitcode.Exited`
error), so no child process is started.
The marker and classification unit tests (`TestChildExitFallsBackWhenThereIsNoStatus`,
`TestChildExitKeepsItsMessage`, `TestExitCodeIsNeverNegative`,
`TestUsageErrorKeepsItsMessage`) live in the shared module's `exitcode` package; the tests
here keep what only this tree can prove.

| Test | What it covers |
| --- | --- |
| `TestExitCodeContract` | Real invocations through the tree, each asserting the code it produces. Classifying an error handed straight to `exitcode.Code` would prove only that the switch works; these prove the markers are in the paths an operator reaches. No command, a bare noun and a mistyped top-level command are 2 like every other usage error, `help` with an unknown topic and `auto-complete` with no shell are 2, and a `cli` or `shell` with no terminal is 1. A script named by a path, or one `broker.cliScriptsDir` does not hold, is 2 |
| `TestEveryArgValidatorIsAUsageError` | The drift guard behind `markUsageArgs`. The `Args` declarations are spread across four files, so this walks the BUILT tree rather than trusting the next one added was remembered. Each validator is offered nothing and then far too much; whichever it refuses must be a usage error, and one that accepts both is reported -- not because the command is wrong, but because the test has stopped saying anything about it |
| `TestTheRootRefusesAWordThatIsNoCommand` | The root carries an `Args` validator and a `RunE`, so a mistyped command is a usage error (2) that suggests the near miss, and a bare root is the same error with the help on stderr -- never a printed help and a success |
| `TestHelpForAnUnknownTopicIsAUsageError` | B's own `help` command refuses an unknown topic with a usage error instead of printing the root help and exiting 0, and prints a known topic's help |
| `TestTheExitCodesFollowTheContract` | The shared `exitcodetest.Assert` over the situations it defines (no command, unknown command, flag and value, wrong argument count, help of an unknown command, help, missing env file), run against this tool's tree |
| `TestChildExitStatusIsScopedToInteractiveSessions` | The property that matters about the passthrough: one child status becomes this tool's exit code from `broker shell` (a Fake from `attachExits` whose `Attach` reports 7, `ChildExit` passes it through) and does NOT from `broker logs` (a Fake from `runFails` whose streamed `Run` fails with the same status as an unmarked `exitcode.Exited` error is exit 1). Without the scoping every command would start reporting whatever kubectl or the engine exited with, which is neither documentable nor scriptable |

---

### ops_k8s_test.go

The Kubernetes handlers of `ops_k8s.go`, driven directly over `opFake` rather than `runner.Echo`, for what the echo seam cannot reach: every confirmation gate in each of its outcomes, every refusal that has to land before anything is issued, and the failures a real cluster hands back mid-operation.

| Test | What it covers |
| --- | --- |
| `TestOpsK8sScopedValidateViewsRenderOnlyTheirOwnHalf` | `broker validate` and `operator validate` each render only their own sections of the one report (Config, Deployment and Broker versus Operator) and carry the operator-install verdict once, so a swapped pair of handlers is caught |
| `TestOpsK8sDeployRefusesAnUnreadableCertificateBeforeAnyChange` | `broker deploy` with a TLS pair whose certificate cannot be read stops at the digest comparison, naming the file, before the namespace, Secrets or CR are applied and before any call (even a permission probe) reaches the cluster |
| `TestOpsK8sDeployReadBackFailureStopsBeforeACertificateRestart` | a failed read-back of the applied CR ends `broker deploy` with the cause wrapped and `broker validate` named as the next step; with a renewed certificate and `--restart` no pod is looked for or deleted |
| `TestOpsK8sConfigureLeavesRefuseOppositeDirections` | the five `broker configure` leaves (server-certs, domain-certs, product-keys, default-vpn, default-users) refuse `--apply` with `--remove` (or `--disable` with `--enable`) as a usage error before resolving a pod, asking a question or issuing a call |
| `TestOpsK8sABadPodIsRefusedBeforeAnythingRuns` | an unknown `--pod` is a usage error naming the role for every pod-resolving handler (server-certs both directions, domain-certs, product-keys, default-vpn, default-users, import-config, copy from/into, gather-diagnostics) with no call, no prompt read and no diagnostics directory created |
| `TestOpsK8sPodRolesAnnouncesWhatItNarrows` | `podRoles` keeps the default set for an unset `--pod`, narrows a set of several with a stderr warning, narrows a set of one silently, and returns no roles and a usage error for a word that is not a role |
| `TestOpsK8sRemoveServerCertsConfirmsThenSpansTheGroup` | `broker configure server-certs --remove` on a CLI-loaded certificate: the confirmation naming broker, namespace and context in all four outcomes, removal on every node (or only the `--pod` one, announced), and no Secret rewritten |
| `TestOpsK8sDomainCertsResolveBeforeAnythingIsAskedOrIssued` | an unreadable `broker.domainCerts.dirs` entry ends `broker configure domain-certs` in both directions before the removal question is asked or anything is uploaded |
| `TestOpsK8sRemoveDomainCertsConfirmsAndTargetsOneNode` | `broker configure domain-certs --remove` asks (yes, no, unanswerable, `--no-prompt`) and removes the configured CA by name from the primary only, or from the node `--pod` names |
| `TestOpsK8sProductKeysGoToTheLicensedNodesOnly` | `broker configure product-keys` applies and revokes on the primary and backup, never the monitor; `--remove` is confirmed in every outcome and narrows with `--pod`; keys travel on stdin and never in an argv |
| `TestOpsK8sProductKeysRefuseALineBreakingKeyBeforeUploading` | a product key carrying a line break is refused with a control-character error in both directions before anything is uploaded, even for a Config that never went through `config.Load` |
| `TestOpsK8sHardeningLeavesAskOnlyBeforeDisturbingClients` | `default-vpn` and `default-users`: the disable direction is confirmed (yes, no, unanswerable, `--no-prompt`) and issues only the disable script; `--enable` runs without a question and issues only the enable script; a declined run reaches no node |
| `TestOpsK8sGatherDiagnosticsCoversEveryNodeOrTheOneNamed` | `broker perform gather-diagnostics` gathers from every node or only the `--pod` one (announced), creates `broker.hostDiagnosticDir`, downloads each node's show-command `.tgz` into it, and passes `--days` to the broker script as a bare number, with `no-encrypt` unless `--encrypt` drops it |
| `TestOpsK8sStatusBrokerStopsAtTheFirstFailedRead` | `broker status` ends at an unreadable broker resource before any other read, and under `--detail` at a failed pod description before the load balancer is described (a section whose read the cluster refuses is a `[skip]` row instead -- `TestBrokerReportShowsARefusedSection`) |
| `TestOpsK8sStatusOperatorRefusesAClusterCommandTheGuardRejects` | the client's own check of `kubernetes.cli`, reached through `operator status`: a privilege-escalation wrapper (`sudo`) on a Config built in code fails and nothing is issued |
| `TestOpsK8sLogsPreviousIsSetByTheKubernetesHandler` | `broker logs --previous` adds `-p` to the resolved pod's `logs` (`logs pod/<pod> -n <ns> -p --tail 20`), set by the Kubernetes handler rather than the shared builder, and only when asked for |
| `TestOpsK8sOperatorLogsRefusesAnUnparseableSince` | `operator logs` refuses an unparseable `--since` as a usage error before running anything, and sends a good one in canonical form to the controller Deployment in the operator namespace |
| `TestOpsK8sOperatorStartScalesUpAndWaitsWithoutAsking` | `operator start` runs with no terminal and no `--no-prompt`: probes `patch deployments` in the operator namespace, scales to one replica and waits for the rollout |
| `TestOpsK8sOperatorStopConfirmsBecauseItFreezesEveryNamespace` | `operator stop` asks (naming what it freezes and the context) in all four outcomes: scaled to zero with no rollout wait when confirmed, no call at all when declined or unanswerable |
| `TestOpsK8sOperatorRemoveNeverDeletesCRDsOverLiveBrokers` | `operator remove` with brokers in the cluster: `--delete-crd` goes straight to OperatorDelete's refusal naming every broker without a layer question, and -- refused before the first delete -- leaves the operator installed and says nothing was deleted; no flag keeps the CRDs with a warning and removes the rest of the install; an unreadable listing still refuses with nothing deleted, its failed pre-check said on stderr rather than swallowed; no CRD is ever deleted |
| `TestOpsK8sRemoveBrokerStopsWhenASecretWillNotDelete` | `broker remove` ends at a failed Secret delete with the cause preserved, leaving the namespace unlisted, unoffered and undeleted |
| `TestNamespaceScopedIdentityRunsTheBrokerLifecycle` | End to end for an identity bound only inside its namespace (every cluster-wide `auth can-i` answered no, every `--all-namespaces` and StorageClass read Forbidden, its namespace readable by name), in the default no-admin-password configuration: `broker deploy`, `broker validate` and `broker status` succeed and no Namespace is applied; `broker remove --delete-data --no-prompt --delete-namespace` deletes the broker and its data, then probes `delete` on `namespaces/solace` (asked in the namespace itself, answered no for this identity) for the namespace it emptied under `--delete-namespace`, warns `not allowed to delete namespaces` and keeps it, and the removal succeeds without a delete call; `broker status --all` is refused, pointing at the view without `--all` |
| `TestOpsK8sDeployRefusesBeforeTheFirstWrite` | An identity that may not create the broker resource is refused by `broker deploy` naming it, with only probes issued -- nothing applied, rather than its Secrets written first |
| `TestOpsK8sRemoveBrokerRefusesBeforeTheFirstDelete` | Every permission `broker remove --delete-data` uses is asked before anything is deleted: an identity that may delete the broker and its data but not its Secrets is refused naming `delete secrets` with only probes issued, rather than after the CR and data are gone with the TLS key and admin password left behind |
| `TestOpsK8sRemoveNamespaceIfEmptyKeepsTheNamespaceInDoubt` | The namespace gate never fails the removal that ran it and keeps the namespace on every path but a confirmed delete, each time with one `[warn] namespace "<ns>" kept: <reason>` line: a Kubernetes namespace is never touched (no calls); `--no-prompt` alone, no terminal, and `--delete-namespace` without `--no-prompt` and no terminal keep it before anything is read or probed, the warning naming `--no-prompt --delete-namespace`; a listing that fails, is not the namespace listing or comes from a runner that answers nothing warns; an occupant is listed with no probe and no question; a refused `delete` on `namespaces/<ns>` warns BEFORE any question is put; a decline (`the removal was not confirmed`), a yes with another name typed and a yes with the input ending keep it; a failed delete warns. A yes then the typed name, and `--no-prompt --delete-namespace`, delete it |
| `TestOpsK8sRemoveNamespaceKeptWarnsWhateverTheReason` | A read that is only previewed (nothing answered, no error) keeps the namespace with the `could not be read` warning too |
| `TestOpsK8sClusterConfirmIsTheDowngradeGate` | `k8sCluster` wires `Cluster.Confirm` to `confirmDowngrade`: a typed yes proceeds and a no declines with no error, `--no-prompt` approves the downgrade without asking, no terminal without it fails with the Gate error for "the operator downgrade", and an unanswered question at a terminal is an error with "reading input: EOF" |
| `TestOpsK8sClusterConfirmScopeNeedsATerminal` | `k8sCluster` wires `Cluster.ConfirmScope` to its own gate: a yes widens, a no declines with no error, `--no-prompt` neither answers the question when asked nor widens the watch with no terminal, and no terminal (flag or not) or an unanswered terminal is an error saying it needs a terminal and naming `kubernetes.operator.watchNamespaces` |

### watch_test.go

`--watch` on `broker status` and `operator status` (watch.go), driven through the real commands with the `App.Sleep` seam counting refreshes and the `App.Terminal` seam choosing redraw or append.

| Test | What it covers |
| --- | --- |
| `TestWatchRedrawsInPlaceOnATerminal` | On a terminal each refresh clears the screen and prints the `Every <interval>: solace-util <command>` header before rerunning the same report -- twice here, waiting the `--interval` asked for |
| `TestWatchAppendsWhenNotATerminal` | Piped or redirected, no escape byte is written; each report is appended under its own timestamped `===` line, at the 5s default |
| `TestWatchKeepsGoingAfterAFailedRefresh` | A refresh the engine refuses is shown on stderr with the retry, and the next refresh still runs |
| `TestWatchChecksTheEngineOncePerRefresh` | Each refresh of a container `status --detail` asks `<runtime> info` once (two refreshes, two checks), not once for the whole watch and not once per call the refresh makes |
| `TestWatchEndsQuietlyWhenInterrupted` | A read that fails because Ctrl-C cancelled the watch ends it with nil, after one run and with no retry message |
| `TestWatchDrawsTheRefreshAsOneFrame` | A refresh's report, its warning and the stdout and stderr of the command it runs are collected into one frame and drawn under the header in order, nothing reaches stdout or stderr on the side, and the App's frame sinks and runner are restored afterwards |
| `TestWatchDrawsNothingForARefreshCutShort` | Ctrl-C while a refresh is collected draws nothing of it, not even the header, and the watch ends with nil |
| `TestWatchNeverRedrawsIntoAPipe` | With no seam, `canRedraw` falls back to `watch.CanRedraw`, and stdout being a pipe means no redraw, so escape bytes never land in a pipe |
| `TestWatchIntervalIsValidated` | `--interval` below 1s, above 1h, not a duration, or given without `--watch` is a usage error (exit 2) refused before anything runs; 1s and 1h exactly are accepted |
| `TestStatusWithoutWatchRunsOnce` | Without `--watch` the report runs exactly once and never waits |
| `TestOperatorStatusWatches` | `operator status --detail --watch` refreshes the same way, its header naming `--detail` |

### ops_container_test.go

The engine check of the docker/podman commands that reach the broker through the exec transport
(`engineUp`, `ops_container.go`), driven over `opFake` and the Echo seam.

| Test | What it covers |
| --- | --- |
| `TestContainerBrokerCommandsCheckTheEngineOnceFirst` | Every `configure` leaf and `perform` command that goes through the exec transport runs `<runtime> info` once, as its first call, and before it reads its question, on docker and podman |
| `TestAContainerBrokerCommandStopsWhenTheEngineDoesNotAnswer` | An engine that refuses `info` is exit 1 with the engine's own error, and the command asks nothing and makes no other call; the script, import, replication and HA commands included |
| `TestCtrManagerHonoursAnEngineCheckAlreadyMade` | A command that checked the engine itself builds a Manager that does not check again |
| `TestACommandThatReachesTheEngineTwiceChecksItOnce` | `status --detail` (Status then Describe), `broker deploy` and `validate` each ask `info` once, on docker and podman |

### closing_test.go

| Test | What it covers |
| --- | --- |
| `TestACommandThatChangesSomethingEndsWithOneClosingLine` | A successful deploy ends stderr with exactly one `[ ok ] deploy docker`; a failing start returns its error wrapped as `start docker: <reason>` (main prints it as the `[fail]` line) and exits 1 |
| `TestTheClosingLineNamesTheCommandWithoutTheBrokerNoun` | `commandWhat`: `broker deploy` is `deploy`, `broker configure server-certs` keeps its two words, `operator deploy` keeps its noun |
| `TestADeclinedQuestionEndsWithAnInfoLineAndExitZero` | A remove answered no is one `[info] cancelled; nothing was changed` line, no closing line, exit 0 |
| `TestADeclinedErrorEndsAnyKindOfCommand` | A declined error, even joined into another, ends a default, a summarized, a stream and a self-closed command alike with the info line and nil |
| `TestEachKindOfEndingClosesAsDeclared` | The kinds of ending: a summarized list prints its summary and returns the Printed error when anything failed (not wrapped again), prints nothing under `--watch`, a self-closed command and a stream add no line, and an artifact on stdout has none while the same artifact written to a file does |
| `TestAValidateEndsWithItsSummary` | `validate` over the echo seam counts its three preview `[skip]` rows, tags the echoes `[info]`, and ends with the summary on stdout |
| `TestASessionNeedsATerminal` | `broker cli` and `broker shell` with no terminal exit 1 naming the one-command form |
| `TestALogFollowEndedByCtrlCSucceeds` | `endedByInterrupt` turns an error after Ctrl-C into success and leaves any other error; `followContext` cancels only a follow, and only on stop |
| `TestThePlatformMenuIsTheSharedChoose` | The platform menu asks through `Prompter.Choose`; a reply that is no choice and an answer that never comes both end with `pass --platform ... instead` |
| `TestVersionPrintsTheSharedNotice` | `version` prints the shared version block: the version line, a blank line, the support line |
| `TestAConvertThatDoesNotConvertIsAUsageError` | A source that does not convert exits 2 |
| `TestEveryContainerQuestionAnsweredNoIsADecline` | Each destructive question of the container handlers answered no ends with the info line, exit 0 and no call to the engine beyond the `<runtime> info` check that runs before the question |
| `TestTheHelpCompletionOffersTheTopicsOfACommand` | B's `help` command completes the words of a command and offers nothing under an unknown topic |

---

## internal/convert

The legacy bash env -> YAML converter: a shell-assignment parser, the variable
mapping, and the YAML emitter. 51 tests.

### convert_test.go

| Test | What it covers |
| --- | --- |
| `TestConvertLegacyK8sEnv` | `testdata/legacy-k8s.env` converts end to end and matches `testdata/legacy-k8s.yaml.golden`: platform detected as kubernetes and written as a `kubernetes:` section, `true` -> `yes`, every scalar/array/associative value mapped, `${SOLBK_NS}` expanded, a trailing comment stripped, an explicit `0` kept, a `KUBE` of `kubectl --kubeconfig <file>` written as `kubernetes.cli` and `contextFile`, the image split into `registry`, `name` and `tag`, the admin password, TLS files and registry account written as material with one "stays behind" warning per old Secret name and no secret value in any warning, `SOLBK_DOMAINCERT_FOLDER` joined onto the one `SOLBK_DOMAINCERT_FILES` entry to make a full-host-path `domainCerts.files` value (with `dirs` left unset) and its own advisory, and no other advisory. The fixture sets `SOLBK_MSGNODE_CPU`, as every real legacy file does, so the drop is exercised here: it warns, and no `cpu` reaches the YAML. It also sets `REPL_MATE`/`REPL_CONN_SSL`/`REPL_PSK`, and none of them survive: the `replication:` block now describes BOTH sites of a DR pair, which three variables about one mate cannot populate, so they are dropped with a warning naming all three (B5 itself stays covered by `TestParseSingleQuotedDollarSurvives`, at the parser level where the bug was) |
| `TestParseSingleQuotedDollarSurvives` | The B5 regression. Single quotes are bash's idiom for keeping `$` literal, and the tokenizer used to strip quoting before `expand()` ran -- so `SOLBK_REDUNDANCY_PSK='p$s3cret'` silently converted to `psk: "p"`, truncating the secret with no warning and surfacing much later as an unexplained redundancy failure. The name in the fixture is unassigned, which is exactly the case that vanished into `""` |
| `TestParseMixedQuotingExpandsOnlyTheExpandableHalf` | Why literalness is tracked per SEGMENT rather than per word: in `a'$b'"$B"` the single-quoted half stays literal even though `B` is a real assigned variable, while the double-quoted half still expands. A per-word flag could not express this |
| `TestParseArrayElementsPreserveQuoting` | The array body is a SECOND, separate call site from the scalar path (`tokenizeSegments` + per-word expand in `parse()`), so it gets its own coverage rather than being assumed to follow |
| `TestParseDoubleQuotedBackslashEscapes` | The other route to the same secret loss, which the single-quote fix alone did not close. Inside double quotes bash honours a backslash before exactly `` $ ` " \ `` and leaves it literal before anything else; stripping it unconditionally turned `"\$SECRET"` into an expandable `$SECRET` (truncating it even when the name IS assigned -- one subtest pins that) and quietly ate the separators in `"C:\Users\me"`. An escaped character becomes its own literal segment, so it can never reach the substitution |
| `TestConvertUserPasswordsBecomeAdditionalUsers` | The one legacy variable with no like-for-like successor: `SOLBK_USR_PASS` becomes structured `semp.additionalUsers` entries with the least-privileged `accessLevel: none` plus a warning naming that choice, malformed entries are dropped with a warning naming their POSITION and never their text (a malformed entry is most likely a bare password), and `Convert` re-validating its own output proves the emitted level is a legal one; the list's dash sits at the `additionalUsers` key's indent, and the warning names `semp.additionalUsers` (never the old comment's `admin.additionalUsers`) |
| `TestConvertAdminUserIsDroppedOnEveryPlatform` | The one admin field that is not portable: `SOLBK_ADM_USER` is emitted only for docker/podman, and on a k8s target is dropped with a warning naming why (`validateK8s` refuses any non-`admin` value), stays out of the generic unmapped list because it is still read, and leaves a document that validates -- no "will not load as-is". A source that already said `admin` warns about nothing |
| `TestConvertAdminSecretAlias` | `SOLBK_ADM_SECRET` is an accepted alias of `SOLBK_USR_SECRET` (hand-maintained env files used it): with no admin password the alias alone, an agreeing pair, and a disagreeing pair (the canonical `SOLBK_USR_SECRET` wins, with a warning) map to `kubernetes.secrets.credentials.existing`; with a password the alias is the name reported as staying behind |
| `TestConvertWritesTheLegacyAdminSecretDefault` | A legacy file with neither `SOLBK_USR_SECRET` nor `SOLBK_ADM_SECRET` and no admin password converts to `secrets.credentials.existing: solace-admin-secret`, the bash default its broker was built under; with a password the material is written and the warning says the default-named Secret stays behind |
| `TestConvertSecretMaterialBeatsTheOldName` | Answer C2 for the credentials, TLS and image-pull Secrets (the TLS cert or key, and the registry user or pass, each enough): material beside an old Secret name writes the material and warns that the old Secret stays behind in the cluster; a name alone becomes `kubernetes.secrets.<kind>.existing`; no warning carries a secret value |
| `TestConvertK8sSecretNamesAreK8sOnly` | `IMAGEREPO_SECRET` and `SOLBK_SVR_SECRET` name Kubernetes Secret objects, so a container conversion drops each with a warning naming its `kubernetes.secrets.*.existing` home -- never the generic unmapped list -- and neither `existing` nor a `kubernetes:` section reaches the container YAML |
| `TestConvertServicePorts` | `SOLBK_PORTS` entries `name=container[:service][/proto]` become `kubernetes.service.ports` entries: `name`, `port`, `targetPort` only when it differs, `protocol` upper-cased; a malformed entry is dropped by position, and the dash sits at the key's indent |
| `TestConvertLoadBalancerAnnotations` | `SOLBK_LOADBALANCER_ANOTN` becomes the `kubernetes.service.annotations` map, written in key order, an entry with no key dropped by position; `loadBalancer.ip` and `ipPool` carry over |
| `TestOperatorImageSplit` | `operatorImage` splits a reference into `registry`, `name` and `tag`: a registry is detected by a `.`, a `:` or `localhost` in the first part and warns (the operator has no registry key), a digest after `@` becomes the tag, and a reference with no tag warns |
| `TestConvertOperatorImage` | The same split end to end: the name and tag land under `kubernetes.operator.image`, a registry is dropped with a warning and the output still loads strictly, with `SOLOP_CPU` and `SOLOP_MEM` landing under `operator.resources` |
| `TestConvertContainerRuntime` | `CONTAINER_RUNTIME` that is one program (`docker`, `nerdctl`, a path, `podman` on podman) is written as the platform's `cli`; the other engine's name, two words or `sudo` is dropped with a warning naming the value and the platform; an unset value says nothing |
| `TestConvertListsSitAtTheParentIndent` | Every list the converter writes -- `tls.cas`, the placement tolerations, a container's `network.ports` -- has its dashes at the parent key's indent, in block style |
| `TestConvertContainer` | A container env file maps the node table, the flat container keys (`docker.name`, `runAs`, `dataDir`, `resources.cpuset`), network and spool scaling, emits none of the retired keys (`shmSize`, `ulimits.nofile`, `ulimits.memlock`) but carries `SOLBK_ULIMIT_CORE` into the live `ulimits.core`, and takes the tier's `cpuset` |
| `TestConvertRetiredContainerLimitsAreDropped` | `SOLBK_SHM_SIZE`, `SOLBK_ULIMIT_NOFILE` and `SOLBK_ULIMIT_MEMLOCK` are READ so they count as mapped, then dropped with a warning "<variable> has no key and is fixed at <value>" -- rather than resurfacing in the generic unmapped list, which would say nothing about why |
| `TestConvertCarriesTheCoreLimit` | `SOLBK_ULIMIT_CORE` maps to the live `<platform>.ulimits.core` on both engines, as written and with no warning, leaving `Load` to hold it to its grammar; an unset variable writes no `ulimits` block at all, so the default applies |
| `TestConvertPlatformDetection` | Podman markers, docker markers, and both-present all resolve to the expected section |
| `TestConvertPodmanSection` | `PODMAN_ROOTLESS=true` is the schema default now, so no `podman.rootful` (and never the retired `podman.rootless`) is written; `QUADLET_DIR` has no key and is dropped with a "has no key" warning, and no docker block is written |
| `TestConvertPodmanRootfulKeepsTheLegacyMeaning` | The legacy default was rootful: `PODMAN_ROOTLESS` false or unset converts to `rootful: true` so the file keeps its meaning; an unreadable value is read as false with a warning |
| `TestConvertExplicitPlatformWins` | `--platform` overrides detection and suppresses the detection warning |
| `TestConvertUnmappedVariablesWarn` | Variables with no YAML equivalent are named in the warnings, not dropped silently |
| `TestConvertBashPlumbingIsSilent` | Bootstrap-only variables (`EXDIR`, `GENONLY`) are dropped without noise |
| `TestConvertKubeMapsToKubernetesClientKeys` | `KUBE` maps to `kubernetes.cli`, `contextFile` and `context` by answer 7A, over 15 rows: `oc`, plain `kubectl`, an absolute path, `--kubeconfig`, `--context`, their `=` forms and both flags map to the keys; a wrapper (two words or `sudo`), another flag, a flag with no value or a repeated flag gives `cli: kubectl` and a warning naming the `KUBE` value |
| `TestConvertKubeEchoIsDropped` | `KUBE="echo"` was the bash preview trick, so it warns pointing at `generate` and writes none of the three client keys, rather than becoming a CLI that no-ops every call |
| `TestConvertKubeSilentOnContainerPlatform` | `KUBE` belongs to the Kubernetes bootstrap: a container conversion consumes it silently -- plain `kubectl`, a wrapper and `echo` alike, since the warnings are about keys only the kubernetes section writes -- and never emits a client key |
| `TestConvertImageRepoPathWithoutImageWarns` | An `IMAGEREPO_HOST` path dropped because `SOLBK_IMAGE` is empty draws a warning saying so; with `SOLBK_IMAGE` set that warning is absent and the path moves to the front of `image.name` |
| `TestConvertRedundancySpellings` | Both legacy spellings normalise onto the schema's own, any case -- `true`/`yes` become `"true"` and `false`/`no` become `"false"`, quoted because both are YAML-ambiguous -- while anything else copies through as a plain scalar with a warning |
| `TestConvertRedundancyOmitted` | An unset SOLBK_REDUNDANCY emits no key either way, but a container source is warned that its bootstrap defaulted to HA while this CLI defaults to standalone; a k8s source stays silent because the defaults already agree |
| `TestConvertDockerRunModeWarns` | DOCKER_MODE=run is dropped with the removal reason rather than carried over to fail validation later |
| `TestConvertDockerComposeFileIsDropped` | `DOCKER_COMPOSE_FILE` is read (so it is not reported as unmapped) and dropped from the YAML, with a warning that it is no longer used because the compose file goes to compose on stdin; an empty value warns of nothing |
| `TestConvertBadNumberWarns` | A non-numeric value for a numeric field warns and is not written |
| `TestConvertSpoolVariablesUnify` | Two legacy names for one key: the k8s bootstrap's `SOLBK_SCALING_MAXPOOL` and the container one's `SOLBK_SPOOL_MAXUSAGE` both map to `scaling.maxSpoolUsageMB`, each platform's own name wins when both are set, and the warning says which was used rather than picking in silence |
| `TestConvertOffTierMaxConnWarns` | `SOLBK_SCALING_MAXCONN` was any integer and is now one of five tiers. An off-tier value is still written -- rewriting the operator's declared load would be worse than reporting it -- and `Convert` re-validating its own output is what surfaces it, so this needs no mapping code of its own |
| `TestConvertBadBooleanWarns` | An unparseable boolean (`SOLOP_WATCH_SOLBK_NS`, which the bootstrap never enum-checked) warns and is not written |
| `TestConvertWatchBrokerNamespace` | `SOLOP_WATCH_SOLBK_NS=false` lands under `kubernetes.operator.watchBrokerNamespace` (never the old `watchBrokerNs`) and the output decodes strictly with the switch off |
| `TestGeneratedHeaderSanitisesSource` | A control character in the source name cannot end the header comment and inject document structure |
| `TestConvertIncompleteEnvWarns` | A source env missing mandatory fields converts, but says the result is incomplete |
| `TestConvertUnterminatedArray` | An array assignment with no closing paren is a hard error |
| `TestConvertInvalidPlatformSection` | An unrecognised platform still writes the shared sections and surfaces the validation warning |
| `TestParseAssignmentForms` | Every assignment form: bare, double/single quoted, empty, trailing comment, `export`/`declare`, inline and multi-line arrays, `declare -A` and bare `[k]=v` maps, `${VAR}`/`$VAR`/unset references, and a function definition that must not parse |
| `TestParseScalarListFallback` | A single-entry list written as a scalar reads as a one-element list; an absent one is nil |
| `TestParseCRLF` | CRLF line endings parse the same as LF, including multi-line arrays |
| `TestParseEscapedQuote` | `\"` inside a double-quoted value survives |
| `TestUnmappedTracksFileOrder` | Unmapped variables are reported in file order, not map order |
| `TestScalarQuoting` | Values a YAML reader could misread (bools, null, numbers, paths, `:`, `#`, quotes, backslashes) are quoted; plain identifiers are not; every control character is escaped, so an ANSI sequence inside a bash-file password cannot reach the YAML raw |
| `TestEmptyBlocksOmitted` | Blocks with no content are left out entirely |
| `TestGeneratedHeader` | The output carries the provenance header naming the source file |

---

## internal/broker

Broker CLI operations over an injected transport: script generation, config steps, verify
state machines, the primary-driven container HA variants, the SEMP mate channel, and the
config-export/import feature's block parser, marker layer, section classification, shutdown
injection, verification diff, replay transformations and the generated apply
driver, and the replication mate renderers and readers. 510 tests across 24 files.

`blocks_test.go`, `sections_test.go`, `inject_test.go`, `diff_test.go`, `annotate_test.go`
and `importops_test.go` share one fixture: `testdata/currentconfig_sample.cli`, a
hand-written capture that reproduces the STRUCTURE of a real `show current-config all`
transcript (traced by line number against a real broker's own semp/all.cli, which is never
itself read, copied, or committed since it carries live admin/LDAP/redundancy secrets) with
fake names and no credentials, loaded through `loadSample`/`blockByIndex`
(`blocks_test.go`). `importops_test.go` also reuses `broker_test.go`'s own
`newTestOps`/`fakeTransport`/`matchCLI` doubles rather than a second set.

This package now owns one `-update` golden of its own: `docs/import.md`, generated from
`sections.go`'s classification table by `importdoc_test.go` -- the same
drift-gate-and-generator shape `internal/cli/commanddoc_test.go` established. `regen` now
runs `./internal/broker` alongside the other three packages.

### annotate_test.go

The `! solace-util` marker layer (`annotate.go`): `Annotate`/`StripMarkers` as the round-trip
pair, and the parsing/rendering helpers underneath. The headline property is the round trip --
an export that cannot be re-parsed into the same blocks cannot be imported -- and the rest pin
the design rule annotate.go states: boundaries (the region/section fences) are authoritative,
disposition (the `advisory=` field) is never trusted back from the file. Reuses
`loadSample`/`blockByIndex` from `blocks_test.go` rather than declaring its own fixture.

| Test | What it covers |
| --- | --- |
| `TestAnnotateRoundTripPreservesBlocks` | The headline property: `Annotate` then `ParseBlocks` yields the same block count and the same Kind/Name/VPN/Section/Region per block, over a fixture that exercises every region (vpn-create, broker, vpn) and a section whose own comment embeds a quoted operand |
| `TestAnnotateRoundTripCaptureIsMarked` | The re-parsed `Capture` must itself say it is a marked artifact (`Marked` true, plus the `Meta` fields import reads) -- an importer that cannot tell a marked artifact from a raw capture cannot decide whether to trust the advisory disposition at all |
| `TestAnnotateIsDeterministic` | Two `Annotate` calls with the same input and stamp produce byte-identical output, since verification diffs a freshly captured artifact against a stored one and a non-deterministic renderer would make that diff noise regardless of a real config change |
| `TestAnnotateRegionAndSectionFencesAreBalanced` | Every region and section fence opened also closes, nested correctly, nothing left open at EOF -- checked structurally via `assertFencesBalanced` rather than eyeballing one fixture's tail, since a begin-only scheme would only show up on a file whose last section is trimmed differently than its others |
| `TestWriteBlocksOpensAndClosesOnChange` | `writeBlocks` directly, on a hand-built two-block/two-region input: a region/section change closes the old fences before opening new ones, and the broker's own section comment is re-emitted verbatim alongside the advisory marker rather than replaced by it |
| `TestStripMarkersKeepsPragmaAndSectionComments` | `StripMarkers` removes every `"! solace-util"` line and NOTHING else -- stripping a broker `"! pragma:"` line would detach `ignore-already-exists` from its create line, and stripping a `"! Configure X:"` comment would destroy the classification key sections.go matches against |
| `TestStripMarkersNoMarkersPassthrough` | BUG: a marker-free capture is not returned byte-for-byte unchanged and stripping is not idempotent -- `splitLines` is built on `strings.Split(raw, "\n")`, which yields a trailing `""` element for any input ending in `\n` (every real capture does, the last line is always `"! END\n"`), and the write loop appends `"\n"` after that element too, so `StripMarkers(raw)` is one line longer than `raw`, growing again on a second call -- undermining the function's own purpose, since a verification diff would read that extra blank line as a difference |
| `TestParseKVQuotedValueKeepsSpaces` | The trap named in annotate.go's own comment: a section name is a value here (`name="Configure SEMP Service"`), and a plain whitespace split would truncate it to "Configure" |
| `TestParseKVMultipleTokens` | `parseKV("a=1 b=2")` reads both pairs |
| `TestParseKVEmptyPayload` | An empty payload parses to an empty map |
| `TestParseKVIgnoresTokenWithNoEquals` | A bare word with no `"="` is dropped rather than erroring, so one corrupt field in a meta line does not fail the whole read |
| `TestSplitKVQuoteAware` | The tokenizer `parseKV` depends on: whitespace splits tokens except inside a double-quoted run, and a tab separates tokens exactly like a space |
| `TestMarkerValueSurvivesAnEmbeddedQuote` | A marker value containing a double quote round-trips intact. The writer escapes with `%q` and the splitter used to toggle its in-quote state on the `"` of a `\"`, so a real section name (`Create Redundancy PSK: "#redundancy-group"`) came back truncated and backslash-bearing -- and that is the name the import plan's "omitted at export" row shows the operator |
| `TestIsMarkerDiscriminatesNamespace` | Our own `"! solace-util-*"` lines are recognised, and a broker pragma or section comment -- both also starting with `"!"` -- are not mistaken for one |
| `TestMarkerVerbSplitsVerbAndPayload` | `markerVerb` splits a meta line into its verb and payload |
| `TestMarkerVerbNoPayload` | A marker with no `":"` at all leaves payload empty via `strings.Cut` rather than panicking or misreading the verb |
| `TestMarkerRegionBeginAndEnd` | The region fence reader: a begin returns the named region, an end returns the EMPTY region so termination is explicit rather than implied by whatever begin comes next, and a non-region marker returns `ok=false` |
| `TestMarkerSectionBeginAndEnd` | The section fence reader: a begin returns the quoted name (ignoring the `advisory=` field), an end returns empty |
| `TestReadMarkerExportSetsMarked` | An export marker sets `Marked` and records `Meta[export-version]` |
| `TestReadMarkerMetaAppliesEveryField` | A `solace-util-meta` line applies every field it carries (`broker-type`, `version`, `redacted`, plus an arbitrary key straight into `Meta`) |
| `TestReadMarkerUnknownVerbIgnored` | A newer build's marker verb is ignored rather than refused (forward compatibility, per readMarker's own doc comment) -- it sets neither `Marked` nor touches `Meta` |
| `TestApplyMetaFieldBrokerTypeSetsType` | `broker-type=software` sets `Type` |
| `TestApplyMetaFieldSempSchemaFillsOnlyWhenUnknown` | The broker's own header is parsed first and must win: `semp-schema` fills `Type` only when it started Unknown, and never overrides an already-known `Type`, while `SEMPSchema` itself is always recorded either way |
| `TestApplyMetaFieldVersion` | `version` sets `Version` |
| `TestApplyMetaFieldRedactedCaseInsensitive` | Any casing of `"true"` sets `Redacted`; anything else, including empty, does not |
| `TestSectionBeginMarkerAdvisoryDisposition` | The `advisory=` field an operator reads a section fence for: the classified disposition (with its `interrupts=` detail when it has one), and `"unclassified"` for a section sections.go has no rule for -- never a silent omission of the field |
| `TestRenderKVSortsKeys` | `renderKV` sorts its keys, so two exports of the same configuration are byte-identical rather than reflecting map iteration order |
| `TestRenderKVSkipsEmptyValues` | A field with no value (e.g. an empty scope) is omitted rather than rendered as `key=""` |

### blocks_test.go

`ParseBlocks` and its helpers against `testdata/currentconfig_sample.cli` (see the package
preamble above). `loadSample`/`blockByIndex` build the shared `*Capture` and block lookup
every other config-import test file in this package reuses rather than re-parsing the
fixture itself.

| Test | What it covers |
| --- | --- |
| `TestParseBlocksHeaderAndPreamble` | The header fields (`Version`, `SEMPSchema`, `Type`, `Redacted`) and the trap in a real capture: its first line is `" ! BEGIN"` WITH A LEADING SPACE (semp/all.cli:1), which must not stop the header from parsing; `Preamble` runs to and includes the bare `configure` line that ends the mode preamble |
| `TestParseBlocksPreambleHoldsNoOrphanPragma` | `Preamble` is exactly the header plus `home`/`enable`/`configure`, nothing more -- the regression is a pragma sitting between a "! Section:" comment and its opener (semp/all.cli:43-45, 282-284): the comment has already closed the previous block, so with none open the pragma used to be appended to `Preamble` and relocated ahead of every block, detaching `ignore-already-exists` from the one `create` line it makes replayable |
| `TestBrokerTypeFromSchema` | Every arm of `brokerTypeFromSchema`, since it gates cross-type import refusal: `broker/`/`soltr/..VMR` read as software, `app/`/bare `soltr/` as appliance, anything else (no slash, an unrecognised prefix, empty) as unknown |
| `TestNewBlockOpener` | The opener grammar `[create] <kind> ["<name>"] [message-vpn "<vpn>"] ...` over the shapes that already parse correctly: a bare message-vpn, `create message-vpn`, a VPN-scoped named object, a bare one-liner, and double-spaced fields |
| `TestNewBlockMessageSpoolQualifierHasNoOwnName` | `message-spool message-vpn "default"` (semp/all.cli:32743, also 571/592/905/926) is a per-VPN singleton with no name of its own -- BUG: `firstQuoted` cannot tell a `message-vpn "X"` scope qualifier from the block's own name operand, so with no other quoted field `Name` ends up equal to `VPN` ("default") instead of "" |
| `TestNewBlockVPNNameWithSpaces` | A message-vpn whose own name has spaces (semp/all.cli:20, 379, `"A VPN WITH LONG NAME AND SPACES"`) must round-trip in full -- BUG: `newBlock` splits the opener with `strings.Fields` before hunting for the quoted operand, so a multi-word name fragments and both `Name` and `VPN` come back as just its first word |
| `TestNewBlockVPNQualifierWithSpaces` | The client-username-side twin: any object scoped to that same multi-word VPN is mis-attributed the same way, which is what would actually break the VPN-scope filter export/import relies on |
| `TestParseBlocksSectionAttribution` | The `"! Configure X"`/`"! Create X"` comment maps to `Block.Section` with the `"! "` prefix and trailing `":"` stripped, but a quoted operand inside the comment (which has no trailing `":"`) survives untouched |
| `TestParseBlocksPragmaBetweenOpenerAndChildren` | A `"! pragma:..."` line at column 0 between an opener and its indented children (semp/all.cli:45-48, `create interface "intf0"`) must not end the block or the object silently loses every attribute after it; pins that BOTH the opening and the between pragma land in the same block's `Lines`, in source order, and that only one `interface` block results |
| `TestParseBlocksNestedSubBlockOwnsBothExits` | Block boundaries come from INDENTATION, never from matching `exit`: the fixture's message-vpn block (index 7) nests `authentication`/`authorization`, each closed by its own `exit` one level deeper than the outer message-vpn's own -- an exit-matching parser would stop at the first nested `exit` and produce two or three objects instead of one |
| `TestParseBlocksMissingEndTerminatorRefused` | `"! END"` is the only evidence a capture is complete (`show current-config` writes to stdout, and a truncated transfer is still valid CLI), so its absence is a loud refusal naming `END`, never a partial parse that looks like success |
| `TestParseBlocksIndentedLineWithNoOpenerRefused` | An indented line with no preceding opener means the capture began mid-block (truncated or hand-edited); refusing beats silently dropping the orphaned attributes |
| `TestParseBlocksCRLFMatchesLF` | A capture crossing a Windows host (`\r\n`) parses identically to one that did not -- asserted rather than assumed, since this repo has a standing problem with fixtures flipping line endings |

### broker_test.go

| Test | What it covers |
| --- | --- |
| `TestField` | `field` extracts a labelled value from CLI output, empty for an absent label |
| `TestCountContains` | `countContains` counts labelled lines carrying a substring |
| `TestValidName` | The boundary validator accepts safe names and rejects empty, `..`, separators, and shell metacharacters |
| `TestPathHelpers` | `cliScriptPath`, `cliArg`, and `certPath` build the in-jail paths |
| `TestLastLines` | `lastLines` returns the tail, and the whole input when it is shorter than n |
| `TestHTTPStatusHelpers` | `isHTTP2xx` accepts only 2xx; `httpStatusLines` extracts every status line |
| `TestPrimaryRedundancyUp` | The primary health predicate requires redundancy Up |
| `TestRunCLIWrapsWithStopOnError` | The shape `RunCLI` now issues: ONE `Transport.OutputInput` call, body on stdin so it never reaches argv or a log, a generated `sh -c` skeleton that sources it through the broker's own `stop-on-error no-prompt`, and a cleanup trap -- so no caller needs a separate `removeCLI` |
| `TestRunCLIDetectsRejection` | Why the wrapper exists: `cli -Apes` exits 0 even over a refused line, so `RunCLI`'s own tail scan (`rejectionIn`, the same `failKeywords` the import driver greps for) is the only thing that becomes a Go error -- the error never quotes the rejected line, which can carry a password, and it wraps the `ErrCLIRejected` sentinel so a caller can classify it. The classification was a `strings.Contains` on this error's own wording until this row: rewording the sentence would have silently turned every rejection into an "unreachable" report |
| `TestRunCLITransportErrorIsNotARejection` | The other half of that classification: a call that never reached the broker must NOT satisfy `errors.Is(err, ErrCLIRejected)`. A rejection stopped the broker at a known line; an unreachable broker may have applied all, some or none of the script, because the sourced script keeps running inside it -- so conflating them tells the operator the wrong thing about what is live right now |
| `TestRunCLICleanRunNoError` | The mirror: a transcript with none of `failKeywords` in its tail must not fail the call |
| `TestRunCLIRejectsBadName` | An invalid script name is rejected before any upload happens |
| `TestSkipIfStandalone` | The HA-only guard is false in HA and true in standalone |
| `TestServerCert` | The uploaded bundle is key+cert+CA concatenated, plus the apply script |
| `TestServerCertRequiresCert` | Missing `tls.cert`/`certKey` errors |
| `TestDomainCerts` | Each resolved `config.DomainCert` is uploaded to `certPath(name)` (not a filename) and the load script matches the generated one |
| `TestDomainCertsRejectsBadName` | A CA name with a space is rejected before any upload |
| `TestDomainCertsAcceptsAFullHostPath` | The inverted assertion from before the shape change: the local source is a full host path, already resolved by `config.ResolveDomainCerts`, and must upload rather than error -- it is no longer a CLI operand or an in-broker path, only a local argument to `UploadFile` |
| `TestDomainCertsEmptySkips` | No configured certs means no calls at all |
| `TestDisableDefaultVPN` | The hardening script is uploaded and its scripts are cleaned up with one `rm -f` |
| `TestDisableDefaultUsers` | Every parsed VPN gets a `client-username default` line |
| `TestDisableDefaultUsersNoVPNs` | Unparseable VPN output means the step does not run |
| `TestDisableDefaultUsersRefusesAQuotedVPNName` | A VPN name the broker reports with a double quote is refused before any script is built: the names are quoted into an admin-enabled CLI script, so they meet the same rule as names from the env file. Refused loud rather than skipped, since a skipped VPN would keep its default users silently |
| `TestProductKeys` | The generated product-key script is uploaded verbatim |
| `TestProductKeysDetectsError` | A broker-reported failure in the output fails loud |
| `TestProductKeysEmptySkips` | No keys configured is a no-op, not a failure, and nothing reaches the broker. Both this and `DomainCerts` are reached unconditionally from a config-sourced slice that may legitimately be empty, so the two now answer the same way -- this one used to refuse while its sibling skipped |
| `TestProductKeysRejectsMultilineKey` | A product key with a newline or CR is rejected before anything is uploaded -- it would append commands to a CLI script already running as admin -- while an opaque vendor key with `+`, `/` or `=` is accepted, since a key's alphabet is not this tool's to constrain |
| `TestRemoveDomainCerts` | The removal half of the domain-CA pair emits a script naming the CA, reachable from both platforms |
| `TestRemoveDomainCertsRejectsBadName` | A CA name with a space is rejected before any upload |
| `TestRemoveDomainCertsEmptySkips` | No configured CAs makes no calls |
| `TestRemoveServerCerts` | The removal runs the CLI form confirmed on a live broker (`home` / `enable` / `configure` / `no ssl server-certificate`), compared WHOLE rather than by substring -- a `no ssl server-certificate` reached without `enable`/`configure` first is rejected by the broker, and a substring match would not notice |
| `TestRemoveServerCertsSpansEveryRole` | Every role it is given gets the script. The apply path loads the certificate onto the whole group, so a removal that reached one node would leave a half state that survives a failover |
| `TestRemoveServerCertsRunCLIError` | A failure on one node aborts the loop and shows nothing -- half a removal reported as success is the outcome worth preventing |
| `TestRemoveProductKeys` | The revocation half, a loud placeholder until `no product-key <key>` was confirmed. `ProductKeys`' mirror image by design, so the same properties are asserted of it |
| `TestRemoveProductKeysEmptySkips` | The removal half of the row above: nothing configured means nothing to revoke, and both directions say so the same way |
| `TestRemoveProductKeysValidatesBeforeUploading` | Each key is checked before anything reaches the broker, since it is interpolated into a CLI line that runs with admin already enabled -- the same order `ProductKeys` and `DomainCerts` use |
| `TestRemoveProductKeysScansTheOutput` | The property that matters most: revoking a key the broker does not hold is the kind of thing a CLI reports in prose and returns zero for, so without the `error`/`fail` scan the command would report success while the entitlement is still there |
| `TestExecCLI` | A local script is uploaded under its base name and cleaned up afterwards |
| `TestExecCLIRejectsBadName` | A base name of `..` is rejected before upload |
| `TestExecCLIReportsRejectedLines` | L2: a script line the broker rejects fails the run -- under stop-on-error the broker stops at that line, which the transcript tail scan catches -- while the full output is still shown and the uploaded script still removed (the skeleton's cleanup trap). The error never quotes the rejected line, since a CLI transcript can carry passwords |
| `TestLogin` | A 2xx SEMP response succeeds, and the password rides stdin, never the argv |
| `TestLoginRefusesALineBreak` | The password may come from a cluster Secret that skipped config's checks, and a line break in a curl -K value starts a new directive: refused before anything is sent |
| `TestLoginFailure` | A 401 reports failure without erroring |
| `TestLoginNoResponse` | Empty output is reported as "no HTTP response" |
| `TestLeaderStandaloneSkips` | Leader makes no calls in standalone mode, for any role -- the skip comes before the monitor refusal |
| `TestLeaderSuccess` | Exactly ONE `show redundancy` read, then the assert, both on the primary and nothing else (no revert-activity, no SEMP); the transcript is Local Active with redundancy DOWN, which the old health gate would have polled on, and only the last 12 lines of the assert are shown |
| `TestLeaderSuccessOnBackup` | A backup that holds activity asserts too, with both calls on the backup (the docker/podman command has asked by then) |
| `TestLeaderRefusesTheMonitor` | The monitor is an invalid operation, refused before any transport call |
| `TestRedundancySuccess` | The full failover handshake walks its scripted primary and backup sequences to completion |
| `TestRedundancyStandaloneSkips` | Redundancy makes no calls in standalone mode |
| `TestDiagnostics` | The dest dir is created, the gather script matches, the archive script is handed `gather-configs-<host>-<ts>` as the directory to unpack to, and both the configs `.tgz` and the diagnostics bundle are downloaded under their expected names |
| `TestServerCertBundleOrder` | What the bundle CONTAINS and in what order, with no transport involved -- so the container platforms and the CLI path are compared against one definition rather than against each other's behaviour: the key, the certificate, then the `tls.cas` chain in the order listed (two CAs, so the order is pinned). It is what `broker deploy` mounts on docker/podman and what `configure server-certs` loads, so both present the same chain |
| `TestServerCertBundleStartsEachFileOnANewLine` | Regression for a bundle that glued its files together: a key, certificate or CA whose last line had no trailing newline put the next file's `-----BEGIN` on the same line as its own `-----END`, and a PEM reader lost both blocks. With no file newline-terminated, all four blocks still decode in order, and the last file gains no newline it did not have |
| `TestJoinPEMAddsOnlyTheMissingNewlines` | `JoinPEM` adds a newline only where a part lacks one: newline-terminated parts (CRLF included) join byte for byte, so the digests over a bundle do not move for files that were already well-formed and a redeploy does not read an untouched certificate as renewed. Covers none/mixed/all terminated, an empty middle or first part (no leading blank line), one part and none |
| `TestServerCertBundleRequiresBothHalves` | The guard including the asymmetric cases: a certificate with no key cannot produce a usable bundle, and neither can a key with no certificate |
| `TestServerCertBundleReportsAnUnreadableFile` | The error names the path, one case per file -- certificate, key, and a `tls.cas` entry (named by its index) -- so whichever is missing is the one reported rather than whichever happens to be read first |
| `TestServerCertBundleRefusesAKeyBearingCert` | The misconfiguration this concatenation would otherwise turn into a silently wrong file: a `tls.cert` that already carries its private key, alongside a `tls.certKey`, yields a bundle with the key twice. A deployment predating this tool is exactly where a pre-chained file turns up, so the message has to say which of the two fields to change |

### coverage_test.go

Branch coverage for the paths the happy-path tests in `broker_test.go` cannot reach.

| Test | What it covers |
| --- | --- |
| `TestNewDefaults` | `New` sets the transport, config, 2s poll interval, 60 attempts, and stdout |
| `TestOutDefaultsToStdout` | `out()` falls back to stdout when `Out` is nil |
| `TestShowWritesToStdout` | `show` writes through the resolved default sink |
| `TestSleepElapses` | A tiny poll interval sleeps and returns nil |
| `TestSleepZeroIntervalReturnsCtxErr` | A zero interval with a live context returns nil |
| `TestSleepCancelled` | A cancelled context surfaces `context.Canceled` |
| `TestPollCondError` | A condition error is propagated rather than retried away |
| `TestPollContextCancelled` | A cancelled context ends the poll with `context.Canceled` |
| `TestRemoveCLIWarnsOnFailure` | Failed cleanup warns instead of erroring, and still issues `rm -f` for every path |
| `TestFieldLabelWithoutColon` | A label line with no colon-space separator yields empty |
| `TestLastLinesEqualCount` | `lastLines` when n equals the line count |
| `TestExecCLIFailsOnErrorOutput` | L2: a rejected line fails the run, and the error wraps `ErrCLIRejected` exactly as `RunCLI`'s does -- both detect the same failure with the same scan, so `errors.Is` must not answer differently depending on the entry point. The separate `[warn] errors detected` line went with it: the transcript is now shown and the error says more |
| `TestExecCLIRunError` | A failed run errors, and cleanup is still attempted |
| `TestServerCertBundleReadError` | Unreadable cert/key files error |
| `TestServerCertCAReadError` | An unreadable CA file errors |
| `TestDomainCertsAcceptsAPathWithSpaces` | The certificate value is a full host path, not an in-broker filename and not a CLI operand, so a path with a space (already gated by `config.CheckHostPath` at load) must be ACCEPTED here, not rejected |
| `TestDiagnosticsTwoRolesNoBundle` | Output with no "Diagnostics saved" line pulls only the configs archive, once per role, and warns naming each node -- `cli -Apes` exits 0 over a refused gather-diagnostics, so that line is the only sign, and it used to pass in silence |
| `TestDiagnosticsRunError` | A transport `Run` failure surfaces |
| `TestLeaderReadError` | A failing `show redundancy` read is returned as is -- no poll retries it, nothing is asserted or shown |
| `TestLeaderNotLocalActive` | "Check once": a node that is not Local Active (a standby primary, a primary with no Activity line, a standby backup) is refused after ONE read, with the transcript shown and a remedy worded for that node, and nothing is asserted |
| `TestRedundancyShowRDError` | The initial `show redundancy` error surfaces |
| `TestRedundancyUnhealthyPrimary` | An unhealthy primary fails and its output is shown |
| `TestRedundancyNeitherActive` | Neither node locally active is a loud failure |
| `TestRunCLIReadUploadError` | `runCLIRead` wraps and returns an Upload failure with the script name and never invokes the CLI binary. The property used to be asserted against `RunCLI`, which had the same upload-then-exec shape; `RunCLI` now sends one call, so the window between writing a script and running it exists only here |
| `TestRunCLIExecError` | What replaced that window: a failure of `RunCLI`'s single call is wrapped with the script name, no separate Upload is made (the body rides that call's stdin), and it really was ONE transport call |
| `TestServerCertUploadError` | ServerCert stops before apply-server-certs when the certificate bundle upload fails |
| `TestServerCertRunCLIError` | ServerCert returns the apply-server-certs error and never shows output |
| `TestDomainCertsUploadFileError` | DomainCerts stops before load-domain-certs when a CA file upload fails |
| `TestDomainCertsRunCLIError` | DomainCerts returns the load-domain-certs error and never shows output |
| `TestDisableDefaultVPNDisableError` | DisableDefaultVPN stops before reading back show-vpn when disabling the VPN fails |
| `TestDisableDefaultVPNShowError` | DisableDefaultVPN surfaces a failed show-vpn readback, and the cleanup still runs: `readCLI` pairs every upload with its own removal even when the read failed, since the upload usually succeeded. Skipping it was how a `.show-vpn.cli` came to be left on the broker after every failed readback |
| `TestDisableDefaultUsersShowVPNError` | DisableDefaultUsers stops before disabling anything when the VPN listing fails |
| `TestDisableDefaultUsersDisableError` | DisableDefaultUsers surfaces a failed disable-default-usernames call rather than reporting success |
| `TestProductKeysRunCLIErrorStopsLoop` | ProductKeys stops its per-role loop on a transport failure and never touches the remaining role |
| `TestExecCLIUploadFileError` | ExecCLI reports a failed upload by the script's basename and skips exec/cleanup entirely |
| `TestRemoveDomainCertsRunCLIError` | RemoveDomainCerts fails loud on a rejected removal and skips the cleanup rm |
| `TestLoginTransportError` | Login returns a wrapped transport error instead of writing a `[fail] Login` outcome as if it got an HTTP response |
| `TestLeaderAssertLeaderError` | Leader returns the assert-leader error after a Local Active read without showing partial output |
| `TestRedundancyReleaseError` | Redundancy aborts immediately when releasing activity to the Backup fails, never querying the Backup |
| `TestRedundancyBackupShowError` | Redundancy aborts when its own post-release Backup show-rd read fails, after releaseToBackup already succeeded |
| `TestRedundancyRevertToPrimaryError` | Redundancy surfaces a revertToPrimary failure rather than declaring the drill successful |
| `TestReleaseToBackupReleaseError` | releaseToBackup stops before any show-rd poll when the initial release exec fails |
| `TestReleaseToBackupReleasedTimeout` | releaseToBackup times out and never sends no-release when the release never converges |
| `TestReleaseToBackupNoReleaseError` | releaseToBackup surfaces a failed no-release exec instead of proceeding to the un-released poll |
| `TestReleaseToBackupUnreleasedTimeout` | releaseToBackup times out rather than declaring the Backup active when un-release never converges |
| `TestRevertToPrimaryRunCLIError` | revertToPrimary stops before entering its poll when the Backup's revert-activity exec fails |
| `TestShowRDPairPrimaryError` | showRDPair returns empty strings and the Primary's error without ever querying the Backup |
| `TestDiagnosticsMkdirError` | Diagnostics fails loud with the destination path when it cannot create the diagnostics dir |
| `TestGatherNodeDownloadError` | a failed main-archive Download fails the whole node's diagnostics gather with no local file produced |
| `TestGatherNodeBundleDownloadIsFatalAndKeepsTheBundle` | Inverts what this used to assert. A failed bundle download WARNED and returned nil, and the next line deleted that bundle from the broker -- so the one copy of what the command exists to retrieve was destroyed and the run reported success. It now fails, names the remote path, and leaves the bundle for the operator to fetch by hand |
| `TestGatherNodeBundleCleanupWarnsOnly` | a failed bundle-cleanup rm only WARNs and Diagnostics still succeeds overall |

### diff_test.go

`diff.go` is the ONLY error detection the config-import feature has: `cli -Apes <script>`
exits 0 even when the broker rejects a line, so the sole way an import learns a line was
silently dropped is to read the target back and `DiffBlocks` it against what the artifact
asked for. A false pass here -- want reported satisfied when the target does not actually
carry it, or a block that should have been skipped reported as a failure -- means an operator
is told an import succeeded over a broker that rejected part of it. Every test is chosen to be
a case a naive "compare the line sets" implementation gets wrong, per `DiffBlocks`' own doc
comment.

| Test | What it covers |
| --- | --- |
| `TestDiffBlocksDirectionalGotMaySupersetWant` | A target's own re-export fills in defaults the artifact never mentioned, and those extra lines must not read as a difference -- proven directional (not accidentally symmetric) by swapping want/got and asserting the swap DOES break the match, naming the one line the reversed want side needs |
| `TestDiffBlocksReportsExactMissingLine` | A block that landed short reports the exact missing line, not the whole block -- sending an operator to re-read a block that mostly landed would be the wrong signal |
| `TestDiffBlocksAbsentBlockLandsInMissingNotDiffering` | A block the target never created at all (`Absent`) sorts into `Missing`, never `Differing`, so a caller can tell "landed short" from "never landed" without inspecting every `BlockDiff` |
| `TestDiffBlocksIdentityIgnoresIndex` | `blockKey` excludes `Index`: two blocks sharing (Kind,Name,VPN) but different Index must match (the target orders/numbers its own export independently of the artifact), while two blocks sharing an Index but differing Kind must NOT be treated as the same object |
| `TestDiffBlocksPoolsRepeatedIdentityBeforeComparing` | The failure mode diff.go's own doc comment names: a real capture repeats "authentication" three times (an LDAP-profile pass, a Radius-profile pass, the real attribute-carrying pass) sharing one identity -- a lookup that took "whichever block is found first" would land on a near-empty early pass and read the real attribute as missing, so all matching `got` occurrences are pooled before comparing |
| `TestDiffBlocksMergeKeepsEachLinesOwnSection` | Each line keeps the Section of the block it came from across the identity merge, asserted where it matters: skipping ONE contributing section must still leave the other's missing line visible. The merge used to keep only the last Section, so `importIgnore` applied that one disposition to every line and a skipped or unclassified sibling silenced the others -- dropping them out of the only error detection this feature has |
| `TestDiffBlocksSeesAMismatchInsideOneNestedSubObject` | The second of two criticals found in review, and the worst: a rejected line inside ONE nested sub-object, where a sibling carries the identical text. Flat set membership found it "somewhere in the block" and reported a clean import -- in the real capture all 901 queues of a VPN are children of one column-0 `message-spool` opener, so per-queue failures were invisible. Lines are now qualified by the openers enclosing them |
| `TestDiffBlocksReportsTheHighestMissingAncestorOnly` | When a whole sub-object never landed, only its opener is reported -- its attribute lines are suppressed under it, so one failure reads as one row instead of twenty-five |
| `TestDiffBlocksIgnorePredicateDropsLinesAndWholeIgnoredBlocks` | The ignore contract's two halves: a line an apply-filtered rule deliberately dropped does not read as a broken import, and a whole section the import never intended to apply (nothing on the target under that identity) does not read as an ABSENT block |
| `TestDiffBlocksNormalizesWhitespaceButNotCaseOrQuotes` | A real capture double-spaces some lines and nothing guarantees the target's re-export reproduces the same run length, so whitespace differences must not count -- but `"55003"` and `55003` are different tokens to the broker and must still be reported |
| `TestDiffNormalizeLinePreservesIndentationCaseAndQuoting` | The direct unit test of `normalizeLine`'s rule: internal whitespace runs collapse and trailing whitespace trims, but leading indentation (structural, per blocks.go), case, and quoting are all preserved exactly |
| `TestDiffResultOKOnlyWhenDifferingAndMissingEmpty` | The exact predicate `RenderDiffResult` and the import command's exit-status logic rely on: `OK()` is true only when both `Differing` and `Missing` are empty, regardless of how high `Matched` is |
| `TestDiffBlockLabelFormatsIdentityForTheReport` | `blockLabel`'s branches: a VPN-scoped object gets a `(message-vpn "X")` qualifier, the VPN block itself is not qualified against its own name, a bare scope opener falls back to no name at all, and a Kind-less/Name-less block falls back to its `Section` comment (which can still take the VPN qualifier) |
| `TestRenderDiffResultCleanReportHasNoFailureRows` | A clean verification prints no table, no `[fail]` tag, and no per-block detail -- a report that always printed the same scaffolding would bury the one signal an operator is reading for |
| `TestRenderDiffResultDirtyReportNamesOffendingSectionAndLines` | A dirty report's only actionable content: one `[fail]` row per offending block, each naming its section label and the exact missing lines, for both an absent block and a partially-landed one |

### importdoc_test.go

The `-update` golden for `docs/import.md`, generated from `sections.go`'s classification by
`renderImportDocs` -- the same drift-gate-and-generator shape `internal/cli/commanddoc_test.go`
established, and the reason an operator has any way to know what `import-config` will touch
without reading Go source: the classification is baked into the binary, so a hand-written page
would be a second copy of it and the two would drift.

| Test | What it covers |
| --- | --- |
| `TestImportDocs` | Renders `docs/import.md` from the live `Rules()` table and fails while the committed file is stale; `-update` rewrites it |
| `TestEverySectionRuleHasAReason` | Every rule's `Reason` is non-empty (an empty one tells an operator nothing about why their configuration was skipped, the whole value of publishing the table), and `DropLines` is set if and only if the disposition is `ApplyFiltered` |
| `TestOnlyOneSectionIsAppliedFirst` | No more than one section carries `First` -- two would share an invocation and silently drop whichever ran second (the exact-one-section assertion is strengthened in `sections_test.go`'s `TestSectionsFirstIsCreateLoggingOnly`) |

### importops_test.go

`internal/broker/importops.go`: `ExportConfig`, `ImportPlan`, `ImportApply`, `ImportVerify`
and their pure helpers. Reuses `newTestOps`/`fakeTransport`/`matchCLI` (`broker_test.go`) and
`loadSample`'s fixture (`testdata/currentconfig_sample.cli`, `blocks_test.go`) rather than a
second set of doubles; `minimalCapture` builds the smallest byte slice `ParseBlocks` accepts,
for tests that only care about this file's own logic and not specific captured content. This
feature's only error detection is the re-export diff (diff.go's file comment): `cli -Apes`
exits 0 even when the broker rejects a line, so every test here is aimed at what IS checkable
before that point -- what gets uploaded, in what order, and what refuses before touching the
broker at all.

| Test | What it covers |
| --- | --- |
| `TestImportOpsExportConfigScopeSelectsCLICommand` | The scope-to-command mapping: no VPNs runs the single whole-broker capture; `--vpn` runs one capture PER NAME, each scoped to that VPN alone, in order, with the uploaded script removed after each run |
| `TestImportOpsExportConfigRejectsUnsafeVPNNameBeforeTransport` | A VPN name rides a quoted CLI operand (`show current-config message-vpn "<name>"`), so a double quote or control character is refused before ANY capture is attempted -- including when an earlier name in the list is valid, so the valid ones are never captured (and uploaded to the broker) before the bad one is noticed |
| `TestImportOpsExportConfigBrokerOnlyDropsVPNRegions` | `--broker-only` drops both the create-VPN pass (`RegionVPNCreate`) and every VPN's own objects (`RegionVPN`) -- missing the create-VPN pass is the dangerous half, since a "broker-only" artifact that still carried it would silently create every message-VPN the source broker had on whatever target it was imported into |
| `TestImportOpsExportConfigRefusesEmptyCapture` | An empty capture is a hard failure, not an empty-but-valid artifact -- it would otherwise parse and import as "delete nothing, apply nothing" and report success, hiding whatever went wrong with the capture itself |
| `TestImportOpsImportPlanRefusesRedactedArtifact` | An artifact whose header claims redaction has had exactly the credential material an import needs to put back stripped out, so it is refused BEFORE the target is ever read. Export never asks the broker to redact (there is no `--redact` flag -- it could only produce a file import declines), so this guards a hand-edited header or a capture taken by hand |
| `TestImportOpsImportPlanRefusesCrossTypeAndUnknownType` | `checkSameType`'s whole truth table: a software/appliance mismatch in either direction, and either side coming back unknown -- an appliance capture carries interface/VRF/DNS/clock/SNMP sections a software broker has none of, so a cross-type import would apply configuration the target cannot make sense of |
| `TestImportOpsImportPlanSplitsExistingAndNewVPNs` | The Existing/NewVPNs split against a full capture of the target, three ways -- including a VPN whose name contains SPACES, the regression that matters: the old `show message-vpn *` table parser split that name on whitespace, so an existing VPN was filed as new, never torn down, its `create` blocks applied on top of it and rejected invisibly, and `ImportVerify` then PASSED because the untouched VPN still satisfied every artifact line |
| `TestImportOpsPlanSectionsUnclassifiedSectionWarns` | A section this build's table has never seen must Skip AND warn by name, never default to Apply -- the exact hazard sections.go's design exists to prevent |
| `TestImportOpsReadTargetFailsLoudly` | Both ways the target's VPN listing can fail are ERRORS naming their step, and neither returns a list. "I could not tell" must never arrive as an EMPTY list: empty means "nothing needs tearing down", which downgrades the import to apply-on-top, where blocks land on a live VPN, are rejected invisibly, and the diff then passes |
| `TestImportPlanReportPrintsWarningsBeforeTheConfirmation` | The plan report carries `p.Warnings`. They used to print only from `ImportResult`, after every existing VPN had been destroyed -- an unclassified section or an unbounceable service is exactly what an operator might refuse, and they were told once refusing was impossible |
| `TestImportIgnoreKeepsUnclassifiedSectionsInTheDiff` | A rule-based skip is a decision and is excluded from verification; an UNCLASSIFIED section is a GAP and its lines stay in the diff. Excluding both meant a broker carrying configuration this build does not know had it silently dropped and the import reported clean |
| `TestImportResultReportsTeardownAndRebuildSeparately` | On the apply-failure path -- the only place this report is the sole statement of broker state -- the teardown and the rebuild are two facts. The row read "VPNs torn down and rebuilt" off `TornDown` alone, asserting the rebuild in exactly the case it had not happened: the VPN emptied, its spooled messages gone, nothing put back |
| `TestImportOpsPlanSectionsSkipApplianceBecomesApplyOnApplianceTarget` | The one disposition that depends on the TARGET rather than being fixed at build time: skip-appliance content actually applies when the target IS an appliance, so a software-only skip would silently drop legitimate configuration on the one target it was written for |
| `TestImportOpsImportApplyTearsDownExistingVPNBeforeApplyingArtifact` | For each Existing VPN, `ImportApply` asks the TARGET to generate its own removal commands (`show current-config message-vpn "<name>" remove`) and applies that teardown before any of the artifact's own blocks -- reversing this order is a broken import, since a CLI block cannot be reapplied onto a VPN that still exists; also pins the whole upload order (teardown-capture, teardown-apply, then the artifact's First then main sections) |
| `TestImportOpsImportApplySeparatesFirstSectionFromMain` | A `First` section ("Create logging", which ends the CLI session) runs in its OWN `RunCLI` invocation, never sharing one with the rest -- sharing would mean whatever follows the logging change in that same script never runs |
| `TestBuildChunksCreatesVPNsBeforeBrokerSections` | The create-VPN pass runs before every broker-level chunk, as it does in the artifact, and is not duplicated into the per-VPN chunk. Chunking had folded it into each VPN's own chunk, which runs LAST -- so a broker-level line naming a message-VPN applied before that VPN existed. The single-script apply it replaced had this right only by rendering in artifact order |
| `TestTornDownRecordsOnlyAppliedTeardowns` | `TornDown` names VPNs the driver reported as actually torn down, not ones whose teardown was merely CAPTURED. It used to record at capture time, so every pre-driver failure told the operator their VPN was emptied and its spooled messages destroyed when nothing had been applied -- sending them to recover data that was still there |
| `TestImportOpsImportApplyTransportFailureIsNotAConfigRejection` | The distinction the import driver's error text draws: a transport failure means the CLI never ran, a different failure from the broker rejecting a configuration line -- conflating the two points an operator at the wrong next step |
| `TestImportOpsImportVerifyReExportsAndDiffs` | `ImportVerify`'s whole contract, the ONLY error detection this feature has: re-export the target with NO scope filter (verification has to see the whole broker back even though teardown ran per-VPN), strip this tool's own markers before comparing, and route the comparison through `importIgnore` so a deliberately-skipped section does not read as a failure |
| `TestImportOpsImportVerifyWrapsFailureContext` | The two ways `ImportVerify` can fail before `DiffBlocks` ever runs -- the broker capture failing, and the re-export not parsing -- each wrapped naming which step failed, since the fix for each is completely different |
| `TestImportOpsRenderScriptAppliesPreambleAndDropsFilteredLines` | An applied script carries the mode preamble (home/enable/configure) but not a header comment, and an apply-filtered rule's excluded line (`"Configure Routing"` dropping `interface "intf0"`) is dropped from the rendered body even though the rest of the block is kept |
| `TestImportOpsRenderScriptEmptySelectionRendersNothing` | An empty name selection renders an empty body and a nil applied list, so a caller (the "first" invocation when nothing is `First`) can tell "nothing to apply" from "an empty script" and skip the `RunCLI` entirely |
| `TestImportOpsVPNChunkCarriesVPNRegionsAndBrokerChunkDoesNot` | The regression test for the worst bug this feature had: `renderScript`'s predecessor filtered every non-broker-region block, so `ImportApply` tore a conflicting VPN down via the target's own `remove` script and applied NOTHING back -- purely destructive, reported as success. Both VPN regions must still be rendered SOMEWHERE, but they now live in two chunks deliberately: the create pass precedes the broker sections (a broker line naming a VPN is rejected before that VPN exists) and the VPN's objects follow. So it asserts the create is in the create chunk, the objects are in the VPN chunk, and the create is NOT duplicated into both -- applied twice, the second is a rejected duplicate |
| `TestImportOpsRenderScriptDoesNotFilterVPNLines` | `DropLines` belongs to a broker section's rule and must never apply to a VPN block -- a queue's own `max-spool-usage`, which the broker-level Message Spool rule drops, must survive intact or importing a queue would silently lose its quota |
| `TestImportOpsImportIgnore` | The three outcomes `importIgnore` feeds the verification diff: every line of a Skip/SkipAppliance section is ignored, an ApplyFiltered rule's own dropped line is ignored, and any other line (including a kept line of an apply-filtered section) is not |
| `TestImportOpsDescribeScope` | `describeScope`'s three mutually exclusive forms (`"total"`, `"broker"`, `"vpn:a,b"` sorted regardless of input order, and `--broker-only` winning even when `--vpn` is also set) -- baked into the artifact's own `scope` metadata and read back by a human deciding whether to trust it |
| `TestImportOpsReportsDoNotPanicOnEmptyAndPopulated` | Every `Report` method this file defines against both an empty and a populated value over a real `output.Sink`, so a `KVBlock`/`TaggedTable` call assuming a non-empty slice cannot hide behind only the populated case being tried; also pins that a populated `ImportPlan.Report` names the specific VPN being torn down, not merely a count |
| `TestImportOpsExportConfigFailsLoudAtTheFirstBadCapture` | Inside a `--vpn` list, a capture whose exec fails, comes back empty, or does not parse stops the export at that VPN: the cause is kept, no artifact is returned, the second VPN is never asked for, and the capture script is still removed |
| `TestImportOpsImportPlanRefusesAnUnreadableArtifactBeforeReadingTheTarget` | An artifact that is not a complete capture is refused with the missing `! END` named before the target is read, so no full capture of a live broker is spent on an import that cannot go ahead |
| `TestImportOpsImportPlanReportsATargetItCannotRead` | A failed read of the target surfaces as the plan's own error with the transport cause intact and no plan returned -- never an empty VPN list, which would silently turn teardown-and-rebuild into apply-on-top |
| `TestImportPlanReportShowsOmissionsAndEachSectionsVerdict` | The plan report names every section export omitted (the only place an operator learns it) and gives each section row the verdict its disposition earns: `[skip]` for skip and skip-appliance, `[warn]` for an apply that interrupts something, `[ ok ]` for a plain apply |
| `TestImportResultReportQuotesTheFailedChunkAndItsTail` | The failure half of the result report: it names the chunk the broker rejected a line in and quotes the transcript tail the driver echoed as an indented block, still says the VPN was torn down and NOT rebuilt, and a failed chunk with no detail gets no heading promising words that never came |
| `TestPreambleForApplyKeepsASingleNoPaging` | `no paging` is inserted once after `home` whether the capture's own preamble carries one before it or after it, so two exports of one broker apply identically shaped scripts |
| `TestBuildChunksOrdersTeardownClearCreateSectionsThenVPNs` | The whole import order at once: teardowns, the removals for target-only objects, the create-VPN pass, `Create logging` alone, `Create Usernames` alone, the other broker sections, then one chunk per VPN with `default` first -- and no chunk for a VPN with nothing of its own beyond its create |
| `TestImportOpsImportApplyClearsTargetOnlyObjectsBeforeAnythingIsApplied` | The same ordering through the generated driver: the target-only removal is a chunk of its own between the teardown and the first section, its body opens its own `service` scope, and the result still lists what was applied and torn down |
| `TestImportOpsImportApplyWithNothingToApplyRunsNoDriver` | An artifact whose every section is skipped renders, uploads and runs no driver: the result is rebuilt with nothing applied or torn down, and names the skipped section so the report can say why a successful import changed nothing |
| `TestImportOpsImportApplyFailedTeardownCaptureStopsBeforeAnythingRuns` | A teardown that cannot be captured ends the import before any driver exists: the VPN is named in the error with the cause kept, nothing is reported torn down or rebuilt, and no driver is uploaded or exec'd |
| `TestImportOpsImportApplyRefusesAChunkThatCarriesTheDriverDelimiter` | The injection boundary on the generated script: a chunk body containing the heredoc delimiter would end its own heredoc and run the rest as shell, so it is refused before anything is uploaded or exec'd |
| `TestImportOpsImportApplyUploadFailureRunsNothing` | A driver that cannot be uploaded is exec'd by no one: the error names the step and keeps the cause |
| `TestImportOpsImportApplyRefusesATruncatedDriverOutputAndRemovesTheDriver` | A transport that drops the tail of the driver's output after a chunk was reported applied: the completion marker is the only proof the driver ran to the end, so the parse refuses the output as cut short -- the apply fails naming the truncation, claims no rebuild, invents no rejected chunk out of a missing marker, and the uploaded driver, which carries the whole configuration with its credentials, is still removed from the broker. The teardown that did report is still in the result, so the report names the VPN as torn down and not rebuilt -- it used to name none while the VPN had been emptied |
| `TestImportOpsImportApplyKeepsTheExecFailureBesideATruncation` | Output cut short AND a failed exec -- a dropped connection: the truncation is the verdict, the exec error stays in the chain (`errors.Is`) rather than being dropped, the driver is not described as not having run, and the teardown that reported is listed with no rebuild claimed |
| `TestImportOpsImportApplyTreatsANonZeroExitAfterARejectedChunkAsTheRejection` | The shape a real rejection arrives in: the exec fails alongside a FAIL marker. That non-zero status is not worded as the driver not running or its own failure; the answer is the rejected chunk, named, with the broker's tail, after the teardown that did apply |
| `TestImportOpsImportApplyDriverExitingNonZeroAfterEveryChunkIsItsOwnFailure` | The opposite reading of the same status: every chunk reported OK and the run still exited non-zero, so the driver's own run failed -- cause kept, everything reported applied still listed, and the import not declared rebuilt |

### inject_test.go

`InjectShutdown` (`inject.go`) against the four-case contract in that file's own doc comment:
a captured `service X listen-port ...` change is wrapped in a shutdown sandwich only when
doing so cannot invent a final enablement state the artifact never attested to. Fixtures are
either transcribed verbatim from a live broker's semp/all.cli (cited by line number,
service-config lines only) or hand-built to match its shape for a scenario the real capture
does not happen to exercise. `parseInjectCapture` wraps a body in the minimal preamble/`"!
END"` `ParseBlocks` requires and parses it for real, rather than hand-building `Block`
literals, so every case stays honest about `Section` assignment and the "no" trap
`newBlock`/`parseServiceLine` both navigate.

| Test | What it covers |
| --- | --- |
| `TestInjectShutdownAlreadySandwichedPassesThroughUnchanged` | Case 1: every port change in a real broker-level service run (semp, smf, mate-link, redundancy, web-transport, rest, mqtt, amqp, health-check) already sits inside a real shutdown/un-shutdown pair or has no broker-level port line at all, so nothing may be injected and no block's content may change |
| `TestInjectShutdownNeverChangesEnablement` | The central guard, stated as a tally rather than a line diff: for every (section, service, transport) the shutdown/un-shutdown counts after the transform must equal what the artifact specified before it -- a second, independent way of proving the property held even against a future change that kept line COUNT but not per-key PAIRING |
| `TestInjectShutdownInjectsLeadingWhenTrailingExists` | Case 2: no leading shutdown but a real trailing `"no ... shutdown"` exists later in the section (semp's ssl transport) -- only the leading line may be synthesised, and the artifact's own trailing line must survive byte-for-byte |
| `TestInjectShutdownCaseThreeRestoresTargetState` | Case 3 in both directions, on smf's four bare listen-port lines with no wrapper at all: the injected pair must match whatever the target reports (enabled -> `no ... shutdown`, disabled -> `shutdown`), never default to "enabled", and the pair is injected once around the whole run (GROUPING), not once per port line |
| `TestInjectShutdownCaseThreeUnknownTargetLeavesPortUnchanged` | Case 3's "unknown" branch, both ways it is reached (nil `targetState`, and one that answers `known=false`): the port line is left completely unchanged and a warning fires naming the service and "no reachable target state" -- the safe failure is to change nothing, never to guess |
| `TestInjectShutdownUnknownServicePassesThroughWithWarning` | Case 4: a service absent from `ServiceShutdownStyles` passes through unchanged with a warning naming it and "not in the shutdown table", rather than being silently dropped or guessed at |
| `TestInjectShutdownTransportGranularitySemp` | Property 6 for semp's transport-after style: injecting ssl's shutdown must not touch a plain-text port change that already has its own real sandwich right next to it -- a key that ignored transport would misfire on the wrong lines or double-wrap them |
| `TestInjectShutdownTransportGranularityRest` | Property 6 for rest's transport-before style: incoming and outgoing each need their own shutdown/restore around their own port line, with no capture-side sandwich to key off, exercising both case-3 target directions per transport |
| `TestInjectShutdownParsesRealQuotingVariants` | `parseServiceLine`'s tokenisation directly against three real quoting/spacing shapes (smf's double-quoted double-spaced operands, semp's unquoted port with a trailing transport keyword, amqp's quoted port with an unquoted trailing token) |
| `TestInjectShutdownServiceShutdownStylesTable` | `ServiceShutdownStyles()`'s documented contents -- the exact service set and how each spells its shutdown command (transport-after, transport-before, bare) -- so a service silently added to or dropped from the map fails here even without its own dedicated test |
| `TestInjectShutdownUntaggedSempTransportNamesPlainText` | The fix for a real defect: semp's untagged `listen-port 8080` line (semp/all.cli:66) IS the plain-text transport, but its shutdown command carries the literal word `"plain-text"` (semp/all.cli:65,67) -- keying the untagged port line on transport `""` put it in a different key from that shutdown line, so an unsandwiched plain-text port line rendered a BARE `"service semp shutdown"` (semp's whole-service shutdown), which would have taken the ssl transport down too; the fixed behaviour names `"plain-text"` explicitly and leaves ssl untouched |

### matechannel_test.go

| Test | What it covers |
| --- | --- |
| `TestMateChannelPreflightLearnsTheBrokerType` | The preflight is a real read, and the broker type comes from the BROKER rather than from configuration -- the mate grammar and the `show replication` layout both differ by platform, and a `type:` key in the env file would be a second source of truth whose only effect when wrong is to emit CLI the target rejects. The answer is cached, so a later read costs no extra round trip |
| `TestMateChannelPreflightRefusesAnUnknownType` | A login banner naming neither platform stops the run, and the error names the site. Guessing would emit `connect-port` lines to a software broker or six `connect-via` lines to an appliance |
| `TestMateChannelPreflightReportsTransportFailure` | An unreachable site fails at the preflight with the transport's own error passed through -- every flow calls it before the first write, so the pair is undisturbed when it stops |
| `TestMateChannelShowReplication` | The mate report is parsed in the grammar the banner selected, end to end through the channel |
| `TestMateChannelReadRolesNarrowsToTheListedVPNs` | The blast-radius guard: the broker reports every VPN it has, and only the ones asked about come back. A VPN the broker does not have is ABSENT rather than an error, since the caller knows what it asked for |
| `TestMateChannelSetRole` | The role command quotes the VPN name (real ones contain spaces), turns paging off after `home`, and writes the operand as a BARE keyword -- `state "active"` is how a capture echoes it, not what the grammar takes |
| `TestMateChannelSetRoleRefusesNA` | `n/a` is a reading, not a state to write, and a refused role never reaches the broker at all |
| `TestMateChannelSetRoleDetectsRejection` | Every `failKeywords` phrase in the transcript fails the command despite `cli -Apes` exiting 0 -- the fact the whole import driver exists to work around. A role change that silently did nothing would leave a switchover believing it had moved |
| `TestMateChannelRejectionScanIsTailOnly` | The scan reads the END of a transcript. Scanning the whole thing would scan the configuration itself, where an object legitimately named `error-events` matches `error:` |
| `TestMateChannelStatusIsBothReports` | `Status` returns the raw text of both `show` commands, for display only |
| `TestMateChannelDescribeNamesTheTarget` | Every channel says what it is, so an error from a two-site flow names WHICH site |
| `TestMateChannelPrimaryActive` | The activity gate reads real `show redundancy` output: the primary holding activity passes, the backup holding it fails, and a STANDALONE broker (redundancy shut down) passes rather than being refused for failing to hold activity it cannot hold |
| `TestLocalMateRunsThroughOps` | The local channel is the same implementation over the transport the ops already hold, and addresses the PRIMARY only -- the replication role config-syncs to that site's HA backup |
| `TestMateChannelCallsKeepTheCauseWhenTheRunnerFails` | Every channel operation passes a failed runner's error up with the cause intact, and names the site wherever it has one to name; `ShowReplication` reports the type probe's own error |
| `TestMateChannelShowReplicationFailsOncePastTheTypeProbe` | Once the broker type is cached, a failed read and a report that does not parse are separate failures that each name the site and return an empty mate |
| `TestMateChannelReadRolesWithNoListReturnsEveryVPN` | A nil list means every VPN the broker has -- including `#config-sync` and names with spaces -- which is what the local convergence needs to find unlisted replicating VPNs |
| `TestMateChannelReadRolesRefusesAnUnreadableTable` | A reply that is not the flag table is an error naming the site and the missing column rule, never an empty map |
| `TestMateChannelStatusFailsWhenOnlyTheSecondReportFails` | Status is all or nothing: the first report arriving and the second failing returns the site-named error and no partial text |

### omit_test.go

Where `skip` is enforced: at export. The operator's rule is that export REMOVES a skipped
section and import merely ignores one if it meets it -- which, after export has done its
job, should never happen. So the artifact is exactly what an import applies, records what
it left out as `! solace-util-omitted:` lines, and the import plan mentions a skipped
section only when an older or hand-edited artifact still carries one.

| Test | What it covers |
| --- | --- |
| `TestOmitAtExportRemovesSkipSectionsAndRecordsThem` | every block of a Skip section is dropped, the Apply and VPN blocks survive, and the omission is recorded ONCE per section with the rule's own reason |
| `TestOmitAtExportDropsFilteredLinesAndEmptyBlocks` | an apply-filtered section loses its dropped lines but keeps the rest (`routing interface "intf0"` goes, the block stays); a one-liner whose only line is dropped (`max-spool-usage`) is removed whole rather than left as an opener-less husk; nothing is recorded as an omission |
| `TestOmitAtExportLeavesTargetDecisionsToImport` | SkipAppliance sections and unclassified sections are NOT removed -- the first is a decision about the target's type only import can make, the second is something import refuses loudly, and removing either here would hide it |
| `TestOmitAnnotateRoundTripsOmissions` | `Annotate` writes one `! solace-util-omitted:` marker per omission with section and reason, and `ParseBlocks` reads them back into `Capture.Omitted` |
| `TestOmitExportConfigEndToEnd` | the real export path over the sample fixture: `Configure System` (Skip) is absent from the artifact, the omission marker names it, and the VPN and its objects are untouched |
| `TestImportPlanRefusesAFileItDidNotExport` | the provenance gate: a raw `show current-config` capture, a hand-written CLI script, and an artifact from a future export format are each refused, and every refusal names the command that produces an importable one. RISK: a raw capture looks importable and is not -- its Skip sections were never removed and its transcript never cut, so it would sever the SEMP channel and feed echoed prompts to the CLI, both invisibly |
| `TestImportPlanAcceptsWhatExportProduced` | the other half, end to end: whatever `ExportConfig` writes passes `ImportPlan`'s own gate -- a marker written one way and read another would refuse every real artifact |

### replication_test.go

| Test | What it covers |
| --- | --- |
| `TestRenderMateSoftware` | The software grammar: one `connect-via` per endpoint with the port inside the address, the router name standing alone, and NO keyword on a plain-text entry -- the CLI's own default, which keeps two spellings of one thing out of the emitted script. Two addresses on one transport render as exactly two lines, not a cross product |
| `TestRenderMateAppliance` | The appliance grammar: a `connect-port` per transport, the single address hung off the router-name line, never a `plain-text` keyword (the appliance grammar has none, so a bare `connect-port` IS that case) and never a port on `connect-via`, which is illegal there |
| `TestRenderMateApplianceRefusesUnrenderable` | The two sets an appliance cannot express are refused BY NAME rather than truncated: two distinct hosts (it has one `connect-via`) and two endpoints sharing a transport (`connect-port` is not repeatable). Dropping either would point replication at an address nobody chose |
| `TestRenderMateNeedsABrokerType` | `BrokerUnknown` is an error for both the renderer and the reader, never a default. The grammar and the report layout are not preferences -- guessing emits CLI the target rejects |
| `TestRenderMateRejectsEmpty` | A mate with no virtual-router-name, and one with no endpoints, are both refused rather than rendering a mate that points nowhere |
| `TestParseShowReplicationSoftware` | The transport-grouped layout: a continuation line is a second address for the SAME transport, the empty `Plain Text`/`Compressed` headings are NOT endpoints (a heading prints whether or not the transport is configured), and the address splits on the LAST colon so a host carrying dots and underscores survives |
| `TestParseShowReplicationAppliance` | The one-host layout: `Connect-Via` plus a port per transport under `Connect-Ports`, with the top-level `SSL:` cipher section not mistaken for a transport heading despite carrying the word |
| `TestParseShowReplicationWrongPlatformFails` | Each reader run on the other platform's report FAILS rather than returning an empty mate. A silent empty would read as "replication is unconfigured" and be carried on from |
| `TestParseShowReplicationUnconfigured` | A broker with no mate parses to an empty `MateConfig` on both platforms rather than erroring -- the ordinary state of most brokers, distinguishable from the wrong-platform case only because the mate is unnamed too |
| `TestMateRoundTripsThroughItsOwnGrammar` | What a broker reports re-renders to what a broker would be told, in both grammars |
| `TestSameEndpointsNormalisesPlainText` | An omitted transport and an explicit `plainText` are one endpoint, order is ignored, and a different transport is a different endpoint. Import's diff is directional, so a keyword this tool omits and a broker echoes would otherwise read as a missing line on every plain-text endpoint |
| `TestRenderMateRemovals` | The apply is convergent, not additive: software names the address being cleared, the appliance names only the transport, a converged broker needs no removals, and the router name is cleared only when it actually changes |
| `TestTransportVocabularyIsThreeWords` | `encrypted` is refused by name in both directions rather than folded into `ssl`. The request schema offers it as a fourth keyword, but neither report emits it and the reply schema's six-entry software cap is three transports x two addresses -- which only holds if the vocabulary is three words |
| `TestRealApplianceShowReplicationParses` | The real `semp/show-replication-appl.out` parses to one host and three ports and re-renders, proving the embedded fixture mirrors it. SKIPS when absent -- `semp/` is gitignored |
| `TestRealSoftwareShowReplicationParses` | The real `semp/show-replication-sw.out` parses to exactly two ssl addresses sharing one port, with the printed-but-empty headings yielding nothing, and the same set is refused by the appliance renderer. SKIPS when absent |
| `TestRealApplianceCaptureMateRoundTrips` | Report and configuration describe the same mate: parsing `show-replication-appl.out` and rendering it reproduces the `Configure Replication` lines of the appliance `show current-config` capture verbatim. SKIPS when either is absent |
| `TestParseVPNReplication` | The spaces-in-names test above all else: splitting this fixed-width flag table on whitespace renames `A VPN WITH LONG NAME AND SPACES` to `A` AND shifts every flag one column, so the admin state is read out of the name. Three of the six rows would be wrong. The column rule defines the fields and is read rather than assumed. It also pins the `Q` (queue) column, and that table is the evidence for the rule the re-enable keyword rests on: `default` is admin-UP WITH a queue and `vpn-01` is admin-UP with NONE, so queue existence cannot be derived from enablement |
| `TestVPNReplStateIsTwoFacts` | Admin state and role are two independent facts: a shut-down VPN still reports a role sitting at its default, so reading the role alone misreports every VPN on a broker where replication was never turned on. `n/a` stays `n/a` rather than folding into standby, which would let a switch promote against a VPN it cannot see, and `Replicating()` is true only for enabled-with-a-real-role |
| `TestParseVPNReplicationReadsColumnOrderFromTheHeader` | The flags are located by their header LETTER, not by position. A broker that reordered or inserted a flag column would otherwise have its admin state read as its role -- silently, with both values still looking valid, which is the one misreading that could send a switchover the wrong way |
| `TestParseVPNReplicationRejectsUnreadable` | Six reports that must fail loudly rather than return a partial map: no column rule, no A/C columns, an unknown admin flag, an unknown role flag, a table with no rows (every broker has a default VPN, so an empty table means the report was not understood), and a VPN name carrying a double quote, which the phase scripts would otherwise quote into a CLI operand |
| `TestParseVPNReplicationIgnoresTheEchoedPrompt` | A trailing CLI prompt is not a row -- it is too short to reach the flag columns. Matching it by text instead would have dropped a real row, because the capture contains a VPN NAMED after the router |
| `TestParseVPNReplicationIgnoresRepeatedHeaders` | A paginated report repeats the header and rule partway down, and the repeated RULE parses as a row: its name column trims to a run of dashes and its flag columns are literal `-`, decoding to n/a for both. Left in, a phantom VPN named `--------------------------------` joins the map |
| `TestParseVPNReplicationToleratesALongPrompt` | The other half of the prompt story: a broker whose router name is longer than the name column produces a prompt that DOES reach the flag columns, and without the gutter check its characters fail to decode and turn an ordinary successful report into a hard parse error. The gutter -- the space always preceding a flag column in a padded row -- tells the two apart |
| `TestRealVPNReplicationParses` | The real `semp/show-message-vpn-replication.out` parses, and really does carry VPN names with spaces -- the premise the whole fixed-width reader rests on. SKIPS when absent |
| `TestRenderMateRefusesAnUnknownTransportOnEitherPlatform` | An endpoint whose transport the schema does not know is refused by name by both the software and appliance renderers, with no partial lines returned, rather than rendered as plain text |
| `TestRenderMateApplianceRefusesTwoHostsWhoseTransportsDiffer` | The appliance's one-address rule when the one-port-per-transport check cannot trip first: two hosts on different transports are refused, naming both |
| `TestRenderMateRemovalsApplianceClearsPlainTextWithTheBareForm` | The appliance has no `plain-text` keyword, so clearing the plain-text endpoint is a bare `no replication mate connect-port` -- and only that one |
| `TestRenderMateRemovalsRefusesWhatItCannotRender` | A removal for an endpoint with an unknown transport, and any removal for a broker type that was never read, are errors rather than guesses |
| `TestParseShowReplicationRejectsAnUnreadableAddressOrPort` | Reports carrying an address or port the readers cannot parse -- a software continuation that is not host:port, a software port that is not a number, an appliance port that is not a number -- fail naming what was seen rather than yielding a mate with a missing endpoint |
| `TestParseShowReplicationApplianceSkipsAnUnlabelledPortLine` | A line with no label inside Connect-Ports is neither an error nor the end of the group: the ports after it are still read |
| `TestParseVPNReplicationRejectsTooFewColumns` | A flag table with only a name and one flag column is refused naming the column count, not read |
| `TestParseVPNReplicationToleratesAHeaderShorterThanTheRule` | A header line that stops before the rule's flag columns is the missing-A-and-C refusal, not a panic slicing past the header |
| `TestParseVPNReplicationSkipsARowWithNoName` | A row whose name column is blank is not a VPN, even though its flags line up, so no VPN keyed by an empty name is ever quoted into a CLI script |
| `TestParseVPNReplicationRejectsABlankFlag` | A blank flag cell is a refusal naming the empty admin state, not a default |
| `TestGutterClearAndSliceSpanBoundaries` | The column helpers' edges the table parser's length checks keep real reports from reaching: a first column has no gutter, a column starting past the line's end is not a column of it, and a short last column is cut at the line's end |

### replicationops_test.go

| Test | What it covers |
| --- | --- |
| `TestRoleAtSiteIsTheComplement` | The one sentence that lets a single `replication:` block be correct at BOTH sites: the file names which site owns active and each broker computes the complement for itself. Neither file states a role, so nothing is reversed when the block is copied across -- and the same block read at both sites yields exactly one active, because one `activeAt` cannot name two |
| `TestReplicationVPNLinesEnablesListedAndDisablesTheRest` | The authoritative-file rule. Listed means enabled with the derived role; unlisted BUT REPLICATING means shut down; and a VPN merely present and not replicating is left alone, since shutting down something already down is noise from a command that is destructive enough already |
| `TestReplicationVPNLinesQuotesNamesWithSpaces` | A real VPN name survives -- the live capture carries `A VPN WITH LONG NAME AND SPACES`, and an unquoted operand would name a different VPN or none |
| `TestRouterNameReadsTheCaptureHeader` | Self-identification reads the capture HEADER's quoted `Router:` line rather than `show router-name`: that format is proven on both platforms and both header generations, and the quoting ends the name unambiguously -- a router name is operator-chosen and may contain almost anything. Covers software, appliance, and an unpadded line inside a full header |
| `TestReplicationVPNLinesIsDeterministic` | Two runs against the same broker state render byte-identical scripts. The shutdown set comes from a map, and a Go map range is randomised, so without an explicit sort a diff of two applies would be unreadable |
| `TestPlannedRolesNamesEveryListedVPN` | The caller can describe the whole move before any of it runs, which is what the exact-`yes` gate has to show |
| `TestVPNReplicationBlockShape` | The emitted block matches the shape a capture uses, so a generated script reads beside one rather than against it. Checked for a block of ANY length rather than a fixed trio, because phase 2 usually sends one line -- `state <role>` alone -- and adds an enable only where one is needed |
| `TestReplicationVPNLinesSetsRoleWithoutCyclingReplication` | A role is set IN PLACE -- `state <role>` alone, against a VPN that is up and replicating, with no shutdown around it. The earlier draft cycled every listed VPN down and back up, interrupting replication on each one on EVERY run, including the runs where the mate had not changed and nothing needed to stop. The contradiction was already in the tree: `setReplicationRoleScript`, which the switchover uses, always set `state` alone against a VPN its preflight requires ENABLED. Also pins the enable KEYWORD off the QUEUE column, including the two cases reading enablement got wrong, and that `force-recreate-queue` is never emitted |
| `TestNothingEverShutsDownTheVPNItself` | The blast-radius guarantee, and the property that separates an interruption from an outage: `configure dr` disables REPLICATION and never shuts down a message-VPN. Every command either phase sends is nested inside that VPN's own `replication` node, so clients stay connected and only the feed to the mate stops. A bare `shutdown` one level higher would disconnect every client of that VPN, and on phase 1's path it would do that to every replicating VPN on the broker at once. The two forms differ by one level of indentation and nothing else, which is why this is a test rather than a comment -- the mistake reads as correct and only shows up in production. Walks the generated script the way the broker parses it, across both phases and both shapes of phase 2 |
| `TestReplicationVPNLinesReEnablesWhatPhase1StoppedOnly` | The one case where a listed VPN that was already up still gets an enable: phase 1 stopped it to converge the mate, so this command is responsible for bringing it back. The same VPN in the same state with phase 1 skipped must produce NO enable -- that difference is the point, because the no-phase-1 run is the common one. Also pins that an unlisted VPN phase 1 already stopped is reported as disabled without a second shutdown being sent |
| `TestMateConvergenceShutdownsIsDeterministic` | Phase 1's shutdown set -- a second map range alongside `replicationVPNLines`' own -- is sorted the same way, and is keyed on ADMIN STATE ALONE rather than `Replicating()`: a VPN enabled with no resolved role yet must still be shut down, because the broker's mate-change precondition is about enablement, not role. `#config-sync` (admin `-`) never appears |
| `TestConfigureReplicationReadsTypeOffReadMateConfig` | The broker type comes off `readMateConfig`'s own `show replication` round trip -- its echoed login banner -- not a dedicated call, so `Ops.brokerType` is gone. The responder answers only the scripts the command actually needs, with no `banner` case, which is what proves nothing else was asked for. It drives LISTED VPNs, because phase 1's own shutdowns now cover the unlisted ones and a run with nothing listed would correctly send no phase-2 chunk |
| `TestConfigureReplicationSkipsPhase2WhenPhase1DidItAll` | When the mate differs and the env file lists no VPN, phase 1 stops every replicating VPN and phase 2 has nothing left to say, so no second chunk is sent. Before a role could be set in place, phase 2 always had work here because it re-sent a shutdown to each VPN phase 1 had just stopped -- a second round trip and a second chance for the broker to refuse a line, for no change in state. Those VPNs are still REPORTED as disabled, because the report describes the end state rather than which phase produced it |
| `TestConfigureReplicationSkipsMateWhenAlreadyMatching` | The core safety property: when the mate configuration already matches the env file, phase 1 writes NOTHING and stops no VPN, so the common case (every re-run after the first) causes no outage. It drives LISTED VPNs on purpose, and asserts phase 2 still ran -- without that the test could not tell a skipped phase 1 from a whole apply returning early once the mate matched, and the second would silently stop applying every role |
| `TestConfigureReplicationPhase1BodyOrderIsShutdownsThenRemovalsThenMate` | The owner's specified phase-1 body order: every currently-enabled VPN shut down first (sorted), THEN the removals, THEN the new mate lines -- removals before the new lines so a changed virtual-router-name never collides with the one already set |
| `TestConfigureReplicationRefusesAMissingListedVPN` | The refuse-before-write check: a listed VPN this broker's own `show message-vpn * replication` does not report is refused before anything is written, naming the missing VPN -- a bare `message-vpn <name>` MODIFIES an existing VPN on the broker's own grammar, so an absent one would be rejected mid-phase-2 under stop-on-error and leave every listed VPN after it shut down and never re-enabled |
| `TestConfigureReplicationPhase1RejectionStopsBeforePhase2` | A phase-1 rejection: the error names the phase, says a line was refused rather than the broker being unreachable, says nothing is rolled back, points at the two `show` reports, and NAMES the VPNs left with replication down -- a category like "every VPN this broker was replicating" reads as informative and is not actionable, and the names exist nowhere else. It must also NOT claim all of them were stopped, since phase 1 sends the shutdowns first and may have been refused partway through them. Phase 2 never running is asserted by the transport, not by the text |
| `TestConfigureReplicationClosingShowFailureStillReportsTheApply` | A display-only read failing is NOT the apply failing. Both write phases have already succeeded by the time the closing `show` runs, and the result is the only record of what they did -- built in memory, never read back -- so returning that read's error would discard it and tell an operator whose configuration landed perfectly that the command failed. They would then hunt for damage that is not there, or re-run a destructive command they did not need. It warns, reports, and leaves Status empty |
| `TestConfigureReplicationPhase2RejectionAfterPhase1Success` | The worse of the two failures: phase 1 succeeded, is NOT rolled back, and the error must say so and name both the VPNs it stopped to converge the mate and the listed ones phase 2 was working through. Phase 1 having actually run first is asserted by the transport |
| `TestConfigureReplicationTransportFailureIsNotReportedAsARejection` | A connection that dies mid-call is worded differently from a rejected line: the broker's stop-on-error guarantee only holds for a call that completed, so a transport failure says the outcome is NOT known rather than claiming the broker rejected anything |
| `TestRouterNameReadsTheDefaultVPNCaptureHeader` | `RouterName` end to end over a transport: the read goes to the node asked about, runs the bounded default-VPN capture rather than `show current-config all`, takes the name from the header past the login banner, and removes the script it uploaded |
| `TestRouterNameRefusesACaptureThatCannotNameTheBroker` | A failed read, a header with no `! Router:` line, and an empty or blank router name each end in an error and no name -- an empty name would match nothing in `replication.sites` -- with the transport cause kept |
| `TestConfigureReplicationReadFailuresWriteNothing` | A failed mate read, a banner naming neither platform, a mate report that does not parse and a failed VPN-table read each stop the convergence before either write phase, with the cause kept |
| `TestConfigureReplicationRefusesAListedNameItCannotSafelyUse` | A listed VPN name carrying a double quote (which would close the CLI operand) and the broker's internal `#config-sync` VPN (present in its own report, so the presence check would pass it) are refused with nothing written |
| `TestConfigureReplicationRefusesAnUnrenderableMateBeforeWriting` | A software HA pair's two hostnames cannot be written to an appliance: the render fails first and neither write phase runs, so replication is never shut down for a mate that cannot be written |
| `TestConfigureReplicationPhase2TransportFailureIsNotReportedAsARejection` | A connection dying during the per-VPN phase is worded as an unknown outcome naming phase 2, with the cause kept, and never as a rejected line; the mate already matches, so phase 1 does not run |
| `TestConfigureReplicationPhase2RejectionWithNothingListedSaysWhatItSent` | A rejected phase 2 whose only work is shutting down unlisted VPNs says so -- phase 1 skipped, no listed VPNs to apply -- instead of describing role-setting work it never had |
| `TestConfigureReplicationClosingVPNReadFailureStillReportsTheApply` | The second of the two closing reads failing is a warning, not a failed apply: the result survives with its roles, Status is empty, and the warning says the report is what the command did rather than what the broker now says |
| `TestRunMatePhaseWithNothingToSendAddsNoStrayBlankLine` | An empty phase 1 script is exactly the mode preamble: a joined empty block contributes no blank line (`newlineIf`) |

### scripts_test.go

Pins the generated broker CLI script text -- these strings are what the broker executes.

| Test | What it covers |
| --- | --- |
| `TestFixedScripts` | The five fixed scripts (show redundancy, release, no-release, show vpn, show vpn bare) match byte for byte |
| `TestRevertActivityTrailingSpace` | The redundancy-test revert keeps its trailing space |
| `TestAssertLeaderScript` | Asserts leader for router and all VPNs, ending with the config-sync database show |
| `TestServerCertScript` | The cert filename format plus the script's prefix, load line, and closing show |
| `TestDomainCertsScriptSorted` | The caller's order is emitted as given (no internal sort any more), with the right prefix/suffix, and the `certificate file` operand is the CA NAME itself -- the upload destination is `certPath(name)`, so the name IS the in-broker filename the operand resolves against |
| `TestDisableDefaultUsersScriptQuoting` | A VPN name containing a space stays one quoted token |
| `TestRemoveProductKeysScript` | The revocation form confirmed on a live broker, whole: `no product-key <key>` under the same preamble |
| `TestProductKeyScriptsShareAPreamble` | Apply and remove open with the same `home`/`enable`/`admin`, and neither ends with a `show product-key`: the transcript reaches the terminal, so the show would print every licence key back. A removal that reached `no product-key` from a different CLI context than the apply would fail in a way no test comparing only its own literal would catch |
| `TestProductKeysScript` | Exact script text for a list of keys |
| `TestDisableDefaultVPNScript` | The script shuts the VPN down and nothing else, asserted in both directions. It used to also shut down the default client-username, all twelve services and the plaintext downgrade -- two of which were wrong to bundle in: the default client-username belongs to `broker configure default-users`, which shuts it down in EVERY VPN rather than only this one, and disabling the plaintext downgrade is a broker-wide TLS decision that also made the operation unreversible |
| `TestEnableDefaultVPNScript` | The inverse, and the reason the disable script was narrowed: an operation that changed six things could not be undone by one that changes one. `no shutdown` restores exactly what `shutdown` took away, and must not re-open the plaintext downgrade |
| `TestParseVPNNames` | Column-based VPN parsing skips the legend, header, separator, comments, and blank lines |
| `TestParseVPNNamesSkipsARepeatedRule` | The regression the column-width rewrite nearly shipped. Reading the rule once and treating every later line as data means a REPEATED rule -- what a paginated report prints partway down -- is read as a row: its name column trims to a run of dashes, so a VPN literally named `-----...` joins the list. `ParseVPNReplication` documents the identical hazard, and this skips the repeated rule and the repeated header the same way |
| `TestParseVPNNamesKeepsAMultiWordName` | The name column's width is read from the rule rather than cut at a hardcoded column 32, and the whole column is the name rather than each whitespace field of it. `A VPN WITH LONG NAME AND SPACES` used to arrive as six VPNs matching nothing, so the real VPN's default client-username was never shut down and nothing said so |
| `TestParseVPNNamesNoSeparator` | Output without a separator row yields no names |
| `TestGatherConfigsScript` | Prefix, first show command, one line per configured show, and a closing `home`, `no paging`, `enable`, `admin` (no `end`) reaching `gather-diagnostics days-of-history N` with the number BARE -- quoted, as a literal copy of 069's bash quote-splice sent it, the broker refuses it and `cli -Apes` still exits 0 -- carrying `no-encrypt` by default and not under `Encrypt` |
| `TestArchiveConfigsScript` | The show output is packed with `tar -czf` around a directory named by `$1`, so per-node archives unpack side by side; `set -e`, no `zip`, and the staging dir, the archive and an older version's `cli-out` and zip are cleared before the `mv` -- otherwise the mv nests into a leftover and the archive carries an earlier failed run's output |
| `TestEveryScriptTurnsPagingOffAfterHome` | Every script generator emits `no paging` immediately after every `home`. A paginated report re-prints its column header and rule partway down, and the rule then reads as a data row of all dashes -- which is how `show message-vpn * replication` grew a phantom VPN named after its own separator. The parsers tolerate a repeat as a backstop; turning paging off at the source is the fix. It walks every generator rather than the ones that came to mind, because the gap it closes was exactly a set of scripts written with `home` and without `no paging` |

### sections_test.go

The baked-in classification `import-config` applies to each broker-level section of a
`show current-config` capture (`sections.go`). Every property here traces to a real risk: a
misclassified or unmatched section either silently fails to apply configuration the operator
chose to keep, or applies something (a service bounce, a credential overwrite, an HA-breaking
change) the operator deliberately excluded. Real line text is copied by hand from a live
broker's semp/all.cli, cited by line number, and semp/import-decisions.md carries the
operator's own reasoning per section -- docs/import.md (generated from `Rules()` by
`importdoc_test.go`) is the published classification this file must agree with.

| Test | What it covers |
| --- | --- |
| `TestSectionsRuleForExactMatch` | Every rule `Rules()` advertises is found again by `RuleFor` under its own `Section`, as itself -- guards against `RuleFor` drifting from the backing table (a rule appended but unreachable, or an earlier duplicate shadowing a later one) |
| `TestSectionsRuleForPrefixMatch` | Prefix matching against the full quoted section comments the broker actually emits (an LDAP/RADIUS/domain-CA/authentication profile name, or the redundancy PSK's one Solace-internal singleton name): equality alone would need one rule per possible operator-chosen name |
| `TestSectionsIsPrefixSection` | The membership list `RuleFor`'s prefix loop consults: every listed section matches, and near-misses (an exact-rule section that is itself a text-prefix of another, a trailing space) do not |
| `TestSectionsExactRuleNotShadowedByPrefix` | `"Configure Routing"` (ApplyFiltered, drops the host interface line) is a literal text-prefix of `"Configure Routing MNR"` (Apply, unfiltered) -- neither is in `prefixSections`, so `RuleFor` must resolve the MNR section by equality and not inherit the shorter rule's disposition or line filter |
| `TestSectionsRuleForUnknownAndEmpty` | A caller that gets `ok=false` can trust it completely: empty, an unseen section, wrong case, leading whitespace, and one letter off an exact rule all return the zero `SectionRule` alongside `ok=false`, never a non-zero leftover |
| `TestSectionsSkipDispositions` | The exact `Skip` disposition, by name, for every section the operator decided must never be applied (System, SEMP/Matelink/Redundancy Service, Router Name, Redundancy, Config Sync, Redundancy PSK) -- and that the table has EXACTLY that many `Skip` rules, so one added or removed without updating this test still fails |
| `TestSectionsSkipApplianceDispositions` | The same exact-count check for every appliance-only section (Ethernet/Lag/SolOsPhy Interfaces, ip vrf, DNS, Disk, Clock, Clock Synchronization, SNMP) |
| `TestSectionsDropRoutingInterfaceLine` | `dropRoutingInterfaceLine` against the real "Configure Routing" text (semp/all.cli:134-136): drops `interface "intf0"` (host hardware) with or without its 2-space indent, keeps `mode dynamic-message-routing defer` (would silently disable DMR if dropped too) |
| `TestSectionsDropMessageSpoolLines` | `dropMessageSpoolLines` against the real "Message Spool" text (semp/all.cli:171-200): drops `max-spool-usage`, `spool-sync mode`, and the shutdown/no-shutdown pair; keeps event thresholds, the defragment schedule, and near-miss lines (`spool-sync mirrored ...`, `max-cache-usage`) that must not match |
| `TestSectionsCreateHardwareSharesMessageSpoolPredicate` | "Create hardware" and "Message Spool" filter with the IDENTICAL `DropLines` predicate (compared by function pointer), not two hand-written copies that could drift apart |
| `TestSectionsFirstIsCreateLoggingOnly` | Exactly one section is `First`, and it is "Create logging" -- a second `First` section would fight over its own isolated invocation, and "Create logging" losing `First` would let whatever shares its script silently never run |
| `TestSectionsRulesOrderStable` | `Rules()` returns the same content and order on repeated calls (docs/import.md's row order IS this order, so nondeterminism would make the generated-doc comparison flap independent of any real change), and pins the documented file order at both ends: "Configure System" first, "Configure Management Message Vpn" last |
| `TestSectionsRulesReturnsCopy` | `Rules()` hands out a defensive copy of the backing array -- mutating a caller's result must not corrupt the baked-in classification for a later or concurrent caller |

### semp_test.go

The SEMP-over-HTTP mate control channel in isolation: port resolution, curl config
rendering, reply parsing, and the preflight/revert-activity request shapes.

Every TLS-related case below sets `serverCert` (a `config.TLS{Cert, CertKey}` pair) as the
precondition that makes the broker serve its 1943 listener at all -- port resolution and both
mate calls prefer TLS only when it is actually configured, which is what keeps a plaintext HA
group working unchanged.

| Test | What it covers |
| --- | --- |
| `TestSempPortHostMode` | Host network mode (`network.mode: host`, stated) with a server certificate configured resolves to the broker's own TLS port 1943 |
| `TestSempPortEmptyModeIsBridge` | An empty `network.mode` -- no longer defaulted -- is bridge: the SEMP port comes from `network.ports`, or is refused naming `network.ports`, never the host-network ports |
| `TestSempPortWithoutCertificateStaysPlaintext` | The guard against breaking a working plaintext group: with no `tls.cert`/`certKey` the 1943 listener never comes up, so host mode and a bridge mapping of both ports both resolve to plaintext 8080, and a bridge mapping of ONLY 1943 with no certificate refuses loud naming `tls.cert` rather than advising a port to map |
| `TestSempPortBridgePrefersTLS` | A bridge mapping exposing 1943 wins even when 8080 is also mapped, tolerating a `/tcp` suffix and a host-IP-qualified publish |
| `TestSempPortBridgeFallsBackToPlaintext` | With no TLS mapping present the plaintext 8080 mapping is used instead, same tolerances as the TLS case |
| `TestSempPortFindsABarePort` | A bare `8080` in a bridge's `network.ports` is found as the mate's plaintext SEMP port; a bare `8080/udp` is not the listener, so the bridge refusal stands |
| `TestBackupSEMPPreflightRefusesAnUnsetAdminPassEnv` | After a light load whose `semp.adminPassEnv` names an unset variable, the mate preflight fails naming the key and sends no request |
| `TestSempPortBridgeRefusesNoMapping` | A bridge ports list without a tcp 8080 mapping refuses loud, naming network.ports (a udp mapping does not count) and the other way out, `<platform>.network.mode: host` -- bridge is the default now, so an HA member that never listed its SEMP port lands here |
| `TestCurlConfigLineEscapesQuotes` | Backslashes and double quotes in a config value are escaped, never corrupting the `-K -` config |
| `TestSempV1OKMatchesExecuteResultOK` | `<execute-result code="ok"/>` is matched in any attribute order |
| `TestSempV1OKRejectsErrorReply` | A code="fail" reply, a reply with no execute-result, and an empty reply are all not ok |
| `TestHTTPBodyStripsHeaders` | The header block is stripped for both CRLF and LF separators; a body with no separator passes through |
| `TestLastHTTPStatus` | The final status line wins (100 Continue tolerated); no status reads as a named placeholder |
| `TestBackupSEMPPreflightSuccess` | With a server certificate configured and no `tls.cas`, the mate is reached over https on 1943 with certificate verification disabled and a warning naming `tls.cas` as the fix; exactly one call |
| `TestBackupSEMPPreflightPlaintextWarns` | With no server certificate the mate is reached over plain http on 8080 exactly as before this change, but a warning fires first naming that the admin credentials cross the network unencrypted |
| `TestBackupSEMPPreflightMissingIP` | An empty redundancy.backup.addr refuses before any transport call, naming the field |
| `TestBackupSEMPPreflightNon2xx` | A non-2xx reply fails naming the status and the actionable causes |
| `TestBackupSEMPPreflightTransportError` | A transport error is wrapped with the host-to-host reachability hint |
| `TestBackupRevertActivitySuccess` | With a server certificate configured and no `tls.cas`: exact argv (`curl -is -K - https://<mate>:1943/SEMP`) with the user, data and insecure config lines on stdin, a warning naming `tls.cas`, and one call -- callers own the preflight |
| `TestBackupRevertActivityCredsAndBodyNeverInArgv` | The S3 boundary: no argv token carries the password or the RPC body |
| `TestBackupRevertActivityNon2xx` | A non-2xx reply fails on the status even when the body says ok |
| `TestBackupRevertActivityRPCNotOK` | A 2xx reply without code="ok" fails, dumping the header-stripped reply |
| `TestBackupRevertActivityBridgePlaintextOnly` | The last-resort branch: a bridge mapping only 8080 (1943 unmapped, even with a certificate configured) keeps today's plain http:// on the mapped port, but now warns first that the credentials are crossing the wire unencrypted |
| `TestBackupRevertActivityBridgeTLSNoCA` | A bridge mapping exposing 1943 is preferred over a mapped 8080; with no `tls.cas` configured, verification is disabled (self-signed broker cert is the normal case) and a warning names `tls.cas` |
| `TestBackupRevertActivityTLSIgnoresTLSCAs` | The opposite of what the row here used to claim. There was a "fully verified" branch passing `tls.cas[0]` to curl's `--cacert`, and it could not have worked: curl is exec'd INSIDE the broker container while `tls.cas` names files on the HOST running this tool, and nothing mounts CA material into the broker -- domain CAs go into the broker's own trust store via `broker configure domain-certs`, not onto a path curl can read. Now that host paths resolve against the env file's directory the value is unambiguously a host path, so the branch is gone rather than silently pointing curl at a file that is not there, and the warning is required even with CAs configured: the channel is encrypted, the mate's identity is not checked |
| `TestSempCurlSendsTheCallersCredential` | The SEMP login is a parameter, not a field read off the local config. It used to be hardcoded to `config.AdminUser` + `semp.adminPass`, which was correct while the only remote was the HA mate -- same deployment, same password -- but a REPLICATION mate is a different broker with its own credential, so leaving it hardcoded would send this deployment's admin password across a WAN. The check is two-sided: the caller's password present, the LOCAL one absent, and exactly one `user` line |
| `TestLocalAdminIsTheDeploymentsOwnLogin` | `LocalAdmin()` is `config.AdminUser` + `semp.adminPass`, pinning what the HA callers pass so the credential lift cannot quietly change the login those paths have always used |

### sempmate_test.go

| Test | What it covers |
| --- | --- |
| `TestSEMPMateURLAndCredential` | The channel dials the SITE's endpoint with the SITE's password, never this deployment's. A DR mate is a different broker: sending `semp.adminPass` would fail at best and, if the two happened to match, hide the misconfiguration until the day they diverged. `insecure: true` reaches curl, and no password reaches argv |
| `TestSEMPMateRequestShapes` | Every request body, pinned against the request XSD: `show replication`, `show message-vpn * replication`, `show redundancy`, and both role writes. The write has NO `<admin>` wrapper (`rpc > admin` has no `message-vpn` child at all), `vpn-name` comes FIRST because the schema puts it in an `xs:sequence` ahead of the sub-command choice, and the role operand is an EMPTY element rather than text |
| `TestSEMPMateEscapesTheVPNName` | A hand-built body is escaped. The bodies are assembled as strings because element ORDER is load-bearing, which makes escaping this code's job -- an operator-chosen name carrying `&` or `<` would otherwise produce a malformed document, or a different one than intended |
| `TestSEMPMateChecksExecuteResult` | A 200 OK is not taken as success. `execute-result` is a SIBLING of `<rpc>` under `<rpc-reply>` and carries its verdict in the `code` ATTRIBUTE, so a reply can be HTTP 200 and still say fail -- exactly the shape a rejected role change takes. The broker's own `reason` survives into the error |
| `TestSEMPMateReadsBothMateShapes` | The advantage this leg has over the CLI one: `show replication` over the CLI prints two different LAYOUTS and needs the broker type to pick a parser, but its SEMP reply models both as sibling structures under one `<mate>` -- an appliance fills `<connect-via>` with a `<connect-ports>` trio, software fills `<mate-list>` -- so whichever is populated says which broker it is and nothing is discovered. Also: a port of zero is an unconfigured transport, not port 0 |
| `TestSEMPMateReadsRolesTriState` | The reply enumerations decode including `n/a`, which must not fold into standby or a switch could promote against a VPN it cannot see. A VPN name with spaces survives (element text here, unlike the CLI's fixed-width table), the list narrows to what was asked about, and a value outside the enumeration fails loudly rather than being guessed at |
| `TestSEMPMatePrimaryActive` | The activity read, which is per VIRTUAL ROUTER rather than per node -- a chassis reports one activity for its primary virtual router and another for its backup. Standalone (`config-status` not Enabled) passes, being its own only node |
| `TestSEMPMateRejectsANonSEMPSite` | A site declaring `via.kubernetes` is refused here rather than silently driven over the wrong mechanism |
| `TestSEMPMateSetRoleRefusesNA` | `n/a` is not writable and never reaches the broker -- the same guard the CLI leg has, so the two channels cannot diverge on it |
| `TestSEMPMatePlainTextURL` | `tls: false` produces `http` on the declared port and sends no TLS options: the declared-not-inferred choice the site block exists to make explicit |
| `TestSEMPMateDescribeNamesTheSiteAndEndpoint` | `Describe` names the site and its SEMP endpoint, which is what a two-site flow's errors say about the side they concern |
| `TestSEMPMateEveryCallSurfacesATransportFailure` | A curl that cannot run reaches the caller from Preflight, ShowReplication, ReadRoles, PrimaryActive, Status and SetRole with its cause intact and the endpoint named, never the site's password in the error, and the password and request body never in argv |
| `TestSEMPMateRefusesAReplyThatIsNotASuccessfulSEMPResponse` | A non-2xx status, a reply with no HTTP status at all and a 200 whose body is not XML are each refused with what to check, the preflight naming the site it could not reach, and the body of a failed reply never echoed |
| `TestSEMPMateStatusIsBothReportsInOrder` | `Status` returns the mate report, a newline and the per-VPN report, each as the broker sent it, from exactly two requests |
| `TestSEMPMateStatusFailsOnEitherReport` | Status is all or nothing: a failed first report fails it without sending the second, a failed second report fails it too, and neither returns a partial report |
| `TestSEMPMateShowReplicationRefusesAReplyItCannotRead` | A reply that parses as XML but not as a mate fails naming the site and the fault -- a non-numeric port, a transport outside the three-word vocabulary, an address that is not host:port -- while an appliance connect-via with a blank address is skipped, not an error |
| `TestSEMPMateReadRolesRefusesAnUnknownAdminState` | The admin-state half of the tri-state rule: a value outside enabled, shutdown and n/a is refused naming the VPN and the value, with nothing returned to act on |

### switchplan_test.go

| Test | What it covers |
| --- | --- |
| `TestBuildSwitchPlanConverged` | A pair already matching the file produces an EMPTY plan and reports what it skipped. Empty is what stops a no-op run demanding an exact-`yes`: asking a destructive question about a run that destroys nothing teaches an operator to answer without reading |
| `TestBuildSwitchPlanMovesOneVPN` | The single-VPN failover, and the reason the plan skips rather than sweeping: the VPN that is not moving is never demoted, so its clients stay connected |
| `TestBuildSwitchPlanNeverDemotesTheTarget` | The demotion lands on the site the file does NOT name, so a VPN is never taken down at the site it is about to be promoted at. That is what makes the demotion safe to issue unconditionally |
| `TestBuildSwitchPlanPromoteNeverPrecedesDemote` | A property over the phase ORDER across every reachable role combination, not an example: demote, then confirm, then promote. The invariant the whole design rests on |
| `TestBuildSwitchPlanRefusesSplitBrain` | A VPN arriving ACTIVE AT BOTH sites stops the run rather than being silently repaired. Demoting one side picks a winner, and which site keeps its spooled messages is not a decision to make for the operator; the message names the VPN, both sites and which the file favours |
| `TestBuildSwitchPlanRefusesUnusableVPNs` | A switch only moves roles: a listed VPN missing at a site, one with replication shut down, and one reporting `n/a` each refuse, and the message points at `configure data-replication`, which is what creates and enables them |
| `TestBuildSwitchPlanRefusesAnUnknownActiveAt` | An `activeAt` naming neither site is caught here as well as at config load -- the plan is built from two site states a caller supplies, which could disagree with the file |
| `TestBuildSwitchPlanRefusesOneSiteTwice` | Both sides reporting the same site is refused, since every "the other site" decision would otherwise be meaningless |
| `TestSwitchPreflightHealthyPair` | The gate passes on a pair where both primaries hold activity and each broker names the other |
| `TestSwitchPreflightRequiresThePrimaryActive` | A switch runs only when each site is on its own PRIMARY HA node. The replication role is config-synced, so this is not about where a write lands -- it is about not stacking a cross-site role change on top of a local failover, and it is the honest failure for the case that actually bites: when the backup is active BECAUSE the primary is down, the primary is the node this tool addresses, so the run would fail anyway. The remedy names `redundancy revert-activity` and NOT `assert-leader`, which no longer reverts activity |
| `TestSwitchPreflightStandalonePasses` | A broker with no HA group is not refused for failing to hold activity it cannot hold -- it is its own only node |
| `TestSwitchPreflightRequiresMatchingVirtualRouterNames` | Each broker must name the OTHER site's declared `virtualRouterName` as its replication mate. A mismatch means the file names a site the broker has never heard of, `configure data-replication` has not been run since the block changed, or the tool is talking to a node whose virtual router is not the one the pair was built around |
| `TestSwitchPreflightRunsBeforeAnyWrite` | Every refusal happens with the pair untouched, which is the whole reason these are a preflight rather than a step |
| `TestExecuteSwitchPlanOrder` | The writes land in the only safe order: the demotion at one site, then the promotion at the other, with the read-backs between |
| `TestExecuteSwitchPlanStopsOnUnconfirmedDemotion` | A demotion that is ACCEPTED but not applied -- what `cli -Apes` exiting 0 on a rejected line looks like -- stops the run before any promotion, and the error says the VPN is standby at both sites: unavailable, not corrupted, so an operator does not go looking for data loss |
| `TestExecuteSwitchPlanStopsOnSetRoleError` | A rejected write stops the run with nothing promoted |
| `TestExecuteSwitchPlanRefusesToPromoteAgainstStaleState` | The window-closing test: something outside the run moves a role between the confirmation and the promotion, and the re-read immediately before promoting sees it and refuses. Promoting against an unread state is precisely how two actives happen |
| `TestExecuteSwitchPlanEmptyDoesNothing` | An empty plan writes nothing at all |
| `TestSwitchPlanReportsWhatItMoves` | The non-empty side of `Empty` and `Moves`: a plan that moves VPNs is not empty (so the exact-yes gate applies) and `Moves` lists exactly the promoted VPNs, sorted |
| `TestBuildSwitchPlanNamesEveryUnusableVPNTogether` | A VPN missing at one site and another with replication shut down at the other are reported in one refusal, joined in one sentence, with the command that fixes both |
| `TestSwitchPreflightSurfacesAFailedReadAsItself` | An unreachable channel, a failing primary-activity read and a failing mate-name read each return that failure, not a 'refusing to switch' verdict on the pair, and write nothing |
| `TestSwitchPreflightNeedsExactlyTwoSites` | One channel and three channels are both refused by the pairing check before any broker is asked what it names as its mate |
| `TestExecuteSwitchPlanRefusesASiteItHasNoChannelFor` | A demotion or promotion naming a site with no channel stops at that action with the site named and nothing written, rather than being skipped |
| `TestExecuteSwitchPlanReturnsAFailedPromotionAfterTheDemotionLanded` | A promotion refused after a confirmed demotion returns the broker's own error unwrapped, and leaves the VPN standby at both sites with the one attempted promotion on record |
| `TestExecuteSwitchPlanStopsWhenAReadBackFails` | A failing confirmation read and a failing pre-promotion re-read each stop the run with the site named and the cause kept, and nothing is promoted |

### transcript_test.go

What a `cli -Apes` capture has that a script does not: the CLI transcript around it. A
real export (2026-09-11) showed the login banner, the licence text and every echoed
prompt+command landing in stdout ahead of the `! BEGIN` header, and these tests pin the
three consequences. Two real banners live here as fixtures (`testBannerSoftware`,
`testBannerAppliance`, credential-free) and are what the importops tests can as the
target's banner; `testdata/currentconfig_remove_default.cli` is a real, credential-free
`show current-config message-vpn default remove`.

| Test | What it covers |
| --- | --- |
| `TestTranscriptBannerType` | `bannerType` reads software vs appliance off the login banner -- both real banners, plus each with its licence URL removed to prove the product-line fallback, plus no-banner and empty as `BrokerUnknown`. This replaced a `show version` scan whose expected string a real target never printed, so a valid first import was refused |
| `TestTranscriptStripCutsAtBegin` | `stripTranscript` cuts a capture at the broker's own `! BEGIN` line (which the broker emits with a leading space), is idempotent on already-clean input, and refuses output with no BEGIN -- the guard that keeps `xps-ps-01> home` from being replayed as a command, invisibly, since `cli -Apes` exits 0 |
| `TestTranscriptPreambleForApply` | an apply script keeps only the mode commands and the interpreter pragmas from a captured preamble: banner and echoed prompts are dropped, `! pragma:interpreter:relaxed-db-restore` is kept -- an earlier filter that dropped every `!` line to remove the header dropped that pragma with it |
| `TestTranscriptTeardownFixtureResetsNotDeletes` | the real `remove` capture parses, never negates a `message-vpn` opener or a `"default"`-named object, and DOES emit reset blocks for the default VPN, client-username, client-profile and acl-profile -- the property that lets import carry no reserved-name filter and no `default` branch |

### verify_local_test.go

Node-local role detection (LocalRole, DetectRole) and the primary-driven redundancy test the
container platforms use, RedundancyCoordinated -- the one-invocation failover exercise whose
only cross-host touch is the SEMP revert-activity. assert-leader touches only the node it
asserts from on every platform, so its tests sit with the other Leader tests in broker_test.go
and coverage_test.go.

| Test | What it covers |
| --- | --- |
| `TestLocalRole` | Role detection: an explicit arg wins, host name matches the node table case-insensitively (including FQDN vs short name and a mixed-case host against a lower-case config), no match and bad args fail loud |
| `TestLocalRoleCaseInsensitiveConfigUpper` | The other half of the fold: an upper-case configured node name still matches a lower-case hostname |
| `TestLocalRoleAmbiguousHostname` | Two node-table entries sharing one configured name fail loud, naming every role the hostname matched, instead of silently returning the first |
| `TestLocalRoleExplicitArgSkipsAmbiguityCheck` | An explicit role argument wins outright and skips detection, even against a node table ambiguous enough that detection alone would fail |
| `TestDetectRoleByAddress` | Detection's SECOND pass: a host whose name matches nothing is identified by matching its own interface addresses against `redundancy.*.addr`, and `how` says which address. This is the cloud case -- an instance reporting `ip-10-0-0-12` while the env file names the broker `bkp-host`, so the routername and the OS hostname are legitimately unrelated |
| `TestDetectRoleNameBeatsAddress` | Order, not preference: a host named after the primary but numbered as the backup resolves to primary. The name is what the broker is called; an address can be shared by more than one interface |
| `TestDetectRoleAmbiguousAddress` | The address half of the ambiguity guard: one address configured for two roles fails loud naming both, and says the match was by address |
| `TestDetectRoleNoMatchNamesBothPasses` | The no-match error names the hostname, BOTH lookups (`redundancy.*.name` and `redundancy.*.addr`) and the roles that can be passed instead -- otherwise someone adds an `addr` to a file that already has one and cannot see why nothing changed |
| `TestDetectRoleAddrsError` | A failed interface read surfaces as its own error carrying the cause and the hostname, not as a bare "no match" that sends the operator to the node table |
| `TestDefaultLocalAddrs` | The unseamed path returns BARE addresses: `net.InterfaceAddrs` yields CIDRs, and leaving the `/24` on would make every `addr` match fail silently |
| `TestLocalAddrsFallsBackToTheDefault` | The seam's nil branch -- an `Ops` built without one reads the real machine, which is the production path |
| `TestRedundancyCoordinatedStandaloneSkips` | No calls in standalone mode |
| `TestRedundancyCoordinatedRejectsNonPrimary` | Backup and monitor hosts, and an explicit backup arg, are rejected before any call |
| `TestRedundancyCoordinatedBadRoleArg` | A bad explicit role argument propagates |
| `TestRedundancyCoordinatedInitialShowError` | An initial `show redundancy` error propagates |
| `TestRedundancyCoordinatedUnhealthyPrimary` | An unhealthy primary fails loud without touching the mate or releasing activity |
| `TestRedundancyCoordinatedMissingMateIP` | A missing redundancy.backup.addr refuses, named in the error, before anything is released |
| `TestRedundancyCoordinatedPreflightUnreachable` | The mate is reached BEFORE the first mutation: a failed preflight aborts with no release sent |
| `TestRedundancyCoordinatedSuccess` | Full run consumes the scripted sequence: release + un-release uploaded, exactly two SEMP calls (monitor GET, then the RPC as a data line on stdin), credentials and body never in argv |
| `TestRedundancyCoordinatedStandbyPrimaryStillReverts` | A standby-start skips the release walk but still reverts the mate and waits for activity to come home |
| `TestRedundancyCoordinatedNeverTargetsBackupRole` | The node-local-transport invariant: every transport call targets config.Primary -- config.Backup would silently re-read the local broker |
| `TestRedundancyCoordinatedNeitherActive` | No active mate observed after the release walk fails loud with only the preflight sent (no revert POST) |
| `TestRedundancyCoordinatedMateRPCNotOK` | A 2xx SEMP reply without code="ok" surfaces the mate's reply |
| `TestRedundancyCoordinatedRevertTimeout` | Activity never returning to the primary reports the bounded timeout (the revert was sent) |
| `TestRedundancyCoordinatedReleaseError` | A failed release exec stops before any show-rd poll (only the initial read happened) |
| `TestRedundancyCoordinatedReleasedTimeout` | A release that never converges times out and never sends no-release |
| `TestRedundancyCoordinatedNoReleaseError` | A failed no-release exec surfaces instead of proceeding to the un-released poll |
| `TestRedundancyCoordinatedUnreleasedTimeout` | An un-release that never converges times out without reverting the mate |
| `TestLocalRoleDefaultHostname` | With the seam unset, the real `os.Hostname` is used and an off-table host fails loud |
| `TestLocalRoleHostnameError` | LocalRole wraps and returns a Hostname read failure instead of matching a garbage host against the node table |
| `TestBackupActivityStateReadsTheMateColumn` | `backupActivityState` reads the `Activity Status` line for exactly "Mate Active"; local-active, standby, empty output, and the phrase appearing under an unrelated label all read false |
| `TestShowRedundancyIsReadOnly` | The `showRD` read issues exactly one `show redundancy` CLI script on the named role and nothing else, since a probe calls it to decide whether a mutation is safe |

### appliance_test.go

What only a real APPLIANCE capture can settle. Every classification in `sections.go` was
originally reasoned from software captures, where the appliance-only sections are empty --
so `skip-appliance` was an assertion about a section nobody had seen carry anything.
`semp/show-currentconfig-all.out` (soltr/10_4_1, 9MB, 10 message-VPNs) turns that reasoning
into evidence, and found one section with no rule at all. Gitignored, so every test here
skips when it is absent.

| Test | Proves |
| --- | --- |
| `TestApplianceCaptureIsReadAsAnAppliance` | The pre-10.25.4 header form is discriminated correctly: `soltr/10_4_1` (appliance) versus `soltr/10_4_1VMR` (software) differ by three characters, and the entire cross-type refusal rests on reading them apart |
| `TestEveryApplianceBrokerSectionIsClassified` | No broker-region section on a real appliance is unclassified. This is the gap-finder that caught `Configure Hostname` -- empty in both software captures, carrying `hostname "<name>" defer` here, which is node identity like Configure Router Name. Broker region only: VPN-region blocks are rendered per VPN and deliberately never classified |
| `TestApplianceOnlySectionsCarryContent` | The `skip-appliance` rules are load bearing, not speculative: Ethernet, Lag, DNS, SNMP and `ip vrf` all carry real content on an appliance. `ip vrf` appears TWICE (management, msg-backbone), which is what validates matching that section by prefix rather than equality |
| `TestApplianceReplicationGrammarDiffersFromSoftware` | Records a platform difference at the SAME broker version: software writes `replication mate connect-via "host:port" "ssl"` as its own repeatable line, an appliance writes explicit `mate connect-port <n>` lines and hangs `connect-via` off the router-name line. Import is unaffected (cross-type is refused), but anything GENERATING replication config must render per type |

### driver_test.go

The generated apply script and the marker protocol it reports back through. Both halves
are pure, which matters: this script is what actually applies configuration to a
production broker, so there is no second code path a test could exercise instead.

| Test | Proves |
| --- | --- |
| `TestRenderDriverExactOutput` | The whole generated script for one chunk, matched EXACTLY rather than by Contains. It is shell that runs inside a production broker with the operator's configuration in it -- a stray quote, a lost `trap` or a heredoc that stops quoting are not things to find out about in production, and each changes this string |
| `TestRenderDriverQuotesChunkBodiesLiterally` | A body full of `$`, backticks and quotes reaches the broker byte for byte, and the heredoc delimiter is QUOTED -- an unquoted one would expand the configuration and silently apply something else |
| `TestRenderDriverRefusesABodyCarryingTheDelimiter` | A chunk containing the delimiter is refused: it would close its own heredoc and the remainder would execute as shell |
| `TestRenderDriverCleansUpEveryChunk` | The `trap` removes every chunk and the temp transcript on EXIT/INT/TERM, so an interrupted import leaves no credential-bearing configuration in `cliscripts` |
| `TestRenderDriverSanitisesChunkNamesInComments` | A newline in a chunk name (which is a message-VPN name, so operator-controlled) cannot escape its `#` comment and become code |
| `TestParseDriverOutputOutcomes` | The marker protocol and every way it can be wrong: all-applied, a failure with detail (legitimately no completion marker, since the driver exits there), output cut short, no markers at all, and a marker naming a chunk that was never sent. The last three are ERRORS -- read as success they would certify an import that did not happen -- and each error still hands back the chunks that did report (none when there were no markers), because those ran and the report has to say so |
| `TestParseDriverOutputDetectsGapsAndDuplicates` | What the terminator alone cannot catch: `SOLACE-UTIL-DONE` is not proof every chunk was reported, since a marker dropped or reordered in the MIDDLE still leaves the last result intact and the terminator present. Fewer results than chunks and a gap between reported chunks both error on the count mismatch; a chunk 0 marker reported twice (count matches, 2 results for 2 chunks) is the case that independently exercises the per-position check rather than the count check -- missing either would let a dropped OK for a TEARDOWN chunk omit a destroyed VPN from the report. Each error still hands back every chunk that reported, a gap's far side included, and a duplicated marker once |
| `TestParseDriverOutputSuccessCarriesNoDetail` | A successful chunk's result carries no transcript text; only a failure may, because applying a configuration repeats every credential in it |
| `TestKeywordPatternEscapesEachPhrase` | Each failure phrase is regex-escaped before it reaches `grep -E`, so a keyword with a metacharacter cannot match the wrong thing |
| `TestShQuoteHandlesASingleQuote` | POSIX single-quoting of an embedded quote (close, escape, reopen) -- there is no escape character inside single quotes |

### transform_test.go

The replay transformations ported from `semp/CurrentConfigParser.html`, the operator's
hand-built migration GUI. Where a rule exists because of something in the REAL capture the
test uses the real capture (`semp/all.cli`, skipped when absent since it is gitignored),
because a hand-made input is exactly what missed these rules for so long.

| Test | Proves |
| --- | --- |
| `TestInjectVPNServiceShutdownCoversEveryRealPortLine` | Every VPN-level `service ... listen-port` line in the real capture is preceded by a shutdown. There were 48 and none was handled: they are indented CHILDREN of one `message-vpn` block, not blocks, so no block-level rule reached them -- and the broker refuses a port change while the transport is up while `cli -Apes` exits 0 when it does |
| `TestInjectVPNServiceShutdownFormPerTransport` | The exact shutdown per shape, including `web` -> websocket and `ssl web` -> websocket-secure. Granularity is the difficulty: mqtt carries four transports at once, so a blanket `service mqtt shutdown` would drop three to change one |
| `TestInjectVPNServiceShutdownLeavesColumnZeroAlone` | Broker-level port lines stay `InjectShutdown`'s, so no line gets two shutdowns from two rules |
| `TestInjectVPNServiceShutdownSkipsAnExistingGuard` | A capture that already shuts the transport down immediately before its port change gets nothing added |
| `TestShutdownDefaultClientUsername` | The `default` client-username gets a `shutdown` after its opener and keeps the artifact's own trailing state. It cannot be deleted, so it is edited in place and the broker refuses edits while it is enabled |
| `TestShutdownBridges` | Every `no shutdown` inside a bridge becomes `shutdown`, at both depths, indentation preserved. A bridge that comes up starts moving messages between two brokers before anyone has read the result |
| `TestRewriteAdminUsername` | `create username "admin"` becomes `username admin` -- admin always exists, so `create` is a duplicate and every attribute under it is lost with the block |
| `TestRewriteAdminUsernameFindsTheOpenerPastAPragma` | The rewrite targets `Block.Opener()`, not `Lines[0]`: a held `! pragma:` line is prepended, and rewriting index 0 blindly would corrupt the pragma and leave the `create` |
| `TestReorderVPNProfilesPutsProfilesLast` | client-profile/acl-profile/client-username move to the end of their own VPN and never cross a VPN boundary -- a username naming a profile the broker does not yet have is refused |
| `TestCollapseDuplicateLines` | Consecutive duplicates collapse; blank lines are exempt, since collapsing them only reflows the artifact |
| `TestClearExistingSyslogsOnlyForEntriesTheTargetHas` | `no syslog` is emitted only for a name the TARGET has. Both halves matter and pull opposite ways: `create syslog` for an existing entry is rejected, but `no syslog` for a missing one is itself an error |
| `TestClearExistingSyslogsAgainstTheRealCapture` | The three facts the syslog rule rests on, all guesses until a capture carried one: the section header carries the destination name (so the rule matches by PREFIX, not equality), the section is CLASSIFIED rather than falling through as unclassified (an unclassified one is never applied, so the removal would be emitted and the create would not), and the operand is quoted -- which is what the emitted removal mirrors |
| `TestClearExistingSyslogsNoTargetEntriesIsANoOp` | A target with no syslog configured -- the common case -- gets nothing added |
| `TestSyslogNamesReadsThroughTheQuoteAwareParser` | The target's syslog names come from parsed blocks, so a name with spaces survives -- the same failure that once filed an existing message-VPN as new |
| `TestNestedObjectsAreFoundDespiteTheParentKind` | The discovery the nested-object rules rest on: a client CA is not a column-0 block -- the section opens `authentication` and creates inside it, so `Block.Kind` is the PARENT and every Kind-keyed rule misses it, the same shape that hid the VPN-level service lines. Domain CAs (`ssl`) and virtual hostnames (`service`) are identical. Also asserts both sections are CLASSIFIED, since an unclassified one is never applied |
| `TestClearExistingNestedCoversAllThreeVerbs` | Three sections shipped applied-but-UNGUARDED: a `create` for a name the target already has is rejected, no capture emits a removal, and two carried a Reason claiming a delete-then-create that existed nowhere. Every such create is now immediately preceded by its own removal at the same indent -- the only placement correct at every depth, which the indent-6 LDAP group forced. The `no <verb> <name>` form is VERIFIED against Solace's CLI reference, which documents each as `[create \| no] <verb-name>` |
| `TestClearExistingClientCAsIntersects` | A client CA is cleared only when the target HAS it AND the artifact re-creates it. Without the target half the removal errors on an absent CA; without the artifact half the import deletes trust material the target's own operator added -- and a client CA decides which clients the broker accepts |
| `TestClearTargetVirtualHostnamesCoversBothHalves` | The OPPOSITE rule to the client CAs on an identical shape -- every virtual hostname the target has is cleared, artifact or not, because a stale DNS name pointing at this broker keeps answering for a name the imported configuration never claimed -- and the division of labour that delivers it. A name the artifact re-creates is cleared immediately before that create (the only placement correct at every nesting depth); a name with no create is rendered by `TargetOnlyRemovals` opening the `service` scope itself. Covers both together, since neither half alone is the property, and asserts an in-artifact name is not ALSO cleared as an orphan |
| `TestShutdownBridgesLinesAreExcusedByTheDiff` | Regression for the worst bug the chunked apply shipped with: EVERY artifact containing a bridge failed verification after a perfectly CLEAN apply. `ShutdownBridges` is the one transform that changes a line rather than adding one, and `ImportVerify` diffs the untransformed artifact directionally -- so it demanded a `no shutdown` the import had deliberately applied the opposite of. Also pins that the exemption is narrow and does not leak to non-bridge blocks |
| `TestTargetOnlyRemovalsWhenTheArtifactCreatesNone` | `clearNestedObjects` can only place a removal inside a block that CREATES that verb, so an artifact with no virtual hostnames had no such block and the clear silently did nothing -- precisely when a target carrying names the artifact does not has to be cleared. These removals open their own `service` scope, and a name the artifact re-creates is left to the block-level clear so it is not removed twice |
| `TestPrepareForApplyIsIdempotentOnTheRealCapture` | Running the whole pipeline twice adds no lines, per clear as well as in total. Several rules INSERT, and re-running a failed import is the documented recovery -- a transform that grew the script each pass would apply something different the second time. A populated TARGET is not enough to exercise the clears and believing it was left them dead for a while: every clear attaches its removal to a CREATE in the ARTIFACT, so both halves are taken from the capture that carries the object. The guard that each clear actually INSERTED is what stops the setup going quietly vacuous again; a total line count cannot stand in for it, because the transforms that ignore the target make the total grow either way |
| `TestClearNestedObjectsPlacesEachRemovalBesideItsOwnCreate` | `clearNestedObjects` on a hand-built artifact, so it runs on a fresh clone where the `semp/` captures behind the other nested-clear tests are absent: each removal goes immediately before its own create at that create's own indent, a bare operand is mirrored bare, an LDAP group's escaped commas survive at indent 6, a name nobody asked for gets nothing, and the caller's blocks are never edited in place |
| `TestClearNestedObjectsIsIdempotentAcrossARerun` | A second pass of the clear builds the same script -- re-running is the documented recovery after a failed import -- including for a create that is the first line of its block, where the removal inserted ahead of it is the previous line the guard finds on the next pass |
| `TestClearExistingNestedClearsOnlyWhatBothSidesCarry` | The intersection rule across client CAs, domain CAs and LDAP profiles without a real capture: only a name the target has AND the artifact re-creates is removed; the artifact's own names and the target-only names get nothing, an empty target leaves the artifact untouched, and a second pass changes nothing |
| `TestClearTargetVirtualHostnamesClearsEveryNameItFindsACreateFor` | The opposite rule for virtual hostnames on a hand-built artifact: a name the artifact re-creates is cleared beside its create, a name only the artifact has is left alone, and `TargetOnlyRemovals` renders the target's leftover under its own `service` scope without repeating the first |
| `TestNestedNamesSkipsEmptyAndRepeatedOperands` | `nestedNames` drops an empty operand and a name it has already seen, keeping first-seen order, so neither becomes a removal of nothing nor is cleared twice |
| `TestIntersectKeepsOnlySharedNamesInTheFirstListsOrder` | `intersect` returns the shared names in the first list's order, and an empty list on either side shares nothing rather than everything |
| `TestOpenerIndexOfACommentOnlyBlockIsZero` | `openerIndex` of a block holding only held `!` lines falls back to 0 rather than the slice length, so `insertAfterOpener` built on it stays inside the block |
| `TestPrepareForApplyIsIdempotentOnASyntheticArtifact` | `PrepareForApply` over a hand-built artifact and a target carrying one object per clear (syslog, client CA, domain CA, LDAP profile, virtual hostname): each clear inserts exactly one removal, and a second pass changes neither the block count nor a line -- the whole-pipeline idempotency net that `TestPrepareForApplyIsIdempotentOnTheRealCapture` provides only where `semp/` exists |

---

### verify_ops_test.go

The failure branches of `verify_ops.go` that `broker_test.go` and `coverage_test.go` leave open: a redundancy poll whose `show redundancy` read itself fails, every step of the diagnostics gather after its scripts reach the broker, a node failing among several, and the broker-reported names the gather turns into file paths.

| Test | What it covers |
| --- | --- |
| `TestReleaseToBackupStopsWhenAPollReadFails` | A `show redundancy` read that fails inside either poll of `releaseToBackup` is returned as itself, not retried into a timeout, and stops the sequence there: no no-release after a failed release read, and the no-release already sent stays on record |
| `TestRevertToPrimaryStopsWhenThePollReadFails` | The same distinction for the final poll: an unreadable redundancy pair after the revert was sent is the read failure, not 'timeout waiting for Primary to become active' |
| `TestGatherNodeUploadFailureReturnsTheErrorAndRunsNothing` | Either of a node's two gather-script uploads failing ends that node's collection with the upload's own error before anything is run on the broker |
| `TestGatherNodeReturnsTheFailureOfEachStepAndStillCleansUp` | The CLI gather, the hostname read, the archive and the intermediate-file removal each fail the node with their own error, and each still removes both uploaded scripts on the way out. A failure in the show-command archive's steps still downloads the bundle -- returning first left it on the broker, unnamed -- and only a failed CLI gather, which produced nothing, fetches none |
| `TestGatherNodeCleanupFailureOnlyWarns` | A failed removal of the uploaded gather scripts is a warning, not a failure of a gather that already succeeded |
| `TestDiagnosticsGathersEveryNodeDespiteAFailure` | A primary whose gather fails no longer stops the backup and monitor: both are still gathered (archive and bundle), and the error names the primary, says 1 of 3, and says where what was collected went |
| `TestGatherNodeRefusesAnUnexpectedBundlePath` | A reported bundle path that is not a plain `logs/<file>` (`logs/../x`, `logs/`, `/etc/x`, `other/x`, a space, a subdirectory) is refused quoting the value, neither downloaded nor removed -- it is broker output reaching a local file name and an in-broker `rm -rf` -- while the show-command archive is still collected |
| `TestGatherNodeRefusesAnUnsafeArchiveName` | A broker host name that is not a plain name (`../x`, `a/b`, a space), or a timestamp that would make the archive name one (`../x`), is refused before it names the local archive or the in-broker directory: nothing is archived and nothing downloaded |
| `TestDiagnosticsFetchesAnEncryptedBundle` | Under `Encrypt` the gather carries no `no-encrypt`, and the `.tgz.p7m` the broker reports is downloaded under its own name and removed from the broker |

### config_ops_test.go

The ops in `config_ops.go` that had no test of their own: `ExecShellScript`, the enable directions of the default-VPN and default-user ops (their disable twins are in `broker_test.go` and `coverage_test.go`), and the order `DomainCerts` loads in. Everything runs over the shared `fakeTransport`, so each test asserts the argv and the files the op put on the broker.

| Test | What it covers |
| --- | --- |
| `TestExecShellScriptUploadsRunsWithBashAndRemovesIt` | `ExecShellScript` end to end: streamed from disk to the jail root (never cliscripts, where the Solace CLI would read it), run as `bash <file>` with no stop-on-error skeleton, output shown in full, the uploaded file removed afterwards, and the run announced before it starts |
| `TestExecShellScriptNamesTheRemoteFileByBaseNameOnEitherSeparator` | One env file names one in-broker file whichever OS drives the run: a Windows path, a POSIX path and a bare name all land at the base name, and the local path travels to the upload untouched |
| `TestExecShellScriptRefusesAnUnsafeNameBeforeUploading` | The injection boundary on the remote filename: a space, a shell metacharacter, a `..` or an empty base name is refused before anything is uploaded, exec'd or removed |
| `TestExecShellScriptUploadFailureRunsNothing` | A failed upload stops there: the error names the script and keeps the cause, and nothing is run |
| `TestExecShellScriptFailureIsTheProcessExitStatusAndStillCleansUp` | A script that dies partway fails with its own exit status wrapped, the output it produced is still shown, and the uploaded file is still removed -- it may carry whatever the operator put in it |
| `TestExecShellScriptTrustsTheExitStatusNotTheTranscript` | The difference from `ExecCLI`: a script that exits 0 is a success however much `error:`, `busy` or `invalid command` text it printed, because bash reports one status for the whole run and an operator's own log lines are not rejections |
| `TestExecShellScriptCleanupFailureOnlyWarns` | The removal is best-effort: a failed `rm` is a warning that names the path left behind, not a failure of a script that already ran |
| `TestEnableDefaultVPNStartsTheVPNBackUpAndShowsTheList` | `EnableDefaultVPN` runs the enable script (never the disable one), then reads the VPN list back through the shared `show-vpn` read as the confirmation, and that read cleans up after itself |
| `TestEnableDefaultVPNFailureSkipsTheReadback` | A refused enable returns its cause and never reads the VPN list back, which would present a change that did not happen |
| `TestEnableDefaultUsersStartsEveryDefaultUserBackUp` | `EnableDefaultUsers` parses the VPN names out of the broker's own listing and applies `no shutdown` to each VPN's default client-username in one script -- never a bare `shutdown`, and never the disable script |
| `TestEnableDefaultUsersWarnsAndRunsNothingWhenNoVPNsParse` | When no VPN names parse, nothing runs and the warning names the enable direction, the one word that differs from the disable op's |
| `TestDomainCertsLoadsInSortedNameOrder` | `DomainCerts` uploads and generates its script in CA-name order regardless of the order the env file listed them in, so two runs of one configuration produce one script; the caller's slice is not reordered |

## internal/k8s

Everything driven through `kubectl`: the read-only permission preflight, prep, deploy,
operator, day-2 ops, secrets, and the pod transport, plus the operator's watch-list
algebra and the namespace occupancy gate, plus the mate channel that reaches a
replication site in another cluster, and the Secret read that supplies a mate's
password -- or this broker's own admin password, when the env file does not carry it.
323 tests across 19 files.

### adminsecret_test.go

The two states in which this tool does not hold the admin password -- a Secret it only
references, and none, the operator generating one -- and the deploy refused because it
would leave nobody holding it. `operatorManagedCfg()` is `haCfg()` in the latter state.

| Test | What it covers |
| --- | --- |
| `TestOperatorAdminSecretNameMatchesTheBrokerNames` | config spells the operator's generated name itself because it cannot import this package; this ties it to the names this package derives |
| `TestAdminSecretInUseFollowsTheStates` | The Secret the password is actually in: the configured one, the referenced one, or the operator's |
| `TestReadAdminPasswordArgvAndDecoding` | In both states the read is one key by jsonpath from that Secret, with this env file's cluster CLI, decoded with the trailing newline dropped |
| `TestReadAdminPasswordNamesTheNextStep` | A failed read keeps kubectl's cause and adds the next step for whichever Secret it was -- create it, or deploy first -- and the `get secrets` permission it needs |
| `TestReadAdminPasswordNamesTheUnsetVariable` | On a light load whose `semp.adminPassEnv` names an unset variable, the read goes to `<name>-admin`, and a failed read names the variable and the Secret `broker deploy` builds from it, never `kubernetes.secrets.credentials.existing`; a Config built in code still names the key |
| `TestReadAdminPasswordGuardsTheCommand` | A `kubernetes.cli` the module refuses (a privilege-escalation wrapper) is refused by the client built for the read, before anything runs |
| `TestReadAdminPasswordRefusesAMalformedReference` | The admin read shares the mate reader's reference check: a flag-shaped `kubernetes.namespace` or `kubernetes.secrets.credentials.existing` on a config that skipped Load is refused with no call made, naming the value |
| `TestAdminPasswordPreflight` | The deploy guard refuses exactly two deploys -- a running broker whose CR names an admin Secret the new CR would drop, and this broker's data PVC with no broker -- and passes a named Secret (no calls), a broker already on the operator's Secret, a first deploy, and a runner that answers nothing. Both reads are BY NAME (this broker's CR, its own data claims) and neither is probed: a read is not a requirement. A CR read the cluster refuses (kubectl's Forbidden) falls through to the data check, which still refuses over kept data and names the unread CR; a claims read it refuses is a warning naming what went unchecked and `semp.adminPass`, and the deploy proceeds -- but never past a running broker's dropped Secret reference, which the CR decides first, with no claims read after it. Any other failed claims read refuses with the way to skip the check. A CR that cannot be read (most often the CRD not installed yet) is not fatal alone, and the data claims decide, the refusal naming the failed read |

### matechannel_test.go

| Test | What it covers |
| --- | --- |
| `TestNewMateChannelArgv` | The exact kubectl argv, which is why this lives in `internal/k8s` at all (`internal/k8s` already imports `internal/broker`, so the reverse would be an import cycle): the SITE's own command, namespace and broker name; the pod named with the role LETTER (`-p-0`, not `-primary-0`, which names nothing); the script uploaded on stdin and then run by its RELATIVE name because the CLI's working directory is the scripts folder; and `no paging` after `home` |
| `TestNewMateChannelUsesTheSiteNotTheLocalDeployment` | The mistake the design exists to prevent: reaching a DR mate with THIS env file's namespace and broker name would quietly drive the local broker while reporting on the remote one |
| `TestNewMateChannelRemovesTheScriptItUploaded` | The leak this leg shipped with: the LOCAL leg has always deleted its uploaded scripts, this one did not, so every DR command over kubectl left a `.cli` file inside a broker belonging to the OTHER site -- the one place this tool writes into somebody else's cluster. Both subtests check the cleanup is last, names the script's absolute in-broker path, and goes to the SITE's namespace; the failed-run case is the one that matters, since a rejected run is exactly the one an operator re-runs |
| `TestPodNameForIsTheOneSpelling` | The mate channel names its pod through the shared rule rather than rebuilding it. It could not call `podName`, which takes a whole config, because a DR site is described by its own `via.kubernetes` block -- so it spelled the naming rule out by hand, which is how two spellings of one rule drift apart. Also pins that `podName` stays a wrapper rather than becoming a second spelling |
| `TestNewMateChannelGuardsTheSiteCommand` | The client rules run when the channel is BUILT, not only in `Validate` -- it is constructed straight from a `*config.Config` and must not assume `Validate` ever ran, the same reason `Cluster.cmd` re-checks its own command on every call |
| `TestNewMateChannelRefusesANonKubeSite` | A site declaring `via.semp` is refused here rather than silently driven over the wrong mechanism |
| `TestReadSecretKeyArgvAndDecoding` | The mate-password read: the SITE's own cluster CLI, one key fetched by jsonpath rather than `-o yaml` (which would pull every other key of the Secret through this process), and the value base64-decoded with the trailing newline dropped -- the one `kubectl create secret --from-file` keeps and `echo` adds, which would otherwise be sent as part of the password |
| `TestReadSecretKeyEscapesADottedKey` | The silent-failure case: an unescaped dot in a jsonpath member is read as a PATH STEP, so `{.data.tls.key}` looks inside a `tls` object that does not exist and kubectl exits 0 printing nothing |
| `TestReadSecretKeyFallsBackToThisClusterCLI` | A SEMP-reached site can still keep its password in a cluster: with no `via.kubernetes` to borrow a command from, the read uses THIS env file's cluster command (`kubernetes.cli`, from `ClusterCommand`) |
| `TestReadSecretKeyRefusesAnEmptyReading` | kubectl exits 0 and prints nothing for a key the Secret does not carry, so without this the mate would be dialled with an empty password and the failure would surface as a login refusal against a perfectly healthy broker |
| `TestReadSecretKeyRefusesNonBase64` | `.data` is always base64 and `.stringData` is write-only, so a value that does not decode means the wrong field was read -- refused rather than decoded to garbage |
| `TestReadSecretKeyGuardsTheCommand` | The client rules run on this path too, and stops BEFORE exec: the read is built straight from a `*config.Config` and must not assume `Validate` ever ran |
| `TestReadSecretKeyRefusesAControlCharacter` | A value read from a cluster skipped config's credential checks and goes on to a `curl -K -` config, where an embedded line break starts a new directive: refused naming the byte position and none of the value |
| `TestReadSecretKeyRefusesALineBreakOnlyValue` | A value that was only a line break decodes to nothing once the trailing newline is dropped, and is refused rather than returned as an empty password that would fail a login and count towards the lockout |
| `TestReadSecretKeyRefusesAMalformedReference` | The sink half of the `passSecret` grammar, since the reader must not assume Load ran: a dash-led, flag-shaped, uppercase, slashed, brace, newline or empty namespace, name or key is refused before argv is built -- no kubectl call at all -- naming the value and the site; a dotted name and a dash-led mixed-case key still read, the key verbatim in the jsonpath with its dot escaped |
| `TestNewMateChannelRefusesASiteTheEnvFileDoesNotName` | The site's own client keys are read from this env file by its virtual router name, so a site it never declared has none to read, and neither the channel nor the secret read goes any further. |
| `TestMateChannelFailuresNameTheStep` | A failed upload and a failed run each say which step of the script failed and on which site, and a failed cleanup is a warning that does not fail the run. |

### names_test.go

| Test | What it covers |
| --- | --- |
| `TestResourceNames` | Pod, PVC, StatefulSet, and load-balancer service names for every role |
| `TestRestartOrder` | The safe manual-bounce order (monitor, backup, primary; standalone just the primary) |
| `TestHARoles` | HA yields all three roles; standalone yields only the primary |
| `TestProductKeyRoles` | Product keys target primary+backup in HA, primary only in standalone |
| `TestPodNameSuffixMatchesTheConfigBound` | The drift guard between two packages that deliberately do not import each other. `internal/config` bounds `kubernetes.name` by the length of the operator's longest suffix and spells that suffix out rather than importing it -- config is the leaf every platform package reads, so the dependency cannot go the other way. This derives a real pod name and checks the length config assumes, so a change to `brokerSuffix` or the role letters fails here instead of silently loosening a bound |

### watch_test.go

The operator's watch scope is the one field of the install that does not belong to any single
env file, so these are about a shared resource edited by several callers rather than about
string handling. The bug they exist to prevent had no error and no log line: `operator deploy`
from a second env file overwrote `WATCH_NAMESPACE`, the first broker's namespace fell out of
it, and that broker simply stopped reconciling.

| Test | What it covers |
| --- | --- |
| `TestWatchFromContainersReadsEveryAllNamespacesSpelling` | The three ways of saying "watch everything" -- no `WATCH_NAMESPACE` entry, an empty value, a value that is only separators -- are ONE answer. Every caller either leaves an all-namespaces operator alone or refuses to narrow it, so collapsing them is what makes those callers correct |
| `TestDesiredWatchAppendsTheBrokerNamespace` | The config half: the broker namespace is appended unless `watchBrokerNamespace: false`, entries are trimmed and de-duplicated, and the only route to "watch everything" from config takes saying so twice (no `watchNamespaces` AND `watchBrokerNamespace: false`) |
| `TestUnionWatchPreservesInstalledOrder` | Not cosmetic: the list becomes one env-var value on a pod template, so a reordered but equivalent list is a CHANGED template and rolls the operator pod for nothing. An unchanged set must render byte-identically |
| `TestUnionWatchKeepsAnotherEnvFilesNamespace` | The point of the union as a scenario rather than set algebra: two env files, two namespaces, one operator -- deploying the second broker must not stop the first being reconciled |
| `TestSubtractWatchEmptyRemainingMeansDelete` | The case the caller MUST NOT apply. An empty remainder is not "watch nothing"; an empty `WATCH_NAMESPACE` means watch EVERY namespace, so applying it as a removal would be a privilege escalation dressed as a teardown. The caller has to read empty as "delete the operator" |
| `TestSubtractWatchPreservesOrder` | The same rolling-the-pod-for-nothing concern, on the removal path |
| `TestReconcileWatchDecidesWhatToApply` | Every branch of the deploy-side decision, fed the operator Deployment the way `OperatorApply` feeds it (read once, then handed in): first install, an operator already watching everything, a union that adds nothing, and one that adds our namespace |
| `TestReconcileWatchFlagsAWideningAsAQuestion` | Going from a named list to every namespace hands a shared operator the whole cluster, so the plan marks it for confirmation rather than applying it as a side effect of a deploy |
| `TestAmbiguousOperatorAbortsTheDeploy` | The half that matters most. Two operators elsewhere is an ANSWER -- installed, more than once -- and reading it as "nothing installed" would skip the downgrade question using the very condition it was added to catch. `OperatorApply` stops on `errAmbiguousOperator` after its one read: nothing asked, nothing applied, and no namespace fallback, because the list worked |
| `TestFindOperatorDeploymentIsScopedByNamespace` | The lookup two decisions rest on -- widening the watch list and the downgrade check -- is scoped by namespace, not name alone: the Deployment in the resolved operator namespace wins over a same-named impostor listed first, one elsewhere is still found for the installed-somewhere-else warning, two elsewhere is an error naming both, and none is nil. A list that answered is final in every row, the ambiguity error included: exactly one read, an empty `onlyNS` and no fallback warning |
| `TestFindOperatorDeploymentFallsBackWhenTheClusterWideListFails` | The lookup half of the reported failure: kubectl refused `get deployment --all-namespaces` and the command stopped. The refused list now sends the lookup to `get deployment pubsubplus-eventbroker-operator -n <operator namespace> --ignore-not-found -o json` (argv pinned), `onlyNS` names that namespace, and one `[warn]` says what was found and that other namespaces are not seen. Rows: a captured by-name reply (the bare object `normalizeToList` must wrap), the default namespace, empty stdout (what `--ignore-not-found` prints for nothing) and an empty List |
| `TestFindOperatorDeploymentNamesBothReadsWhenBothFail` | When the namespace read fails too there is no answer: the error wraps BOTH causes (`errors.Is` finds each), names both reads and the `get` to ask for, is never `errAmbiguousOperator` (that means installed, not unreadable), and no fallback warning prints |
| `TestReconcileWatchUnionsWithAnOperatorFoundByTheFallback` | The watch list read off an operator the fallback found is merged exactly as one from the cluster-wide list -- applying this env file's list alone is the bug watch.go exists to prevent, and a restricted identity must not bring it back |
| `TestOperatorReleaseUnderADeniedList` | The removal side of the same refusal: found in the operator namespace, the watch list is narrowed with `set env` and nothing is deleted; nothing there, nothing is touched and the output says so (and why, in the fallback warning) |
| `TestOperatorReleaseNarrowsInsteadOfRemoving` | Why `operator remove` is not just a delete: with another namespace still in the watch list the operator is KEPT and the list narrowed, via `set env` rather than a bundle re-apply -- a removal has no business changing the operator image another env file depends on |
| `TestSetWatchRefusesAnEmptyList` | The trap the design exists around, guarded at the writing function as well as the call site: writing an empty `WATCH_NAMESPACE` would leave the operator with WIDER scope than it started with |
| `TestFindOperatorDeploymentIgnoresOtherDeployments` | `get deployment --all-namespaces` returns every Deployment in the cluster and the lookup keys on the operator's name: neighbours (coredns, an ingress controller) are passed over rather than mistaken for it, and a cluster holding only neighbours answers "no operator installed", which is what lets a first install proceed |
| `TestOperatorApplyDoesNotAskForAFirstInstallThatWatchesEveryNamespace` | With nothing installed there is no watch list to widen, so an env file asking for every namespace installs exactly that without the question (a declining `Confirm` is never consulted), says "installing the operator to watch ALL namespaces", and applies a bundle with an empty `WATCH_NAMESPACE` |
| `TestOperatorReleaseStopsWhenTheInstalledOperatorCannotBeRead` | Removal acts on what the operator watches, so an operator nobody could read is not "nothing installed": two operators that cannot be told apart (`errAmbiguousOperator`) and neither read answering both stop `OperatorRelease` with the cause (`errors.Is`) and "reading the installed operator's watch scope", having issued reads only |
| `TestOperatorReleaseLeavesAnOperatorThatWatchesEverything` | "All namespaces except this one" is not expressible, so an operator watching everything -- an empty value, or no variable at all -- is left running: only the read is issued, the reason is given, and the `kubectl delete deployment` that would remove it anyway is spelled out for whoever means it |
| `TestOperatorReleaseDeletesTheOperatorWhenTheEnvFileCoversEveryNamespace` | When the env file accounts for every namespace the operator watches the removal is the full delete -- one `delete -f - --ignore-not-found` of the Deployment and RBAC, no CRD, and no `set env` narrowing to an empty list that would promote the operator to the whole cluster -- and says why; `--delete-crd` is passed through to a second, CRD-only delete |
| `TestOperatorReleasePreviewShowsTheFullDelete` | Under Echo the installed operator reads as nothing found, which is not "nothing to remove": the preview shows the operator delete (`+ kubectl delete -f - --ignore-not-found`) and never a `set env` or the "nothing to remove" warning |
| `TestOperatorReleaseNarrowingNeedsPermissionToPatch` | Narrowing the watch list is a patch behind its own probe: refused, the error names `patch deployments` in the operator namespace and only reads were issued, so no `set env` ever drops another env file's namespace in a half-finished removal |

### namespace_test.go

Deleting a Namespace cascades to everything in it, including whatever another team put there
-- and this tool very often did not create it. Every test here is about the DIRECTION of a
wrong answer: a namespace wrongly reported empty is cascade-deleted and unrecoverable, while
one wrongly reported occupied merely stays. The gate is built to fail toward "occupied".

| Test | What it covers |
| --- | --- |
| `TestNamespaceOccupantsDiscountsWhatKubernetesPutsThere` | Without this the prompt could never appear at all: Kubernetes puts a `default` ServiceAccount and a `kube-root-ca.crt` ConfigMap in every namespace, and gives the default ServiceAccount a token Secret on a cluster that still mints them, so counting any as occupancy means no namespace is ever empty -- and it would look like it worked, because "kept" is the safe outcome. The listing is `nsgate.List`'s JSON, built by the `nsItem`/`nsList` fixtures |
| `TestNamespaceOccupantsIgnoresClusterPolicyObjects` | A LimitRange, ResourceQuota or Event is stamped on by cluster policy without anyone asking, so refusing on one would mean never removing a namespace on a cluster that sets quotas |
| `TestNamespaceOccupantsReportsRealOccupants` | The keep branch: another team's Deployment and Secret count, returned as sorted lower-case `kind/name`, while the `default` ServiceAccount does not |
| `TestNamespaceOccupantsDiscountsTheBrokerAndWhatItOwns` | The broker CR is the root: its StatefulSet, Pod (an owner chain, followed to the end) and Service by `ownerReferences`, and the Secrets this env file builds (`ownedSecretNames`), are the deployment's own leftovers and are discounted, while another team's Deployment still keeps the namespace; a second broker's CR and Pod, which name another root, count |
| `TestNamespaceOccupantsErrorMeansOccupied` | Being unable to see what is in a namespace -- a failed listing, or an answer that is not the namespace listing -- is not permission to delete it; the error names the namespace and says it survived |
| `TestNamespaceOccupantsPartialListingMeansOccupied` | kubectl prints what it could read when one kind is refused and exits non-zero: that listing is partial, so the answer is an error naming the namespace and that it is kept, with no occupants judged from the part that came back |
| `TestNamespaceOccupantsSkipsWhenTheRunnerAnswersNothing` | Echo returns no listing at all, which is neither "empty" nor a failure: the check reports `namespace  check skipped (no answer from the runner)` and the caller keeps the namespace quietly, without a warning. A real runner that answers nothing is not Echo: that is an error, so the namespace is kept with a warning |
| `TestRetainedPVCsKeepTheNamespace` | The hazard made structurally impossible rather than documented: without `--delete-data` the PVCs remain, and they carry no ownerReference to the broker, so the namespace is not empty, so it is not offered. "Delete the namespace and take the retained data with it" cannot be reached by answering one prompt wrong |
| `TestNamespaceOccupantsReadsMetadataInTwoCalls` | `nsgate.Read`: the listable namespaced kinds (`api-resources --verbs=list --namespaced -o name`), then ONE `get` of them in the namespace through a fixed go-template (no `-o json`, which would carry Secret data), with no label or selector in either call |
| `TestReportNamespaceOccupiedNamesTheObjects` | The branch an operator sees most often lists what is in the way; "3 objects remain" gives nobody anything to act on |


### cluster_test.go

| Test | What it covers |
| --- | --- |
| `TestOperatorNSExplicit` | A configured operator namespace is used without probing the cluster |
| `TestOperatorNSNeverProbesTheCluster` | H1: table-driven over an operator running elsewhere, an empty cluster, and an unreachable one -- all three resolve to the fixed default and make ZERO cluster calls. Replaces the deleted three-way discovery tests (derived / default-when-absent / default-on-error): resolution used to list Deployments in every namespace and take the first line CONTAINING the operator's name, an unanchored substring match with no uniqueness check that could resolve to another team's operator on a cluster running two installs. Now there are two local rules only (`kubernetes.operator.namespace`, else the fixed default), so nothing outside the env file can steer it |
| `TestApplyOnStdin` | `apply` pipes the manifest on stdin via `kubectl apply -f -` |
| `TestDeleteManifest` | The manifest rides stdin to `delete -f - --ignore-not-found` with the client's default timeout, and a CustomResourceDefinition in the stream is refused by the client unless the caller says it may hold one (the operator's CRD removal only). |
| `TestKubeBuildsTheClientFromTheKeys` | Kube builds the client from the kubernetes section's three client keys over the runner the Cluster holds, so the program and its flags follow the keys, and a key the client refuses is the error of the call that needed it. |
| `TestServerCertChangedReadsMetadataOnly` | The TLS annotation is read with a jsonpath on the Secret's metadata, never its data, through the client's general read. |
| `TestOperatorNamespaceIsTheKeyOrTheDefault` | The namespace the removal prompt names comes from the env file alone, before any Cluster exists. |

### check_test.go

`check.go` itself now owns only the reachability probe and the storage-class resolution;
the grouped report (secret-free config echo, the sparse-config wording, the skip notes
under a preview) lives in `checkreport.go` and is covered in `checkreport_test.go` below.

| Test | What it covers |
| --- | --- |
| `TestReachable` | The API-server probe argv, and failure when it errors |
| `TestCheckStopsProbingWhenUnreachable` | Check fails when the API server is unreachable, and does so as a `[fail] api server` ROW in the report (naming "cannot reach") rather than only a returned error, every check that needs the cluster reports `[skip]` instead of being silently omitted or repeating the same failure, and no further probe runs after the one Reachable call |
| `TestResolveStorageClass` | A configured class short-circuits; a single default resolves; multiple defaults error; no default returns empty |

### checkreport_test.go

The grouped `validate` report (`checkreport.go`) that replaced the old flat
`CheckEnv`/`CheckStorageClass` passthrough: one `checkReport` with a fixed section order,
built and rendered even when an earlier section failed, so one run names every problem
instead of the first.

| Test | What it covers |
| --- | --- |
| `TestValidateNeverPrintsASecret` | The admin, monitor and registry passwords never reach the report, which shows only `admin=set`/`monitor=set` |
| `TestValidateReadsDeploymentsOnce` | The fetch-once rule: the operator-install verdict and the version row want two different facts about the SAME operator Deployment, and each used to issue its own cluster-wide `get deployment --all-namespaces`, so every healthy `validate` paid for a full list twice. It asserts EXACTLY one, not at most one -- at most would also pass if the fetch stopped happening, so a report that silently skipped both rows would read as a successful optimisation. The verdict is ignored on purpose: against a fake that answers nothing some rows legitimately come back failed, and the call count is the same either way |
| `TestValidateGroupsAndOrdersSections` | Pins the layout: sections render in the agreed order (Deployment, Operator, Broker, Credentials, Placement), the four leading rows (namespace, name, image, image pull) lead in order, and cpu/mem are never crammed into one compound row |
| `TestValidateTagsEchoedConfigAsINFO` | Successor to `TestCheckDryRun`: config read back from the env file is tagged `[info]`, never `[ ok ]` (a report that tagged unverified config as OK would claim verification nobody did), and a preview reports every cluster-dependent check as `[skip]` |
| `TestOperatorInstallVerdict` | Every answer of the operator-install verdict, read off a constructed operator Deployment: an unreadable Deployment is `unknown`; no operator, or one whose `WATCH_NAMESPACE` lacks the broker namespace, is `required` with `solace-util operator deploy`; with `watchBrokerNamespace: false` and the namespace missing from `watchNamespaces` the advice adds it there first; an operator in a namespace other than the resolved one says to set `kubernetes.operator.namespace` (a deploy would install a second operator); covered is `[ ok ] not required`, or `[warn]` when the operator is stopped or lives elsewhere. When only the operator namespace could be read (`onlyNS`, the list refused), nothing there is `unknown` -- never "no operator is installed", since one elsewhere is invisible -- with both ways out named; found there, the verdict is the ordinary one |
| `TestValidateUnderADeniedClusterWideListReadsTheOperatorNamespace` | `verifyRows` end to end for an identity that cannot list Deployments cluster-wide: the refused list is followed by the by-name read (exactly two Deployment reads), and the verdict and the running-version row come off what that read found -- the ordinary verdict when the operator is there, `unknown` (not "no operator is installed") when it is not |
| `TestOperatorInstallVerdictShowsOnceInEveryView` | The verdict is in the Operator section of `validate` and `operator validate` and closes the Deployment section of `broker validate`, exactly once in each -- by the sections each scope renders, and end to end through the three entry points |
| `TestValidateSparseConfigExplainsItself` | Successor to `TestCheckEnvSparseConfig`: an empty watch list explains itself as "watches ALL namespaces" rather than the reassuring opposite, unset TLS reads `(not configured)`, and an unset admin password with a named Secret reads as referenced, not missing |
| `TestValidateReportsEveryFailureInOneRun` | The behaviour change worth having: a refused permission is the first failure, but the run continues and still renders every section after it, and the returned error counts the failures rather than wrapping only the first |
| `TestCheckReportFailedCounts` | `checkReport.failed()` sums the FAIL rows across every section; an empty report counts zero |
| `TestStorageRows` | Exercises the `Cluster.storageRows` section builder directly: a suitable configured class is OK with no default lookup; Immediate binding or no expansion is FAIL; missing attributes report `<none>` and FAIL; the actionable message names the fix; and every read failure along the way (default resolution, the first attribute column, the second after the first succeeds) surfaces its own FAIL row rather than being swallowed, after one permission question. A read the cluster REFUSED -- StorageClasses are cluster-scoped -- is SKIP, not checked, naming the grant (`list storageclasses` for the default lookup, `get storageclasses/<name>` for a configured class) and what an admin can confirm; an unanswered question stays FAIL; more than one default is a verdict that stays FAIL and asks nothing |
| `TestValidatePassesWhenTheStorageClassCannotBeRead` | End to end: with every other check passing, a StorageClass this identity may not read leaves `validate` returning nil and the row tagged `[skip]` |
| `TestOperatorValidateAsksNothingAboutTheBroker` | `operator validate` renders neither the broker's permission row nor its StorageClass, so it makes neither check -- no probe on the broker kind, no `get sc` |
| `TestValidateReportsResolvedPorts` | M11: an explicit `kubernetes.ports` resolves into the new leading Config section as a `ports (N)` count plus the `name=port` pairs, readable straight off the report with no need to deploy or run `broker generate` |
| `TestValidateReportsUnsetPorts` | M11: leaving `kubernetes.ports` unset is not "no ports" -- the CR then carries no `spec.service.ports` and the operator's own CRD default applies, so the Config section says exactly that, with no count and no list (which list it is belongs to the operator version); a precondition assertion fails loud if something started filling a default in again |
| `TestPortRowsNeverFail` | M11: `portRows` produces only `[ ok ]` rows at every wrap boundary (0 -- the unset list -- 1, a full chunk, one over, and a 17-entry list) -- `validate` is read-only and must never stop a deploy over how many ports there are to print |
| `TestValidateConfigSectionNeverFails` | M11: the report-level companion to `TestPortRowsNeverFail` -- `validationRows` alone must never move `checkReport.failed()` off zero |
| `TestValidateReportsThePreSharedKeyChoice` | On Kubernetes an empty pre-shared key is a legitimate deployment rather than a gap -- the operator generates and distributes one -- so the report has to say WHICH of the two keys the group will end up using; nothing else shows it, since neither the CR nor the Secret exists until deploy. A configured key is reported by naming the Secret entry it becomes and never the value itself, and a standalone broker gets no row at all |
| `TestValidateSaysWhoOwnsTheTLSSecret` | Naming a Secret and supplying the files it is built from are separate decisions, and the report is the only place the difference shows before a deploy: read as "this tool will create it" in the case where it will not, a missing Secret is first discovered by a pod that will not mount. Covers both origins and a derived name, which the row shows and calls derived -- the one place it is visible before something mounts it -- plus the `tls.certPassphrase` warning -- the CRD's `spec.tls` has no passphrase field, so an encrypted key cannot be used on this platform -- and that the passphrase itself never reaches the output |
| `TestValidateSaysTheOperatorGeneratesTheMonitorPassword` | With no `semp.monitorPass` the CR omits `monitoringCredentialsSecret` and the operator generates the monitor user's password; the passwords row is the only place that shows before a deploy, so it reads `monitor=(none -- the operator generates its own)` rather than a bare `(none)` that looks like a gap |
| `TestValidateSaysWhoOwnsTheAdminSecret` | The admin Secret row in all four shapes: built under the derived name whenever the password is there (the old `kubernetes.adminSecret` is read and ignored), referenced only, and generated by the operator -- the last a `[warn]` naming `<kubernetes.name>-pubsubplus-admin-creds` and the fresh-data-volume rule, since it is the one state in which `broker remove` takes the only copy of the password with it |
| `TestValidateReportsTheDerivedImagePullSecretName` | The "image pull" row's own version of the test above: the row now prints `cfg.ImagePullSecretName()`, not `cfg.K8s.ImagePullSecret` directly, so it must show the Secret that will actually exist -- including the DERIVED default -- rather than only what the env file spelled out, or an operator reading a name matching nothing they configured would read it as a bug instead of the default it is. Covers all three states: a configured name (reported as-is), credentials present with no name (the derived default), and neither (`(none)`/`(none)`) |
| `TestValidateSkipsTheStorageClassWhenEveryNodeIsCustomMounted` | Closes a gap a shared name hid: the config-side builder branched on custom mounts and the cluster-side one did not, and both were called `storageRows` -- the config-only one is `storageInfoRows` now. It drives a recording runner rather than `runner.Echo` on purpose -- the Echo path short-circuits every cluster-backed row to "skipped (preview)" before `storageRows` is reached, so a preview cannot see this either way, and a test written over Echo asserts nothing. The cluster-side namesake ran the class check regardless -- and since `validateStorage` refuses class and `customVolumeMount` together, it always fell through to the cluster default. On a cluster with no default (bare metal, static provisioning -- exactly why someone pre-creates PVCs) that FAILED the whole report over a class the deploy never touches, and advised setting a key `config.Load` then refuses. Also guards that dead-end advice against coming back |
| `TestValidateStillChecksTheClassWhenOnlySomeNodesAreMounted` | The guard asks per role rather than off `UsesCustomMounts`, so a partly covered group -- which still has claims to bind -- keeps being checked. `validateStorage` forbids that state today; this is what stops the check silently disappearing if the rule is ever relaxed |
| `TestCheckReportSkipsEmptySections` | A section with no rows (e.g. Placement on a standalone config) prints no header at all, rather than an empty block |
| `TestStorageInfoRows` | Where each node's data volume comes from: the cluster's default StorageClass when neither a class nor mounts are set, a named class, a custom mount per role -- and, if `validateStorage`'s all-or-none rule is ever relaxed, a `[warn]` for each node left out of `customVolumeMount` that quietly went back to default provisioning |
| `TestOperatorRowsCompareTheRunningVersionWithTheConfiguredOne` | The running-version row beside the configured one: the same version is OK, a cluster ahead is a WARN saying `operator deploy` would downgrade it, one behind says it would upgrade it, an unorderable tag (`latest`) is reported as running and not compared, and a Deployment naming no image adds no row -- the namespace and install rows stand alone |
| `TestAdditionalUsersRowSaysWhereThePasswordsLand` | The additional-users row counts the users and names the Secret they land in, saying the passwords reach the broker as environment variables, not mounted files (the CRD has no volume passthrough); end to end through `Validate` under Echo, no password reaches the report |
| `TestPortEntry` | A Service port entry is shown as `name=target[:port][/proto]` |
| `TestClusterCmdText` | The cluster command row is built from `kubernetes.cli`, `contextFile` and `context`; a refused CLI shows `(refused: ...)` naming `kubernetes.cli` |
| `TestConfigRowsShowTheCommandOperatorResourcesAndService` | The config report's cluster command row, the operator's cpu and memory rows and the service row `type=.. ip=.. pool=..`, with a refused command shown in the cluster command row |

### prep_test.go

| Test | What it covers |
| --- | --- |
| `TestCreateNamespace` | An absent namespace's manifest is applied on stdin |
| `TestDeleteNamespace` | The ordinary path: one `delete namespace <ns> --ignore-not-found` (`kube.DeleteNamespace`), with no probe and no enumeration of the namespace's contents here -- the gate in `internal/cli`'s `removeNamespaceIfEmpty` ran both before the question |
| `TestDeleteNamespaceReturnsAFailedDelete` | A failed delete is returned as it is, for the gate to word as a warning -- it is not swallowed here |
| `TestCreateSecretsAdminOnly` | With no TLS or pull secret only the admin secret is applied, as a single document |
| `TestCreateSecretsAllThree` | Admin + TLS + pull secret join into one multi-doc apply, and the registry password reaches neither argv nor plaintext stdin |
| `TestCreateSecretsPreflight` | Missing TLS inputs fail before any apply runs |
| `TestDeleteSecrets` | All configured secrets are deleted; admin-only config deletes one. Both the TLS and the image-pull Secret follow the MATERIAL, not the NAME (`ManagesTLSSecret`/`ManagesImagePullSecret`): a Secret this env file only names, with no credentials behind it, is the operator's own and survives; with credentials (or TLS files) present and no name configured, the delete targets the same DERIVED default `GenSecrets` built the Secret under -- `<kubernetes.name>-image-pull`, `<kubernetes.name>-tls` -- not a skip and not an invented name |
| `TestUpdateServerCertSecret` | The TLS secret is applied on stdin; files with no name rotate the derived `<kubernetes.name>-tls`; neither a name nor files errors before any call; a named Secret with no files is refused naming where to rotate it; a half pair fails after the `patch` probe and before any apply |
| `TestServerCertChanged` | The comparison a Kubernetes deploy makes before rewriting the TLS Secret: the live digest annotation against the files, read by jsonpath with `--ignore-not-found` so the Secret's data never comes back. No Secret yet, or one this env file does not build (no call at all): unchanged. Equal: unchanged. Different, missing (an earlier build) or unreadable: changed |
| `TestBrokerPodsExist` | "A broker is already running" is the primary pod existing; an empty answer or a failed read is false, so a preview never offers a restart -- and a failed read, never silently, warns naming `get on pods in <ns>` and `broker restart`, since the renewed certificate is then in the Secret while a running broker serves the old one |
| `TestCreateSecretsWithNothingToBuildDoesNothing` | With no admin password (referenced or operator-generated admin Secret), no TLS files, no registry credentials and no additional users, CreateSecrets runs nothing at all -- no apply, since `kubectl apply` of an empty stream fails, and no permission probe for a create that never happens |
| `TestCreateSecretsStopsOnPreflightFailure` | A refused `auth can-i create secrets` stops CreateSecrets before GenSecrets reads the TLS private key off disk -- loading key material for a cluster that will not accept it is work worth not doing |
| `TestGenBrokerLeadsWithTheNamespace` | The gap this closed: the stream used to start at the Secrets, so piping it at an empty cluster failed -- the Secrets and the CR are namespaced and the namespace was not there yet. `operator generate` had carried its own Namespace document from the start; this half had not. Order is asserted as offsets, since that is the whole property |
| `TestGenBrokerMatchesWhatDeployApplies` | Walks the deploy for real over the echo seam and asserts every manifest it applies is a document of the generated stream, and that there are exactly three. This is what catches the NEXT divergence: a step added to the deploy and not to the stream fails here rather than in someone's `kubectl apply` |
| `TestKubeHelpersGuardTheCommand` | runKube / getRaw / getJSON / apply / deleteManifest / preflight / missingNamespace: each helper builds its client from the keys, so a refused cluster command (`kubernetes.cli: sudo`) is refused with nothing run, and a refused namespace create gets the client's error rather than a hint naming the command |
| `TestGenBrokerRefusesANamespaceThatIsNotALabel` | A namespace `kube.NamespaceManifest` refuses yields no stream and an error naming it |
| `TestGenBrokerWithNoSecretsIsNamespaceAndCR` | The operator-managed shape: `broker generate` prints the Namespace and the CR with one separator and no Secret, and the deploy applies exactly those two, each non-blank -- the check the sibling above could not make, since it counts a blank apply as a match |
| `TestAdminSecretStatesEmitTheirArtifacts` | Every artifact the admin Secret's states emit, in both directions, from one table: for a password (always the derived `<kubernetes.name>-admin`, the old `kubernetes.adminSecret` ignored), a name only and neither -- the last two both alone and beside a TLS Secret this tool does build -- it pins the Secret documents `broker generate` prints, the CR's `adminCredentialsSecret` (absent when neither), the applies `broker deploy` makes (each a non-blank part of the printed stream, one Secrets apply only when there are Secrets), and the delete set `broker remove` issues. A referenced or operator-generated admin Secret is never built or deleted, even while the TLS Secret beside it is |
| `TestGenSecretsBuildsNothingWithoutMaterial` | GenSecrets returns nil, not an empty manifest, when there is nothing to build |
| `TestJoinManifestsDropsBlankDocuments` | A blank part is left out rather than joined, so no stream carries an empty document between separators |
| `TestGenSecretsTLSError` | GenSecrets itself (not just via CreateSecrets' preflight) fails when `tls.cert`/`tls.certKey` are set but the cert files are unreadable, guarding `broker generate` |
| `TestDeleteSecretsStopsOnPreflightFailure` | A refused `auth can-i delete secrets` stops DeleteSecrets before any `kubectl delete secret` is issued -- the same shape as `TestCreateSecretsStopsOnPreflightFailure`, but for the secret teardown |
| `TestDeleteSecretsSkipsUnconfiguredAdminSecret` | With no Secret this tool built there is nothing to delete and no permission to probe; the operator's generated admin Secret goes with the CR that owns it |
| `TestDeleteSecretsLeavesAReferencedAdminSecret` | The data-loss case: a named admin Secret with no password behind it is never deleted, while a TLS Secret the same env file built (under its derived name) still is |
| `TestDeleteSecretsStopsOnError` | A genuine delete failure stops the teardown loop and surfaces instead of silently continuing to the remaining secrets |
| `TestCreateNamespaceApplyFails` | A failing apply (RBAC denial) surfaces from CreateNamespace instead of being silently swallowed |
| `TestClusterOutDefaultsToStdout` | A Cluster with no `Out` reports to stdout (stderr narrates, stdout reports); an injected sink is used as given |
| `TestCreateNamespaceStopsOnPreflightFailure` | For an ABSENT namespace, a refused `auth can-i create namespaces` stops CreateNamespace before any manifest is applied -- the first write of everything a first deploy does, and the error says the namespace does not exist and how a cluster admin creates it |
| `TestCreateNamespaceStopsWhenTheCreateProbeIsUnanswered` | An absent namespace whose `create namespaces` probe got no readable answer stops with the probe's own error -- not "does not exist", which claims a refusal -- and nothing is applied |
| `TestCreateNamespaceSkipsANamespaceThatExists` | A namespace the by-name read finds (`namespace/<ns>`) is neither probed for nor applied -- the read is the whole step, even with `create namespaces` refused -- because a namespace-scoped identity can read its own namespace but never create one, and applying over an existing namespace would PATCH it |
| `TestCreateNamespaceCreatesAnAbsentNamespace` | An empty read is an absent namespace: the read, then `auth can-i create namespaces`, then the apply, in that order |
| `TestCreateNamespaceRefusesANamespaceThatIsNotALabel` | A Config that skipped Load, with a namespace that is not a DNS-1123 label: the read and the probe run, `kube.NamespaceManifest` refuses the name, and nothing is applied |
| `TestCreateNamespaceDecidesByTheProbeWhenTheReadFails` | When the read fails the create probe decides: permitted applies; refused continues with a warning naming `get on namespaces in <ns>` (the namespaced checks after it stop a deploy into a missing namespace); unanswered stops the deploy as before |
| `TestGenSecretsStopsAtASecretItCannotBuild` | A Secret whose builder refuses fails the whole render and returns no manifest, not a partial set the CR would reference the rest of: an admin password with no name to build it under, and an additional user with no password -- states only a Config assembled in code can reach, which is what the render-only path is handed |
| `TestCreateSecretsStopsWhenASecretCannotBeBuilt` | The manifest is built after the `create secrets` probe and before the first apply, so a builder error leaves the cluster asked and nothing applied |
| `TestGenBrokerStopsWhenASecretCannotBeBuilt` | `broker generate` fails and prints no stream at all rather than a stream missing a Secret the CR references |
| `TestUpdateServerCertSecretStopsOnPreflightFailure` | A refused `auth can-i patch secrets` stops the rotation after one call -- before the certificate and private key are read off disk and before any apply |
| `TestUpdateServerCertSecretProbesWhatApplyUses` | The rotation probes `patch` on secrets -- the write `kubectl apply` sends over an existing Secret -- not `update`, which apply never uses, and not `get`, a read that is not probed as a requirement: an identity refused `update` but granted get and patch rotates, and only the apply follows the probe |
| `TestServerCertChangedFailsWhenTheCertificateFilesCannotBeRead` | Configured but unreadable certificate files are an error naming the file (`os.ErrNotExist` preserved), not "unchanged" (which would skip a renewal) or "changed" (which would offer a restart for a certificate that does not exist); the cluster is never asked |
| `TestDeleteSecretsNeverTouchesSecretsTheFileOnlyNames` | All four `kubernetes.secrets.<kind>.existing` names set and no material: the delete set is empty, no `can-i delete` probe is made and nothing is deleted |
| `TestEveryClusterOperationRefusesAClientTheModuleRefuses` | Each place the cluster builds its client returns the client's refusal of a privilege-escalation kubernetes.cli, and nothing runs. The transport holds the same rule on every method, since it builds its client per call. |

### preflight_test.go

| Test | What it covers |
| --- | --- |
| `TestPreflightRefusalIsARefusedError` | A refusal in any spelling, even with kubectl's non-zero exit, is a `*rbac.RefusedError` (found with `errors.As`) -- what lets a caller degrade a guard only when the identity merely lacks a grant -- while a probe nobody answered is not one and keeps the shared log-in advice (`log in or select a working context first`). The advice names the binding that can grant it: a role binding for a namespaced kind (the message names the namespace: `in namespace "solace"`), a cluster role binding for a cluster-scoped kind or a cluster-wide (`AllNamespaces`) question. The spellings and the wording are pinned by the shared `rbac` tests |
| `TestCanIAnswersWithoutFailing` | `canI`, the non-failing path chooser: yes and a warned yes are (allowed, answered); `no` and a reasoned `no` are refusals; an error with no verdict and an unreadable body are unanswered, never a "no". It issues exactly the `rbac.CanI` probe Preflight would, so the two cannot drift |
| `TestCanIIsPermittedUnderEcho` | Under the Echo runner `canI` echoes the probe and answers yes, as Preflight passes, so a preview shows the question and takes the permitted path |
| `TestCanIUnderEchoStillHonoursTheClientsRefusal` | A preview answers yes only for a probe it could echo. A kubernetes.cli the client refuses means the question was never asked -- unanswered, never a yes -- and nothing is echoed. |
| `TestPreflightAcceptsAWarnedYes` | The end-to-end of the above: a cluster that warns and then permits lets the deploy proceed |
| `TestPreflightRefusesAnUnreadableAnswer` | Exit 0 with neither yes nor no -- a wrapper that swallowed stdout -- is refused rather than assumed permitted, since proceeding would act on a permission nobody confirmed |
| `TestCanIArgsScopesByResourceKind` | A cluster-scoped probe carries `--all-namespaces`, a namespaced one carries `-n`. Regression for a warning every real `broker remove` printed: omitting `-n` was already correct and not enough, because kubectl falls back to the KUBECONFIG context's namespace -- which put a namespace in the access review, where RBAC also evaluates namespaced Roles and could answer YES for a cluster-scoped action the identity cannot perform. A named probe asks about `resource/name` and is scoped by its bare resource, and an `allNamespaces` probe asks about a namespaced kind with `--all-namespaces` without making the kind cluster-scoped for every other probe |
| `TestPreflightNamesTheObjectOfANamedProbe` | A named probe (the `bind` escalation probe's shape) asks `auth can-i bind clusterroles/<name> --all-namespaces`, and its refusal names the object, so the grant asked for is the exact one -- `bind` can be granted for a single role through `resourceNames` |
| `TestPreflightIsPreviewableUnderEcho` | The Echo runner records the probe and skips its assertion, so previewing needs no cluster -- which is why there is no skip flag |

### deploy_test.go

| Test | What it covers |
| --- | --- |
| `TestDeployBrokerApply` | One apply on stdin carrying the rendered CR |
| `TestDeleteBrokerNoPurge` | Without purge only the CR is deleted, no PVCs |
| `TestDeleteBrokerPurgeHA` | Purge deletes the CR plus all three role PVCs |
| `TestDeleteBrokerPurgeStandalone` | Purge on standalone deletes the CR plus the single PVC |
| `TestDeleteBrokerPurgeSwallowsPVCError` | A failing PVC delete is real (an RBAC denial or a stuck finalizer survives `--ignore-not-found`) and is now reported as an error naming every PVC that survived, never swallowed; every role is still attempted before the error is returned, and the success line is not logged |
| `TestDeleteBrokerPurgeAllSucceed` | When every PVC delete succeeds, DeleteBroker issues one delete per HA role, returns nil, and logs the "PVCs deleted" success line |
| `TestDeleteBrokerNoPurgeIssuesNoPVCDeletes` | `purge=false` touches no PVCs at all -- only the CR delete runs, and the "PVCs kept" line is logged |
| `TestDeleteBrokerLogsPVCOutcome` | DeleteBroker states which layer survived rather than leaving it to be inferred from the argv: `purge=false` logs "PVCs kept" naming `--delete-data`, with no per-PVC line; `purge=true` logs "deleting PVC \<name\>" for every role plus a final "PVCs deleted" |
| `TestBrokerVerbsStopOnARefusedResource` | A resource name the shared module refuses stops deploy, remove and generate with the module's problems, and nothing is applied or deleted |
| `TestDeployBrokerStopsOnPreflightFailure` | The preflight ordering guarantee: when `auth can-i` answers no, nothing is applied and no call follows the probe -- without this the probe would be decoration |
| `TestDeleteBrokerProbesClaimsOnlyWhenPurging` | Both halves of the claim probe: a removal that will delete PersistentVolumeClaims asks permission to, and one that keeps them -- or purges with every node on a custom volume mount, which deletes none -- does not demand a permission it never uses |
| `TestPreflightDeployAsksForEveryWriteUpFront` | `broker deploy`'s up-front preflight asks about every kind it will write -- create on the broker resource always, create on Secrets only when this env file builds one -- and issues nothing but probes, so an identity bound to `edit` but not to the broker resource is refused before its Secrets are applied. Writes only: `get` on the broker resource, which the read-back needs, is not probed |
| `TestPreflightRemovalAsksForEveryDeleteUpFront` | `broker remove`'s up-front preflight asks about every kind it will delete -- the CR always, claims only when the purge deletes one, Secrets only when this env file owns one -- and issues nothing but probes, so a refused `delete secrets` stops it before the first delete |
| `TestConfirmBrokerAppliedAcceptsTheObjectItApplied` | The read-back's happy path: the cluster returns the CR under the configured name and the deploy reports it. `brokerJSON(name)` is the shared reply fixture |
| `TestConfirmBrokerAppliedTreatsSilenceAsSkipped` | The distinction the whole function rests on. A runner that answers with NOTHING has not said the broker is absent -- it has said nothing, which is the preview case and every test seam. Turning that into the alarming answer would fail ~200 wiring tests and every dry run, so it reports `skipped` rather than passing silently |
| `TestConfirmBrokerAppliedFailsWhenTheObjectIsNotThere` | The case the read-back exists for: the apply was accepted and the object is not in the cluster. It is a `[fail]`, not a warning -- otherwise "deployed" stops meaning anything -- and the message names both likely causes (an admission webhook, an unestablished CRD), neither of which is visible from the apply's own output |
| `TestConfirmBrokerAppliedFailsOnADifferentObject` | A reply carrying something else is not the broker being confirmed, so it cannot stand in for it |
| `TestConfirmBrokerAppliedWarnsWhenTheReadBackIsRefused` | An identity that may create the broker but not get it cannot confirm the apply, which is no reason to fail a deploy that wrote what it was asked to: kubectl's refusal (`kube.Forbidden` on its stderr, captured while still reaching the terminal) is a warning naming the broker, the namespace and `get on <resource>`, and the step succeeds |
| `TestConfirmBrokerAppliedSurfacesReadFailures` | Both ways the read itself can fail that are not a refusal -- a failure with no `Forbidden`, and an answer that will not decode. Each names the next step (`broker validate`), because the deploy has already happened and the operator needs to know what to check rather than what broke in here |
| `TestDeleteDataKeepsEveryCustomMountedClaim` | With every node custom-mounted there is nothing for `--delete-data` to delete: no `pvc` call is issued at all, and the report says so outright rather than printing the ordinary "data is gone" line over a full set of surviving volumes. Each surviving claim is named |
| `TestDeleteDataDeletesOnlyTheProvisionedClaims` | The mixed case: the operator's own claims go, the custom-mounted one stays, and the closing line says which. Someone who passed `--delete-data` and got a surviving volume would otherwise assume the flag failed |
| `TestPreflightUnreachableClusterHints` | An unreachable API server is a different failure from an RBAC refusal and gets the hint that helps (`log in or select a working context first`, `oc login`), carrying kubectl's own error rather than replacing it; still nothing runs after the probe |
| `TestDeleteBrokerStopsOnARefusedPermissionOrAFailedDelete` | A refused probe stops the removal before anything is deleted, and a delete that fails is returned, not swallowed. |

### operator_test.go

| Test | What it covers |
| --- | --- |
| `TestWatchNamespace` | `WATCH_NAMESPACE` joins: broker namespace appended by default, onto a configured list, or omitted when disabled -- plus the dedupe half, since a list that already named the broker namespace (the common case, `watchBrokerNamespace` defaults on) listed it twice in the report and the applied Deployment. Entries are trimmed, empties and trailing commas dropped, repeats inside the list collapsed, first occurrence winning. controller-runtime's map-keyed cache hid the repeat at runtime, so only these cases can catch a regression |
| `TestOperatorImage` | The registry-prefix rule now shared by `RenderOperator` and `CheckEnv`: prefixed when `image.registry` is set, raw when it is not. Its own test rather than only being reached through the 119 KB bundle render, because the report and the apply drifted for exactly as long as each owned a copy. Also covers a sha256 digest joined with `@` behind `image.registry` (the operator has no registry of its own), and equality with `config.Config.OperatorImage` |
| `TestRenderOperatorSubstitutions` | Every substitution point lands (namespace, watch list, image with/without registry prefix, resources, pull-secret reference) and no template marker survives -- and the bundle carries no `.dockerconfigjson`, since the reference is a name and the Secret is its own artifact. The "no pull secret" subtest now clears `image.user`/`image.pass` alongside the name, since the sample fixture also supplies credentials and the gate moved to them |
| `TestRenderOperatorPullSecretGatesOnCredentials` | The state that had no coverage before `ManagesImagePullSecret` existed: `kubernetes.secrets.imagePull.existing` NAMES a Secret, but with no `image.user`/`image.pass` behind it that is the operator's own bring-your-own case -- the broker CR can still reference such a Secret (`render.BrokerCR`), but the operator bundle can only ever reference its OWN fixed-name regcred, and there are no credentials here to build one from, so the block must stay omitted exactly as if no name had been configured at all |
| `TestRenderOperatorHonoursThePassedWatchList` | Why the watch list is a PARAMETER rather than something RenderOperator derives. `operator deploy` reconciles this env file against what is installed and applies the UNION, which cannot be recovered from config -- a renderer that recomputed it would discard the union and re-narrow the operator on every deploy. The list passed is deliberately unrelated to the config, so the test fails if the parameter is ignored |
| `TestGenOperator` | Render-only uses the configured operator namespace, or the fixed default when unset |
| `TestGenOperatorSplicesRegcredOnCredentialsNotOnName` | The gate `GenOperator` shares with `RenderOperator` and `OperatorApply`: whether the operator's own regcred Secret is spliced into the stream depends on `image.user`/`image.pass`, never on whether `kubernetes.secrets.imagePull.existing` happens to be set -- that name belongs to the BROKER's own pull secret (`DockerRegistrySecret`) and has no bearing on the operator's fixed-name `regcred` artifact. Covers both directions: credentials with no broker pull-secret name still splices regcred in, and a named broker pull secret with no credentials splices nothing |
| `TestOperatorApply` | After ONE read of the installed operator (the cluster-wide `get deployment`, shared by the downgrade gate and the watch reconcile, which each used to issue their own), the three applies in dependency order (the namespace stage itself, pinned by `TestOperatorApplyPlansItsNamespace`, dropped with `withoutNamespaceStage`): the bundle's own Namespace document alone, then the regcred into it, then the rest of the bundle -- each `apply -f -` on stdin. The bundle half carries no `.dockerconfigjson`, so everything applied is byte-for-byte a `generate` output |
| `TestOperatorApplyNoCredentialsSkipsRegcred` | Covers the branch where no registry credentials are configured: the regcred apply is skipped entirely, leaving namespace + bundle, and the preflight itself never probes the `secrets` permission it does not need. This used to clear `kubernetes.secrets.imagePull.existing` (the name) to reach that branch; the gate moved to the CREDENTIALS (`config.Config.ManagesImagePullSecret`), so clearing the name alone no longer suppresses anything -- see the next row for the state that replaces it |
| `TestOperatorApplyNamedPullSecretWithoutCredentials` | The state that had no coverage before the credentials gate existed: `kubernetes.secrets.imagePull.existing` names a Secret this env file supplies no `image.user`/`image.pass` for. `render.BrokerCR` still references it by name (the broker CR side of the bring-your-own case), but the operator bundle can only ever reference its OWN fixed-name regcred -- and there are no credentials here to build one from, so `OperatorApply` must build, probe for and apply nothing extra, identical to no name being configured at all |
| `TestOperatorApplyProceedsWhenTheClusterWideListIsDenied` | The reported failure: an identity that may not list Deployments cluster-wide got kubectl's Forbidden and the deploy stopped. Now the refused list is followed by the by-name read in the operator namespace and the deploy carries on -- on a first install with the two escalation probes before the applies (`escalate` on the kind, since a create is authorized before the new role's name is known; `bind` on the named role), on a re-deploy (operator found there) without them and with the applied `WATCH_NAMESPACE` the union with what was found. Every call after the create probes is pinned in order, and the fallback warning prints exactly once |
| `TestOperatorApplyRefusesAFallbackFirstInstallWithoutEscalateOrBind` | The half-install the escalation probes prevent: such an identity does not hold every permission the operator's ClusterRole grants, so creating it needs `escalate` and binding it `bind`, which the `create` probes cannot see. Either refused (`replies.canIByVerb`), nothing is applied, nothing is asked, and the error names the verb, the ClusterRole and why |
| `TestOperatorApplyPreviewReadsTheOperatorOnce` | Under Echo the read fails nothing, so a preview shows the one cluster-wide read where it always stood -- and neither the by-name fallback read of the operator Deployment nor the escalation probes, which belong to a refused list a preview cannot have |
| `TestOperatorClusterRoleNameMatchesTheBundle` | `operatorClusterRole`, the name the `bind` escalation probe asks about, equals the ClusterRole the rendered bundle creates and its ClusterRoleBinding's `roleRef` -- a renamed role would leave the probes answering for the wrong grant |
| `TestOperatorDelete` | With `deleteCRDs=false`, teardown deletes only the non-CRD documents (Deployment, RBAC, ...) with `--ignore-not-found`, and the piped manifest carries no `kind: CustomResourceDefinition` document at all |
| `TestOperatorDeleteWithCRDs` | With `deleteCRDs=true` and no broker CRs found (M3's guard, satisfied here), OperatorDelete (which no longer probes the cluster-wide broker list: a list is a read) lists PubSubPlusEventBroker CRs across all namespaces BEFORE its first delete and again right before the CRDs go, then deletes the CRD document in a SECOND, separate `kubectl delete` call rather than folded into the first -- the split that stops a routine operator teardown from cascade-deleting every PubSubPlusEventBroker resource in the cluster |
| `TestOperatorDeleteRefusesCRDWhenBrokersExist` | M3: any PubSubPlusEventBroker CR still visible anywhere in the cluster refuses the CRD deletion outright -- deleting the CRDs would cascade-delete it along with every broker this env file never mentioned. `--delete-crd` was asked for, so the refusal comes before anything is deleted: only the listing runs, the operator stays installed, the error says nothing was deleted, and each `<namespace>/<name>` is named in both the returned error and the warning on stderr |
| `TestOperatorDeleteSkipsBrokerCheckWithoutDeleteCRDs` | M3: `deleteCRDs=false` never even asks the cluster whether broker CRs exist -- there is nothing to refuse when the CRDs are already being kept, so no listing call belongs on that path, broker CRs present or not |
| `TestOperatorDeleteRefusesCRDWhenListingFails` | M3: the RBAC/API-error branch -- being unable to see what the CRD deletion would destroy is not permission to destroy it, so a failed broker-CR listing refuses the CRD layer too, preserving the cause via `%w`, with nothing deleted |
| `TestSplitOperatorBundle` | The column-0 anchoring behind that split: a ConfigMap with an indented `kind: CustomResourceDefinition` line buried in an example snippet is not misclassified as a CRD, while a real unindented CRD document still is; plus empty input, no-CRD input, and CRD-only input all hand back the nil/populated halves `OperatorDelete` expects |
| `TestOperatorRestart` | `rollout restart deployment/<name>` targets the operator deployment in its resolved namespace, behind the `patch deployments` permission probe |
| `TestOperatorLogsArgs` | The log options target the operator deployment (`logs deployment/<name> -n <operator ns> ...`) |
| `TestOperatorStatus` | OperatorStatus issues the deployment-wide get then the controller-pods get in order, and stops after the first if it fails |
| `TestOperatorDescribe` | OperatorDescribe issues `describe deployment/<name> -n <opNS>` against the resolved operator namespace |
| `TestOperatorNamespaceIsNotInTheDeleteStream` | The safety property the document split exists for. The Namespace document used to sit in `rest`, so `operator remove` deleted it in the same `delete -f -` stream as the Deployment -- cascading to everything else in that namespace, with none of the occupancy checks the broker's own namespace gets |
| `TestOperatorDeleteKeepsTheNamespaceAndRemovesTheRegcred` | The consequence of keeping the namespace: the image-pull Secret used to be reaped as namespace content, so it now needs deleting BY NAME or a registry credential outlives every teardown |
| `TestOperatorDeleteOmitsRegcredWithoutCredentials` | The delete-side counterpart to `TestOperatorApplyNoCredentialsSkipsRegcred` and `TestOperatorApplyNamedPullSecretWithoutCredentials`. Unlike apply, the regcred rides the SAME delete call as the rest of the bundle rather than one of its own, so there is no separate call to assert absent -- only that the one call never mentions it, and the `secrets` permission is never probed, whether or not a name is configured (both "no name, no credentials" and "name set, bring-your-own" subtests) |
| `TestOperatorProbesEveryKindItTouches` | The fix for a check that passed and then failed halfway through the work: probing only the CRD meant an identity allowed to create CustomResourceDefinitions but not ClusterRoleBindings got past the preflight and died mid-apply -- the exact state `Preflight` exists to prevent. The delete side runs with `--delete-crd`, the one removal that touches every kind |
| `TestOperatorDeleteProbesCRDsOnlyWhenDeletingThem` | A removal that keeps the CRDs does not probe `delete customresourcedefinitions`, so an identity with the operator's own RBAC and Deployment rights can remove it; with `--delete-crd` it is probed. The cluster-wide broker list that guards their deletion is a read and is never probed, either way |
| `TestOperatorDeleteRefusesAnUnreadableBrokerListBeforeAnyDelete` | `--delete-crd` with the cluster-wide broker list refused (kubectl's Forbidden): no `list` probe was issued, but the cascade gate's real read runs before the first delete and refuses there -- `refusing to delete the operator CRDs`, `Nothing was deleted: the operator is still installed` -- with only the write probes and that one read issued |
| `TestOperatorApplyPlansItsNamespace` | The bundle's Namespace document is applied only to a namespace that is not there, read by name first: existing is neither probed for nor applied (even with `create namespaces` refused); absent is probed then applied, and refused names that it does not exist; unreadable lets the create probe decide, and a refusal there is an ERROR with nothing applied, since the cluster-scoped documents would land first; an unanswered probe, absent or unreadable, stops with the probe's own error and nothing applied |
| `TestOperatorRestartProbesTheOperatorNamespace` | A silent defect pinned: the restart happens in the operator's namespace while its permission check asked about the broker's, so an identity permitted in one and not the other passed and then failed |
| `TestFullExampleListsTheOperatorsDefaultPorts` | The commented `kubernetes.service.ports` entries (`name`, `port`, `targetPort`, `protocol`) in the annotated example equals the bundled CRD's `spec.service.ports` default, entry for entry and in order. The CLI carries no copy of that list any more, so the example is where an operator reads which ports the default exposes, and a bundle bump must not leave it describing the previous operator's list |
| `TestRenderOperatorReportsABrokenBundleTemplate` | The two ways the embedded bundle can fail to render -- a template that does not parse, and one naming a variable `RenderOperator` does not supply -- each return an error saying which stage failed (`parse operator bundle template` / `render operator bundle`) and NO bytes, so a caller is never handed a half-rendered manifest beside the error. The shipped asset cannot reach either state, so `covSwapBundle` swaps the package's `operatorBundle` for the length of the test |
| `TestGenOperatorRefusesABundleItCannotUse` | The render-only twin of the apply guards: a bundle that does not render fails `GenOperator` and prints nothing, and a bundle with no Namespace document cannot have the regcred spliced after it -- the stream's ordering rests on that document, so an artifact that would fail on a first install is refused rather than printed |
| `TestOperatorApplyStopsAtARefusedPermission` | The first `create` probe (`customresourcedefinitions`) answering no stops `OperatorApply` before the installed operator is read, before any question and before any apply: exactly one call is made, and the error is the preflight's own, naming the verb, the kind and the role binding to ask a cluster admin for |
| `TestOperatorApplyAsksBeforeWideningTheWatchList` | An env file asking for every namespace against a shared operator that watches a named list is a privilege increase, so it is a question: an unattended run (nil `ConfirmScope`) and a "no" both apply nothing and say "declined" and "nothing was applied"; only a yes applies (namespace, regcred, bundle), and the applied `WATCH_NAMESPACE` is then empty, not the installed list. The installed operator is at the version the env file would apply, so the downgrade seam (`Confirm`) asks nothing and the widening is the only question |
| `TestOperatorApplyReturnsAWideningQuestionThatCouldNotBePut` | A `ConfirmScope` that cannot ask returns its own error from `OperatorApply`, carried through `errors.Is`, with nothing applied and the downgrade seam never consulted |
| `TestOperatorApplyAppliesNothingFromABundleItCannotUse` | Both refusals come before the first write, so "nothing was applied" stays true: a bundle that does not render stops there, and one with no Namespace document would apply the regcred into a namespace that does not exist yet -- the first-install failure the namespace-first ordering exists to prevent. No `RunInput` is issued in either case |
| `TestOperatorApplyNamesTheApplyThatFailed` | The install is three applies, and a failure of any one names which (`apply operator namespace`, `apply operator image-pull secret`, `apply operator bundle`), carries the cause (`errors.Is`) and stops what would have followed -- one, two or three applies made. Driven by `failApplies`, which fails by manifest where `replies.runInputErr` could only ever fail the first |
| `TestOperatorDeleteStopsAtARefusedPermission` | The first `delete` probe answering no stops `OperatorDelete` after one call, even with `--delete-crd`: neither the bundle delete nor the broker listing that guards the CRDs is reached, so a refusal cannot leave an operator half removed |
| `TestOperatorDeleteDeletesNothingFromABundleItCannotRender` | The document set to delete is the rendered bundle, so one that does not render leaves nothing to delete: the render error is returned and nothing follows the permission probes -- not a partial stream, not the CRD layer |
| `TestOperatorDeleteNamesTheDeleteThatFailed` | The teardown's two deletes each name themselves on failure (`delete operator bundle`, `delete operator CRDs`) and carry the cause. The broker listing that guards the CRDs runs before either delete. A failed bundle delete never reaches the CRD delete (one delete); a failed CRD delete made both deletes, and the line saying the CRDs were deleted is not logged |
| `TestOperatorDeleteSaysSoWhenTheBundleCarriesNoCRDs` | `--delete-crd` on a bundle holding no CustomResourceDefinition says "none in the bundle" and returns: it neither lists broker resources to guard a deletion that will not happen nor pipes an empty stream to kubectl, which rejects one -- one delete only, of the non-CRD documents |
| `TestOperatorRestartStopsAtARefusedPermission` | A refused `patch deployments` names the OPERATOR's namespace, not the broker's, and no `rollout restart` is issued |
| `TestOperatorScale` | Both directions of `operator start` and `operator stop`: start is `scale --replicas=1` then `rollout status` with the shared `kube.RolloutTimeout`, so "done" means the controller is ready; stop is `scale --replicas=0` alone, followed by the warning that no broker in any watched namespace is reconciled until `operator start`. Both probe `patch deployments` in the operator's own namespace |
| `TestOperatorScaleWarnsWhenTheRolloutWaitIsRefused` | `operator start`'s wait is a convenience over a scale already applied, so a refused wait (`kube.Forbidden` on kubectl's stderr) is a warning naming the Deployment and the succeeded scale, and the start succeeds; a timeout still fails |
| `TestOperatorScaleStopsAtARefusedPermission` | In either direction a refused `patch deployments` ends the command at the probe: one call, nothing scaled and nothing waited on |
| `TestOperatorScaleSurfacesAFailure` | A scale kubectl refuses is an error with its cause preserved, and a failed STOP never logs "the operator is stopped" -- which would call it safe to edit a StatefulSet the controller is still reconciling; a start whose rollout does not complete is an error after the scale that was already issued (two calls) |

### operatorversion_test.go

The operator-downgrade gate `OperatorApply` runs before its bundle apply: reads the
installed operator's own image, compares versions, and refuses to downgrade it without
an explicit yes -- the same shape as the container platforms' rotation-consent prompt.

| Test | What it covers |
| --- | --- |
| `TestImageTag` | Splits a registry/repo/tag reference without mistaking a registry port for a tag; a digest pin or a bare reference reports no tag |
| `TestCompareVersions` | Dotted-version comparison, including a `v` prefix and a missing trailing component defaulting to zero (numeric, not lexical: `1.10.0` > `1.9.0`); `latest`, empty, and non-numeric values report not-orderable rather than guessing |
| `TestOperatorVersionWarningFiresOnlyOnADowngrade` | The warning fires only when the cluster's existing version is newer than the one about to be applied, naming both versions and nothing else; it stays silent on an upgrade, a same-version reapply, a first install (nothing installed yet), and an unorderable or digest-pinned tag |
| `TestConfirmNoDowngradeIsSilentInAPreview` | Under Echo, `confirmNoDowngrade` neither blocks the preview nor warns about an installed version it has no cluster to read -- handed a NEWER installed operator on purpose, so the silence proves the preview guard rather than an empty input |
| `TestConfirmNoDowngradeRefusesByDefault` | The fail-safe default: with no `Confirm` callback, a genuine downgrade is refused and `OperatorApply` issues nothing after its one operator read (no namespace/regcred/bundle apply) |
| `TestConfirmNoDowngradeRefusedWhenConfirmDeclines` | An interactive operator answering no is refused the same way, still with no apply issued |
| `TestConfirmNoDowngradeReturnsAQuestionThatCouldNotBePut` | A `Confirm` that cannot ask (no terminal, no `--no-prompt`) fails `OperatorApply` with its own error, not read as a no, with only the operator read and no apply issued |
| `TestConfirmNoDowngradeProceedsWhenConfirmAccepts` | Answering yes lets a deliberate rollback through to the same three applies `TestOperatorApply` pins (namespace, regcred, bundle). The configured image is pinned below the installed one and the question is asserted to have been asked -- the sample's default equals the installed version, which had made this a same-version re-apply that never reached the question |
| `TestConfirmNoDowngradeAsksNothingWhenNotADowngrade` | A same-version reapply and a genuine upgrade both proceed to all three applies without asking the question at all. The configured image is pinned, so "same version" really is equal rather than an upgrade from the sample's default |
| `TestConfirmNoDowngradeIsNotSkippedByAFailedRead` | The end of a fold that skipped the gate: a failed installed-version read used to answer `""` -- what a first install answers -- so there was nothing to compare and the apply went ahead unasked. A read nobody could make (the list AND its namespace fallback failing) now stops the deploy: the error carries the cause and says nothing was applied, nothing is asked, and only the two reads were issued |
| `TestConfirmNoDowngradeStillAsksWhenTheFallbackFindsANewerOperator` | The operator the namespace fallback finds feeds the gate exactly as one from the cluster-wide list: a newer one is shown (`existing`/`new`) and asked about once; declined, nothing is applied, accepted, the three applies run |

### ops_test.go

`Status`/`DescribeBroker`/`DescribeLB`/day-2 ops (`ops.go`) keep their direct kubectl-argv
coverage here. The read-only survey's rendering lives in `statusreport.go` and is covered
in `statusreport_test.go` below (`TestBrokerReportRunningPicture` and neighbours).

| Test | What it covers |
| --- | --- |
| `TestDescribeBroker` | Describe targets the pod for the requested role |
| `TestDescribeLB` | Describe targets the load-balancer service |
| `TestLogs` | The log options (`kube.LogOptions`: follow, tail, ...) reach the role's pod as `logs pod/<pod> -n <ns> -f --tail <n>` |
| `TestCLIAndShellAreInteractive` | `cli` and `shell` run interactively with the right in-pod command |
| `TestCopyFrom` | Each file downloads under its base name; an empty list errors; failures are aggregated after every file is attempted |
| `TestCopyInto` | Uploads into the target dir, defaults it to `.`, errors on an empty list, aggregates failures |
| `TestRestartPod` | The manualPodRestart step: probe `delete` on pods, delete the role's pod with --ignore-not-found, then wait for the statefulset within the bounded rollout timeout |
| `TestRestartPodRefusedProbeDeletesNothing` | A `delete pods` probe answered no, or not answered at all, ends the restart at the probe: no delete, no wait |
| `TestRestartPodWarnsWhenTheRolloutWaitIsRefused` | The wait is a convenience over a pod already deleted, so a refusal of it (`kube.Forbidden` on kubectl's stderr) is a warning naming the StatefulSet and that the change was applied, and the step succeeds; a timeout still fails with the step's own message |
| `TestRestartPodDeleteFails` | A failing pod delete surfaces its own actionable message and never reaches the rollout-status wait |
| `TestRestartRolling` | One `delete pods` probe for the whole roll (not one per pod), and a refused probe deletes no pod. HA bounces monitor -> backup -> primary in that order, standalone only the primary, and a pod that does not come back stops the sequence before the next role; a refused rollout wait warns and the roll continues to the next role |
| `TestReplicasStart` | One `patch statefulsets --subresource scale` probe before the first scale, and a refused probe scales and waits for nothing. HA scales and waits for all three roles, standalone only the primary; a stuck rollout fails loud at the first role, and the scale command itself failing outright is its own distinct error; a refused rollout wait warns naming the StatefulSet and every role is still scaled |
| `TestReplicasStop` | The same single scale probe before the first scale-down, and a refused probe scales nothing. HA scales all three to zero, standalone only the primary, and a failing scale-down itself is its own distinct error |

### inspect_test.go

Decodes the raw `kubectl get ... -o json` objects the status reports read, against
fixtures under `testdata/` captured from a LIVE minikube deployment (operator 1.4.2,
broker 10.26.0.8755) rather than hand-guessed: the broker CR publishes
`ServiceReady`/`NoWarnings`/`HAReady` conditions rather than a conventional "Ready", and
its booleans are strings, so decoding against real bytes catches what a schema-shaped
guess would not.

| Test | What it covers |
| --- | --- |
| `TestDecodeBrokerCRFromLiveCapture` | Pins the three condition types the operator actually publishes (and that a plain "Ready" is NOT one of them), that `haDeployment`/`tlsSupport` are strings not bools, and the statefulSets/podsList counts |
| `TestBrokerConditionRowsFromLiveCapture` | A healthy captured broker's conditions all render OK rows carrying a message; standalone claims no HA row either way |
| `TestConditionLevelDegradesSafely` | `conditionLevel`'s degrade paths: an unpublished condition is INFO (not a false pass), a genuine False is FAIL carrying the operator's own message, `NoWarnings=False` inverts to WARN rather than FAIL, an unrecognised status value is INFO, and Reason stands in when Message is empty |
| `TestDecodePodsFromLiveCapture` | Pins the pod shape: a broker pod is single-container (READY 1/1, not a multi-container guess's 3/3), fully ready and unrestarted reads OK, and the role is recognised from the pod name |
| `TestPodHealthRules` | `podHealth`'s table across phase/ready/restarts: running+ready OK, ready-but-restarted WARN, pending or not-all-ready WARN, failed/unknown FAIL, a stuck waiting reason (`CrashLoopBackOff`, `ImagePullBackOff`, `ErrImagePull`, a config error) FAIL while `ContainerCreating` and `PodInitializing` stay WARN, `Succeeded` is INFO (not a broker problem), no container statuses yet WARN |
| `TestWaitingReasonIsReadFromTheContainerState` | Why a pod waits: the reason of a waiting container, none when no container waits; a stuck reason wins over a container still being created, and an init container's crash loop is read too |
| `TestReportLevelDropsTheTagOfAValueOnlyRead` | In a report `LevelInfo` prints with no tag and every other level stays |
| `TestDecodeServicesFromLiveCapture` | The two real service shapes from the capture: the unassigned LoadBalancer address warns, and the headless discovery ClusterIP is INFO |
| `TestServiceAddressAssigned` | `serviceAddress` resolves an assigned LB IP or hostname to OK; a plain ClusterIP address is INFO -- a fact, not a verdict |
| `TestDecodePVCsFromLiveCapture` | Pins the claim shape including two distinct sizes (messaging vs monitor nodes); all Bound reads OK |
| `TestPVCLevels` | `pvcLevel` table: Bound OK, Pending WARN, Lost/Failed FAIL, an empty phase WARN |
| `TestDecodeOperatorFromLiveCapture` | Reads the installed operator's own image and replica counts from a live capture (1.4.2), proving drift from the 1.4.0 this repo renders is visible in the report |
| `TestReplicaLevels` | `replicaLevel` table: all ready OK, none ready FAIL, partially ready WARN, scaled to zero INFO, a nil spec defaults to one (OK) |
| `TestAgeMatchesKubectlShape` | The `age()` formatter matches kubectl's own AGE bands, including the two the live capture actually showed (6m40s, 40m); a zero timestamp reads "-" and a future one reads "0s" |
| `TestRoleRankOrdersTheRedundancyGroup` | `roleRank` sorts primary/backup/monitor by name suffix rather than kubectl's alphabetical listing, with an unrecognised name sorting last |
| `TestNormalizeToListHandlesBothKubectlShapes` | The regression guard for a live bug: `kubectl get deployment NAME -o json` returns a single object with no `items`, which `normalizeToList` wraps into a one-item list; an existing list or an empty list passes through untouched, and unrecognised input is left for the real decode to report |

### statusreport_test.go

The rendered `broker status`/`status cluster`/`operator status` reports (`statusreport.go`)
that replaced the old kubectl-passthrough survey `ops_test.go` used to cover: this tool
now decodes and grades the objects itself rather than reprinting kubectl's own columns,
driven by the `fixtureFake` double over the same live-captured `testdata/` fixtures
`inspect_test.go` decodes directly, with the clock fixed via the `Cluster.Now` seam so the
AGE column is reproducible.

| Test | What it covers |
| --- | --- |
| `TestBrokerReportRunningPicture` | Successor to `TestShowAll`: the running picture for a healthy broker (Broker/Pods/Services/StatefulSets sections, the operator's own OK verdict, pods in redundancy order primary/backup/monitor rather than kubectl's alphabetical listing); the pending LoadBalancer still warns; Storage and a ROLE column are absent from the default report |
| `TestBrokerReportDetailAddsStorageAndPlacement` | Successor to `TestShowAllDetailAddsStaticArtifacts`: `--detail` adds the Storage section (claims, sizes) and the IP/NODE placement columns showing the three pods landed on three different nodes |
| `TestBrokerReportWithNoBrokerDeployed` | An absent broker reports a WARN naming it, rather than an empty section that reads as a pass |
| `TestBrokerReportSurfacesAReadFailure` | Successor to `TestShowAllReportsAndContinuesOnGetError`, with the behaviour deliberately changed: a failed pods read fails the whole report loud (naming the read and the namespace) instead of continuing past it, since a health report that quietly omitted the pods would read as "no problems found" -- unless the cluster refused it (next row) |
| `TestBrokerReportShowsARefusedSection` | A pods read the cluster REFUSED (`auth can-i get pods` answered no) is not a fault: the Pods section is drawn with a `[skip]` row naming the grant, the Services and StatefulSets sections still render, and the report succeeds -- visibly missing, not quietly absent |
| `TestBrokerReportReadsOnlyWhatTheEnvFileNames` | Every `broker status --detail` read names its objects, all derived from the env file -- its broker CR, one pod, StatefulSet and claim per role, the load-balancer and discovery services; never a name the cluster supplied, which could reach argv as a flag -- each with `--ignore-not-found`, so the report needs only `get` and a shared namespace contributes nothing of anyone else's |
| `TestBrokerReportUsesTheCRsOwnPodList` | Broker-pod membership comes from the operator's own `status.podsList` rather than a name-substring filter, so a co-tenant workload sharing the infix cannot be counted as a broker pod |
| `TestOperatorReportNamesTheRunningVersion` | The operator report reads the installed Deployment's own image/replica counts rather than assuming the configured one, so cluster drift (the capture's 1.4.2 vs this repo's rendered 1.4.0) is visible |
| `TestOperatorReportWhenTheOperatorCannotBeRead` | A read that FAILS is not a missing operator: `[skip] installed`, not read, naming `get on deployments in <operator ns>`, advising no install -- an identity confined to the broker namespace would otherwise be sent to install an operator that is already running. Still a report line, not an error |
| `TestClusterReportListsEveryBroker` | Successor to `TestShowAll`'s `--all` half: one row per broker across every namespace, carrying its HA state and worst condition |
| `TestClusterReportUnreportedBrokerIsInfo` | M8: a broker with no conditions published yet (freshly deployed, or an operator wedged before writing status) renders INFO ("not yet reported by the operator"), never a false OK |
| `TestClusterReportStillSurfacesAFailingCondition` | Guards the M8 fix from overcorrecting: a broker that DOES have a failing condition still shows FAIL rather than falling back to the unreported state or an OK seed |
| `TestClusterReportWithNoBrokers` | An empty cluster says so in words |
| `TestStatusReportsArePreviewableUnderEcho` | Under Echo, all three reports (broker/cluster/operator) echo their reads and claim no `[ ok ]`, since there is no cluster to decode |
| `TestBrokerReportPodsInTroubleFailAndPodsStartingWarn` | The broker report end to end: a pod in a crash loop or with an image it cannot pull is `[fail]`, a pod still being created is `[warn]`, and the broker's name, only read, has no tag |
| `TestReportsDegradeRatherThanFalselyAlarm` | The degrade-path table: no pods for a deployed broker is `[fail]`, missing services/statefulsets each WARN; missing claims is a row with no tag, not a warning (running without persistent storage is legitimate); a failed svc/statefulsets/pvc read surfaces naming the read, while the same read refused by the cluster is a `[skip]` row naming the grant and the report succeeds; a failed broker-CR read fails BrokerReport naming what reading it needs, and a failed cluster-wide read fails ClusterReport (`--all` stays strict) naming the cluster role binding and pointing at `broker status` without `--all`; malformed JSON from the cluster names the `kubectl get` command to run by hand |
| `TestOwnsPodFallsBackToTheNameInfix` | The fallback used only when the operator publishes no podsList: excludes the operator's own pod (no leading dash) and, once a list IS present, counts only what it claims |
| `TestOperatorRunningImageWithNoContainers` | A Deployment spec with no containers reports "no container" rather than a blank image string |
| `TestNowDefaultsToTheWallClock` | The injectable `Cluster.Now` clock seam defaults to the real wall clock, not the zero time |
| `TestBrokerReportReadsEachKindOnce` | Pins the read budget: each kind (broker CR, pods, svc, statefulsets, pvc) is read exactly once per report even though the broker CR feeds both conditions and podsList, and the pvc read is skipped entirely without `--detail` |
| `TestBrokerReportOmitsWorkloadsThatAreNotTheBrokers` | In a shared namespace every list holds objects that are not this broker's and none may appear: a pod is the broker's only when the CR's `podsList` claims it (a name carrying the `-pubsubplus-` infix is still not one), while services, StatefulSets and claims are told by name. One impostor per section, served through `fixtureFake.raw` |
| `TestBrokerReportOrdersPodsOfTheSameRoleByName` | Two broker resources sharing a namespace each have a primary, which role order cannot sort: the tie breaks by name, so the listing is stable whatever order the cluster returned the pods in |
| `TestOperatorReportWhenTheDeploymentListIsEmpty` | A read that succeeds with nothing in it is a different answer from one that fails: `[warn] installed` naming the namespace that was looked in ("not found in namespace ...") and `operator deploy` as what installs it, no controller row, and no error |
| `TestBrokerReportPreviewStopsAtARefusedKey` | A preview echoes the reads it would make, and the client's own refusal of kubernetes.cli still applies to them -- an env file naming a program of two words fails the preview with the client's message and echoes nothing, rather than printing a line that reads as something this tool would have run. |
| `TestClusterReportDetailAddsTheBrokerImage` | `--detail` adds an IMAGE column carrying the broker image, ahead of STATE so the verdict still ends the line; the default listing carries neither the column nor the image |
| `TestClusterReportAsksForEveryNamespaceThroughTheFind` | --all is one read of the broker kind across every namespace, with no selector and no key filter, so an old unlabelled broker is listed. |
| `TestClusterReportFallsBackToTheNamespaceWhenTheClusterListIsRefused` | An identity that may not list every namespace gets a warning and the env file's own namespace, found the same way. |
| `TestClusterReportFailsWhenNeitherListIsAnswered` | A failure that is not a refusal, or a refusal of the namespace too, is an error that says what --all needs. |

### secrets_test.go

| Test | What it covers |
| --- | --- |
| `TestSecretGoldens` | Rendered admin, TLS, docker-registry, and operator-regcred secrets match their committed goldens |
| `TestAdminSecretDecodes` | The base64 data round-trips to the expected plaintext passwords |
| `TestAdminSecretExcludesAdditionalUsers` | The finding that shaped the k8s user path: the operator reads only the admin and monitor keys, so an additional user's name and password (plain and base64) must be absent from this Secret entirely. They live in `<kubernetes.name>-additional-users` instead -- see `TestAdditionalUsersStayOutOfTheCredentialsSecret` for the envFrom reason that split is mandatory |
| `TestAdminSecretErrors` | An empty password, and no name with no `kubernetes.name` to derive `<kubernetes.name>-admin` from, both error |
| `TestAdminSecretUnderTheDerivedName` | With a password the Secret is built as `<kubernetes.name>-admin`, the name the CR references, whatever the old `kubernetes.adminSecret` says |
| `TestTLSSecretErrors` | Unset cert, no secret name with no `kubernetes.name` to derive one from (an unset `kubernetes.secrets.tls.existing` alone derives `<kubernetes.name>-tls`), and missing cert/CA/key files all error |
| `TestTLSSecretStartsEachCAOnANewLine` | `tls.crt` chains the certificate and every `tls.cas` file through `broker.JoinPEM`: with neither file newline-terminated, both PEM blocks still decode, and `tls.key` is the key file unchanged |
| `TestTLSSecretCarriesItsDigest` | The TLS Secret carries `solace-util.sha256` as a quoted annotation (a label value stops at 63 characters; the hex digest is 64) over the key and the `tls.crt` chain, so adding a CA changes it too |
| `TestAdminSecretCarriesThePSKOnlyWhenSet` | The Kubernetes half of the PSK asymmetry, from the Secret's side. The key rides in the SAME Secret as the credentials -- the CR points at it through a separate field, so one object serves both -- and under the CRD's own spelling (`preshared_auth_key`), not ours. An unset key adds no entry at all: an empty one is a key the operator would honour, and the group then fails to form on it |
| `TestGenSecretsSkipsATLSSecretItDoesNotOwn` | The fix for a real failure: an env file naming an existing Secret and supplying no cert/key made `broker generate` read `certs/tls.crt` -- an invented path -- and fail on a file the operator never mentioned. The stream still carries the credentials Secret, so this narrows one document rather than the whole thing |
| `TestGenSecretsBuildsATLSSecretItOwns` | The other arm: with the pair supplied the Secret is rendered as before, under the derived `<kubernetes.name>-tls`; the old `kubernetes.tlsServerSecret` is read and ignored. `writeTempPEM` is the stub-file helper -- the renderers copy the bytes rather than parsing them |
| `TestGenSecretsBuildsATLSSecretUnderTheDerivedName` | With the pair supplied and no name configured, the Secret is built as `<kubernetes.name>-tls` -- the same name the CR's `tls` block references (`TestTLSBlockFollowsTheStates`), which is the point of both reading `TLSServerSecretName` |
| `TestGenSecretsSkipsAnImagePullSecretItDoesNotOwn` | The pull-secret analogue of the TLS test above: a configured name with no credentials behind it is a Secret the operator created themselves, and `GenSecrets` must not invent credentials to rebuild it -- there are none to invent. The credentials Secret is unaffected, since this narrows one document, not the stream |
| `TestGenSecretsBuildsAnImagePullSecretUnderTheDerivedName` | The other arm: credentials present, no name configured -- the Secret is still rendered, under the derived default rather than being silently dropped |
| `TestAdditionalUsersSecretCarriesBothHalves` | Each user's access level AND password ride the Secret, even though the level is not sensitive: `extraEnvVarsSecret` is the only channel the CRD gives us for an environment variable, so a setting that must reach the broker as one has nowhere else to go -- unlike the container platforms, which put it in the artifact. The values are base64 in the data block, so neither plaintext may appear anywhere |
| `TestAdditionalUsersSecretRefusesAnEmptyPassword` | The guard's own branch. Defensive rather than everyday: `config.Validate` refuses an empty additionalUsers password at load, so reaching this needs a `Config` built in code -- which is exactly what the executors are handed, and the same reason `AdminSecret` keeps its own empty-password check |
| `TestAdditionalUsersSecretIsAbsentWithNoUsers` | nil, not an empty Secret. An empty one would be an object to create, name and clean up for nothing, and the CR omits `extraEnvVarsSecret` in the same case -- naming a Secret that does not exist fails the pod |
| `TestAdditionalUsersStayOutOfTheCredentialsSecret` | The property the two-Secret split exists for, and it is not tidiness: `extraEnvVarsSecret` is projected with `envFrom`, which exports EVERY key of the Secret it names. If these users lived in the credentials Secret, pointing the CR at it would publish the ADMIN and MONITOR passwords to get the extra users in. Asserted in both directions |
| `TestGenSecretsIncludesTheAdditionalUsers` | The stream `broker deploy` applies and `broker generate` prints carries the Secret, and omits it entirely when no users are configured |
| `TestDockerRegistrySecretEmptyName` | Pins the defence-in-depth guard inside `dockerRegistrySecret`, reachable through a different path than before: clearing `kubernetes.secrets.imagePull.existing` alone no longer gets here, since the sample fixture also supplies credentials and `ImagePullSecretName` falls through to the derived default. With neither a configured name nor credentials, `ImagePullSecretName` itself returns `""`, and this guard is what turns that into a build error instead of a Secret manifest with an empty name |
| `TestDockerRegistrySecretDerivesTheDefaultName` | The state this function had no coverage for before `ImagePullSecretName` existed: credentials present, whatever the old `kubernetes.imagePullSecret` says, the Secret is still built -- under `<kubernetes.name>-image-pull` rather than failing or silently naming nothing |
| `TestOperatorRegcredIsKeyedByTheImageRegistry` | The operator's `regcred` carries the `image.*` account under the `auths` key `image.registry` names, or Docker Hub's key when it is empty, in the operator namespace, with no label and no annotation (unowned) and the password only encoded |
| `TestSecretBuildersReturnTheModulesProblems` | A Secret the module refuses (a missing namespace) is an error naming the Secret and carrying no secret value |

### transport_test.go

| Test | What it covers |
| --- | --- |
| `TestTransportExecArgs` | Exec argv for Run/Output/OutputInput, `-i` only where stdin is used, and `-c` never present (broker pods are single-container) |
| `TestTransportUpload` | The body rides stdin through `sh -c 'cat > <dest>'` and never appears in the argv |
| `TestTransportUploadQuotesDest` | Single-quote escaping stops a metacharacter in a path breaking out of the redirect |
| `TestTransportCopy` | `kubectl cp` argv in both directions with the namespace flag |
| `TestTransportEchoHidesUploadBody` | End to end over Echo: the uploaded body shows as a byte count, never in the traced line, and the exec is still echoed against the primary pod and names this script's own broker-side files. Anchored on the pod and `sh -c` rather than a fragment of the generated skeleton, which is multi-line and shell-quoted |
| `TestTransportOutputKeepsStdoutBesideAnError` | A command that exits non-zero still hands back what it printed, so a caller that reads a CLI's own error text (the broker CLI prints its refusal on stdout) sees it beside the error. |

### generatorpage_test.go

| Test | What it covers |
| --- | --- |
| `TestGeneratorPageEmbedsTheCLI` | Pins `solace-yaml-generator.html` to the CLI it previews. Its `GEN` block must hold the embedded operator bundle -- compared by decompressed text, so a gzip change between Go releases is not a diff -- and every default the page shows, each derived here from `config.ApplyDefaults` (operator image name and tag, namespace and resources, update strategy, Kubernetes image pull policy, Service type and placement spread, monitor storage size, both scaling defaults, each tier's cpu and memory, the rootful quadlet directory, run users, container name, compose project name, docker's and podman's restart and pull policy, readOnlyRoot, data dir, monitor cpuset, core limit, health-check timings; the client keys and `network.mode` are no longer defaulted, so the page shows none); a mismatch names the field, and `-update` rewrites only the block. Fails too when the bundle uses a template action outside `pageOperatorActions`, the ones the page's renderer implements -- a JavaScript change regen cannot make |

---

## internal/container

The host-local Docker/Podman manager, its node-local transport, and the engine
preflight that precedes every mutating operation, plus the `container inspect` report
behind `broker status` and the server-certificate delivery each engine needs, and the
host rlimit ceilings every engine is bounded by. The engine commands are built by the
shared module's `containercli` (and `containercli/inspect`, `podman`), whose tests carry
the argv and decode pins; these pin what the manager makes of them -- above all the
redeploy order, compare then ask then write.
236 tests across 11 files.

### refusals_test.go

A client key the module refuses stops every engine, podman and systemd step before anything runs, and the Echo preview drops only an unanswered read.

| Test | What it covers |
| --- | --- |
| `TestPodmanClientRefusalStopsEveryPodmanStep` | The id-map read, the namespace probe, the purge and the extraHosts floor each build the podman client first; a refused key fails (or, for the read-only probe and the floor, says it could not look) before anything runs. |
| `TestSessionRefusalReachesEverySystemdStep` | A user session that cannot be found (no runtime directory) is the systemd client's error, so the unit calls, the service probe, the restart count, the linger row and the limits row each say so rather than reaching systemctl. |
| `TestEnsureUserSessionReadsTheHost` | Covers the Host's three answers: a usable session gives the clients their variables and a description, a stat that failed for another reason than absence is the probe's error, and no POSIX euid probes nothing. |
| `TestDockerClientRefusalStopsEveryEngineStep` | A docker.cli the module refuses stops the preflight of check, prep, delete and the registry login, the survey, and the compose teardown. |
| `TestPreviewedIsOnlyThePreviewsUnansweredRead` | Under the Echo runner a read has no answer and that is no failure; any other error, and any error from a real runner, stays one. |
| `TestDeployPodmanRefusesAProgramSystemdDoesNotRun` | podman.cli and the program systemd runs for the unit must be the same file, read after the unit is written and systemd reloaded and before any secret is created; a mismatch names both and refuses the deploy, with no secret command and no start recorded |
| `TestDeployPodmanRefusesWhenTheUnitsProgramCannotBeRead` | systemd printing no ExecStart program is an unanswered read, which refuses the deploy as a mismatch does, before any secret |
| `TestDeployPodmanAcceptsTheSameProgramThroughALink` | A podman.cli that resolves (through the fake resolver's link) to the unit's program deploys, and the program is read after the reload |
| `TestDeployPodmanPreviewSkipsTheProgramCheck` | Under the Echo runner nothing runs, so the check asks systemd nothing and refuses nothing whatever podman.cli names |
| `TestUpdateServerCertSecretHoldsPodmanCLIToTheUnitsProgram` | The certificate secret the unit mounts at its next start is written only when podman.cli is the podman systemd runs for the unit: a mismatch writes no secret and says so, a match writes it |
| `TestUpdateServerCertSecretPreviewSkipsTheProgramCheck` | Under the Echo runner the certificate update asks systemd nothing and refuses nothing whatever podman.cli names |

### runtime_test.go

| Test | What it covers |
| --- | --- |
| `TestManagerHonoursRuntime` | The manager's shell-outs (`Logs`, `checkCompose`, `CLI`, `Shell`) run argv[0] from `docker.cli` with `--context` and `docker.context` ahead of the subcommand. The sessions are `exec -i -t` (containercli's spelling, not `-it`) |
| `TestManagerCheckProbesInfoThenCompose` | On docker the engine check is `info` and the compose command is probed after it (`checkCompose`), the compose command line keeps the docker context (`docker --context c compose`), and the runtime's `version` is no longer asked |
| `TestCtrTransportHonoursRuntime` | The node-local transport does the same for `exec`, the stdin `Upload`, and `cp` |
| `TestCtrRuntimeDefaultArgvUnchanged` | A single-token runtime produces exactly the argv it did before, for both docker and podman |
| `TestCtrExecutorRefusesAClientKeyTheModuleRefuses` | Is the container half of layer 5: the Manager and the transport are built straight from a *config.Config that never went through config.Load, so nothing validated it -- and every path that could reach exec must still refuse, handing nothing to the runner. |

### preflight_test.go

The read-only engine probe, and the child-environment hygiene it shares with
`internal/engine`.

| Test | What it covers |
| --- | --- |
| `TestPreflightRunsBeforeAnything` | The layer-7 ordering guarantee: `<runtime> info` is the FIRST call `Deploy`, `Delete`, `PrepHost`, `Start`, `Stop`, `Restart`, `Status`, `StatusAll`, `Logs`, `CLI`, `Shell`, `Describe`, `CopyFrom`, `CopyInto` and `Check` make, on both platforms -- anything before it would be host state left behind by an operation that then failed on a stopped daemon |
| `TestAnEngineThatDoesNotAnswerRunsNothingElse` | Every entry that reaches the engine -- the reads, the sessions, the copies, `Check`, `Deploy`, `PrepHost` -- stops at a refused `info` with the engine's own error and makes no other call; the refused check does not count as made |
| `TestTheEngineIsAskedOncePerManager` | Status then Describe on one Manager ask `info` once, a deploy asks once however many steps need the engine, a check the caller already made (`EngineChecked`) is not made again, and a failed check is asked again by the next entry |
| `TestPreflightFailureStopsTheDeploy` | An unreachable engine stops `Deploy` nonzero with `containercli.InfoError`'s message (the shared wording, which names the engine and carries the cause but not the engine's output, since stderr already streamed it) and the actionable hint, and issues no call after the probe |
| `TestPreflightFailureStopsLifecycle` | The same ordering guarantee for `Start`, `Stop` and `Restart`: an unreachable engine fails each one with no call beyond the probe -- these act on an already-deployed broker, so there is no artifact write to check, only that nothing else ran |
| `TestPreflightHintIsPlatformShaped` | Docker gets the daemon/context/group hint; rootful podman gets `sudo systemctl start podman.socket`; rootless podman gets the user-session hint and explicitly NOT a sudo suggestion, which would start the engine its deploy is not using. None of them offers to act on the operator's behalf. The hints are `containercli.EngineHint`'s, merged with solmq-conn-util's |
| `TestPreflightIsPreviewableUnderDryRun` | `--dry-run` echoes the probe and skips its assertion, so previewing needs no engine -- which is why there is no skip flag |
| `TestComposeSecretEnvNamesCannotBeSystemVars` | The config-side half of the child-environment rule: even with `docker.name` set to `PATH`, `LD_PRELOAD`, `ld.preload` or `IFS`, every variable name keeps its fixed literal suffix, so no config value can produce a name the child's loader reads |
| `TestComposeSecretEnvIsTheOnlyChildEnvironment` | `composeSecretEnv` passes through exactly the variables `render` names and invents none, which is the assumption the test above rests on: one `EnvVar` per secret. The deploy digest (`render.DeployDigestEnvVar`) is added by `deployDocker` alone, under a fixed name; values stay masked in any display path |

### manager_test.go

| Test | What it covers |
| --- | --- |
| `TestManagerCheckDryRun` | Preflight report for docker/podman x HA/standalone: title, mode line, engine `info` probe, dry-run skip note |
| `TestCheckEnvReportsTheEngineRows` | The engine rows of the check report: the run user from `<platform>.runAs`, the network word as stated (an empty `network.mode` is the sink's default network, shown as `default`), the podman row with no `podman.baseDir`, and the docker row naming `compose=` and the guarded compose command (default, with a context, standalone) or `(refused)` |
| `TestManagerCheckDNSFailsLoudInHA` | An unresolvable redundancy host fails the check and is named |
| `TestManagerCheckStandaloneDNSWarnsOnly` | Standalone tolerates an unresolved name |
| `TestManagerPrepHostRootlessUsesUnshareChown` | Rootless podman chowns via `podman unshare`, once the whole host-readiness block ahead of it has passed (`healthyRootlessOut`, rootless_test.go), and the `chmod 775` runs in the SAME namespace and lands before that chown -- asserted by call position, plus an anti-assertion that no bare host-side chmod is issued, which on a re-deploy would be refused because the directory already belongs to the subuid |
| `TestManagerPrepHostDirectoryErrors` | The data dir's rootless `chmod 775` failing stops prep with a message naming what it was trying to do, which an engine's bare "permission denied" does not |
| `TestPrepHostRootlessDryRunSkipsTheReadinessBlock` | Two read-only blocks run before prep touches the host -- the podman readiness rows and the host limits -- and both skip as a WHOLE under the Echo runner rather than row by row: nothing they assert can be answered without a real host. Prep still previews the work that follows them |
| `TestManagerDeployDockerFeedsComposeOnStdin` | The compose file goes to compose on stdin (`compose -f - --project-directory . up -d`, the directory being the working directory for a `Config` built in code), with the rendered file as `Cmd.Stdin` and the values and `SOLACE_DEPLOY_SHA256` in `Cmd.Env`, and is written nowhere |
| `TestManagerDockerComposeCommandOverride` | A `docker.compose` override (the standalone `docker-compose` binary) is what every compose call goes through, with the same `-f - --project-directory` argv |
| `TestManagerDockerCheckProbesCompose` | Docker `check` probes the compose command, so a missing plugin fails at check time rather than at deploy time |
| `TestManagerDockerCheckFailsWhenComposeMissing` | With only the compose probe failing, the error names the `docker.compose` override |
| `TestManagerDeployDockerPassesSecretsAsEnv` | Deploy writes nothing to disk: `compose up -d` carries its environment in `Cmd.Env` (recorded as `RunEnv`), `SOLACE_ADMIN_PASSWORD`/`SOLACE_REDUNDANCY_PSK`, no value reaches an argv or the file on stdin, and that file holds the source/target/variable references, the `*filepath` pointer and the `solace-util.deploy-sha256: "${SOLACE_DEPLOY_SHA256:-}"` label |
| `TestManagerDeployPodmanCreatesSecrets` | Deploy loads both secrets into podman's store under container-scoped names (`sol-pod-*`) with no label, choosing the path from the client version asked once per deploy: `4.6.1` removes with `secret rm --ignore` then creates (rm first, no `--replace` anywhere); `5.2.0` makes one `secret create --replace` and no rm. The values ride stdin and never reach an argv, and the unit is written `0600` |
| `TestManagerDeployPodmanSkipsUnchangedSecrets` | Every podman secret is compared by reading its stored value back (`secret inspect --showsecret`, podman 4.7+): one equal to the configured value is left in the store and not rewritten, a different one is rewritten, and neither value reaches the output |
| `TestManagerDeployPodmanSecretReadBackProbe` | The comparison's order and argv: the version is asked once, then one `secret inspect --showsecret --format {{.SecretData}} <name>` per secret before anything is written, and the stored value reaches no argv and no output |
| `TestManagerDeployPodmanBelow47NeverReadsBack` | On a podman below 4.7, or one whose version is unparseable or empty, there is no `--showsecret`: every secret counts as changed and no SecretData call is made, even when the store holds the configured value |
| `TestManagerDeployPodmanTreatsAFailedReadBackAsChanged` | A `secret inspect` that fails (no such secret on a first deploy) is a mismatch, so the secret is written |
| `TestManagerDeployPodmanReplaceOnlyOnPodman47` | The old pin that no argv may carry `--replace`, inverted: it appears only when the version reads 4.7 or later (4.6.9 no, 4.7.0 yes, surrounding space ignored) and never for an unparseable, empty or failed version probe |
| `TestManagerDeployPreviewNeverReplaces` | The Echo runner probes nothing: no `podman version` call, no `--showsecret` and no `--replace`, only the remove-then-create pair that works on every supported podman, with no label |
| `TestManagerDeployRestartsAReloadingUnit` | `systemctl is-active` printing `reloading` counts as running (`systemd.Active`), so a changed unit is restarted and not handed a start that does nothing |
| `TestManagerDeployRejectsEmptySecret` | An empty required secret fails the deploy naming the field rather than starting a broker without one. It is a backstop rather than the everyday gate: on a loaded env file `config.Validate` has already refused an empty psk, so reaching this needs a `Config` built in code |
| `TestManagerDeployDockerDryRunMasksSecretEnv` | Dry-run needs no secret value on disk, asks nothing, and echoes the compose command (`compose -f - --project-directory . up -d`) with its file as a byte count -- never as text -- and the environment as `NAME=***`, the deploy digest included, without the password |
| `TestManagerDeployPodmanDryRunHidesSecretBytes` | The dry-run echo shows the secret-create command and a stdin byte count, never the values, and asks nothing |
| `TestManagerRedeployUnchangedRestartsForRotation` | Docker: `--restart` against an unchanged running container forces `up -d --force-recreate` and says why (it asks nothing). It is `--restart`'s remaining job: a rotated password is noticed by the deploy digest now (`TestManagerRedeployRotatedPasswordAsks`) |
| `TestManagerRedeployPodmanUnchangedRestartsForRotation` | Podman: with the unit and every secret unchanged, `--restart` still restarts the running service and says why; nothing was written, so no `daemon-reload` |
| `TestContainerRunningMatchesNameExactly` | The running probe matches the container name exactly (`containercli.HasName` over `containercli.List`'s three-field rows), so a sibling deployment on the same host (`solace-edge` next to `solace`) is never mistaken for this one: exact, among-others, sibling-only, prefix-only, empty, whitespace-padded and short-row listings, the argv being the running listing, plus a failed probe reading as not-running AND not-answered |
| `TestManagerDeployDockerProbeUnansweredErrors` | M4: when the `ps --filter status=running` probe itself fails, `deployDocker` does not read that silence as "not running" and skip the question for a live broker -- it errors out naming the container and that the probe could not answer, and nothing reaches compose |
| `TestManagerRedeployStoppedContainerIsLeftToCompose` | A stopped container with a stale label is brought up with a plain `up -d` -- no `--force-recreate` and no question, since a stopped broker carries no traffic. The label covers the file and the secrets, so compose itself recreates one whose configuration differs; it replaced "a stopped container is always recreated" |
| `TestManagerDeployDockerRestartFlagOnAStoppedContainer` | `--restart` on a stopped container is still a plain `up -d`: `--force-recreate` is only for a running, unchanged one |
| `TestManagerDeployPodmanWritesUnit` | The quadlet unit is written, then daemon-reload and service start |
| `TestManagerDeployPodmanDryRunSkipsWrite` | Dry-run echoes the systemctl steps without writing the unit |
| `TestManagerDeletePodmanRemovesUnit` | Delete stops the service, removes the unit, and daemon-reloads |
| `TestManagerDeletePodmanStopFailsServiceActiveBlocksRemoval` | A failed `systemctl stop` proves nothing by itself (`podman info`/Preflight only shows the engine is reachable), so when `serviceState` still reports the unit `active`, Delete blocks the unit removal, the daemon-reload, and (via the purge gate) the data-directory rm, instead of reporting success over a broker still serving traffic |
| `TestManagerDeletePodmanStopFailsServiceInactiveProceeds` | The same failed stop, but `serviceState` confirms the unit is already `inactive` -- the benign "already stopped" case still proceeds exactly as before |
| `TestManagerDeletePodmanStopFailsStateUnknownBlocksRemoval` | The case the guard exists for: the stop failed AND `systemctl is-active` answered nothing, which is what an unreachable rootless systemd user session looks like while `podman info` still succeeds on the engine socket. `is-active` exits non-zero for every state but `active`, so the exit code cannot tell "stopped" from "could not ask" -- only the state text can, and no text means refuse. Pins that silence is never read as "already stopped" |
| `TestManagerDeletePodmanRemovesAnUnresolvedPassphraseSecret` | A `tls.certPassphraseEnv` whose variable the shell does not hold still names `<name>-tls-passphrase`, so `Delete` removes the secret `deploy` created |
| `TestManagerDeletePodmanRemovesSecrets` | Delete removes every secret `createPodmanSecrets` loaded into podman's own store (the same `render.ContainerSecrets` list), so they no longer outlive a `broker remove --delete-data`; a failing credential removal warns rather than failing a teardown that otherwise succeeded (the certificate is the exception, `TestCertSecretRemovalFailureIsFatal`) |
| `TestManagerDeletePodmanPurgeRootless` | Rootless purge EMPTIES the data dir through `podman unshare find -mindepth 1 -delete` -- the contents belong to a subuid, so clearing them needs the namespace the chown used -- and asserts no `rm -rf` of the directory itself |
| `TestManagerDeleteDockerComposeDown` | Delete runs `compose -f - --project-directory . down` with the teardown file on stdin (no file on disk to find): it names the project and the one service and declares nothing, so `down` interpolates nothing, needs no secret defined, and the compose child gets no environment |
| `TestManagerDeleteDockerPurgeClearsDataDir` | Delete runs `compose down` and, with purge, EMPTIES the data dir with `find -mindepth 1 -delete` -- asserting both that the contents go and that no `rm` removes the directory, which would throw away the ownership and mode prep established |
| `TestManagerDeletePurgeRefusesUnsafeDataDir` | `Delete` with purge refuses a relative, `-delete`, empty or file-system-root `docker.dataDir` before any `find` runs, naming the key |
| `TestManagerDeleteDockerNeedsNoComposeFile` | No compose file is looked for any more and there is no stop/rm fallback: Delete is `compose down` with the file rendered now on stdin, and no stop/rm |
| `TestManagerLifecyclePodmanSystemctl` | `Start`/`Stop`/`Restart` on podman drive `systemctl {start\|stop\|restart} <name>.service` rather than the engine directly, since the quadlet unit owns the container's lifecycle -- covered rootful and rootless, since only rootless prepends `--user` |
| `TestStatusAllFindsBrokersByLabelNameAndImage` | Covers the container answer to `--all`: discovery is by what the module's find matches (containercli.Find) -- the label this tool stamps, a part of the name, or the broker's image name -- not by the name this env file configured, so a broker someone deployed by hand still shows up and an unrelated container never does. |
| `TestStatusAllReportsNothingFound` | An empty result says so in words. This is the ordinary case on a host not yet deployed to, where a bare header would read as though the command failed to look |
| `TestStatusAllWrapsListError` | An engine that cannot be asked (docker not running, podman socket down) fails loud naming the cause, rather than reporting an empty host -- which would be a lie in exactly the situation being diagnosed |
| `TestStatusAllDetailInspectsEachAndKeepsSecretsOut` | `--detail` inspects every container it found with `container inspect <name>`, and the decoder never reads the environment. Secrets are files under `/mnt/secrets`, so mounts name them without reading them -- while docker's compose secrets are environment-sourced, so reading the environment here would put passwords on the terminal and into scrollback |
| `TestManagerLifecycleDocker` | `Start`/`Stop`/`Restart` on docker run the plain engine verb on the container (`docker {start|stop|restart} solace`), through no compose at all: it works on every compose implementation and needs no file, on disk or on stdin |
| `TestManagerLifecycleDockerDryRun` | The preview shows the same plain verb (`+ docker start solace`) |
| `TestManagerRedeployUnchangedIsNoOp` | Re-deploying an unchanged artifact against a running broker changes nothing and asks nothing. Podman: no `daemon-reload`, `start`, `restart` or `secret create`/`rm`, the unit file is not rewritten, and the log says it is unchanged and names `--restart`. Docker: the plain `up -d` still runs (compose decides, and with the label equal it recreates nothing), never with `--force-recreate` |
| `TestManagerRedeployChangedNeedsConsent` | The redeploy rule, compare then ask, then prepare the host and write: a changed unit or compose file against a RUNNING broker asks first. A "no" (or a Manager with no `Confirm` seam) writes no unit, stores no secret, runs no `daemon-reload`/`restart`/`compose` and says nothing was changed; a `Confirm` error (no terminal, no `--no-prompt`) fails the deploy with that error and the same nothing; `--restart` applies without asking; a yes writes, reloads, then restarts (docker: a plain `up -d`). A stopped broker is not asked about. Docker asks too when the container has no digest label, its inspect fails, or the answer holds no container |
| `TestAHostPreparationThatFailsStopsTheDeployBeforeItsFirstWrite` | The preparation runs inside the deploy: a registry login that fails, its last step, ends the deploy with the login error on docker and podman, and no compose up, unit file, secret or systemd change follows; the password is in no error |
| `TestADeclinedRedeployLeavesTheHostAsItWas` | The question comes before the host is changed, on docker, rootful podman and rootless podman (linger off, registry credentials set): a "no", a question that cannot be asked and a Manager with no `Confirm` run no mkdir, chmod, chown, `podman unshare`, `loginctl enable-linger`, registry login, secret create or remove, unit write or compose up, and leave the unit on disk as it was; a yes prepares the host (the data directory's `mkdir`) only after the question was asked |
| `TestManagerRedeployRotatedPasswordAsks` | Why the comparison exists: a rotated password leaves the compose file and the quadlet unit byte-identical, yet the deploy notices it and asks, on both platforms. Docker: the label of the container equals the digest of the OLD password, so the new one differs. Podman: the store holds the old password and the current PSK, so only the changed secret is rewritten and the unchanged one skipped, then the service is reloaded and restarted |
| `TestManagerRedeployPodmanDeclinedRotationWritesNothing` | A "no" to a rotated password stores nothing, so the next deploy asks again |
| `TestManagerDescribe` | `<runtime> container inspect <name>` on both platforms, plus the installed unit on podman, with a missing unit tolerated |
| `TestManagerCopy` | The copy verbs: cp out of and into the container, per-file reporting, an error with no files, and a non-zero exit when any file fails |
| `TestManagerPrepHostRegistryLogin` | prep logs in to the registry with the password on stdin, never in an argv |
| `TestManagerPrepHostNoLoginWithoutCreds` | No credentials means no login attempt |
| `TestManagerPrepHostRejectsHalfCredentials` | A user with no password (or the reverse) fails loud rather than attempting a broken login |
| `TestManagerStatusPodman` | Status shows the systemd unit and lists the containers (`containercli.List`) |
| `TestManagerStatusDocker` | Docker status issues ONE listing, `ps --all --no-trunc` with the three-column template, filters it to this container's exact name in Go and prints it as a table: a sibling (`solace-edge`) and an unrelated container are never in it, and neither is compose or a ports column |
| `TestManagerStatusDockerDryRun` | The preview shows the listing and the `container inspect` it would make, and does not claim the container is missing -- an Echo listing answers nothing |
| `TestManagerStatusSaysWhenTheContainerIsNotThere` | An empty listing for this container is stated in words rather than printing a bare header |
| `TestManagerStatusFailsWhenTheListingFails` | Unlike the inspect detail, the listing is what status is for, so its failure is the command's, with the engine's own error |
| `TestStatusPrintsEngineTextThroughPrintable` | The name, image and status come from the engine about a container this tool did not necessarily create; each passes through `inspect.Printable` before the table, ESC, BEL and C1 controls included |
| `TestManagerLogsCLIShell` | `logs` builds `containercli.Logs` (options before the name, in the shared order: `-f`, `--timestamps`, `--tail`, `--since`), and `cli` and `shell` exec interactively as `exec -i -t <name> ...` |
| `TestManagerLogsRefusesPrevious` | `--previous` is refused on both engines with `containercli.NoPrevious`'s message naming the engine, and nothing reaches the runner |
| `TestManagerSessionNeedsAContainerName` | `containercli.Exec` refuses an empty name, so a Manager over a config with no container name attaches nothing |
| `TestManagerCheckEngineError` | A failing engine check (`info`) fails `Check` and is its only call: nothing is probed after an engine that does not answer |
| `TestManagerPrepHostMkdirError` | A mkdir failure propagates |
| `TestManagerPrepHostChownError` | A chown failure propagates |
| `TestManagerPrepHostRootlessUnshareChownError` | A rootless `unshare chown` failure propagates |
| `TestManagerDeployPodmanMkdirError` | An uncreatable quadlet dir fails deploy |
| `TestManagerDeployPodmanWriteUnitError` | An unwritable unit path fails deploy |
| `TestManagerDeployPodmanDaemonReloadError` | A daemon-reload failure propagates |
| `TestManagerDeployPodmanStartError` | A service-start failure propagates |
| `TestManagerDeployPodmanEUIDGuardFails` | Rootless-as-root is rejected by the executor-side call of `GuardPodmanEUID`, which `Deploy` keeps because a wrong-account deploy writes into the secret store before anything can be undone |
| `TestManagerDeployDockerComposeUpError` | A `compose up` failure propagates |
| `TestManagerDeletePodmanDaemonReloadError` | A daemon-reload failure during delete propagates |
| `TestManagerDeletePodmanRemoveUnitError` | An unremovable unit path fails delete |
| `TestManagerDeleteDockerComposeDownError` | A `compose down` failure propagates |
| `TestManagerDeletePurgeError` | A failing data-dir clear under `--purge` propagates; the injection targets the purge `find` alone, not `compose down` |
| `TestManagerStatusPodmanUnitInactiveTolerated` | An inactive unit warns but status still lists the containers |
| `TestStatusListingCarriesNoPortsColumn` | The property the template exists for, asserted on the argv rather than on engine output no test can produce: the listing asks for `--all --no-trunc` and NAMES/IMAGE/STATUS and never Ports |
| `TestGuardPodmanEUID` | The ONE definition of the invariant -- the same function `cli.prepare` runs before any podman command, now `rootless.Decide(euid, podman.rootful, "podman.rootful")` -- across root without `rootful` (refused), `rootful` as non-root (refused), rootless as non-root and `rootful` as root (pass), plus the cases that pass without asking: a non-POSIX euid keeps the setting (both ways), docker is never guarded, and the Echo runner reaches no host |
| `TestGuardPodmanEUIDMessagesNameTheKeyAndTheFix` | Both refusals name the key (`podman.rootful`, passed to the shared rule), the account found, and the ways out: root without it is told to set `podman.rootful=true` or run as the rootless user without sudo, and `rootful` as non-root is told to re-run with sudo or remove the key to deploy rootless |
| `TestManagerPrepHostRootlessAsRootFailsHard` | PrepHost shares the one guard definition and fails hard (one definition, one message) when deploying rootless (`podman.rootful` unset) but the process is root, instead of only warning and going on to mkdir/chown under the wrong namespace mapping -- neither call is reached once the guard rejects |
| `TestManagerDeployPodmanSecretError` | BOTH halves of the store write below podman 4.7 (`secret rm --ignore` then `secret create`) and the single `create --replace` at 5.2.0. Any of them failing must stop the deploy and name the config key behind the secret (`semp.adminPass`), not the podman verb. The rm half is fatal: `--ignore` absorbs the only benign case, so a failure that survives it is real |
| `TestManagerNilSinks` | Nil log and output sinks fall back to discard and stdout without erroring |
| `TestManagerDeletePodmanRemovesWhatTheDeployedUnitNames` | The unit on the host is read before it is removed, and the secrets its Secret= lines name are the ones removed -- so one the env file no longer derives (a certificate dropped since the deploy) goes too, one that is not this deployment's own is left, and a dropped certificate that cannot be removed still fails the teardown because it holds the private key. |
| `TestManagerDeletePodmanWithNoUnitRemovesTheNamesTheEnvFileDerives` | No unit on the host to read (never deployed, or removed by hand), so the names are the ones the current env file derives, each by name with --ignore. |
| `TestWriteArtifactReplacesAnOlderFileAtOwnerOnly` | The unit and the sysctl drop-in are installed 0600 whatever the umask is, the missing directories made; an unchanged file is not rewritten and keeps its mode; a changed text replaces an old 0644 file with a new 0600 one |
| `TestWriteArtifactRefusesASymbolicLink` | A symbolic link at the target is refused with an error naming the artifact, the path and the link, and what the link points at is left untouched |

### rootless_test.go

Fixtures: `healthyRootlessOut(nrOpen)` answers every probe in the podman host-readiness block
AND the two host-limit probes the way a correctly prepared host would, keyed by the SHAPE of
each call rather than by index, so a row can be added or reordered without re-teaching it --
`limits_test.go`'s `limitsMgr` shares it, since those tests are about the host ceilings and
every other row has to pass for the failure they assert to be the one they mean. Its
`user@<uid>.service` branch is matched BEFORE the `systemctl show` one, because both are
`systemctl show` and only the first asks the system manager about that unit's limits. `fakeEnv(m, initial)`
replaces the `Getenv`/`Setenv` seams with a map, because `ensureUserSession` WRITES
`XDG_RUNTIME_DIR` and `DBUS_SESSION_BUS_ADDRESS` and an `os.Setenv` would leak into every test
after it; `newCapMgr` installs an inert pair for the same reason. `rootlessMgr()` is the
healthy host each case then breaks in exactly one place, and `failOnCall` fails one captured
`Output` call while leaving the rest healthy, which is what makes a row's failure attributable.
`lingerOff(nrOpen)` is `healthyRootlessOut` with the one repairable row turned off, which is
what separates the read-only caller from the mutating one.

`rootlessMgr` sets `Podman.SystemctlUser` and `Podman.WantedBy` by hand for the same reason
`ctrCfg` sets `Scaling.CPU`: the fixture skips `ApplyDefaults`, which is where the two knobs
derived from `Rootless` come from. Leaving `SystemctlUser` empty sends every rootless probe to
the SYSTEM bus -- the one thing these rows exist to prove does not happen -- which is exactly
how the first version of `TestCheckPodmanHostHealthyReportsEveryRow` failed.

| Test | What it covers |
| --- | --- |
| `TestCheckPodmanHostHealthyReportsEveryRow` | All six rows report, and the exact argv of each probe (`loginctl show-user <uid> --property=Linger`, `systemctl --user show --property=Version`, the nearest-writable walk) -- a renamed flag is caught here rather than on a host nobody can reproduce |
| `TestCheckPodmanHostIsReadOnly` | `validate`'s own promise, asserted with linger OFF -- the one row the block CAN repair, so the read-only caller reporting it and leaving it alone is the whole test. Every call is `Output`, and none is `enable-linger`, `mkdir`, `chown` or `unshare` |
| `TestCheckPodmanHostSkipsDockerAndPreview` | Docker probes nothing at all here, and the Echo runner reports `skipped (preview)` rather than asserting against answers it cannot get |
| `TestCheckPodmanHostRootfulStopsAtEUID` | Rootful podman runs the euid row and nothing else: a privileged engine owns the id mapping and installs units under the system systemd instance. Its nofile ceiling is checked one level up, where it applies to every engine (`limits_test.go`) |
| `TestCheckPodmanHostEUIDMismatchProbesNothing` | The reachability-first rule: probed as root, a rootless block would read the WRONG user's linger and runtime directory, so it fails and asks nothing. The `skipped (euid mismatch)` rows are gone with the CLI guard -- `cli.prepare` refuses a mismatch before this block can run, so a report enumerating rows nobody will see would describe a path the operator cannot take |
| `TestEnsureUserSessionDerivesBothWhenUnset` | The sudo/su/cron case: both variables derived from the euid, the runtime dir probed with `test -d` first, and the report saying `(derived)` |
| `TestEnsureUserSessionNeverOverwritesInherited` | An operator who set one meant it -- neither value is touched, and the report says `(inherited)` |
| `TestEnsureUserSessionDerivesEachHalfIndependently` | The middle ground where one survives and the other does not: the derived bus is built from the INHERITED runtime dir, and both origins are named |
| `TestEnsureUserSessionExportsNothingWhenTheDirIsMissing` | The ordering the function exists for: nothing is exported once the directory is known absent (the `test -d` probe exiting 1), because a derived path to a directory that is not there turns "you are under sudo, or this user has no session" into an obscure systemctl failure several rows later; the rows needing the bus are skipped, not failed |
| `TestEnsureUserSessionReportsAProbeThatCannotRun` | Only exit status 1 means the directory is absent: any other failure of the `test -d` probe is reported as a probe that could not run, with its cause, never as "does not exist", and nothing is exported |
| `TestEnsureUserSessionProbesOncePerRun` | Memoisation: every systemctl call funnels through it, so three calls cost one probe |
| `TestSystemdClientCarriesTheSessionWithoutPrepHost` | Is why the memoised call lives on the clients rather than only in the readiness block: `broker start`/`stop`/ `restart`/`remove`/`status` drive systemd without ever calling PrepHost. The variables ride the call's own environment, never this process's. |
| `TestCheckIDMappingRefusesAnUnmappedRunUser` | A `runUser` outside this user's subuid range is refused, naming the id, the range and the two commands that fix it -- replacing the bare `invalid argument` `podman unshare chown` would otherwise report. The mechanism is documented rather than restated in the error |
| `TestCheckIDMappingSkipsNamedRunUser` | `config` accepts account NAMES here, which name accounts inside the container image and cannot be resolved from the host, so the row skips and says why |
| `TestCheckIDMappingRefusesWhenNothingIsAllocated` | The shape a `useradd --system` or a directory (LDAP/AD) account arrives in. The process ALREADY runs as the account the container will use, so an empty list is an answer about that account rather than a gap in what was asked -- podman then maps only container id 0 and every non-zero `runUser` is unusable with nothing on screen to say why. Reported, not skipped |
| `TestCheckIDMappingPassesGidZeroWithAnEmptyGIDMap` | Container gid 0 is the invoking user's own group and needs no subgid allocation: `runUser 1000:0` passes for a user whose GIDMap is empty (`rootless.CheckIDMap` passes id 0) |
| `TestIDMappingCommandsNameTheAccountLiterally` | The privileged line is meant to be FORWARDED to an administrator, so `$(id -un)` in it would resolve to whoever ends up running it rather than to the account needing the range |
| `TestSuggestSubIDRangeAvoidsExistingAllocations` | Why the range is computed from `/etc/subuid` + `/etc/subgid` rather than hardcoded: two accounts sharing a subuid range map to the same host uids, which is a containment hole, and only newer shadow-utils refuse to create one. Covers an empty host, one existing account, out-of-order entries, junk lines, and a need larger than the conventional 65536 block |
| `TestSuggestSubIDRangeSaysWhenItIsGuessing` | An unreadable `/etc/subuid` makes the proposal a convention rather than an answer, so the command carries an inline `# check this does not overlap` -- otherwise an administrator applies an overlapping range believing it was checked |
| `TestIDMappingErrProposesTheNextFreeBlock` | Ties the computation to the command an operator actually forwards, and pins that a COMPUTED range carries no caveat comment |
| `TestHostUserNameFallsBackToTheUID` | `id -un` is authoritative (it sees the directory accounts an `/etc/passwd` read would miss), but `usermod` takes a numeric uid too, so a failed lookup still yields a usable command |
| `TestCheckLingerRefusesWhenDisabled` | The footgun the whole block exists for, on the READ-ONLY caller. The refusal is the shared `rootless.CheckLinger`: the consequence (user units stop at logout, no start at boot) and the command, and it names no broker |
| `TestPrepHostEnablesLinger` | The point of the `fix` flag: enabling linger for the INVOKING user needs no privilege (polkit's `set-self-linger`), so it belongs with prep's other unprivileged preparations rather than in a refusal. The argv is pinned exactly, and the ABSENCE of a username argument separately -- `enable-linger <user>` is the variant needing admin auth, and prep must be unable to issue it. Prep then carries on to the mkdir |
| `TestPrepHostSkipsLingerWhenAlreadyEnabled` | The common case costs one read and no write, so re-running deploy does not keep poking logind |
| `TestPrepHostLingerEnableFailureIsActionable` | The case the privilege argument does NOT cover: polkit can still decline on a non-active session or a tightened `set-self-linger`. That leaves exactly one thing to do, so the error carries only the administrator's form, naming the account. Nothing is created once the repair itself failed |
| `TestValidateReportsLingerAndPrepFixesIt` | The two callers reading the SAME block differently: one definition of a ready host, two dispositions. `fix=false` reports and issues nothing; `fix=true` repairs and passes |
| `TestCheckLingerRefusesWhenLoginctlCannotRun` | Quadlet is a systemd generator, so a host whose logind does not answer cannot run this deployment however the other rows read -- a failure, not a skip, and reached only once the session row has passed so it can no longer fail merely for a missing bus address |
| `TestCheckUserSystemdRefusesWhenTheBusIsDead` | The promise deploy's own `daemon-reload` cannot keep, because the unit is on disk by then: the bus is proven before anything is written, and the error names `podman.socket`, `enable-linger` and that sudo is the wrong answer |
| `TestCheckDataDirRefusesAnUnwritableParent` | The ordinary first run as a non-root user, since `dataDir` defaults under `/opt`, which no unprivileged user can write to, and that default does not change for rootless. The row names the EXISTING directory at fault rather than only the configured one, and the handed-over `chown` targets THIS user rather than `runUser` -- prep's own `podman unshare chown` sets the in-namespace ownership afterwards. Both questions have to answer no: the fixture fails the host-side walk AND the namespace probe |
| `TestCheckDataDirAcceptsAnAlreadyChownedDir` | The case a prepared host hits on every run after the first: `podman unshare chown` moved the directory to a subuid this user cannot become, so the host-side test fails by design. The row re-asks inside the namespace and passes, which is what stops a ready host being refused for being ready |
| `TestNamespaceWritableIsRootlessPodmanOnly` | Docker and rootful podman have no user namespace, so there is no second question: the helper answers false and probes nothing |
| `TestCheckPodmanHostReportsEveryFailureInOnePass` | What `validate`'s own help promises, and why the errors are joined rather than returned at the first: two broken rows both survive into the error |
| `TestPrepHostRefusesBeforeTouchingTheHost` | The integration of the read-only property: an unready host stops prep with no `mkdir`, `chmod`, `chown` or `unshare` having run. The data-dir row's own `podman unshare sh -c 'test -w ...'` probe is excluded by name, since it reads rather than changes. The unready row is deliberately the DATA DIR rather than linger, since linger is the one thing prep repairs and using it would assert the opposite |
| `TestPrepHostMkdirFailureExplainsRootless` | The guidance the legacy bash carried (`002-host-prep.sh`) and the Go port dropped -- unreachable in practice now, so this covers the race where ownership changes between the check and the create |
| `TestPrepHostMkdirHintIsRootlessOnly` | Rootful podman and docker create the directory as root, so the rootless advice would be wrong there |
| `TestCheckReportsDNSAndPodmanHostTogether` | The one-pass promise at the `Check` level: DNS, the podman readiness rows and the host ceiling are all broken at once, and every cause survives into the joined error |

### limits_test.go

The host rlimit ceilings. `--ulimit` is only a REQUEST: the engine performs the
`setrlimit`, so what it may ask for depends on the privilege it holds. Docker and
rootful podman run a privileged engine bounded only by `fs.nr_open`; rootless podman
runs under `user@<uid>.service` with no `CAP_SYS_RESOURCE` and is bounded by that
unit's HARD limits, and by this login session's own hard `nofile` and core limits for
anything the operator runs against the container. `/etc/security/limits.d` bounds that last one only -- it is read
by `pam_limits`, for login sessions, not for a systemd service -- so the rows that refuse
over it and the rows that do not are deliberately different.

Fixtures: `limitsMgr(t, p, rootless, nrOpen)` builds a Manager for platform `p` whose
limit probes answer `nrOpen` and whose every other probe answers healthily, with the
euid each platform's own invariant demands (rootful podman requires root, rootless
refuses it). It redirects `Manager.SysctlDropIn` into a temp directory: the default is
`/etc`, and a test that raised `nr_open` would otherwise write to the machine running
it. `healthyNrOpen` and `healthyUserManagerProps` are the healthy answers the other
files' fixtures share; the latter reports a LOW SOFT limit on purpose, because only
hard limits can bind.

| Test | What it covers |
| --- | --- |
| `TestPrepHostChecksNrOpenOnEveryTarget` | The behaviour change: the kernel ceiling binds whichever engine starts the container, so it is checked on docker, rootful podman and rootless podman alike rather than on rootless alone. A stock host passes, which is the outcome that matters -- `fs.nr_open` defaults to exactly the ask |
| `TestPrepHostNrOpenTooLowRefusesAsNonRoot` | A non-root caller cannot `sysctl`, so the row hands over both commands -- the live one and the one that survives a reboot -- probes nothing further and writes nothing. It must NOT name `limits.conf` or `limits.d`: sending an operator to `pam_limits` would have them change something that cannot affect the container |
| `TestPrepHostNrOpenRaisedAsRoot` | Raising `nr_open` is live immediately, unlike a `pam_limits` change, so prep applies it, writes the `sysctl.d` drop-in that persists it, says what it changed, and CONTINUES |
| `TestPrepHostNrOpenRaiseFailureRefuses` | A failed repair falls back to the instructions rather than reporting a success the kernel did not grant, and carries the underlying cause |
| `TestPrepHostNrOpenDropInWriteFailureRefuses` | The `sysctl -w` took effect but the drop-in that makes it survive a reboot could not be written, which is not a success to report. The path is pointed inside a regular file so `MkdirAll` fails the way an unwritable `/etc` would, and the refusal still hands over the remedy |
| `TestCheckLimitsRootlessUserManagerUnreadableFailsLoud` | A `systemctl` that cannot be reached at all is an anomaly and fails loud naming the unit -- the boundary against the empty-answer case above, which skips |
| `TestPrepHostNrOpenUnreadableSkips` | The false-refusal guard: Docker Desktop runs the engine in a VM, so `/proc` here belongs to a kernel no container will run under. There is nothing to assert, and refusing a healthy host over a missing file would be the defect |
| `TestPrepHostNrOpenUnparseableFailsLoud` | A `/proc` that answers in a shape this cannot read is an anomaly, not a ceiling to be assumed adequate |
| `TestPrepHostNrOpenEmptyAnswerSkips` | The other half of that rule: NO answer is not a garbled one. A probe that exits 0 and prints nothing has told us nothing, so it skips -- which is also what keeps every test in this package that is about something else from having to seed a limits answer |
| `TestCheckLimitsRootlessEmptyUserManagerAnswerSkips` | The same rule for the `systemctl show` probe, with its boundary: an empty answer skips, while an answer carrying SOME properties but not the ones asked for still fails loud naming the missing one |
| `TestValidateNeverWritesTheSysctlDropIn` | `validate` promises a run that disturbs nothing, so it reports the same shortfall and repairs none of it -- even as root |
| `TestCheckLimitsRootlessRefusesAShortUserManager` | The rootless ceiling, and the refusal a default host actually gets: `LimitMEMLOCK` ships at 8 MB. The message names the unit, the short value, BOTH drop-ins -- the `user@<uid>.service.d` one that bounds the container, scoped to the uid rather than the template unit, and the `limits.d` one that bounds what the operator runs against it from a login shell, its core lines included -- plus `daemon-reload` and `loginctl terminate-user`, with the account resolved by name rather than left as a placeholder so the drop-in forwards as-is. Naming only the first drop-in is how an operator ends up finding the second the hard way. Never repaired whatever `fix` says: the drop-in needs root, and a rootless deploy as root is already refused |
| `TestCheckLimitsRootlessSessionNoFile` | The third rootless ceiling, and the one that bounds the OPERATOR rather than the container: `podman exec` and the admin commands inherit this session's rlimits, which `pam_limits` sets. A stock host is at 524288, so this is a row a fresh install actually fails. The refusal names the `limits.d` drop-in, both lines with the account resolved, and `loginctl terminate-user`; nothing may touch that path -- the drop-in needs root, which a rootless deploy never has |
| `TestCheckLimitsSaysRestartTheSessionOnce` | A stock rootless host fails BOTH drop-in rows, and one session restart picks up whichever were written -- so `loginctl terminate-user` is counted, and must appear exactly once however many rows asked for a file. Both causes still survive the join |
| `TestCheckLimitsNrOpenAloneNeedsNoRestart` | `sysctl` is live immediately, so the `nr_open` row must not drag the session-restart line in behind it |
| `TestCheckLimitsSessionRowsAreRootlessOnly` | Docker and rootful podman start the container from a privileged daemon, so the shell that issued the command bounds nothing it does and neither session probe (`ulimit -Hn`, the `/proc/self/limits` core read) may run |
| `TestCheckLimitsRootlessSessionCore` | A session hard core limit of 0 (the `* hard core 0` hardened baselines set) refuses: the container would start, but `podman exec` gets its rlimits from this session and fails with `setrlimit RLIMIT_CORE`. The refusal names the `limits.d` core lines, the alternative of lowering `podman.ulimits.core` to the session's value, and the one session restart; the row reports what it found, and nothing writes the drop-in |
| `TestCheckLimitsRootlessSessionCoreFollowsTheConfiguredLimit` | The session is held to what `ulimits.core` asks for: core 0 passes a session granting none, 1 GiB passes an unlimited session, and 1 GiB on a 1 MiB session refuses, asking for 1048576 -- KB, the unit limits.conf counts core in |
| `TestCheckLimitsSessionCoreUnreadable` | The core row's non-answers: an empty `cat /proc/self/limits` (no `/proc` to ask) skips and says so, while a hard limit that will not parse and a table with no `Max core file size` line both refuse |
| `TestPamCoreValue` | A core floor in bytes becomes limits.conf's KB, rounded up so the grant covers the ask; unbounded is `unlimited` |
| `TestCheckLimitsRootlessCoreFloorFollowsTheConfiguredLimit` | `ulimits.core` is the one limit the operator may lower, so `user@<uid>.service`'s `LimitCORE` is held to what the unit will ask for, not to unlimited: with `core: 0` a host granting no dumps passes; with 1 GiB the same host is refused with `LimitCORE is 0, needs 1073741824` and drop-ins asking for exactly that (`hard core 1048576` in the limits.d one, which counts KB); and the default `-1` still needs `infinity` |
| `TestCheckLimitsRootlessRefusesUndelegatedControllers` | The rootless quadlet carries a cpuset now, and the cpuset controller is not delegated to a user slice by default, so an undelegated host would fail the container at start. Same row and same drop-in as the rlimits, because it is the same file |
| `TestCheckLimitsRootlessUnparseableLimitFailsLoud` | A `systemctl` property that IS reported but in a shape this cannot read is an anomaly, not a limit to assume adequate -- distinct from the property being absent, which names the property, and from the whole answer being empty, which skips |
| `TestCheckLimitsSessionNoFileUnreadable` | The session row's two non-answers, splitting the way every other probe does: nothing at all is a skip, a value that will not parse is a refusal |
| `TestMissingControllers` | The set arithmetic alone: order does not matter, extras are fine, and an empty value means nothing is delegated |
| `TestCheckLimitsRootlessReportsTheSoftLimitWithoutGating` | Only a hard limit can bind: any process raises its own soft limit up to its hard one without privilege, and podman sets the container's from the artifact. So a low soft limit is reported and passes |
| `TestCheckLimitsPrivilegedSkipsTheUserManager` | Docker and rootful podman run a privileged engine, so there is no user manager in the path to ask about |
| `TestCheckLimitsSkipsWithoutPosixRlimits` | Windows has no POSIX rlimits, no shell to read them with, and an engine whose kernel is inside a VM -- one honest skip row, and nothing probed |
| `TestLimitsCheckAssertsWhatTheArtifactAsks` | Why the thresholds are constants in `internal/config` rather than literals in the check: a check asserting something the artifact does not ask for would pass while the broker started under-provisioned. Both rendered artifacts are searched for the same numbers |

### transport_test.go

| Test | What it covers |
| --- | --- |
| `TestTransportExecArgs` | Exec argv is `<runtime> exec [-i] <name> ...` with no `--` (docker rejects it), and the role argument is ignored because the transport is node-local |
| `TestTransportUpload` | The body rides stdin through `sh -c "cat > '<dest>'"` (`containercli.Upload`) and never appears in the argv |
| `TestTransportUploadQuotesDest` | Single-quote escaping stops a metacharacter in a path breaking out of the redirect |
| `TestTransportCopy` | `<runtime> cp` argv in both directions, container-name prefixed |
| `TestTransportEchoHidesUploadBody` | End to end over Echo: the body shows as a byte count, never in the traced line, and the exec carries no `--` and names this script's own broker-side files. Not reached by `regen` (which runs six packages, not this one), so its k8s twin failed alone when the argv shape changed |
| `TestTransportEchoHidesSEMPConfig` | End to end over Echo via `BackupSEMPPreflight` (redundancy-test's mate channel): the mate SEMP curl is echoed with its stdin as a byte count, never the admin password |
| `TestTransportRefusesWhatContainercliRefuses` | The exec and upload argv come from containercli, which refuses an exec with no command, one with no container name and an upload with no destination: each fails before anything reaches the runner |
| `TestTransportOutputKeepsStdoutBesideAnError` | A command that ran and exited non-zero returns the stdout it wrote beside the error, which the import driver reads to learn why a CLI script stopped (broker.Ops.runDriver). The error is still the error. |
| `TestTransportCarriesTheRootlessSessionInEnv` | Rootless podman needs the user session variables the environment may lack, and they ride the client's Env on the call, never this process's environment. A session the host cannot give adds none, and an echoed preview reads nothing. |
| `TestTransportOutputUnderEchoIsAPreview` | Under the Echo runner a read has no answer to give (runner.ErrUnanswered by construction), and the transport lets the preview carry on: the command is echoed, nothing comes back and no error. A failure that is not the preview's is still the caller's. |

### inspect_test.go

The single `<runtime> inspect` decode behind `broker status` on both engines. Docker and
podman disagree about spelling in three places -- the container name, the health status
key, and what a restart even counts -- so these pin the reconciliation and the difference
between an unknown answer and a confident wrong one.

| Test | What it covers |
| --- | --- |
| `TestInspectHealthReadsBothSpellings` | The one that matters most: a report naming only one engine's spelling renders EMPTY on the other, which reads exactly like "no healthcheck configured" -- the most misleading thing this report could say about a broker. The decode is `inspect.Decode`'s; what is pinned is `health()` over its result |
| `TestInspectDistinguishesNoHealthcheckFromUnknown` | An engine reports an unconfigured healthcheck as an empty status, so "not configured" and "configured but unknown" must not print the same -- one is a deployment choice, the other a missing answer |
| `TestInspectContainerRejectsAnUnusableReply` | Some engine versions answer a name they do not know with an empty ARRAY and exit 0, so `inspectContainer` turns the absence into an error naming the container rather than reporting one with no name, no image and no state; an empty answer and one that is not JSON are `inspect.Decode`'s errors, passed through |
| `TestInspectContainerArgv` | The engine call is `container inspect <name>` on both engines -- the subcommand that answers for containers alone, so an image or a volume with the same name never does |
| `TestInspectDecodesPartialOutput` | An engine version that stops emitting a field leaves that field unknown (`(unknown)` in the report) rather than failing the whole command -- the report is the point, and three quarters of it is worth more than none |
| `TestInspectContainerSurfacesTheEngineError` | An engine that cannot be asked (daemon down, socket gone) surfaces its own error rather than a parse failure about the empty output that follows, which would send whoever reads it looking for a malformed reply that was never sent |
| `TestRestartCountComesFromSystemdOnPodman` | The fact this decode exists for: a quadlet unit is restarted by systemd, which stops and REPLACES the container, so the engine's own `RestartCount` stays 0 through any number of restarts. The count is asked of systemd as `show <unit> -p NRestarts --value` (`systemd.NRestarts`) and parsed by `systemd.ParseNRestarts` |
| `TestRestartCountUsesTheEngineOnDocker` | Docker restarts the container in place, so its own counter is the answer and there is no unit to ask |
| `TestRestartCountDoesNotAttributeOurUnitToAnotherContainer` | `broker status --all` discovers containers BY IMAGE, so it reaches brokers this env file knows nothing about -- and this env file's unit restart count is not their number |
| `TestRestartCountUnknownRatherThanZero` | systemd not answering (unit not installed, rootless/rootful mismatch), answering with a non-number, or answering a negative reads as unknown. A zero there claims "this broker has never restarted", which this tool has no basis for |
| `TestRestartCountUnknownWhenSystemctlFails` | The other way systemd declines to answer -- the command itself fails rather than answering unreadably. Both must read as unknown, never as zero |
| `TestReportStatePrintsEngineTextThroughPrintable` | The name, image, state, error text, finish time and mount paths come out of `container inspect` and land in a report a terminal renders; each passes through `inspect.Printable`, which also drops the C1 controls a bare ESC filter misses. The filter itself is tested in the shared module (`inspect.TestPrintable`); the decoder tests that moved with it are `TestDecode*` there |
| `TestReportStateNeverPrintsTheEnvironment` | On docker the compose secrets are environment-sourced, so a report that dumped the container's environment would put the admin password on a terminal, into scrollback, and into whatever ticket the output is pasted into. Secrets appear only as mount PATHS |
| `TestReportStateOnAStoppedContainer` | The half of the report an operator only reads when something has gone wrong: no start time worth printing, but the three facts that say why it stopped -- finish time, exit code, and the engine's own reason. It also pins that a writable mount is labelled `rw` and a read-only one `ro`, so a secret mount that turned up writable is a real finding |
| `TestReportStateOnAHealthyRunningContainer` | The ordinary case and the mirror of the above: health under docker's spelling with no failing-streak noise, a start time, and no exit code invented for a container that has not exited |

### secrets_test.go

The server certificate is the one secret this package has to READ: its bytes are the key
then the certificate, built from two host files. Docker hands it to the compose child's
environment, podman loads it into its secret store, compared next time by reading the stored value
back, which drives the restart. These pin both routes, the comparison, the clean-up of the `0600` host file earlier
builds wrote for podman, the "nothing happened" property on each failure path, and
previewability.

| Test | What it covers |
| --- | --- |
| `TestResolveSecretValuesBuildsTheBundle` | The read itself: the resolved value is exactly what `broker.ServerCertBundle` builds, key before certificate, and every credential secret is left alone |
| `TestResolveSecretValuesPreviewReadsNothing` | What keeps a dry run usable before the certificate exists on this host. `compose()` runs on six verbs, so without it a preview of any of them would fail on a missing file -- the same previewability `prepareSecrets` already protects for the pre-shared key |
| `TestResolveSecretValuesNamesTheUnreadableFile` | The error names the file, the secret AND the env-file key, because this failure reaches the operator from six different verbs |
| `TestResolveSecretValuesRefusesAKeyBearingCert` | The existing refusal from its new call sites: a `tls.cert` that already contains its private key would produce a bundle carrying the key twice, and the refusal now fires from inside `compose()` on docker and from the bundle write on podman |
| `TestPodmanResolvesTheBundle` | Podman resolves exactly one file-backed secret, `<podman.name>-tls-servercertificate`, whose value is the key then the certificate -- the same bundle docker gets, since both engines now deliver it as a secret |
| `TestDeployDockerPassesTheBundleAsEnvNotArgv` | The docker delivery end to end -- the bundle reaches the compose child through its environment and never through an argument vector or the compose file on stdin, and the deploy digest in the environment covers it: a renewed certificate changes the digest, which is all of docker's certificate change detection now |
| `TestTeardownVerbsDoNotReadTheCertificate` | A moved certificate must not block recovery. `compose down` needs every declared secret DEFINED but never reads it, and stop and restart act on the container by name, so those verbs keep working when the file is gone |
| `TestDeployDockerFailsBeforeAskingOrRunningAnything` | "Nothing happened" on the docker side: the certificate is read in `prepareSecrets`, before anything is asked or compose is run, so a bad certificate leaves the container untouched |
| `TestDeployDockerReReadsTheCertificate` | The child environment is built from a second read of the bundle; a certificate gone between the two is an error naming the file, with nothing run (reached through `deployDocker` directly, since `prepareSecrets` cannot see it) |
| `TestDeployPodmanLoadsTheBundleIntoTheStore` | Podman's whole delivery below 4.7: `secret create <name> -` with the bundle on stdin and no label, the rm before it, no read-back (`--showsecret` is 4.7+), no key material on any argv, the unit mounting it with `Secret=...,target=/mnt/certs/server/tls.pem`, and nothing written beside the quadlet unit |
| `TestDeployPodmanReplacesTheBundleOnPodman47` | With `--replace` available the bundle is one `secret create --replace <name> -` with the bundle on stdin, and neither the certificate nor the admin password is removed first |
| `TestDeployPodmanFailsBeforeWritingAnythingOnABadCert` | Podman's half of the same property -- the bundle is read before the store is touched, so a failure loads no secret, leaves no unit and issues no systemctl call |
| `TestCertSecretLabelDrivesTheRestart` | Why the store is read back: the unit names the secret, not its value, so a renewed certificate leaves it byte-identical. Against an active unit that is already current, a stored bundle equal to the configured one leaves the secret in place and asks nothing, while a different or absent one -- or one that cannot be read back -- overwrites it and asks to restart. The admin password is compared the same way and left alone throughout |
| `TestDockerCertRenewalDrivesTheRecreate` | The docker counterpart: the deploy digest (file and every value, the bundle included) rides the container as a label read back with `container inspect`. An equal label asks nothing; a different one -- a REAL renewal here, the certificate file rewritten after the digest was taken -- a missing one, or an inspect that fails asks first. Either way compose is left to decide: a plain `up -d` |
| `TestCertSecretRemovalFailureIsFatal` | The certificate secret holds the private key, so failing to remove it fails the teardown -- naming the secret and the command to remove it by hand -- instead of warning like any other leftover, and the other secrets are still attempted |
| `TestUpdateServerCertSecretPersistsWithoutRestarting` | The store half of `configure server-certs`, which never restarts: podman overwrites only the certificate secret and only when the stored value differs or is absent; docker keeps no store, touches nothing and says so; no certificate configured does nothing; an unreachable engine or an unreadable certificate fails, naming the cause, before the store is touched |
| `TestUpdateServerCertSecretFailsWhenTheStoreWriteFails` | `configure server-certs` stops, naming the config key behind the secret (`tls.cert`), when podman cannot store it |
| `TestSecretSummaryNamesTheCertificateSource` | The report reads no file, so the certificate's value is always empty there; on both engines it names its source keys instead of reporting a configured certificate as MISSING -- `tls.cas` too once a chain is configured -- while credentials keep `set`/`MISSING` |
| `TestContainerBundleCarriesTheChain` | On docker and podman the bundle `broker deploy` resolves is the key, the certificate, then the `tls.cas` chain -- the same bytes `configure server-certs` loads -- so both present the same chain and a renewed CA changes the digest a redeploy compares |
| `TestDryRunNeedsNoCertificateOnDisk` | The previewability guarantee one level up from the pre-shared key's: a preview works before any certificate exists, echoes the store write labelled with the `(preview)` placeholder rather than a digest, never probes the store, and writes nothing |
| `TestSolaceRowsRefusesAnEngineReturnedNameBackIntoArgv` | Closes a round trip that had no check: the names come out of `<runtime> ps` on this host, not from the env file, and `StatusAll` puts each straight back into an `inspect` argv. A row whose name fails `containercli.ValidName` is still SHOWN -- it is a real container and hiding it would be worse -- but its name is not returned, so nothing further runs against it, and the skip is stated |
| `TestDeployPodmanRemovesTheSecretsThePreviousUnitDropped` | A redeploy where the unit on disk mounted a secret the new unit does not runs `secret rm --ignore <name>` after the secret writes and before the start, and the progress output names the removed secret |
| `TestDeployPodmanRemovesNoSecretOnAFirstDeployOrAnUnchangedSet` | A first deploy (no unit on disk) and a redeploy whose unit mounts the same secrets run no stale-secret `secret rm`, and say nothing was removed |
| `TestDeployPodmanFailsWhenTheStaleSecretCannotBeRemoved` | A failing stale-secret removal fails the deploy with an error naming the step and the secret, and nothing is started |

### extrahosts_test.go

The podman floor `extraHosts` meets: the unit's `AddHost=` key needs podman 5.3, and the docker
compose file takes `extra_hosts` on any release.

| Test | What it covers |
| --- | --- |
| `TestExtraHostsBelowThePodmanFloor` | A podman older than 5.3 cannot load the `AddHost=` key a unit writes for `extraHosts`: validating, that is an error that ends with what to do ("or remove extraHosts"); on a deploy it is a warning and the deploy goes on, since the host's podman may carry the key back-ported |
| `TestExtraHostsAtOrAboveThePodmanFloor` | Podman 5.3 and later pass without a word |
| `TestExtraHostsWithAnUnreadablePodmanVersion` | A version that cannot be read, or a probe that fails, is a warning in both modes and never an error, since `validate` may run on a machine that is not the deploy host |
| `TestExtraHostsFloorAsksOnlyWhenItMatters` | No probe runs without `extraHosts`, on docker (whose compose file takes `extra_hosts` on any release), or under the Echo runner |
| `TestCheckHoldsExtraHostsToThePodmanFloor` | The floor is part of `Check`, so `validate` fails on a podman below 5.3 when `extraHosts` is stated |
| `TestDeployStopsOnARefusedArtifact` | A description the module refuses at render stops the deploy on docker and podman with its problems, before anything is started |

### judged_test.go

| Test | What it covers |
| --- | --- |
| `TestListLevelJudgesTheEnginesStatusText` | The `--all` listing cell in each engine's words: Up is `[ ok ]`, unhealthy outranks the Up before it, exited, dead and restarting are `[fail]`, starting, created and paused `[warn]`, an unknown word is not judged |
| `TestStateAndHealthLevels` | The same for the decoded state and health words |
| `TestAnUnhealthyContainerIsAFailAndOnlyTheVerdictRowsAreCounted` | The state block tags state and health and counts them; name, image, restarts and mounts carry no tag and are not counted |
| `TestAnExitedContainerIsAFailAndTheDetailOfAllCanBeLeftUnjudged` | An exited container is a `[fail]` state row; the `--all` detail block prints without tags and counts nothing |
| `TestSolaceRowsTagsEachContainerByItsStatus` | The `--all` listing is a tagged table counted per container; an unsafe name is a `[warn]` row carrying the name as data; an empty host is an untagged `brokers : none found on this host` row |
| `TestAMissingContainerIsAFailRow` | No container of the name is a counted `[fail]` row |
| `TestFailRowCarriesTheRemedyWhileValidating` | While validating, a failed check puts its remedy on its `[fail]` row and returns a reported error `keep` drops; outside validate the row is one line and the error carries the remedy; `keep` drops them with or without a Tally |
| `TestValidateDropsReportedErrorsAndKeepsTheRest` | `Check` returns nil for failures that are rows and leaves the Manager not validating; a printed row is never returned, Tally or not |
| `TestCopyCountsItsRowsAndLeavesTheVerdictToTheSummary` | The failed files are the count and the copy returns nil |
| `TestACanceledRedeployIsTheDeclinedError` | `cancelled` returns the one declined error and prints nothing |
| `TestADnsFailureCarriesItsRemedyWhileValidating` | An HA name that does not resolve is a `[fail]` row with the remedy on it, reported once |
| `TestARunningContainerThatRestartedIsAWarn` | A serving container with restarts is `[warn]`; none, a stopped container, or the unjudged `--all --detail` block leaves the row untagged |

---

## internal/engine

The wiring over the shared `runner` package: the `--verbose` announcer, `NoEnv` and
`IsEcho`, and the stream helpers every call site goes through. Execution, PATH
resolution, quoting, the echo runner and masking are the shared module's, and so are the
tests that pinned them (listed with their sources in its `docs/test.md`). These tests drive
`runnertest.Fake` and start no process. 12 tests across 2 files.

### runner_test.go

| Test | What it covers |
| --- | --- |
| `TestOnlyEnvRunnerCarriesRunEnv` | The narrowing, which is a security boundary rather than a tidiness one: `Cmd.Env` is how a secret reaches a child without passing through an argv, and exactly one caller needs it (the container manager's compose deploy, for docker's environment-sourced secrets). Every other runner holder -- the cluster, both transports, the mate channel -- wraps its runner in `NoEnv`. The unwrapped runner still passes environment; the wrapped one refuses it on `Run` and on `Attach`, naming the program and never an entry or a value, and never reaching the runner underneath; a malformed command is refused first; everything else passes through; and `IsEcho` sees through the wrapper for an echo runner and for nothing else |
| `TestRunStreamsToThisProcess` | `Run` hands the child this process's stdout and stderr, carries `Cmd.Stdin`, and returns the runner's error as it came |
| `TestOutputCapturesStdoutAndStreamsStderr` | `Output` returns the captured stdout -- the text too when the run failed, since a broker CLI or kubectl says why in that stream -- and leaves stderr live on this process's |
| `TestRedirectSendsTheChildsStreamsToItsWriters` | Under `Redirect`, inside `NoEnv`, `Run`, `Output`, `RunTee` and `OutputTee` send every streamed byte to the Redirect's writers in order and nothing to this process's stdout, while each helper's own capture still comes back to the caller |
| `TestRedirectIsSeenThrough` | The outermost of two stacked Redirects wins, no Redirect means this process's streams, and `IsEcho` sees an Echo through `NoEnv` and `Redirect` but not a redirected real runner |
| `TestSetupCarriesTheRunnerAndItsStreams` | The Setup a client is built from holds the runner as given, NoEnv included, and the writers a Redirect names, or this process's own without one. |
| `TestAttachedReturnsTheSessionStatus` | A clean session is nil, a non-zero one is an exitcode.Exited error that carries the status (so the CLI can pass it through with ChildExit, and not otherwise), and an Attach error -- the session never ran -- is returned as it is. |
| `TestTerminalIsThisProcessesOwn` | The options of an interactive session keep input open, ask for a pseudo-terminal and hand the child this process's three files. |
| `TestWrappersNameTheRunnerTheyNarrow` | A client of the shared module reads an Echo through NoEnv and Redirect, so an answer asked of a previewing runner is ErrUnanswered and not an empty answer; both wrappers expose the runner underneath. |

### resolve_test.go

The command announcement -- the transparency half of the client-key rules. The announcement
is injected (`Announce`) rather than written to a package variable, so what a run prints is
decided by the CLI, in one place.

| Test | What it covers |
| --- | --- |
| `TestExecVerboseAnnouncesEveryCommand` | Under `--verbose`, the runner's announcer writes `:: exec: <absolute resolved path> <args>`, the arguments quoted by the shared `runner.Quote`, once per call -- on *every* call, since a trail with one entry per binary would not answer "what did this run issue?". Driven through the announcer, since the shared runner's own tests pin that it is called with the resolved path before each command |
| `TestExecIsSilentWithoutVerbose` | The default runner announces nothing, and neither does a bare `runner.Exec{}`: nil `Announce` is the quiet default rather than a hole that falls back to stderr. The CLI names the binaries once in its preamble instead, which is what stopped the same resolved path landing between report lines on every command |
| `TestChildEnvNamesAreNotSystemVariables` | The variable names this tool passes to a child are never `PATH`, `LD_PRELOAD` or their relatives, and their values stay masked by `runner.MaskEnv`. The upstream half is container's `TestComposeSecretEnvNamesCannotBeSystemVars` |

---

## internal/render

Manifest and unit-file rendering through the shared module's renderers (`compose.File`,
`quadlet.Unit`, `kubernetes.Custom`), guarded by committed goldens, plus the ownership
identity and the server certificate's delivery on both engines. `render.go` carries the
renderers' entry points, `container.go` builds the compose and quadlet description,
`brokercr.go` the broker resource and `owner.go` the identity and the printed problem list.
77 tests across 5 files.

### render_test.go

| Test | What it covers |
| --- | --- |
| `TestGolden` | Fifteen renderings from the sample env match their goldens: the k8s broker CR (the sample omits `kubernetes.ports`, `timezone` and both security blocks, so this covers the omitted branches, the CR carrying no `ports:` under `service:` among them), the same CR with an explicit port list (a container port differing from the service port, and an explicit protocol), the same CR with timezone and both security blocks set, the podman quadlet for a messaging node (carrying the tier's cpuset), the same unit for the MONITOR role (one cpu and 2g instead of the tier, and the host-networking opt-in where the primary publishes a port list, everything else identical -- the first monitor-role container golden), and the same unit rootful (`podman.rootful: true`: `User=1000001`, `WantedBy=multi-user.target`, the cpuset and every cap unchanged; the sample leaves the key unset, so every other podman golden is rootless, the default), docker compose in HA and standalone (standalone drops the redundancy block and its PSK secret reference), container env pairs for HA (no `timezone`, so no TZ pair) and standalone (`timezone` set, so the TZ pair is present), the quadlet and compose forms of the opt-in health check, the CR with an explicit pullPolicy plus podAnnotations/podLabels, the CR with node and pod affinity alongside the legacy anti-affinity term, and the CR with loadBalancer annotations, node labels and tolerations (values carrying a colon and a URL, which survive only because both halves are quoted). The sample sets no `network`, so the container goldens render the default -- bridge, nothing published -- except the two primaries, which publish `goldenBridgePorts` (SEMP, SMF and the redundancy ports, with a range, an address-bound entry and a `/tcp` suffix among them, passed through as written), and the docker standalone and podman monitor goldens, which carry the host-networking opt-in. The two secret-script goldens went with `render.SecretScript`: no container artifact carries a secret value any more |
| `TestUnsetPortsLeaveTheServicePortsToTheOperator` | With `kubernetes.ports` unset the CR carries no `ports:` key at all -- not an empty one, which is a null -- while `service:`/`type: LoadBalancer` stays, since the CRD's port default fires only inside it; a list that is set renders whole |
| `TestArtifactsCarryNoSecrets` | The externalization guard: with distinctive values in `semp.adminPass`, `redundancy.psk` and an additional user's password, no deployment artifact on any platform (broker CR, quadlet, compose file) contains any of them -- each references the secret by name and `broker deploy` supplies the value |
| `TestContainerSecretsRedundancy` | HA lists the admin password and PSK in a fixed order, with the fixture's server certificate last, the expected broker settings, `FilePathKey`/`MountPath` derive the file form both engines use (the mount is named after the setting, not the host-side secret), and standalone drops the PSK (no mate link). An encrypted server-certificate key adds one more secret reaching the broker as `tls_servercertificate_passphrasefilepath`, and only when the passphrase is actually set |
| `TestContainerSecretsNameAnUnresolvedPassphrase` | `tls.certPassphraseEnv` alone, its value empty as a light load leaves it, still lists the passphrase secret by name with no value, so remove deletes it; with neither key there is none |
| `TestContainerSecretNamesAreHostScoped` | The de-confliction: the host-side name is `<docker.name>-<suffix>` (or `<podman.name>`) (the default name keeps the historical `solace-admin-password`), the in-container target and path never carry that prefix, and `EnvVar` maps `.`/`-` to `_` and prefixes a leading digit so the name stays exportable. Podman's certificate secret, which holds the private key, follows the same scheme: one name on every render of one file, and distinct names for two container names on one host |
| `TestAdditionalUsersReachBothHalves` | An extra user's password becomes a per-host secret named after it (`ConfigKey` naming the env-file key), while its access level and `*filepath` pointer ride the env pairs and the password does not |
| `TestQuadletHealthCmdEscapesPercent` | systemd expands %-specifiers in every unit assignment, so a percent-encoded character in a probe URL (`%` is not a shell character, so it passes the module's quadlet rule) is doubled or the line is dropped and the health check silently disabled; compose keeps the percent literal since it has no specifier expansion |
| `TestQuadletHealthCmdRefusesAShellToken` | A podman probe token holding whitespace or a shell character (`&`, `?`) is refused at load naming `podman.healthCheck`, and the quadlet render stops too, because the unit carries the probe as one command line podman may give to a shell; docker takes the list as it is |
| `TestSecretPreflight` | The precondition `broker deploy` and `broker generate` share: an empty secret value is refused up front, naming the field. Standalone needs no PSK, so an empty one is fine there |
| `TestServicePortsRenderAsTheCRWritesThem` | `kubernetes.service.ports` entries reach the CR as `containerPort` (the `targetPort`, or `port` when it is 0), `servicePort` (the `port`) and `protocol` (TCP when empty) |
| `TestServiceTypeDefaultsToLoadBalancer` | An empty `kubernetes.service.type` renders `LoadBalancer`; `NodePort` and `ClusterIP` are emitted as stated |
| `TestServiceAnnotationsAreSortedAndQuotedAfterTheMetalLBKeys` | The MetalLB keys come first, then the `kubernetes.service.annotations` map sorted by key with both halves quoted; with neither, no `annotations` key is written |
| `TestSecurityIdsWrittenAsDefaultAreOmitted` | An id written as the word `default` asks for none (the cluster assigns the ids, as OpenShift does), so it never reaches the CR and a block whose ids are `default` is not opened; a pair with one id stated and the other `default` also writes no block, since the module refuses a half pair; a pair of stated ids is written as stated |
| `TestEmptyNetworkModeRendersTheDefaultNetwork` | An empty `network.mode` -- not defaulted -- is the sink's own default network, the project network on compose and `private` on the quadlet unit, and never host |
| `TestParseToleration` | Toleration Equal (`key=value:effect`) and Exists (`key:effect`) forms |
| `TestScalingReachesContainersAsEnv` | Every scaling knob reaches docker and podman as a container environment variable, carrying the env file's values, including an explicit `0`, which is a real setting rather than an absent one. `max-dmr-links` -- the CR's hyphenated spelling -- must never appear there; the container gets `max_dmr_links` instead, since a systemd `Environment=` name cannot carry a hyphen |
| `TestScalingReachesK8sAsSpecOnly` | The other half of the delivery split: on k8s the same settings are CR fields under `spec.systemScaling` and never pod environment variables. `max-dmr-links` is the one setting whose CR spelling differs from what reaches the container (`max_dmr_links`); the retired camelCase `maxSpoolUsage:` must no longer appear now that the CR uses the same `messagespool_maxspoolusage` name the containers always have |
| `TestScalingTierReachesEveryArtifact` | One tier value decides the caps in all three artifacts: the broker CR's `messagingNodeCpu`/`messagingNodeMemory`, compose's `cpuset:`/`mem_limit:`, and the quadlet's `PodmanArgs=--cpuset-cpus=`/`PodmanArgs=--memory=`. It uses 100000, which is no platform's default, so the value is proven read rather than hardcoded -- the goldens only ever show the default tier. Both tier-derived container fields are cleared before the second `ApplyDefaults`, since `setDefault` would otherwise keep the tier-1000 values and the failure would read like a renderer bug. The podman half is rootless, the sample's default, but only incidentally: a rootful unit carries the same cpuset (`TestRootlessQuadletCarriesTheSameCaps`) |
| `TestContainerOverridesReachArtifact` | Both container overrides survive to the artifact: `docker.resources.memory` and `docker.resources.cpuset` each reach compose. The remaining asymmetry is on Kubernetes, where the CPU is a tier-fixed count with no key under any spelling |
| `TestComposeQuotesTheCpuset` | A rule no golden can cover: compose types `cpuset` as a string and rejects a bare `cpuset: 0`, while every tier value (`0-N`) parses as a string anyway -- so only a single-cpu override reaches it |
| `TestRootlessQuadletCarriesTheSameCaps` | One fixture rendered twice with only `podman.rootful` flipped. Rootless used to omit the cpuset, since its controller is not delegated to a user slice by default -- but the `user@<uid>.service.d` drop-in this tool requires for the rlimits now sets `Delegate=cpu cpuset io memory pids`, and `checkLimits` refuses a host without it, so both units carry the same caps. Only the run user and the install target differ, and both directions are asserted: rootless `User=1000` and `default.target`, rootful `User=1000001` and `multi-user.target`. The sample is rootless, so `loadRootful` sets the flag and clears the fields it derives |
| `TestMonitorIsSizedForQuorumNotForTheTier` | The monitor arbitrates quorum, carries no spool and routes no traffic, so it takes a fixed 1 cpu and 2g instead of the tier. One fixture rendered at both roles, so the difference is attributable to the role alone; the lines that must NOT differ are asserted too -- shm and the ulimits are broker requirements, not sizing -- and so is the compose half |
| `TestMonitorCPUSetOverrideReachesArtifact` | Which cpu the monitor runs on is the operator's, the same split `<docker|podman>.resources.cpuset` has (here `podman.resources.monitorCpuset`): the count is what stays fixed |
| `TestQuadletAsksTheServiceAndTheContainerForTheSameLimits` | The two-layer mechanism: `Ulimit=` is what podman asks for the container, `Limit*=` in `[Service]` is what systemd gives the podman process, and a rootless podman cannot exceed the second. Two numbers that disagreed would be a unit asking for what it cannot have |
| `TestCoreLimitReachesBothArtifacts` | `ulimits.core` is the one limit the operator may lower: `0` and a byte count reach compose's `core:` and the quadlet's `Ulimit=core=` and `LimitCORE=` as written, while `-1` -- and an empty value, what a Config built in code carries -- renders `-1` for the engines and `infinity` for systemd |
| `TestCustomVolumeMountRendersTheCRArray` | The translation at the boundary: the env file keys on this tool's lowercase role word, the CRD constrains `customVolumeMount[].name` to a capitalised enum, and the order is fixed rather than map order -- a Go map iterates randomly, and this renders into a CR that is diffed and re-applied, so an unstable order would look like a change on every deploy |
| `TestNoCustomVolumeMountEmitsNothing` | The block is absent, not empty: an empty array is a different statement from an unset field, and the operator reads them differently |
| `TestExtraEnvVarsSecretFollowsTheUsers` | The CR half of `semp.additionalUsers`. The field names a Secret, so emitting it with no users would point the operator at an object that does not exist and fail the pod on a mount the deployment never needed -- the same rule `preSharedAuthKeySecret` follows. Also pins that no password reaches the CR |
| `TestPreSharedAuthKeySecretFollowsTheKey` | The Kubernetes half of the PSK asymmetry. The field names a Secret, not a value, so emitting it unconditionally would point the operator at a Secret carrying no `preshared_auth_key` entry -- breaking a deployment the operator would otherwise have keyed itself. Absent means "generate your own", and `pskEnv` counts as a configured key |
| `TestImagePullSecretBlockFollowsTheStates` | Pins the CR's own half of the three states `config.Config.ImagePullSecretName` documents: the renderer asks only "is there a name to reference" -- it never re-derives `ManagesImagePullSecret` itself. Covers all three: credentials present with no name configured renders the DERIVED default; a configured name with NO credentials behind it (the operator's own bring-your-own Secret) still gets referenced, since refusing would break a legitimate pre-created pull secret this tool does not own; neither configured omits the block entirely, the same "absent, not empty" rule `preSharedAuthKeySecret` and `extraEnvVarsSecret` follow. The existing name is `kubernetes.secrets.imagePull.existing` |
| `TestTLSBlockFollowsTheStates` | The CR's half of `TLSServerSecretName`, the three states again: files with no name reference the DERIVED `<kubernetes.name>-tls`, a name with no files references the Secret as-is, and neither writes no `tls` block at all rather than one the CRD would complete with its `example-tls-secret` default |
| `TestMonitoringCredentialsSecretFollowsThePassword` | The admin Secret carries `username_monitor_password` only with `semp.monitorPass`, and the operator checks that a named Secret exists but never its keys -- so `spec.monitoringCredentialsSecret` is written only with a monitor password, and omitted without one so the operator generates the credential. `adminCredentialsSecret` is unaffected |
| `TestAdminCredentialsSecretFollowsTheStates` | The CR's half of `AdminSecretName`: a password with no name puts the derived `<kubernetes.name>-admin` on the admin, monitor and pre-shared-key fields; a name with no password references it and writes neither the monitor nor the key field, even for a Config built in code that carries them, since only a Secret this tool builds carries those entries; neither writes no admin field at all, so the operator generates its own |
| `TestSecretTargetsAreAbsolutePaths` | The guard for the silent half of the secrets-directory move. Both engines resolve a BARE `target=`/`target:` under their own `/run/secrets`, so if `Target` ever went back to returning just the setting name the file would be created, the container would start, and the broker would look under `secretMount` and find nothing -- with no error from the engine, the tool, or the broker's own startup. Every credential sits under `secretMount`; the certificate, a secret on podman too now, is held to `certMount` instead -- and the writers are held to the same rule: every compose file and quadlet unit from `containerArtifacts` goes through `artifacttest.AssertSecretTargets`, which refuses a short-syntax or relative target in any shape |
| `TestSecretsAndCertDoNotNest` | No secret's file can collide with the server certificate's mount, which is the hazard the old layout carried: the cert lived INSIDE the secrets directory, so a setting named `tls.crt` would have been the same path. They are separate trees now, and this asserts it rather than trusting it, skipping the certificate secret itself |
| `TestComposeProjectIsDeclaredNotDerived` | With no top-level `name:`, compose takes the project name from the basename of the directory holding the file -- so it changes when the artifact is generated elsewhere or the directory is renamed, and the previous project's containers, network and volumes become orphans `down` no longer finds. The file declares `docker.projectName` (`solace-event-brokers` unless the env file names another), the same for every container name on the host, so it no longer follows `docker.name` |
| `TestUnresolvedTierOmitsLimits` | The renderers' fail-safe branch, in two halves. A `Config` built in code -- what the executors are handed -- carries no tier, so the TIER-DERIVED caps must be omitted rather than emitted empty, which the engines and the CRD would reject; and the HARDCODED limits (`shm_size`/`ShmSize=`, the nofile pair, the `[Service]` limits) are not tier-derived and must still be there |
| `TestArtifactsStateTheirPrivilegePosture` | Rules 1 and 2 of [container-security.md](container-security.md), emitted rather than inherited (rule 7), over every rendered shape -- primary, backup, monitor, standalone, the opt-in health check, bridge networking with ports and the host-networking opt-in on both engines, plus the rootful unit (every other shape renders the sample's rootless default), from the shared `containerArtifacts` helper. The checks are the shared module's, `artifacttest.AssertComposePosture` and `artifacttest.AssertQuadletPosture`. Each compose file carries `compose.Posture` exactly once at service indent (`privileged: false`, `cap_drop:` listing `ALL`, `security_opt:` naming `no-new-privileges=true`) and never the deprecated `:` spelling dockerd warns about on every create. Each quadlet carries each `quadlet.Posture` line (`NoNewPrivileges=true`, `DropCapability=all`) exactly once, and the check is POSITIONAL: each line must sit inside `[Container]` -- `[Service]` has a same-named `NoNewPrivileges=` that would bind the podman process instead of the container and break rootless podman's setuid id-mapping helpers, and `DropCapability=` means nothing outside `[Container]` -- so a unit carrying one in the wrong section would pass a plain `Contains` |
| `TestArtifactsCarryNoWideningTokens` | The negative half of rule 7, and the half that survives a refactor: none of rule 1's widening tokens -- `artifacttest.Widening()`, the shared module's union list, which the document's audit greps follow -- appears in any rendered compose file or quadlet unit, across the same shapes (`artifacttest.AssertAbsent`, which drops spaces, tabs and quotes before matching and matches inside a longer word), so a `PodmanArgs=--privileged` added for one role or a key only bridge mode writes still fails. Every shape the helper renders was checked for an accidental match and has none. Host networking is not in the list, being the one permitted widening (`TestHostNetworkingIsOptIn`). It first refuses to run on fewer shapes than expected, since an empty render list would make every assertion pass |
| `TestHostNetworkingIsOptIn` | Host networking is rule 1's one permitted widening, and only on request: every `containerArtifacts` shape that does not set `network.mode` states the sink's default network (the project network on compose, `private` on quadlet), the shape that sets host states host and the one that sets bridge states bridge, and each artifact states exactly one network (`artifacttest.AssertNetwork`). It is the rule a changed default would break without failing a golden that happened to pin host |
| `TestBridgePublishesOnlyTheListedPorts` | `network.ports` is passed through, never defaulted: bridge with no list writes no `PublishPort=` line and no bare `ports:` key (which compose would read as a null), and a listed range and an address-bound entry with a protocol reach both artifacts exactly as written, in order |
| `TestBridgePublishesABarePortOnBothSides` | Bare entries (`8080`, `8300-8302`, `55555/udp`) and `[::1]:1943:1943/tcp` are written with both sides on compose and quadlet, protocol kept and IPv6 in brackets |
| `TestReadOnlyRootFilesystemIsNeverRendered` | A read-only root is not supported (container-security.md, rule 6), and `kubernetes.containerSecurity.readOnlyRootFilesystem` is an unknown key (the config tests refuse it): the CR's `brokerContainerSecurity` block carries the ids only -- the pair as stated, or the operator's own pair when none is stated -- and no compose file or quadlet unit asks for a read-only root, as `read_only:`, `ReadOnly=` or `--read-only` |
| `TestQuadletKeysAreWithinTheFloor` | Quadlet refuses a unit carrying a key it does not know, so every `[Container]` key is a version floor -- the way `Memory=` (podman 5.5) broke 4.7-5.4 hosts before the memory cap moved to `PodmanArgs=--memory=`. Every key emitted across the shapes that add keys (health check, bridge ports, host networking, TLS, HA, rootful, the monitor) goes through `artifacttest.AssertQuadletKeys` against the release table at or below the documented floor; a key missing from the table fails too. `AddHost=` (podman 5.3) is above that floor and is written only for `extraHosts`, which `TestExtraHostsReachBothEngines` pins |
| `TestBrokerCRQuotesTheImageReference` | A tag such as `10.10` is legal and, bare, a YAML float kubectl would send as 10.1. The CR is parsed back and `spec.image.tag` and the registry-prefixed `spec.image.repository` must both come out as the exact strings configured |
| `TestBrokerCRStatesRedundancyEitherWay` | `spec.redundancy` is written on every CR as a bare YAML boolean, so a standalone broker says `false` rather than leaving the operator to default it, and an HA one `true`. The sample is HA, so this is the only rendering of a standalone CR |

### container_test.go

The container artifacts through the shared module's `compose.File` and `quadlet.Unit`: what each
key of the env file becomes, the ownership labels, the teardown file and the module's refusals
as one list.

| Test | What it covers |
| --- | --- |
| `TestEveryNetworkWordIsWritten` | `network.mode` is written as the word the env file states on both engines -- the sink's own words (compose: `bridge`, `host`, `none`; quadlet: `private`, `bridge`, `pasta`, `slirp4netns`, `host`, `none`) -- and each artifact states exactly one network; an empty mode is the project network on compose and `private` on quadlet |
| `TestHostAndNoneRefusePorts` | A ports list beside a `host` or `none` network, which publish no port, stops the compose and quadlet render with the module's problem naming `<platform>.network.ports`, so no artifact quietly drops the ports |
| `TestExtraHostsReachBothEngines` | The top-level `extraHosts` list is `extra_hosts` on docker and `AddHost=` on podman, one entry per host name, and a unit without the list carries no `AddHost=`, so it loads on the podman 4.7 floor |
| `TestRestartAndPullPolicyTakeEffect` | `docker.restart` and `podman.restart`, and `imagePullPolicy` on both, are written as the env file states them, and an unset file gets the defaults (`always`, `missing`) |
| `TestContainerArtifactsCarryOwnership` | The module's five ownership labels lead every compose file and quadlet unit, with the container name as the instance, and the deploy digest label is the last label on both sinks |
| `TestComposeTeardownNamesOnlyTheProjectAndTheService` | A docker remove needs the project and the one service by name and nothing else: the teardown file declares no secret, no volume and no network, and is built from `docker.projectName` and `docker.name` alone |
| `TestComposeTeardownRefusesWhatItCannotName` | A project or container name compose would refuse is reported, and nothing is written |
| `TestRenderersReturnTheModulesProblemsAsOneList` | A container name the module refuses stops the compose file and the quadlet unit with the module's problems, one line each, and no partial artifact comes back |
| `TestContainerSpecNamesTheKeyOfABadPort` | A port the module's grammar refuses (only a Config built in code gets there) is reported under the env-file key of its place in the list, beside the file's other problems |
| `TestUnstatedRunAsIsLeftToTheImage` | `runAs: default` asks for the image's own user, so no user is written on compose, and a stated one is written as stated |
| `TestACoreLimitTheModuleCannotReadIsReported` | A `ulimits.core` that is not a limit is reported under `<platform>.ulimits.core` by both renderers, and nothing is rendered |
| `TestARefusedNodeStopsTheRender` | A host name the module's render refuses, though the shared keys pass its check, comes back as the module's problems from both renderers |

### brokercr_test.go

The broker custom resource through `kubernetes.Custom`: the security ids, the spread term, the
ownership labels and annotations, and the name-only form a remove uses.

| Test | What it covers |
| --- | --- |
| `TestUnsetSecurityIdsAreFilled` | An env file that states no id gets the operator's own pair, `1000001` and `1000002`, in both blocks, so the artifact states what the pods run as; the word `default` on a pair writes no block (`TestSecurityIdsWrittenAsDefaultAreOmitted`) |
| `TestSpreadSetsTheBuiltInAntiAffinityTerm` | `kubernetes.placement.spread` `none` writes no term, `preferred` (the default) a preferred term with the weight, and `required` a required term with none; both name the broker label and the namespaces the file holds |
| `TestSpreadNoneKeepsTheConfiguredTerms` | With spread `none` the env file's own pod anti-affinity terms are the only ones written, and the `nodeAssignment` block still appears for them |
| `TestBrokerCRCarriesOwnership` | The CR carries the module's ownership labels with `kubernetes.name` as the instance, the lib annotation, and the tool's version annotation when the command line stamped one; the version is left out when none was |
| `TestBrokerRefsNamesTheResourceAlone` | A delete is the resource by kind, name and namespace, with none of the keys of its spec |
| `TestBrokerCRReturnsTheModulesProblems` | A resource name the module refuses stops the render with the problems as one list, and nothing is written |
| `TestSecurityIdNodeIsANumberWhenItCanBe` | An id that is a plain number is written as one; anything else (only a Config built in code gets here) is written as text for the cluster to refuse, never dropped |
| `TestBrokerCRDefaults` | An unset pull policy is `IfNotPresent`, a node selector entry with no colon is a key with an empty value, and a role with nothing to say is written as its name alone |

### owner_test.go

The identity every artifact carries and the way the module's refusals are printed.

| Test | What it covers |
| --- | --- |
| `TestOwnerIsTheToolsIdentity` | The five ownership values every artifact carries, and the tool's version cleaned to the label grammar the annotation needs |
| `TestProblemsPrintsOneLinePerProblem` | The module's joined errors become one header naming the artifact and the count, then one indented line each; nil stays nil, a single error is "1 problem", and the cause chain stays reachable for `errors.As` |

### servercert_test.go

The server certificate is delivered differently by each engine and named differently by
the broker, and every one of those differences fails silently when it is wrong -- an
unknown environment key is not an error, and a missing bind-mount source becomes an empty
directory. These pin each one by name rather than leaving it to a golden, which `-update`
would bless away.

| Test | What it covers |
| --- | --- |
| `TestServerCertFilePathKeyKeepsItsUnderscore` | A spelling neither engine nor broker would complain about getting wrong. Every credential setting appends a BARE `filepath`; the server certificate's carries an underscore, so deriving it from the generic suffix would produce a setting the broker does not read -- and nothing errors on an unknown environment key, so TLS would simply be off with nothing pointing at the cause |
| `TestServerCertIsASecretOnBothEngines` | On docker AND podman the certificate is exactly one file-backed secret, named `<docker.name>-tls-servercertificate` (or `<podman.name>`), appended last, mounted at `certMount`, pointing `certFilePathKey` at it, with no value (render reads no file) and sources `{certKey, cert}` in that order, followed by each `tls.cas` file when a chain is configured -- and absent when no certificate is configured. Podman used to get a `0600` host file the default non-root broker could not read |
| `TestServerCertificateReachesTheContainerOnBothEngines` | The named regression test for a property that previously had only goldens behind it -- a golden break is routinely answered with `-update`, which would silently bless the certificate disappearing from an artifact altogether. Compose defines and mounts the secret; the quadlet carries `Secret=<name>-tls-servercertificate,type=mount,target=/mnt/certs/server/tls.pem` and names no host file -- not the operator's certificate or key, not the legacy bundle path, and no `Volume=` at the mount; both point the broker there; neither mentions the mount with no certificate configured |
| `TestComposeLabelsTheDeployDigest` | Docker's change detection: the compose file carries one container label, `solace-util.deploy-sha256: "${SOLACE_DEPLOY_SHA256:-}"`, with or without a certificate (a rotated password is as much a change), unescaped so compose fills it from the child's environment, with an empty default so a hand-run compose and `down` need not set it, and never carrying a digest, so the file stays byte-identical across a rotation. The per-certificate label is gone from compose |
| `TestDeployDigestEnvVarIsFixedAndDistinct` | `render.DeployDigestEnvVar` is not a name the child's loader reads (`PATH`, `LD_PRELOAD`, ...), and no secret's `EnvVar` can fold to it whatever the container is called, since every secret keeps its own fixed suffix |
| `TestFileBackedSecretIsExemptFromSecretPreflight` | A message that would otherwise be a lie: `SecretPreflight` blames an empty value with "set it in the env file", which for the certificate is wrong -- `tls.cert` IS set, the bytes just live on the host. Readability is enforced where the files are read instead |
| `TestComposeEscapesTheDollarSign` | A value compose would otherwise consume before the container saw it. Compose interpolates `$VAR` and `${VAR}` across the whole document from its own environment and turns `$$` back into one `$`. The case that makes this necessary rather than defensive is the health-check command -- a shell command the ENGINE runs inside the broker, where `$(...)` and `$VAR` are legitimate and the config gate permits them on purpose. The render half builds its `Config` in code, so a timezone the load now refuses (`Etc/GMT$0`) still exercises the writer's escaping as a backstop; the escaping function itself is the shared module's (`compose.Escape`, its `TestEscape`) |
| `TestComposeQuotesIdentifierScalars` | A YAML 1.1 misread the name grammar cannot prevent: `yes`, `no`, `on`, `off`, `true`, `false`, `0123` and `1.5` are all legal container names to both engines, but bare in a compose document they read as a boolean or a number -- so the service key, `container_name` and hostname stop being the string the operator wrote |

---

## internal/tools/vulnjudge

The dev-only judge the `scan` task pipes govulncheck JSON through. 11 tests.

### main_test.go

| Test | What it covers |
| --- | --- |
| `TestJudge` | The core policy: a called vulnerability with a fix exits 1, one with no released fix warns and exits 0, and uncalled findings are ignored |
| `TestJudgeModuleFixHint` | A fixable module vulnerability advises `go get <module>@<version>` rather than a toolchain bump |
| `TestJudgeNoFindings` | A clean scan exits 0 with the no-vulnerabilities message |
| `TestJudgeTolerantOfBOM` | A UTF-8 BOM (what PowerShell's encoders emit) does not break decoding |
| `TestJudgeMalformedInput` | Truncated or non-JSON input exits 2 with a malformed-JSON message rather than reporting success |
| `TestJudgeEmptyTrace` | a finding with zero trace frames is folded into the 'uncalled' bucket instead of panicking on Trace[0] a few lines later |
| `TestJudgeSortsFixableByID` | report ordering across two fixable vulns given out of ID order is deterministic (map iteration order can't leak through) and also reaches plural()'s multi-count branch ("2 vulnerabilities") |
| `TestJudgeUnknownModule` | a called finding whose trace carries a function but no module still prints an actionable placeholder instead of a blank field |
| `TestRunUsageError` | run prints the usage message to errOut (never out) and returns code 2 for any argument count other than exactly one |
| `TestRunUnreadableFile` | an unreadable path returns code 2 and names the file in the errOut message rather than handing a zero-value byte slice to judge |
| `TestRunHappyPath` | run wires judge's report to out and judge's exit code to its return value -- the run/judge integration, not just judge in isolation |

---

## internal/examples

The embedded env-file templates `solace-util examples` prints, and the generator for
`env/sample.yaml`. The package itself is stdlib-only; the test is what imports
`internal/config`, because the invariant worth pinning is not "the bytes are there" but
"the bytes still load".

Each case writes the template to a temp file and drives the real loader, since
`config.DetectPlatforms` reads the RAW file -- a decoded `Config` cannot say which
sections were present.

### examples_test.go

| Test | What it covers |
| --- | --- |
| `TestSampleYAMLMatchesTheFullExample` | The drift gate between the template the binary prints and the copy committed at `env/sample.yaml`: byte-identical, or `test` fails naming the first differing line. Also the generator -- `-update` rewrites the sample from `assets/full.yaml`, which is why `regen` runs this package before `internal/render` and `internal/k8s` |
| `TestEveryExampleLoads` | Every template, under every platform it declares, survives `config.Load` -- so a schema change that invalidates a shipped example fails here instead of at a user's first deploy |
| `TestStartersDeclareExactlyOnePlatform` | What makes a starter usable with no flags: one declared section, so `resolvePlatform` picks it silently and the written file needs no `--platform` |
| `TestFullDeclaresEveryPlatform` | The other half of that contract -- the schema example populates all three sections so every key has one place to look it up, which is exactly why it is the one example that has to be told which platform to use |
| `TestExamplesCarryNoRealSecret` | The S3 check on shipped text: every template's `semp.adminPass` is a CHANGE-ME placeholder, so an unedited copy is refused by the broker rather than deployed with a password that is public in this repo |
| `TestGetRejectsAnUnknownName` | The error boundary: a typo is answered with every name it could have meant, and a platform abbreviation is NOT accepted here -- expanding it is the CLI layer's job, at the point it reads its own input |
| `TestEveryNameResolves` | The declared table against the embedded files: a name added without its asset, or with a path the `//go:embed` pattern misses, fails here rather than panicking in front of a user. Also that every entry has a description for the listing |
| `TestListNamesEveryExample` | The error and help phrasing comes from the table, never from a list typed beside it -- the rule the shared `abbrev` package's `Set.List` follows |
| `TestExamplesAreBlockStyle` | No asset uses a flow-style `[` or `{` outside a comment, except an empty map `key: {}`, and every list's dash sits at its parent key's indent (trailing comments are stripped first, so a `[ip:]` in a comment passes) |
| `TestExamplesUseTheCurrentKeys` | Every asset decodes under `config.DecodeStrict`, so an asset still carrying a retired or moved key fails here |

---

## Fixtures and doubles

There is no shared `testutil` package by design -- each package keeps its own small doubles
next to the tests that use them. Reuse the one in your package rather than hand-rolling a
new fake.

### Shared env fixtures

- **`env/sample.yaml`** is the one fixture for goldens and CLI end-to-end runs. It is a valid
  config for all three platforms, so `internal/render`, `internal/k8s`, and `internal/cli`
  all load it (as `../../env/sample.yaml`) instead of maintaining separate fixtures. It is HA
  with TLS configured. It is also **generated** -- from
  `internal/examples/assets/full.yaml`, the template a bare `solace-util examples` prints --
  so a fixture change is an edit to that asset followed by `regen`, never an edit here.
- Tests needing a clean single-broker pass write their own minimal env to a temp file:
  `writeStandaloneEnv` (k8s-shaped) and `writeCtrStandaloneEnv` (container-shaped, needs a
  `redundancy:` block) in `internal/cli/cli_test.go`. `writeCLIScript` puts a script in the
  `cli` folder beside such an env file -- where Load rebases the default `broker.cliScriptsDir`
  -- since the script commands read from nowhere else and the repo's `env/` has no `cli/`. `writeRuntimeEnv`
  (`internal/cli/cliprogram_test.go`) is the same idea parameterized by the cluster program
  (`kubernetes.cli`), for driving one hostile or wrapped program through the whole CLI.
- **`opNsRead`**, **`opNsList`** and **`opNsItem`** (`internal/cli/cli_test.go`) answer the two
  calls `nsgate.Read` makes (`api-resources`, then the templated `get`) for the namespace gate's
  tests, over `opFake`; **`nsList`** and **`nsItem`** (`internal/k8s/namespace_test.go`) build
  the same listing for the Cluster's tests, over a `runnertest.Fake`.
- **`guardConfig`** (`internal/config/clients_test.go`) is a config that validates cleanly
  on every platform with only the client keys left to vary, so a `Validate` failure in the
  client-key tests can only have come from those keys.
- **`internal/convert/testdata/legacy-k8s.env`** is the legacy-format fixture, with
  `legacy-k8s.yaml.golden` as its expected output. It deliberately does not point at
  `bash/env/sample`: the whole `bash/` tree is gitignored, so that path is absent on a fresh
  checkout and CI could never run the test. The container flavour uses an inline fixture
  (`ctrEnv`) in the same file, and `k8sEnv` is an inline minimal-but-complete k8s source
  for tests that need a conversion free of "incomplete" warnings.

### Per-package doubles

| Package | Double | Purpose |
| --- | --- | --- |
| internal/broker | `fakeTransport` (broker_test.go) | Records every upload/run/output and answers via a `responder` func |
| internal/broker | `newTestOps` (broker_test.go) | Builds an `Ops` with a buffer sink and zero poll interval so nothing sleeps |
| internal/broker | `runErrTransport` (coverage_test.go) | Embeds `fakeTransport` but fails `Run`, reaching the best-effort cleanup branches |
| internal/broker | `uploadErrTransport`, `downloadErrTransport`, `runErrMatchTransport` (coverage_test.go) | The same embed-and-override shape for the transport methods `fakeTransport` always succeeds at: failing `Upload`/`UploadFile`, failing `Download` (optionally only for one remote path, so a bundle fetch can fail while the archive succeeds), and failing `Run` only when an argv predicate matches (isolating a best-effort cleanup failure from an earlier fail-loud one). Each still records the call |
| internal/broker | `removed` (broker_test.go) | Whether an uploaded script was deleted afterwards -- `removeCLI` issues `rm -f` through `Run`, so removals land in `runs`, not `outputs`. Matters for any script whose body carries a secret |
| internal/broker | `seqTransport`, `newLocalOps`, `rd`, `sempOK`, `isCurl`, `curlCalls` (verify_local_test.go) | Scripts a sequence of `show redundancy` readings for the primary-driven HA ops; the responder's curl branch answers the mate SEMP channel with the canned `sempOK` reply, and `curlCalls` extracts the recorded SEMP execs for URL/stdin assertions. `localCfg` carries the mate IPs and admin creds the channel needs |
| internal/broker | `serverCert` (semp_test.go) | The `config.TLS{Cert, CertKey}` pair that makes `sempPort`/`BackupSEMPPreflight`/`BackupRevertActivity` prefer the mate's TLS listener; every TLS-expecting case sets it explicitly since a plaintext broker is what every other test already covers |
| internal/broker | `assertNoPasswordInArgv` (semp_test.go) | The shared S3 boundary check reused by every mate-SEMP test (plaintext and TLS alike): no argv token may carry the admin password or the RPC body |
| internal/k8s | `replies`, `fakeFrom`, `defaultScript`, `afterPreflight`, `afterPreflights`, `probedNamespace`, `viaRun`/`viaRunInput`/`viaOutput`/`viaOutputInput`/`viaAttach`, `shapeOf` (transport_test.go) | The scripts of the tests' `*runnertest.Fake`. `replies` describes what the Fake answers and `fakeFrom(replies{...})` builds it: `outQueue` and `runErrQueue` script multi-step ops, plus `outErrQueue` (per-captured-read errors, so one read in an op can fail while an earlier one succeeds) and `runInputErr` (fails `apply -f -` / `delete -f -`); each kind counts its own calls (`runnertest.ByKind`), and both queues fall back to the blanket `outErr`/`runErr` once drained. An unscripted `version -o json` answers `kubetest.Version`'s healthy cluster. `canI`/`canIErr` answer `Cluster.Preflight`'s `auth can-i` probe out of band (default: permitted, through `kubetest.CanI`; a refusal is a `kubetest.Probe`) so it never consumes a queued read written for a different call, `canIByVerb` answers one verb's probes differently (`escalate` refused while `create` is permitted), and `canIByResource` one resource's, named probes included (`namespaces` refused while every namespaced probe is permitted), winning over `canIByVerb`; an answer `kubetest` does not give (another text, an error from kubectl) is returned as it is. `defaultScript` chains `kubetest.CanI` and `kubetest.Version` for the stages that script with `runnertest.SeqThen`. The `via*` predicates are one line each over `Call.Captured`, `Call.Streamed`, `Call.Attach` and `Call.Stdin`, and `shapeOf` reads a call as `Call.Kind` plus argv and stdin; the program and arguments are `Call.Name` and `Call.Args`, and the last call `Fake.Last`; `withoutNamespaceStage` drops a deploy's namespace read and `create namespaces` probe so a sequence test counts only the calls it is about; `afterPreflight` asserts through `kubetest.AskedBy` that the probe came first and returns the calls after it, `afterPreflights` reads the leading probes with `kubetest.After`, and `probedNamespace` reads a probe's `-n` with `kubetest.AskedBy` |
| internal/k8s | `errListDenied`, `namedOperatorJSON`, `deniedRunner`, `deniedCluster` (watch_test.go) | An identity that may not list Deployments cluster-wide: `deniedRunner` fails `get deployment --all-namespaces` with `errListDenied` and answers the by-name read in the operator namespace with the given reply -- nil being what `--ignore-not-found` prints when nothing is there. `namedOperatorJSON` builds that reply in the shape production gets, the bare OBJECT `normalizeToList` must wrap, not a List. `deniedCluster` adds a minimal config and narration captured in a buffer |
| internal/k8s | `tlsCfg` (prep_test.go) | `haCfg` with a certificate pair on disk, so the TLS Secret is one this env file builds under `dev-broker-tls` |
| internal/k8s | `haCfg`, `saCfg` (names_test.go), `adminCfg` (prep_test.go), `loadK8s` (secrets_test.go) | Config builders |
| internal/k8s | `checkGolden`, `-update` flag (secrets_test.go) | Golden comparison for the whole package |
| internal/k8s | `loadFixture`, `testdata/*.json` (inspect_test.go) | Decodes a REAL object captured from a live minikube deployment (operator 1.4.2, broker 10.26.0.8755), trimmed to the fields the decoders read -- the shapes were written against these bytes rather than the schema documentation, which is what caught the broker CR's actual condition types and string-typed booleans |
| internal/k8s | `fixtures`/`fixtureFake`, `reads`, `badJSON`, `reportCluster` (statusreport_test.go) | A `*runnertest.Fake` that answers every `get ... -o json` from the same captured `testdata/` fixtures `inspect_test.go` decodes directly, optionally failing one kind (`failOn`) or answering an empty list (`missing`) to drive the report's degrade paths, and answering `auth can-i` no for the resources in `refuse` (a `kubetest.CanI` refusal; yes for every other) so a failed read can be a refusal rather than a fault; `reads` gives the captured calls back as joined argv, and `badJSON` answers every call with text that is not JSON, for the decode-failure path; `reportCluster` also fixes `Cluster.Now` 6m40s after the captured broker's creation timestamp, matching the live capture's own AGE |
| internal/k8s | `operatorDeployJSON` (operatorversion_test.go) | Builds the `kubectl get deployment --all-namespaces -o json` reply `OperatorApply`'s one operator read decodes, naming only the image field the downgrade gate reads -- scripted through `replies.outQueue` so `confirmNoDowngrade` is driven by the exact query shape production issues |
| internal/k8s | `failApplies`, `covSwapBundle` (operator_test.go) | `failApplies` is a Fake that answers like `replies{}` and fails an `apply -f -` / `delete -f -` only for the manifests a predicate picks, so a test can let the Namespace through and fail the Secret or the bundle after it (`runInputErr` fails every call alike). `covSwapBundle` replaces the embedded operator bundle for one test and restores it -- a template that does not render, a bundle with no Namespace or CRD document; it writes a package variable, so no test using it may call `t.Parallel` |
| internal/cli | `renderCommandDocs`, `-update` flag (commanddoc_test.go) | Renders `docs/commands.md` from the cobra tree; the doc is the golden |
| internal/cli | `renderAbbrevDocs`, `treeShorthands` (abbrevdoc_test.go) | Renders `docs/abbreviation.md` from the command/role/platform sets plus every single-letter flag in the tree. Shares commanddoc_test.go's `-update` flag, so one `regen` rewrites both goldens |
| internal/container | `capFake`, `capOutFor`, `capOutOver`, `capOut`, `capOutErr`, `capOutFail`, `capFail`, `failOn`, `wantCall`, the `via*` predicates (transport_test.go) | A plain `*runnertest.Fake` scripted in layers: `capFake` answers every call with nothing and success, and each `cap*` helper wraps its Script and changes only its own part -- `capOutFor`/`capOutOver`/`capOut` what a captured read says, `capOutErr`/`capOutFail` the error beside it, `capFail` the error of a streamed call or an attached session. The last layer for a part wins, as the last assignment to a field did. `failOn("info")` errors with `runnertest.Exit` (status 1) and is how a failed engine preflight is injected; `capOutFail` exists because the blanket `capOutErr` cannot single out one of two probes in the same call. A recorded call is a `runnertest.Call` read through `Calls`, `Last`, `Name`, `Args`, `Stdin` and `Env` (the `Cmd.Env` of the call, which is how the docker secret path is asserted); `wantCall` is the command a transport test expects. The kind of a call is a predicate on that call, one line each over `Call.Captured`, `Call.Streamed`, `Call.Attach`, `Stdin` and `Env`: `viaAttach` for an attached session; `viaRunEnv` (a streamed stdout with `Env`), `viaRunInput` (with `Stdin`) and `viaRun` for a streamed one; `viaOutputInput` (with `Stdin`) and `viaOutput` for a captured one. A streamed call is one whose stdout is `os.Stdout` as the call was made (`runnertest.Call.Streamed`). Captured answers are written to the stdout writer passed in; `podmanHost`, `podmanHostFrom` and `dockerHost` layer a host's probes. `unitProgram` answers systemd's reading of the unit's program with `systemdtest.UnitProgram`'s `/usr/bin/podman` unless a layer's answer already holds an `ExecStart=` line |
| internal/container | `containsStr`, `maskedKeys` (manager_test.go) | Exact-match lookup in a captured environment, and `runner.MaskEnv` for failure messages -- a test diagnostic must not print a secret either |
| internal/container | `newEchoMgr`, `newCapMgr`, `ctrCfg` (manager_test.go) | Manager over dry-run Echo, or over the capturing runner for real file writes. `ctrCfg` leaves `podman.baseDir` unset, since deploy and remove delete a file under it; the clean-up tests point it at a `t.TempDir()`. `Manager.Confirm` is the injectable restart prompt (nil declines, which is what a non-interactive run must do) and `Manager.Restart` is the `--restart` pre-approval |
| internal/container | `psRow`, `dockerHost`, `deployDigest`, `composeUp`, `composeUpArgs` (manager_test.go) | The docker redeploy fixtures: a `containercli.List`-shaped `ps` row, a runner that answers the running probe and the `container inspect` label, the digest a deploy of a config would set (so a test can make the running label equal it, or not), the captured compose `up` call, and its argv (`-f -`, no project directory of its own for a `Config` built in code) |
| internal/container | `podmanHost`, `podmanHostVersion`, `secretCreateArgs`, `secretDataArgs`, `wroteSecret` (manager_test.go) | The podman redeploy fixtures: a runner that answers `systemctl is-active`, `podman version` (5.2.0 unless chosen) and each secret's stored value for `secret inspect --showsecret`, the unlabelled `secret create` and read-back argv, and whether a secret was written |
| internal/container | `neverAsk`, `answer`, `errNoTerminal` (manager_test.go) | The `Manager.Confirm` seams: one that fails the test when asked, one that records the question and answers, and the gate's no-terminal refusal |
| internal/container | `programLinks` (manager_test.go) | The map `podmantest.Resolver` is built from for `Manager.ProgramResolver`: `podman`, `podman-link` and `/opt/other/podman` resolve to `/usr/bin/podman`, `docker` and `two words` to their own `/usr/bin` file, so nothing on the host is read. The permission bits of an artifact the manager wrote are read with `filetest.AssertMode` |
| internal/container | `certFixture`, `certCreate`, `writeLegacyBundle` (secrets_test.go) | A real key and certificate on disk plus the bundle they should produce; the captured `secret create` for a named secret; and a legacy bundle file under a fresh `podman.baseDir` |
| internal/cli | `runRoot` (cli_test.go) | Builds a fresh command tree per call; a standard stream is captured through a pipe with `capturetest.Stdout`, `Stderr` or `Both` (also in `internal/engine`) |
| internal/cli | `runRootWith` (cli_test.go) | `runRoot` with a hook to configure the `App` before `Execute` -- how the confirm-prompt branches are driven deterministically instead of depending on the test process's own stdin. `runRoot` delegates to it with a nil hook, so it is unchanged for every existing test |
| internal/cli | `ops` / `opFake` / `opFailOn` / `opFailOnCount` (cli_test.go) | A plain `*runnertest.Fake` that `opFake` scripts from an `ops` value, whose `fail` hook is targeted by argv substring (or by the Nth matching occurrence, for the repeated identical `apply`/`delete` calls in `broker deploy` and `broker remove`) and whose `output` hook answers a captured read; a test that changes the answers after building assigns `rr.Script = ops{...}.script()`. The hooks take the recorded `runnertest.Call`; `hasCall` and `callCount` count calls by `Call.Has` and `Fake.Dump` renders the sequence for a failure message. The kind of a call is the `viaOutput`, `viaOutputInput`, `viaRun`, `viaRunInput` and `viaAttach` predicates over `Call.Captured`, `Call.Streamed` and `Call.Attach` (`runnertest.Call.Streamed` holds after `captureStdout` restores `os.Stdout`). This is what makes the orchestration-abort tests possible -- assert step N fails and step N+1 never ran. A captured read without stdin answers the k8s `auth can-i` preflight "yes" and `kubectl version` healthy (`kubetest.CanI`, `kubetest.Version`) unless a test supplies its own `output`/`fail` for that call, so the op-level tests stay about the work they were written for |
| internal/cli | `loadDirect`, `healthyShowRD`, `standbyShowRD` (cli_test.go) | Loads a config from an inline YAML body for tests that build an `App` directly with a non-Echo runner; `healthyShowRD` is a canned `show redundancy` of a healthy primary that holds activity (it satisfies `broker.primaryRedundancyUp` and reports Local Active), `standbyShowRD` the same node with its mate holding activity |
| internal/cli | `runLeader` / `leaderRun` (cli_test.go) | Drives `broker perform assert-leader` through cobra over env/sample.yaml with an `opFake` (Echo's empty `show redundancy` is never Local Active, so it cannot reach the assert), the `App.Hostname`/`LocalAddrs`/`Geteuid`/`Interactive`/`PromptIn` seams, and `exportconfigReadCounter` so a case can prove the question was never asked |
| internal/cli | `writeK8sTLSEnv`, `tlsSecretDigest`, `isGetPod`/`isDeletePod` (cli_test.go) | A k8s env with a certificate pair on disk (the derived `dev-broker-tls` Secret), the digest the rendered Secret carries (read off `k8s.TLSSecret`, not recomputed), and the two pod calls a certificate restart turns on |
| internal/cli | `ctrRedeployApp` (cli_test.go) | A container `App` over an `opFake` that reports the container running and stale (docker's `ps` and a stale `container inspect` label, podman's active unit), with `ctrManager` pointed at a temp quadlet directory and past the euid guard, so the redeploy gate is driven through the CLI's own wiring without touching a host |
| internal/cli | `bashEnv`, `writeBashEnv` (cli_test.go) | Minimal legacy env file for the convert command tests |
| internal/cli | `opsK8sRun`, `opsK8sPods`, `opsK8sAnswer`, `opsK8sUnattended`, `opsK8sSilenced` (ops_k8s_test.go) | Direct calls to the Kubernetes handlers: `opsK8sRun` captures stdout and stderr separately, since which stream a line reached is part of the contract; `opsK8sPods` names the broker pods the recorded calls addressed, by role letter; the three App seams answer a question with a typed reply, run with nobody at the terminal (a gate refuses naming `--no-prompt`), or run with `--no-prompt` |
| internal/cli | `replEnv`, `replApp`, `siteNamed` (replication_test.go) | A DR pair whose two sites are reached DIFFERENTLY -- one over its own cluster CLI, one over SEMP -- so a dispatch that ignored `via` fails on one site rather than passing on both |
| internal/cli | `replRig` / `replNewRig`, `replMate`, `replBanner`, `replShowMate`, `replVPNTable`, `replUp` (replication_test.go) | One data-replication run's whole world: an App over `replEnv` whose local site (`v:sg1`) is the REAL channel over a recording runner that answers each CLI script by name, and `replMate`, a scripted MATE channel -- every answer from its fields, every call recorded -- handed in through `opPerformReplication`'s `mateChannelFunc` seam. `replNewRig` sets ORDERS' role at each site, so (standby, active) is a switch to perform and (active, standby) a pair that already matches. The builders render the transcripts the local channel parses: the `cli -Apes` banner, `show replication` and `show message-vpn * replication` |
| internal/convert | `strictDecode` (convert_test.go) | Re-reads generated YAML with `KnownFields(true)`, so an emitted key that is not in the schema fails the test |
| internal/convert | `ctrEnv`, `convertOK`, `hasWarning` (convert_test.go) | Container-flavoured legacy fixture and warning assertions |
| internal/config | `artifactInjections`, `validPlatformConfig` (artifactvalues_test.go) | The shared table of values that would restructure an artifact (a new quadlet key, a `[Service]` command, a YAML key, a `---` document, a compose interpolation of a secret), and the valid fixture for any platform from `validK8sConfig`/`validContainerConfig` |
| internal/config | `envTree`, `writeTempYAML`, `minimalK8s` (config_test.go) | Real temp-dir fixture trees for path resolution and loading, plus the smallest valid k8s document the secret-reference tests append a body to |
| internal/broker | `scriptedMate`, `twoMates`, `st` (switchplan_test.go) | A MateChannel whose per-VPN state the test controls and which records every write, with an `onRead` hook so a test can move a role at exactly the moment the code re-reads -- which is how the stale-state refusal is provable without a broker |
| internal/broker | `fakeRun`, `softwareBanner`, `mateReplies` (matechannel_test.go) | A CLI runner that records every script name and body and replies from a table keyed by script name, so a MateChannel test needs no transport and no broker |
| internal/broker | `covSEMPMate` (sempmate_test.go) | The SEMP mate channel over a recording transport whose reply is scripted per request: the responder sees the curl config the call put on stdin, so one test can let the first of two requests succeed and fail the second |
| internal/broker | `covUploadFailsTo` (verify_ops_test.go) | Wraps `fakeTransport` but fails `Upload` for one destination only, so the first of a node's two script uploads succeeds and the second is refused; every call is still recorded |
| internal/broker | `covBlock`, `covNestedBlocks`, `covAllLines`, `covRemovals` (transform_test.go) | A hand-built export artifact in a real capture's shape -- column-0 parent scopes with the nested creates indented inside them -- so the nested-object clears run on every clone (the real captures under `semp/` are gitignored and skip on a fresh checkout); plus flatteners that compare a whole artifact as one string and list the `no <verb>` removals it carries |
| internal/k8s | `replSite`, `sempSite`, `replCfg`, `unconfiguredReplication` (matechannel_test.go) | A kubernetes-reached DR site whose cluster is carried in its own `command`, its SEMP-reached counterpart for the password-read path, both attached to `loadK8s`, plus the smallest banner-plus-empty-mate reply a preflight accepts |
| internal/broker | `showReplicationSoftware`, `showReplicationAppliance`, `mateSoftware`, `mateAppliance` (replication_test.go) | Embedded `show replication` reports in both platform layouts, transcribed from the real captures with synthetic addresses. Embedded rather than read from `semp/`, which is gitignored -- a test that only read the real files would skip in CI, exactly where it matters most |
| internal/config | `validReplication`, `replConfig` (replication_test.go) | A complete, well-formed DR pair -- one site reached over its own cluster CLI, the other over SEMP -- attached to `validK8sConfig`. The two sites deliberately differ in mechanism, so a bug that only reads `via.kubernetes` cannot pass |
| internal/config | `controlCharCases` (config_test.go) | The shared table of malformed control-character values (newline, CR, NUL, DEL, ...) every credential and additionalUsers-password rejection test drives against its own field |
| internal/engine | `runnertest.Fake` (shared module) | The recording `runner.Runner` the engine tests drive in place of a process: scripted replies, with the writers and the `Attach` flag recorded per call |

### Injectable seams

Small external effects are seamed as function fields so they are testable off a Linux host.
Override them on the struct after construction:

| Seam | Default | Where |
| --- | --- | --- |
| `Manager.Resolve` | `net.LookupHost` | internal/container -- DNS probes in `Check`/`PrepHost` |
| `Manager.Geteuid` | `os.Geteuid` | internal/container -- the executor-side rootless/rootful guard (returns -1 on Windows, which skips it) |
| `App.Geteuid` | `nil` (`os.Geteuid`) | internal/cli -- the euid `prepare` hands `container.GuardPodmanEUID`. A test driving a podman command through a NON-Echo runner must set it, or the outcome depends on which account runs the suite |
| `App.Sleep` | `nil` (a real timer that Ctrl-C cancels) | internal/cli -- waits one `--watch` interval, or ends the watch by returning an error; a test counts refreshes and stops after N without waiting |
| `App.Terminal` | `nil` (stdout is a terminal that takes escape sequences) | internal/cli -- whether a `--watch` refresh clears the screen or appends; a test's stdout is a pipe, so it says which it wants |
| `Manager.Getenv` / `Manager.Setenv` | `os.Getenv` / `os.Setenv` | internal/container -- `ensureUserSession`'s `XDG_RUNTIME_DIR` / `DBUS_SESSION_BUS_ADDRESS` derivation. A seam rather than `t.Setenv` because the code WRITES the environment: a real `os.Setenv` would leak into every test after it, and `newCapMgr` installs an inert pair so no test can reach the real one by accident |
| `Ops.Hostname` | `os.Hostname` | internal/broker -- node-role detection in `LocalRole` |
| `Ops.Platform` | `""` (zero value) | internal/broker -- resolves the mate's SEMP port from the bridge network.ports mapping (`sempPort`); set by `ctrOps`, left zero on k8s, which never uses the SEMP channel |
| `App.Interactive` | `confirm.StdinIsTerminal()` -- stdin is a character device | internal/cli -- the terminal seam: whether a run may ASK. Feeds the App's `*confirm.Prompter`, so every gate (`confirmDelete`/`confirmLayer`/`confirmRestart`/`confirmDowngrade`/`confirmScope`) and the platform picker is testable. Whether the question was ANSWERED is separate: `Prompter.Ask` reports it, and `Gate` turns end of input into "reading input: EOF" |
| `App.PromptIn` | `os.Stdin` | internal/cli -- where a confirmation answer is read from, through the Prompter's one buffered reader. Always stdin in production, and read only at a terminal: asking on one stream and reading another is what made the console-handle attempt hang |
| `os.Stdin` (package `TestMain`) | an already-closed pipe | internal/cli -- set for the whole package so a test that reaches a prompt without `App.PromptIn` gets EOF instead of blocking on the console the suite was launched from. Tests needing a real answer swap `os.Stdin` themselves |
| `App.kubeContext` | `""` (unresolved) | internal/cli -- the kubeconfig context `announceKubeContext` resolved at load, repeated by every destructive Kubernetes prompt (`k8sWhat`/`k8sContext`). A test sets it directly the same way it sets `Interactive`/`PromptIn`, since a test-supplied runner skips the real `config current-context` lookup |
| `Ops.LocalAddrs` | `defaultLocalAddrs` (`net.InterfaceAddrs`) | internal/broker -- the address pass of `DetectRole`. `newTestOps` defaults it to an EMPTY set, so no test's "this host matches nothing" case depends on how the machine running the suite is numbered |
| `App.LocalAddrs` | `nil` (`ctrOps` then leaves `Ops.LocalAddrs` at its own default) | internal/cli -- the same injection one level up, for the container role detection behind `broker deploy`, `broker generate` and `broker perform assert-leader` |
| `App.Hostname` | `nil` (`ctrOps` then leaves `Ops.Hostname` at its own default, `os.Hostname`) | internal/cli -- same shape as `NewRunner`/`Interactive`/`PromptIn`: a test injects a fixed hostname so `containerRole` (the role detection behind `broker deploy`, `broker generate` and `broker perform assert-leader` on docker/podman) is testable without depending on the suite's own host being named after a broker node |
| `runner.Runner` | `runner.Exec` (built by `engine.NewExec`) | Everywhere -- swapped for `runner.Echo` (dry-run) or a capturing fake |
| `Cluster.Log` / `Manager.Log` / `Ops.Log` | nil (discards) | The RAW progress line sink. It takes an already-formatted line and emits it verbatim: the `    :: ` and `[tag]` prefixes are added by the shared `output` Sink the callee builds over it (`progress()`), so a test that captures this field sees exactly the line a terminal would. The CLI passes `lineSink()`; nil discards |
| `Cluster.Out` / `Manager.Out` / `Ops.Out` | `os.Stdout` | The report sink -- sections, key/value blocks, tables and per-item outcome lines. Wrapped by `report()` |
| `Cluster.Now` | `time.Now` | internal/k8s -- the clock the status reports' AGE column reads; fixed in tests (`reportCluster`) so it is reproducible against a captured fixture's timestamp |
| `Cluster.Confirm` | `nil` (refuses) | internal/k8s -- the operator-downgrade confirmation `OperatorApply` asks before applying an image older than the one already installed; the same nil-declines shape as `Manager.Confirm` |

Filesystem access is *not* seamed: tests use real `t.TempDir()` trees.
