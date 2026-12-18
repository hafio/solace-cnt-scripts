# Configuration

> [!WARNING]
> **Not a supported Solace product.** `solace-util` was created by Solace
> Professional Services and is supported only by Solace Professional Services --
> not by Solace Support. For help with this tool, contact your Solace
> Professional Services representative rather than opening a Solace Support
> case. This notice covers this tool only, not the Solace PubSub+ Event Broker
> or the EventBroker Operator that it deploys and operates.

Every `solace-util` command reads one YAML env file. This document explains how that file is
found, how it decides which platform runs, and what every commonly-used key means.

**Do not assemble a file from the tables below -- start from one the binary writes:**

```
solace-util examples --platform kubernetes -o env/dev.yaml   # or docker, or podman
solace-util examples                              # every key, annotated
```

The three platform names give a minimal standalone file: only the keys that platform
cannot default, declaring only its own section. `full` is the fully annotated schema --
every key the loader accepts and the default each omitted one takes -- and is the same
text as [env/sample.yaml](../env/sample.yaml), which is generated from it. This document
explains the keys; those are the things you start from.

- [Choosing the env file](#choosing-the-env-file)
  - [Relative paths resolve against the env file, not the current directory](#relative-paths-resolve-against-the-env-file-not-the-current-directory)
  - [How the file is loaded](#how-the-file-is-loaded)
- [Which platform runs](#which-platform-runs)
- [The keys](#the-keys)
- [Scaling](#scaling)
- [Secrets](#secrets)
- [Replication](#replication)
- [The client keys are executable content](#the-client-keys-are-executable-content)
- [Keys from earlier releases](#keys-from-earlier-releases)
- [Migrating from the bash env files](#migrating-from-the-bash-env-files-solace-util-convert)

## Choosing the env file

Every command reads one YAML env file, selected with `-e`/`--env`. The value is an actual
**file name**, taken literally -- no extension is ever inferred, so `-e dev` and
`-e dev.yaml` name different files:

- A **bare file name** is searched in the base directory, then in `<base-dir>/env` -- so
  `-e dev.yaml` finds `./dev.yaml` if it exists, otherwise `./env/dev.yaml`. The first hit
  wins, which means a copy in the base directory **shadows** the `env/` copy of the same
  name. Every run echoes the file it resolved to (`:: env file: ...`, on stderr), so the
  winner is never a surprise.
- `--base-dir` replaces the current directory for both lookups (default: current directory).
- A value carrying a **directory component** is used exactly as typed and is *not* retried
  under `env/` or joined with `--base-dir` -- e.g. `-e ./configs/prod.yaml`,
  `-e ../shared/prod.yaml`, or an absolute path.
- The default name is `env.yaml`, so a bare `solace-util validate` looks for
  `./env.yaml` then `./env/env.yaml`. Neither is shipped; write one with
  `solace-util examples --platform <platform> -o env.yaml`.

When no candidate exists the error names every path that was tried.

Decoding is **strict**: an unknown or misspelled key is a hard error that names the key by
its full path and its line, and points at this page and [migration.md](migration.md), which
lists every key an earlier release spelled differently. A value of the wrong kind is named the
same way (`line 9: docker.network.ports takes a list`) and never echoed. A file that is not
YAML at all is reported as such -- and if it looks like a legacy bash env file, the error
points at `solace-util convert`
([below](#migrating-from-the-bash-env-files-solace-util-convert)).

A file written for an earlier release needs its keys moved by hand:
[migration.md](migration.md) has the old and new path of every one.

Rows marked *(step 2)* below are keys the loader checked from step 1 of the shared-module
adoption and that take effect on the generated artifacts from step 2. They all apply now. The
first deploy after upgrading redeploys, because the labels, the compose project name and the
deploy digest in the artifacts changed (see [migration.md](migration.md)).

### How the file is loaded

Every command reads the file in this order:

1. **Decode strictly**, as above.
2. **Resolve the `...Env` references** (see [Secrets](#secrets)).
3. **Fill this tool's defaults** -- the ones the tables below name.
4. **Expand a leading `~`** in every path key.
5. **The shared check.** The keys this tool shares with solmq-conn-util -- `image`,
   `timezone`, `extraHosts`, the client keys, the names, `network`, `resources`,
   `healthCheck`, `runAs`, `secrets`, the security contexts and `service` -- are checked by the
   shared module. It reports **every** problem at once, one line each under a line that counts
   them, each naming the key's full path and never its value.
6. **This tool's own rules**, which stop at the first failure.

Only `validate`, `deploy` and `generate` -- under `broker` and `operator`, and `validate` at
the top level -- read the **whole** env file and run steps 5 and 6 in full. **Every other
command needs only the keys it uses.** On Kubernetes a broker command such as `broker status`
needs `kubernetes.name` and `kubernetes.namespace` (an operator command needs neither). Such a
command does not ask for a key the file leaves out, but **every value the file holds is still
held to its grammar**: the shared check's problems on the values present, and this tool's own
rules for the values its artifacts carry -- the operator namespace, the update strategy, the
Service port names, the security ids, `secrets.tls.existing` and
`secrets.additionalUsers.existing`, the operator image, resources, storage sizes and watch
namespaces, and on docker and podman the data directory (which must be absolute), the node
names, the monitor's cpuset, the core-dump limit and the additional usernames. `broker remove`
and `operator remove` render the manifests they delete, so a value there is held to its
grammar as much as in `deploy`. What such a command skips is "state it", the rules across keys
and this tool's product rules. The guards on the client keys, the credential and host-path
character checks, `replication` and `broker.domainCerts` run for every command, and so does
the refusal of `extraHosts` on Kubernetes (see the table).

### Relative paths resolve against the env file, not the current directory

Every **host path** in the file -- `tls.cert`, `tls.certKey`, `tls.cas`,
`broker.cliScriptsDir`, `broker.hostDiagnosticDir`, `broker.domainCerts.dirs[].path`,
`broker.domainCerts.files{}` -- is resolved against **the directory
the env file itself was found in**, never against the directory the command was run from.
So `/srv/solace/env/prod.yaml` declaring `tls.cert: certs/tls.crt` means
`/srv/solace/env/certs/tls.crt`, whichever directory you drive it from. An absolute value
is left exactly as written.

The reason is not tidiness. A **podman** `Volume=` source with no leading separator is read
by podman as the name of a *named volume*, so a relative certificate path made podman
create an empty volume and mount it over the real certificate -- no error, unit starts,
broker starts, and TLS is not what you configured. systemd gives a unit no useful working
directory, so there was never a current directory that would have made the relative form
work.

Two fields deliberately do **not** follow the rule:

| Field | Why |
| --- | --- |
| `<docker\|podman>.dataDir` | **Required absolute** instead. It is the host side of a bind mount *and* what `broker remove --delete-data` empties (the directory itself stays), so quietly changing which directory that points at is not a fix. The starters already satisfy it: docker's `/opt/solace/data`, and podman's `~/solace/data`, which expands at load and sits where a rootless deploy can create it |
| `kubernetes.contextFile`, `replication.sites[].via.kubernetes.contextFile` | Expanded (a leading `~`) but never rebased: the cluster CLI reads it as `--kubeconfig`, relative to the directory you run the command from, exactly as it always has |

Host paths are also **character-checked**, and the rule is deliberately looser than the one
for the [client keys](#the-client-keys-are-executable-content): a path may carry a
backslash and a colon, because `C:\certs\tls.crt` is a real path and a command token has no
business carrying either. (A tilde is not part of that difference: both sides admit an
embedded one -- an 8.3 short name such as `C:\Users\RUNNER~1\...` -- and both expand a leading
one, see below.) What
a path may **not** carry is a `$` or a shell metacharacter (both container artifacts write
these values verbatim, and compose interpolates `$` across the whole document), whitespace
(a mount is written `source:target:options` on one line, so a space cannot be delimited), or
a control or invisible character, or a byte that is not valid UTF-8 (YAML cannot carry it, so
re-save the env file as UTF-8). The check runs on the value as you wrote it, before any
resolution.

**A leading `~` expands to your own home directory, in every path key, `kubernetes.contextFile`
included.** `~`, or `~/...`, or `~\...`, expands to `os.UserHomeDir()` -- the home directory of
field.** `~`, or `~/...`, or `~\...`, expands to `os.UserHomeDir()` -- the home directory of
whoever is **running this tool** -- before the relative-path rule above ever sees it, so the
expanded value is already absolute and is never joined onto the env file's directory. A tilde
anywhere else in the value is left alone, which is what keeps an 8.3 short name like
`C:\Users\RUNNER~1\...` working. `~someoneelse/...` (another user's home) is not supported and
is refused by name rather than guessed at. An unresolvable home directory is an error naming
the field, and so is a home directory whose own path carries whitespace or a character the
value's destination cannot carry.

There are no exceptions among the path keys -- the two in the table above included.
`dataDir` is still never *resolved* against the env file's directory, so a relative value is
still refused; a `~` one is not relative by the time the check runs. What each is checked for
does not change:

```yaml
podman:
  dataDir: ~/solace/data
kubernetes:
  contextFile: ~/solace/kubecontext
```

A `cli` key (`kubernetes.cli`, `docker.cli`, `podman.cli`) names one program, a bare name
found on `PATH` or an absolute path -- see
[the client keys](#the-client-keys-are-executable-content). A value such as `~/bin/oc` is
refused there: the tool expands a `~` in a path key, never in a program.

A `~` value is the one thing in this schema that does **not travel**. Every other host path
either is absolute or resolves against the env file's own directory, so the same file
describes the same deployment on any machine; a `~` resolves against whoever runs the
tool, so an env file carrying one means something different for each operator -- and if their
home cannot be resolved, or carries a space, it means a failed load. Write it out
in full in any file you share.

## Which platform runs

The command tree is flat and identical on every platform -- there is no `kubernetes`,
`docker` or `podman` subtree to type. The platform is a property of the deployment the env
file already describes, so it is resolved from that file rather than repeated on the
command line. Resolution happens in this order:

1. **`--platform <name>`**, if given. It accepts the canonical names `kubernetes`, `docker`,
   `podman`, or the abbreviations `kube`, `dk`, `pm`. Neither `k8s` nor `k8` is accepted, as
   an abbreviation or as a section name -- the platform goes by the product's own word. It
   must name a platform section the env file actually declares -- passing `--platform docker`
   against a file with no `docker:` section fails loudly rather than running against a
   platform the file never described.
2. **Otherwise the env file decides**, from whichever of the top-level `kubernetes:`,
   `docker:`, and `podman:` sections it declares:
   - **exactly one** -> used silently, and named in the preamble
     (`:: platform: docker (from ./dev.yaml)`)
   - **none** -> a loud error telling you to add one
   - **more than one** -> an interactive prompt listing them; a non-interactive run
     (piped, CI) fails loudly instead and tells you to pass `--platform`

An env file **must** declare its platform section even when every setting under it
defaults -- write `docker: {}` rather than leaving the section out. This matters because
docker and podman have no mandatory field of their own, so without the marker the file
would be indistinguishable from a kubernetes one that simply hasn't set any docker keys.

The tree itself is the union of every platform's commands, and it renders the same way
regardless of which platform an env file names -- `--help` and shell completion never load
one, so a command cannot appear or disappear depending on a file they have not read. A
command that does not apply to the platform a file resolves to says so in its help text
(for example "(kubernetes only)") and refuses at run time with a named error rather than
silently doing nothing.

## The keys

Minimum required (Kubernetes):

| Key | Purpose |
| --- | --- |
| `image.name` | Broker image repository: a lower-case path with **no registry host** (`solace/solace-pubsub-standard`). The host goes in `image.registry` |
| `image.tag` | Image tag: 1-128 letters, digits, `_`, `.` or `-`, not starting with `.` or `-`. A digest is not supported. Written quoted into the CR, so `10.10` stays a string rather than becoming the number 10.1 |
| `kubernetes.name` | Broker / custom-resource name |
| `kubernetes.namespace` | Target namespace |
| `kubernetes.storage.msgNodeSize` | Message-node PVC size, a Kubernetes quantity (`30Gi`; no sign or exponent). Mandatory unless `customVolumeMount` covers every node, which leaves nothing to provision |
| `kubernetes.storage.customVolumeMount.<primary\|backup\|monitor>` | Mount an EXISTING PersistentVolumeClaim for that node instead of provisioning one; the claim name is a DNS-1123 subdomain. Mutually exclusive with `kubernetes.storage.class` -- naming both is refused, since the CRD does not say which wins. All nodes in the redundancy group or none. **`broker remove --delete-data` never deletes these**: the volume may hold data that predates this broker, so it is reported and left for you |

`semp.adminPass` is not required on Kubernetes, unlike docker and podman: without it the CR
references `kubernetes.secrets.credentials.existing`, or names no admin Secret and lets the
operator generate one -- see [The admin Secret](#the-admin-secret). The admin username is
always `admin`, the broker's own name for the built-in account, and there is no key to change
it.

Common optional knobs:

| Key | Default | Purpose |
| --- | --- | --- |
| `redundancy.<primary\|backup\|monitor>.name` | this host's hostname (standalone containers only) | The broker's **routername**, and the container's hostname. Lower-case letters, digits, `-` and `.` only, as RFC 1123 host-name labels (a label may not start or end with `-`, or be empty): an upper-case letter is refused, never lowered. On docker/podman in HA all three are **mandatory**: each is the key of that node's entry in the group table every host renders (`redundancy_group_node_<name>_connectvia`), and a host knows its own name and no other machine's, so one it filled in itself would build a table the other two disagree with. In standalone it is optional -- there is one node, it is always this host, so the host's own OS hostname is used when the key is omitted, and the run says so; a hostname that breaks the rule above is refused and the key must be stated. Not read on Kubernetes, where the operator names the pods after `kubernetes.name` |
| `redundancy.enabled` | `false` | `true` = HA group (primary+backup+monitor); `false` = single standalone broker. HA provisions three brokers, so it must be asked for explicitly. The group's members live under `redundancy.<primary\|backup\|monitor>.<name\|addr>` and the key they authenticate with under `redundancy.psk` |
| `extraHosts` *(step 2)* | -- | docker and podman only: entries for the container's `/etc/hosts`, each `ip` (an IPv4 or IPv6 literal, or `host-gateway`, which podman accepts from 5.3) with a list of `hostnames`, each name once across the whole list. Written to docker's `extra_hosts` and podman's `AddHost=`. `AddHost=` needs podman 5.3: `validate` errors on a podman below 5.3 (the message ends "or remove extraHosts") and `deploy` warns and goes on; a podman version that cannot be read is a warning in both. **Refused at load on Kubernetes, by every command**: the operator's resource has no field for host entries, so the pods would never get them -- resolve the names in the cluster's DNS instead |
| `replication.*` | -- | A DR pair: two SEPARATE brokers, each message-VPN active at one site and standby at the other. Not `redundancy`, which is the three nodes of one HA group -- a replicated deployment usually has both, an HA group at each site. Omit the section entirely unless this broker replicates; see [Replication](#replication) |
| `image.registry` | docker.io | The registry host alone, with an optional `:port` (`registry.example.com:5000`); a path is refused here and goes in `image.name`. All `image.*` parts are held to the image-reference grammar at load, since each is written as-is into the quadlet unit, the compose file and the CR, where a newline or a space would add keys of its own |
| `kubernetes.storage.class` | cluster default | StorageClass for the broker PVCs, a DNS-1123 subdomain |
| `kubernetes.storage.monNodeSize` | `5Gi` | Monitor-node PVC size, a Kubernetes quantity like `msgNodeSize`. The monitor holds no message spool, so it needs far less than `msgNodeSize` |
| `kubernetes.serviceAccount` | none | ServiceAccount the broker pods run as, a DNS-1123 subdomain. Unset lets the operator use the namespace default |
| `kubernetes.updateStrategy` | `automatedRolling` | `automatedRolling` or `manualPodRestart` |
| `kubernetes.cli` | `kubectl` | The cluster CLI program: any single program, a bare name found on `PATH` or an absolute path, such as `oc`, `microk8s.kubectl` or `/opt/bin/kubectl`. It is run directly, never through a shell, with the arguments `kubectl` takes, and the tool says when it is neither `kubectl` nor `oc`. It takes no arguments of its own: a wrapper such as `microk8s kubectl` is a single program only when something on `PATH` is named that way. A privilege-escalation wrapper is refused -- see [The client keys are executable content](#the-client-keys-are-executable-content) |
| `kubernetes.contextFile` | -- | The kubeconfig file, passed to the CLI as `--kubeconfig`. A leading `~` expands to the home directory of the user running the tool |
| `kubernetes.context` | -- | A context of that file, passed as `--context` |
| `docker.cli` | `docker` | The engine program, held to the same rules as `kubernetes.cli` and run with `docker`'s arguments; the tool says when it is not `docker`. A program that is not `docker` must accept the same arguments |
| `docker.compose` | `plugin` | `plugin` (`docker compose`, the default) or `standalone` (the v1 `docker-compose` binary, for a host that carries only that). The compose file goes to it on stdin (`-f -`), with `--project-directory` set to the env file's directory, and is never written to disk. `standalone` has no `--context` flag, so it cannot be combined with `docker.context` |
| `docker.context` | -- | The docker context every docker and compose command runs against, passed as `--context` |
| `docker.projectName` *(step 2)* | `solace-event-brokers` | The compose project name: lower-case letters, digits, `_` and `-`, starting with a letter or digit. Written as the compose file's `name:`. An earlier build derived the project from `docker.name`, lower-cased with anything outside `[a-z0-9_-]` folded to `-`, so **take the old project down first** -- see [migration.md](migration.md#before-you-start-take-the-old-compose-project-down) |
| `<docker\|podman>.restart` *(step 2)* | `always` | The restart policy, written to the compose file or the quadlet unit. docker: `no`, `always`, `unless-stopped` or `on-failure`; podman: `no`, `on-success`, `on-failure`, `on-abnormal`, `on-watchdog`, `on-abort` or `always` |
| `<docker\|podman>.imagePullPolicy` *(step 2)* | `missing` | When the engine pulls the image, written to the compose file or the quadlet unit. docker: `always`, `missing`, `never`, `daily`, `weekly` or `if_not_present`; podman: `always`, `missing`, `never` or `newer` |
| `<docker\|podman>.runAs` | the image's own user | The `uid:gid` the container runs as, numbers only. The word `default` says the same as leaving it out: this tool's default, which is `1000001:0` on docker and rootful podman and `1000:0` on rootless podman. Replaces `container.runUser`, which also took names |
| `<docker\|podman>.readOnlyRoot` *(step 2)* | `false` | `true` or `false`. This tool supports no read-only root file system, so `true` is refused at load by every command, naming the key: remove it or set `false` |
| `<docker\|podman>.dataDir` | `/opt/solace/data` | **Absolute** host directory bind-mounted as the broker's data, below the file system root (`/` is refused, however it is spelled), and in a Windows form (a drive letter, a leading `\`) only on Windows, and held to the grammar of the file that carries it (compose for docker, the quadlet unit for podman): a `:` after the root, and on podman whitespace, `$`, a quote or a backtick, are refused; also what `broker remove --delete-data` empties (the directory itself stays). See [above](#relative-paths-resolve-against-the-env-file-not-the-current-directory) |
| `<docker\|podman>.healthCheck.enabled` | `false` | Adds an engine health check polling the broker's own `/health-check/readiness` on port 5550 every 5s, so `docker ps` and podman's auto-restart see readiness rather than liveness. Needs broker **10.26 or later** and a version-numbered `image.tag`; set `healthCheck.cmd` to supply your own probe instead (which skips the version check). A custom probe runs inside the container under `no-new-privileges`, so it cannot use `su`, `sudo` or a setuid helper -- see [What the broker cannot gain](operations.md#what-the-broker-cannot-gain). It may not have an empty argument, a control or invisible character, or a byte that is not valid UTF-8; on **podman** a token may not hold whitespace or a shell character either (load refuses it, naming `podman.healthCheck`), because the unit carries the probe as one command line. Its `interval`, `timeout` and `startPeriod` are **whole seconds** (`5s`, `1m30s`; `1.5s` and `500ms` are refused): `startPeriod` may be `0s`, the other two must be above zero, and `retries` is 1 or more. Container-only by design -- on Kubernetes the operator already probes the pods |
| `kubernetes.secrets.tls.existing` | -- | Name of a TLS Secret that already exists. Naming it **is** what enables the CR's TLS block when this file holds no certificate; with `tls.cert`/`tls.certKey` set the Secret is built by this tool as `<kubernetes.name>-tls` and naming one as well is an error -- see [Bring your own TLS Secret](#bring-your-own-tls-secret). The cert/key files themselves stay platform-neutral under `tls.*` |
| `tls.cert` / `tls.certKey` | -- | The server certificate and its private key, as two separate host files. **Inseparable on every platform**: setting one without the other is refused at load, in both directions. On docker and podman the broker reads the certificate as ONE file containing the key, the certificate, then the `tls.cas` chain, and this tool builds that file from them. Kubernetes takes them as two keys in a Secret and lets the operator assemble them -- a Secret carrying only `tls.crt` is one the broker cannot start a listener over |
| `tls.cas` | -- | The CA chain the broker presents after its server certificate -- intermediates first, in the order listed. Part of the server certificate on every platform: appended to the docker/podman secret, to the Kubernetes TLS Secret's `tls.crt`, and to what `broker configure server-certs` loads, and covered by the certificate's digest, so a renewed CA is noticed like a renewed certificate. **Not** trusted CAs: those are `broker.domainCerts`, which `broker configure domain-certs` loads |
| `<docker\|podman>.name` | `solace` | The container's name, and the stem of every derived name (the podman unit and service, the host-side secret names). A DNS label: lower-case letters, digits and `-`, starting with a letter or digit, at most 63 characters. A name that YAML would read as a boolean or number (`yes`, `off`, `0123`) is legal here and quoted in the generated compose file, so it stays the string you wrote. The compose **project** name is a separate key, `docker.projectName` (above) |
| `podman.cli` | `podman` | The program of this tool's own podman calls: secrets, inspect, logs, ps and the version check. Held to the same rules as `kubernetes.cli`; the tool says when it is not `podman`. It must be the same file as the podman systemd runs the unit with (the quadlet generator's own): a secret this tool creates is not seen by the other podman unless both share a store. Deploy checks it after the unit is written and systemd reloaded, and before any secret is created or anything started; a different file, or a program systemd does not print, refuses the deploy naming both. The certificate update (`broker configure server-certs`) runs the same check before writing its secret. A preview skips the check |
| `podman.rootful` | `false` | Which podman this file deploys. **Rootless is the default**: omit the key (or `false`) for the unit under `$XDG_CONFIG_HOME/containers/systemd` (else `$HOME/.config/containers/systemd`) loaded by `systemctl --user`, `runAs` defaulting to `1000:0`, and ownership applied through `podman unshare`. `true` asks for the **rootful** engine -- the unit under `/etc/containers/systemd`, the system systemd, `runAs` `1000001:0` -- and needs root. The unit directory follows from this key and is not a setting of its own; a rootless one is worked out when the file loads, so a relative `XDG_CONFIG_HOME` or a home directory that cannot be resolved is a load error (exit 2). **Declared, then checked against the account you run as**: every podman command except `generate` refuses when they disagree -- `rootful: true` as an ordinary user (it needs root), or root **without** it (rootful is never assumed; run as the rootless user itself, without `sudo`) -- so a mistyped `sudo` is a refusal rather than a second, rootful deployment. `generate` is exempt because one file must render one artifact from any account. See [Rootless podman prerequisites](operations.md#rootless-podman-prerequisites) |
| `kubernetes.secrets.imagePull.existing` | -- | Name of an image-pull Secret that already exists; the CR references it and nothing here builds or deletes it. With `image.user`/`image.pass` set (or their `*Env` equivalents) this tool builds the Secret instead, as `<kubernetes.name>-image-pull`, applies it alongside the operator's fixed-name `regcred`, and removes both on teardown; naming one as well is an error. With neither, the CR names no pull Secret. docker and podman use the credentials for `<command> login`, having no operator and no `regcred` |
| `kubernetes.imagePullPolicy` | `IfNotPresent` | `Always` \| `IfNotPresent` \| `Never` |
| `kubernetes.secrets.credentials.existing` | -- | Name of a Secret that already exists and holds the broker's admin credentials, which the CR's `adminCredentialsSecret` references. With `semp.adminPass` set this tool builds `<kubernetes.name>-admin` instead and naming one as well is an error; with neither, the operator generates `<kubernetes.name>-pubsubplus-admin-creds`. See [The admin Secret](#the-admin-secret) |
| `kubernetes.secrets.additionalUsers.existing` | -- | Name of a Secret that already exists and carries the additional users' credentials; with `semp.additionalUsers` set this tool builds `<kubernetes.name>-additional-users` instead |
| `kubernetes.resources.memory` | the tier's memory | Message-node pod memory, a Kubernetes quantity (`3410Mi`, `4Gi`), at least the tier's memory (see [Scaling tiers](#scaling-tiers)). Replaces `kubernetes.msgNode.mem`. There is no cpu key: CPU is fixed by `scaling.maxConnections` |
| `kubernetes.service.type` | `LoadBalancer` | `ClusterIP`, `NodePort` or `LoadBalancer`: the broker Service's type |
| `kubernetes.service.loadBalancer.ip` / `.ipPool` | -- | The MetalLB requested address and address-pool name; allowed only with type `LoadBalancer`. `ip` is one IP address, or for a dual-stack Service one IPv4 and one IPv6 address joined by a comma, as MetalLB's `loadBalancerIPs` annotation reads it; `ipPool` names an IPAddressPool, a DNS-1123 subdomain |
| `kubernetes.service.annotations` | -- | A map of extra Service annotations; key and value are quoted for you. An empty key is refused |
| `kubernetes.placement.spread` *(step 2)* | `preferred` | `none`, `preferred` or `required`: how the built-in one-broker-per-host spread is asked for: `none` writes no built-in anti-affinity term, `preferred` writes a preferred term weighted by `antiAffinityWeight`, `required` writes a required term (which has no weight). `kubernetes.placement.podAntiAffinity` is refused unless `spread` is `none`, since the spread is the built-in anti-affinity term. |
| `kubernetes.placement.antiAffinityNamespaces` | `kubernetes.namespace` | The namespaces the built-in spread term looks in for other brokers, each a DNS-1123 label |
| `kubernetes.placement.nodeAffinity` | -- | `preferred` (weighted terms, each a `match` list) and `required` (one `match` list) of node-label expressions: a `key`, an `operator` (`In`, `NotIn`, `Exists`, `DoesNotExist`, `Gt` or `Lt`, held to that list by every command, since the CR writes it bare) and `values` (required by `In`, `NotIn`, `Gt` and `Lt`) |
| `kubernetes.operator.namespace` | `pubsubplus-operator-system` | Namespace the cluster-scoped EventBroker Operator is installed to and addressed in. Two rules, neither of which asks the cluster: use this when set, otherwise the fixed default `operator deploy` installs to. So every operator command resolves the SAME namespace, and this tool never searches a cluster to find one -- an unanchored name match could resolve to another team's operator. It is also the ONLY namespace the installed operator is looked for in when the identity may not list Deployments cluster-wide, so with such an identity set it to where an existing operator runs (see [Bringing up a fresh cluster](operations.md#bringing-up-a-fresh-cluster)). Stays optional; most deployments never set it |
| `kubernetes.operator.image.name` / `.tag` | `solace/pubsubplus-eventbroker-operator`; `1.4.2` | The operator image `operator deploy` installs, in two parts. The operator states no registry of its own (`kubernetes.operator.image.registry` is an unknown key): the image is always `image.registry` followed by the name and tag, or the name and tag alone when `image.registry` is empty, and the operator's `regcred` Secret carries the `image.*` account. A tag starting `sha256:` is written as a digest reference |
| `kubernetes.operator.watchNamespaces` | `""` | Comma-separated namespaces the operator watches, each a DNS-1123 label. `operator deploy` unions it with what the installed operator already watches (for an identity that may not list Deployments cluster-wide, an operator in `kubernetes.operator.namespace`), and adds `kubernetes.namespace` unless `watchBrokerNamespace: false`; `false` with an empty list watches every namespace |
| `kubernetes.operator.resources.cpu` / `.memory` | `500m` / `512Mi` | The operator container's limits, Kubernetes quantities (no sign or exponent). These four operator keys are substituted into the operator bundle as-is, so each is checked at load |
| `semp.additionalUsers` | -- | Extra CLI (management) users, each `{username, accessLevel, password\|passwordEnv}` with `accessLevel` one of `none`, `read-only`, `mesh-manager`, `read-write`, `admin`. Created at boot on every platform. The username starts with a lower-case letter, then lower-case letters, digits, `-` and `.`, 1-32 characters in all; on Kubernetes it may not contain `.` or `-` either, because the credentials ride the pod environment there and the kubelet drops variables whose names are not identifiers. See [Extra CLI users differ by platform](operations.md#extra-cli-users-differ-by-platform) |
| `semp.adminPassEnv` (and every other `*Env`) | -- | Name of an environment variable holding the secret, instead of the value itself. See [Secrets](#secrets) |
| `timezone` | -- | Broker timezone, all platforms (the CR's `timezone` and the containers' `TZ`). Omitted keeps the image default. Checked at load: an IANA name such as `Europe/London` or `Etc/GMT+8`; invalid UTF-8, a control or invisible character, whitespace, a quote, a `$` or another shell character is refused |
| `broker.cliScriptsDir` | `cli` | Host folder `broker perform cli-script` and `shell-script` read scripts from -- the only place they look. A script is named by its bare file name and must exist here; a path is refused and the current directory is never searched. Relative to the env file's directory, so for `env/dev.yaml` the default is `env/cli` |
| `broker.hostDiagnosticDir` | `diag-configs` | Host folder `broker perform gather-diagnostics` writes its bundle to |
| `broker.productKeys` | -- | The Solace licence keys `broker configure product-keys` applies. Strings, not paths |
| `broker.domainCerts` | -- | CA certificates `broker configure domain-certs` loads: `dirs`, a list of directories walked one level deep, plus `files`, explicit `CA-NAME: full host path` entries. Neither is defaulted, so an env file configuring neither is a no-op. A `files` key is checked at LOAD against the same charset and 64-character cap a directory-derived name meets by construction, and an entry with no path is refused there too. The directory WALK waits for the command, since a directory absent from this machine must not fail a `deploy` that never touches certificates. See [operations.md](operations.md#post-deployment-configuration-order) |
| `kubernetes.securityContext` | -- | `runAsUser` and `fsGroup` for the pod: both or neither, each a whole number in plain decimal digits, or the word `default` on both. A pair left unset (both ids) is written as `1000001` (user) and `1000002` (group and `fsGroup`), in each of the two blocks separately, so an unstated file gets both blocks. The word `default` on a pair writes no block for it, leaving the ids to the cluster: **OpenShift users write `default`**, since the cluster's security context constraint assigns the ids. `0` is refused: the operator would read it as its default, and it never meant root. The value is written into the CR unquoted, where `010` would be read as 8 and a newline as extra YAML, hence the strictness |
| `kubernetes.containerSecurity` | -- | `runAsUser` and `runAsGroup` for the broker container, with the same rule (unset ids filled with `1000001` and `1000002`, `default` writing no block). `readOnlyRootFilesystem` is not a key: a read-only root filesystem is not supported, so it is an unknown key (see [migration.md](migration.md)). The CR has no `privileged` or `allowPrivilegeEscalation` field, so a rendered CR shows neither; the bundled operator 1.4.2 pins `privileged: false`, `allowPrivilegeEscalation: false`, `runAsNonRoot: true`, `capabilities: drop: [ALL]` and `seccompProfile: RuntimeDefault` on the broker container itself -- which makes the operator version part of the security posture, see [container-security.md](container-security.md) |
| `kubernetes.service.ports` | -- (the operator's default) | The broker Service's ports, a list of `{name, port, targetPort, protocol}`: `port` is the Service's, `targetPort` the container's (unset: the same), `protocol` `TCP` (the default) or `UDP`. Every entry needs a `name` of at most 15 characters, which the operator copies to the broker container's port; two entries may not share a container port, and the shared check refuses two Service ports with the same port and protocol. **Unset, the CR carries no `service.ports`**, so the installed operator's own default list applies -- for the bundled operator, the 17 ports `solace-util examples` shows commented out, SSH on 2222 among them. A list you set REPLACES that default whole, so keep `tcp-ssh` if you want CLI over SSH; an empty list is the same as unset |
| `scaling.*` | see [Scaling](#scaling) | Broker sizing, applied on every platform -- the CR's `spec.systemScaling` on Kubernetes, container environment variables on docker and podman |
| `scaling.maxConnections` | `100` (Kubernetes) / `1000` (container) | The Solace scaling tier. Fixes how many cores the broker gets and defaults its memory on every platform -- see [Scaling tiers](#scaling-tiers) |
| `<docker\|podman>.resources.memory` | the tier's memory | Container memory limit, in docker's and podman's own `b\|k\|m\|g` suffix (not Kubernetes' `Mi`/`Gi`; a number without a unit is refused), at least the tier's memory (see [Scaling tiers](#scaling-tiers)). Podman's unit carries it as `PodmanArgs=--memory=`, not quadlet's `Memory=` key, which needs podman 5.5 |
| `<docker\|podman>.resources.cpuset` | `0-(cores-1)` from the tier | WHICH host cpus the MESSAGING nodes may use -- `cpuset:` in the compose file, `PodmanArgs=--cpuset-cpus=` in the quadlet unit. A list or range of cpu ids (`0-3`, `0,2,4`) naming EXACTLY as many cpus as the tier sizes the broker for; which ones is yours. There is no `resources.cpu` key on docker or podman: it is an unknown key |
| `<docker\|podman>.resources.monitorCpuset` | `0` | WHICH host cpu the HA monitor runs on. Exactly one id: the monitor gets a fixed 1 cpu and 2g whatever the tier, since it arbitrates quorum and carries no spool |
| `<docker\|podman>.ulimits.core` | `-1` | The core-dump size limit: `-1` for unlimited -- Solace's recommendation, so a crash can be diagnosed -- or a size in bytes as a plain whole number. A dump is a copy of the broker's memory, credentials included, so `0` is the setting for a host where none may reach disk; whether one is written at all is still the host's `kernel.core_pattern`. Rendered as `core:` in the compose file and as both `Ulimit=core=` and `LimitCORE=` in the quadlet unit. The one tunable limit: `nofile` and `memlock` stay fixed |
| `<docker\|podman>.network.mode` | -- (project network; podman `private`) | Every word is written as stated. Docker: `bridge`, `host` or `none`. Podman: `private`, `bridge`, `pasta`, `slirp4netns`, `host` or `none`. **Unset** is the project network on docker and `private` on podman, and the loader fills no default. A written `bridge` is docker's shared bridge, and on rootless podman it is podman's bridge. **`bridge` publishes `network.ports` and nothing else**, and `host` and `none` publish no ports at all (a `network.ports` list beside them is refused at load). Earlier builds defaulted to `host`, so a file that relied on that must now say `mode: host` or list `network.ports` -- see [the upgrade note](operations.md#what-the-broker-cannot-gain). `host` is an opt-in widening ([container-security.md](container-security.md), rule 1): the container shares the host's network namespace and every broker listener binds directly on the host's interfaces -- SEMP on 8080 (and 1943 with TLS), SMF on 55555, SSH on 2222 and the rest of the image's defaults -- so what can reach the broker is decided by the host firewall, not by this file. Either way the container listens only on unprivileged ports (8008/1443/1943 rather than 80/443/843), which is what lets it run as a non-root user. |
| `<docker\|podman>.network.ports` | -- (publishes nothing) | What `bridge` publishes, never defaulted: with no list nothing is published on the host's interfaces, so other machines cannot reach the broker -- though containers on the same engine network, and on a rootful engine the host itself, still can at the container's own address. This tool reaches its own broker through `<runtime> exec`, which needs no published port; only an HA primary's calls to its backup do. Each entry is `host:container`, optionally bound to one address (`127.0.0.1:8080:8080`, `[::1]:8080:8080`) and suffixed `/tcp` or `/udp`; either side may be a `lo-hi` range, and a container range needs a host range of the same size. A bare port or range with no address (`8080`, `8300-8302/tcp`) is the same port on both sides, and the artifact writes it with both sides (`8080:8080`), since an engine handed it bare would publish it on a random host port; an entry with both sides is written as given. Checked in either mode, since each entry is written into the quadlet unit and the compose file. An HA member on bridge publishes its redundancy ports itself -- 8300-8302, 8741 and 55555 -- and, for `broker perform redundancy-test`, the backup's SEMP port (8080, or 1943 with TLS) must be reachable from the primary ([operations.md](operations.md#docker-and-podman-mechanics)). Binding a port to `127.0.0.1` keeps it off the network |

The `broker.*` keys sit at the top level rather than under `kubernetes.*` because every
platform runs these same post-deployment steps identically. `cliScriptsDir`,
`hostDiagnosticDir` and every `domainCerts` path are **host** paths and resolve against
the env file's directory
([above](#relative-paths-resolve-against-the-env-file-not-the-current-directory)) --
`cliScriptsDir` is also the only folder the script commands read, so the file name you give
`cli-script` or `shell-script` is looked up there and nowhere else;
`productKeys` holds licence strings and is never treated as a path.


## Bring your own TLS Secret

`kubernetes.secrets.tls.existing` and `tls.cert`/`tls.certKey` answer different questions --
what the Secret is CALLED, and what it is built FROM. Which of them you set decides who
owns the Secret, and whether there is one at all:

| `tls.cert` + `tls.certKey` | `kubernetes.secrets.tls.existing` | What happens |
| --- | --- | --- |
| set | unset | This tool builds the `kubernetes.io/tls` Secret from those files under the derived name `<kubernetes.name>-tls`, `broker generate` prints it ahead of the CR, `broker deploy` applies it (offering to restart a running broker when the certificate changed), `broker configure server-certs` rotates it and hot-swaps the certificate over the CLI with no restart, and `broker remove` deletes it |
| set | set | Refused at load: a Secret is either built from this file or already there, never both |
| unset | set | The Secret must already exist -- created by hand, by cert-manager, or by anything else. The CR references it by name and nothing here reads, applies, rotates or deletes it. `broker remove` leaves it alone, and the namespace gate counts it as someone else's |
| unset | unset | No TLS Secret and no `tls` block in the CR: the broker serves no TLS from a Secret |

Set the pair or neither: one without the other is refused, because the Secret carries both
keys and a Secret with only `tls.crt` in it is one the broker cannot start a listener over.
The name is always derived when the files are set, so the certificate always has a Secret to
land in and a `tls` block to reach the broker through.

`broker validate` states which of them it is, and whether the name was derived, so a
missing Secret is not first discovered by a pod that will not mount.

**`tls.certPassphrase` is docker/podman only.** The CRD's `spec.tls` carries only
`serverTlsConfigSecret`, `certFilename`, `certKeyFilename` and `enabled` -- there is no
passphrase field and no Secret key the operator reads one from. On Kubernetes, supply an
unencrypted key or decrypt it into the Secret yourself; `broker validate` warns when the
key is set.

## The admin Secret

The broker CR's `adminCredentialsSecret` names the Secret holding the broker's admin
password. `semp.adminPass` and `kubernetes.secrets.credentials.existing` decide which one it
is, and who owns it -- the same states the TLS and image-pull Secrets have:

| `semp.adminPass` | `kubernetes.secrets.credentials.existing` | What happens |
| --- | --- | --- |
| set | unset | This tool builds the Secret under the derived name `<kubernetes.name>-admin`, with the monitor password and pre-shared key when those are set; `broker generate` prints it, `broker deploy` applies it and `broker remove` deletes it |
| set | set | Refused at load: material and an existing Secret for one kind is never both |
| unset | set | The Secret must already exist with the key `username_admin_password`. The CR references it and nothing here builds, applies or deletes it |
| unset | unset | The CR names no admin Secret. The operator generates `<kubernetes.name>-pubsubplus-admin-creds` with a random password, owns it, and deletes it with the broker |

The same rule holds for the TLS, image-pull and additional-users Secrets: **material in this
file builds a Secret under a derived name** (`<kubernetes.name>-admin`, `-tls`, `-image-pull`,
`-additional-users`); **no material and an `existing` name references that Secret**; both for
one kind is an error. The old keys `kubernetes.adminSecret`, `tlsServerSecret` and
`imagePullSecret` are still read but ignored by every command, without a warning: a file that
still carries one loads, and the name it holds does nothing -- see
[migration.md](migration.md#the-secret-change).

Without `semp.adminPass`, `broker perform semp-login-check` reads the password back from
whichever Secret the broker uses, which needs `get secrets` in the namespace.

Four combinations are refused at load:

- **`semp.monitorPass` or `redundancy.psk` without `semp.adminPass`.** Both are entries of the
  Secret this tool builds from the admin password, and without one it builds none. A
  referenced Secret, or one the operator generates, is never written to. Drop the key and the
  operator generates its own, or set `semp.adminPass`.
- **`kubernetes.secrets.credentials.existing` in the operator's own names for this broker**
  (`<kubernetes.name>-pubsubplus-...`). The operator owns those Secrets and deletes them with
  the broker. Copy one under a name of your own and name the copy.
- **Two Secrets the CR names resolving to one name**, for example
  `kubernetes.secrets.tls.existing: dev-broker-admin` beside a derived admin Secret. One Secret
  cannot carry both sets of keys.
- **Material and an `existing` name for one kind** -- `semp.adminPass` with
  `kubernetes.secrets.credentials.existing`, `tls.cert` with `kubernetes.secrets.tls.existing`,
  and likewise for image-pull and additional users.

**The broker reads its admin password once, on a fresh data volume.** Solace applies the
password key only when a broker boots with no database; changing the Secret later changes
nothing in the broker. That matters most in the last state. `broker remove` keeps the data
by default but takes the operator's generated Secret with the broker, so a later deploy onto
that data would get a new random password the broker ignores -- in HA the standby and monitor
pods would never become Ready, and nothing would hold the working password. So:

- `broker validate` shows the state, and warns in the last one.
- `broker remove` in the last state says where the password is and how to copy it first --
  or, when the running broker's CR still names an admin Secret this env file dropped, that
  the Secret stays in place and how to keep using it.
- `broker deploy` in the last state refuses when an earlier broker's data PVCs are still in
  the namespace, or when the running broker's CR names an admin Secret that the new one would
  drop. Set `semp.adminPass` to the broker's password, or
  `kubernetes.secrets.credentials.existing` to a Secret
  holding it. The check reads this broker's CR and its own data claims by name, so it needs
  only `get` on `pubsubpluseventbrokers` and `persistentvolumeclaims` in the namespace, and
  neither read is probed first: a read is not a requirement. A refused `get` on the CR is
  not fatal -- the data check decides, and the deploy's own apply is what needs that grant;
  a refused `get` on the claims is a warning that the data was not checked, and the deploy
  goes on -- set `semp.adminPass` first if an earlier broker's data may still be there. Claims under a custom volume mount are not checked, since they exist
  before a first deploy.

**The derived name moves an old Secret.** Earlier builds could name the admin Secret
(`kubernetes.adminSecret`, defaulting to `solace-admin-secret`). Material in the file now always
builds `<kubernetes.name>-admin`: the next deploy builds that Secret and the CR switches to it --
under `updateStrategy: automatedRolling` the operator rolls the pods, while `manualPodRestart`
waits for `broker restart` -- and the old Secret stays behind, where it keeps the namespace
from being offered for deletion. Delete it by hand after the redeploy. To keep using a Secret
under a name of your own instead, drop `semp.adminPass` and name it in
`kubernetes.secrets.credentials.existing`.


## Scaling

Every key under `scaling` applies to every platform. Only the delivery differs: Kubernetes
writes them into the broker CR's `spec.systemScaling`, while docker and podman pass them to
the container as environment variables under the broker's own setting names. One env file
therefore sizes the same broker whichever platform runs it.

**Every setting is settable under either spelling.** The `scaling` key column below is the
schema's own friendly name; the destination column is the broker setting this tool emits for
it, which is *also* a legal key in the env file -- `system_scaling_maxconnectioncount: 1000`
works exactly like `maxConnections: 1000`. Both write the same value. Setting the same
setting under both spellings at once fails to load, naming both keys -- a file that could
hold a contradiction is worse than one that refuses it.

| `scaling` key | Broker setting (container env var / CR field) |
| --- | --- |
| `maxConnections` | `system_scaling_maxconnectioncount` |
| `maxQueueMessages` | `system_scaling_maxqueuemessagecount` |
| `maxKafkaBridge` | `system_scaling_maxkafkabridgecount` |
| `maxKafkaConnections` | `system_scaling_maxkafkabrokerconnectioncount` |
| `maxBridges` | `system_scaling_maxbridgecount` |
| `maxSubscriptions` | `system_scaling_maxsubscriptioncount` |
| `maxGuaranteedMsgMB` | `system_scaling_maxguaranteedmessagesize` |
| `maxSpoolUsageMB` | `messagespool_maxspoolusage` (now the same name on every platform) |

Every destination name above is the name BOTH platforms use: the key inside the CR's
`spec.systemScaling`, and the environment variable on docker and podman. That is a constraint
rather than a coincidence, and it has a limit worth knowing -- a systemd `Environment=` name
may contain only letters, digits and underscores, so a broker setting spelled with a hyphen
cannot reach a container this way and could not be added to the table above as it stands.

A key that is neither a friendly name nor a destination name -- a typo, or a real broker
setting this tool does not map (`system_scaling_maxtransactedsessioncount`, say) -- fails to
load exactly as an unknown key does anywhere else in this schema. `cpu` and `messagingNodeCpu`
are refused by name for a different reason: `scaling.cpu` is fixed by the `maxConnections`
tier and derived, so there is no key for it under either spelling (see Scaling tiers, below).
`<docker|podman>.resources.cpuset` is not an exception to that: it says WHICH cpus, not how
many, and it takes its own default from the same tier.

Defaults are identical across platforms except `maxConnections` (100 on Kubernetes, 1000 on
containers) and `maxSpoolUsageMB` (10000 on Kubernetes, 100000 on containers).
`maxGuaranteedMsgMB` must be `10` or `30`, the only sizes the broker accepts (30 needs broker
10.25.1 or later); any other value fails to load.

### Scaling tiers

`scaling.maxConnections` is the Solace scaling tier, and it decides how much CPU the broker
gets on all three platforms. The **amount** is not configurable: sizing a broker by connection
count and then sizing its CPU independently is how a 200k-connection broker ends up on two
cores. The two platforms express it differently -- Kubernetes gets a CPU limit in the CR,
docker and podman get a **cpuset**, the host cpus the container may run on -- and which cpus
those are is yours to change. Memory is the tier's default and its floor: you may raise it,
never lower it. Storage is untouched by the tier.

| `scaling.maxConnections` | CPU cores (fixed) | Container `cpuset` default | Memory default (Kubernetes / container) |
| --- | --- | --- | --- |
| `100` (Kubernetes default) | 2 | `0-1` | `3410Mi` / `3410m` |
| `1000` (container default) | 2 | `0-1` | `6898Mi` / `6898m` |
| `10000` | 4 | `0-3` | `12435Mi` / `12435m` |
| `100000` | 8 | `0-7` | `30925Mi` / `30925m` |
| `200000` | 12 | `0-11` | `52581Mi` / `52581m` |

The value must be **exactly** one of those five. A value between tiers is rejected rather
than rounded, because Solace publishes no sizing for it. Raise memory with
`kubernetes.resources.memory` (a Kubernetes quantity, `Mi`/`Gi`) or
`<docker|podman>.resources.memory`
(docker's and podman's own `b|k|m|g` suffix -- the engines reject `Mi`, so the two spellings
are not interchangeable and the loader says so). A stated memory below the tier's is refused
at load, compared in bytes whatever the unit, naming the key, the tier and the least it takes:
raise it, or leave the key out to take the tier's default. This is the full check's rule
(`validate`, `deploy`, `generate`); every other command needs only the keys it uses. Override
which cpus with
`<docker|podman>.resources.cpuset`.

Docker and podman carry the tier's caps in the generated compose file (`cpuset:`,
`mem_limit:`) and quadlet unit (`PodmanArgs=--cpuset-cpus=`, `PodmanArgs=--memory=`), including a
**rootless** quadlet, whose user slice gets the cpuset controller from the `Delegate=` line
in the drop-in [its rlimits already need](operations.md#the-limits-the-container-actually-gets).
Either way an existing container deployment needs a full
**redeploy** -- not just a restart -- to pick up a changed cap.

**The monitor host is sized separately**, and not from the tier at all: it arbitrates
quorum, carries no message spool and routes no traffic, so it gets a fixed **1 cpu and
2g** on docker and podman however large the tier is. Only WHICH cpu is yours to set
(`<docker|podman>.resources.monitorCpuset`, default `0`); the count is fixed. Kubernetes
is unaffected -- the operator sizes the monitor pod there, and this tool sets only its
`monitorNodeStorageSize`.

The container `nofile`, `memlock` and shared-memory limits are **not** tunable: the broker
needs one specific value for each, so this tool emits them and checks the host can grant
them -- see [The limits the container actually gets](operations.md#the-limits-the-container-actually-gets).
`core` is the exception: `<docker|podman>.ulimits.core` defaults to unlimited and
can be lowered, down to `0` for no dumps at all.
A rootless podman host has further prerequisites, all checked and refused rather than fixed:
see [Rootless podman prerequisites](operations.md#rootless-podman-prerequisites). The mode
itself is declared (`podman.rootful`, default rootless), then checked against who runs the command.

## Secrets

Every secret field takes either the value itself or -- through a sibling `*Env` key --
the **name of an environment variable** to read it from. Setting both is an error, and so
is naming a variable that is unset or empty: the load fails naming the key and the
variable rather than deploying a broker with a blank password. That is the full check's
rule (`validate`, `deploy`, `generate`). Every other command needs only the keys it uses,
so there an unset variable leaves its field empty: a command that does use the value fails
when it reaches it, naming the `*Env` key, and `remove` still counts a `*Env` key as the
material stated, so it deletes the Secret `deploy` built from it.

| Value key | Reference key |
| --- | --- |
| `semp.adminPass` | `semp.adminPassEnv` |
| `semp.monitorPass` | `semp.monitorPassEnv` |
| `semp.additionalUsers[].password` | `semp.additionalUsers[].passwordEnv` |
| `tls.certPassphrase` | `tls.certPassphraseEnv` |
| `image.pass` | `image.passEnv` |
| `image.user` | `image.userEnv` |
| `redundancy.psk` | `redundancy.pskEnv` |
| `replication.sites[].via.semp.pass` | `replication.sites[].via.semp.passEnv` |

```yaml
semp:
  adminPassEnv: SOLACE_ADMIN_PASS   # export SOLACE_ADMIN_PASS before any command
```

With the `*Env` form the env file carries no secret and is safe to commit and share. A
value is otherwise used **verbatim** on every platform -- a `$VAR` or `${VAR}` inside one
is a literal password, never expanded.

The pre-shared key is **mandatory on docker and podman when `redundancy.enabled` is true**
and **optional on Kubernetes**, and it is refused at load when it is missing where it is
required -- the error carries the
`openssl rand -base64 32` command. **Nothing in this tool generates it.** An earlier version
made one on a first HA deploy and rewrote the env file; that is gone, because it only ever
ran on one host, the value still had to be copied to the other two by hand, and a deploy
that edits the file it was handed is a surprise on a file that may be version-controlled. Nothing distributes a key across three container hosts, so each host's
env file must carry the same value or the group cannot form. On Kubernetes the operator
generates and distributes one itself when the key is empty, and the CR's
`spec.preSharedAuthKeySecret` is then omitted entirely; set it and the value is written as the
`preshared_auth_key` entry of the admin Secret this tool builds from `semp.adminPass` -- the
same Secret the admin credentials live in -- and the CR points at it. So on Kubernetes a key
needs `semp.adminPass`, and one without it is refused at load.

`semp.monitorPass` follows the same rule on Kubernetes, including needing
`semp.adminPass`. Set, it is written as the `username_monitor_password` entry of the admin
Secret this tool builds and the CR's
`spec.monitoringCredentialsSecret` points there. Unset, the field is omitted and the operator
generates `<kubernetes.name>-pubsubplus-monitor-creds` with a random password of its own --
naming the admin Secret without that entry would point the broker's monitor user at a file
that is not there. Nothing in this tool logs in as the monitor user, and it never enables the
operator's Prometheus exporter, that user's only consumer. Switching between the two on a live
broker changes the CR spec, which the operator applies like any other spec change -- a rolling
restart under `updateStrategy: automatedRolling`. **Upgrading this tool is such a switch** for
an env file with no `semp.monitorPass`: earlier builds named the admin Secret for the
monitor user regardless, so the first `broker deploy` after the upgrade drops the field and
rolls the pods, with no edit to the env file. Schedule that deploy, or set `semp.monitorPass`
first to keep the CR as it was (the admin Secret then moves to its derived name as well, see
[The admin Secret](#the-admin-secret)).

The tool never echoes a secret. Values piped to a command on stdin show as
`<<< (N bytes on stdin)` under `-v/--verbose`, values passed to a child process's environment
as `NAME=***`, and `validate`/`broker status` report only whether each one is set. The
one exception is explicit and Kubernetes-only: there a Secret manifest IS the artifact, so
`broker generate` and `operator generate` print the values they would apply. On docker and
podman neither prints a secret at all -- the artifact references them by name and only
`broker deploy` handles the values. See
[Rendering without applying](operations.md#rendering-without-applying) for where each secret
lands at rest.

## Replication

`replication:` describes a **DR pair**: two separate brokers, each message-VPN active at one
site and standby at the other. It is not `redundancy:`, which is the three nodes of one HA
group -- a replicated deployment usually has both, an HA group at each site. Omit the whole
section unless this broker replicates.

Two commands read it. `broker configure data-replication` converges THIS broker to it -- the
mate's addresses, which VPNs replicate, and each one's role -- and never contacts the mate.
`broker perform data-replication` verifies both brokers and moves roles across the pair. See
[Data replication](operations.md#data-replication) for what each does and when to run it.

**The block is byte-identical at both sites.** Nothing in it is written from one broker's
point of view: there is no `mate:` key and no "my role", both of which would have to be
reversed in the other site's file. Each broker reads its own `show router-name` instead,
finds itself among `sites[].routerNames`, and whichever entry is not itself is its mate. So
the same text is pasted into both env files, and a failover is one edit -- change one
`activeAt` -- rather than two files kept in step.

```yaml
replication:
  sites:                           # exactly 2
  - virtualRouterName: "v:sg1"     # quote it: the colon is a YAML indicator
    routerNames:                   # every node of this site's HA group
    - sg1
    - sg1b
    endpoints:
    - host: 10.160.132.1
      port: 55443
      transport: ssl
    via:                           # optional; read only from the OTHER site
      kubernetes:
        cli: kubectl
        context: sg
        namespace: solace-sg
        name: solace
  - virtualRouterName: "v:dr1"
    routerNames:
    - dr1
    endpoints:
    - host: 10.150.132.1
      port: 55443
      transport: ssl
    via:
      semp:
        host: 10.150.132.1
        port: 1943
        tls: true
        passEnv: SOLACE_DR_ADMIN_PASS
  vpns:
  - name: ORDERS
    activeAt: "v:sg1"
  - name: PAYMENTS
    activeAt: "v:dr1"
```

| Key | Purpose |
| --- | --- |
| `replication.sites` | Exactly **2** entries. Replication is a pair; one site or three is refused at load |
| `sites[].virtualRouterName` | The site's **key**: what `vpns[].activeAt` references, and the literal operand the mate is given as `replication mate virtual-router-name`. Mandatory and never derived -- the file states the exact string the broker CLI will be handed, so nothing in the mate-address path is inferred. The two sites' values must differ. **Quote it**: a bare `v:sg1` does parse -- a colon ends a plain scalar only when a blank follows it -- but quoting a value whose whole point is a literal colon leaves nothing to reason about, and it is what the annotated sample teaches |
| `sites[].routerNames` | What this site's brokers **answer to**, matched against their own `show router-name` so a broker can find itself in this file. A list, because a site is usually an HA group and the backup node reports its own name -- list every node. Non-empty, and no name may appear under both sites |
| `sites[].endpoints` | How the **other broker** dials this one. At least one, at most 2 per transport. This tool never dials them: they are rendered into the mate's own CLI lines |
| `endpoints[].host` / `.port` | The address, port 1-65535. Against an **appliance** mate every endpoint must carry the same host and a distinct transport: that grammar has one `connect-via` address and one non-repeatable `connect-port` per transport, so a second host or a second port of the same transport is refused when the lines are rendered rather than silently dropped |
| `endpoints[].transport` | `plainText` (what an omitted transport means), `compressed` or `ssl`. `encrypted` is the routing name for the same thing and is refused by name, pointing at `ssl` |
| `sites[].via` | How **this tool** reaches that site when it is the mate. Exactly one child, `kubernetes:` or `semp:` -- the key present IS the mechanism, so a `via` cannot name one thing and configure another. Read only from the OTHER site's entry: a broker takes its own access from this file's `kubernetes:`/`docker:`/`podman:` section like every other command |
| `via.kubernetes.cli` / `.contextFile` / `.context` | The cluster client this tool runs to reach that site: the same three keys as the `kubernetes` section -- `cli` (any program, default `kubectl`), the mate's `contextFile` (a leading `~` expands) and a `context` of it. Carry the mate's cluster in them rather than beside them. **Restricted** -- see [The client keys are executable content](#the-client-keys-are-executable-content). Replaces the single `command` string |
| `via.kubernetes.namespace` / `.name` | The mate's namespace, and its PubSubPlusEventBroker name, which its pod is named after |
| `via.semp.host` / `.port` | The mate's SEMP address. **Not derived from `endpoints`**: replication runs over the message backbone, so a reachable replication endpoint proves nothing about SEMP reachability |
| `via.semp.tls` / `.insecure` | `https` rather than `http`, and whether to skip certificate verification for a self-signed mate. Declared, never inferred from this broker's own posture -- this hop is a WAN rather than a rack |
| `via.semp.pass` / `.passEnv` / `.passSecret` | Exactly one of the three supplies the **mate's** admin password, never this deployment's `semp.adminPass` -- a DR site is a different broker, and reusing this one's password would fail at best and hide the mistake if the two happened to match. `passSecret` is `{namespace, name, key}` of a Kubernetes Secret, read with that site's own `via.kubernetes` client keys when it has them and this file's `kubernetes` client keys otherwise. The three become `kubectl` arguments, so each is held to the grammar Kubernetes gives it -- at load, and again just before the read: `namespace` a DNS-1123 label, `name` a DNS-1123 subdomain (both lowercase, so neither can start with `-`), and `key` a Secret data key (letters, digits, `-`, `_` and `.`, not `.` and not starting with `..`, at most 253 characters). The username is always `admin`, and there is no prompt for the password |
| `replication.vpns[].name` | Listing a VPN **enables** replication for it at both sites. A VPN replicating on the broker but absent from this list has its replication **shut down** by `broker configure data-replication` -- the file is authoritative. Each name appears once |
| `replication.vpns[].activeAt` | Which site holds the **active** role for that VPN; the other is standby. It names a `virtualRouterName`, not a router name |

`via` is **optional**, and a file whose sites declare none is valid. Only
`broker perform data-replication` needs it, and it checks both sites' blocks in its own
preflight before anything is written; requiring it at load would refuse a file that
configures replication perfectly well with the local-only command. A `via:` key with nothing
under it decodes to the same value as an absent one, so it is accepted here too and the
switch command is what reports a site it cannot reach.

Everything else is checked at load: two sites, a `virtualRouterName` on each and no
duplicate, non-empty non-overlapping `routerNames`, at least one endpoint with a valid port
and transport and no more than two per transport, VPN names that appear once, and an
`activeAt` naming a declared site. A partially written block is an error rather than a
half-configured switchover waiting to happen.

## The client keys are executable content

`kubernetes.cli`, `kubernetes.contextFile`, `kubernetes.context`, `docker.cli`,
`docker.compose`, `docker.context`, `podman.cli` and the same three keys of each
`replication.sites[].via.kubernetes` build the command line this tool runs **on your
machine**. Env files travel -- repositories, pull requests, shared
archives -- so the person who wrote one is routinely not the person who runs it. Treat an
env file the way you would treat a script someone sent you: **read the client keys before
running anything with it.**

The tool does not keep a list of programs it approves, because the file can always name a
different `kubectl` on `PATH`. It holds each key to rules that keep what it runs visible and
inert, runs the program directly, and **says aloud** when it is not the standard one. The
command line built from the keys is accepted only when:

1. **Every token is inert and visible.** No control characters (C0, DEL and the C1 range,
   U+0085 included), no invalid UTF-8, no whitespace inside a single
   argument (any Unicode whitespace, not just the ASCII space), no invisible formatting
   characters (zero-width spaces and joiners, bidirectional overrides), no quotes, no
   backslash, no backtick, and none of `$ ; | & < > ( ) * ? [ ] { } # !`. Nothing is ever
   passed through a shell, so these are not injections -- but tokens end up in logs and in
   the `-v/--verbose` exec trace, and a token you cannot see is one you cannot
   review. A backslash in `contextFile` is written as `/` on the command line, which the
   cluster CLI reads the same on Windows.
2. **A leading `~` is expanded, not refused** -- in `contextFile`, to the home directory of
   whoever runs the tool, exactly as in a
   [path key](#relative-paths-resolve-against-the-env-file-not-the-current-directory).
   A tilde anywhere else in a token is an ordinary character (an 8.3 short name such as
   `C:/Users/RUNNER~1/.kube/config` is what expansion itself produces on Windows), and a `~`
   that is still leading when the program is run is refused -- nothing downstream would
   expand it. A `cli` key is never expanded.
3. **The program is one token: a bare name or an absolute path.** A `cli` key names a single
   program, with no whitespace, no shell or control character and no leading `-`. A bare
   name is found on `PATH` and never in the current directory; an absolute path is run as it
   is. A relative path such as `./kubectl` is refused, since it would run a file unpacked
   beside the env file. The program is run directly, never through a shell, and the
   arguments are the platform's own: this tool appends `get`, `apply` and the rest itself.
   `docker.compose: standalone` runs `docker-compose`, and `docker.context` cannot be
   combined with it.
4. **Nothing after it is a bare word.** This tool builds the line itself --
   `<cli> [--kubeconfig <contextFile>] [--context <context>]`, or `<cli> [--context
   <context>] compose` -- so everything you supply is a flag's value, and a context name that
   starts with `-` is refused. No key carries a free-form flag or subcommand, and the
   literal `--` is refused as well.

**When the program is not the standard one, the tool says so.** Once per run, before any
work starts, it prints one info line naming it, such as `running /opt/bin/kubectl in place of
kubectl` (Kubernetes), `... in place of docker` or `... in place of podman`. The tool then
goes on: nothing is asked, because the file's author may be you. Beside it each program this
env file names is resolved and printed as `:: using <name>: <resolved path>`.

A wrapper such as `microk8s kubectl` or `lima nerdctl` is two tokens and has no key: name a
single program instead, one that is on `PATH` under that name (`microk8s.kubectl`) or an
absolute path to a script that runs it. Whatever program a key names must take the platform's
own arguments. `--allow-command` is gone -- there is nothing left to approve. See
[migration.md](migration.md#the-client-programs-and---allow-command).

**Privilege escalation is never accepted**, in any client key: `sudo`, `sudoedit`,
`doas`, `su`, `pkexec`, `run0`, `runuser`, `sg`, `systemd-run`, `machinectl`, `setpriv`,
`capsh`, `unshare`, `nsenter`, `chroot`, `gosu`, `su-exec`, `setuidgid`, `s6-setuidgid`,
`chpst`, `runas` and `gsudo` are refused, in any casing (`Sudo` and `SUDO.exe` too --
Windows and a default macOS filesystem resolve those to the same binary). This is not a
ban on running as root -- rootful podman needs it. It is about *where* you elevate. A
program in front of the engine would elevate every command this tool issues, for the whole
life of an env file, so the privilege belongs to one invocation you chose:

```sh
sudo solace-util broker deploy -e prod.yaml   # yes (prod.yaml is a podman env file)
# sudo in front of the engine, set in the env file   # never: no key exists for it
```

The rules above are the shared module's, the same ones solmq-conn-util applies, so both
tools refuse the same things in the same words. The check runs when the env file is loaded
and again when the client is built, so a hostile file is inert even on a path that skipped
validation.

**What this does not protect against.** Two things are out of scope, and no amount of
parsing would fix either:

- **A compromised machine.** If an attacker has already put a trojan `kubectl` on your
  `PATH`, they own the host; nothing this tool checks can help. What it does do is make the
  program's real location visible -- before any work starts, each program this env file names
  is resolved and printed, and `-v/--verbose` prints every command as it runs -- and refuse
  to resolve a bare name from the current directory.
- **Config that is malicious but perfectly legitimate in form.** `kubernetes.namespace: production`,
  or a valid `kubectl --context` aimed at the wrong cluster, is a review problem. So is a
  flag's *value*: `contextFile` and `context` reach the CLI as the values of `--kubeconfig`
  and `--context`, and no check can tell a kubeconfig you meant from one you did not. So is
  the program itself: an absolute path to a program that is not `kubectl` runs whatever that
  file does. The hard guarantee covers the shape of every token -- not what they name.

Rendering executes nothing: every `generate` command only ever calls the templating package,
never an external command, so pointing one at an env file you did not write cannot run
anything**. Note that it still *loads* the file, so one whose client key breaks the rules
above fails there rather than printing an artifact -- which is itself the answer you wanted
about that file. To read a client key without loading anything at all, open the file.

## Keys from earlier releases

A key an earlier release spelled differently, or dropped, is an **unknown key** now: the
strict decoder refuses the file, naming the key by its full path and line and pointing at
[migration.md](migration.md). That page lists the old and new path of every moved key, the
keys that went, the new keys, and the rules that got narrower. The by-name refusals of earlier
releases (`kubernetes.runtime`, `broker.cliScriptsFolder`, `kubernetes.msgNode.cpu` and the
rest) are gone with them.

## Migrating from the bash env files (`solace-util convert`)

The pre-Go scripts kept their configuration in shell files under `bash/env/`, sourced by
`000-env.sh`. `solace-util convert` turns one into the YAML this CLI reads:

```
solace-util convert bash/env/prod -o prod.yaml                 # kubernetes flavour
solace-util convert bash/docker-podman/env/prod -o prod.yaml   # docker/podman flavour
solace-util validate -e prod.yaml
```

- The **platform section** is detected from the variables present (`SOLBK_NS`/`SOLOP_*` ->
  `kubernetes`, `SOLBK_NODE_*`/`DOCKER_MODE`/`PODMAN_ROOTLESS` -> `docker`/`podman`). Pass
  `--platform kubernetes|docker|podman` to choose it yourself; the choice is echoed either way.
- The source is read as an **env file, not a shell script**: one assignment per line
  (scalars, `( ... )` arrays, `declare -A` maps, `export`/`declare` prefixes, `${VAR}`
  references, and trailing comments are all understood). Shell constructs beyond
  assignments are skipped.
- Only what the env file **actually set** is written. Values the bash bootstrap defaulted
  are left out, so the Go defaults apply instead.
- A variable with no YAML equivalent is **named on stderr**, never dropped silently. So are
  a non-numeric value for a numeric field and an unrecognised `SOLBK_REDUNDANCY`.
- `REPL_MATE`, `REPL_CONN_SSL` and `REPL_PSK` are **read and deliberately not carried
  over**, with a warning naming all three. They describe one mate; the `replication:` block
  describes both sites of the pair and needs values a bash env file does not hold, so a
  converted block could not validate. Write it by hand -- see [Replication](#replication).
- The converted file is re-read and validated, so a source env that was already missing
  mandatory values says so at conversion time.
- Without `-o` the YAML goes to stdout (warnings stay on stderr). With `-o` the file
  takes the umask's mode, as a shell redirect does (`0644` under `022`), and an existing
  file is confirmed before it is replaced -- `--no-prompt` answers yes, and a run with no
  terminal keeps the file and says so. It holds every secret of the source, as do the files
  `broker generate` on Kubernetes, `operator generate` and `export-config` write with `-o`:
  set `umask 077` first on a shared host.

The output carries every secret from the source file verbatim -- treat it like the source,
and never commit it. (Switch the values to their `*Env` reference keys afterwards and it
becomes safe to commit; see [Secrets](#secrets).)

The three Secret names follow [the Secret rule](#the-admin-secret). `SOLBK_USR_SECRET`
(`SOLBK_ADM_SECRET` is accepted as an alias; when both are set and disagree, the canonical
`SOLBK_USR_SECRET` wins with a warning), `SOLBK_SVR_SECRET` and `IMAGEREPO_SECRET` convert to
`kubernetes.secrets.credentials.existing`, `.tls.existing` and `.imagePull.existing` -- but only
when the source holds no material for that Secret. When it holds both the name and the
material (`SOLBK_ADM_PASS` for the admin Secret), `convert` writes the material and warns that
the old Secret stays behind in the cluster: this tool builds its own under the derived name
(`<kubernetes.name>-admin`, `-tls`, `-image-pull`) and the old one is yours to delete. With no
admin password and no `SOLBK_USR_SECRET`, `solace-admin-secret` -- the bash tool's default, which
the legacy broker was built under -- is written as the existing name. On a docker/podman
conversion the TLS and image-pull names are dropped with a warning naming that kubernetes-only
home -- they name Kubernetes Secret objects, which have no container equivalent. Each
`SOLBK_USR_PASS` entry becomes an `semp.additionalUsers` entry with
`accessLevel: none` -- the bash flow set no level, so the converter picks the least
privileged one and says so; raise it per user as needed.

`KUBE` converts to the client keys: `oc` becomes `cli: oc`; `kubectl --kubeconfig <file>`
becomes `cli: kubectl` and `contextFile`; `kubectl --context <name>` becomes `cli: kubectl` and
`context`; the program may be any single one (a path to the binary included); anything else -- a
wrapper such as `microk8s kubectl` or `sudo kubectl`, other flags -- becomes `cli: kubectl` with a
warning naming what was dropped, so put a `kubectl` on `PATH` that does what the old value did.
`KUBE=echo` is dropped with a warning. `CONTAINER_RUNTIME` becomes the platform's `cli` when it is
one program (`nerdctl`, `/opt/bin/docker`); the other engine's name, two words or a
privilege-escalation wrapper are dropped with a warning.

**`SOLBK_MSGNODE_CPU` and `DOCKER_MODE="run"` are dropped with a warning.** Broker CPU is fixed by
the scaling tier rather than set by hand (see [Scaling](#scaling)), and docker always deploys
through compose, so there is no `docker.mode` key. `QUADLET_DIR` has no key either: the unit
directory follows from `podman.rootful`. The two bash spool variables become the single
`scaling.maxSpoolUsageMB`, with a warning. To carry an old file forward by hand instead, see
[migration.md](migration.md).
