# Migrating an env file

> [!WARNING]
> **Not a supported Solace product.** `solace-util` was created by Solace
> Professional Services and is supported only by Solace Professional Services --
> not by Solace Support. For help with this tool, contact your Solace
> Professional Services representative rather than opening a Solace Support
> case. This notice covers this tool only, not the Solace PubSub+ Event Broker
> or the EventBroker Operator that it deploys and operates.

This release reads the keys it shares with solmq-conn-util through one shared module, so those
keys moved to the module's names and the module's rules. An env file written for an earlier
release does not load as it is: the strict decoder refuses each old key that went or moved,
naming its full path and line and pointing here. The exception is the three old Secret name keys
(`kubernetes.adminSecret`, `tlsServerSecret` and `imagePullSecret`), which are read and ignored
(see [the Secret change](#the-secret-change)). Edit the file by hand with the tables below,
then run `validate`
([How to check the result](#how-to-check-the-result)). The rest of the schema is documented in
[configuration.md](configuration.md).

- [Before you start](#before-you-start-take-the-old-compose-project-down) - [Keys that
  moved](#keys-that-moved) - [Keys that went](#keys-that-went) - [New keys](#new-keys) - [What step
  2 changed in the artifacts](#what-step-2-of-the-shared-module-adoption-changed-in-the-artifacts) -
  [Rules that got narrower](#rules-that-got-narrower) - [The Secret change](#the-secret-change) -
  [Converting a bash env file with `convert`](#converting-a-bash-env-file-with-convert) - [How to
  check the result](#how-to-check-the-result)

## Before you start: take the old compose project down

**Docker only.** The compose project name changes. Until now the generated file named its project
after the container (`docker.container.name`, lower-cased, anything outside `[a-z0-9_-]` folded to
`-`; `solace` by default). The new key `docker.projectName` defaults to `solace-event-brokers`, and
the generated file writes it as the compose file's `name:`. An earlier build derived the project
from `docker.name`, so the project to take down is named after the container, not
`solace-event-brokers`. The container name is fixed, so a deploy under the new project would find
the old container still holding its name and fail on a conflict. Take the old project down with the
build you deployed it with, or by hand:

```
docker compose -p solace down
```

Use the old project name in place of `solace` if your container had another name. Do not add
`-v`: the data directory is a bind mount and is untouched either way. Then deploy again with
the new release. This is a one-time step per docker host; podman and Kubernetes have no
project name.

## Keys that moved

`<docker|podman>` stands for both sections. The old `container:` block under `docker` and
`podman` is gone: its keys moved up one level, `mem`, `cpuset` and `monitorCpuset` into
`resources`.

| Old key | New key |
| --- | --- |
| `image.repo` | `image.name` |
| `docker.command` | `docker.cli` |
| `docker.compose` (a command, scalar or list) | `docker.compose` (the word `plugin` or `standalone`) |
| `<docker\|podman>.container.name` | `<docker\|podman>.name` |
| `<docker\|podman>.container.runUser` | `<docker\|podman>.runAs` |
| `<docker\|podman>.container.mem` | `<docker\|podman>.resources.memory` |
| `<docker\|podman>.container.cpuset` | `<docker\|podman>.resources.cpuset` |
| `<docker\|podman>.container.monitorCpuset` | `<docker\|podman>.resources.monitorCpuset` |
| `<docker\|podman>.container.dataDir` | `<docker\|podman>.dataDir` |
| `<docker\|podman>.container.ulimits.core` | `<docker\|podman>.ulimits.core` |
| `<docker\|podman>.container.healthCheck.enabled` | `<docker\|podman>.healthCheck.enabled` |
| `<docker\|podman>.container.healthCheck.cmd` | `<docker\|podman>.healthCheck.cmd` |
| `<docker\|podman>.container.healthCheck.interval` | `<docker\|podman>.healthCheck.interval` |
| `<docker\|podman>.container.healthCheck.timeout` | `<docker\|podman>.healthCheck.timeout` |
| `<docker\|podman>.container.healthCheck.retries` | `<docker\|podman>.healthCheck.retries` |
| `<docker\|podman>.container.healthCheck.startPeriod` | `<docker\|podman>.healthCheck.startPeriod` |
| `kubernetes.command` | `kubernetes.cli`, plus `kubernetes.contextFile` and `kubernetes.context` |
| `kubernetes.adminSecret` | `kubernetes.secrets.credentials.existing` (see [the Secret change](#the-secret-change)) |
| `kubernetes.tlsServerSecret` | `kubernetes.secrets.tls.existing` |
| `kubernetes.imagePullSecret` | `kubernetes.secrets.imagePull.existing` |
| `kubernetes.msgNode.mem` | `kubernetes.resources.memory` |
| `kubernetes.loadBalancer.ip` | `kubernetes.service.loadBalancer.ip` |
| `kubernetes.loadBalancer.ipPool` | `kubernetes.service.loadBalancer.ipPool` |
| `kubernetes.loadBalancer.annotations` (a list of `key: value` strings) | `kubernetes.service.annotations` (a map) |
| `kubernetes.ports` (a list of `name=container[:service][/proto]` strings) | `kubernetes.service.ports` (a list of maps) |
| `kubernetes.operator.image` (one string) | `kubernetes.operator.image.name` and `.tag`; the registry is `image.registry`, the same as the broker's |
| `kubernetes.operator.watchBrokerNs` | `kubernetes.operator.watchBrokerNamespace` |
| `kubernetes.operator.cpu` | `kubernetes.operator.resources.cpu` |
| `kubernetes.operator.mem` | `kubernetes.operator.resources.memory` |
| `replication.sites[].via.kubernetes.command` | `replication.sites[].via.kubernetes.cli`, `.contextFile` and `.context` |

`docker.network.mode`, `docker.network.ports` and the podman equivalents keep their paths; only
the default of `mode` changed (see [the defaults](#new-defaults)).

Three of them change shape as well as name:

Before:

```yaml
kubernetes:
  command: kubectl --kubeconfig ~/.kube/dev --context dev
  ports:
  - tcp-smf=55555:55556/TCP
  loadBalancer:
    annotations:
    - "external-dns.alpha.kubernetes.io/hostname: broker.example.com"
```

After:

```yaml
kubernetes:
  cli: kubectl
  contextFile: ~/.kube/dev
  context: dev
  service:
    ports:
    - name: tcp-smf
      port: 55556
      targetPort: 55555
      protocol: TCP
    annotations:
      external-dns.alpha.kubernetes.io/hostname: broker.example.com
```

In `service.ports`, `port` is the Service's and `targetPort` the container's, so the old
`name=container:service` reads `targetPort` first, `port` second. The operator image string
`registry.example.com/solace/pubsubplus-eventbroker-operator:1.4.2` becomes
`registry: registry.example.com`, `name: solace/pubsubplus-eventbroker-operator` and
`tag: "1.4.2"`.

A `kubernetes.command` that was more than a bare `kubectl` or `oc` splits as follows: a
`--kubeconfig <file>` goes to `contextFile`, a `--context <name>` to `context`. A wrapper such
as `microk8s kubectl` has no key: put a `kubectl` on `PATH` that runs it. The same three keys
replace the command of a replication site's `via.kubernetes`.

## Keys that went

These are **unknown keys** now. The strict decoder names each one by its full path and line
and points at this page, so a file still carrying one fails to load instead of the key doing
nothing.

| Gone | What to do |
| --- | --- |
| `podman.command` | The engine is always `podman`, found on `PATH` |
| `podman.quadletDir` | Follows from `podman.rootful`: `/etc/containers/systemd` rootful, else `$XDG_CONFIG_HOME/containers/systemd` or `$HOME/.config/containers/systemd` |
| `podman.baseDir` | Drop it. This release no longer deletes the legacy `<name>-tls-servercertificate.pem` under it: if an old host still holds one (it contains the private key), delete it by hand |
| `kubernetes.containerSecurity.readOnlyRootFilesystem` | Drop it: a read-only root file system is not supported on any platform |
| `kubernetes.operator.image.registry` | Drop it: the operator image is always behind `image.registry`, with the `image.*` account; state the registry there |
| `kubernetes.operator.watchBrokerNs` | Renamed `kubernetes.operator.watchBrokerNamespace` (see above) |
| `redundancy.sameHost` | Drop it: running all three HA nodes on one host is parked until after v1 |
| `kubernetes.msgNode.cpu` | Broker CPU is fixed by `scaling.maxConnections` |
| `<docker\|podman>.resources.cpu` | Not a key on docker or podman: which cpus is `resources.cpuset`, how many is the tier |
| `kubernetes.runtime`, `docker.runtime`, `podman.runtime` | See `cli` above; the engine program has no free-form key |
| `podman.rootless` | Use `podman.rootful`; rootless is the default, so drop the key to deploy rootless |
| `docker.composeFile` | Drop it: the compose file goes to compose on stdin and is never written to disk |
| `<docker\|podman>.container.shmSize`, `.ulimits.nofile`, `.ulimits.memlock` | Fixed values, not tunable |
| `scaling.maxPool` | Use `scaling.maxSpoolUsageMB` |
| `broker.cliScriptsFolder` | Use `broker.cliScriptsDir` |
| `broker.diagDir` | Use `broker.hostDiagnosticDir` |
| `broker.domainCerts.folder` | Use `broker.domainCerts.dirs` (a list of directories, each a plain path or a map with `path` and `fileExt`); `files` now takes a full host path as its value |
| top-level `admin:` | Use `semp:`; `admin.pass` is `semp.adminPass`, and there is no user key: the admin user is always `admin` |

## New keys

| Key | What it is |
| --- | --- |
| `image.userEnv` | The name of the variable holding the registry user, beside `image.passEnv` |
| `docker.context` | The docker context every command runs against |
| `docker.projectName` | The compose project name (default `solace-event-brokers`) |
| `<docker\|podman>.restart` | The restart policy (default `always`) |
| `<docker\|podman>.imagePullPolicy` | When the engine pulls the image (default `missing`) |
| `<docker\|podman>.readOnlyRoot` | `false` (the default); this tool supports no read-only root file system, so `true` is refused |
| `kubernetes.contextFile`, `kubernetes.context` | The kubeconfig file and context, replacing what `kubernetes.command` carried |
| `kubernetes.secrets.additionalUsers.existing` | A Secret that already holds the additional users |
| `kubernetes.placement.spread` | `none`, `preferred` (the default) or `required` |
| `kubernetes.service.type` | `ClusterIP`, `NodePort` or `LoadBalancer` (the default) |
| `extraHosts` | Host entries for the container's `/etc/hosts`: docker and podman only (docker `extra_hosts`, podman `AddHost=`, which needs podman 5.3). **Refused at load on Kubernetes, in every command**, because the operator's resource has no field for host entries |

### New defaults

These are filled when the key is absent, so a file that did not state them behaves as follows:

| Key | Default |
| --- | --- |
| `docker.projectName` | `solace-event-brokers` |
| `<docker\|podman>.restart` | `always` |
| `<docker\|podman>.imagePullPolicy` | `missing` |
| `<docker\|podman>.readOnlyRoot` | `false` |
| `<docker\|podman>.runAs` | the word `default`, which is this tool's default: `1000001:0`, or `1000:0` on rootless podman |
| `<docker\|podman>.network.mode` | none is filled any more: empty is the project network on docker and `private` on podman |
| `kubernetes.imagePullPolicy` | `IfNotPresent` |
| `kubernetes.service.type` | `LoadBalancer` |
| `kubernetes.placement.spread` | `preferred` |

## What step 2 of the shared-module adoption changed in the artifacts

The keys `docker.projectName`, `restart`, `imagePullPolicy`, the extra `network.mode` words,
`kubernetes.placement.spread` and `extraHosts` were checked at load from step 1. From step 2
they take effect on the generated artifacts. Read this before the first deploy:

- **The first deploy after the upgrade redeploys.** The artifacts changed (ownership labels, the
  compose project name, the deploy digest), so the broker is replaced once. The data directory is
  untouched.
- **Docker: the project is renamed.** Take the old project down first, as
  [above](#before-you-start-take-the-old-compose-project-down). An earlier build derived the project
  from `docker.name`; it is now `docker.projectName`, default `solace-event-brokers`.
- **`network.mode` words are all written.** Empty is the project network on docker and `private` on
  podman. A written `bridge` is docker's shared bridge, and on rootless podman it is podman's bridge
  (an empty mode there is `private`, which is pasta or slirp4netns). `host` and `none` publish no
  ports, so a `network.ports` list beside them is refused at load.
- **Kubernetes security ids are filled.** A pair left unset (`kubernetes.securityContext`
  `runAsUser` and `fsGroup`, or `kubernetes.containerSecurity` `runAsUser` and `runAsGroup`) is
  written as `1000001` for the user and `1000002` for the group and `fsGroup`; an unstated file
  gets both blocks. On OpenShift, where the cluster's security context constraint assigns the ids,
  write `default` on each pair: it writes no block.
- **`extraHosts` needs podman 5.3** for podman's `AddHost=`: `validate` errors below it and
  `deploy` warns and goes on.
- **`kubernetes.placement.spread`** `none` writes no built-in anti-affinity term, `preferred`
  writes a preferred term and `required` a required one.
- **Every artifact carries ownership labels** and Kubernetes documents carry annotations; the
  operator's `regcred` Secret is unowned. The Secret `data` is base64 only, and the CR and Secrets
  quote every scalar.
- **A description the shared module refuses stops the command** with one list: a header
  (`the <artifact> cannot be written: the shared module found N problem(s); fix each one in the env
  file ...`) and one indented line per problem.
- **`remove`** on Kubernetes deletes the broker resource by kind, name and namespace; on docker it
  feeds a small teardown compose file (project and service name only) to `compose down`, so it no
  longer needs secret values defined.

## Rules that got narrower

The shared module holds these keys to its own rules. A file that loaded before can be refused
now:

- `image.registry` is a host with an optional `:port`; a path in it is refused, and a
  registry host inside `image.name` is refused. Move the path to `image.name`.
- `<docker|podman>.name` is a DNS label: lower-case letters, digits and `-`, at most 63
  characters. Upper case, `.` and `_` are refused.
- `redundancy.<node>.name` is lower-case letters, digits, `-` and `.`. Upper case is refused
  and never lowered; `_` is refused.
- `semp.additionalUsers[].username` starts with a lower-case letter, then lower-case letters,
  digits, `-` and `.`, at most 32 characters.
- `<docker|podman>.runAs` is `uid:gid` in numbers (or `default`); a user name is refused.
- Health check times are whole seconds (`5s`, `1m30s`; `500ms` is refused), and on podman a
  `healthCheck.cmd` token may not hold whitespace or a shell character (such as `&`, `?` or
  `;`): load refuses it naming `podman.healthCheck`, because the unit carries the probe as one
  command line. A URL with a query string needs another probe, such as a script.
- `network.ports` beside `network.mode` `host` or `none` is refused: those networks publish no
  port.
- `kubernetes.resources.memory` is a Kubernetes quantity (`3410Mi`); it was not checked before.
- `kubernetes.securityContext` and `containerSecurity` ids come in pairs (or the word `default`
  on both), and `0` is refused.
- `kubernetes.service.ports`: every entry has a `name` of at most 15 characters, container
  ports are unique, two entries may not share a port and protocol, and the protocol is `TCP` or
  `UDP` in upper case.
- `kubernetes.service.loadBalancer` is allowed only with `service.type: LoadBalancer`.
- A Secret kind with material in the file and an `existing` name is refused.

This tool adds rules of its own:

- A stated `kubernetes.resources.memory` or `<docker|podman>.resources.memory` below the memory
  of the tier `scaling.maxConnections` names (see
  [Scaling tiers](configuration.md#scaling-tiers)) is refused at load, where before it lowered
  the tier's default. Raise it, or leave the key out to take the tier's default.
- `kubernetes.serviceAccount`, `kubernetes.storage.class`, the
  `kubernetes.storage.customVolumeMount` claims and `kubernetes.service.loadBalancer.ipPool`
  are DNS-1123 subdomains; `kubernetes.placement.antiAffinityNamespaces` entries are DNS-1123
  labels;
  `kubernetes.service.loadBalancer.ip` is one IP address, or one IPv4 and one IPv6 address
  joined by a comma. None was checked before.
- `<docker|podman>.dataDir` may not be the file system root, and a drive letter or a leading
  `\` is refused off Windows. It is also held to the grammar of the file it is written into: a
  `:` after the root is refused, and on podman so are whitespace, `$`, a quote and a backtick.
- `redundancy.<node>.name` is also the container's host name, so a label that starts or ends
  with `-`, or an empty one (`a..b`), is refused.
- `<docker|podman>.readOnlyRoot: true` is refused; the key may stay at `false`.
- `kubernetes.placement.podAntiAffinity` is refused unless `kubernetes.placement.spread` is
  `none`.
- `kubernetes.operator.image.registry` and `redundancy.sameHost` are gone and refused as
  unknown keys; the operator image is always behind `image.registry`.

## The Secret change

For each of the four Secret kinds the rule is one or the other, never both:

- **Material in the file** (`semp.adminPass`, `tls.cert` and `tls.certKey`, `image.user` and
  `image.pass`, `semp.additionalUsers`): this tool builds the Secret under a **derived name**:
  `<kubernetes.name>-admin`, `-tls`, `-image-pull` and `-additional-users`.
- **No material**: name a Secret that already exists in `kubernetes.secrets.<kind>.existing`
  (`credentials`, `tls`, `imagePull`, `additionalUsers`). It is only referenced, never read,
  written or deleted.
- **Both** is a load error naming the key.

The old keys `kubernetes.adminSecret`, `kubernetes.tlsServerSecret` and
`kubernetes.imagePullSecret` are still read, and **ignored by every command, `validate`
included, without a warning**. An old file that named a Secret and also held the material loads,
and the name it holds does nothing: the next deploy builds the Secret under the derived name and
the CR switches to it. Rolling restarts follow the usual rule of `updateStrategy`.

**A name-only old key is not carried over.** An old file that only names a Secret (for example
`tlsServerSecret: byo` with no `tls.cert` and `tls.certKey`) still loads, with no error and no
warning. The key does nothing, so the next deploy leaves that Secret out: the CR gets no TLS
block, and the broker runs without the Secret you named. Move such a key to
`kubernetes.secrets.<kind>.existing` by hand (`credentials`, `tls`, `imagePull` or
`additionalUsers`) before you deploy. This risk is accepted: the old keys are not refused.

**The old Secret stays behind in the cluster.** Nothing here deletes it. It keeps the namespace
from being offered for deletion, so delete it by hand once the broker runs on the new one and
nothing else uses it. To keep a Secret under a name of your own instead, drop the material and
name it in `kubernetes.secrets.<kind>.existing`.

## Converting a bash env file with `convert`

`solace-util convert` writes the new keys. Two mappings follow the changes above:

- **`KUBE`** becomes the client keys. `oc` becomes `cli: oc`; `kubectl --kubeconfig <file>`
  becomes `cli: kubectl` plus `contextFile`; `kubectl --context <name>` becomes `cli: kubectl`
  plus `context`. Anything else -- a wrapper such as `microk8s kubectl`, a path to the binary,
  other flags -- becomes `cli: kubectl` and a warning naming what was dropped.
- **A Secret name with the material behind it.** When the bash file has both the old Secret
  name and the password (`SOLBK_ADM_PASS`), `convert` writes the password as material
  (`semp.adminPass`) and warns that the old Secret stays behind in the cluster. This tool then
  builds the Secret under its derived name; delete the old one by hand when nothing uses it. A
  name with no material behind it is written as `kubernetes.secrets.<kind>.existing`.

`convert` re-reads and validates what it wrote, and says so when the result will not load. See
[configuration.md](configuration.md#migrating-from-the-bash-env-files-solace-util-convert).

## How to check the result

```
solace-util validate -e env/dev.yaml
```

`validate` reads the whole file. The shared check prints **every** problem it finds at once,
one per line, each with the key's full path and never its value; this tool's own rules then
stop at the first failure. Fix the list and run it again. Every other command needs only the
keys it uses, so a file can deploy-check clean here and still run `broker status` with fewer
keys.
