SHELL := /bin/bash
.DEFAULT_GOAL := help

# The profile also names the node and the kube context. It is deliberately
# not called "oblivious": the node name appears in every worker pod's spec.
PROFILE      ?= devopsworld
KUBE_CONTEXT ?= $(PROFILE)
GOARCH       ?= $(shell go env GOARCH)
PORT         ?= 8080

WORKERS_IMAGE := demo-workers:dev
WATCHER_IMAGE := oblivious-watcher:dev
GIT_IMAGE     := demo-git:dev
REDIS_IMAGE   := redis:7.4-alpine

K := kubectl --context $(KUBE_CONTEXT)
export KUBE_CONTEXT

.PHONY: help
help: ## Show this help
	@awk 'BEGIN {FS = ":.*## "} /^[a-zA-Z_-]+:.*## / {printf "  %-18s %s\n", $$1, $$2}' $(MAKEFILE_LIST)

##@ Setup

.PHONY: cluster
cluster: ## Start the minikube profile (leaves your current kube context alone)
	@if minikube -p $(PROFILE) status >/dev/null 2>&1; then \
		echo "minikube profile $(PROFILE) is running"; \
	else \
		before="$$(kubectl config current-context 2>/dev/null || true)"; \
		minikube start -p $(PROFILE) --keep-context --driver=docker --cpus=4 --memory=4096; rc=$$?; \
		after="$$(kubectl config current-context 2>/dev/null || true)"; \
		if [ -n "$$before" ] && [ "$$before" != "$$after" ]; then \
			echo "minikube switched the kube context to $$after; putting it back to $$before"; \
			kubectl config use-context "$$before" >/dev/null; \
		fi; \
		exit $$rc; \
	fi
# minikube v1.39 honours --keep-context when it creates a profile but not when
# it restarts a stopped one, hence the save and restore above.

.PHONY: build
build: ## Cross-compile the watcher and the workers for linux/$(GOARCH)
	cd workers && CGO_ENABLED=0 GOOS=linux GOARCH=$(GOARCH) go build -trimpath -ldflags='-s -w' -o bin/ ./cmd/...
	cd watcher && CGO_ENABLED=0 GOOS=linux GOARCH=$(GOARCH) go build -trimpath -ldflags='-s -w' -o bin/ ./cmd/...

.PHONY: test
test: ## Run unit tests in both modules
	cd watcher && go test ./...
	cd workers && go vet ./...

.PHONY: images
images: build ## Build the three images and load them into the cluster
	docker build -q -t $(WORKERS_IMAGE) workers
	docker build -q -t $(WATCHER_IMAGE) watcher
	@# The Git server image is the only one built from a base image. Its
	@# layers are cached after the first build, which needs a network.
	docker build -q -t $(GIT_IMAGE) gitserver
	minikube -p $(PROFILE) image load $(WORKERS_IMAGE) $(WATCHER_IMAGE) $(GIT_IMAGE)

.PHONY: reload
reload: images ## After a code change: rebuild the images and restart everything that runs them
	@# Restarting the Git server recreates its repository from the seed.
	$(K) rollout restart -n source deploy/git
	$(K) rollout status -n source deploy/git --timeout=60s
	$(K) rollout restart -n workers deploy/widget-operator deploy/build-agent deploy/job-producer deploy/config-syncer
	$(K) rollout restart -n oblivious-system deploy/watcher
	$(K) rollout status -n oblivious-system deploy/watcher --timeout=60s

.PHONY: preload
preload: ## Pull third-party images once and load them, so the demo needs no network
	PROFILE=$(PROFILE) REDIS_IMAGE=$(REDIS_IMAGE) hack/preload-images.sh

.PHONY: deploy-workers
deploy-workers: ## Deploy the queue, the Git server and the workers. Nothing here knows the watcher exists
	$(K) apply -f deploy/queue/namespace.yaml -f deploy/workers/namespace.yaml
	hack/gen-secrets.sh queue
	hack/gen-secrets.sh workers
	$(K) apply -k deploy/queue
	$(K) apply -k deploy/source
	$(K) rollout status -n source deploy/git --timeout=90s
	$(K) apply -k deploy/workers
	$(K) wait --for=condition=Established crd/widgets.shop.example.com --timeout=30s
	$(K) apply -f demo/widgets.yaml
	$(K) rollout status -n queue deploy/redis --timeout=90s
	$(K) rollout status -n workers deploy/widget-operator deploy/build-agent deploy/job-producer deploy/config-syncer --timeout=90s

.PHONY: deploy-watcher
deploy-watcher: ## Deploy the watcher into its own namespace, after the fact
	$(K) apply -f deploy/watcher/namespace.yaml
	hack/gen-secrets.sh watcher
	$(K) apply -k deploy/watcher
	@# Rules are read at startup, so restart to pick up any change to them.
	$(K) rollout restart -n oblivious-system deploy/watcher
	$(K) rollout status -n oblivious-system deploy/watcher --timeout=90s

.PHONY: demo-up
demo-up: cluster preload images deploy-workers deploy-watcher ## Everything, from nothing to a running demo
	@echo
	@echo "Demo is up. Next: 'make dashboard' in one terminal, 'make pods' in another."

##@ Demo

.PHONY: dashboard
dashboard: ## Port-forward the watcher dashboard to http://localhost:$(PORT) (reconnects if the watcher restarts)
	@echo "Dashboard: http://localhost:$(PORT)   (Ctrl-C twice to stop)"
	@while true; do \
		$(K) port-forward -n oblivious-system deploy/watcher $(PORT):8080 2>&1 | grep -v '^Handling connection'; \
		sleep 1; \
	done

.PHONY: pods
pods: ## Watch the worker pods: the view from inside the worker's layer
	$(K) get pods -n workers -w

.PHONY: verify-oblivious
verify-oblivious: ## Check the workers cannot see the watcher (PROBE=1 also tests the network)
	@hack/verify-oblivious.sh $(if $(PROBE),--probe-network,)

.PHONY: wedge-operator
wedge-operator: ## Scenario A: apply a widget whose reconcile never returns
	$(K) apply -f demo/poison-widget.yaml

.PHONY: wedge-agent
wedge-agent: ## Scenario B: enqueue a build whose subprocess never exits
	demo/poison-job.sh

.PHONY: wedge-syncer
wedge-syncer: ## Scenario C: merge a commit whose render step never returns
	demo/git-commit.sh holiday_banner on "turn on the holiday banner" --fault

.PHONY: ship-flag
ship-flag: ## A good commit: turn on checkout v2 and watch it reach the cluster
	demo/git-commit.sh checkout_v2 on "turn on checkout v2"

.PHONY: flags
flags: ## The flags as Git has them, next to the flags as the cluster has them
	@hack/flags.sh

.PHONY: recover
recover: ## Remove the poison inputs and restart the wedged workers
	hack/recover.sh

.PHONY: demo-reset
demo-reset: ## Return to a clean, healthy starting state (under 30 seconds)
	hack/recover.sh --reset

.PHONY: operator-log
operator-log: ## Last lines of the operator's own log: its watchdog, stepping down
	@$(K) logs -n workers deploy/widget-operator --tail=5

.PHONY: agent-log
agent-log: ## Last lines of the build agent's own log
	@$(K) logs -n workers deploy/build-agent --tail=5

.PHONY: syncer-log
syncer-log: ## Last lines of the config syncer's own log
	@$(K) logs -n workers deploy/config-syncer --tail=5

.PHONY: rehearse
rehearse: ## Run the whole demo unattended, timing every beat
	hack/rehearse.sh

.PHONY: record
record: ## Rehearse while recording the dashboard into docs/fallback/ (needs `make dashboard`)
	hack/record.sh

.PHONY: slides
slides: ## Open the slide deck (arrow keys to move, N for notes, T for dark, F for full screen)
	open slides/index.html

.PHONY: slides-pdf
slides-pdf: ## Export the slide deck to slides/an-agent-the-other-agents-cant-see.pdf
	hack/slides-pdf.sh

.PHONY: findings
findings: ## Print the watcher's current findings as JSON
	@$(K) get --raw "/api/v1/namespaces/oblivious-system/pods/$$($(K) get pod -n oblivious-system -l app.kubernetes.io/name=watcher -o jsonpath='{.items[0].metadata.name}'):8080/proxy/api/findings"

.PHONY: status
status: ## One-screen summary of both layers
	@$(K) get pods -n workers
	@echo
	@$(K) get lease -n workers
	@echo
	@$(K) get widgets -n workers
	@echo
	@$(K) get cm feature-flags -n workers -o jsonpath='feature-flags: {.data}{"\n"}'
	@echo
	@$(K) get pods -n oblivious-system

##@ Teardown

.PHONY: demo-down
demo-down: ## Remove everything the demo deployed; keep the cluster
	-$(K) delete -k deploy/watcher --ignore-not-found
	-$(K) delete -f demo/widgets.yaml -f demo/poison-widget.yaml --ignore-not-found
	-$(K) delete -k deploy/workers --ignore-not-found
	-$(K) delete -k deploy/source --ignore-not-found
	-$(K) delete -k deploy/queue --ignore-not-found

.PHONY: cluster-delete
cluster-delete: ## Delete the minikube profile. Do not run this at the venue
	minikube delete -p $(PROFILE)
