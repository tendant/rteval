# Everyday commands. `make` alone lists them.
#
# Variables (override on the command line, e.g. `make run TARGET=mock-live`):
#   TARGET     one target for run            (default mock)
#   TARGETS    targets for matrix and bench  (first one is the bench reference)
#   SCENARIOS  scenario files or directories (default scenarios/golden)
#   BENCH      benchmark file for bench       (default benchmarks/smoke.yaml)
#   PAID_BENCH, PAID_TARGETS   for bench-paid (voice-agent-latency, openai-live)
#   REPEAT     repeats for run/matrix        (default 1)
#   PAID=1     allow paid targets; loads API keys from .env
#   IN         input for `make report`       (default: the newest result)
GO ?= go
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)

TARGET    ?= mock
TARGETS   ?= mock,mock-slow
SCENARIOS ?= scenarios/golden
BENCH     ?= benchmarks/smoke.yaml
PAID_BENCH   ?= benchmarks/voice-agent-latency.yaml
PAID_TARGETS ?= openai-live
REPEAT    ?= 1
PAID      ?=

RTEVAL    = ./bin/rteval
WITH_MOCK = scripts/with-mock.sh
# Keys come from .env (git-ignored) inside the recipe's own shell only.
ENV       = set -a; [ ! -f .env ] || . ./.env; set +a;
PAIDFLAG  = $(if $(filter 1 yes true,$(PAID)),--paid,)
NEWEST    = ls -dt runs/bench-*/ runs/matrix-*.json runs/summary-*.json 2>/dev/null | head -1

.DEFAULT_GOAL := help
.PHONY: help build test test-race lint check fixtures mock golden run matrix bench bench-paid report archive sandbox clean

help: ## list the commands
	@awk 'BEGIN {FS = ":.*## "} /^[a-z-]+:.*## / {printf "  make %-12s %s\n", $$1, $$2}' $(MAKEFILE_LIST)
	@echo
	@echo "  e.g. make run SCENARIOS=scenarios/golden/barge-in-basic.yaml TARGET=mock-live REPEAT=5"
	@echo "       make bench-paid                     (GPT-Live latency benchmark, billed)"
	@echo "       make bench-paid PAID_TARGETS=openai-live,zoom-va   (GPT-Live vs Zoom)"

build: ## build bin/rteval and the mock
	$(GO) build -ldflags "-X main.version=$(VERSION)" -o bin/rteval ./cmd/rteval
	$(GO) build -o bin/rteval-testtarget ./cmd/rteval-testtarget

install: ## install rteval into $(go env GOPATH)/bin; it carries its scenarios, so it runs from anywhere
	$(GO) install -ldflags "-X main.version=$(VERSION)" ./cmd/rteval

test: ## unit and golden tests (free, offline)
	$(GO) test ./...

test-race: ## tests with the race detector, as CI runs them
	$(GO) test -race -count=1 ./...

lint: ## go vet
	$(GO) vet ./...

check: lint test-race ## lint and race tests: run before committing

fixtures: ## regenerate fixture audio
	$(MAKE) -C fixtures

mock: build ## run the mock target in the foreground on :9000
	./bin/rteval-testtarget -addr 127.0.0.1:9000

golden: build ## the free golden suite against the mock (starts it if needed)
	$(WITH_MOCK) $(RTEVAL) run scenarios/golden --target mock
	$(WITH_MOCK) $(RTEVAL) run scenarios/golden/dialog --target mock-dialog --judge mock-judge

run: build ## run SCENARIOS against TARGET (REPEAT, PAID=1)
	$(ENV) $(WITH_MOCK) $(RTEVAL) run $(SCENARIOS) --target $(TARGET) --repeat $(REPEAT) $(PAIDFLAG)

matrix: build ## run SCENARIOS against TARGETS side by side, then an HTML report
	@$(ENV) $(WITH_MOCK) $(RTEVAL) matrix $(SCENARIOS) --targets $(TARGETS) --repeat $(REPEAT) $(PAIDFLAG); rc=$$?; \
	$(RTEVAL) report "$$(ls -t runs/matrix-*.json | head -1)"; exit $$rc

bench: build ## benchmark TARGETS with BENCH (free mocks by default), then an HTML report
	@$(ENV) $(WITH_MOCK) $(RTEVAL) bench $(BENCH) --targets $(TARGETS) $(PAIDFLAG); rc=$$?; \
	$(RTEVAL) report "$$(ls -dt runs/bench-*/ | head -1)"; exit $$rc

bench-paid: build ## billed: PAID_BENCH against PAID_TARGETS, archived to results/, with a report
	@$(ENV) $(RTEVAL) bench $(PAID_BENCH) --targets $(PAID_TARGETS) --paid; rc=$$?; \
	[ $$rc -le 2 ] || exit $$rc; \
	dir="$$(ls -dt runs/bench-*/ | head -1)"; dir="$${dir%/}"; \
	scripts/save-results.sh "$$dir"; \
	$(RTEVAL) report "results/$$(date -u +%Y-%m-%d)/benchmarks/$$(basename "$$dir")"; exit $$rc

report: build ## HTML report of IN (default: the newest bench, matrix or summary in runs/)
	@in="$(IN)"; [ -n "$$in" ] || in="$$($(NEWEST))"; \
	[ -n "$$in" ] || { echo "nothing to report: run make bench or make matrix first"; exit 1; }; \
	$(RTEVAL) report "$${in%/}"

archive: ## copy real-target runs from runs/ into results/
	scripts/save-results.sh

sandbox: build ## set up sandbox/ (git-ignored) as a user's agent repo: Pipecat example bot, targets.yaml, gate workflow
	@if [ -e sandbox ]; then echo "sandbox/ exists; remove it to start over"; exit 0; fi; \
	mkdir -p sandbox && cp examples/pipecat-echo/bot.py sandbox/ && cd sandbox && \
	../bin/rteval init --agent pipecat --endpoint ws://localhost:8765 > /dev/null && \
	../bin/rteval gate --workflow --start "uv run bot.py > agent.log 2>&1 &" > /dev/null && \
	echo "sandbox/ is an agent repo: bot.py (Pipecat), targets.yaml (my-agent), .github/workflows/rteval-gate.yml" && \
	echo "  cd sandbox && uv run bot.py &" && \
	echo "  ../bin/rteval gate voice-agent-latency --target my-agent --wait 120s"

clean: ## remove bin/ and runs/
	rm -rf bin runs
