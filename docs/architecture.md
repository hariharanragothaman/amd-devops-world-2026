# Architecture: an agent the other agents can't see

## The claim

A watcher belongs in a layer the workers it watches are oblivious to. It does
not ask a worker how it is doing. It infers stuck work from state the worker
has to leave behind in order to do its job at all, and the worker is given no
client for the watcher and no copy of its rules.

The prototype in this repository shows the claim on a local cluster with
three ordinary workers, each of which can be wedged while every probe stays
green.

## Two layers

```mermaid
flowchart LR
  subgraph workerLayer [Worker layer: visible to the agent]
    Operator[widget_operator]
    Agent[build_agent]
    Syncer[config_syncer]
    Probes["Probes and Ready"]
  end
  subgraph exhaust [State the workers leave behind]
    Lease["Lease in apiserver"]
    Status["generation and observedGeneration"]
    Stream["Redis stream and consumer group"]
    Live["Live objects, next to Git HEAD"]
  end
  subgraph obliviousLayer [Oblivious layer]
    Watcher["watcher: own Deployment and ServiceAccount"]
    Findings["Findings, dashboard, metrics"]
  end
  Probes -.->|"stays green"| Operator
  Probes -.->|"stays green"| Agent
  Probes -.->|"stays green"| Syncer
  Operator -->|renews| Lease
  Operator -->|writes| Status
  Agent -->|"claims and acks"| Stream
  Syncer -->|"applies commits"| Live
  Watcher -->|"read-only list"| Lease
  Watcher -->|"read-only list"| Status
  Watcher -->|"read-only XINFO and XPENDING"| Stream
  Watcher -->|"fetch and get"| Live
  Watcher --> Findings
```

There is no arrow from the worker layer to the watcher. The rest of this
document is about keeping it that way.

| | Worker's layer | Oblivious layer |
|---|---|---|
| Who writes the check | The worker's author | Someone else |
| What is checked | An answer the worker gives | A side effect the worker cannot avoid |
| What the worker can see | The probe path, the sidecar, the health handler | Nothing |
| Fails when | The process dies | The work stops |

## Where everything runs

```mermaid
flowchart TB
  subgraph nsWorkers ["namespace: workers"]
    Operator[widget-operator]
    Agent[build-agent]
    Producer[job-producer]
    Syncer[config-syncer]
  end
  subgraph nsQueue ["namespace: queue"]
    Redis[("Redis stream: builds")]
  end
  subgraph nsSource ["namespace: source"]
    Git[("Git repository: shop-config")]
  end
  subgraph controlPlane ["control plane"]
    API[apiserver]
  end
  subgraph nsWatcher ["namespace: oblivious-system"]
    Watcher[watcher]
  end
  Operator -->|"Lease, Widget status"| API
  Syncer -->|"apply ConfigMap"| API
  Syncer -->|fetch| Git
  Producer -->|XADD| Redis
  Agent -->|"XREADGROUP, XACK"| Redis
  Watcher -->|"get and list, read-only ClusterRole"| API
  Watcher -->|"XINFO and XPENDING, read-only ACL user"| Redis
  Watcher -->|"fetch only"| Git
```

Every arrow out of `oblivious-system` is a read of a system of record. No
arrow goes into it: the watcher has no Service, a NetworkPolicy denies all
ingress, and the dashboard is reached by port-forward through the kubelet.
No arrow joins the watcher to a worker pod in either direction.

## The split, and how each part is checked

Every row is asserted by `make verify-oblivious`, which exits non-zero if any
of them stops being true.

| Invariant | How it is kept | How it is checked |
|---|---|---|
| Worker manifests never name the watcher | Separate `deploy/workers`, `deploy/queue`, `deploy/source`, `deploy/watcher`, applied separately | Search of manifests, the Git server image and demo inputs for any mention |
| Worker code has no client for the watcher | Two Go modules, two images, no shared package | `go list -deps` in each module, plus a source search |
| Nothing in the workers' namespaces points at the watcher | ClusterRoleBinding instead of a RoleBinding in `workers`; no shared ConfigMap or Secret | Dump of live objects in `workers`, `queue` and `source`, searched |
| Workers cannot read the watcher's namespace | Worker ServiceAccounts hold no permissions there, and cannot list namespaces | `kubectl auth can-i --list` for every worker ServiceAccount |
| There is no name to resolve | The watcher has no Service; the dashboard is reached by port-forward | No Service exists in `oblivious-system` |
| The rules exist in one place | One ConfigMap in `oblivious-system` | Label search across all namespaces |
| The watcher can only read | ClusterRole grants `get`, `list`, `watch` on leases, pods and widgets, and `get` on the one ConfigMap the Git repository describes | Effective permissions listed and compared |
| The watcher cannot reach into a worker | No `pods/exec`, `attach`, `proxy`, `portforward` or `log` | `kubectl auth can-i --subresource` for each |
| The watcher cannot change the queue | Redis ACL user limited to `XINFO`, `XPENDING`, `XLEN` on one key | `ACL DRYRUN` of write commands |
| Workers cannot discover the watcher through the queue | Worker ACL user cannot run `CLIENT LIST` or `ACL LIST`; the watcher's user is named `readonly`, for what it may do | `ACL DRYRUN` of those commands |
| The watcher cannot change Git | The Git server serves fetches only; the watcher holds no credential for it | A push over the network is attempted and must be refused |
| A worker cannot open a connection to the watcher | Default-deny ingress NetworkPolicy on `oblivious-system` | With `PROBE=1`: a pod in `workers` reaches the queue but not the watcher |

The last row depends on the CNI. Without `PROBE=1` the script reports the
policy as shipped, not enforced. On the demo cluster (minikube with kindnet)
the probe shows it is enforced.

## What workers have to leave behind

A signal is usable when the worker cannot do its job without producing it, so
faking it costs about as much as doing the work.

| Worker | To do its job it must | Detector | Fires when | Finding |
|---|---|---|---|---|
| Leader-elected controller | Renew its Lease | `lease` | Not renewed for 2 lease durations | `LeaseNotRenewed` |
| Leader-elected controller | Exist as a pod | `lease` | Holder has resolved to no pod for 15s | `LeaseHolderGone` |
| Any controller | Write `status.observedGeneration` after acting on a spec | `progress` | `generation` ahead for 20s with no advance | `SpecNotObserved` |
| Queue consumer | Claim an entry, then ack it to be given the next | `queue` | A claimed entry idle for 10s while lag grows or stands at 5 or more | `QueueStalled` |
| Sync controller | Make the live object match the manifest at the branch head | `gitops` | A live object differs from Git for 15s with nothing writing to it | `GitNotApplied` |

Thresholds live in `deploy/watcher/rules.yaml` and are short for the demo.

### One signal is not enough

In client-go, Lease renewal runs in its own loop, independent of reconcile
workers. A stuck reconcile does not stop renewal by itself: in the demo the
Lease keeps being renewed after the reconcile hangs, and only stops when the
operator steps down. So:

- `LeaseNotRenewed` catches a leader that has given up without exiting.
- `SpecNotObserved` catches a leader that is still renewing while its
  reconciles go nowhere.

Scenario A triggers both. An operator that hangs without stepping down
triggers only the second. Tested by running the operator with `WATCHDOG=off`:
32 seconds after the poison widget the Lease was still being renewed every
second, the pod was `1/1 Running`, and `SpecNotObserved` was the only
finding. To reproduce:

```
kubectl --context devopsworld set env deploy/widget-operator -n workers WATCHDOG=off
make wedge-operator        # wait 25s: SpecNotObserved only
make recover
kubectl --context devopsworld set env deploy/widget-operator -n workers WATCHDOG-
```

## Components

### Workers (`workers/`)

Deliberately ordinary, and unaware of anything in this document.

- **widget-operator**: client-go leader election on a Lease, an informer and
  work queue, and a reconcile that copies `metadata.generation` to
  `status.observedGeneration`. `/healthz` and `/readyz` are plain pings, as
  kubebuilder scaffolds them.
- **build-agent**: claims one entry at a time from the `builds` stream through
  the `agents` consumer group, sleeps for the build, acks. `/readyz` pings
  Redis.
- **job-producer**: appends one job a second.
- **config-syncer**: a small GitOps controller. Every 2s it asks Git where
  `main` is; when it has moved, it fetches the commit and server-side applies
  the ConfigMap under `flags/`. `/readyz` checks that Git is reachable.

The desired state lives in a real Git server (`gitserver/`, deployed from
`deploy/source`): `git daemon` serving one repository, `shop-config`, fetch
only. It is a system of record like the queue, not a worker. Commits are made
inside its pod by `make ship-flag` and `make wedge-syncer`, standing in for a
merged pull request.

Each worker has one deliberate fault path, triggered by a poison input. The
fault is in the worker, not staged by the watcher.

| | Trigger | What happens | What the worker's layer shows |
|---|---|---|---|
| A | A Widget with `spec.fault: hang` | Reconcile blocks, as a call with no deadline would. The operator's own watchdog notices after 3s and steps down for a clean restart. Shutdown waits for in-flight reconciles, and that one never returns. | `1/1 Running`, 0 restarts |
| B | A job with `fault=hang` | The build blocks, as a subprocess waited on with no timeout would. The claim loop never comes back around. | `1/1 Running`, 0 restarts |
| C | A commit whose manifest is annotated `shop.example.com/fault: hang` | The render step blocks, as fetching a remote base with no timeout would. The sync loop never comes back around, so later commits are not applied either. | `1/1 Running`, 0 restarts |

Fault A contains an in-layer monitor: the watchdog. It detects the problem
correctly, and its remedy is what produces the silent state.

### Watcher (`watcher/`)

```go
type Detector interface {
    Name() string
    Evaluate(ctx context.Context, now time.Time) ([]Finding, error)
}
```

- **Engine** (`internal/engine`): every 2s, snapshot pod status, run each
  detector, sync results into the store.
- **Detectors** (`internal/detect`): `lease`, `queue`, `progress`, `gitops`.
  Each reads through a small interface (`LeaseLister`, `StreamReader`,
  `ObjectLister`, `GitReader` and `LiveReader`) that is its whole view of the
  outside world.
- **Store** (`internal/findings`): active findings plus the last 20 resolved.
  In memory.
- **Outputs**: the dashboard at `/`, JSON at `/api/findings` and
  `/api/state`, Prometheus metrics at `/metrics`, and a structured log line
  when a finding opens or resolves.

The watcher talks to the apiserver, to Redis and to the Git server. It never
opens a connection to a worker pod.

### Design decisions worth saying out loud

- **The watcher's own clock.** Lease staleness is measured from when the
  watcher last saw the record change, not from the `renewTime` the holder
  wrote. The worker's clock is one more thing not to trust. The cost: after a
  watcher restart, a Lease that was already stale takes another two lease
  durations to be flagged.
- **Blind is not green.** If a detector cannot read, its last findings stand,
  the dashboard shows "Cannot see: no verdict", and
  `oblivious_detector_last_success_timestamp_seconds` stops advancing. If the
  pod snapshot fails, the whole poll is skipped rather than turning "could
  not look" into "holder gone".
- **Pod status annotates, never decides.** The watcher reads pod phase and
  readiness from the apiserver to put "Running, Ready 1/1, 0 restarts" next
  to a finding. No finding depends on it except `LeaseHolderGone`, which
  needs to know whether the pod exists.
- **Two lease durations, not one and a half.** A healthy handover during a
  rolling restart can take a full lease duration plus the candidate's retry
  jitter. At 1.5 the margin was under a second.
- **Slow is not stalled.** A long build with nothing queued behind it is not
  flagged. The queue rule needs both a stuck entry and work piling up.
- **Behind is not stuck.** The Git rule's timer restarts whenever something
  writes the live object. A syncer that is one commit behind a busy branch is
  moving, and is not flagged.
- **Compare only what Git sets.** The `gitops` detector checks the fields the
  manifest names and ignores metadata, so defaults and annotations added in
  the cluster are not differences. It says who wrote the live object last by
  reading `managedFields`, which the apiserver keeps, not by asking the
  syncer.

## Scenario A, end to end

```mermaid
sequenceDiagram
  participant You
  participant API as apiserver
  participant Op as widget_operator
  participant Kubelet
  participant W as watcher
  You->>API: apply poison Widget
  API-->>Op: informer event
  Op->>Op: reconcile blocks
  Op->>API: renew Lease (still renewing)
  Op->>Op: watchdog steps down after 3s
  Note over Op: shutdown waits for the stuck reconcile
  Kubelet->>Op: GET /healthz and /readyz
  Op-->>Kubelet: 200 ok
  loop every 2s
    W->>API: list Leases, Widgets, Pods
  end
  Note over W: Lease unchanged for 12s
  W->>W: LeaseNotRenewed
  Note over W: generation ahead for 20s
  W->>W: SpecNotObserved
```

Measured on the demo cluster, from applying the widget: `LeaseNotRenewed`
after 16 to 19s, `SpecNotObserved` after 20 to 25s.

## Scenario B, end to end

```mermaid
sequenceDiagram
  participant You
  participant Q as Redis stream
  participant Agent as build_agent
  participant Kubelet
  participant W as watcher
  You->>Q: XADD the poison job
  Agent->>Q: XREADGROUP claims it
  Agent->>Agent: build blocks
  Note over Agent: never acks, never claims again
  Note over Q: the producer keeps adding one job a second
  Kubelet->>Agent: GET /healthz and /readyz
  Agent-->>Kubelet: 200 ok
  loop every 2s
    W->>Q: XINFO GROUPS and XPENDING
  end
  Note over W: claimed entry idle for 10s while lag grows
  W->>W: QueueStalled
```

Measured: `QueueStalled` after 11 to 13s.

## Scenario C, end to end

```mermaid
sequenceDiagram
  participant You
  participant Git
  participant Sync as config_syncer
  participant API as apiserver
  participant W as watcher
  You->>Git: merge the poison commit
  Sync->>Git: where is main?
  Git-->>Sync: a new commit
  Sync->>Sync: render blocks
  Note over Sync: probes still answer 200, nothing is applied
  loop every 2s
    W->>Git: where is main?
    W->>API: get ConfigMap feature-flags
  end
  Note over W: live object differs from Git for 15s and nothing has written it
  W->>W: GitNotApplied
```

Measured: `GitNotApplied` after 16 to 18s, where a good commit reaches the
cluster in 1 to 3s. `make recover` clears all three scenarios in 7 to 10s.

## What fails when the watcher shares a layer

| Watcher lives | It shares | So it misses |
|---|---|---|
| In the worker's process, as a library or a `/health` handler | The author, the runtime, and the definition of healthy | A stuck work goroutine next to a healthy HTTP goroutine. This is fault A and fault B. |
| In the worker's process, as a watchdog | The worker's assumptions about how to recover | Its own remedy going wrong. Fault A's watchdog is the cause of the silent state. |
| In the worker's pod, as a sidecar | Lifecycle, node, network identity, usually the ServiceAccount, and a place in the worker's manifest | Anything that takes the pod with it, and anything the worker's endpoint does not admit to |
| Behind the worker's probe path | The meaning of Ready | The work. Ready also gates rollouts, so making it stricter has side effects: while building this prototype, tying readiness to leadership deadlocked rolling updates. |
| In the worker's prompt, as an eval | The context window | Whatever the worker can satisfy by reading the check |

## Limits

- **Deliberate faults.** All three wedges are injected through a demo-only field.
  They reproduce common bugs; they are not found in the wild here.
- **Unheld Leases are ignored.** An operator that releases its Lease when it
  steps down leaves no holder, and the `lease` detector says nothing.
  Tested by running the operator with `RELEASE_LEASE=on`: 35 seconds after
  the poison widget the Lease had no holder, the Lease signal had gone from
  the dashboard, and `SpecNotObserved` was the only finding. One more reason
  for two signals.
- **Holder identity is assumed to start with the pod name**, as client-go
  identities conventionally do.
- **Cluster-wide read.** The ClusterRoleBinding grants read on leases, pods
  and widgets in every namespace. The alternative, a RoleBinding per watched
  namespace, leaves an object naming the watcher where workers live.
- **A revert hides a wedged syncer.** `GitNotApplied` compares two records;
  it does not see the syncer. Reverting the poison commit makes Git equal to
  what the cluster already has, so the finding clears while the syncer is
  still blocked. The next commit raises it again. Tested: the finding
  cleared within 6s of the revert, and returned after a further good commit
  went unapplied.
- **The Git comparison is narrow.** One kind per rule, one object per file,
  and no check for objects that were deleted from Git but still exist. The
  watcher may read only ConfigMaps named in its ClusterRole, so a new object
  in the repository needs a line of RBAC before it can be compared. Until
  then the read is refused and the detector reports an error, not a verdict.
  Tested by taking the permission away while a finding was open: the
  dashboard showed "The gitops detector cannot look", the finding stayed,
  and the detector resumed when the permission came back
  (`docs/img/06-cannot-look.png`).
- **The Git server is anonymous.** `git://` has no authentication. Anything
  that can reach it can fetch; nothing can push. A real repository would
  give the watcher its own read-only credential, as the queue does.
- **Redis Streams only** for queues, though `StreamReader` is two methods.
- **Polling, one replica, findings in memory.** A restart forgets history.
- **Not an alerting system.** It exports `oblivious_findings` for one.
- **Who watches the watcher.** The same principle applies: alert on
  `oblivious_detector_last_success_timestamp_seconds` from outside, not on
  the watcher's own `/healthz`.

## Not in the live demo

These follow the same pattern and are covered by slides. (A stalled GitOps
controller used to be on this list. It is now scenario C.)

| Scenario | State left behind | Compared against | Why not live |
|---|---|---|---|
| Operator's conditions are stale | apiserver audit log of its writes | The conditions it reported | Needs audit webhook flags on the apiserver; riskiest to stage |
| AI agent (an LLM-backed worker) | Tool calls, diffs, CI results, queue state | What the worker says it did | Argued in the closing section of the talk; not built |

## Layout

```
watcher/     own go.mod: cmd/watcher, internal/{config,detect,engine,findings,ui}
workers/     own go.mod: cmd/{widget-operator,build-agent,job-producer,config-syncer}
gitserver/   the Git server image: git daemon, the seed flags, set-flag
deploy/      workers/, queue/, source/, watcher/: plain manifests, applied separately
demo/        widgets.yaml, poison-widget.yaml, poison-job.sh, git-commit.sh
hack/        verify-oblivious.sh, rehearse.sh, recover.sh, gen-secrets.sh,
             preload-images.sh, screenshot.sh, record.sh, flags.sh
docs/        this file, talk-outline.md, demo-runbook.md, img/, fallback/
slides/      the slide deck: index.html and a PDF export
DEMO.md      the demo as a step-by-step walk-through
```
