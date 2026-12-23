# Operations

> [!IMPORTANT]
> **Supported by Solace Professional Services only.** `solace-util` was created
> by Solace Professional Services, who support it. For help with this tool,
> contact your Solace Professional Services representative.

Running a broker after the [quick start](../README.md#quick-start): what each phase does,
what re-deploying and removing actually change, and how to upgrade. For the complete command
surface see [commands.md](commands.md); for the env file see
[configuration.md](configuration.md).

**Which commands read the whole env file.** Only `validate`, `deploy` and `generate` (under
`broker` and `operator`, and `validate` at the top level) load and check the whole file. Every
other command -- `status`, `stop`, `start`, `configure`, `perform`, `remove` -- needs only the
keys it uses: on Kubernetes a broker command needs `kubernetes.name` and `kubernetes.namespace`,
an operator command neither. See
[How the file is loaded](configuration.md#how-the-file-is-loaded).

- [Output](#output)
- [Exit codes](#exit-codes)
- [The preflight](#the-preflight)
- [Permissions](#permissions)
- [Version floors](#version-floors)
- [Bringing up a fresh cluster](#bringing-up-a-fresh-cluster)
- [Post-deployment configuration order](#post-deployment-configuration-order)
- [Docker and Podman mechanics](#docker-and-podman-mechanics)
- [Rendering without applying](#rendering-without-applying)
- [Converting a bash env file](#converting-a-bash-env-file)
- [Removing a broker: what stays, what goes](#removing-a-broker-what-stays-what-goes)
- [Exporting and importing configuration](#exporting-and-importing-configuration)
- [Data replication](#data-replication)
- [Upgrading a running broker](#upgrading-a-running-broker)
- [Troubleshooting](#troubleshooting)

## Output

Every message starts with a tag in lower case, in a fixed column: `[ ok ]` a check passed or a
step worked, `[warn]` something is wrong and the command goes on, `[fail]` it failed, `[info]`
a fact, `[skip]` something was not checked. A step in progress is marked `::`, and a message
that runs over more lines starts each further line with `>`:

```
[ ok ] podman 5.2.1, rootless
[warn] tls.stores.client: the certificate expires in 20 days
[fail] deploy podman: the image could not be pulled.
     > log in to the registry:
     > podman login registry.example.com
    :: pulling the image
```

Steps, notes and errors go to stderr; the rows of a report, a rendered artifact and a summary
go to stdout.

**A command that changes something ends with one closing line**: `[ ok ] deploy podman` when it
worked, and `[fail] deploy podman: <reason>` when it did not, which is also the exit status 1 or
2 (see [Exit codes](#exit-codes)). A command that checks or reports (`validate`,
`operator validate`, `status`, `operator status`, `broker copy`; `import-config` ends with its
own summary) ends with a summary instead, one line of dashes and one line with every tally:

```
--- summary ------------------------------------------------
[fail] validate: 2 ok, 0 warn, 1 skip, 1 fail
```

A `[fail]` row makes the summary `[fail]` and the command exit 1; rows that are only `[warn]` or
`[skip]` leave it `[ ok ]` and the exit 0. A command whose stdout is the artifact (`generate`,
`examples`, `convert`, `export-config`) prints no closing line unless `-o` sends the artifact to
a file; `logs`, `cli` and `shell` print none, because their output is the whole of the command.

## Exit codes

| Code | Meaning |
| --- | --- |
| 0 | It did what it was asked. |
| 1 | It was asked for something sensible and could not do it -- an unreachable cluster, a refused permission, a broker that would not come up. |
| 2 | The request itself was wrong: the command line, or the env file it named. |

**A script may retry a 1. It must never retry a 2.** That is the whole point of the split:
nothing about the world is going to change the outcome of a mistyped flag or an env file
that fails validation, so a retry loop around one spins forever. The line between the two
is "would a different invocation have helped?".

An env file that cannot be found, cannot be parsed, fails validation, declares no platform
section or declares several without `--platform` is therefore **2**, not 1 -- you chose that
file, and no amount of waiting fixes it. So is a command or flag that does not apply to the
platform the file selected, a bad `--pod`/`--platform`/`--since` value, a flag that no
command takes, a `podman.rootful`
that disagrees with the account you ran as -- `rootful: true` without root, or root without it --
a `cli-script`/`shell-script` argument that is a path, or names no file in
`broker.cliScriptsDir`, and a `--interval` that is not a duration, is below 1s or above 1h, or comes
without `--watch`.

A mistyped command at any depth (`solace-util depoy broker`, `remove bogus`), no command
at all, a bare noun (`broker`), an unknown help topic (`help bogus`), `auto-complete` with no
shell, and extra words where a command takes none are 2 as well.

A question answered **no** is not a failure: the command prints `[info] cancelled; nothing was
changed` and exits 0. `broker cli` and `broker shell` with no terminal exit 1, naming `broker
perform cli-script` and `shell-script` as the way to run one command. `broker logs --follow`
and `operator logs --follow` end with 0 on Ctrl-C. `status` and every list of checks exit 1 when
a row is `[fail]` and 0 with only `[warn]` and `[skip]` rows.

**`cli` and `shell` pass their session's status through.** These two hand your terminal to
a session inside the broker, so the exit status of whatever you ran last in there becomes
this tool's exit status -- collapsing it to 1 would throw away the answer you asked for. No
other command does this: everything else runs kubectl or a container engine as an
implementation detail, and leaking those codes would make the table above meaningless.

**A `--watch` ends with 0 on Ctrl-C** -- that is how a watch stops, not a failure -- and a
refresh that fails mid-watch is shown and retried rather than ending it. Each refresh is
collected before the screen is cleared, so the last report stays on screen while the next
is gathered; the report, the output of the commands it runs and its warnings are then drawn
together under the header, and a refresh cut short by Ctrl-C draws nothing.

## The preflight

Every command that writes a file or changes remote state runs one cheap **read-only** probe
first, using the same command the real work will use. On Kubernetes the probes ask about
**writes only**: a read is made, never probed as a requirement, and a refused read becomes a
warning (see [Permissions](#permissions)). On Docker and Podman `<runtime> info` is the first
call of **every** command that reaches the engine -- `validate`, `status`, `logs`, `cli`,
`shell`, `describe`, the copies and the `configure` and `perform` commands included -- and it
is asked once per command, once per refresh under `--watch`, before anything is asked or
written.

| Platform | Probe | Answers |
| --- | --- | --- |
| Kubernetes | `<runtime> auth can-i <verb> <resource> -n <namespace>` (`--all-namespaces` for a cluster-scoped kind or a cluster-wide question) | Is the context live, and may this identity do the thing? |
| Docker / Podman | `<runtime> info` | Is the daemon up and reachable as this user? |

If it fails, the command stops nonzero **before the first byte is written**, passes the
CLI's own error through, and adds one line saying what to do -- log in, ask for a role
binding (a cluster role binding for a cluster-wide question, which a role binding cannot
grant), start the daemon. kubectl spells a refusal `no`, `no - <reason>` or
`no (<evaluation error>)`, and all three are read as the refusal they are; the message names
the permission, where it applies (`namespace "solace"`, `the cluster`, or `the current
namespace` when the context supplies it) and the binding to ask for. `broker deploy`
asks whether it may create every kind it writes before its first write, and `broker remove`
about every kind it will delete before its first delete, so a refused grant cannot stop
either halfway. The namespace a removal empties is the exception: `delete namespaces/<ns>`
is probed only after the broker is gone, and before the question, so nobody is asked and
then refused; a refusal keeps the namespace with a warning and the removal still succeeds.
(A re-deploy's `kubectl apply` also patches what already exists; `patch` is
not asked about in advance.) It never logs you in or starts anything on your behalf, and
there is no flag to skip it: previewing a command's effect without touching a cluster is
what `generate` is for, and a render-only command never runs the preflight because it never
runs anything.

On podman one check precedes even that probe. The declared `podman.rootful` (unset is rootless)
is compared with the account running the command, and a mismatch is refused before `podman info`
can run as the wrong one -- a rootful `info` succeeding as root says nothing true about the
rootless user's session. `generate` alone does not check, because it renders from anywhere.

## Permissions

A command asks for the permissions its own work uses, and no more. Broader reads -- a
cluster-wide listing, a cluster-scoped kind, a guard that is not part of the work -- are made
when the identity may make them and otherwise turn into a warning or a `[skip]` row saying
what was not checked and which grant would check it; they never stop the command. What a
command cannot do without stays a hard failure, before anything is written. So an identity
bound only inside the broker namespace can deploy, report on and remove its broker:

| Command | Needs, in the broker namespace | Used when allowed; otherwise a warning |
| --- | --- | --- |
| `broker deploy` | `create` on the broker resource and on Secrets -- asked before the first write; `patch` (a re-deploy) is not; `create namespaces` only when the namespace does not exist yet | `get` on the broker resource (the read-back after the apply; refused, it warns that the apply could not be confirmed); `get` on the namespace itself; `get` on PVCs (the [admin-password data check](configuration.md#the-admin-secret); refused, it warns); `get` on pods (the restart offer after a renewed certificate) |
| `validate`, `broker validate` | `create` on the broker resource (a `[fail]` row) | Deployments listed cluster-wide (else the operator namespace is read by name); StorageClasses, which are cluster-scoped (else `[skip]`) |
| `broker status` | `get` on the broker resource | `get` on pods, Services, StatefulSets and, with `--detail`, PVCs -- each section this identity may not read is a `[skip]` row |
| `broker status --all` | `list` on the broker resource in every namespace | -- |
| `broker remove` | `delete` on the broker resource, on the Secrets this env file owns and, with `--delete-data`, on PVCs -- all asked before the first delete | listing what is left in the namespace; `delete` on `namespaces/<ns>` (asked in the namespace itself), probed after the broker is gone and before the question, and only when `--no-prompt --delete-namespace` or a terminal can answer -- a refusal, a decline, a wrong name, no terminal or a failed delete keeps the namespace with a warning, and the removal itself succeeds |
| `broker cli`, `shell`, `copy`, `configure`, `perform` | `create` on `pods/exec`, `get` on pods; `get` on Secrets where the admin password is read back; `configure server-certs` also `get` and `patch` on the TLS Secret | -- |
| `broker logs` | `get` on pods and `pods/log` | -- |
| `broker start`, `stop`, `restart` | `patch` on `statefulsets/scale` (start and stop), `delete` on pods (restart) -- each asked once, before the first change (and after the restart question) | `get` and `watch` on StatefulSets to follow the rollout; a refused wait warns that the change was applied and the step succeeds (a timeout still fails) |
| `operator status` | -- | `get` on Deployments in the operator namespace (else a `[skip]` row) |
| `operator deploy`, `remove` | Cluster-wide: CRDs (`remove` only with `--delete-crd`, which also reads the broker resource in every namespace before the first delete -- a read, not probed; a refusal stops the removal there with nothing deleted), ClusterRoles and ClusterRoleBindings; in the operator namespace: ServiceAccounts, Roles, RoleBindings, Deployments, and the image-pull Secret when credentials are set | Deployments listed cluster-wide (else the operator namespace is read by name) |

The built-in `admin` and `edit` roles do **not** cover the broker resource: they grant only
what ClusterRoles labelled `aggregate-to-admin`/`aggregate-to-edit` add, and the operator
bundle ships none. So bind `edit` for the core kinds and add a Role for the broker resource
beside it -- for example, for an identity `solace-deployer` in namespace `solace`:

```yaml
apiVersion: rbac.authorization.k8s.io/v1
kind: Role
metadata:
  name: solace-util-broker
  namespace: solace
rules:
  - apiGroups: ["pubsubplus.solace.com"]
    resources: ["pubsubpluseventbrokers"]
    verbs: ["get", "create", "patch", "delete"]
---
apiVersion: rbac.authorization.k8s.io/v1
kind: RoleBinding
metadata:
  name: solace-util-broker
  namespace: solace
subjects:
  - kind: ServiceAccount
    name: solace-deployer
    namespace: solace
roleRef:
  apiGroup: rbac.authorization.k8s.io
  kind: Role
  name: solace-util-broker
---
apiVersion: rbac.authorization.k8s.io/v1
kind: RoleBinding
metadata:
  name: solace-util-edit
  namespace: solace
subjects:
  - kind: ServiceAccount
    name: solace-deployer
    namespace: solace
roleRef:
  apiGroup: rbac.authorization.k8s.io
  kind: ClusterRole
  name: edit
```

Check what an identity holds before relying on it with
`kubectl auth can-i --list -n solace --as=system:serviceaccount:solace:solace-deployer`.

- **`pods/exec` is the real boundary.** Every broker-side command runs the Solace CLI or SEMP
  inside a broker pod, as its admin, so an identity that may exec into a broker pod is that
  broker's administrator and can read whatever the pod mounts. `edit` grants it; `view` does not.
- **The probe itself needs the default binding.** `auth can-i` creates a
  SelfSubjectAccessReview, which every authenticated identity may do through the built-in
  `system:basic-user` binding. A cluster that removed it fails every probe as "could not check".
- **Installing the operator is a cluster admin's job.** Its CRDs, ClusterRole and
  ClusterRoleBinding are cluster-scoped, so `operator deploy` and `operator remove` need
  cluster-wide grants whatever else is in place.

## Version floors

The preflight above proves the runtime *answers*. It does not prove the runtime is new enough
to understand what this tool will ask of it. These are the floors, and **nothing enforces any
of them at runtime**:

| Component | Floor | What needs it | If older |
| --- | --- | --- | --- |
| Docker Compose | 2.23.1 | The `environment:` secret source in the generated compose file, and `-f -` (the file read from stdin, with `--project-directory` for its relative paths -- documented for compose v2 and for standalone v1; nerdctl compose reads it through compose-go, which is not verified here) | `broker deploy` fails on the secret source or the stdin file. Loud. On a host with only the standalone v1 binary, set `docker.compose: docker-compose` |
| podman | 4.7 | `ShmSize=` and `Ulimit=` in the quadlet unit. Below them: `HostName=` (4.6), `Secret=...,type=mount` with an absolute target and the `Health*=` keys (4.5), `NoNewPrivileges=` and `DropCapability=` (4.4), and `secret create --label` for every secret's change-detection label (4.3). The memory cap rides `PodmanArgs=--memory=` rather than quadlet's own `Memory=` key, which needs **5.5** | Quadlet refuses a unit carrying a key it does not know, so the unit fails to load at deploy time. Loud. `TestQuadletKeysAreWithinTheFloor` holds every key the unit emits to this floor |
| podman 5.3 (extraHosts only) | 5.3 | `AddHost=` in the quadlet unit, written only when `extraHosts` is stated | `validate` errors on a podman below 5.3 (ending "or remove extraHosts"); `deploy` warns and goes on; an unreadable version is a warning in both |
| podman 4.7 (adaptive) | 4.7 | `secret create --replace`, which `broker deploy` uses to store a secret in one command | Not a floor: the deploy asks `podman version` once and, when the answer is older than 4.7 or cannot be read, removes the secret with `secret rm --ignore` and then creates it. A preview shows that older pair |
| Solace broker image | 10.26 | The built-in readiness endpoint the opt-in health check uses with no `cmd` of its own | Refused at load: an older tag and an unidentifiable one are both rejected. This is the one floor that IS checked, because the tag is in the env file rather than on the host |
| EventBroker operator | bundled 1.4.2 | The `PubSubPlusEventBroker` schema this tool renders | `operator deploy` installs the bundled version. A newer operator already in the cluster prompts before a downgrade -- one the deploy can see; an identity that cannot list Deployments cluster-wide sees only the operator namespace ([Bringing up a fresh cluster](#bringing-up-a-fresh-cluster)) |
| kubectl / oc | none | Namespace, Secret and the custom resource are all core API shapes plus the operator's own CRD | n/a |
| Go | 1.27 | Building the binary, pinned so builds use a patched standard library | n/a |

Why nothing enforces them: `version` reports this tool's own build, the preflight probes
reachability and one permission, and `validate` proves only that the runtime answers
`info`. Parsing an engine's version string is its own class of problem, so the floors are
documented rather than gated. The one version the deploy does read is podman's own, to choose
between `secret create --replace` and remove-then-create ([Podman secret flags](#podman-secret-flags)).
The consequence worth knowing is that a floor failure is loud on
every row above, so an under-versioned engine tells you at deploy time rather than running a
broker that quietly cannot read its own credentials.

## Bringing up a fresh cluster

The EventBroker operator is cluster-scoped and shared between brokers, so it is installed
and removed on its own rather than as a side effect of any one broker's `broker deploy`
or `broker remove`. A cluster that has never run this tool (or any other operator install)
needs it once:

```
solace-util operator deploy -e dev.yaml
```

After that, any number of env files can each `broker deploy` their own broker against the
same cluster. Running `operator deploy` again from a second env file does not replace the
watch list -- it UNIONS the namespaces, so the operator keeps reconciling the brokers that
were already there (an identity that cannot list Deployments cluster-wide sees, and so
unions with, only an operator in the namespace its env file resolves -- see below).
`validate` warns rather than fails when an operator install is required, so that warning is
what tells you this step was skipped -- `broker deploy` then fails once it tries to apply a
custom resource the cluster does not know how to reconcile.

`validate`'s report opens with a **Config** section, ahead of Deployment: it states that
the env file was already accepted -- `config.Load` validates before this report can even
start building, so reaching the report means it passed; this is not a fresh check running --
then lists the resolved `kubernetes.service.ports` as `name=port` pairs behind a leading count (e.g.
`ports (3)`) -- or, when the env file sets none, says the CR omits them and the operator's
default applies -- so what will actually render into the broker CR is visible
without deploying or running `broker generate`. Every row in this section is informational
and can never fail the check.

The rest of the report only runs once the cluster answers: an unreachable cluster marks
everything after it `[skip]` rather than reporting checks it never made. From there it
checks permission to create the broker resource, gives the **operator install** verdict, and
checks the target StorageClass's volume-binding mode and whether it allows volume expansion.
StorageClasses are cluster-scoped, so an identity confined to its namespace may not read them:
that row is then `[skip]`, not checked, naming the grant that would check it and the two
settings a cluster admin can confirm instead -- never a `[fail]` of a deploy that does not
read them either. `operator validate` makes neither broker-side check.

The verdict reads the operator that is running -- its `WATCH_NAMESPACE` against this env
file's `kubernetes.namespace` -- and says `required`, `not required` or `unknown`, with what
to do:

- **required** when no operator is installed, or the one running does not watch this
  namespace (`solace-util operator deploy` installs it, or adds the namespace to its watch
  list).
- The advice changes when `operator deploy` alone would not help: with `watchBrokerNamespace: false`
  and the namespace missing from `kubernetes.operator.watchNamespaces` it says to add it
  there first, and when the operator runs in a namespace other than the one
  `kubernetes.operator.namespace` resolves to it says to set that key, since a deploy would
  otherwise install a second operator.
- **not required** is a `[warn]` rather than `[ ok ]` when the operator is stopped
  (`operator start`) or lives in that other namespace.
- **unknown** when the operator Deployment could not be read at all; when two operators are
  installed outside the namespace `kubernetes.operator.namespace` resolves to (set it to the
  one this env file means); or when the identity may not list Deployments cluster-wide and
  the operator namespace holds none. In that last case the lookup read that one namespace
  (the same fallback `operator deploy` uses, below), so an operator installed elsewhere would
  be invisible; it says to set `kubernetes.operator.namespace` if one runs elsewhere, and
  otherwise to run `operator deploy`.

It is never a `[fail]`: `validate` is also what you run before installing anything. All
three views show it once -- `validate` and `operator validate` in the Operator section,
`broker validate` at the foot of Deployment. On docker and podman there is
no operator, so that section of the report is omitted rather than failed.

End to end, a first run against a brand-new cluster looks like:

```
solace-util operator deploy -e dev.yaml                  # once per cluster
solace-util validate -e dev.yaml                         # cluster, StorageClass, operator
solace-util broker deploy -e dev.yaml                    # namespace -> secrets -> CR
solace-util broker perform semp-login-check -e dev.yaml  # prove it answers
solace-util broker perform assert-leader -e dev.yaml     # HA only, once the primary is Local Active
```

On Kubernetes, `broker deploy` reads the CR back after applying it, since `kubectl apply`
exiting 0 does not prove the object actually exists; an identity that may create the broker
but not get it is warned that the apply could not be confirmed, and the deploy succeeds. It
creates the namespace only when it is
missing: a namespace that exists -- the usual case for an identity confined to it -- is read
by name and left alone, so `create namespaces`, which only a cluster-wide grant gives, is
asked for only when there is a namespace to create. An identity that may neither read the
namespace nor create one is warned and goes on; the permission checks of the steps after it
stop the deploy before anything is written if the namespace is not there. Before it applies anything,
`operator deploy` also checks permission for every resource kind the bundle needs -- not
just the CRD -- so a missing permission is caught before the apply is half done rather than
partway through it. The operator namespace is planned the same way as the broker's: one that
exists is not re-applied, an absent one needs `create namespaces`, and one this identity can
neither read nor create stops the deploy before anything is applied, since the bundle's
cluster-scoped documents would otherwise land first; an operator already watching every namespace is left alone rather than
narrowed, and when the watch list comes out unchanged the rendered controller Deployment is
byte-identical, so it is not rolled for nothing.

Before applying, `operator deploy` reads the operator that is already installed -- once; the
downgrade question and the watch-list union both use that one read -- with a cluster-wide
`kubectl get deployment --all-namespaces`. An identity that may not list Deployments across
the cluster gets kubectl's `Forbidden: ... cannot list resource "deployments" in API group
"apps" at the cluster scope`, and the deploy carries on rather than stopping there: it reads
the operator by name in the namespace `kubernetes.operator.namespace` resolves to
(`kubectl get deployment pubsubplus-eventbroker-operator -n <ns> --ignore-not-found`, which
needs only `get` there) and prints one `[warn]` saying what it found and that an operator in
any other namespace is not seen. An operator found there is treated exactly as the cluster-wide
read would treat it. One running elsewhere is invisible: its version is not compared, its
watch list is not merged, and the deploy installs a second operator, re-pointing the bundle's
fixed-name ClusterRoleBinding at this namespace -- so if one runs elsewhere, set
`kubernetes.operator.namespace` to it. If the by-name read fails too, nothing is applied and
the error names both reads and the `get` to ask for. A cluster-wide list that finds two
operators outside the resolved namespace stops the deploy too, before anything is applied:
it cannot tell which one it would be downgrading or re-scoping, so set
`kubernetes.operator.namespace` to the one this env file means.

When that namespace holds no operator -- a first install -- the identity does not hold every
permission the operator's ClusterRole grants (listing Deployments cluster-wide is one of them),
and Kubernetes lets such an identity create that role only with `escalate`, and bind it only
with `bind` on it. The `create` probes cannot show either, so the deploy also asks
`kubectl auth can-i escalate clusterroles --all-namespaces` and
`kubectl auth can-i bind clusterroles/pubsubplus-eventbroker-operator-role --all-namespaces`,
and refuses before applying anything if either is denied, rather than failing halfway through
the bundle with the CRDs and the controller Deployment already created. `escalate` is asked
about the kind rather than the role because a create is authorized before the new role's
name is known, so a grant limited to that one name does not cover it; `bind` is checked
against the role bound, so a grant limited to it does. A re-deploy that found the operator in
its namespace is not asked, since an unchanged ClusterRole is not rewritten -- but an operator
upgrade whose bundle changes the role's rules needs the same verbs and is not checked
beforehand. Without those verbs the first install is a cluster admin's to run.

Removing a broker never removes the operator either -- see
[Removing a broker: what stays, what goes](#removing-a-broker-what-stays-what-goes) below.
Uninstall it explicitly, and only once nothing else in the cluster still depends on it:

```
solace-util operator remove -e dev.yaml
```

`operator stop` is occasionally exactly what you want: editing a StatefulSet the operator
owns is otherwise a fight with the controller reconciling it back. `operator restart` is for
an operator that is wedged rather than out of date -- `operator deploy` is what re-applies a
changed bundle. `operator logs` does not offer `--previous`: a Deployment's pod name changes
on restart, so there is no prior container left to read, unlike `broker logs` on Kubernetes.

## Post-deployment configuration order

Everything under **`broker configure` and `broker perform` is post-deployment**: each step
drives the Solace CLI inside a broker that is already running, so none of it is part of
`broker deploy`. Wait for the broker to be ready (the pods, or the container/service), then
run these in order.

They are not uniformly re-runnable, so the order lives here rather than in a
run-everything command that would stop partway through a second run. On a fresh broker:

1. `broker perform assert-leader` (HA only; the primary must already hold activity. On containers run
   it on the primary host -- a backup host asks first, and the monitor is refused)
2. `broker configure server-certs` (when TLS is configured)
3. `broker configure domain-certs` (when any `broker.domainCerts.dirs` or `.files` are listed)
4. `broker configure default-vpn`
5. `broker configure default-users`
6. `broker configure product-keys` (a no-op when none are listed, like `domain-certs`)

`broker configure data-replication` belongs to that phase too, but only when this broker is
half of a DR pair, and it is run at both sites -- see
[Data replication](#data-replication).

Steps 3, 4 and 5 can be undone from here: `broker configure domain-certs --remove`,
`broker configure server-certs --remove`, `broker configure product-keys --remove`, and
`--enable` on either hardening step -- `no ssl server-certificate` and `no product-key
<key>` are confirmed CLI forms, so both removals run them.

Each step's own scope and failure mode is worth knowing. `server-certs` is a **hot-swap and
never restarts the broker**: it first updates the stored copy -- the TLS Secret on
Kubernetes, the store secret on podman (left alone when its stored value already matches) --
so a later restart keeps the new certificate, then loads the certificate over the Solace CLI,
which is what the running broker serves. It acts on every node in the redundancy group on
Kubernetes (`--pod` narrows), and on this host's container on docker/podman, so an HA
container group runs it on each host. Docker keeps no secret store: its container holds the
certificate it was created with until `broker deploy` recreates it, which that deploy offers
because the deploy digest does not match. If
the env file names a Secret it supplies no certificate files for, that Secret is assumed
managed elsewhere (kubectl, cert-manager) and the command refuses rather than guessing, and
with a TLS Secret in play -- named in `kubernetes.secrets.tls.existing`, or derived as
`<kubernetes.name>-tls` from `tls.cert`/`tls.certKey` -- `--remove` refuses too, since the
operator would put the certificate straight back; clear those keys and redeploy instead.
If this env file built that Secret, delete it by hand after the redeploy: once the files are
gone the env file does not own it, so `broker remove` will not. `domain-certs` with neither `dirs` nor
`files` configured is a logged no-op, not an error; a configured `dirs` entry that cannot be
read (missing, or unreadable) IS an error, before anything is uploaded -- it is not skipped.
Every directory is walked one level deep (no subdirectories) for its matching files
(`.cer`/`.crt`/`.pem` by default, or the entry's own `fileExt`), each named
`<last-directory-element>_<filename>`; two certificates that would resolve to the same name
-- across directories, or against an explicit `files` key -- fail the command naming both
source paths. Override a name you do not want by listing that certificate explicitly under
`files` instead. `--remove` walks the same `dirs`/`files` to learn the CA names to withdraw,
so it needs the same directories to still be readable; if a directory has been removed since
`domain-certs` last ran, point `dirs` at wherever the certificates live now (or list the
remaining ones under `files`) before removing. `product-keys` is never applied to the monitor node, which
carries no message spool -- `--pod` narrows it to one node and warns, since a partly-licensed
redundancy group is usually a mistake -- and the broker's CLI output is scanned for errors so
a rejected or nonexistent key is reported as a failure rather than silently accepted. With no
keys configured it says so and does nothing, on both directions, exactly as `domain-certs`
does; the script never echoes the keys back, since the transcript is shown.
`default-vpn` does not touch the default client-username -- that is `default-users`, which
covers every VPN rather than only this one -- and in HA, config-sync replicates both, so
either only needs to run on one node. `default-users` reads the VPN list live from the
broker (`show message-vpn *`), not from the env file, since which VPNs exist is broker
state; parsing zero VPNs is a warning, not a failure.

**The broker stops at the first rejected line, and the exit code says so.** Every
`broker configure` step and `broker perform cli-script` runs its script through the
broker's own `source script ... stop-on-error no-prompt`, the same wrapper
`import-config` applies each chunk with. A Solace CLI script is a sequence of
independent commands, so without that wrapper one rejected line let every later line
run on top of it; with it the broker stops there. The output is always shown and the
uploaded script always removed, whatever happened.

The command then fails if the tail of that output carries one of the rejection keywords
-- one list for the whole tool, shared with `import-config` rather than kept correct
twice. Because the broker stopped, the rejection is the last thing it printed, which is
what makes scanning the tail sound. The error names the keyword it found and never the
line, since a CLI transcript can carry passwords; read the printed output for the
detail.

**A rejected line fails the command.** A CI job that runs a `broker configure` step or
`broker perform cli-script <file>` and gates on the exit code sees a non-zero exit when the
broker refuses a line, and less of the script runs after one.

A few of the other `broker perform` steps have their own operational details. `assert-leader`
in HA reads `show redundancy` ONCE on the node it acts on, and asserts the config-sync leader
for the router and every message-VPN -- which overwrites the mate's configuration with that
node's -- only if the node reports Local Active. Otherwise it fails at once, prints what it
read, and says how to put activity right: on a primary, wait if the group is still forming,
or run `redundancy revert-activity` in the backup's CLI; on a standby backup, run it on the
node that holds activity instead. It never moves activity, never waits and
never reaches the mate, so it needs no SEMP and no `redundancy.backup.addr`. On
Kubernetes it always acts on the primary pod and asks nothing, so `--pod` is refused there
and `--no-prompt` is accepted and ignored. On docker/podman it acts on this host's broker,
with the role detected as for `broker deploy`: a host that is -- or, despite `--pod`, looks
like -- the backup is asked before it asserts, once its read has shown it holds activity (a
standby backup fails without a question); `--no-prompt` answers yes, and declining asserts
nothing and exits 0. The monitor is refused as an invalid operation before anything is read. `semp-login-check`
passes credentials on stdin as a curl config file so the password never reaches an argv,
process list or log, and a failed login is reported as a failure of the login itself -- the
request was made and answered, and the answer was no. On Kubernetes without `semp.adminPass`
it reads the password from the admin Secret the broker uses -- the referenced
`kubernetes.secrets.credentials.existing`, or the operator's generated
`<kubernetes.name>-pubsubplus-admin-creds` -- which needs `get secrets` in the namespace; see
[The admin Secret](configuration.md#the-admin-secret). `gather-diagnostics` asks the broker
for one day of history and a readable `.tgz` bundle by default; `--days N` (at least 1, refused
as a usage error otherwise) widens the history, and `--encrypt` produces the `.tgz.p7m` only
Solace support can open, which is what Solace recommends for anything sent out. Each node's
show-command output arrives beside its bundle as `gather-configs-<host>-<timestamp>.tgz`,
which unpacks to a directory of the same name, so the archives of an HA group extract side
by side. `gather-diagnostics` deletes the
helper scripts it uploads on every path out, and the in-broker archive once it is safely
downloaded; a cleanup failure only warns rather than failing the collection, but a failed
DOWNLOAD fails the command and leaves the bundle on the broker, naming the path to fetch it
from -- deleting it there would destroy the only copy of what was asked for. The bundle and
the show-command archive are retrieved independently, so a failed archive still fetches the bundle;
every node is attempted, and the failures are reported together at the end, naming each
node and where what was collected went. `cli -Apes` exits 0 when the broker refuses
gather-diagnostics, so a run whose output reports no saved bundle warns for that node
instead of passing in silence. A reported bundle path that is not `logs/<file>`, or a host
name that is not a plain name, is refused rather than used in a local file name or an
in-broker `rm -rf`. Whatever an earlier failed run left -- the staging directory, the
archive, or a previous run's `cli-out` and zip -- is cleared before the new output is
archived. `--pod` narrows collection to one node. `cli-script` and `shell-script` take the script's bare file name and
read it from `broker.cliScriptsDir` only -- the current directory is never searched, so
`setup.cli` and `./setup.cli` cannot mean two different files. Any path is refused, even one
into that folder or a subfolder of it: the in-broker name is the base name, so `a/x.cli` and
`x.cli` would land on the same file. A name that is not a regular file in the folder fails
before anything connects, naming the path it looked at (or saying the folder itself is
missing), and TAB offers no file names for either command, since completion never reads the
env file that says where the folder is. `shell-script` deletes the script it uploaded once the run finishes,
even when it failed, and a script that echoes a secret prints it in the output; neither
`shell-script` nor `broker shell` validates or reports on what runs beyond that -- they are
the escape hatch for what this tool does not model. On every platform both run under the
container's `no-new-privileges` bit -- set by the artifact on docker and podman, by the
operator on Kubernetes -- so `su` and `sudo` fail there; see
[What the broker cannot gain](#what-the-broker-cannot-gain).

### Extra CLI users differ by platform

`semp.additionalUsers` reaches the broker on every platform, declaratively -- the
users exist from its first boot, with nothing to run afterwards. What differs is how the
password gets there:

- **Docker / Podman** -- the password is a mounted FILE
  (`/mnt/secrets/username_<username>_password`, pointed at by
  `username_<username>_passwordfilepath`), and the access level rides the artifact as a
  plain setting. Each user gets its own engine secret.
- **Kubernetes** -- both halves ride the pod ENVIRONMENT, from a Secret of its own named
  `<kubernetes.name>-additional-users` that the CR references in
  `spec.extraEnvVarsSecret`.

**Kubernetes is the one place a password reaches the broker as an environment variable
rather than a file, and that is the CRD's constraint, not a choice.** `spec` offers
`extraEnvVars`, `extraEnvVarsCM` and `extraEnvVarsSecret` and no volume passthrough, so
there is no way to mount an arbitrary Secret as files -- `username_<u>_passwordfilepath`
would name a path nothing creates. Anyone who can exec into the pod can read these
passwords from its environment; if that is unacceptable for a given user, do not list them
here. `broker validate` states where they land rather than leaving it to be discovered.

Two consequences worth knowing:

- **The Secret is separate from the credentials Secret, and must be.** `extraEnvVarsSecret`
  is projected with `envFrom`, which turns EVERY key of the Secret it names into an
  environment variable -- pointing it at the credentials Secret would publish the admin and
  monitor passwords too, just to get the extra users in. (Extra `username_<user>_password`
  keys in the credentials Secret are ignored by the operator anyway; verified against a live
  cluster.)
- **Usernames are stricter here.** The kubelet silently DROPS environment variables whose
  names are not letters, digits and underscores, so a username carrying `.` or `-` would
  produce a user with no password, or no user at all. That is refused at load on Kubernetes
  and still allowed on the container platforms, which mount a file.

The broker reads these settings at boot, so changing a password takes effect when the pod
next restarts.

Docker and podman write the password to a file, so they accept the full charset; the broker's
CLI rejects ``:()";'<>,`\*&|`` inside a password typed on a CLI line.

## Docker and Podman mechanics

The `docker` and `podman` halves of the command tree share one implementation for a
**host-local** broker: one container per host, driven over `<runtime> exec`/`cp` (no
operator, no cluster). Only the deploy artifact differs -- Docker renders a compose file
and feeds it to `docker compose` on stdin (`-f -`, with `--project-directory` set to the env
file's directory), so **no compose file is written to disk** -- and a compose file left on
disk is not read and may be deleted; Podman writes a systemd **quadlet**
`.container` unit.
(Docker always deploys through compose -- there is no `docker.mode` key to choose a mode
with. A bare `docker run` cannot recreate an existing container, so re-deploying after an
image-tag bump would fail on a name conflict where compose recreates cleanly. An env file
carrying a `docker.mode` key fails strict decoding as an unknown field.)

On a fresh host, `broker deploy` also creates and takes ownership of the data directory,
confirms the redundancy hostnames resolve, and logs in to the configured registry, before
creating the engine secrets and writing and starting the artifact. That preparation comes
after the question. The order is the engine check, what only reads, the comparison with what is
deployed, the question about a running broker whose artifact or secrets changed, and only then
the preparation and the writes, so a "no", or no terminal, leaves the host as it was: no
directory made, no limit raised, no login made.

**Docker needs no root.** A user in the docker group can deploy and remove a broker. The one
thing asked of the host is that `docker.dataDir` exists or can be created by that user: the
default, `/opt/solace/data`, needs an administrator to create it once. Its owner is then set to
`docker.runAs` in a short-lived container of the broker image, after the registry login, and
`broker remove --delete-data` empties it the same way, as `docker.runAs`. So the image is pulled
before the running broker is touched, and a wrong `image.tag` stops the deploy there; with
`docker.imagePullPolicy: never` the image has to be on the host already. What that container may
do is in [container-security.md](container-security.md#3-run-as-a-non-root-identity).

**The compose project name is declared, not derived.** The generated compose file carries a
top-level `name:`. It is `docker.projectName` (default `solace-event-brokers`). Without it,
compose names the project after the *directory* the file happens to sit in, so generating the
artifact somewhere else -- or renaming that directory -- silently starts a new project and
leaves the old containers, network and
volumes as orphans `docker compose down` cannot find. Declaring it in the file also keeps it visible in
`broker generate`, and the `docker compose up` and `down` calls this tool makes pass it as `-p`. With
the file on stdin there is no directory to derive a name from either. To use a specific
project name, set `docker.projectName`.

**`broker stop` and the restart policy.** On docker, with `docker.restart` at `always` (the
default), the stopped container starts again when the docker daemon or the host restarts. On
podman the stopped unit stays stopped until the next boot, when systemd starts it again; a
rootless unit starts when the user's manager starts, which with linger is at boot.

**`broker status` reports health and restarts.** (On Kubernetes the same command instead
reports the operator's CR conditions, then pods, Services and StatefulSets -- read by name,
only this env file's broker and the objects the operator builds for it, so `get` on each kind
is enough; a section this identity may not read is a `[skip]` row and the report goes on.
`--all` lists every broker resource in the cluster, so it needs `list` on them in every
namespace; when reading every namespace is refused it warns and lists the env file's
namespace.) The listing above it is `ps --all --no-trunc` with an
explicit NAMES, IMAGE and STATUS template, filtered to this container's exact name (so a
sibling called `solace-edge` is never mistaken for `solace`) and printed as a table, with
every string the engine supplied stripped of control characters -- C1 controls included --
before it reaches the terminal. It is deliberately narrowed to NAMES, IMAGE and STATUS: a broker publishes a dozen or more ports, and the
engine's default PORTS column spends most of a terminal line listing both host bindings of
each one, wrapping every other column into illegibility on the one report whose job is to
answer "is it up". The ports are in the env file that chose them and in the artifact
`broker generate` prints. Docker does not run `compose ps` first: it would list the
same single container, carry the same ports, and compose's own `--format` takes only
`table` or `json`, so it cannot be narrowed the way the engine's `ps` can.

**The rows are judged.** In the listing and in the state block, a container that is up and
healthy is `[ ok ]`; one that is up but unhealthy, `exited`, `dead` or `restarting` is
`[fail]`; one that is starting, `created` or `paused` is `[warn]`. A running container that has
restarted is `[warn]` on its restart count, and a count that could not be read is not tagged.
On Kubernetes the waiting reason of every container and init container is read, so a crash
loop or an image that cannot be pulled is `[fail]`, a pod still being created is `[warn]`, and a
deployed broker with no pods is `[fail]`. A `[fail]` row makes `status` exit 1 (see
[Exit codes](#exit-codes)).

After that line it prints a
decoded block: name, image, state, health, restart count, and every path mounted in. Two
fields there are not what the engine's own `ps` or a `--format` template would give you.
*Health* is read under whichever spelling this engine uses -- docker nests it at
`State.Health`, podman at `State.Healthcheck` -- and "no healthcheck configured" is printed
distinctly from "unknown", because those are a deployment choice and a missing answer. On
podman the *restart count* comes from `systemctl show <unit> -p NRestarts --value`, not from the engine:
systemd restarts a quadlet unit by replacing the container, so the engine's own counter
reads 0 on a broker that has restarted twenty times. A negative or non-numeric answer, or none
(systemd answers a unit it does not know with an empty value), is shown as unknown rather than
as a number. `broker status --all` discovers
containers three ways at once and lists what matches any of them, once each and read-only:
the ownership label this tool wrote at deploy (`app.kubernetes.io/managed-by`), a part of
the container name (this tool's default names), and the image's own name -- the last part
of the reference after the final `/`, without the tag or digest, compared exactly against
the Solace broker images this tool knows (standard, enterprise and the `pubsubplus-`
spellings). One deployed by hand under a name this config never mentions still shows up by
its image. Any it finds that this env file does not name gets the engine's
counter instead -- this deployment's unit is not their unit. Nothing listed is ever acted on.
`--detail` adds the full
`container inspect` dump on top. The container's **environment is never printed** on either platform:
on docker the compose secrets are environment-sourced, so secrets appear only as the mount
paths that name them.

**`--watch` keeps the report on screen.** `broker status` (with or without `--all` and
`--detail`) and `operator status` take `--watch`, which re-runs the same report every
`--interval` (default `5s`, at least `1s`, at most `1h`) until Ctrl-C. On a terminal each
refresh clears the screen and redraws under a header naming the command, the interval and the
time; a terminal that refuses the escape sequence falls back to appending. Piped or
redirected -- into a log or through `tee` -- nothing is cleared: each report is appended under
its own timestamped `===` line, so the output stays plain text. A refresh that fails, such
as an unreachable cluster or engine, prints its error on stderr and the watch carries on;
the screen clears before each read, so it stays blank for as long as the read takes. The loop
and the interval bounds are the shared `watch` package's, the same one `solmq-conn-util` runs.
An interval above `1h` is refused as a usage error: a report refreshed less often than hourly
is better run by hand or by a scheduler.

`--tail <count>` prints only the last `count` lines and `--tail 0` only what is logged from
then on; leave it out for every line. Anything but a whole number is a usage error (exit 2).
`broker logs --previous` is Kubernetes only, because a container engine keeps no prior-run
log to read; `--since` is re-serialised through Go's duration parser before it reaches
argv, so e.g. `90m` becomes `1h30m0s` in the command a `-v` trace shows -- expected, not an
error.

**HA verification runs from the primary.** The transport is node-local, so exec reaches
only this host's broker -- but the broker itself is a control channel: the primary's own
`show redundancy` already reports the mate's activity, and the one command
`redundancy-test` needs on the backup, `redundancy revert-activity`, is sent over SEMP to
`redundancy.backup.addr`. Bring
the group up by running `broker deploy --pod <role>` on each host with its own role -- or
omit `--pod` and the role is detected in two passes, announced on stderr: this host's
hostname against `redundancy.*.name` (case-insensitively, tolerating an FQDN on either
side), then -- only if that matched nothing -- this machine's own interface addresses
against `redundancy.*.addr`. The second pass is the cloud case: an instance reports
`ip-10-0-0-12` while the env file names the broker `bkp-host`, so the routername and the
OS hostname are legitimately unrelated and the address is the only thing both ends agree
on. Matching neither fails loud, and matching more than one role fails loud too, naming
every role it matched and how. An explicit role always wins over detection, which is the
escape hatch for a host that matches nothing -- but it is CHECKED against what the host
looks like, and a disagreement WARNS and proceeds. A deploy never prompts over it: the
operator said which node this is, and a deploy scripted across three hosts must not stop to
ask. (`broker perform assert-leader` is the one exception, because what it would do from a
backup is overwrite the primary's configuration -- it asks, `--no-prompt` aside.)
`broker generate` detects the same way but does NOT fail on an unrecognised host: it renders
the primary's artifact with a warning, because it changes nothing and the artifact names the
node it is for, so the fallback is visible in the output you are about to read. Refusing there
would make reviewing another node's artifact from a laptop impossible.
Then run `broker perform redundancy-test` **once, on the primary host**: it confirms the primary healthy, checks
the backup's SEMP service is reachable (before anything is disturbed), releases and
un-releases activity so the backup takes over, then reverts the backup and waits for
activity to come home. Backup and monitor hosts are rejected loud. `broker perform
assert-leader` needs none of this: it acts on this host's own broker, asks first on a backup
host and refuses the monitor. Prerequisite for `redundancy-test`: the backup's SEMP port must be
reachable from the primary host. On the default network (`network.mode` unset) nothing is
published unless it is listed, so every member's `network.ports` has to publish the redundancy
ports (8300-8302, 8741, 55555) for the group to form at all, and the backup's has to publish
SEMP too -- 8080, or 1943 with TLS; the primary reaches it at the host side of that entry. Under
`network.mode: host` it is 8080 or 1943 on the backup's own address. A working HA group only
proves the redundancy ports are open, so the preflight fails loud with the address it tried when
SEMP is firewalled, and refuses before anything is disturbed when the list maps no SEMP port at
all.

**If a `broker perform redundancy-test` run dies partway** (including Ctrl-C, which runs no cleanup), the
group can be left released or failed over. Restore it with `no redundancy release-activity`
on the primary's CLI, or `redundancy revert-activity` on the backup's -- or simply re-run
`broker perform redundancy-test` once the cause is fixed.

Example (HA -- run each line on the matching host; `prod.yaml` is a podman env file):

```
solace-util broker deploy --pod primary -e prod.yaml   # on the primary host
solace-util broker deploy --pod backup  -e prod.yaml   # on the backup host
solace-util broker deploy --pod monitor -e prod.yaml   # on the monitor host
solace-util broker perform assert-leader -e prod.yaml        # on the primary (a backup host asks first)
solace-util broker perform redundancy-test -e prod.yaml     # on the primary only -- drives the whole group
```

Naming the role explicitly is what to do when a host matches no `redundancy.*` entry (or
matches more than one); when it does match, `solace-util broker deploy -e prod.yaml` alone
on each host detects and announces the same role.

**One host runs one node: this tool does not deploy an HA group onto a single host.** The
three nodes are meant to fail independently, and a single host is one failure for all of
them. The layout also cannot be built from one env file: every role on a host gets the same
`<docker|podman>.name`, and so the same container, quadlet unit or compose project, data directory
and secret names -- so deploying a second role on a host that already runs one does not add
a node, it **replaces** the one that is there (a changed unit, so under the usual restart
prompt, or at once with `--restart` or `--no-prompt`). With host networking the three would also contend for
the same ports. Role detection refuses a host that matches more than one `redundancy.*`
entry, which is what an env file pointing every role at one machine produces; `--pod` skips
detection but does not make the layout work. Run each role on its own host, as in the
example above.

**A standalone broker names itself after its host.** `redundancy.<role>.name` is the
routername and the container's hostname, and with one node it is always this machine --
so leaving `redundancy.primary.name` out of a standalone docker/podman env file is
supported, and the host's own OS hostname is used, reported as `:: routername not
configured; using this host's name: <host>`. It is settled once, at load, so the check
report, the DNS check, the rendered artifact and `validate` all name the same broker. HA
is the opposite and stays mandatory in all three: each name keys that node's entry in a
group table every host renders, and no host can fill in another machine's.

### Which user the broker runs as

Both artifacts always carry a `-u` equivalent -- quadlet `User=`/`Group=`, compose `user:` --
so `<docker|podman>.runAs` overrides whatever USER the image declares. The default is chosen by
platform, and for podman by whether it is rootful (`podman.rootful`, default rootless):

| Deployment | Default `runAs` | Why |
| --- | --- | --- |
| docker | `1000001:0` | the image's own user and group. The engine is privileged, so container uid 0 would be **host root** |
| podman, rootful | `1000001:0` | same reason |
| podman, rootless (the default) | `1000:0` | the image's uid is unreachable here (below), so a low id the stock subuid allocation covers |

The rootless split is arithmetic, not preference. A rootless container's uids are drawn from
the invoking user's subuid range, and a range has to reach the id itself -- so uid `1000001`
would need **1000002** entries against the 65536 `useradd` allocates by default. `1000` needs
1001, which a stock range covers.

**The gid is 0 everywhere**, which is the group the broker image expects and also the one gid
that costs nothing on either side: rootful maps it to the root group, and rootless maps
container gid 0 to the invoking user's own primary group. So a rootless deployment needs a
**subuid** allocation but no subgid one: id 0 always passes the `id mapping` row, even for a
user with no subgid allocation at all.

It is worth being explicit about what uid 0 means in each mode, because it is the usual
source of confusion:

| Container id | Rootful host id | Rootless host id |
| --- | --- | --- |
| uid `0` | **root** | the invoking user -- unprivileged |
| uid `1000` | 1000 | `subuid_start + 999`, e.g. 100999 |
| uid `1000001` | 1000001 | needs a hand-allocated range |
| gid `0` | the root group | the invoking user's own primary group -- no subgid needed |

So `runAs: "0:0"` is genuinely safe on rootless (it is just you) and is the setting to
reach for if you want the bind-mounted data directory readable from the host without
`podman unshare`. It needs no subuid allocation at all. The cost is that the broker runs as
container-root, with no in-container isolation.

Changing `runAs` on an existing deployment changes who owns the data directory. `broker
deploy` re-chowns it on every run, so a redeploy heals it -- but the broker must be restarted
to pick the new identity up, and on rootless the host-side ownership moves into the subuid
range.

### What the broker cannot gain

Both artifacts also deny the broker any privilege beyond that identity, following rules 1 and
2 of [container-security.md](container-security.md). The compose file states
`privileged: false`, drops every capability with `cap_drop: [ALL]` and lists
`no-new-privileges=true` under `security_opt:`; the quadlet unit carries `NoNewPrivileges=true`
and `DropCapability=all` in its `[Container]` section. Docker's `privileged` default is
already false and is written out so the artifact shows it. `no_new_privs` is off by default on
both engines, and neither engine drops a capability unless told to, so those lines are what
actually set them. There is no key to turn any of them off.

What it changes: no process inside the container can gain privileges through a setuid binary
or file capabilities, so `su`, `sudo` and helpers like them stop working in there. Nothing this
tool runs inside the container relies on them -- SEMP calls, CLI scripts and diagnostics all
run as the container's own user -- but your own content might: a custom `healthCheck.cmd`, a
`shell-script` body, or what you type at `broker shell`. With every capability dropped, no
process in there can open a raw socket, change a file's owner, or override the permissions
on a file it does not own -- none of which a non-root broker does. Root
inside the container is still reachable from the host with `<runtime> exec -u 0 <name> ...`,
which sets the uid directly rather than escalating, but it holds no capabilities either: fix
ownership from the host side instead (`podman unshare chown` on rootless), or add
`--privileged` to that one `exec`. The settings do not change who the broker runs as, on a
rootful engine or a rootless one.

A change to these lines is a changed artifact, so a running broker needs a restart to pick it
up. It is asked for, as with any changed artifact -- see
[Re-deploying is safe and explicit](#re-deploying-is-safe-and-explicit).

**Networking.** An env file with no `network` block gets the engine's default network (the
project network on docker, `private` on podman), and `network.ports` is never defaulted, so
nothing is published. A restart that applies such a change takes a host-networked broker off
the network -- clients cannot connect, and an HA group cannot re-form -- and declining it
still leaves the new artifact in place for the next restart to pick up. To keep the host's
network, set `<docker|podman>.network.mode: host`, or list in `network.ports` what must stay
reachable: SMF (55555), SEMP (8080, or 1943 with TLS) and, on an HA member, the redundancy
ports 8300-8302 and 8741.

### Rootless podman prerequisites

Rootless is the default (`podman.rootful` unset): it deploys as an ordinary user, and a rootless host needs preparation
most of which this tool deliberately does **not** perform. `validate` and the first step of
`broker deploy` read the same block, so there is one definition of a ready host; they differ
only in what they are allowed to do about it. `validate` never changes anything, as its help
promises:

| Row | What it asserts | If it fails |
| --- | --- | --- |
| `euid` | rootless (the default): not root. `podman.rootful: true`: root. Root without `rootful: true` is refused, and so is `rootful: true` as an ordinary user | refused before any row is read and before `podman info` runs, exit 2. Re-run as the account the file names -- the rootless user itself, without `sudo` -- or set `podman.rootful: true` and run as root. Rootful is never assumed. Probed as the wrong account every row below would answer about a user the deploy never uses |
| `user session` | `XDG_RUNTIME_DIR` names a directory that exists (`sh -c 'test -d <dir>'`: exit status 1 is a missing directory, any other failure is a probe that could not run) | you are under `sudo`/`su`/cron, or the user has no session |
| `id mapping` | `podman info` shows a subuid/subgid range that reaches `podman.runAs`; container id 0 is the invoking user and always passes | an administrator allocates or widens it (below), then you run `podman system migrate` |
| `linger` | `loginctl show-user <uid> --property=Linger` reports `yes` | **`broker deploy` enables it for you**; `validate` reports it, and its refusal names the account and the `loginctl enable-linger` command |
| `user systemd` | `systemctl --user` answers | `systemctl --user start podman.socket` |
| `data dir` | `podman.dataDir`'s nearest existing parent is writable, or the directory is already writable inside the user namespace | move `dataDir`, or pre-create and chown it |

The container's rlimits are checked too, but not here: they bind every engine, so they have
[a section of their own](#the-limits-the-container-actually-gets).

The `euid` row is not a row that can be repaired at all -- it is the precondition the rest of
the block runs under, and the only fix is a different invocation.

**What decides whether a row is repaired: the privilege it needs, not how easy it is.** The
tool already performs several unprivileged host changes during prep -- `mkdir -p`, `chmod`,
`chown`, `podman unshare chown`, `podman login` -- and enabling linger for the invoking user
is in exactly that class. The rows it will not touch are the ones that would need root, because a
tool that escalated on your behalf would defeat the point of running rootless at all. Note
which way round the privileges actually go:

| Operation | Privilege |
| --- | --- |
| `podman unshare chown` (what prep runs) | must **not** be root -- it enters the user namespace rootless podman already runs in |
| `loginctl show-user ... --property=Linger` (what the check runs) | none; a D-Bus read of your own user |
| `loginctl enable-linger`, no username (**what prep runs**) | none in the ordinary case: it targets the caller's own account, which polkit's `set-self-linger` grants to an active session |
| `loginctl enable-linger <other-user>` | admin authentication -- and prep never issues this form, because it passes no username at all |
| widening `/etc/subuid`, or a `user@.service` drop-in | root, so these are reported and refused |

polkit can still decline the self form -- a session that is not active under some SSH and cron
setups, or a distribution that has tightened `org.freedesktop.login1.set-self-linger`. Prep
says so when that happens, and names the administrator's `loginctl enable-linger <user>` as
the way round it.

**What prep does to the two directories.** `podman.dataDir` is created, made `775`, and
then handed to the container with `podman unshare chown`. Both the chmod and the chown run
**inside the namespace**: on a re-deploy the directory already belongs to that subuid, so a
host-side `chmod` is refused outright, while inside the namespace you are root either way.
The mode matters because after the chown the directory belongs to a subuid nobody can
become, and since container gid 0 maps to your own group, the group bit is the only thing
that keeps it writable from outside the container. That is also why the `data dir` row asks a second
question -- a directory prep has already handed over fails a plain `test -w` by design, so
the row re-asks inside the namespace and accepts a host that is simply ready.

**Where subuid ranges come from.** Usually nowhere you have to think about: `useradd`
allocates one at account-creation time from `/etc/login.defs` (`SUB_UID_MIN` 100000,
`SUB_UID_COUNT` 65536 by default), so an ordinary interactive account already has
`you:100000:65536` and covers the `1000:1000` default with room to spare. The accounts that
arrive with **nothing** are worth knowing before you go asking: those made with `useradd
--system` (a plausible way to create a broker service account), directory accounts from
LDAP/AD/SSSD, which are not in `/etc/subuid` at all, and accounts predating the distribution
enabling auto-allocation. The `id mapping` row reports that case as a failure rather than
skipping it, because podman then maps only container id 0 and every non-zero `runAs`
becomes unusable with nothing on screen to explain it.

**What to hand an administrator.** The rows that need root print these, naming your account
literally so the command can be forwarded as-is; they are collected here so you can send them
on without re-running anything. First, as yourself, see what you have:

```
grep "^$(id -un):" /etc/subuid /etc/subgid
cat /proc/sys/fs/nr_open
systemctl show user@$(id -u).service -p LimitNOFILE -p LimitMEMLOCK -p LimitCORE
```

Then the privileged steps, if those came up short:

```
# subuid/subgid range -- the failing row prints this line with the range and account
# already filled in; it reads /etc/subuid and /etc/subgid and proposes the next FREE
# block, so it does not overlap another account
sudo usermod --add-subuids <start>-<end> --add-subgids <start>-<end> <user>

# rlimit ceiling for every rootless container this user runs, in
# /etc/systemd/system/user@<uid>.service.d/99-solace.conf -- this is what bounds the
# container. Scoped to the uid: user@.service.d would raise it for EVERY user on the host
[Service]
Delegate=cpu cpuset io memory pids
LimitNOFILE=2448:1048576
LimitMEMLOCK=infinity
LimitCORE=infinity
# then `sudo systemctl daemon-reload`, and the user's manager is restarted -- log out of
# every session on this host and back in, or `sudo loginctl terminate-user <user>`

# and /etc/security/limits.d/99-solace.conf, which bounds what you run against the
# container from a login shell -- podman exec, an interactive podman run, the admin
# commands. Needs a fresh login to take effect
<user> hard nofile 1048576
<user> soft nofile 2448
<user> hard memlock unlimited
<user> soft memlock unlimited
<user> hard core unlimited
<user> soft core unlimited
# (core in KB: with podman.ulimits.core lowered to a byte count, that count / 1024)

# only if podman.dataDir is somewhere this user cannot create
sudo mkdir -p /opt/solace/data && sudo chown <user> /opt/solace/data
```

And finally, back as the rootless user, with no root at all:

```
podman system migrate
```

`podman system migrate` is what makes a changed subuid range take effect for containers and
storage that already exist. Setting `podman.dataDir` to something under your own
home (`~/solace/data`) removes the third step entirely.

**The quadlet directory.** A rootless unit is written to `$XDG_CONFIG_HOME/containers/systemd`, or
`$HOME/.config/containers/systemd` when that is unset; a rootful unit goes to
`/etc/containers/systemd`, and there is no key to move either. The directory is worked out
when the env file loads, and a relative `XDG_CONFIG_HOME` (which podman's generator cannot use
either) or a home directory that cannot be resolved stops the load with exit 2 instead of
writing the unit somewhere systemd never looks. The generator runs
under the user's systemd manager, so an `XDG_CONFIG_HOME` exported only from a shell profile is
not seen there: set it for the manager too.

**The session variables are set for you too.** `systemctl --user` and
`loginctl` reach the user bus through `XDG_RUNTIME_DIR` and `DBUS_SESSION_BUS_ADDRESS`, and
both are unset under `sudo`, `su` and bare cron. Those describe *this invocation* rather than
the host, so when either is empty it is derived -- `XDG_RUNTIME_DIR=/run/user/<uid>` and
`DBUS_SESSION_BUS_ADDRESS=unix:path=$XDG_RUNTIME_DIR/bus` (the shared
`rootless.Host.UserSession` rule, exported once per run). A value you already set is never
overwritten, and the report says which half came from where:

```
[ ok ] user session: XDG_RUNTIME_DIR=/run/user/1000 (derived) DBUS_SESSION_BUS_ADDRESS=unix:path=/run/user/1000/bus (derived)
```

The runtime directory is proven to exist **before** either variable is exported, because a
derived path to a directory that is not there turns a clear "you are under sudo, or this user
has no session" into an obscure systemctl failure several rows later. Every podman command
that drives systemd gets the same treatment, not just `validate` and `deploy` -- `broker
start`, `stop`, `restart`, `remove` and `status` never call the prep step but need the same
bus.

Boot-start is where linger bites hardest, and why prep enables it rather than asking: the
quadlet carries `WantedBy=default.target`, but without lingering systemd tears the user's
instance down at logout and starts nothing at boot, so the user's units -- the broker among
them -- simply disappear when you log out. It is worth knowing that linger is scoped to the **account**, not to this
deployment -- it makes every one of that user's services survive logout, and `broker remove`
does not turn it off again.

### Re-deploying is safe and explicit

`broker deploy` on Docker and Podman works in the order **engine check, read, compare, ask,
prepare the host, write**. It works out what would change before it writes or restarts
anything: what is deployed is compared
with what this env file would deploy, and only a **running** broker that would be restarted
or recreated for a change is asked about. A "no" leaves the host exactly as it was -- no
file written, no secret stored, no container touched -- so the next deploy asks again. The
host preparation (the host limits and, on podman, the readiness block with its repairs, the
data directory's `mkdir`, `chmod` and `chown`, the DNS check and the registry login) comes
after the answer, so a "no", or a run with no terminal and no flag, makes none of those
changes either.

What is compared, and how the platform acts on it:

- **Docker.** The compose file goes to `docker compose` on stdin (`-f -`, with
  `--project-directory` set to the env file's directory); nothing is written to disk. The
  file carries one container label, `solace-util.deploy-sha256`, whose value compose fills
  from the environment `broker deploy` gives it: the digest of the file **and of every value
  the compose child receives** -- every password, the pre-shared key, the certificate bundle.
  Compose recreates a container when its service configuration changes, but a secret's
  *content* is not part of that configuration, which is exactly the gap the label closes: a
  changed file, a rotated password and a renewed certificate all change the label, so compose
  recreates the container, and an unchanged deploy changes nothing. The tool always runs
  `compose up -d` and leaves the decision to compose. The digest is also how it *predicts* the
  recreate: before `up`, it asks the engine whether the broker is running (a `ps` that cannot
  answer aborts the deploy naming the container, never a guess), and if so reads the running
  container's label with `container inspect`. A different label, no label or an inspect that fails counts as changed, and you are asked first.
- **Podman.** The unit rendered for this deploy is compared with the file on disk (a missing file is a
  change), and each secret's stored value with the configured one, read back from the store
  (`podman secret inspect --showsecret`, podman 4.7 and later; on an older podman, or when the
  version cannot be read, every secret counts as changed and nothing is read back). Only what
  changed is written -- the secrets that differ, the unit if it differs --
  `daemon-reload` runs only when something was written, and an unchanged deploy writes and
  restarts nothing. A redeploy also removes every secret the previous unit mounted that the
  new one does not (one `podman secret rm --ignore`, read from the unit on disk before it is
  replaced), after the new secrets are written and before the start or restart; a first
  deploy removes none, and a failed removal fails the deploy.

The outcomes:

- **Unchanged, broker running** -- left alone. Docker runs the plain `compose up -d`, which
  compose leaves as it is; Podman does nothing and says so. Nothing is asked. With `--restart`
  it is recreated or restarted anyway (Docker adds `--force-recreate`).
- **Changed, broker running** -- you are asked before it is restarted or recreated.
  `--restart` pre-approves and asks nothing, and `--no-prompt` approves too. With no terminal
  and no `--no-prompt` the deploy **fails with exit 1**, naming `--no-prompt`, **before it
  changes anything**; a reply of `n` is a decision, not a failure: the deploy prints that
  nothing was changed and exits 0. A rotated password or a renewed server certificate is such a
  change. It is deliberately a decision
  of its own: dropping messaging traffic is not something a script should do by accident.
- **Broker not running** -- nothing to protect, so nothing is asked. Docker runs `compose up
  -d` without `--force-recreate`: compose starts an unchanged container and, because the
  label covers the secrets, recreates one whose file or secrets changed. Podman writes what
  changed, reloads and starts the unit; that start re-reads the store, **which is assumed from
  quadlet's own container replacement at unit start and has not been independently
  verified**. Podman reads the unit's state from the word `systemctl is-active` prints on
  stdout (its exit status says nothing a stopped unit and an unreachable systemd do not
  share): `active` and `reloading` both count as running. An unanswered probe there reads as
  "not active", which takes the plain start -- a no-op on a running unit -- so the change is
  written but the running service keeps its old unit until it is restarted.
- **Not predicted: a new local image under the same tag.** Compose recreates the container
  for that on its own, but it is neither the artifact nor a secret, so no question covers it:
  the platform decides.

A preview (`broker generate`, or any dry run) asks nothing and counts every artifact and
secret as changed, the way it always has.

This is what makes an image-tag bump a one-command upgrade: edit `image.tag`, then
`solace-util broker deploy --pod <role> -e prod.yaml` and answer the question, or add
`--no-prompt` (or `--restart`) in a script. `systemctl start` on an already-active unit is a
no-op, which is why Podman restarts explicitly after a change rather than relying on the
start.

**Secrets.** `broker deploy` externalizes every secret before applying the artifact, so no
value is ever written into the compose file or quadlet unit (see the table under
[Rendering without applying](#rendering-without-applying) for the names and
paths). Podman loads them into its own secret store (`podman secret create --replace` on 4.7
and later, else `podman secret rm --ignore` then `podman secret create`; value on stdin) and the
unit mounts them, and a redeploy removes every secret the previous unit mounted that the new
one does not; Docker's compose file names a host environment
variable per secret, and `broker deploy` sets those variables for its own `docker compose`
process, so no value ever reaches an argv, a file, or the compose file on stdin. A missing
value fails the deploy loudly rather than starting a broker without a password.
`redundancy.psk` never gets that far: it is mandatory in an HA container group and an empty
one is refused at LOAD, with the `openssl rand -base64 32` command in the message. Nothing
here generates it -- a key one host invented is a key the other two never see.

What that does and does not buy you: **nothing is written next to the artifact** (no
plaintext file a project-directory backup, `tar`, or non-root user would pick up, and
nothing to clean up on teardown -- on Docker there is no compose file on disk at all), but the value still ends up at rest -- Docker
materializes each secret into the container's own filesystem as a `0444` root-owned file
at the absolute `target:` the compose file names (`/mnt/secrets/<setting>`), which is the
same at-rest exposure class as podman's store. It is not in the container's environment, so
`docker inspect` does not show it. That includes the server certificate's **private key**,
which arrives on the same channel and lands at the same `0444` inside the container -- the
same treatment the admin password already gets there, in a container that runs only the
broker.

**The server certificate is a secret on both engines, and never a host file.** The broker
needs the private key and the certificate in ONE file, so this tool builds that bundle --
`tls.certKey`, then `tls.cert`, then the `tls.cas` chain -- and hands it over like any other
credential: docker through
the compose child's environment, podman through its secret store as
`<name>-tls-servercertificate`. Both mount it at `/mnt/certs/server/tls.pem`,
`0444`, so the broker can read it whatever `runAs` it runs as, root or not. The secret name
is derived from `<docker|podman>.name`, the same scheme every other secret uses, so two
deployments on one host collide only if they also share a container name and a unit file,
which the engine and systemd already refuse; rootful and rootless deployments keep separate
secret stores.

**A digest is how `broker deploy` notices a renewed certificate, or a rotated password**, on
every platform, even though the unit, compose file or CR itself did not change. On Podman every
store secret -- the certificate and each credential -- is compared by reading its stored value
back (`podman secret inspect --showsecret`, podman 4.7 and later) and comparing it with the
configured one in memory; an equal one is left in the store, and a different, absent or
unreadable one is rewritten. No label is written, since a label would put something derived
from the value on the command line, and the value read back is never printed or logged. On a
podman below 4.7, or one whose version cannot be read, there is nothing to read back with, so
every secret counts as changed. Docker has no secret object to read, so
one container label, `solace-util.deploy-sha256`, covers the compose file and every value the
compose child receives, the certificate bundle included: the file names
`${SOLACE_DEPLOY_SHA256:-}`, filled from the compose child's environment like the secrets
themselves, so the file stays byte-identical across a renewal and holds no digest. Kubernetes
puts the certificate's `solace-util.sha256` as an annotation on the TLS Secret this env file
builds (a label value stops at 63 characters; the digest is 64). On every platform the
certificate digest covers the `tls.cas` chain too, so a renewed CA is noticed like a renewed
certificate. The rule is the same everywhere, and since the name is derived the comparison
decides alone: a **matching** one leaves the secret as it is; a **different or missing** one
means it is applied and, **if the broker is
running**, you are asked before it restarts -- `--restart` or `--no-prompt` answers, and a
non-interactive run without either fails before it changes anything on docker and podman
(Kubernetes leaves it running and says how to finish). A broker that is not running is
simply deployed with the new certificate. The restart is the platform's own: podman restarts
the unit, docker recreates the container, and Kubernetes restarts every pod in `broker
restart`'s rolling order, since a Secret's content is not part of the pod template and the
operator does not roll pods for it. If the same Kubernetes deploy also changed the CR, the
operator may already be rolling the pods with the new Secret mounted, and declining is then
the right answer. `broker configure server-certs` is the way to apply a renewed certificate
with no restart at all.

A file named `<name>-tls-servercertificate.pem` left on a host holds the server's private key.
solace-util does not read it and does not delete it: delete it by hand.

**Nothing prints the secret values on a container platform.** `broker deploy` creates them
itself -- podman through its secret store,
docker by passing them to the compose child's environment. If you run `docker compose up`
by hand against the generated file, you must export the variables it names yourself; unset,
compose refuses.

**Rotating a secret** is a change like any other: a new password or PSK changes no artifact
(its value lives in the config and, for Docker, only in the environment), but it changes the
digest, so `broker deploy` notices it, asks before it restarts a running broker, and applies
it. On Podman only the secret that changed is rewritten. `--restart` or `--no-prompt`
answers the question for a script, and `broker deploy --restart` still recreates or restarts
a broker whose deploy did not change.

**A half-finished podman deploy is redeployed.** The unit carries a digest label of its own
text. A deploy compares that label, and the secret IDs the running container recorded, with
the unit it is about to write and the IDs the podman store holds now. Any difference, or any
failure to read either side, counts as changed and reloads systemd, so a deploy that stopped
after writing the unit and before the container restarted is finished by the next one.

**A secret the env file does not name stays.** Deploy and remove act only on the secret
names the current env file derives; nothing an earlier file made is looked for. The exception
is podman `remove`, which reads the deployed quadlet unit before deleting it and removes the
secrets its `Secret=` lines name that carry this deployment's secret-name prefix (a dropped
key's secret included); with no unit file it removes the names the env file derives. To remove
one by hand: `podman secret rm <name>` as
the user that deployed (`podman secret ls` lists them), or on Kubernetes `kubectl delete
secret <name> -n <namespace>` -- the server certificate's Secret holds the private key.

**Config source.** The container platform has no separate config namespace: its post-deploy
`config` steps read the platform-neutral `broker.*` fields -- `broker.domainCerts`,
`broker.productKeys`, `broker.hostDiagnosticDir`, `broker.cliScriptsDir` -- shared verbatim with
Kubernetes, plus `tls.cert`/`tls.certKey` (server certificate) and `semp.adminPass`
(SEMP login); the `redundancy.*` names drive role detection for `broker perform assert-leader` /
`broker perform redundancy-test`, and `redundancy.backup.addr` is also read at verify time -- it is where
`redundancy-test` reaches the backup's SEMP service from the primary (`assert-leader` never reaches the
mate). The rest of the `redundancy.*`
table and `redundancy.psk` are consumed earlier, by `broker deploy`, which externalizes the
key as a secret -- it does not create it, and no command here writes to an env file.
Container-only knobs live under `docker.*` /
`podman.*` (the client keys, container name, data dir, network mode, rootful).
See a bare `solace-util examples`, or the same text at [env/sample.yaml](../env/sample.yaml).

## Rendering without applying

`generate <target>` is the one, dedicated way to review the exact artifact a command would
apply before it touches a cluster or a host. There is no `--dry-run` and no per-command
render flag. It prints to stdout and changes nothing: it runs no external command at all,
which is what makes it the safe way to inspect an env file you did not write (see
[The client keys are executable content](configuration.md#the-client-keys-are-executable-content)).
On podman it is also the one command that does not check `podman.rootful` against your
account, for the same reason -- a rootless file renders under `sudo` and a rootful one
renders on a laptop, so what you read is the artifact the file describes:

```
solace-util broker generate -e dev.yaml                            # namespace + Secrets + CR (kubernetes)
solace-util operator generate -e dev.yaml                          # namespace + regcred + bundle (kubernetes)
solace-util broker generate -e dev.yaml --platform docker          # the compose file
solace-util broker generate -e dev.yaml --platform podman          # the quadlet unit
```

`generate` is a command with a named target rather than a flag on `broker deploy`, on
purpose: an artifact you meant to inspect and a cluster you meant to change should not be
one typo apart.

**Use `-o/--out` rather than `>` to keep the artifact.** Shell redirection is not atomic
and is shell-dependent: what the shell does to the bytes happens after the command has
exited, so nothing inside it can prevent it -- `-o` sidesteps the shell entirely:

```
solace-util broker generate -e dev.yaml -o solace.yaml
solace-util operator generate -e dev.yaml -o operator.yaml --no-prompt
```

It buys three more things over a redirect: the file appears only if the render SUCCEEDED
(a shell truncates the target before the command even runs, so a failure leaves a
half-written file that looks like output), the secret-bearing Kubernetes stream stays out of
terminal scrollback, and the file is written beside the target and renamed over it, so a
failed write leaves the previous file whole. An existing path is confirmed before it is
replaced -- `--no-prompt` answers yes, and a run with no terminal keeps the file and says
which flag would have proceeded. A symbolic link, a directory or a device named by `-o` is
refused before anything is asked.

The file takes the mode the umask gives it, as a shell redirect does -- `0644` under the
common `022`, so every user of the host can read it. `broker generate` on Kubernetes,
`operator generate`, `convert` and `export-config` put secrets in it: set `umask 077`
first on a shared host. The new file belongs to whoever ran the command, and replacing a
file needs write permission on its directory.

The same `-o`/`--no-prompt` pair is on `examples` and `convert`: every command whose output
is an artifact you keep answers the overwrite question the same way. There is no `--force`.

**On docker and podman, secrets are never part of a deployment artifact.** Each one lives
in podman's secret store or in a host environment variable the compose file names, and the
quadlet unit and compose file reference it by name only -- so their `broker generate`
output is safe to review, diff and share.

**On Kubernetes the opposite is true, and there is only one command.** A Secret manifest IS
the artifact, so `broker generate` and `operator generate` carry the admin password, the
pre-shared key, the TLS private key and the registry credential in base64. There is no
secret-free variant to reach for. Treat that
output exactly like the env file it came from.

`operator deploy` issues up to three applies when registry credentials are configured
(`image.user`/`image.pass`, or their `*Env` equivalents) -- the operator namespace, then the
fixed-name `regcred` image-pull secret into it, then the rest of the bundle -- and up to two
otherwise (namespace, then bundle; there is no `regcred` to apply without credentials to
build it from). The namespace is applied only when it is not there yet. Everything it applies is byte-for-byte what `operator generate` prints, and
the ordering is what makes a first install work -- the secret is namespaced, and the
namespace only exists in the bundle.

The broker's own settings -- routername, redundancy, the scaling knobs -- are inlined into
whatever `broker generate` renders: `Environment=` lines in a quadlet unit, an
`environment:` block in a compose file, `spec.systemScaling` in the CR. There is no
separate command for them, because there is no separate artifact.

**Every platform hands the broker its secrets as files**, read through the setting's
`*filepath` variant, and named after the setting they feed -- so the layout inside a
container matches the data keys of the equivalent Kubernetes Secret:

| Secret | In-container path | Host-side name |
| --- | --- | --- |
| `semp.adminPass` | `/mnt/secrets/username_admin_password` | `<name>-admin-password` |
| `semp.additionalUsers[].password` | `/mnt/secrets/username_<username>_password` | `<name>-user-<username>-password` |
| `redundancy.psk` (HA) | `/mnt/secrets/redundancy_authentication_presharedkey_key` | `<name>-redundancy-psk` |
| `tls.certPassphrase` | `/mnt/secrets/tls_servercertificate_passphrase` | `<name>-tls-passphrase` |
| `tls.cert` + `tls.certKey` (+ `tls.cas`) | `/mnt/certs/server/tls.pem` | `<name>-tls-servercertificate` (one file: the key, the certificate, then the chain, each starting on a line of its own) |

The host-side name carries `<docker|podman>.name` (default `solace`; `<name>` above) so two
brokers on one host never share a podman store entry or a compose variable. On Kubernetes the
operator mounts the credentials Secret itself -- the one this tool builds, the one you
reference, or the one
it generates ([The admin Secret](configuration.md#the-admin-secret)) -- so the only data keys
that matter are `username_admin_password` and `username_monitor_password`.

## Converting a bash env file

`solace-util convert` turns a bash env file (the shell file the bash deployment scripts source through `000-env.sh`) into the YAML this tool reads:

```
solace-util convert bash/env/prod -o prod.yaml                 # kubernetes flavour
solace-util convert bash/docker-podman/env/prod -o prod.yaml   # docker/podman flavour
solace-util validate -e prod.yaml
```

It names every variable it cannot carry over on stderr, never drops one silently, and writes only
what the file set. The mappings for `KUBE`, `CONTAINER_RUNTIME` and the Secret names, and what
is left out, are in
[configuration.md](configuration.md#converting-a-bash-env-file-solace-util-convert). A
Secret the bash file names with the password behind it is written as material (`semp.adminPass`)
with a warning that the Secret stays behind in the cluster: this tool builds its own under the
derived name, and the one it left is yours to delete when nothing uses it.

`convert` re-reads and validates what it wrote, and says so when the result will not load. Check
the result yourself with `validate`: it reads the whole file; the shared check prints every problem at once, one per line, each with
the key's full path and never its value, and this tool's own rules then report the first
failure. Fix and run it again. Every other command
needs only the keys it uses, so a file with fewer keys can run `broker status`.

## Removing a broker: what stays, what goes

There is one removal per noun: **`broker remove`** and **`operator remove`**. Each keeps the
layer that is expensive or impossible to get back **by default** -- the broker's persistent
data (Kubernetes PVCs, or the container's data directory), and the operator's CRDs.

`broker remove` deletes the broker resource, then this deployment's secrets, then considers the
namespace. `operator remove` never removes the operator's own namespace, and prints the
`kubectl delete namespace` line to finish by hand, so the outcome is stated rather than
inferred. The operator's image-pull secret is removed either way.

Only the Secrets this tool built are deleted: an admin, TLS or image-pull Secret the env file
only names stays where it is managed. With neither `semp.adminPass` nor
`kubernetes.secrets.credentials.existing`, the admin password lives only in the operator's generated
`<kubernetes.name>-pubsubplus-admin-creds`, which is deleted with the broker while the data
is kept. `broker remove` says so before it asks, with the command to copy the password: a
later deploy onto that data needs it, because the broker reads its password only on a fresh
data volume, and `broker deploy` refuses to let the operator generate a new one over the kept
data ([The admin Secret](configuration.md#the-admin-secret)).

Deleting the CRDs is the sharper of the two layers, because they are cluster-wide -- it
cascade-deletes **every** PubSubPlusEventBroker in the cluster, including ones this env file
has never heard of. So `--delete-crd` refuses outright while any PubSubPlusEventBroker still
exists anywhere -- each is named `<namespace>/<name>` in the refusal, and a failure to even
list them refuses too, as does an identity that may not list them in every namespace (that
list is read for real before the first delete, not probed with the writes). The
refusal comes **before anything is deleted**: the operator stays installed and the error says
so, so a retry once the brokers are gone does the whole job. Without `--delete-crd` the CRDs
are kept and nothing about them is asked or required.

### The layer flag raises the question

The `--delete-*` flag does not answer the question, it **asks** it. Learning the contract on
one removal teaches the other:

| `--delete-data` / `--delete-crd` | `--no-prompt` | Terminal | Outcome |
| --- | --- | --- | --- |
| no | either | either | Layer **kept**. Nothing is asked about it. |
| yes | no | yes | Prompted; only an exact, case-insensitive `yes` deletes it. |
| yes | yes | either | **Deleted**, unattended. |
| yes | no | no | **Fails** with exit 1 and an error naming `--no-prompt`, before anything is deleted. |

So a fully unattended removal that also drops the data is `--delete-data --no-prompt`: the
two flags answer different questions and deliberately **compose**. There is no global
`--yes` -- one silencer per command beats two flags whose overlap has to be memorised.

The last row is the one worth reading twice. A scripted removal cannot lose data by
omission, and it cannot lose it by *asking* either: without a terminal to answer the
question, the run fails and names `--no-prompt` rather than proceeding in silence.

On docker and podman the directory `--delete-data` empties is exactly
`<platform>.dataDir`, which is why that key is **required to be an absolute path**
and is the one host path not resolved against the env file's directory: what a recursive
delete points at should never move because of where the command was run from
([configuration.md](configuration.md#relative-paths-resolve-against-the-env-file-not-the-current-directory)).

The directory itself **stays**; only its contents go. Prep gave it an ownership and a mode
the next deploy depends on -- on a rootless host a subuid mapping only `podman unshare` can
restore -- and it may sit under a parent this user cannot write to, so re-creating it is not
always possible. What the flag promises is that the broker's data is gone, not the mount
point. On docker the emptying runs in a container of the broker image, so `--delete-data` there
needs `image.name` and `image.tag` in the env file; without them it is refused before anything is
removed. It runs as `docker.runAs`, so a file another user put in the directory may be refused:
the removal then fails, saying that the broker is gone and the directory is not empty.

Two more properties hold on every path:

- **On `operator remove`, the CRD question is not even asked when a broker still exists.**
  Its answer is already fixed to "keep", so prompting would invite a "yes" this tool will not
  honour. A warning names what was found. An explicit `--delete-crd` still runs into the
  refusal above rather than being downgraded to "kept": naming the flag earns a loud failure
  listing the brokers in the way, not a silent no-op.
- **A PVC delete that fails is reported as a failure.** `--delete-data` deletes every role's
  PVC and keeps going even if one fails, but if any did fail after `--ignore-not-found`
  already absorbed the benign "already gone" case -- an RBAC denial, a stuck finalizer --
  `broker remove` returns an error naming every PVC that survived, instead of reporting the
  data as gone.

### The namespace is only offered when it is empty

The namespace is **never in the delete set**. After everything this env file owns is gone,
what remains is listed, and only a namespace holding nothing of anyone else's is *offered*
for removal -- as a yes, then the namespace's name typed in full. `--no-prompt` alone does
**not** answer it: the namespace is kept. `--no-prompt --delete-namespace` together delete an
empty namespace without asking, for a script that means it.

An occupied namespace is **listed and kept, on every path, both flags included**. Deleting a
namespace takes everything in it, including objects another team put there, and this tool
may not have created it in the first place.

The gate is the one `solmq-conn-util` runs, and it **does not fail the removal** except for a
delete that runs out its bound (see [A delete is bounded](#a-delete-is-bounded)): by the time it
runs the broker, its data (if asked) and its Secrets are already gone, so every other way out
short of a confirmed delete keeps the namespace with a warning and the command still succeeds. It
runs in this order, stopping at the first step that does not pass:

1. The four Kubernetes system namespaces -- `default`, `kube-system`, `kube-public`,
   `kube-node-lease` -- are refused outright and unconditionally. There is no interpretation
   of "delete kube-system" this tool should ever carry out.
2. The two flags and the terminal decide whether anyone can say yes, before anything is read:
   `--no-prompt --delete-namespace` deletes without asking, `--no-prompt` alone keeps the
   namespace, a terminal asks, and no terminal without both flags keeps it. A kept
   namespace's warning names the flags that delete it.
3. The namespace is listed and what is left is judged. The listing is two quiet calls: the
   listable namespaced kinds (`api-resources --verbs=list --namespaced -o name`), then one
   `get` of those kinds through a fixed go-template that prints each object's kind, name,
   owners and deletion time and nothing else -- no label and no Secret or ConfigMap value
   ever leaves the cluster. A listing that fails, is partial (one kind refused) or cannot be
   read keeps the namespace with a warning: being unable to see what is in there is not
   permission to proceed. A runner that answers nothing at all -- a dry run -- prints `check
   skipped (no answer from the runner)` and keeps it quietly.
4. If anything is left, it is listed and the namespace is kept. This is **not
   ownership-blind**: these are discounted --
   - the broker CR and everything the operator builds for it, which carry
     `ownerReferences` back to it and are followed to the end: its StatefulSets, Pods,
     Services and the Secrets the operator generates;
   - the Secrets **this env file builds** (the admin, TLS, image-pull and additional-users
     Secrets it owns). A Secret the env file only *names*
     (`kubernetes.secrets.<kind>.existing`, with nothing in the file to build it from) is not
     owned, so it still counts;
   - objects already being deleted (terminating);
   - what Kubernetes itself puts in every namespace -- the `kube-root-ca.crt` ConfigMap, the
     default ServiceAccount and the default ServiceAccount's token Secret (without that, no
     namespace would ever read as empty) -- plus a LimitRange, ResourceQuota or Event, which
     are cluster policy rather than occupancy.

   Anything else blocks removal: **a second Solace broker sharing the namespace** blocks it,
   because its objects hang off another CR.
5. `delete` on `namespaces/<ns>` is probed **before** the question, asked in the namespace
   itself (`auth can-i delete namespaces/<ns> -n <ns>`), so an identity that may delete only
   this namespace passes. Refused, or with no usable answer, the namespace is kept with a
   warning and nobody is asked.
6. The questions, at a terminal: `Delete the now-empty namespace <ns>? [y/N]`, then the
   namespace's name typed in full. A **no**, a name that does not match, or input that ends
   keeps the namespace with a warning, rather than failing the removal that already happened.
7. The delete, by name. If it fails, that is a warning and the namespace is kept.

**Retained data keeps the namespace too.** Without `--delete-data` the PVCs are still there,
and no `ownerReference` ties them to the broker, so the namespace is not empty and is kept --
which is what makes "delete the namespace and take the retained data with it" impossible to
reach by accident rather than merely discouraged. That direction is the whole safety property:
a namespace wrongly reported empty gets cascade-deleted, while one wrongly reported occupied
merely stays.

**Docker and Podman have their own teardown wrinkles**, on top of the `--delete-data` layer.
The sequence is: stop the container and remove it (Docker: `compose down`, fed the file
rendered for this run on stdin, so there is no compose file to find or leave behind; a compose
file on disk is not read and may be deleted), remove the quadlet unit on podman, remove
the engine secrets, then ask about the data directory -- whose CONTENTS are what
`--delete-data` removes; the directory stays. `compose down` needs every secret *defined* but
never reads one, so it gets placeholders and a certificate that has since moved cannot block a
teardown.

- Podman's secret store is a real, separate persistence layer -- `broker remove` removes
  every secret `broker deploy` loaded into it as part of removing the container. A secret
  that is already gone is a success, and one that fails to remove only warns -- except the
  server certificate, `<name>-tls-servercertificate`: failing to remove that one
  is **fatal** (after every other secret has been attempted), because leaving a private key
  on the host is the worst outcome available.
- **A removal can be repeated.** What is already gone is a success: one `[info]` line says so
  for each thing, then `[ ok ]` closes the command and it exits 0. On podman, systemd is asked
  whether it knows the unit. A unit it does not know cannot be running, so the stop is skipped
  (`[info] <name>.service is not installed; nothing to stop` when there is no unit file, `is
  not loaded; nothing to stop` when there is one that systemd has not loaded). A unit file that
  is there is removed and systemd reloaded; with no unit file neither happens. The removal goes
  on. With no unit file the secrets removed are the ones the env file names; with one they are
  the ones the unit mounts.
- After the unit is removed (podman) or `compose down` has run (docker), the engine is asked
  whether the container is gone. A container still listed, or a listing that cannot be read,
  fails the remove and the secrets are kept.
- If `systemctl stop` (Podman) fails, the removal aborts before touching the unit, the
  container, or the data directory -- it continues only when the broker is *confirmed* down:
  systemd reporting `inactive`, `failed` or `unknown`. "Still running" and "could not be
  confirmed either way" both abort, because the case this guard exists for -- a rootless
  Podman whose systemd user session is unreachable while `podman info` still succeeds --
  produces the second one, and silence is not confirmation. On Docker the stop belongs to
  `compose down`, whose own failure fails the removal.
- `broker remove` against a host with nothing deployed -- no container, no project by that
  name -- is a no-op rather than an error, matching `--ignore-not-found` elsewhere.

### A delete is bounded

Every delete a removal makes on Kubernetes -- the broker, the operator's objects, the
namespace -- waits for the cluster up to 300 seconds. When that runs out, kubectl stops waiting
and the remove fails with exit 1. The cause is printed once, and the closing line is the bare
`[fail] remove kubernetes`:

```
[fail] the deletion was asked for and goes on in the cluster: kubectl stopped waiting after 300s
     > run remove again to see whether it has finished
[warn] namespace "dev" kept: a delete was still in progress
[fail] remove kubernetes
```

Nothing after the delete is run. A broker delete that ran out its bound keeps the namespace, as
the `[warn]` line shows. Run the removal again: what is already gone is a success, so it carries
on with what is left.

### Removing the operator does not always remove it

`operator remove` reads the installed operator's watch list before doing anything, because
the operator is cluster-scoped and may be serving brokers this env file knows nothing about:

- If this env file's namespaces cover **everything** the operator watches, it is removed.
- Otherwise the watch list is **narrowed** -- this env file's namespaces are dropped from it
  and the operator keeps running for the rest. The narrowing edits only `WATCH_NAMESPACE`,
  so a removal can never change the operator's image out from under whoever else is using it.
- An operator watching **all** namespaces (an empty `WATCH_NAMESPACE`) cannot be narrowed to
  exclude one, so it is kept with a warning rather than being silently left watching
  everything minus nothing.
- The watch list is read the way `operator deploy` reads it. An identity that may not list
  Deployments cluster-wide is warned once and reads the operator namespace alone -- the only
  namespace a removal ever acts on -- so finding nothing there removes nothing, and an
  operator installed elsewhere is not touched.

### Every destructive command confirms

`broker remove`, `operator remove`, `operator stop` and `broker restart` all ask before
acting -- `restart` included, because it drops every in-flight connection (it deletes pods on Kubernetes so the
StatefulSet recreates them, and bounces the container on Docker/Podman). So do
`broker configure default-vpn` and `broker configure default-users` when disabling (never
when enabling: bringing something back up needs no gate), since each drops client
connections that depend on it, and `broker configure domain-certs --remove`, since it
deletes certificate authorities already configured on the broker. So does
`broker perform assert-leader` on a docker/podman host that is, or looks like, the backup --
asserting there makes that node's router and message-VPN configuration the copy config-sync
pushes to the primary -- though only once its read has shown it holds activity; it never asks
on Kubernetes or on the primary. A terminal is asked `[y/N]`; a
session without one, and without `--no-prompt`, fails at once with exit 1 and an error that
names `--no-prompt`, rather than destroying anything unattended. `--no-prompt` is accepted on every
platform by every command that takes it; where a command asks nothing, it is ignored. Declining at a terminal is an
answer, not a failure: it prints `[info] cancelled; nothing was changed` and exits 0. The one question that never fails
the command is the namespace question that ends `broker remove`: by then the removal has
happened, so with no terminal and no `--no-prompt` the namespace is kept with a warning that
names `--no-prompt`, and the command exits 0 (see
[the namespace gate](#the-namespace-is-only-offered-when-it-is-empty)).

**A human is present when stdin is a terminal, and nothing else counts.** A terminal here is a
character device. Without one, a destructive confirmation fails before asking: the question is
not written and **a pipe is never read**, so a stale `yes |` can never approve a deletion. End of
input at a terminal (`Ctrl-D`) is the same kind of error, with "reading input: EOF" as its cause.
`/dev/null` is a character device too, so `solace-util broker remove < /dev/null` is asked, reads
end of input at once, and fails naming the flag. A shell that hands this tool a pipe instead of a
console -- Git Bash and other mintty-style shells, and anything that wraps the binary -- cannot be
asked, so **pass `--no-prompt`** there, and in every unattended run: CI, cron, a systemd unit.

`operator deploy` takes `--no-prompt` too, with a narrower meaning: it approves an operator
**downgrade** and nothing else. Letting the operator watch **every** namespace is a
least-privilege decision no flag makes for you, so that question needs a terminal; without one,
or when the input ends unanswered, the deploy fails and names the env-file setting that selects
the watched namespaces instead, `kubernetes.operator.watchNamespaces`.

`broker deploy` takes it on Kubernetes too: it answers yes to the one question a deploy asks
there, the restart for a renewed server certificate, exactly as `--restart` does. With neither
and no terminal the broker is left running with two warnings. `broker perform assert-leader`
accepts it on Kubernetes and ignores it, since nothing there is asked. Alone it never deletes a
namespace or data, and never approves the operator watching more namespaces.

On Kubernetes, deleting a pod is graceful, not abrupt: it sends SIGTERM and honours
`terminationGracePeriodSeconds`, and only `--force --grace-period=0` would kill outright --
this tool never passes it. `broker stop` is not in the list above: it asks nothing, since
nothing is deleted.

**On Kubernetes, every one of those prompts also says where it will act.** The env file names
a namespace but never a cluster -- which cluster a `kubectl` call reaches is decided entirely
by the kubeconfig's current context, so a `dev.yaml` run against a context that has drifted to
`prod` looks identical right up until the delete lands. That fact is surfaced twice. First,
the platform line at startup names it, `:: platform: kubernetes (from <path>; context <name>)`,
beside the `:: using kubectl: <path>` line, read from `kubectl config current-context` -- a
kubeconfig read, not a cluster round trip, so it costs nothing and still prints against an
unreachable cluster. Second, the prompt
repeats both facts: `broker remove` and `broker restart` read "... in namespace `<ns>`
(context `"<ctx>"`)". The context is quoted because it comes from `kubectl config
current-context` rather than from the env file. The namespace question names its own
namespace as part of the sentence and appends only the context clause. `operator remove` names the **operator's own**
namespace rather than repeating the broker's, since the two can differ and naming the wrong
one would be worse than naming none. The context clause is dropped entirely, never rendered as
an empty `(context )`, on a kubeconfig with no current context or on a non-Kubernetes platform.

The context is also **pinned**. The run reads it once, and every `kubectl` call of the run
carries it, so a kubeconfig that drifts during the run cannot move a later call to another
cluster. A `kubernetes.context` in the env file is that context and nothing is read. A
kubeconfig with no current context (kubectl inside a pod) leaves the run unpinned, and the
platform line says so: `:: platform: kubernetes (from <path>; no kubeconfig context; acting as
the pod's service account)`. A context that cannot be read for any other reason stops the run
before it does anything, exit 1: `[fail] <command> kubernetes: the kubeconfig context could not
be read: <reason>`, then `set kubernetes.context in env.yaml, or fix the kubeconfig`. A
replication site with its own cluster (`via.kubernetes`) is pinned the same way, to the context
its own kubeconfig names, so every call to the mate lands in one cluster.

## Exporting and importing configuration

`broker perform export-config` and `broker perform import-config <file>` capture a
running broker's configuration as one artifact and apply it back to a broker --
possibly a different one. Both drive the Solace CLI over the same `<runtime> exec`
channel every `broker configure`/`broker perform` command already uses, so neither
needs a broker credential: authorisation is `kubectl`/`docker`/`podman` access to the
pod or container, not `semp.adminPass`. That is also what keeps `import-config` safe
to run even when the artifact itself changes the CLI admin password -- the channel it
runs over never depended on that password to begin with.

### What export captures, and why it is not a backup

Scope is the presence of a flag, not an enum: with neither flag, export captures the
whole broker including every message-VPN; `--vpn NAME` (repeatable) captures only the
named VPNs; `--broker-only` captures the broker level with no VPN at all. The artifact
is the broker's own `show current-config` output -- the only capture that covers
product keys, CLI users, redundancy, interfaces, syslog and spool sizing, none of
which either SEMP API exposes.

**This is not a backup, and treating it as one is the mistake this section exists to
prevent.** The artifact carries no product key, no TLS private key, no Kerberos
keytab and no message data -- a broker rebuilt from it alone does not come up. An
operator who believes an `export-config` capture is a disaster-recovery backup has
stopped planning for the disaster it does not cover: recovering a lost node is still
"deploy it from its own env file and let config-sync populate it"
([Bringing up a fresh cluster](#bringing-up-a-fresh-cluster)), never "import this
artifact into an empty broker". What this tool does offer for disaster recovery is
[Data replication](#data-replication) -- a second broker already carrying the messages, which
is a different thing from a configuration capture and is configured separately.

### Handling the artifact

The artifact carries every configured secret in the broker's encrypted form -- that
is what makes it replayable by `import-config` -- so it is as sensitive as the env
file itself, and `-o`/`--out` writes it with the mode the umask gives it (`0644` under
`022`): set `umask 077` first on a shared host.

**Write it outside a git working tree.** An owner-only mode (`umask 077`) protects it from
other users on the host and does nothing at all about `git add -A`. This repo ignores `/*.cli` and
`/*.backup` at its own root as a backstop, but that only covers the two names an
export happens to land on here -- `-o` takes any path, and a capture written into a
subdirectory, or into another repo, is one commit away from being published. Keep
artifacts in a directory no repository tracks.

The broker also offers a `redact` form of `show current-config`, and this tool does
not use it. Redaction strips exactly the credential material an import has to put
back, so a redacted capture is an artifact `import-config` would refuse: the flag
could only ever produce a file this tool declines to read. For a copy safe to
circulate, redact a copy of the artifact yourself, and keep the real one owner-only
(`chmod 600`, or write it under `umask 077`).

The broker runs `show current-config` **in series** with configuration commands, so
while an export is running, other configuration changes on that broker wait. Do not
run `export-config` at the same time as `broker configure`, an `import-config`, or an
operator-driven upgrade against the same broker -- queue them instead of overlapping.

### The import lifecycle

`import-config <file>` runs three phases against the target: **plan** (parse the
artifact, read the target's broker type and message-VPNs, and classify every
broker-level section against the fixed table below), **confirm** (see below), then
**apply and verify**.

**The destructive part, stated plainly:** a message-VPN in the artifact that already
exists on the target is torn down first, which destroys every message spooled in
every one of its queues and removes any object the artifact does not contain -- ACL
profiles, client profiles, usernames, bridges, all of it. On an HA pair, config-sync
propagates those deletions to the mate. A VPN the target does not yet have is created
fresh instead and loses nothing.

This is why VPN scope asks once for the whole run, and needs an exact `yes` rather
than the ordinary `[y/N]` -- the same bar `--delete-data` sets on `broker remove`
([The layer flag raises the question](#the-layer-flag-raises-the-question)).
`--no-prompt` answers it, so `import-config <file> --no-prompt` is what a fully
unattended overwrite looks like. Creating VPNs the target does not have destroys
nothing and only asks `[y/N]`; broker scope never asks anything at all, because which
broker-level sections apply is a fixed classification rather than a per-run decision
(see below).

**The apply runs as chunks, and the broker stops itself at a bad line.** The whole
apply is one generated shell script, uploaded once and run once, that applies each
chunk through the broker's own `source script <name> stop-on-error no-prompt` and
checks the last ten lines of that chunk's transcript for a rejection. That matters
because `cli -Apes` exits 0 even when the broker refuses a line: without
`stop-on-error` one bad line let the rest of the script run on top of it, and
without the transcript check a failed **teardown** was invisible -- the verification
diff cannot see one, since a VPN that was never removed still satisfies every line
the artifact asks for.

Chunks run in this order, and a failure stops the run there:

1. every existing VPN's teardown;
2. removing any target-only objects the artifact does not recreate (today, stale
   virtual hostnames), when there are any;
3. creating every message-VPN the artifact defines, existing or new -- this runs
   before any broker-level section because a broker-level line naming a
   message-VPN is rejected if that VPN does not exist yet;
4. `Create logging`, alone, because it ends the CLI session;
5. `Create Usernames`, alone, because it rewrites the CLI admin password;
6. the remaining broker-level sections;
7. one chunk per message-VPN, **`default` first** -- it is the VPN that is edited
   rather than recreated, and it carries the port changes most likely to be refused.

**A failed apply stops there and the verification diff does not run.** The report
names the chunk that failed and quotes the broker on it, and that is the whole
answer -- diffing at that point would list every chunk after the failure as
"missing", which is true and useless, burying the one line that matters under work
that was never attempted. The diff runs only after a fully successful apply, and
then reports whatever did not land despite the broker accepting it.

The report names the chunk that failed and quotes the broker's last words on it.
Nothing else from the apply comes back: a transcript of applying a configuration
repeats every credential in it, so a successful chunk's output never leaves the
broker, and the script deletes every file it wrote even if it is interrupted.

When the driver's output itself is incomplete -- cut short, or with a chunk's marker
missing or out of order -- the run fails as having an unknown outcome, but the report
still lists every chunk the driver did report. A marker is printed only once its chunk
has run and passed the transcript check, so a VPN the report names as torn down was
torn down. If the exec also failed, as a dropped connection does, that error is named
beside the truncation.

Because a failure stops the run, **re-running the same import is the recovery** --
the chunks that already applied are applied again, which is safe, and the one that
failed is retried. Nothing resumes from a high-water mark.

**Why teardown rather than reconcile:** a Solace CLI configuration block cannot be
applied a second time, so there is no in-place update to fall back to. The teardown
script is not written by this tool -- it is captured FROM THE TARGET with
`show current-config message-vpn <name> remove`, so the broker orders the removal of
its own queues, ACL profiles, client profiles, usernames and bridges in whatever
sequence its own dependencies require.

That also settles the `default` message-VPN, which cannot be deleted at all -- and
neither can the `default` client-profile, acl-profile or client-username inside any
VPN, which is why `broker configure default-vpn` shuts the default VPN down rather
than removing it. The broker's `remove` output simply omits the lines it would
refuse: importing over `default` empties it and leaves the VPN itself in place, then
applies the artifact onto it. There is no reserved-name filter and no `default`
branch in the import path, because a tool-written teardown would have needed a list
of undeletable objects kept correct across broker versions, and asking the broker
avoids owning that list at all.

### Two detectors, in order

`cli -Apes` exits 0 even when the broker rejects a configuration line, so the exit
code tells you nothing and the transcript is the only evidence there is. Two things
read it, and they run in sequence rather than both always.

The first is the apply itself. Every chunk goes through the broker's own
`source script ... stop-on-error no-prompt`, so the broker STOPS at the first rejected
line, and the driver then checks that chunk's transcript tail for a rejection keyword.
Because the broker stopped, the rejection is the last thing it printed -- which is what
makes a ten-line tail scan sound rather than lucky. A rejection there names the chunk
and reports the broker's own words.

The second is verification. After a fully successful apply -- and only then --
`import-config` re-exports the target and diffs it block by block against the artifact.
A non-zero exit from that phase means the report found a block that differs or is
missing. Read the printed report, which names them, rather than the exit code alone.

A failed apply reports and returns without diffing. Diffing after a failure would list
every chunk the run never reached as missing: true, and useless, since it buries the one
line naming the actual failure.

**Recovery is re-running the same command.** A failed or interrupted import leaves
whatever it had already applied in place, half-built VPN included; running
`import-config` again finds that VPN already exists on the target, tears it down, and
rebuilds it from the artifact. There is no resume and no partial-apply flag -- the
whole three-phase run repeats.

### Broker scope is a fixed classification

Which broker-level sections `import-config` applies, skips, or applies with lines
dropped is baked into this build -- there is no config key, no flag and no per-run
decision, because an artifact that chose what to execute would be exactly the
untrusted-input hazard the client-key rules exist to prevent elsewhere.
[docs/import.md](import.md) is the section-by-section table, generated from that
classification so the published docs cannot drift from what the code does -- read it
rather than this paragraph for the full list.

**`import-config` accepts only what `export-config` produced.** An artifact carries a
`! solace-util-export:` marker, and a file without one -- a raw `show current-config`
capture, a hand-written script, anything else ending in `.cli` -- is refused, naming
the command that produces an importable one. That is not fussiness: a raw capture
still contains the sections import must never apply and the CLI transcript
(`xps-ps-01> home`) that export cuts off, so importing one would sever the SEMP
channel mid-run and feed echoed prompts to the CLI as commands, both invisibly
because `cli -Apes` exits 0. An artifact from a newer export format is refused the
same way rather than guessed at.

This is a **provenance** check, not a tamper check, and the distinction matters. The
marker is a comment; anyone editing an artifact can keep it and nothing will notice.
It stops the wrong file being imported, not a deliberate edit -- and it could not do
more while `broker perform cli-script` runs any script you hand it. That command is
the acknowledged way to run unchecked CLI, and its help says so.

A section marked **skip** is removed by `export-config`, not merely ignored by
`import-config`: the artifact never contains it, and records the omission as a
`! solace-util-omitted:` line naming the section and the reason, so what is absent
is visible rather than something to notice. Lines an apply-filtered section drops
(`routing interface "intf0"`, the spool sizing) are removed the same way. Import
still ignores such a section if an older or hand-edited artifact carries one, and
its plan report mentions skipping only then -- after a current export, it has
nothing to mention.

Several of the applied sections interrupt something while they run, and broker scope
does not prompt before doing any of them: `Configure SMF Service` bounces all
messaging, `Configure Service` bounces the msg-backbone data path, `Create logging`
ends the CLI session it runs in (so it is always applied alone, in its own
invocation), `Configure SSL` can drop live TLS sessions, and
`Configure HealthCheck Service` bounces the endpoint the kubelet readiness probe
depends on.

### Kubernetes-specific hazards

Three sections collide with fields the EventBroker operator's CR already manages, and
each is worth knowing before running `import-config` against a Kubernetes broker:

- **`Create Usernames` vs `adminCredentialsSecret`.** This section IS applied (an
  explicit override of the classification's own recommendation), and it overwrites
  the target's CLI admin password with the artifact's. The CLI channel itself does
  not care -- it needs no broker credential -- but the admin Secret the CR uses still
  holds the old value. The HA standby and monitor pods then fail their readiness
  probe (a standalone pod and the active node probe only the unauthenticated health
  check and stay Ready), the operator's startup script cannot reach SEMP, and
  the operator cannot repair that on its own. Update the Secret to match: set
  `semp.adminPass` and redeploy when this tool builds it, or update the referenced or
  operator-generated Secret itself.
- **`Create Redundancy PSK` vs `preSharedAuthKeySecret`.** This section is never
  applied, precisely because of this collision: the operator ignores
  `preSharedAuthKeySecret` updates once an HA group already exists, so a CLI-pushed
  PSK would permanently disagree with what the Secret says, with no automatic repair.
- **`Configure System` vs `systemScaling`.** Also never applied: the CR sets
  connection/subscription scaling at every pod boot, so a value pushed over the CLI
  would only survive until the next pod recreate anyway.

A cross-type artifact -- a software-broker capture applied to an appliance, or the
reverse -- is refused outright rather than partly applied. The check reads the SEMP
schema version each side reports; the two broker families do not share a
configuration surface (interfaces, VRF, DNS, clock and SNMP exist on one and not the
other), so there is no partial overlap that is safe to apply.

`Create Domain Certificate Authority` **is** applied, and applying it deletes every
domain CA already on the target before loading the artifact's list, with no conflict
check. That overlaps `broker configure domain-certs`
([Post-deployment configuration order](#post-deployment-configuration-order)), which
already owns this surface and is the narrower tool: it manages exactly the CAs the env
file lists, in place, without touching anything else an `import-config` run would also
rewrite. Prefer `domain-certs` for ordinary certificate rotation; reach for
`import-config` only when the intent is to replace the target's whole configuration.

## Data replication

**Replication is a DR pair; redundancy is one HA group.** Two separate brokers, each
message-VPN active at one site and standby at the other. A replicated deployment usually has
both -- an HA group at each site -- and nothing here changes how either group runs locally.
The intended steady state is declared in the env file's `replication:` block
([Replication](configuration.md#replication)), the same text in both sites' files, and two
commands act on it:

```
solace-util broker configure data-replication    # converge THIS broker to the block
solace-util broker perform   data-replication    # move roles across BOTH brokers
```

Both are registered as `dr`, run on every platform, and take `--no-prompt` (which answers
the confirmation and nothing else) plus `--pod` on Kubernetes.

**Both write to ONE node of the local HA group -- the primary unless `--pod` names another
on Kubernetes -- and config-sync carries the change to the rest.** Every replication setting
is `HA: yes` in the broker's own config-sync table, so there is no per-node loop to run and
no second host to visit. Config-sync is
**assumed operational** and is never checked: it is off by default and can be oper-down, but
an HA group in service has it running, and a stale backup after a run that reported success
is the first place to look.

**Which site a broker is comes from the broker, not the file.** The block is byte-identical
at both ends, so nothing in it says "this one". The tool asks the broker for its own router
name and matches it against `sites[].routerNames`. No match names the router name it read
beside every name the file declares; a name matching both sites is a config error naming
both. There is no "assume the first" -- a wrong guess here points a switchover at the wrong
broker.

### Configuring a site

`broker configure data-replication` converges the broker it is run against, and **never
contacts the mate**. It therefore works on every platform, needs no `via:` block anywhere,
and cannot be blocked by a WAN outage. Run it at both sites with the same file.

**The apply is TWO PHASES, in two separate broker calls**, because mate configuration (the
address lines and the virtual-router-name) can only be changed while every VPN on the broker
has replication disabled. That is a real broker rule, confirmed by the operator; it is not
stated in the CLI reference, which does spell such preconditions out for other services, so
it is worth knowing that the documentation will not tell you.

**This is why a mate change is disruptive and a role change is not.** Changing which addresses
this broker dials its mate on requires stopping replication everywhere on it first, so there
is no version of that operation that avoids the interruption. Changing a VPN's role requires
nothing of the sort. The command keeps the two apart, and only does the disruptive half when
the mate configuration genuinely differs from the env file:

1. **Mate convergence -- only when the mate actually differs** from what this broker already
   holds (compared by address set and virtual-router-name, not by whether a removal happens to
   be non-empty, so a broker missing one of several wanted addresses is still recognised as
   differing). When it differs: every VPN this broker currently reports admin-enabled for
   replication is shut down first, then the `no` forms for any mate address or
   virtual-router-name the broker holds and the file does not carry, then the new address
   lines rendered for THIS broker's type from the OTHER site's `endpoints` and
   `virtualRouterName`. Rendering happens, and is checked for a broker-type mismatch, BEFORE
   this or the per-VPN step ever writes anything. When the mate already matches, this phase
   writes NOTHING and stops no VPN -- the report says so.
2. **Per message-VPN, always**: for each one in `replication.vpns`, in file order,
   `state active|standby` -- the role derived from `activeAt`, set IN PLACE against a VPN
   that is up and replicating, with no shutdown around it. A VPN is only enabled
   (`no shutdown`) when it actually needs it: either replication was off for it when the
   run started, or phase 1 just stopped it to change the mate. The role is written before
   the enable in that case, so a VPN never comes up holding the wrong one, even briefly.
   Then `shutdown` on any VPN the file does not list that this broker currently has
   replication enabled for -- skipped when phase 1 already stopped it.

   This is why phase 1 is the only thing that interrupts replication. **If the mate
   configuration already matches your env file, this command interrupts nothing.**

Phase 1's shutdown is broader than the listed VPNs: it stops replication on **every** VPN this
broker currently has replication enabled for, including ones the file does not mention,
whenever the mate needs to change. Enabled is a wider set than replicating -- it also catches a
VPN enabled without a resolved role, which is exactly the VPN that would otherwise refuse the
mate lines this phase exists to make writable. Phase 2 then turns the listed ones back on. The command takes the
**exact-`yes`** gate rather than the ordinary `[y/N]`, the same bar `--delete-data` sets on
`broker remove`, and states this conditionally before asking (it cannot yet know whether phase
1 will run) alongside the role it will give each listed VPN; `--no-prompt` answers it once for
the whole run.

**A rejection is never retroactive.** Each phase runs inside the broker's own
`source script ... stop-on-error`, so a rejected line stops THAT phase; an EARLIER phase that
already succeeded is not rolled back. A phase-1 rejection leaves replication disabled on every VPN
it reached, and phase 2 is never sent. A phase-2 rejection after a successful phase 1 leaves
the mate already converged, replication back on for some prefix of the listed VPNs, and the
rest -- including every unlisted one -- still disabled from phase 1.

Throughout, what stops is REPLICATION, never the message-VPN. Every line either phase sends
is inside the VPN's own `replication` node, so the VPNs keep running and their clients stay
connected; what a failure interrupts is the feed to the mate. The error names which
phase stopped and states plainly what that leaves running or stopped, and points at
`show replication` and `show message-vpn * replication` to read the rest back. **Re-running is
SAFE** -- the whole script is recomputed from a fresh read of the broker rather than replayed,
which also re-picks the queue-guard keyword from what the broker reports -- but it is
**sufficient only when the cause was transient**: a line the broker refuses for a reason in the environment is
refused again at the same place. A re-run after a successful phase 1 is cheaper than the
first attempt, because the mate now matches and that phase is skipped.

The exit code reflects what the broker said: `cli -Apes` exits 0 even on a rejected line, so
each phase's transcript is scanned for the same rejection keywords `import-config` uses -- one
list, not a second one to keep correct. After a clean apply the command prints what changed
(including every VPN phase 1 stopped, when it ran) and then the broker's own `show replication`
and `show message-vpn * replication`, so the result is read back from the broker rather than
asserted by the tool.

**This is the one path in the feature that can produce two actives.** It is local-only by
design, so it cannot see what the mate is doing: run it at the new-active site while the old
site still holds that VPN active and both are active until somebody notices. That is the
accepted trade for a command that works with the mate unreachable. The safe way to MOVE a
role is `broker perform data-replication`; use `configure` to stand a pair up and to change
everything that is not a live role handover.

### Switching roles

`broker perform data-replication` changes **nothing but per-VPN replication state**. Mate
addresses and enablement are `configure`'s; this command only verifies them. A failover is
therefore an edit and a run:

```
# edit replication.vpns[].activeAt in the env file (both sites' copies), then:
solace-util broker perform data-replication -e env/prod.yaml
```

Everything that can refuse does so before the first write:

- **Both channels are preflighted**, proving each site is reachable and mutating nothing. A
  missing, malformed or unreachable `via:` block stops the run here. A site with no `via:` at
  all is refused by name -- a switch has to change the role at both ends, so the mate must be
  reachable.
- **Both sites must be on their primary HA node.** A site running on its backup has already
  had something go wrong, and stacking a DR role change on a local failover makes both harder
  to undo. The refusal names the site and says to revert activity to its primary
  (`redundancy revert-activity` in the backup's Solace CLI). A
  standalone broker has no HA group and always passes.
- **The brokers and the file must agree about which pair this is.** Each broker's own
  `show replication` must report the OTHER site's declared `virtualRouterName` as its mate. A
  mismatch means the file names a site the broker never heard of, or `configure` has not been
  run since the block changed; the refusal says which side disagrees and with what.
- **Every listed VPN must exist and have replication enabled at both sites.** The check is
  scoped to the list -- a VPN the file does not manage is ignored, not reported. Missing or
  shut-down VPNs are named, and the refusal points at `configure`, which is what creates and
  enables them.
- **A VPN already active at BOTH sites stops the run.** This tool did not create that state
  and will not silently repair it: demoting one side picks a winner, and which site keeps its
  spooled messages is not a decision to make for you. Demote the side you do not want, then
  run again.

**A VPN already correct at both sites is skipped entirely** -- no demote, no promote, no
interruption -- so a single-VPN failover never touches the VPNs that are not moving. When
nothing is left to move the run says so, prints both sites' status and exits **without
asking anything**: a no-op must not demand an exact-`yes`, or the question stops being read.
Otherwise it names every move and takes the exact-`yes` gate.

**The safety ordering is demote everywhere, confirm, re-read, then promote.** The demote
lands on the site `activeAt` does NOT name, so a VPN is never demoted at the site it is about
to be promoted at; it is issued whether or not that site currently reads active, which makes
the step idempotent. Every demotion is then confirmed by reading it back -- a successful call
is not evidence the broker applied it -- and the state is read **again** immediately before
promoting, because a concurrent `configure` run or an operator at a CLI can move a role in
between and by then the confirmation is stale. A VPN that has gone active again aborts the
promotion phase rather than being promoted over.

Stated precisely, because an over-strong claim is worse than none: **within one run, no
promotion begins until every demotion has been confirmed and re-read.** It is a guarantee
about the run, not about the system -- nothing locks the brokers, and a `configure` run at
either site can still promote something. What catches an arrival that lands after the last
read is the verification below.

**Verification decides the exit code.** Both sites are re-read afterwards and printed
(`show replication` and `show message-vpn * replication` at each), and every VPN in the list
is checked -- the ones that moved and the ones that were skipped, since a skipped VPN is the
run's own premise and a change there means something else is writing. Any VPN not where the
file says it should be is a **failure**, not a warning: the whole point of the command is
that the end state is known.

### Reaching the mate

`perform` needs to write the role at the far site, so the mate's entry must carry a `via:`
block; `configure` needs none. The key that is present is the mechanism
([Replication](configuration.md#replication)):

| `via:` | What it does |
| --- | --- |
| `kubernetes` | Runs that site's own cluster CLI (`kubectl --context dr ...`) and drives the broker CLI in its primary pod, exactly as this tool drives a local one. The client keys (`cli`, `contextFile`, `context`) are held to the same rules as `kubernetes.cli` (one program, no shell, no escalation wrapper) |
| `semp` | Posts SEMP v1 requests, with `curl` exec'd inside THIS broker's own container -- so it needs no second kubeconfig and no new binary on your machine. The password is the MATE's admin password, never this deployment's |

The SEMP leg has one advantage worth knowing when a run is being debugged: a SEMP reply
carries an explicit `ok`/`fail` verdict, while the CLI leg has to scan a transcript because
`cli -Apes` always exits 0.

### When a run fails partway

**Failing between the demote and the promote leaves those VPNs standby at BOTH sites --
unavailable, not corrupted.** That is the intended direction to fail, and the report says so
plainly: an operator who reads "unavailable" must not go looking for data loss.

**Recovery is re-running the same command** once the cause is fixed. A both-standby VPN is
not a special case: it fails the already-correct test, moves through a demote that is a
no-op, and is promoted. `--no-prompt` silences the confirmation and none of the checks.

## Upgrading a running broker

Changing the image tag (or any other setting) is the same edit on every platform --
bump `image.tag` in the env file -- but applying it differs:

**Kubernetes, `updateStrategy: automatedRolling` (the default)**

```
solace-util broker deploy -e dev.yaml
```

`broker deploy` re-applies the custom resource; the operator sees the new tag and rolls the
pods itself (monitor, then backup, then the active node). Any CR change does the same, and one
can follow from the env file alone: one with no `semp.monitorPass` omits
`spec.monitoringCredentialsSecret`, and one that sets `semp.adminPass` always builds
`<kubernetes.name>-admin`. See [Secrets](configuration.md#secrets) and [The admin
Secret](configuration.md#the-admin-secret).
**Kubernetes, `updateStrategy: manualPodRestart`**

```
solace-util broker deploy -e dev.yaml     # updates the statefulset template; no pod is touched
solace-util broker restart -e dev.yaml    # bounces monitor -> backup -> primary, waiting for each
```

The operator deliberately waits for you here, so `broker deploy` alone changes nothing
visible. `broker restart --pod <role>` bounces one pod if you would rather drive the order
yourself -- `--pod` is the one way to name a Kubernetes pod (defaulting to the primary when
omitted), here and on `cli`, `shell`,
`broker logs`, `broker perform semp-login-check` and `broker status` too; worth doing after a failover,
since the order above is by configured role and the active node may not be the configured
primary. Check with `solace-util broker perform redundancy-test` first.

**Docker / Podman** (on each host, with its own role)

```
solace-util broker deploy --pod primary -e prod.yaml    # prod.yaml: a podman env file; asks first
solace-util broker deploy -e prod.yaml --no-prompt      # prod.yaml: a docker env file; approves in a script
```

`broker deploy` compares what it would apply with what is deployed -- the artifact and every
secret -- before it writes anything: unchanged is a no-op, and a change to a running broker is
applied after you are asked, or with `--restart` or `--no-prompt`. A "no" leaves the host
exactly as it was, and with no terminal and no flag the deploy fails before it changes
anything ([Re-deploying is safe and explicit](#re-deploying-is-safe-and-explicit)). In an HA
group, upgrade the monitor and backup before the primary.

## Troubleshooting

### The limits the container actually gets

Both container artifacts ask the engine for a fixed `nofile` limit of `2448:1048576`,
`memlock` unlimited and `2g` of `/dev/shm` -- none of it configurable, since it is what a
Solace broker needs -- plus `core` unlimited by default, the one limit
`<docker|podman>.ulimits.core` can lower. `validate` and the first step of
`broker deploy` check the host can grant them.

`--ulimit` is only a REQUEST. What the engine may actually set depends on the privilege it
holds:

| Deployment | Engine | What caps it |
| --- | --- | --- |
| docker | `dockerd`, root, holds `CAP_SYS_RESOURCE` | `/proc/sys/fs/nr_open` |
| rootful podman | `podman` under a system systemd unit, root | `/proc/sys/fs/nr_open` |
| rootless podman | `podman` under `user@<uid>.service`, unprivileged | that unit's **hard** limits |

So `validate` and `broker deploy` read **`fs.nr_open` everywhere**, and on rootless podman
two more: `user@<uid>.service`'s hard limits, and this login session's own hard `nofile` and
core limits.
Of those hard limits, `LimitCORE` is held to what `ulimits.core` asks for -- `infinity` for
the default, the byte count when lowered, so `0` needs nothing of the host.
The unit drop-in is written under `user@<uid>.service.d`, not the `user@.service.d`
template, so it raises the limits of the broker's account and no one else's. It also
carries `Delegate=cpu cpuset io memory pids`, and the same row checks those controllers
reached the slice -- without `cpuset` a rootless quadlet's `--cpuset-cpus` fails the
container at start, which is why the rootless unit can carry a cpuset at all.

The last of those is not about the container. `/etc/security/limits.d` is read by
`pam_limits`, for **login sessions**, and neither a quadlet container nor a docker container
is one -- but it bounds everything you run *against* the container from your own shell,
`podman exec`, an interactive `podman run`, the admin commands. A host with the unit drop-in
and no `limits.d` entry runs a correctly provisioned broker you cannot administer properly,
which is why it is a row of its own rather than a footnote. Both files, on a rootless host.

**`fs.nr_open`, on every deployment.** No process is given a hard `nofile` above it. It
defaults to `1048576`, exactly the ask, so a stock host passes. When it is short, prep raises
it if it is running as root -- live, and persisted -- and otherwise hands over both commands:

```
[fail] nr_open: 65536 (need 1048576)
     > fs.nr_open is 65536, needs 1048576.
     > Run: sudo sysctl -w fs.nr_open=1048576
     > Run: echo 'fs.nr_open = 1048576' | sudo tee /etc/sysctl.d/99-solace.conf
```

**`user@<uid>.service`, on rootless podman only.** Its hard limits are the ceiling, because an
unprivileged engine cannot raise one. This is never repaired for you: the drop-in needs root,
and a rootless deploy running as root is refused anyway.

```
[fail] user manager: LimitMEMLOCK is 8388608, needs infinity
     > user@1000.service: LimitMEMLOCK is 8388608, needs infinity.
     > Create /etc/systemd/system/user@1000.service.d/99-solace.conf as root:
     >   [Service]
     >   Delegate=cpu cpuset io memory pids
     >   LimitNOFILE=2448:1048576
     >   LimitMEMLOCK=infinity
     >   LimitCORE=infinity
     > Create /etc/security/limits.d/99-solace.conf as root:
     >   solace hard nofile 1048576
     >   solace soft nofile 2448
     >   solace hard memlock unlimited
     >   solace soft memlock unlimited
     >   solace hard core unlimited
     >   solace soft core unlimited
     > Run: sudo systemctl daemon-reload
     > Then run: sudo loginctl terminate-user 1000
```

A stock host ships `LimitMEMLOCK` at 8 MB, so that is the row a fresh rootless install
usually fails. `LimitCORE` is already `infinity`.

**This login session, on rootless podman only.** A stock host gives you a hard `nofile` of
524288, below what the broker asks for, so this row usually fails on a fresh install too:

```
[fail] session nofile: 524288 (need 1048576)
     > session nofile is 524288, needs 1048576.
     > Create /etc/security/limits.d/99-solace.conf as root:
     >   solace hard nofile 1048576
     >   solace soft nofile 2448
     > Then run: sudo loginctl terminate-user 1000
```

The session's hard **core** limit is held to `ulimits.core` the same way the user manager's
`LimitCORE` is -- `unlimited` for the default `-1`, nothing for `0`. It is read with `cat /proc/self/limits`,
the `Max core file size` line, which counts bytes whatever shell `sh` is; a host with no
`/proc` answers nothing and the row is skipped, while an answer that does not parse is refused. Hardened baselines often set
`* hard core 0`; the container then starts fine, but `podman exec` -- and so every
`broker cli`, `shell`, `configure` and `perform` command -- fails with
`crun: setrlimit RLIMIT_CORE: Operation not permitted`. A line naming the user overrides the
`*` one:

```
[fail] session core: 0 (need infinity)
     > session core is 0, needs infinity: podman exec, and so every command run inside the container, would fail with `setrlimit RLIMIT_CORE: Operation not permitted`. Raise this user's hard core limit to infinity, or lower the container's core ulimit to 0 or less.
     > Create /etc/security/limits.d/99-solace.conf as root:
     >   solace hard core unlimited
     >   solace soft core unlimited
     > Or, to keep core dumps limited, set podman.ulimits.core to 0 or less and run broker deploy again
     > Then run: sudo loginctl terminate-user 1000
```

Docker and rootful podman skip it: their container comes from a privileged daemon, so the
shell that issued the command bounds nothing it does.

A stock rootless host fails both drop-in rows at once, and one session restart picks up
whichever were written -- so `loginctl terminate-user` is stated once, at the end of the
pass, however many rows asked for a file. Raising `fs.nr_open` does not need it: `sysctl` is
live immediately.

Three details worth knowing. The generated quadlet unit carries `LimitNOFILE=`,
`LimitMEMLOCK=` and `LimitCORE=` in its `[Service]` section, which is what gives the `podman`
process itself the limits it then asks for the container -- on a rootful system unit that is
the whole story. The soft limits are reported but never refused: any process raises its own
soft limit up to its hard one without privilege, and the engine sets the container's from the
artifact. And the two drop-ins are not alternatives -- the unit one is the container's
ceiling, the `limits.d` one is your shell's, and a rootless host wants both.

`validate` reports all of this and changes nothing -- once it is running as the account
`podman.rootful` selects. The wrong account is refused before the first row.

### Podman secret flags

`broker deploy` stores the broker's secrets with `podman secret create --replace` (value on
stdin) when `podman version` reports 4.7 or later, and with `podman secret rm --ignore` followed
by `podman secret create` below that, or when the version cannot be read -- only for the
secrets whose stored value differs, which it finds by reading each back with `podman secret
inspect --showsecret` (4.7 and later; below that every secret is rewritten); it mounts them into the
container (`type=mount`), none of which the oldest podman builds support. The symptom is an
unknown-flag or unknown-directive error at deploy time, because `validate` proves only that the
runtime answers `info`. See [Version floors](#version-floors) for the floors. The version is
asked once per deploy, from stdout alone, and a preview (the Echo runner) never asks and shows the
remove-then-create pair. `broker remove` removes each secret with its own `secret rm --ignore`.

### Docker compose secrets need compose 2.23.1+

The generated compose file sources each secret from a host environment variable, so an older
compose does not understand the `environment:` secret source and `broker deploy` fails. The
file reaches compose on stdin (`-f -`), which compose v2, standalone v1 and nerdctl compose read
the same way; a compose that rejects it fails the deploy before anything is created. See
[Version floors](#version-floors) for the version and the v1 fallback.

### Wrong cluster (kubeconfig drift)

The env file names a namespace, never a cluster: which cluster every `kubectl` call reaches
is decided entirely by the kubeconfig's current context, so a `dev.yaml` run against a
context that has drifted to a prod cluster looks identical to a real dev run right up until a
destructive command lands. Before answering `yes` to any removal or restart prompt, check its
`(context <name>)` clause -- or the context on the `:: platform:` line printed at startup -- against
`kubectl config current-context` (list all of them with `kubectl config get-contexts`), and
switch with `kubectl config use-context <name>` first if it does not match what you expect.
`--kubeconfig`/`KUBECONFIG` pointed at the wrong file produces the same symptom: the tool has
no `--context` flag of its own, so whatever the kubeconfig currently resolves to is where the
command runs.

### Import reported failure

`import-config` always re-exports the target and diffs it against the artifact after
applying, and that diff -- never the applied script's own output -- is what decides
the exit code (see
[Two detectors, in order](#two-detectors-in-order)).
A non-zero exit means the printed report named at least one block that differs from
the artifact or is missing from the target entirely; it does not mean a particular CLI
line was rejected, since `cli -Apes` exits 0 either way. Read the report for which
section and which VPN disagree, fix the cause if one is obvious (a value the target
genuinely cannot accept, a section this build classifies differently than expected),
and re-run `import-config` with the same file: a half-built VPN from the failed
attempt is found, torn down, and rebuilt from scratch, so re-running is the whole
recovery procedure -- there is no separate resume step.

### A replication switch refuses before changing anything

`broker perform data-replication` runs a series of checks before its first write, and each
refusal names what to do. **Not on the primary HA node** means that site is running on its
backup: revert activity first -- `redundancy revert-activity` in the backup's Solace CLI
(`broker cli --pod backup` on Kubernetes, `broker cli` on the backup host). **The brokers and the env file disagree about which pair this is** means a
broker's `show replication` does not name the other site's `virtualRouterName` as its mate:
run `broker configure data-replication` at each site, which is what writes it. **Listed VPNs
do not exist or have replication shut down** is the same answer -- `configure` is what creates
and enables them. **A VPN active at both sites** is refused deliberately and is not repaired
automatically; demote the side you do not want, then run again. Nothing has been written in
any of these cases. See [Data replication](#data-replication).

### A wrapper runtime is refused

A `cli` key (`kubernetes.cli`, `docker.cli`, `podman.cli`) names one program: a bare name
found on `PATH` or an absolute path. A wrapper that is two words, such as `microk8s kubectl`
or `lima nerdctl`, is refused for its whitespace, and so is a privilege-escalation wrapper
(`sudo`). Name a single program that runs it -- `microk8s.kubectl`, or the absolute path of a
script -- and the tool says `running <program> in place of kubectl` and goes on. See
[The client keys are executable content](configuration.md#the-client-keys-are-executable-content).

### Podman: podman.cli is not the podman systemd runs

A podman deploy writes the quadlet unit, reloads systemd and then reads the program systemd runs
for the unit (`systemctl show -p ExecStart`) before it creates any secret or starts anything. If
`podman.cli` (default `podman`) is not the same real file -- links are followed, a wrapper script
is a different file -- the deploy stops with an error naming both programs, and says the unit was
written but no secret was created and nothing was started. A secret created with one podman is not
seen by the other unless both share a store. Set `podman.cli` to the program the error names, or
leave it out; then deploy again. If systemd prints no program for the unit, the error says so:
check the unit name and that the reload ran. The certificate hot-swap runs the same check before it writes the certificate secret (the error then says no secret was written). A preview skips the check.

### Forbidden: cannot list deployments at the cluster scope

`operator deploy`, `operator remove` and `validate` each look for an operator that is already
installed, with one `kubectl get deployment --all-namespaces`. An identity without a
cluster-scope `list` on deployments gets kubectl's `Error from server (Forbidden):
deployments.apps is forbidden: User "..." cannot list resource "deployments" in API group
"apps" at the cluster scope`, and the command carries on: one `[warn]` follows it, and the
operator is read by name in the namespace `kubernetes.operator.namespace` resolves to. That
line is expected for such an identity, not a failure. What it costs, and the
`escalate`/`bind` check a first install then makes, are in
[Bringing up a fresh cluster](#bringing-up-a-fresh-cluster). `operator remove` also lists
broker resources cluster-wide first, to decide whether the CRDs may go, and kubectl prints
its own Forbidden for that list too; a failed list keeps the CRDs -- with `--delete-crd` the
removal is refused before anything is deleted -- which is the safe direction.
`broker status --all` is cluster-wide by design and needs that list outright; `broker status`
without it needs only the namespace. What each command needs, and what only warns, is in
[Permissions](#permissions).
