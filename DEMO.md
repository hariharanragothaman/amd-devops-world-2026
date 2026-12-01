# Demo walk-through

The whole demo, one step at a time. Each step says what to type, what you
should see, and how long to wait. Walking all of it takes about ten minutes.

Every output below was captured from a real run. Pod name suffixes, commit
hashes, job ids and clock times will differ on yours.

If you are performing this on stage, use
[docs/demo-runbook.md](docs/demo-runbook.md) instead. It covers the same
steps with the clock, the lines to say, and what to do when something goes
wrong.

## What you will show

Three ordinary workers get stuck, one after another. Each one's pod stays at
`1/1 Running` with 0 restarts. A watcher the workers cannot see catches each
of them within 30 seconds, from state the worker left behind.

| Step | What happens | Time |
|---|---|---|
| 1 to 3 | Bring it up and look at the healthy state | 2 min |
| 4 | Check that the workers cannot see the watcher | 30s |
| 5 | Scenario A: the operator stops, its Lease goes stale | 1.5 min |
| 6 | Scenario B: the build agent stops, the queue backs up | 1 min |
| 7 | Scenario C: the config syncer stops, Git and the cluster disagree | 1.5 min |
| 8 | Recover | 30s |
| 9 | Reset or tear down | 30s |

Steps 5, 6 and 7 are independent. Run any of them, in any order.

## Before you start

- [ ] Docker is running.
- [ ] `minikube`, `kubectl`, `go`, `python3` and `make` are installed.
- [ ] You are in the repository root.
- [ ] You have three terminals. Call them **A** (commands), **B** (dashboard
      tunnel) and **C** (pod watch).

## Step 1. Bring the demo up

Terminal A:

```
make demo-up
```

Wait about a minute (longer the first time, while base images download).

You should see, as the last line:

```
Demo is up. Next: 'make dashboard' in one terminal, 'make pods' in another.
```

- [ ] The last line says the demo is up.

This creates a minikube profile and a kube context named `devopsworld`. Your
current kube context is not changed.

## Step 2. Open the two views

Terminal B:

```
make dashboard
```

```
Dashboard: http://localhost:8080   (Ctrl-C twice to stop)
Forwarding from 127.0.0.1:8080 -> 8080
```

Leave it running. Open `http://localhost:8080` in a browser.

Terminal C:

```
make pods
```

```
NAME                              READY   STATUS    RESTARTS   AGE
build-agent-5bd77f7f94-7xlnf      1/1     Running   0          2m29s
config-syncer-cdc5cbd85-gh5cq     1/1     Running   0          2m29s
job-producer-5bdf64b599-4jpmp     1/1     Running   0          2m29s
widget-operator-747b979cf-2tbfp   1/1     Running   0          2m29s
```

Leave it running too. This is the workers' own layer: what the kubelet says
about each pod.

- [ ] The browser shows the dashboard with two columns.
- [ ] Terminal C lists four pods, all `1/1 Running` with 0 restarts.

## Step 3. Look at the healthy state

Terminal A:

```
make status
```

```
NAME                              READY   STATUS    RESTARTS   AGE
build-agent-5bd77f7f94-7xlnf      1/1     Running   0          2m29s
config-syncer-cdc5cbd85-gh5cq     1/1     Running   0          2m29s
job-producer-5bdf64b599-4jpmp     1/1     Running   0          2m29s
widget-operator-747b979cf-2tbfp   1/1     Running   0          2m29s

NAME              HOLDER                            AGE
widget-operator   widget-operator-747b979cf-2tbfp   6m20s

NAME              SIZE   GENERATION   OBSERVED   PHASE
checkout-button   1      1            1          Ready
homepage-banner   3      1            1          Ready

feature-flags: {"checkout_v2":"off","holiday_banner":"off"}

NAME                       READY   STATUS    RESTARTS   AGE
watcher-7d6cbfcc46-m4245   1/1     Running   0          2m28s
```

On the dashboard:

- [ ] Left column, green: **All 4 pods Ready, 0 restarts**.
- [ ] Right column, green: **No findings: work is progressing**.
- [ ] Four green signals on the right:
  - `Lease workers/widget-operator`: renewed 0s or 1s ago
  - `Stream builds, group agents`: lag 0 or 1
  - `widgets.shop.example.com in workers`: 2 of 2 observed
  - `Git shop-config@main`: 1 of 1 applied

The left column and terminal C are the same information. The right column
comes from a pod in another namespace that none of the four workers know
about.

## Step 4. Check that the workers cannot see the watcher

Terminal A:

```
make verify-oblivious
```

About 3 seconds.

```
Can the workers see the watcher?

 In the repository
  PASS  worker, queue and Git server manifests, and demo inputs, never mention the watcher
  PASS  worker source never mentions the watcher
  PASS  separate Go modules, neither importing the other

 In the cluster
  PASS  no object in namespaces workers queue source refers to the watcher
  PASS  none of the 8 worker ServiceAccounts can read anything in oblivious-system, or list namespaces
  PASS  the watcher has no Service: there is no name for a worker to resolve
  PASS  the watcher's rules exist only in oblivious-system

Can the watcher do anything but read?

  PASS  the watcher's permissions in workers are read-only: pods, leases, widgets, configmaps
  PASS  the watcher cannot exec, attach, proxy, port-forward or read logs in a worker pod
  PASS  the watcher's queue credential cannot add, ack or delete
  PASS  the workers' queue credential cannot list other clients or users
  PASS  the Git server refuses a push over the network: the watcher can fetch and nothing more

Can a worker open a connection to the watcher?

  INFO  NetworkPolicy default-deny-ingress is shipped. Enforcement depends on the CNI and was
  INFO  not tested; rerun with --probe-network to test it from inside the workers namespace.

12 passed, 0 failed
```

- [ ] The last line is `12 passed, 0 failed`.

Optional: `make verify-oblivious PROBE=1` takes about 8 seconds and also
starts a pod in the workers' namespace to try the network. It ends with
`13 passed, 0 failed`. A probe pod appears briefly in terminal C.

## Step 5. Scenario A: the operator

Look at the input first:

```
cat demo/poison-widget.yaml
```

It is one Widget with `spec.fault: hang`. Reconciling it makes the operator
call a dependency with no deadline, and the call never returns.

Apply it:

```
make wedge-operator
```

```
widget.shop.example.com/holiday-sale created
```

Now watch, without typing anything.

- [ ] **Terminal C does not change.** `widget-operator` stays `1/1 Running`,
      0 restarts. So does the left column of the dashboard.
- [ ] **After 16 to 19 seconds:** the Lease signal turns red and a
      `LeaseNotRenewed` card appears. Its evidence includes
      `holder's pod: Running, Ready 1/1, 0 restarts`.
- [ ] **After 20 to 25 seconds:** a `SpecNotObserved` card appears above it,
      naming `holiday-sale`: generation 1, observed 0.

Then ask the operator for its own account:

```
make operator-log
```

```
22:35:44.397011 operator: cache synced, reconciling widgets in "workers"
22:38:08.681790 reconcile workers/holiday-sale: fetching blueprint (no deadline set)
22:38:12.398940 watchdog: reconcile in flight for 4s, stepping down for a clean restart
22:38:12.399166 leader: widget-operator-747b979cf-2tbfp stopped leading
22:38:12.399172 shutdown: waiting for in-flight reconciles to drain before exit
```

- [ ] The last three lines are the watchdog stepping down, the leader
      stopping, and the shutdown waiting.

The operator has its own watchdog, and it worked. It stepped down for a clean
restart. The clean restart is waiting for the one reconcile that will never
finish.

## Step 6. Scenario B: the build agent

```
make wedge-agent
```

```
enqueued poison job 1796078315921-0 on stream builds
```

It is one build whose subprocess never exits.

- [ ] **At once:** on the `Stream builds, group agents` line, lag starts
      climbing by about one a second and the sparkline rises.
- [ ] **Terminal C does not change.** `build-agent` stays `1/1 Running`.
- [ ] **After 11 to 13 seconds:** a `QueueStalled` card appears on top. Its
      evidence includes `consumer's pod: Running, Ready 1/1, 0 restarts`.

The agent's own account:

```
make agent-log
```

```
22:38:34.327658 build 1796078314094-0: billing@cfbe0f1 ok in 232ms
22:38:35.303280 build 1796078315094-0: notifications@d9ecd0a ok in 208ms
22:38:35.921728 build 1796078315921-0: payments@deadbee started (subprocess waited on with no timeout)
```

- [ ] The last line is a build that started and nothing after it.

## Step 7. Scenario C: the config syncer

First, what healthy looks like. Merge a good commit:

```
make ship-flag
```

```
main is now 0afa5c1: turn on checkout v2
  -  checkout_v2: "off"
  +  checkout_v2: "on"
```

Wait 3 seconds, then compare Git with the cluster:

```
make flags
```

```
Git, main:
  0afa5c1  turn on checkout v2
  checkout_v2: "on"
  holiday_banner: "off"
Cluster, ConfigMap workers/feature-flags:
  checkout_v2: "on"
  holiday_banner: "off"
```

- [ ] Git and the cluster agree.
- [ ] On the dashboard the `Git shop-config@main` line shows the new commit
      and stays green.

Now merge the poison commit:

```
make wedge-syncer
```

```
main is now e4b21d1: turn on the holiday banner
  +  annotations:
  +    shop.example.com/fault: hang
  -  holiday_banner: "off"
  +  holiday_banner: "on"
```

The annotation makes the syncer's render step hang, the way fetching a remote
base with no timeout would.

- [ ] **At once:** the Git line shows the new commit with
      `0 of 1 applied, waiting`. It is not red yet.
- [ ] **Terminal C does not change.** `config-syncer` stays `1/1 Running`.
- [ ] **After 16 to 18 seconds:** a `GitNotApplied` card appears on top. Its
      evidence includes `data.holiday_banner is "off", Git says "on"` and
      `writer's pod: Running, Ready 1/1, 0 restarts`.

Compare again:

```
make flags
```

```
Git, main:
  e4b21d1  turn on the holiday banner
  checkout_v2: "on"
  holiday_banner: "on"
Cluster, ConfigMap workers/feature-flags:
  checkout_v2: "on"
  holiday_banner: "off"
```

- [ ] Git says the banner is on. The cluster says it is off.

The syncer's own account:

```
make syncer-log
```

```
22:38:52.378050 sync 0afa5c1: done
22:38:56.400756 sync e4b21d1: started ("turn on the holiday banner")
22:38:56.400902 sync e4b21d1: rendering flags/feature-flags.yaml (remote base fetched with no timeout)
```

- [ ] The last line is a sync that started rendering and nothing after it.

## Where you are now

If you ran all three scenarios:

- [ ] Right column, red: **4 findings: work is stuck**. From the top:
      `GitNotApplied`, `QueueStalled`, `SpecNotObserved`, `LeaseNotRenewed`.
      Scroll down the page to see all four.
- [ ] Left column, green: **All 4 pods Ready, 0 restarts**.
- [ ] Terminal C has not printed a new line for any of the four worker pods
      since step 2. (If you ran the network probe in step 4, its short-lived
      pod is the one exception.)

That contrast is the demo.

## Step 8. Recover

The watcher has read-only access. It tells a person, and the person does
this:

```
make recover
```

```
==> removing the poison widget
widget.shop.example.com "holiday-sale" deleted from workers namespace
==> acking build jobs stuck in the pending list
acked: 1796078315921-0
==> reverting the config repository
main is now e770fab: revert to the last good flags
==> restarting the workers
deployment.apps/widget-operator restarted
deployment.apps/build-agent restarted
deployment.apps/config-syncer restarted
...
==> waiting for a new leader to take the lease
lease held and renewing: widget-operator-6748bd994c-72625
done
```

About 10 seconds.

- [ ] Terminal C shows three pods replaced.
- [ ] The right column returns to **No findings: work is progressing**.
- [ ] The four findings are listed under **Recently resolved**.
- [ ] The lag sparkline falls as the backlog drains.

Removing the poison input is not enough in any of the three cases. Each
worker is still blocked on it, so each is restarted as well.

## Step 9. Run it again, or clean up

To return to a clean start with fresh pods and no history:

```
make demo-reset
```

It ends with `done` in about 10 seconds. Go back to step 3.

To remove the demo and keep the cluster:

```
make demo-down
```

To remove the cluster as well:

```
make cluster-delete
```

Stop `make dashboard` in terminal B with Ctrl-C twice, and `make pods` in
terminal C with Ctrl-C.

## If a step does not match

| You see | Do |
|---|---|
| The dashboard header says it has lost contact with the watcher | Check terminal B. If `make dashboard` exited, run it again |
| A finding has not appeared 40 seconds after the fault | `make findings` prints what the watcher holds as JSON. If it is empty, run `make demo-reset` and repeat the step |
| A pod shows a restart or is not Ready before you start | `make demo-reset` |
| `make verify-oblivious` prints a `FAIL` | Read the indented lines under it; they name the object or file that leaked. A leftover probe pod or a hand-made object in `workers` is the usual cause |
| `make demo-up` stops on the Git server image | That image is built from Alpine and needs a network the first time. Rerun on a network |
| `kubectl` by hand shows nothing | Add `--context devopsworld`; the demo does not switch your context |
| You wedged the same thing twice, or in a different order | Harmless. `make recover` clears any combination |

## Variations

Three more things to try once the main walk works. Commands are in
[docs/demo-runbook.md](docs/demo-runbook.md#optional-extras-if-a-question-calls-for-one).

- **The Lease keeps renewing.** Run the operator with its watchdog off and
  only `SpecNotObserved` fires.
- **The operator releases its Lease.** Only `SpecNotObserved` fires, and the
  Lease signal disappears.
- **Revert the bad commit without restarting the syncer.** `GitNotApplied`
  clears, the syncer is still wedged, and the next commit brings the finding
  back.
