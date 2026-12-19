# Platform parity: solmq-conn-util and solace-util

> [!WARNING]
> **Not a supported Solace product.** `solace-util` was created by Solace
> Professional Services and is supported only by Solace Professional Services --
> not by Solace Support. For help with this tool, contact your Solace
> Professional Services representative rather than opening a Solace Support
> case. This notice covers this tool only, not the Solace PubSub+ Event Broker
> or the EventBroker Operator that it deploys and operates.

`solmq-conn-util` deploys the Solace PubSub+ Connector for IBM MQ. `solace-util` deploys the
Solace PubSub+ Event Broker. Both drive Docker, Podman and Kubernetes with the same external
commands. This page is the contract the two tools share, the places where they differ, and
the decisions taken for those differences. The same text is kept in both repositories.

Each tool documents its own platform behaviour elsewhere. For `solmq-conn-util` read
`docs/DESIGN.md` sections 4 to 7 and `docs/operations.md`. For `solace-util` read
`docs/operations.md` and `docs/container-security.md`. File names below are relative to each
repository root.

## Contract

Both tools follow every rule in this section.

1. **Kubernetes manifests travel on stdin.** `kubectl apply -f -` creates and updates,
   `kubectl delete -f - --ignore-not-found --timeout=300s` removes. No manifest is written to
   disk. When the bound ends the deletion has been asked for and goes on in the cluster; the
   tool says so and to run the remove again, the remove fails with exit 1, and the namespace
   is kept with a `[warn]` line. `solmq-conn-util`: `cmd/solmq-conn-util/main.go`,
   `cmd/solmq-conn-util/remove.go`, `cmd/solmq-conn-util/namespace.go`. `solace-util`:
   `internal/k8s/cluster.go`, `internal/cli/ops_k8s.go`.

2. **Every kind a command writes is probed before its first write.** The probe is
   `kubectl auth can-i <verb> <resource>`, with `-n <namespace>` for a namespaced resource and
   `--all-namespaces` for a cluster-scoped one. Reads are never probed: not status, logs or
   exec, and not the read-back after a write. The answer's last line is the verdict; `no`,
   `no - ...` and `no (...)` refuse, and anything but `yes` refuses. A refusal stops the run
   and names the permission, where it applies and the binding to ask for; no answer at all
   is reported apart from a refusal, with a hint to log in. Both tools use the shared
   `kube/rbac`. `solmq-conn-util`: `cmd/solmq-conn-util/main.go` (`preflight`),
   `internal/runner/runner.go` (`KubernetesProbes`). `solace-util`:
   `internal/k8s/preflight.go`.

3. **The engine is checked first.** `<engine> info` runs before any other docker or podman
   command, on every run that uses one. A failure shows the engine's own lines, then a platform
   hint, such as a stopped daemon or a missing rootless socket, in one message both tools take
   from the shared `containercli`. `solmq-conn-util`: `cmd/solmq-conn-util/main.go`
   (`preflight`, `preflightRead`). `solace-util`: `internal/container/preflight.go`.

4. **Podman units are driven through systemd.** After a unit file is written or removed the
   tool runs `systemctl [--user] daemon-reload`, then `start`, `stop` or `restart <service>`.
   A unit file is written only when its text differs. A deploy that changes neither the unit,
   nor a secret, nor the container that runs against them writes and reloads nothing, and a
   running service is left running; a change of any of the three reloads and restarts it, a
   changed secret included. The restart count is read with
   `systemctl [--user] show <unit> -p LoadState -p NRestarts`. Both tools build these commands
   with the shared `podman`, `systemd` and `rootless` packages. `solmq-conn-util`:
   `internal/runner/runner.go` (`PodmanDeploy`, `PodmanRemove`). `solace-util`:
   `internal/container/manager.go` (`deployPodman`, `deletePodman`),
   `internal/container/inspect.go`.

5. **Podman secrets arrive on stdin.** `podman secret create <name> -` reads the value from
   stdin. A value never appears on argv. Every `secret create` passes the ownership labels
   (rule 23). On podman 4.7 and later a secret is replaced with `secret create --replace`;
   below that it is removed with `podman secret rm --ignore` first. On 4.7 and later the stored
   value is read back with `secret inspect --showsecret` and compared in memory, so an
   unchanged secret is not replaced. A redeploy removes, by name and with
   `podman secret rm --ignore`, every secret the previous unit mounted that the new unit does
   not, after the new secrets are stored and before the service starts. A remove reads the
   deployed unit before it deletes the unit, then removes the secrets its `Secret=` lines
   name that carry the tool's own prefix, after the unit is gone. A secret that neither a
   deployed unit nor the env file names is never removed. `solmq-conn-util`:
   `cmd/solmq-conn-util/main.go` (`podmanDeploy`), `cmd/solmq-conn-util/remove.go`.
   `solace-util`: `internal/container/manager.go` (`writePodmanSecrets`,
   `removeStaleSecrets`, `removePodmanSecrets`).

6. **Exec, logs and upload share one argv shape.** Kubernetes uses
   `kubectl exec [-i] [-t] <pod> -n <namespace> [-c <container>] -- <command>`; `-c` is written
   where the tool names the container. Docker and podman put their own flags first and use no
   `--`. A file is uploaded with `exec -i ... sh -c 'cat > <path>'`, the path single-quoted,
   and the body on stdin; a tool may have the script create the directory first. `--tail`
   takes a count of lines and never a word, and leaving it out shows every line. `--tail 0`
   shows no line already logged, so with `--follow` it shows only what comes next. `-f` is the
   short form of `--follow`. `--previous` is refused on docker and podman.
   `solmq-conn-util`: `internal/runner/runner.go`, `cmd/solmq-conn-util/shell.go`,
   `cmd/solmq-conn-util/logs.go`. `solace-util`: `internal/k8s/transport.go`,
   `internal/k8s/ops.go`, `internal/cli/commands.go`.

7. **Inspect output is decoded the same way.** Both tools ask `container inspect` and decode
   the answer with the shared `inspect` package. The leading slash is stripped from `Name`.
   Health comes from `State.Health` or, on older podman, `State.Healthcheck`. On podman the
   restart count of the deployment's own unit comes from systemd, not from the engine. A
   container the env file does not name shows the engine's count. When systemd cannot answer
   for the deployment's own unit, no count is shown. Engine text is printed without its
   control characters. `solmq-conn-util`: `internal/statusreport/parse.go`,
   `cmd/solmq-conn-util/status.go`. `solace-util`: `internal/container/inspect.go`.

8. **Containers are listed, then filtered in Go.** `<engine> ps --all --no-trunc --format` with
   a tab-separated name, image and status template lists everything, with
   `--filter status=running` when only running containers are wanted. Every lookup is by exact
   name, and the match happens in the tool. The one exception is `status --all`, which finds a
   container by any one of three keys: the label the tool wrote at deploy
   (`app.kubernetes.io/managed-by=<tool>`, through the engine's label filter), a part of the
   name, and the image's own name (the last path element, tag and digest removed, compared
   exactly). A listed name that is not a valid container name is reported, never passed back to
   the engine. `solmq-conn-util`: `cmd/solmq-conn-util/main.go`,
   `cmd/solmq-conn-util/instances.go`. `solace-util`: `internal/container/manager.go`.

9. **An emptied namespace is offered for deletion, never assumed empty.** After a successful
   remove the tool reads the flags and the terminal first (`nsgate.Decide`), so a keep spares
   the reads. It then lists every listable namespaced kind in the namespace (`api-resources`,
   then one `get`), reading each object's kind, name, owners and deletion mark only: no value
   of a Secret or a ConfigMap and no label (`nsgate.Read`). A listing that is refused for one
   kind, or is otherwise incomplete, keeps the namespace. These do not count: an object being
   deleted; the deployment's own objects, by kind and name, and everything they own through
   ownerReferences; events, limit ranges and resource quotas; pod metrics, and the endpoints of
   a service that does not count; `kube-root-ca.crt`, the `default` service account and its
   token secret. Anything else keeps the namespace and is named. `default`, `kube-system`,
   `kube-public` and `kube-node-lease` are never deleted. `delete namespaces` is probed before
   the question. The question is a yes, then the namespace typed by name (`confirm.AskName`).
   `--no-prompt --delete-namespace` deletes an empty namespace without asking, `--no-prompt`
   alone keeps it, `--delete-namespace` has no other effect, and without a terminal and
   without both flags it is kept. A listing that fails or cannot be read, a refusal, a decline
   and a failed delete each keep the namespace with a `[warn]` line, and none of them fails
   the remove. A namespace delete that reaches its bound goes on in the cluster and fails the
   remove, as rule 1 says. The namespace is deleted by name.
   Both tools use the shared `kube/nsgate`. `solmq-conn-util`:
   `cmd/solmq-conn-util/namespace.go`. `solace-util`: `internal/k8s/namespace.go`,
   `internal/cli/ops_k8s.go`.

10. **Compose secrets come from the environment.** Each `secrets:` entry has an
    `environment:` source and an absolute `target:`. Values live only in the compose child's
    environment. `solmq-conn-util`: `internal/dockergen`. `solace-util`:
    `internal/render/container.go` (`Compose`).

11. **Hardening is written into every artifact.** Compose files carry `privileged: false`,
    `cap_drop: [ALL]`, `security_opt: no-new-privileges=true` and an explicit `user:`. Quadlet
    units carry `DropCapability=all`, `NoNewPrivileges=true`, `User=` and `Group=`. The user
    lines are left out only where the env file asks for the image's own user (`runAs` set to
    `default`). Every artifact states its network. With no key a compose file writes its
    project network with `driver: bridge`, and a quadlet unit writes `Network=private`. A mode
    the env file names is written as `network_mode: <mode>` and `Network=<mode>`, host
    networking included, and only then. A network that belongs to another container, another
    service or another namespace is refused. A Kubernetes manifest carries no network key. A
    compose value taken from the operator or from a name is quoted, and every quadlet
    `Environment=` is quoted whole. Both tools write these lines with the shared
    `containerart` packages and check every rendered artifact with `containerart/artifacttest`.
    `solmq-conn-util`: `internal/dockergen`, `internal/podmangen`. `solace-util`:
    `internal/render/container.go`.

12. **Exit codes are 0, 1 and 2.** Success, runtime failure, usage error. A shell or CLI
    session inside the instance returns the child's own code. `solmq-conn-util`:
    `cmd/solmq-conn-util/main.go`. `solace-util`: `internal/cli/exit.go`.

    | Situation | Exit |
    | --- | --- |
    | The command did what it was asked | 0 |
    | Help was asked for (`help`, `--help`) | 0 |
    | A question was answered no, and nothing changed | 0, with a line that says so |
    | The namespace offer kept the namespace, for any reason | 0, with a `[warn]` line |
    | A step taken only for convenience was refused (a rollout wait, a read-back) | 0, with a `[warn]` line |
    | A list of checks with warnings or skipped rows only | 0 |
    | A watch or a log follow ended by Ctrl-C | 0 |
    | No command was given | 2 |
    | An unknown command, flag or value; a wrong number of arguments; `help` for an unknown command | 2 |
    | A flag that has no effect on this command or platform, except `--no-prompt`, which is accepted and ignored where nothing is asked | 2 |
    | The env file is missing, unreadable or invalid, or a file or variable it names is | 2 |
    | Any other input file is unreadable or wrong | 2 |
    | The platform cannot be chosen: several sections, no `--platform`, no terminal | 2 |
    | Several instances match and none was named | 2 |
    | A probe was refused; the cluster or the engine did not answer | 1 |
    | A host check failed | 1 |
    | A command the tool ran failed or timed out | 1 |
    | A question needs an answer, and there is no terminal and no `--no-prompt` | 1 |
    | A list of checks with a failed row | 1 |
    | A report with a `[fail]` row (`status`) | 1 |
    | A session (`cli`, `shell`) ended with status N | N |
    | A session's program was killed by a signal, or never started | 1 |
    | Ctrl-C or a termination signal anywhere else | the process ends by the signal; the tool sets no code |

    Both tools' tests run the module's `exitcodetest` on the rows a tool reaches with nothing
    real behind it: no command, an unknown command, flag or value, a wrong number of
    arguments, `help` for an unknown command, help, and a missing env file.

13. **Watch loops redraw in place and Ctrl-C exits 0.** Both tools run the shared `watch`
    loop. On a terminal each refresh clears the screen and prints the header
    `Every <interval>: <title>   <time>   Ctrl-C to stop`; anywhere else (a pipe, a file, a
    console without escape processing) each refresh is appended under a timestamped section
    line and no escape byte is written. A failed refresh is reported and retried, unless it is
    a usage error, which ends the loop with that error and draws nothing; the loop pauses for
    the interval after each refresh, and the interval is 1s to 1h. Each refresh is collected
    before the screen is cleared, so the last report stays on screen while the next is
    collected, and a refresh cut short by Ctrl-C draws nothing. `solmq-conn-util`:
    `cmd/solmq-conn-util/status.go`. `solace-util`: `internal/cli/watch.go`.

14. **A command key names one program.** The `cli` keys (`docker`, `podman`, `kubernetes`)
    take one program: a bare name resolved through `PATH`, with no whitespace, shell or
    control character, or an absolute path held to the host-path rule (a Windows path with a
    space is taken). Neither starts with `-`, and the program is run directly, never through
    a shell. A program other than the standard ones (`docker`, `podman`, `kubectl`, `oc`) is
    named in an info line. A privilege-escalation wrapper such as `sudo` is never
    accepted; run the tool itself under `sudo` instead. The check lives in the shared clients,
    `containercli` and `kube`. `solmq-conn-util`: `cmd/solmq-conn-util/clients.go`.
    `solace-util`: `internal/config/clients.go`.

15. **A namespace is created only when absent.** Deploy reads the namespace by name, and an
    existing one needs nothing more. An absent one is created on its own, after a
    `create namespaces` probe; a refusal stops the deploy and names who can create it. When
    the read itself is refused, the probe decides: allowed, the namespace is created; refused,
    the tool warns and carries on, and the next write's own probe stops a deploy into a
    missing namespace. `solace-util`'s `operator deploy` stops there instead, since its
    cluster-scoped documents land first. `solmq-conn-util`: `cmd/solmq-conn-util/namespace.go`
    (`ensureNamespace`). `solace-util`: `internal/k8s/prep.go`.

16. **A rollout is waited on, and a refused wait is a warning.** The wait is
    `kubectl rollout status <kind>/<name> -n <namespace> --timeout=300s`. `solmq-conn-util`
    waits after deploy, start and restart; `solace-util` after start and restart, and after
    scaling the operator up. A wait refused with Forbidden warns and the command succeeds,
    since the change is already applied; a rollout that fails or times out is an error.
    `solace-util`'s deploy hands the StatefulSets to the operator and reads the custom resource
    back instead, and a refused read-back warns. `solmq-conn-util`:
    `cmd/solmq-conn-util/main.go`, `cmd/solmq-conn-util/lifecycle.go`. `solace-util`:
    `internal/k8s/ops.go`, `internal/k8s/operator.go`.

17. **`version` prints the support notice.** Its first line is the tool's name, its version,
    the Go version and the platform, and the short notice follows. `README.md` and every page
    under `docs/` carry the notice directly under the title. Both tools take the text from the
    shared `notice`.

18. **Everything printed has one look.** Both tools print through the shared `output`. A
    result line starts with a tag of one width: `[ ok ]`, `[warn]`, `[fail]`, `[info]` or
    `[skip]`. A line that says what the tool is working on or about to do (the env file, the
    platform, each step) starts with `::`, set to end under the tag's `]`. A further line of a
    message starts with `>` in that column. What a command prints, and what the programs it
    runs print, appears as it happens; nothing is held to the end. A command that changes
    something ends with one closing line, `[ ok ] <command> <platform>` or
    `[fail] <command> <platform>: <cause>`. A question answered no prints
    `[info] cancelled; nothing was changed` and no closing line. A list of checks and a report
    (`status`) end with a line of dashes headed `summary` and one closing line that carries
    every tally in the order of the tags, `[ ok ] <command>: 3 ok, 1 warn, 1 skip, 0 fail`,
    tagged `[fail]` when a row failed. The rows are counted by `output`, not by the tool. A
    value that was only read carries no tag in a report and `[info]` in a list of checks, and
    is not counted. The rows of a group in a report start two columns further in, under the
    group's heading; their tags stay in the first column. Control characters and invisible
    characters are shown escaped.

19. **`status` fails when a person has to act.** `[fail]` marks a container or pod that is
    stopped, missing, failed, unhealthy or in a crash loop, none ready of those wanted, an
    application that reports itself down, and a status that could not be read from a running
    instance. `[warn]` marks what is not there yet or is worth a look: starting, short of
    replicas, restarts while serving, an image other than the env file's. An instance that was
    stopped on purpose is stopped, so it is `[fail]` too.

20. **Steps run in one order.** Deploy: validate and resolve, read-only preflight, compare with
    what is running, ask, act. Remove: load the names, ask, preflight for what was answered,
    act. A remove resolves no credential. No file, secret, unit, object or host setting (such
    as linger) is written or deleted before every question is answered. The exceptions are
    offers that follow the work they depend on: the namespace offer of rule 9 and, in
    `solace-util`, the restart that a renewed server certificate needs (see Decisions). Host
    checks sit in the read-only preflight. `solmq-conn-util`: `cmd/solmq-conn-util/main.go`,
    `cmd/solmq-conn-util/remove.go`, `internal/runner/runner.go` (`PodmanDeploy`).
    `solace-util`: `internal/container/manager.go`, `internal/cli/ops_k8s.go`.

21. **A remove can be repeated.** Removing what is already gone exits 0, with an `[info]` line
    for each thing already gone. A podman remove reads the unit's load state first
    (`systemctl [--user] show <unit> -p LoadState`): a unit systemd does not know is not
    stopped, since it cannot be running. Its unit file, when one is on disk, is removed and
    systemd is reloaded. Once the unit is gone, on podman, and once `compose down` has
    run, on docker, the engine is asked whether the container is gone, and the remove fails if
    it is not. Only then are the podman secrets removed: those the unit file names (rule 5)
    or, with no unit file on disk, those the env file derives. Every `compose up` and
    `compose down` passes `-p <project>`, and the project name is a key of the env file. A Kubernetes delete passes
    `--ignore-not-found`. `solmq-conn-util`: `cmd/solmq-conn-util/remove.go`,
    `internal/runner/runner.go` (`PodmanRemove`). `solace-util`:
    `internal/container/manager.go` (`deletePodman`, `deleteDocker`).

22. **One Kubernetes context for the whole run.** The context is `kubernetes.context` when
    the env file sets it, otherwise the session's current context, read once before anything
    runs. Every kubectl call of the run carries it as `--context`, and the platform line shows
    it: `:: platform: kubernetes (context <name>)`. With no context at all, as inside a pod on
    its service account, nothing is pinned, the run continues, and the platform line says so:
    `:: platform: kubernetes (no kubeconfig context; acting as the pod's service account)`.
    A context that cannot be read for any other reason stops the run before anything runs,
    with exit 1 and a hint to set `kubernetes.context` or fix the kubeconfig. The name kubectl
    answers with is checked before it reaches a command line. A second cluster a run reaches
    (a site's own) is resolved and pinned the same way.
    `solmq-conn-util`: `cmd/solmq-conn-util/main.go`, `cmd/solmq-conn-util/clients.go`.
    `solace-util`: `internal/cli/context.go` (`announceKubeContext`).

23. **Every artifact names the tool that made it.** Each Kubernetes object, compose service,
    quadlet unit and podman secret a tool renders carries the labels
    `app.kubernetes.io/managed-by`, `services.solace.com/product` and
    `deploy.solace.com/instance`, with `services.solace.com/solution` and
    `services.solace.com/developed-by` when the tool sets them. A Kubernetes object also
    carries the annotation `deploy.solace.com/lib`, and `deploy.solace.com/version` when the
    tool passes its version. The Namespace a deploy creates and the operator bundle
    `solace-util` applies as Solace ships it carry none of these. The labels are written, and
    read only by `status --all` (rule 8); every other lookup is by name.
    `solmq-conn-util`: `internal/spec/identity.go`. `solace-util`:
    `internal/render/owner.go`.

24. **One thing is expanded in a config value.** A leading `~` in a path key becomes the home
    directory of the user running the tool; `~user` is refused. Nothing else is expanded: not
    `$VAR` or `${VAR}`, not a `~` further in, not a `~` in any other key. A secret is never
    expanded, and a reference key names its variable. Both tools expand with the shared
    `tilde`. `solmq-conn-util`: `internal/spec/paths.go`. `solace-util`:
    `internal/config/hostpath.go`.

25. **The podman floor for host entries.** `extraHosts` on podman is written as `AddHost=`,
    which needs podman 5.3 (`podman.Floor`). When the env file states `extraHosts`, a podman
    below that is an error in `validate` and a warning in a command that changes the host,
    which goes on. A version that cannot be read is a warning in both. Everything else a unit
    holds needs the tool's own lower floor: podman 4.6 for `solmq-conn-util`, 4.7 for
    `solace-util`. `solmq-conn-util`: `cmd/solmq-conn-util/runas.go` (`podmanFloorCheck`).
    `solace-util`: `internal/container/manager.go` (`checkExtraHostsFloor`).

26. **A key that cannot be applied is refused.** A standard Kubernetes field that a tool takes
    and applies on another platform, and cannot apply in the case at hand, is refused by that
    tool at load, naming the key, why it cannot be applied and what to do. It is never dropped
    without a word and never only warned about. A key a tool does not take at all is an
    unknown key. A `host-gateway` entry of `extraHosts`, which a pod has no form for, is an
    error in `validate` and left out by every other command. `solmq-conn-util`:
    `internal/validate/targets.go`. `solace-util`: `internal/config/shared.go`
    (`refuseUnappliable`).

27. **The unit's podman is the tool's podman.** After the unit file is written and systemd has
    reloaded, and before any secret is created or the service started, `podman.cli` is held to
    the program systemd runs for the unit (`podman.CheckSameProgram`, over
    `systemctl show -p ExecStart`), since a secret created with one podman is not seen by
    another. A mismatch, or an answer that cannot be read, refuses the deploy and says what is
    already written. `solmq-conn-util`: `cmd/solmq-conn-util/main.go` (`podmanDeploy`).
    `solace-util`: `internal/container/manager.go` (`checkUnitProgram`).

28. **A compose remove needs no credential.** The compose file handed to `docker compose down`
    names only the project and its service (`compose.Teardown`) and is fed on stdin, so a
    remove needs `docker.projectName` and `docker.name` and nothing else; an unset secret or a
    moved certificate cannot block it, and a project that is not there is not an error.
    `solmq-conn-util`: `cmd/solmq-conn-util/remove.go`. `solace-util`:
    `internal/container/manager.go` (`deleteDocker`).

29. **A generated file is held in a secret.** The text of a file a tool generates for the
    container is never written into a compose file or a ConfigMap. On docker it is a compose
    secret read from the compose child's environment, on podman a podman secret, on Kubernetes
    a key of a Secret mounted by `subPath`. `solmq-conn-util`: `internal/dockergen`,
    `internal/deploy/deploy.go`. `solace-util`: `internal/render/container.go`.

30. **Every file a tool writes goes through `atomicfile`.** A `-o` output, a quadlet unit, an
    example and a downloaded file are written to a new file beside the target and renamed over
    it, so a failed or interrupted write leaves the previous file whole. A target that exists
    and is a symbolic link, a directory or anything but a regular file is refused. An output
    takes the umask's mode; an installed file takes its exact mode, set before the first byte.
    `solmq-conn-util`: `cmd/solmq-conn-util/print.go`, `cmd/solmq-conn-util/main.go`,
    `internal/examples/examples.go`, `internal/libs/libs.go`. `solace-util`:
    `internal/cli/helpers.go`, `internal/container/manager.go`.

31. **The shared keys are the module's.** Both tools embed the module's `envblock` blocks for
    the keys under `image`, `timezone`, `extraHosts`, `docker`, `podman` and `kubernetes` that
    the module defines. Each tool decodes the env file strictly, fills its own defaults before
    the module's check, and runs its own rules after it; the module's check reports every
    problem at once, each on the key's full path. A common key is in both tools. An optional
    key may be left out by one tool, and the keys of a `healthCheck` block, and the two keys of
    an `extraHosts` entry, are all in a tool or none; the optional keys each tool leaves out
    are listed under Inherent differences. A tool's own keys sit beside the shared ones.
    `solmq-conn-util`: `internal/spec/blocks.go`. `solace-util`: `internal/config/shared.go`.

## Divergences

| Topic | solmq-conn-util | solace-util | Status |
| --- | --- | --- | --- |
| Compose file | handed to compose on stdin with `--project-directory` set to the env file's directory, never written | the same | aligned |
| Confirmation without a terminal | fails at once with exit 1 and names its own way out (`--no-prompt`; the namespace question names `--no-prompt --delete-namespace`) | the same | aligned |
| Rootless podman | rootless unless `podman.rootful: true`, which needs root; root without it is refused; `XDG_RUNTIME_DIR` and the DBus address are repaired | the same | aligned |
| Quadlet directory | `$XDG_CONFIG_HOME/containers/systemd`, else `$HOME/.config/containers/systemd`; a relative `XDG_CONFIG_HOME` is refused | the same, and `podman.quadletDir` overrides it | aligned |
| Host checks for rootless podman | linger, which deploy enables for its own account; session repair | the same, plus the limits under Inherent differences | aligned |
| Namespace on deploy | read by name and created only when absent | the same | aligned |
| Waiting after a change | `rollout status --timeout=300s` after deploy, start and restart; a refused wait warns | the same after start and restart; deploy reads the custom resource back, since the operator owns the StatefulSets | aligned |
| Permission probes | every kind before the first write; no read is probed | the same | aligned |
| `can-i` answer parsing | last line; `no`, `no - ...` and `no (...)`; anything but `yes` refuses; unanswered is distinct from refused | the same | aligned |
| Podman secret replace | `secret create --replace` on podman 4.7 and later, remove then create below; on 4.7 and later a secret whose stored value is unchanged is skipped | the same | aligned |
| Redeploy over a running service | left to the platform; a change to a running service asks before anything is written, and `--no-prompt` approves | the same; `--restart` also approves, and recreates an unchanged service | aligned |
| subuid range too small | asked of `podman info` and refused, with a `usermod` fix naming both ranges, in deploy and validate | the same | aligned |
| Namespace gate details | discounts its own objects and what they own, terminating objects and the default token secret; probes `delete namespaces`, then asks a yes and the typed name; never fails the remove | the same, with the custom resource as the root | aligned |
| Output file (`-o`) | written to a new file beside the target and renamed over it, with the mode of the umask; a symbolic link or a device is refused; an existing file asks first, and `--no-prompt` approves | the same | aligned |

## Decisions

**Compose file.** The rendered compose file is handed to compose on stdin with `-f -`.
`--project-directory` is the directory that holds the env file. Nothing is written to disk.

**Confirmation without a terminal.** A destructive command whose stdin is not a terminal
fails at once with exit 1. The message names the way out of that question, mostly
`--no-prompt`; the emptied-namespace question names `--no-prompt --delete-namespace`. No
answer is read from a pipe. Under a mintty-style shell stdin is a pipe even at a terminal, so
pass the named flags there. An offer that follows the command's work is not such a question.
Without a terminal the namespace offer and `solace-util`'s restart offer are declined, and a
line says what was left. `solace-util`'s question about letting the operator watch every
namespace always needs a terminal: `--no-prompt` does not answer it.

**Rootless podman.** Rootless is the default: a non-root invoker deploys rootless as itself.
Rootful podman is deployed only when `podman.rootful: true` asks for it, and only by root; a
non-root invoker asking for it is refused, naming the uid. Root without it is refused too,
since rootful is never assumed. Root deploying on behalf of a rootless user is not supported.

**Redeploy over a running service.** The platform decides, and an unchanged deploy changes
nothing. A compose file carries a label set from a digest of the file and every value the
compose child receives, so compose recreates exactly when one of them changed. On podman the
unit on disk and each secret's stored value are compared with the new ones, and only a change
is written. Whether a running service is out of date is decided apart: a quadlet unit carries
a label set from a digest of the unit's text alone, and it is compared with the label of the
running container. Nothing taken from a secret's value is written to a label. A secret that
is written and never applied is found by comparing the secret IDs the running container
recorded with the store's IDs for the same names. A mismatch of either kind counts as a
change, forces a `daemon-reload` and restarts an active unit. When a running service would be
recreated or restarted, the tool asks before writing anything. A "no" changes nothing.
`--no-prompt` approves, and without a terminal the deploy fails with exit 1 naming it. On
Kubernetes `solace-util` asks one question, the restart that a renewed server certificate
needs; `--no-prompt` and `--restart` approve it, and without a terminal the broker is left
running with a warning.

**Namespace gate.** The gate is the union of both tools' checks: what neither tool counts is
not counted, and what either tool asked before deleting is asked, and a delete is confirmed
by typing the namespace's name. It is a convenience, so every way out short of a confirmed
delete keeps the namespace with a warning, and none fails the remove that ran it.

**Permission probes.** Probes cover writes only, and ask for the lowest permission that does
the job. A read the step depends on fails at the read with kubectl's own refusal. A read taken
only for convenience, such as a rollout wait or a read-back, warns when it is refused and
never blocks the command.

## Inherent differences

These follow from what each tool deploys.

- **Workload.** `solmq-conn-util` renders a Deployment with a Secret that holds its generated
  files, optional Secrets and a volume claim for its libraries, and a Service when
  `service.ports` lists a port. `solace-util` applies the EventBroker Operator's custom
  resource, and the operator owns the StatefulSets.
- **Exec target.** `solmq-conn-util` names the `connector` container and starts `sh`.
  `solace-util` starts `bash` or `cli -A` in the broker pod.
- **Registry.** `solmq-conn-util` pulls the image on docker when it has to read the entrypoint
  and the engine does not hold the image. `solace-util` logs in to the registry when the env
  file gives an account, and never pulls.
- **Host limits.** The `fs.nr_open`, nofile, memlock and session core checks match the
  broker's needs, and only `solace-util` runs them. The core check itself is shared
  (`rootless.CheckCore`): any tool whose unit sets a core limit needs it. `solmq-conn-util`'s
  unit sets none.
- **Optional shared keys.** `solmq-conn-util` has no `docker.healthCheck` or
  `podman.healthCheck` block. `solace-util` has no `docker.resources.cpu`,
  `podman.resources.cpu`, `kubernetes.replicas`, `kubernetes.resources.cpu` or
  `kubernetes.containerSecurity.readOnlyRootFilesystem`; its docker and podman CPU cap comes
  from the connection tier. Both take `extraHosts` on docker and podman. On Kubernetes
  `solmq-conn-util` writes it as the pod's `hostAliases`, and `solace-util` refuses it
  (rule 26), since the operator's resource has no field for host entries.
- **Second cluster.** A replication site of `solace-util` can be on another cluster. The calls
  to it carry that cluster's own context, pinned the same way as the run's (rule 22).

## Runner seams

Every external command in both tools crosses the shared `runner.Runner`. `Run` executes a
`runner.Cmd`, which holds the argv, the stdin bytes and any extra environment, and writes the
two output streams to the writers it is given. `Combined`, `Split` and `Output` are capture
helpers over `Run`. `Attach` hands the terminal to an interactive session and returns the
session's exit code.

`runner.Exec` resolves the program through `PATH` and refuses a match in the current
directory. A cancelled command is interrupted, then killed when a grace period ends; an
attached session is never interrupted. Errors read `<program>: <cause>` and never carry an
argument, the stdin bytes or an environment value. `runner.Echo` prints the command instead
of running it, with stdin as a byte count and every environment value masked.

What each tool keeps on top of the shared runner:

| Policy | solmq-conn-util | solace-util |
| --- | --- | --- |
| Verbose trail | none; `status --verbose` prints one timed line per step | `--verbose` announces each resolved command |
| `runner.Echo` | not used | the runner its tests install |
| Environment for the child | any command | compose and the user session; every other holder refuses it |

Output policy is rule 18.
