# An Agent the Other Agents Can't See

A small prototype of a watcher that Kubernetes workers cannot see, and the
live demo for the AMD DevOps World 2026 talk of the same name.

"Agent" here means anything that acts for you with nobody watching:
operators, CI runners and GitOps controllers, and increasingly AI agents that
open pull requests, fix builds and act on alerts. The prototype shows the
idea on Kubernetes controllers, where it can be proved with no model in the
loop. The talk then argues why it matters more when the worker is an AI
agent. Neither the workers nor the watcher in this repository uses a model.

The watcher runs in its own namespace under its own ServiceAccount. It never
asks a worker how it is doing. It infers stuck work from state the worker has
to leave behind in order to do its job at all: a Lease, an
`observedGeneration`, a queue's pending list, the gap between a Git branch and
the objects it describes. The workers are given no client for the watcher, no
copy of its rules, and no way to reach it.

![Three workers wedged while every pod reads 1/1 Running](docs/img/04-all-three-wedged.png)

*Left: what the workers' own layer says. Right: what the watcher says. Same
cluster, same moment.*

## The problem

The checks we give unattended workers (readiness and liveness probes, a
`/health` endpoint, a sidecar) live inside the worker's own layer. They are
written by the worker's author, answered by the worker's process, and they
ask the worker a question. They prove that the goroutine which answers probes
is alive. They do not prove that the work is moving.

So an operator, a CI runner or a GitOps controller can sit at `1/1 Running`
with zero restarts for hours while doing nothing. And a worker that can see
the check tends to pass the check: by accident when the same person writes
the handler and the probe, and by design when the worker is a model reading
its own evaluation criteria.

## The idea

Put the watcher where the worker cannot see it, and have it read side effects
instead of asking questions.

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

There is no arrow from the worker layer to the watcher. `make
verify-oblivious` checks that, rather than asking you to believe it.

## Quick start

You need Docker, minikube, kubectl, Go 1.27 or later, Python 3, bash and
make. Built and tested on macOS on Apple silicon with minikube v1.39 (Docker
driver) and Kubernetes v1.37.

```
make demo-up        # cluster, images, workers, watcher: about a minute
make dashboard      # in a second terminal; then open http://localhost:8080
make pods           # in a third terminal: the workers' own view
```

Then break something:

```
make verify-oblivious   # 12 checks that the workers cannot see the watcher
make wedge-operator     # scenario A
make wedge-agent        # scenario B
make wedge-syncer       # scenario C
make recover            # remove the poison inputs, restart the workers
```

Each fault leaves its pod at `1/1 Running` with 0 restarts. Each is caught by
the watcher within 30 seconds.

[DEMO.md](DEMO.md) walks through every step with the output to expect.
`make help` lists every target.

The demo creates a minikube profile and a kube context called `devopsworld`
and leaves your current context alone. Every `make` target passes
`--context devopsworld`.

## The three scenarios

| | Worker | Poison input | What goes wrong | Finding | Fires after |
|---|---|---|---|---|---|
| A | `widget-operator`, a leader-elected controller | A Widget with `spec.fault: hang` | Reconcile blocks. The operator's own watchdog steps down politely, and the polite shutdown waits for the reconcile that never returns. | `LeaseNotRenewed`, then `SpecNotObserved` | 16 to 19s, 20 to 25s |
| B | `build-agent`, a queue consumer | A job with `fault=hang` | The build blocks. The agent never acks and never claims again, while jobs queue up behind it. | `QueueStalled` | 11 to 13s |
| C | `config-syncer`, a GitOps controller | A commit annotated `shop.example.com/fault: hang` | The render step blocks. Git moves on and the cluster stays where it was. | `GitNotApplied` | 16 to 18s |

The faults are in the workers. The watcher does not stage them and has no
special knowledge of them. Timings are measured over unattended runs of
`make rehearse`: ten for A and B, six for C.

## How the watcher decides

A signal is usable when the worker cannot do its job without producing it, so
faking it costs about as much as doing the work.

| To do its job, a worker must | Detector | Fires when |
|---|---|---|
| Renew its Lease | `lease` | Not renewed for 2 lease durations, or the holder is no longer a pod |
| Write `status.observedGeneration` after acting on a spec | `progress` | `generation` has stayed ahead for 20s with no advance |
| Claim a queue entry, then ack it | `queue` | A claimed entry is idle for 10s while work piles up behind it |
| Make the live object match Git | `gitops` | A live object differs from the branch head for 15s and nothing has written to it |

Each detector implements one small interface:

```go
type Detector interface {
    Name() string
    Evaluate(ctx context.Context, now time.Time) ([]Finding, error)
}
```

Choices worth knowing about:

- **The watcher's own clock.** Staleness is measured from when the watcher
  last saw a record change, not from a timestamp the worker wrote.
- **Blind is not green.** If a detector cannot read, its last findings stand
  and the dashboard says it cannot look.
- **Pod status annotates, never decides.** "Running, Ready 1/1, 0 restarts"
  is shown next to a finding to make the contrast plain. Almost no finding
  depends on it.
- **Slow is not stalled, and behind is not stuck.** A long build with nothing
  queued behind it is not flagged. Neither is a syncer that is one commit
  behind a busy branch.

Thresholds live in [`deploy/watcher/rules.yaml`](deploy/watcher/rules.yaml)
and are short for the demo. The watcher serves a dashboard at `/`, JSON at
`/api/findings` and `/api/state`, and Prometheus metrics at `/metrics`.

## Checking that the workers cannot see it

`make verify-oblivious` exits non-zero if any of these stops being true. Add
`PROBE=1` to also test the network from inside the workers' namespace.

- Worker manifests, worker source and demo inputs never mention the watcher.
- The two Go modules do not import each other.
- No live object in the workers' namespaces refers to the watcher.
- No worker ServiceAccount can read the watcher's namespace or list
  namespaces.
- The watcher has no Service, so there is no name to resolve.
- The watcher's rules exist in one place.
- The watcher's Kubernetes permissions are read-only, with no exec, attach,
  proxy, port-forward or logs.
- The watcher's queue credential cannot add, ack or delete, and the workers'
  queue credential cannot list other clients.
- The Git server refuses pushes.
- With `PROBE=1`: a pod in `workers` reaches the queue but cannot connect to
  the watcher.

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

## Repository layout

```
watcher/     the watcher: its own Go module and image
workers/     the four demo workers: their own Go module and image
gitserver/   the Git server image: git daemon, the seed flags, set-flag
deploy/      workers/, queue/, source/, watcher/: plain manifests, applied separately
demo/        the poison inputs: a widget, a job, a commit
hack/        verify-oblivious.sh, rehearse.sh, recover.sh and helpers
docs/        architecture, talk outline, stage runbook, stills
slides/      the talk's slide deck: a single offline HTML page, and a PDF
DEMO.md      the demo as a step-by-step walk-through
```

## Documents

| Document | For |
|---|---|
| [DEMO.md](DEMO.md) | Walking the demo yourself, one step at a time, with expected output |
| [docs/architecture.md](docs/architecture.md) | The design: invariants, signals, components, sequence diagrams, limits |
| [docs/demo-runbook.md](docs/demo-runbook.md) | Performing the demo on stage in about seven minutes: timings, lines, what to do when it goes wrong |
| [docs/talk-outline.md](docs/talk-outline.md) | The 25-minute talk, section by section |
| [slides/index.html](slides/index.html) | The slides, with speaker notes. `make slides` opens them: arrow keys to move, `N` for notes, `T` for dark, `F` for full screen |
| [slides/an-agent-the-other-agents-cant-see.pdf](slides/an-agent-the-other-agents-cant-see.pdf) | The same slides as a PDF. `make slides-pdf` regenerates it |

## Developing

```
make test       # unit tests for the detectors and the findings store
make reload     # rebuild the images and restart everything
make rehearse   # the whole demo, unattended, timing every beat
make record     # rehearse while recording the dashboard as an offline fallback
make slides-pdf # regenerate the PDF after editing slides/index.html
```

`make rehearse` fails if a finding misses its 30 second budget or if any
worker pod ever stops reading Ready with 0 restarts, since that would break
the premise.

## Limits

This is a prototype for a talk.

- The three faults are deliberate and injected through demo-only fields.
- One replica, polling every 2 seconds, findings held in memory.
- Redis Streams is the only queue supported, and the Git comparison handles
  one kind of object per rule.
- The watcher reads Leases, pods and widgets in every namespace. The
  alternative is a RoleBinding in the workers' namespace, which would name
  the watcher where the workers live.
- `GitNotApplied` compares two records and does not see the syncer. Reverting
  a bad commit clears the finding even though the syncer is still wedged.
- The watcher exports metrics for an alerting system; it is not one.
- It watches Kubernetes workers, with plain code. The talk argues the same
  pattern applies to AI agents, as the worker or as a judge of the evidence;
  this code does not watch them and contains no model.

[docs/architecture.md](docs/architecture.md#limits) has the full list,
including what was tested and how.

## License

No license has been chosen yet. Until one is added, the usual default
applies: all rights reserved.
