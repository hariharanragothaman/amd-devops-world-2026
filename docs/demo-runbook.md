# Demo runbook

A little over seven minutes on stage, from 8:00 to 15:15 in the talk. Everything below has
been run end to end by `hack/rehearse.sh`; the timings are measured, not
estimated.

This is the stage version: timings, lines to say and what to do when it goes
wrong. For a slower walk-through with the output to expect at each step, see
[DEMO.md](../DEMO.md). The slides are in [slides/](../slides/index.html).

## Measured timings

Unattended runs on this laptop (minikube, Docker driver, 4 CPUs, 4 GB): ten
for scenarios A and B, six of them also running scenario C. The last one ran
on a cluster rebuilt from nothing.

| Beat | Measured | What you are waiting for |
|---|---|---|
| `make demo-reset` | 7 to 14s | Fresh pods, new leader renewing |
| `make verify-oblivious` | 2 to 4s | 12 checks |
| `make verify-oblivious PROBE=1` | 8s | 13 checks, including the network probe |
| Poison widget to `LeaseNotRenewed` | 16 to 19s | 3s watchdog, then 12s of no renewal |
| Poison widget to `SpecNotObserved` | 20 to 25s | 20s with no `observedGeneration` |
| Poison job to `QueueStalled` | 11 to 13s | 10s idle in the pending list |
| Good commit to applied in the cluster | 1 to 3s | The syncer's next 2s poll |
| Poison commit to `GitNotApplied` | 16 to 18s | 15s of the cluster differing from Git |
| `make recover` to no findings | 7 to 10s | Stuck pods killed, new leader, job acked, commit reverted |
| `make demo-up` on a running cluster with empty namespaces | 11s | Everything redeployed, images already loaded |
| `make demo-up` from no cluster | 54s | Cluster created, three images built and loaded, everything deployed; base images already downloaded |

## Screen layout

```
+-----------------------------+--------------------------------------+
| make pods                   |                                      |
| (kubectl get pods -w)       |   Browser: http://localhost:8080     |
+-----------------------------+   the watcher dashboard              |
| command pane                |                                      |
| (you type here)             |                                      |
+-----------------------------+--------------------------------------+
```

- A third terminal, off screen or minimised, runs `make dashboard`. It
  reconnects by itself if the watcher restarts.
- Browser: press `T` to switch light and dark; pick whichever the projector
  shows better. Zoom until the pod names on the left are readable from the
  back. At 1600 by 900 three or four findings need one scroll; the newest
  is always on top.
- Terminal font at 20pt or more. `make pods` output is four lines.

Your default kube context is untouched. Every `make` target passes
`--context devopsworld`. If you type `kubectl` by hand, add
`--context devopsworld`. Start the cluster with `make cluster`, not a bare
`minikube start`: restarting a stopped profile switches your context even
with `--keep-context`, and `make cluster` puts it back.

## The day before (needs a network)

1. `make demo-up`. The first run downloads the minikube base image, the
   Redis image, and the Alpine base and two packages for the Git server
   image; after that nothing is pulled.
2. `hack/rehearse.sh --screenshots`, with `make dashboard` running. It must
   end in `REHEARSAL PASSED`. It also refreshes the stills in `docs/img/`.
3. `make verify-oblivious PROBE=1`. Expect 13 passed.
4. `make record`, with `make dashboard` running. It rehearses once more and
   saves the dashboard as a steppable recording under `docs/fallback/`
   (about 140 seconds, 22 MB, not committed). Open
   `docs/fallback/index.html` and check that it plays. Leave that tab open.
5. Walk the demo by hand twice with a stopwatch, speaking the lines.
6. Optionally record one of those walks with OBS or QuickTime. The recording
   from step 4 shows only the dashboard; a video also shows your terminal.
   This has not been done for you: it needs your screen.
7. Leave the cluster running if you can.

## At the venue

Nothing in the demo itself needs a network: all four images are already in
the cluster and pull policies are `Never` or `IfNotPresent`.

`make reload` and `make images` are the exception. They rebuild the Git
server image, which is built from Alpine. That works offline only while
Docker still has the layers cached, so do not change code at the venue
unless you have a network.

- **Laptop was asleep:** run `make demo-reset`, then `make status`.
- **Laptop was rebooted, or the cluster was stopped:** `make cluster`
  (about 15s), then `make demo-reset`. Tested with a network available.
  Starting a stopped profile with no network at all is **not tested**. To
  find out the day before: turn Wi-Fi off, run
  `minikube stop -p devopsworld`, then `make cluster`. Until you have, avoid
  rebooting at the venue.
- After a cluster restart every pod shows 1 restart. `make demo-reset`
  replaces them so the counts read 0 again.
- **Never** run `make cluster-delete` or `minikube delete` at the venue.

### Ten minutes before

```
make demo-reset          # prints "lease held and renewing: <pod>", then "done"
make status              # 4 worker pods 1/1, 0 restarts; both widgets OBSERVED 1; both flags "off"
make verify-oblivious    # 12 passed, 0 failed
```

Then, in separate terminals: `make dashboard` and `make pods`. Open
`http://localhost:8080`. Both verdicts should be green:
"All 4 pods Ready, 0 restarts" and "No findings: work is progressing".

## On stage

### 1. Both sides green (8:00)

Nothing to type. Point left, then right.

> Left: what the workers say about themselves, straight from the kubelet.
> Right: a second agent, in its own namespace, that none of these four pods
> know exists.

Point at the four signals on the right: the Lease renewed 0s ago, lag near
0, 2 of 2 widgets observed, 1 of 1 objects applied from Git.

### 2. The workers cannot see it (9:00)

```
make verify-oblivious
```

Twelve `PASS` lines in about 3 seconds. Read three aloud:

- "none of the 8 worker ServiceAccounts can read anything in oblivious-system"
- "the watcher has no Service: there is no name for a worker to resolve"
- "the watcher cannot exec, attach, proxy, port-forward or read logs in a
  worker pod"

### 3. Scenario A: the operator (10:30)

```
cat demo/poison-widget.yaml
make wedge-operator
```

> One widget. Reconciling it calls a dependency with no deadline.

Then be quiet for a moment and point at the left pane. It will not change.

- **16 to 19s:** the Lease signal turns red and `LeaseNotRenewed` appears.
  Read the evidence: "holder's pod: Running, Ready 1/1, 0 restarts".
- **20 to 25s:** `SpecNotObserved` appears above it.

> Two independent records say this operator stopped working. Every probe
> says it is fine.

### 4. The operator's own account (12:00) (first thing to cut)

```
make operator-log
```

Expect these three lines at the end (the watchdog line says 3s or 4s):

```
watchdog: reconcile in flight for 3s, stepping down for a clean restart
leader: widget-operator-... stopped leading
shutdown: waiting for in-flight reconciles to drain before exit
```

> It has a watchdog. The watchdog worked. It stepped down politely, and the
> polite shutdown is waiting for the one thing that will never finish.

### 5. Scenario B: the build agent (13:00)

```
make wedge-agent
```

> One build whose subprocess never exits.

Point at the lag sparkline on the right: it starts climbing at once, about
one job a second.

- **About 11 to 13s:** `QueueStalled` appears on top. Read: "consumer's pod:
  Running, Ready 1/1, 0 restarts".

Three red findings on the right. Four green rows on the left. Pause.

### 5b. Scenario C: the config syncer (not in the planned run)

Built and tested, but its 45 seconds now belong to the closing section on AI
agents. Go straight to recover. Show this only if someone asks about GitOps,
in questions or afterwards; it takes about a minute and nothing else depends
on it.

```
make wedge-syncer
```

It prints the commit: the banner flag flipped to "on", and the annotation
that makes the syncer's render step hang.

> Someone merged a pull request. Git says the holiday banner is on.

The Git signal on the right shows the new commit at once, with "0 of 1
applied, waiting". It is not red yet: a healthy syncer takes a couple of
seconds.

- **16 to 18s:** `GitNotApplied` appears on top. Read: "data.holiday_banner
  is off, Git says on", then "writer's pod: Running, Ready 1/1, 0 restarts".

> Git says one thing. The cluster says another. The pod whose job is to make
> them agree is green.

Four findings on the right. Four green rows on the left.

### 6. Recover (13:45)

```
make recover
```

> The watcher has read-only access. It tells a person. The person does this.

The left pane shows three pods replaced: the operator, the build agent and
the config syncer, whether or not you ran scenario C. Within about 10s the right side returns to "No findings", the
findings move to "Recently resolved", and the sparkline falls as the backlog
drains.

Back to slides by 15:15.

## If something goes wrong

| You see | Do | Costs |
|---|---|---|
| Dashboard header says "lost contact with the watcher" | Check the `make dashboard` terminal; rerun it if it exited | 5s |
| A finding has not appeared 40s after the fault | `make findings` in the command pane to show the JSON; if empty, go to the stills | 20s |
| Left pane shows a restart or a pod not Ready before you start | `make demo-reset`, talk through section 2 slides again while it runs | 15s |
| `make verify-oblivious` shows a `FAIL` | Read it out. It is the script doing its job. Then `make demo-reset` and carry on | 20s |
| Cluster is unreachable | Switch to the `docs/fallback/index.html` tab and say it is recorded. Space plays it in real time; `]` jumps to the next beat. If that is missing too, the stills `docs/img/01-healthy.png` to `05-recovered.png`, in order (skip `04-all-three-wedged.png` if you are not doing scenario C) | 5s |
| You wedged out of order, or twice | Harmless. `make recover` clears any combination | 0s |

The stills are regenerated by every `hack/rehearse.sh --screenshots` run and
the recording by every `make record`, so rerun both after any change to the
dashboard. The recording needs no cluster and no network: it is a local page
and a folder of images. It carries a "RECORDED" label so nobody mistakes it
for the live run.

## Optional extras, if a question calls for one

**"What if the Lease keeps renewing?"** About a minute:

```
kubectl --context devopsworld set env deploy/widget-operator -n workers WATCHDOG=off
make wedge-operator      # wait 25s: only SpecNotObserved fires
make recover
kubectl --context devopsworld set env deploy/widget-operator -n workers WATCHDOG-
```

**"What if the operator releases its Lease when it steps down?"** About a
minute. The Lease is left with no holder, the Lease signal disappears, and
`SpecNotObserved` is the only finding:

```
kubectl --context devopsworld set env deploy/widget-operator -n workers RELEASE_LEASE=on
make wedge-operator      # wait 25s: only SpecNotObserved fires
make recover
kubectl --context devopsworld set env deploy/widget-operator -n workers RELEASE_LEASE-
```

**"Would that script really catch a leak?"** About 20 seconds:

```
kubectl --context devopsworld annotate sa build-agent -n workers note=ask-the-watcher
make verify-oblivious    # FAIL, with the offending line
kubectl --context devopsworld annotate sa build-agent -n workers note-
```

**"What does a healthy sync look like?"** About 15 seconds, any time the
syncer is not wedged:

```
make ship-flag           # prints the commit: checkout_v2 "off" to "on"
make flags               # Git and the cluster agree, a couple of seconds later
```

The Git signal on the dashboard changes to the new commit and stays green.
`make recover` or `make demo-reset` puts the flag back.

**"Why not just revert the commit?"** About 45 seconds, with the syncer
wedged by scenario C:

```
kubectl --context devopsworld exec -n source deploy/git -- restore-seed "revert the banner"
make syncer-log          # still stuck on the poison commit
```

`GitNotApplied` clears within about 6s, because Git now matches what the
cluster already had. The syncer is still wedged, and the next commit
(`make ship-flag`) brings the finding back within about 20s. The finding
compares two records; it does not see the syncer. `make recover` restarts it.

**"Is the network policy real?"** `make verify-oblivious PROBE=1`. A probe
pod appears briefly in the left pane, reaches the queue, and fails to reach
the watcher.

## After a code change

```
make test      # unit tests for the detectors and the store
make reload    # rebuild the images, restart everything (the Git server image needs a network or a warm cache)
make rehearse  # or `make record` to refresh the fallback as well
```
