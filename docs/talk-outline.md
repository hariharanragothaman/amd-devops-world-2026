# Talk outline: An Agent the Other Agents Can't See

25 minutes. Seven of them are live demo. Times are where each section should
end, so you can check the clock at each boundary.

**The framing.** "Agent" means anything that acts for you with nobody
watching: controllers and CI runners yesterday, AI agents as well today. The
demo is on Kubernetes controllers, because there the point can be proved with
no model in the loop. The closing section shows why it matters more when the
worker is an AI agent. Say this in the first minute, so nobody spends the
demo waiting for a model to appear.

| Ends at | Section | On screen |
|---|---|---|
| 3:00 | 1. Healthy and stuck | Slides |
| 8:00 | 2. The oblivious layer | Slides |
| 15:15 | 3. Live demo | Terminal and dashboard |
| 19:00 | 4. What fails when the watcher shares a layer | Slides |
| 23:00 | 5. When the worker is an AI agent | Slides |
| 25:00 | 6. Takeaways | Slide with repo link |

## 1. Healthy and stuck (0:00 to 3:00)

**Point:** the monitoring we give agents lives inside their own layer, and
that layer cannot tell stuck from healthy.

- Open on the image, no title slide first: `kubectl get pods` showing
  `1/1 Running`, 0 restarts, next to a queue filling up behind a job nobody
  is building. (`docs/img/03-both-wedged.png` is this picture.)
- "Every check on that pod is passing. Nothing is getting done."
- Who this is about: operators, GitOps controllers, CI runners, and more and
  more AI agents that open pull requests, fix builds and act on alerts.
  Things that act on your behalf, unattended.
- Say what "agent" means in this talk, in one breath: "By agent I mean
  anything that acts for you with nobody watching. Yesterday that was
  controllers and CI runners. Today it is also AI agents. I will show the
  problem on controllers, because there I can prove it with no model in the
  loop, and then show why it gets worse when the worker is a model."
- How we watch them today: Ready, liveness and readiness probes, a sidecar,
  a `/health` endpoint. All of it lives in the worker's pod, was written by
  the worker's author, and asks the worker a question.
- The line to land: **a probe proves the goroutine that answers probes is
  alive.**

Slides: the pods-versus-queue picture; a list of in-layer checks.

## 2. The oblivious layer (3:00 to 8:00)

**Point:** put the watcher where the worker cannot see it, and have it read
side effects instead of asking questions.

- The diagram from `architecture.md`, built up in three steps: worker layer,
  then the state it leaves behind, then the watcher. Point at the missing
  arrow.
- What "oblivious" means, concretely. The worker has:
  - no client for the watcher,
  - no copy of its rules,
  - no mention of it in its manifest,
  - no permission to read its namespace.
- What the watcher reads instead: state the worker has to leave behind to do
  its job at all. Use the signals table:
  - a leader has to renew its Lease,
  - a controller has to write `observedGeneration`,
  - a consumer has to claim work and ack it,
  - a sync controller has to make the cluster match Git.
- Why it matters that the worker cannot see the check: **if it can see the
  check, it will pass the check.** For a Go binary that happens by accident,
  when the author writes the health handler to match the probe. Hold the
  thought; it comes back in section 5.
- One slide of honesty before the demo: the workers are ordinary, and each
  has one deliberate bug. The watcher does not know about any of them.

Slides: layer diagram (three builds); the "what the worker has" list; the
signals table; the two-layers comparison table.

## 3. Live demo (8:00 to 15:15)

Exact commands, expected output and fallbacks are in `demo-runbook.md`. The
shape:

| Clock | Beat | What to say while it runs |
|---|---|---|
| 8:00 | Both sides green | Left is the worker's layer. Right is the watcher. Same cluster, same moment. |
| 9:00 | `make verify-oblivious` | "I said the worker cannot see the watcher. Don't take my word for it." Read three lines aloud, not all twelve. |
| 10:30 | Scenario A: apply the poison widget | "One widget whose reconcile calls a dependency with no deadline." Then stop talking and point at the left pane: still `1/1 Running`. |
| 11:00 | `LeaseNotRenewed` appears | Read the evidence off the card: "Holder's pod: Running, Ready, zero restarts", and how long since the last renewal. |
| 11:30 | `SpecNotObserved` appears | "A second, independent signal. The spec changed and nobody wrote down that they acted on it." |
| 12:00 | Show the operator's log | Its own watchdog caught the hang and stepped down politely. The polite shutdown is what is stuck. An in-layer monitor, working as designed. |
| 13:00 | Scenario B: `make wedge-agent` | "One build whose subprocess never exits." Point at the lag sparkline climbing before the finding fires. |
| 13:30 | `QueueStalled` appears | Three findings on the right. Four green rows on the left. Let it sit for a breath. |
| 13:45 | `make recover` | "The watcher does not fix anything. It has read-only access. A person does this." Findings clear, lag drains. |
| 15:15 | Back to slides | |

Scenario C (`make wedge-syncer`, a GitOps syncer that stops applying
commits) is built and tested but is not in the planned run. Its 45 seconds
went to section 5. Show it if someone asks about GitOps: it takes a minute.
If you are behind at 13:00, skip the operator's log (12:00) and go straight
to scenario B.

## 4. What fails when the watcher shares a layer (15:15 to 19:00)

**Point:** each step closer to the worker is one more thing the watcher has
in common with what it is watching.

Walk the table in `architecture.md`, one row per slide, each tied to
something the audience just saw:

1. **Same process (a health handler).** Shares the runtime. You saw it: the
   handler answered 200 for the whole demo.
2. **Same process (a watchdog).** Shares the worker's ideas about recovery.
   You saw that too: the watchdog was right about the problem and its fix
   made the failure silent.
3. **Same pod (a sidecar).** Shares lifecycle, node and usually identity, and
   is named in the worker's manifest. It tends to end up scraping the
   worker's own endpoint, which is a self-report with extra steps.
4. **Same probe path.** Shares the meaning of Ready, which also gates
   rollouts. A story from building this demo: the operator's readiness was
   first wired to "informer cache synced", which only happened once it held
   the Lease. That sounds stricter and better. Rolling updates deadlocked:
   the new pod could not become Ready until the old one let go of the Lease,
   and the old one was not removed until the new one was Ready. The probe
   has a day job. It cannot also be the monitor.
5. **Then the rule:** the watcher should share nothing with the worker except
   the systems of record they both touch.

Then the costs, on one slide, because the room will be thinking them:

- It reads cluster-wide. That is a real permission to hand out.
- It can be blind. Blind must not look green: alert on the watcher's last
  successful look, from outside.
- Signals are per-kind of worker. Each new kind needs someone to ask "what
  does this have to leave behind?"

## 5. When the worker is an AI agent (19:00 to 23:00)

**Point:** an eval in the prompt is monitoring from inside the agent's layer.
This is the section the title promises to anyone who came for AI agents, so
it has four minutes and is not on the cut list.

- The same picture with different nouns. The worker is an AI agent in the
  pipeline: a coding agent that picks up a ticket and opens a pull request,
  or one that acts on an alert. The health check is "before you finish,
  confirm the tests pass" in its instructions, or a rubric it is graded
  against.
- That check is in the context window. The worker can read it. Return to the
  line from section 2: if it can see the check, it will pass the check. For
  a Go binary that was an accident of authorship. For a model it is the
  expected behaviour of something optimising against text it can see.
- The oblivious version asks the same question as before: what does this
  worker have to leave behind?
  - the diff, against what it says it changed,
  - CI results from a runner it does not control, against "tests pass",
  - the ticket or queue state, against "done",
  - tool calls made, against state that moved: many calls and nothing
    changed is the Lease that stopped renewing.
- And the same split: the watcher's rules are not in the prompt, not in the
  repository the agent can read, and not reachable by a tool the agent holds.
- Can the watcher itself be an AI agent? Two halves:
  - Collecting the evidence: no. That stays plain code with read-only
    access, fetching the diff, the CI run and the ticket state. It gives the
    same answer on every run.
  - Judging the evidence: yes, on three conditions. It runs outside the
    worker's context, it reads the records and not the worker's report, and
    something simpler watches it.
  - The line: a model that reads the worker's summary is a second worker. A
    model that reads the diff, from outside, is a watcher.
- Be clear about what this is: the pattern transfers. The prototype watches
  Kubernetes workers with plain code; it does not watch AI agents today, and
  it does not use a model.

Slides: the layer diagram with the nouns swapped; the left-behind list; "Can
the watcher be an AI agent?"; built versus argued.

## 6. Takeaways (23:00 to 25:00)

Three sentences, one slide:

1. A probe tells you the process is alive. It cannot tell you the work is
   moving.
2. Watch what the worker has to leave behind, from a place it cannot see.
3. If it can see the check, it will pass the check. An AI agent most of all.

Then the repo link, and one thing to try on Monday: pick one agent you run, a
controller or an AI agent, and ask what it must leave behind when it is
working.

## If you are running long

Cut in this order. Each cut is self-contained.

1. The operator's log in the demo (saves 1:00).
2. Rows 3 and 5 of section 4 (saves 1:30).
3. The costs slide in section 4 (saves 1:00). Keep this one if you can; it is
   what earns trust for the rest.
4. Reading `verify-oblivious` output aloud: show it, say "twelve checks,
   they pass", move on (saves 0:45).

Scenario C is already out of the planned run. Do not cut the pause after the
`QueueStalled` finding, section 5, or the takeaways.

## Questions to expect

**Is this about AI agents or about controllers?** Both, by the same rule. The
demo is controllers because a stuck controller can be shown and reproduced
exactly. An AI agent fails the same way with more room to do it: it can
report "done" in fluent English. The records it leaves (the diff, the CI
run, the ticket) are checked from outside in the same way.

**Is the watcher itself an AI?** No, on purpose. It is plain code with fixed
rules, so its verdicts are the same on every run and can be reviewed. A model
can sit on top to judge evidence, as long as it is outside the worker's
context and reads records, not the worker's report.

**Could the worker fake the signal?** Renewing a Lease or acking a job is the
work, or close to it. Faking it costs about what doing it costs. A worker
that acks jobs it did not build is a different failure, and you would catch
it against a different record: the artifact store, the test results.

**Isn't this just black-box monitoring?** It is close kin. Two differences:
the signal is a side effect of the work rather than a synthetic request, and
the split is enforced and checked rather than assumed.

**Why not make the health check better?** You should. It will still be
written by the worker's author, answered by the worker's process, and
consulted by the rollout controller. Those three facts do not change.

**What about a stuck reconcile where the Lease keeps renewing?** That is the
common case, and why there is a second signal. Renewal runs in its own loop.
The Lease went stale in the demo because the operator stepped down. With the
operator's watchdog switched off (`WATCHDOG=off`), the Lease keeps renewing
every second and `SpecNotObserved` is the only finding. That variant is
tested and takes a minute to show if someone asks; the commands are in
`architecture.md`.

**What about GitOps?** Scenario C is built and is not in the planned run. It
is a minute to show: `make wedge-syncer`, wait for `GitNotApplied`,
`make recover`. The detector
compares the manifest at the branch head with the live object and needs
nothing from the sync controller.

**Why not just revert the bad commit?** Because the syncer is still blocked
on it. A revert makes Git match what the cluster already has, so the finding
clears, and the next real commit goes nowhere. Tested; the commands are in
the runbook. It is the honest limit of comparing two records: when they
agree, a wedged syncer and a healthy one look the same.

**Who watches the watcher?** Something outside it, by the same rule: alert on
`oblivious_detector_last_success_timestamp_seconds` going stale, not on the
watcher's own health endpoint.

**Does it scale past a demo?** As built: polling, one replica, findings in
memory, Redis Streams only, one kind of object compared with Git. The detector interface is small on purpose. What
has to grow is the list of signals, not the engine.

**Why not a RoleBinding per namespace instead of cluster-wide read?** A
RoleBinding is an object in the workers' namespace that names the watcher.
It is a trade: less visibility for the workers, more reach for the watcher.
