# Gregale FaaS — build & ops entrypoints (spec §Commands).
# Go 1.26 with the patched 1.26.12 toolchain, pinned in go.mod and CI. One binary per cmd/ dir.

GO      ?= go
GOOS    ?= $(shell $(GO) env GOOS)
GOARCH  ?= $(shell $(GO) env GOARCH)
export GOOS GOARCH
TLS_CUTOVER_MODE ?= dry-run
PKGS    := ./...
COVERAGE_DIR := coverage
DAEMONS := apid profiled bridged gatewayd-public gatewayd-internal realtimed s3-gatewayd livequeryd mcp-bridged maild mail-report mail-metrics mail-feedback mailctl schedd vmmd pgproxyd dbbackupd vmmd-jail-helper vmmd-guestdisk vmmd-raw-bridge vmmd-tcp-bridge vmmd-udp-bridge vmmd-stream-bridge builderd imaged meterd githubd outboundd agentd agentproxyd forwardd edgednsd signd secretd neond hostage-gen
GOVULNCHECK_VERSION ?= 1.7.0
# gregale is the customer-facing CLI; gregalectl is the
# operator-only companion CLI (issue #911 / ADR-110 PR-6.5).
# Both are built into ./bin by `make build`.
CLIS := gregale gregalectl
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
# An uncommitted checkout cannot claim a revision's qualification. Release
# builders using a verified source archive can supply SOURCE_REVISION explicitly.
SOURCE_REVISION ?= $(shell if test -z "$$(git status --porcelain 2>/dev/null)"; then git rev-parse HEAD 2>/dev/null || echo unknown; else echo unknown; fi)
LDFLAGS := -X github.com/onebox-faas/faas/pkg/wire.Version=$(VERSION) -X github.com/onebox-faas/faas/pkg/wire.GitSHA=$(SOURCE_REVISION)
# Release artifacts must not contain host-specific source paths or automatic
# VCS metadata. The release workflow supplies VERSION from the tag commit;
# these flags make the bytes independent of the runner checkout path and
# whether the checkout has a .git directory.
GO_BUILD_FLAGS := -trimpath -buildvcs=false
# Build tags of every daemon build. grpcnotrace drops gRPC's
# golang.org/x/net/trace, whose html/template pages make the linker keep every
# exported method of every type a daemon converts to an interface (all ~6,000
# store methods), so a query change rewrote every daemon's code. No daemon
# serves the pages or sets grpc.EnableTracing
# (docs/adr/20261020160744-daemon-blast-radius.md). Comma-separated.
DAEMON_TAGS := metal,grpcnotrace
# Build tags of the release's guest-init (PID 1 of every microVM). Every
# runtime base embeds it and ADR-510 refuses a snapshot whose base changed, so
# its code should change only when it must. guest/init links gRPC, whose trace
# package keeps every exported method of every type it converts to an
# interface (all of pkg/api's), so a change to the body of any of their methods
# changed PID 1. Comma-separated; scripts/ci/daemon_deps.json forbids the
# template packages (docs/adr/20261105150000-guest-init-reuse-keeps-bases-and-snapshots.md).
GUEST_TAGS := grpcnotrace
# Keep the build target's cgo setting separate from the test environment.
# `make test` needs the host default for race-enabled tests, while release
# binaries are always static.
BUILD_CGO_ENABLED ?= 0
# Test compiles skip DWARF: GO_TEST_LDFLAGS strips it at link anyway, and
# generating it costs about a quarter of a large package's compiler memory
# (pkg/state's internal test unit: 5.2 -> 3.8 GB RSS). The largest test units
# also compile with one backend worker, CI's flags (-c=1): 3.8 -> 3.4 GB for
# pkg/state, and a local `-race` apidserver build from ~13.5 to ~7.5 GB
# together with the soft heap limit (ADR-982). GO_TEST applies both; a
# GOMEMLIMIT already in the environment wins. Packages that never approach
# the limit are unaffected.
#
# GO_DEV_GOFLAGS is the one flag set of every local compile: GO_TEST,
# test-changed, lint and lint-changed pass it as GOFLAGS, and `make go-env`
# makes it the machine default for a bare go build/vet/test, gopls and
# golangci-lint. The Go build cache keys every package on its exact flags, its
# toolchain and, without -trimpath, its absolute directory, so each difference
# stores a full second copy of the dependency graph. On a machine where many
# checkouts share one GOCACHE, -trimpath lets checkouts of the same commit
# share their packages, and one flag set keeps tests and lint from compiling
# everything twice. Locate source files relative to the package directory
# (go test's working directory) or with e2etest.CallerDir: under -trimpath
# runtime.Caller names a file by its import path (`make trimpath-check`).
TEST_HEAVY_PKGS ?= pkg/apid/apidserver pkg/apid/apidserver_test pkg/state pkg/state_test pkg/sched cmd/gregale
GO_DEV_GOFLAGS ?= -trimpath -gcflags=all=-dwarf=false $(foreach p,$(TEST_HEAVY_PKGS),"-gcflags=github.com/onebox-faas/faas/$(p)=-c=1 -dwarf=false")
GO_DEV_ENV = GOFLAGS='$(GO_DEV_GOFLAGS)'
GO_TEST_MEMLIMIT ?= $(if $(GOMEMLIMIT),$(GOMEMLIMIT),6GiB)
# Test binaries link without DWARF: measured ~75% less link CPU and 15-18%
# smaller binaries for apidserver and sched. Set GO_TEST_LDFLAGS= to debug a
# test binary with delve.
GO_TEST_LDFLAGS ?= -ldflags=-w
GO_TEST = $(GO_DEV_ENV) GOMEMLIMIT=$(GO_TEST_MEMLIMIT) $(GO) test $(GO_TEST_LDFLAGS)
BINDIR  := bin
# Always use the repository's Ansible configuration.  Ansible only discovers
# ansible.cfg from the current directory (or its parents); the playbook lives
# under deploy/ansible, so relying on discovery makes `make bootstrap-*` run
# with different roles_path, forks, and host-key settings depending on where
# the operator invokes make.
ANSIBLE_CONFIG ?= $(CURDIR)/deploy/ansible/ansible.cfg
ANSIBLE_INVENTORY ?= deploy/ansible/inventory/hosts.ini
# ANSIBLE_VARS_FILE: operator variables kept outside the repository (what CD
# passes as --ansible-vars-file from CP_ANSIBLE_VARS_B64), e.g. for a control
# plane rebuilt from backups (docs/runbooks/ControlPlaneStateBackup.md).
ANSIBLE_VARS_FILE ?=
ANSIBLE_PLAYBOOK = ANSIBLE_CONFIG="$(ANSIBLE_CONFIG)" ansible-playbook $(if $(ANSIBLE_VARS_FILE),-e @$(ANSIBLE_VARS_FILE))

.DEFAULT_GOAL := help

.PHONY: test-customer-platform
.PHONY: test-commit
.PHONY: test-data-repair
test-data-repair: ## Run strict internal repair PostgreSQL, SDK and isolated operator-CLI acceptance
	@GO="$(GO)" bash scripts/test-data-repair.sh

test-commit: ## Run strict PostgreSQL and Linux process acceptance for Gregale Commit
	@GO="$(GO)" sh scripts/test-commit.sh

.PHONY: test-commit-load
test-commit-load: ## Run isolated sustained Commit relay and reconciliation recovery qualification
	@GO="$(GO)" sh scripts/test-commit-load.sh

.PHONY: test-commit-consumer-load
test-commit-consumer-load: ## Run sustained Commit producer-to-consumer recovery acceptance
	@GO="$(GO)" sh scripts/test-commit-consumer-load.sh

.PHONY: test-commit-native
test-commit-native: ## Run native x86 KVM Commit snapshot and cold-boot completion gates
	@GO="$(GO)" sh scripts/test-commit-native.sh

.PHONY: test-managed-operation-native
test-managed-operation-native: ## Run native Firecracker managed workflow recovery and effect delivery acceptance
	@GO="$(GO)" sh scripts/test-managed-operation-native.sh

.PHONY: test-managed-postgres-native
test-managed-postgres-native: ## Run strict deployed PostgreSQL SQL, rotation and snapshot acceptance
	@GO="$(GO)" sh scripts/test-managed-postgres-native.sh

.PHONY: test-database-metal
test-database-metal: ## Native managed PostgreSQL on real database VMs, failing on any skip (ADR-1027; SUITES= picks some)
	@GO="$(GO)" bash scripts/test-database-metal.sh $(SUITES)

.PHONY: test-object-storage-native
test-object-storage-native: ## Run strict shipped storage starter rotation, snapshot and cold-boot acceptance
	@GO="$(GO)" sh scripts/test-object-storage-native.sh

.PHONY: test-queue-bindings-native
test-queue-bindings-native: ## Run strict shipped queue worker completion, recovery and release acceptance
	@GO="$(GO)" sh scripts/test-queue-bindings-native.sh

.PHONY: test-managed-service-native
test-managed-service-native: ## Run isolated reviewed managed HTTPS guest and CLI acceptance
	@GO="$(GO)" sh scripts/test-managed-service-native.sh

test-customer-platform: ## Run the two-customer starter acceptance with disposable PostgreSQL databases (no KVM)
	@GO="$(GO)" sh scripts/test-customer-platform.sh

.PHONY: test-container-contract
test-container-contract: ## Portable OCI, container preflight, TCP/TLS lifecycle and deployment routing contracts (no KVM)
	@python3 scripts/ci/container-contract-check_test.py
	@GO="$(GO)" python3 scripts/ci/container-contract-check.py

.PHONY: test-container-guest-contract
test-container-guest-contract: ## Linux root acceptance for OCI identity and atomic cgroup launch (explicit delegated cgroup parent required)
	@GO="$(GO)" bash scripts/ci/container-guest-contract.sh

.PHONY: bench-platform-tenant-coverage
bench-platform-tenant-coverage: ## Measure 90-day, two-app statement coverage reads/writes on disposable PostgreSQL
	@test -n "$$DATABASE_URL" || (echo "DATABASE_URL not set — set it to a disposable PostgreSQL database"; exit 1)
	@GO="$(GO)" sh scripts/bench-platform-tenant-coverage.sh

.PHONY: bench-event-substrate
bench-event-substrate: ## Measure event publish, fanout, drain and webhook delivery on disposable PostgreSQL (V12); FAAS_EVENT_SUBSTRATE_BENCH_DIR writes JSON
	@test -n "$$DATABASE_URL" || (echo "DATABASE_URL not set — set it to a disposable PostgreSQL database"; exit 1)
	@GO="$(GO)" sh scripts/bench-event-substrate.sh

.PHONY: drill-event-failover
drill-event-failover: ## Event failover drill on a disposable primary + streaming standby (ADR-20261029093000); PG_BIN, FAAS_EVENT_DRILL_DIR writes JSON
	@GO="$(GO)" sh scripts/drill-event-failover.sh

.PHONY: help
help: ## List targets
	@grep -hE '^[a-zA-Z_-]+:.*?## ' $(MAKEFILE_LIST) | \
	  awk 'BEGIN{FS=":.*?## "}{printf "  \033[36m%-14s\033[0m %s\n", $$1, $$2}'

.PHONY: build
.PHONY: ci-runner-build test-ci-runtime test-ci-scheduler test-ci-storage test-ci-service test-ci-acceptance native-ci-acceptance
ci-runner-build: ## Build the internal guest-only CI runner; no image publication or dispatch
	@mkdir -p $(BINDIR)
	GOOS=linux GOARCH=amd64 CGO_ENABLED=0 $(GO) build $(GO_BUILD_FLAGS) -ldflags '-s -w' -o $(BINDIR)/gregale-ci-runner ./cmd/ci-runner

test-ci-runtime: ## CI runner/transport contract tests with fake compute; requires isolated test PostgreSQL
	FAAS_PGTEST_TEMPLATE_DATABASE=1 $(GO) test -race -count=1 ./guest/cirunner ./pkg/apid/ciruntime ./pkg/ci/... -run 'Test(Archive|Guest|RunnerCannot|CIRunner|CIJobs(Runtime|Scheduler|Stopped))'

test-ci-scheduler: ## Disabled CI scheduler integration with real PostgreSQL and simulated VM receipts
	FAAS_PGTEST_TEMPLATE_DATABASE=1 $(GO) test -race -count=1 ./pkg/sched -run '^TestCIJob'

test-ci-storage: ## Scoped CI storage, retention, conditional GCS protocol and HTTPS boundary tests
	FAAS_PGTEST_TEMPLATE_DATABASE=1 $(GO) test -race -count=1 ./pkg/ci/... ./pkg/apid/ciruntime -run '^TestCI(Storage|RuntimeHTTPS)'

test-ci-service: ## Bounded CI dispatcher, execution API and operator CLI checks with synthetic compute
	FAAS_PGTEST_TEMPLATE_DATABASE=1 $(GO) test -race -count=1 ./pkg/ci/... ./pkg/apid/ciapi ./pkg/githubd ./cmd/gregalectl -run '^TestCI(Health|Archive|Automation|Check|Dispatch|Execution|Profile|SourceRPC|Artifact)'

test-ci-acceptance: ## Portable native CI gate ownership, evidence and configuration checks; no VM execution
	$(GO) test -race -count=1 ./tests/ci/acceptance ./pkg/e2etest -run 'TestCI(Acceptance|NativeHarness)'

native-ci-acceptance: ## Explicit dedicated KVM/GCS CI qualification; never enables fleet flags
	bash scripts/ci/run-native-ci-acceptance.sh

build: guest-runners ## Build every daemon + CLIs + guest init + function runners into ./bin
	@mkdir -p $(BINDIR)
	@for d in $(DAEMONS); do \
	  echo "building $$d"; \
	  CGO_ENABLED=$(BUILD_CGO_ENABLED) $(GO) build $(GO_BUILD_FLAGS) -tags $(DAEMON_TAGS) -ldflags '$(LDFLAGS) -s -w' -o $(BINDIR)/$$d ./cmd/$$d || exit 1; \
	done
	@for c in $(CLIS); do \
	  echo "building $$c (CLI)"; \
	  CGO_ENABLED=$(BUILD_CGO_ENABLED) $(GO) build $(GO_BUILD_FLAGS) -ldflags '$(LDFLAGS) -s -w' -o $(BINDIR)/$$c ./cmd/$$c || exit 1; \
	done
	@echo "building init (guest PID 1)"
	@GOOS=linux GOARCH=amd64 CGO_ENABLED=$(BUILD_CGO_ENABLED) $(GO) build $(GO_BUILD_FLAGS) -tags $(GUEST_TAGS) -o $(BINDIR)/init ./guest/init
	@install -m 0755 scripts/schedd-brokerq-apply $(BINDIR)/schedd-brokerq-apply

# Function-runner shims live in the guest at /usr/local/bin/faas-runner and
# must be built for the guest architecture (linux/amd64, CGO off). Each
# shim is tiny (<1 MB); imaged stitches the matching one into the per-app
# ext4 when the deploy's runtime matches (cmd/imaged wires
# FAAS_FUNCTION_RUNNER_<RUNTIME_UPPER> — NODE22 / PYTHON312 / GO124 /
# GO124_ALPINE / NODE24 / PYTHON313 — to the resulting paths). Build matrix
# matches guest/init.
GUEST_RUNNERS := node22 python312 go124 go124-alpine node24 python313
.PHONY: guest-runners
guest-runners: ## Build function-runner shims into ./bin/runners/<runtime>/faas-runner
	@mkdir -p $(BINDIR)/runners
	@for rt in $(GUEST_RUNNERS); do \
	  mkdir -p $(BINDIR)/runners/$$rt; \
	  source_rt=$$rt; \
	  if [ "$$rt" = go124-alpine ]; then source_rt=go124; fi; \
	  GOOS=linux GOARCH=amd64 CGO_ENABLED=$(BUILD_CGO_ENABLED) \
	    $(GO) build $(GO_BUILD_FLAGS) -o $(BINDIR)/runners/$$rt/faas-runner \
	      ./guest/runners/$$source_rt || exit 1; \
	done

# Release CI needs the same bytes as `make build`, but invoking `go build`
# separately for every command makes the Go tool repeatedly load the same
# package graph. Build each compatible command group in one invocation so Go
# can schedule and reuse the shared graph itself. Keep the regular build target
# unchanged for readable local output and narrow single-command failures.
.PHONY: build-release-batch
build-release-batch: ## Build the complete static release binary set in batched Go invocations
	@mkdir -p $(BINDIR) $(BINDIR)/runners
	@echo "building release daemons (batched)"
	@CGO_ENABLED=$(BUILD_CGO_ENABLED) $(GO) build $(GO_BUILD_FLAGS) -tags $(DAEMON_TAGS) \
	  -ldflags '$(LDFLAGS) -s -w' -o $(BINDIR)/ $(addprefix ./cmd/,$(DAEMONS))
	@echo "building release CLIs (batched)"
	@CGO_ENABLED=$(BUILD_CGO_ENABLED) $(GO) build $(GO_BUILD_FLAGS) \
	  -ldflags '$(LDFLAGS) -s -w' -o $(BINDIR)/ $(addprefix ./cmd/,$(CLIS))
	@echo "building init (guest PID 1)"
	@GOOS=linux GOARCH=amd64 CGO_ENABLED=$(BUILD_CGO_ENABLED) $(GO) build \
	  $(GO_BUILD_FLAGS) -tags $(GUEST_TAGS) -o $(BINDIR)/init ./guest/init
	@echo "building function runners (batched)"
	@runner_out=$$(mktemp -d); \
	  trap 'rm -rf "$$runner_out"' EXIT; \
	  GOOS=linux GOARCH=amd64 CGO_ENABLED=$(BUILD_CGO_ENABLED) $(GO) build \
	    $(GO_BUILD_FLAGS) -o "$$runner_out/" \
	    $(addprefix ./guest/runners/,$(filter-out go124-alpine,$(GUEST_RUNNERS))); \
	  for rt in $(GUEST_RUNNERS); do \
	    mkdir -p $(BINDIR)/runners/$$rt; \
	    source_rt=$$rt; \
	    if [ "$$rt" = go124-alpine ]; then source_rt=go124; fi; \
	    install -m 0755 "$$runner_out/$$source_rt" \
	      $(BINDIR)/runners/$$rt/faas-runner; \
	  done
	@install -m 0755 scripts/schedd-brokerq-apply $(BINDIR)/schedd-brokerq-apply

# Per-unit releases (docs/adr/1650-per-unit-control-plane-releases.md)
# build one binary with build-release-batch's flags. VERSION is the unit
# version (unit-<commit that last changed the binary's inputs>), so the bytes
# depend only on the source the binary was built from.
.PHONY: build-release-unit
build-release-unit: ## Build one release binary: UNIT=<cmd> VERSION=unit-<commit> [BINDIR=dir]
	@case " $(DAEMONS) $(CLIS) " in *" $(UNIT) "*) ;; *) echo "UNIT=$(UNIT) is not a release binary"; exit 2;; esac
	@case "$(VERSION)" in unit-*) ;; *) echo "VERSION=$(VERSION) must be unit-<commit>"; exit 2;; esac
	@mkdir -p $(BINDIR)
	@CGO_ENABLED=$(BUILD_CGO_ENABLED) $(GO) build $(GO_BUILD_FLAGS) $(if $(filter $(UNIT),$(DAEMONS)),-tags $(DAEMON_TAGS)) \
	  -ldflags '$(LDFLAGS) -s -w -buildid=' -o $(BINDIR)/$(UNIT) ./cmd/$(UNIT)

# Issue #295: images.yml attests an SPDX SBOM for every platform image,
# release.yml one for the CLI archives, and the release ships release.sbom.json
# for the daemon bundle (docs/supply-chain.md). `make sbom`
# writes the same inventory locally as CycloneDX: the binaries in $(BINDIR),
# plus any image references in SBOM_IMAGES (linux/amd64).
SYFT ?= syft
SBOM_DIR ?= sbom
SBOM_IMAGES ?=
.PHONY: sbom
sbom: ## CycloneDX SBOMs for $(BINDIR) and SBOM_IMAGES="ref ..." into $(SBOM_DIR)/ (needs syft; CI pins 1.49.0)
	@command -v $(SYFT) >/dev/null 2>&1 || { echo "sbom: $(SYFT) not found; install Syft 1.49.0, the version scripts/ci/install-syft.sh pins for CI"; exit 2; }
	@test -d $(BINDIR) || { echo "sbom: $(BINDIR) is missing; run make build first"; exit 2; }
	@mkdir -p $(SBOM_DIR)
	$(SYFT) scan dir:$(BINDIR) -q -o cyclonedx-json=$(SBOM_DIR)/binaries.cdx.json
	@for ref in $(SBOM_IMAGES); do \
	  name=$$(printf '%s' "$$ref" | sed 's|.*/||; s|[@:].*||'); \
	  echo "$(SYFT) scan registry:$$ref -> $(SBOM_DIR)/$$name.cdx.json"; \
	  $(SYFT) scan "registry:$$ref" --platform linux/amd64 -q -o "cyclonedx-json=$(SBOM_DIR)/$$name.cdx.json" || exit 1; \
	done

# M1 gRPC codegen (ADR-013). Generated *.pb.go is COMMITTED — do not run
# `make proto` to produce output; CI uses `proto-check` to verify drift only.
PROTO_ROOT := api/proto
GOBIN     ?= $(shell go env GOPATH)/bin
PROTOC     ?= protoc
PROTOC_GO  ?= $(GOBIN)/protoc-gen-go
PROTOC_GRPC ?= $(GOBIN)/protoc-gen-go-grpc
PROTOS     := $(shell find $(PROTO_ROOT) -name '*.proto' 2>/dev/null)

.PHONY: proto
proto: ## (re)generate *.pb.go from .proto (local toolchain: protoc-gen-go, protoc-gen-go-grpc in $GOBIN)
	@command -v protoc >/dev/null 2>&1 || (echo "protoc not on PATH; install with 'brew install protobuf'"; exit 1)
	@test -x "$(PROTOC_GO)" || (echo "protoc-gen-go not in $$GOBIN; install with 'go install google.golang.org/protobuf/cmd/protoc-gen-go@latest'"; exit 1)
	@test -x "$(PROTOC_GRPC)" || (echo "protoc-gen-go-grpc not in $$GOBIN; install with 'go install google.golang.org/grpc/cmd/protoc-gen-go-grpc@latest'"; exit 1)
	@for p in $(PROTOS); do \
	  echo "protoc $$p"; \
	  PATH="$(GOBIN):$$PATH" $(PROTOC) --proto_path=$(PROTO_ROOT) --go_out=$(PROTO_ROOT) --go_opt=paths=source_relative \
	    --go-grpc_out=$(PROTO_ROOT) --go-grpc_opt=paths=source_relative \
	    $$p || exit 1; \
	done

.PHONY: proto-check
proto-check: ## Verify checked-in *.pb.go matches what protoc would emit (ignoring toolchain version comments)
	@$(MAKE) proto-normalize > /tmp/faas-proto-check.out 2>&1 || (cat /tmp/faas-proto-check.out; exit 1)
	@$(MAKE) proto-versions-check
	@git diff --exit-code -- $(PROTO_ROOT) || (echo "generated *.pb.go is out of sync with .proto; run 'make proto' and commit the diff"; exit 1)
	@echo "proto-check: OK"

# proto-versions-check asserts the no-versions invariant post-regen:
# after `proto-normalize` strips the inner version lines, the
# `// versions:` block in every *.pb.go must be empty (only the header
# line itself, immediately followed by `// source: ...`). Pinned by
# PR #652 review finding M8; without this check a developer who
# re-runs `make proto` directly (skipping normalize) would commit
# `protoc-gen-go vX.Y.Z` lines that change with every toolchain bump
# and trip CI on the next PR. The check is a static assertion on
# checked-in files only — does NOT touch the toolchain — so it
# runs anywhere make(1) does.
.PHONY: proto-versions-check
proto-versions-check: ## Static gate: no protoc/protoc-gen-go version lines in any *.pb.go (PR #652 M8)
	@set -e; \
	  sentinel=$$(mktemp -u); \
	  trap 'rm -f "$$sentinel"' EXIT; \
	  find $(PROTO_ROOT) -name '*_grpc.pb.go' -o -name '*.pb.go' | while read f; do \
	    if grep -EH '^//[[:space:]]+(protoc-gen-go|protoc)[[:space:]]+v[0-9]' "$$f" >/dev/null; then \
	      echo "proto-versions-check: $$f contains a toolchain version line; run 'make proto-normalize' and commit the result" >&2; \
	      touch "$$sentinel"; \
	    fi; \
	  done; \
	  if [ -e "$$sentinel" ]; then exit 1; fi; \
	  echo "proto-versions-check: OK"

# proto runs codegen then strips the toolchain-version comments
# (// 	protoc-gen-go v..., // 	protoc v...) from every *.pb.go before
# exiting. The wire bytes protoc produces are unaffected; we just don't
# want a patched protoc version to fail CI.
.PHONY: proto-normalize
proto-normalize: proto
	@find $(PROTO_ROOT) -name '*_grpc.pb.go' -o -name '*.pb.go' | while read f; do \
	  sed -i.bak -E \
	    -e '/^\/\/.*protoc(-gen-go(-grpc)?)?[ \t]+v[0-9]+\.[0-9]+\.[0-9]+( \([^)]+\))?[[:space:]]*$$/d' \
	    "$$f" && rm -f "$$f.bak"; \
	done

# DEPLOY-2 (issue #649 / ADR-078): pkg/daemonunit + pkg/daemonunitspec
# generate the systemd unit files for the production daemons +
# faas-cp.slice + deploy/etc/daemons.json. The CI gate runs
# `make generate-check` on every PR; modifications to
# pkg/daemonunitspec/<daemon>.go require running `make generate`
# locally and committing the regenerated trees.
.PHONY: generate
generate: ## (re)generate systemd unit files + daemons.json from pkg/daemonunitspec (ADR-078)
	$(GO) run ./cmd/deployctl/ generate

.PHONY: generate-check
generate-check: ## CI gate: assert generated == committed for every deploy tree (legacy + 8 ansible roles) + daemons.json
	$(GO) run ./cmd/deployctl/ check

.PHONY: generate-diff
generate-diff: ## Print drift between generated and committed (no exit 1)
	$(GO) run ./cmd/deployctl/ diff

.PHONY: test
test: grafana-mirror-check ## Unit tests — must pass on any machine, no KVM needed.
	# -timeout=18m: headroom for ./cmd/e2e under -race. The daemon
	# binaries are now linked once per test process
	# (pkg/e2etest.EnsureSharedBinaries) rather than once per test, so
	# the e2e wall is dominated by the tests themselves; the ceiling is
	# kept generous for slow runners. Memory: cmd-e2e-coverage-timeout-edge.md
	$(GO_TEST) -race -count=1 -timeout=18m $(PKGS)

.PHONY: test-mcp-agent-workflows
test-mcp-agent-workflows: ## Evaluate MCP discovery and recovery workflows against local native API fixtures
	$(GO_TEST) -count=1 -run 'Test(AgentWorkflow|RecoveryContracts|VerificationContracts|FocusedCatalog|CoreCatalogStaysSmall)' ./pkg/mcpmanagement

.PHONY: test-mcp-agent-evals
test-mcp-agent-evals: ## Score local MCP tasks and approval checks. REPORT=path saves the JSON scorecard
	$(GO_TEST) -count=1 -v -run '^Test(IncidentLifecycle.*|IncidentFreshness.*|IncidentRuntime.*|IncidentRemediation.*|RecoveryEffectiveness.*|IncidentRecoveryScopedReadAndConsent|PostgresLatencyCorrelation|DeploymentPagination.*|LogDrainHandoff.*|AgentWorkflow(Scorecard|ScoreGuards|Response.*|Stdio|CatalogStability|CapabilityDiscovery|DeferredDiscovery|Pagination.*|MultiTool.*|Argument.*|Completion.*|Mutation.*|Resumption.*|Discovery(Limits|Ranking|Precision|Briefs|Preview|Visibility|Selection|Guards|LogIntent)|CheckoutAssessment|IncidentLifecycle|PostgresCorrelation|RuntimeCorrelation|Remediation|Effectiveness(Latency)?|Payloads|CompactPreflight|CompactEvidence|RecoveryInputSchema))$$' ./pkg/mcpmanagement $(if $(REPORT),-args -gregale-eval-report "$(abspath $(REPORT))")

.PHONY: check-mcp-response-report
check-mcp-response-report: ## Check a complete local Codex and Claude benchmark report, REPORT=path
	python3 -B scripts/agent-eval/mcp_response_gate.py "$(REPORT)"

.PHONY: check-mcp-current-report
check-mcp-current-report: ## Check the single-call route benchmark for Codex and Claude, REPORT=path
	python3 -B scripts/agent-eval/mcp_response_gate.py --current "$(REPORT)"

.PHONY: check-mcp-discovery-report
check-mcp-discovery-report: ## Check full-catalog tool selection for Codex and Claude, REPORT=path
	python3 -B scripts/agent-eval/mcp_response_gate.py --discovery "$(REPORT)"

.PHONY: check-mcp-precision-report
check-mcp-precision-report: ## Check first-place ranking and selection for Codex and Claude, REPORT=path
	python3 -B scripts/agent-eval/mcp_response_gate.py --precision "$(REPORT)"

.PHONY: check-mcp-pagination-report
check-mcp-pagination-report: ## Check deployment pagination and stopping decisions, REPORT=path
	python3 -B scripts/agent-eval/mcp_response_gate.py --pagination "$(REPORT)"

.PHONY: check-mcp-multitool-report
check-mcp-multitool-report: ## Check discovery, ID reuse and safe stops for Codex and Claude, REPORT=path
	python3 -B scripts/agent-eval/mcp_response_gate.py --multitool "$(REPORT)"

.PHONY: check-mcp-argument-report
check-mcp-argument-report: ## Check first-attempt tool arguments and results for Codex and Claude, REPORT=path
	python3 -B scripts/agent-eval/mcp_response_gate.py --arguments "$(REPORT)"

.PHONY: check-mcp-completion-report
check-mcp-completion-report: ## Check the end-to-end release benchmark for Codex and Claude, REPORT=path
	python3 -B scripts/agent-eval/mcp_response_gate.py --completion "$(REPORT)"

.PHONY: check-mcp-mutation-report
check-mcp-mutation-report: ## Check all isolated mutation tasks for Codex and Claude, REPORT=path
	python3 -B scripts/agent-eval/mcp_response_gate.py --mutations "$(REPORT)"

.PHONY: check-mcp-resume-report
check-mcp-resume-report: ## Check interrupted workflows for Codex and Claude, REPORT=path
	python3 -B scripts/agent-eval/mcp_response_gate.py --resume "$(REPORT)"

.PHONY: test-apid
test-apid: ## apidserver tests with bounded compiler memory (ADR-982); RUN='^TestX' narrows, RACE=1 adds -race
	$(GO_TEST) -count=1 $(if $(RACE),-race) $(if $(RUN),-run '$(RUN)') ./pkg/apid/apidserver/

.PHONY: monetization-sandbox
monetization-sandbox: ## API monetization against real provider sandboxes; RUN narrows the tests; keys in GREGALE_SANDBOX_*
	$(GO_TEST) -count=1 -tags monetization_sandbox -timeout=20m -v -run '$(or $(RUN),^TestMonetizationSandbox)' ./pkg/apid/apidserver/

.PHONY: product-control-provider-qualification
product-control-provider-qualification: ## Qualify Product Control exports against real Stripe test mode, Paddle sandbox and a Lago test org; set FAAS_QUALIFY_* (docs/ops/product-control.md)
	$(GO_TEST) -count=1 -v -run '^TestProductControlProviderQualification$$' ./pkg/apid/apidserver/

.PHONY: test-changed
test-changed: ## Vet + test only what your change affects (ci-light's selection vs origin/main); RACE=1, BASE=<ref>, VET=importers|0, DRY_RUN=1
	@$(GO_DEV_ENV) LDFLAGS=$(GO_TEST_LDFLAGS) GOMEMLIMIT=$(GO_TEST_MEMLIMIT) GO=$(GO) bash scripts/test-changed.sh

.PHONY: go-env
go-env: ## Machine setup (once, owner's call): bare go/gopls/golangci-lint use GO_DEV_GOFLAGS and go.mod's toolchain, so every checkout shares one GOCACHE copy
	$(GO) env -w GOFLAGS='$(GO_DEV_GOFLAGS)' GOTOOLCHAIN=$$(sed -n 's/^toolchain //p' go.mod)+auto
	@$(GO) env GOFLAGS GOTOOLCHAIN

.PHONY: trimpath-check
trimpath-check: ## Static gate: no runtime.Caller(0) to find source files (module-relative under -trimpath; see GO_DEV_GOFLAGS)
	@bash scripts/ci/check_trimpath_safe.sh $(CURDIR)

.PHONY: node-trace-bundle
node-trace-bundle: ## Rebuild pkg/sharedruntime/nodetrace/trace.cjs (ADR-20261130205742) from its lockfile; needs node + npm
	cd pkg/sharedruntime/nodetrace && npm ci --no-audit --no-fund --ignore-scripts && node build.mjs

.PHONY: clean-tmp
clean-tmp: ## Free disk: remove go-build work dirs idle >2h in $$TMPDIR (left by killed builds); never clears the shared GOCACHE
	@bash scripts/clean-tmp.sh

.PHONY: test-state-coverage
test-state-coverage: ## Assert pkg/state coverage ≥ 70% (excluding generated pkg/state/sqlc/**). Needs DATABASE_URL pointing at a reachable Postgres; PgStore tests skip cleanly otherwise.
	@test -n "$$DATABASE_URL" || (echo "DATABASE_URL not set — PgStore tests will skip; package total will only reflect MemStore coverage." ; )
	$(GO) test -race -count=1 -covermode=atomic -coverprofile=$(COVERAGE_DIR)/state.out ./pkg/state/...
	@$(MAKE) check-state-coverage COVERFILE=$(COVERAGE_DIR)/state.out

.PHONY: check-state-coverage
check-state-coverage: ## Assert exact pkg/state package coverage ≥ STATE_EXACT_FLOOR (.claude/ci/coverage_floor.py) from existing profile (default: coverage/cover.out) without re-running tests
	@COVERFILE="$${COVERFILE:-$(COVERAGE_DIR)/cover.out}" ; \
	test -f "$$COVERFILE" || (echo "Coverage file $$COVERFILE not found — run tests with -coverprofile first" ; exit 1) ; \
	python3 .claude/ci/coverage_floor.py --state-only "$$COVERFILE"

.PHONY: coverage-checker-test
coverage-checker-test: ## Exercise coverage block union and exact-package gates without Go or Postgres
	python3 -m unittest discover -s .claude/ci -p test_coverage_floor.py

.PHONY: daemon-deps-check
daemon-deps-check: ## Fail when a release binary links a package scripts/ci/daemon_deps.json forbids (ADR-1650 unit blast radius)
	python3 scripts/ci/check_daemon_deps.py

.PHONY: guest-init-stability-check
guest-init-stability-check: ## Build guest-init at HEAD with and without an unreferenced pkg/api file; fail if its code differs (ADR-20261105150000; two builds)
	python3 scripts/ci/guest_init_stability.py

.PHONY: memstore-stubs-check
memstore-stubs-check: ## Fail pure nil-return MemStore methods that can make tests vacuous (issue #1529 / PR-2b)
	bash scripts/ci/check_memstore_stubs.sh

.PHONY: fix-has-test-check
fix-has-test-check: ## Require fix-shaped pull requests to change a regression test (Go, shell, or SDK test file; issue #1529 / PR-4a)
	bash scripts/ci/check_fix_has_test.sh

.PHONY: fix-has-test-check-test
fix-has-test-check-test: ## Exercise the fix-has-test CI gate with synthetic pull request events
	bash scripts/ci/check_fix_has_test_test.sh

.PHONY: regression-pin-check
regression-pin-check: ## Report whether changed tests fail on the pull request base (advisory, issue #1529 / PR-4a)
	bash scripts/ci/check_regression_pin.sh

.PHONY: regression-pin-check-test
regression-pin-check-test: ## Exercise the advisory regression-pin report with synthetic pull request events
	bash scripts/ci/check_regression_pin_test.sh

.PHONY: spec-cited-tests-check
spec-cited-tests-check: ## Require changed core-path tests to cite a spec section or ADR (issue #1529 / PR-4b)
	bash scripts/ci/check_spec_cited_tests.sh

.PHONY: spec-cited-tests-check-test
spec-cited-tests-check-test: ## Exercise the spec-cited-tests CI gate with synthetic pull request events
	bash scripts/ci/check_spec_cited_tests_test.sh

.PHONY: adr-number-uniqueness-check
adr-number-uniqueness-check: ## Reject a NEWLY duplicated ADR number (ratchet over docs/adr/DUPLICATE_NUMBERS_BASELINE.txt)
	bash scripts/ci/check_adr_number_uniqueness.sh

.PHONY: adr-number-uniqueness-check-test
adr-number-uniqueness-check-test: ## Exercise the ADR-number gate against synthetic ADR trees in both directions
	bash scripts/ci/check_adr_number_uniqueness_test.sh

.PHONY: cloudflare-ranges-check
cloudflare-ranges-check: ## Compare the pinned Cloudflare ranges with Cloudflare's published lists (network; ADR-20261102081618)
	bash scripts/ci/check_cloudflare_ranges.sh "$(CURDIR)"

.PHONY: safe-browsing-check
safe-browsing-check: ## Ask Google Safe Browsing whether gregale.app or gregale.dev is flagged (network)
	@bash scripts/ci/check_safe_browsing.sh

.PHONY: ai-prices-check
ai-prices-check: ## Compare the AI gateway price catalog with LiteLLM's newest prices (network; ADR-994)
	bash scripts/ci/check_ai_price_catalog.sh "$(CURDIR)"

.PHONY: ai-prices-refresh
ai-prices-refresh: ## Regenerate the AI gateway price files from LiteLLM's newest prices (network; ADR-994)
	bash scripts/ci/check_ai_price_catalog.sh --write "$(CURDIR)"

.PHONY: test-ai-sdk-compat
test-ai-sdk-compat: ## Official OpenAI/Anthropic/Gemini SDKs through the AI gateway against a provider stand-in (needs Node + npm; network for npm ci)
	cd pkg/outbound/testdata/sdk_compat && npm ci --no-audit --no-fund --ignore-scripts
	GREGALE_AI_SDK_COMPAT=1 $(GO_TEST) -count=1 -v -run '^TestOfficialSDKsThroughTheGateway$$' ./pkg/outbound/

.PHONY: cloudflare-ranges-check-test
cloudflare-ranges-check-test: ## Exercise the Cloudflare range check offline
	bash scripts/ci/check_cloudflare_ranges_test.sh

.PHONY: safe-browsing-check-test
safe-browsing-check-test: ## Exercise the Safe Browsing check offline
	bash scripts/ci/check_safe_browsing_test.sh

.PHONY: migration-version-hygiene-check
migration-version-hygiene-check: ## Reject hand-typed migration versions and versions already claimed by an open PR
	bash scripts/ci/check_migration_version_hygiene.sh

.PHONY: migration-version-hygiene-check-test
migration-version-hygiene-check-test: ## Exercise the migration-version gate with synthetic pull request events
	bash scripts/ci/check_migration_version_hygiene_test.sh

.PHONY: version-skew-check
version-skew-check: ## Fail a proto or guest-protocol change an N-1 peer cannot handle (BASE=<ref>, default merge-base with origin/main)
	$(GO) run ./scripts/ci/versionskew $(if $(BASE),-base $(BASE))

.PHONY: migration-lint
migration-lint: ## Expand/contract lint of the migrations added since BASE (default merge-base with origin/main)
	python3 scripts/ci/check_migration_expand_contract.py $(if $(BASE),--base $(BASE))

.PHONY: agent-tools-check-test
agent-tools-check-test: ## Test the hosted agent tool manifest checker
	python3 -B -m unittest discover -s scripts/agent-tools

.PHONY: agent-tools-readiness
agent-tools-readiness: agent-tools-check-test ## Verify hosted RAP discovery, dispatch and output contracts without a live account
	@set -eu; manifest=$$(mktemp); trap 'rm -f "$$manifest"' EXIT; \
	  GREGALE_TEST_AGENT_MANIFEST="$$manifest" $(GO_TEST) -count=1 -run '^TestAgentToolsetRelease$$' ./pkg/apid/agents; \
	  python3 -B scripts/agent-tools/verify.py --origin https://api.example.test "$$manifest"

.PHONY: release-safety-check-test
release-safety-check-test: agent-tools-check-test ## Test version skew, migration safety, agent tools and the post-deploy SLO gate
	python3 scripts/ci/check_migration_expand_contract_test.py
	python3 scripts/ci/slo_gate_test.py
	python3 scripts/migrations_land_test.py
	$(GO) test -count=1 ./scripts/ci/versionskew

.PHONY: migrations-land
migrations-land: ## Merge origin/main into a migration-carrying branch: take main's digest, move this branch's migrations after main's, regenerate schema.sql + sqlc (DATABASE_URL or a throwaway Postgres); stages, never commits
	python3 scripts/migrations_land.py

.PHONY: agent-eval-test
agent-eval-test: ## Unit tests of agent-eval, first-hour acceptance and the sandbox benchmark; no live runs (ADR-20261026152009)
	python3 scripts/agent-eval/agent_eval_test.py
	python3 scripts/agent-eval/mcp_benchmark_test.py
	python3 -I scripts/ops/management-mcp-client-acceptance_test.py
	python3 scripts/agent-eval/desktop_eval_test.py
	python3 scripts/agent-eval/desktop_login_server_test.py
	python3 -I scripts/first-hour/baseline_test.py
	python3 -I scripts/first-hour/qualify_release_test.py
	python3 -I scripts/first-hour/onboarding_test.py
	python3 scripts/ci/start-native_test.py
	python3 -B scripts/sandbox-benchmark/benchmark_test.py

AGENT_EVAL_AGENTS ?= claude
AGENT_EVAL_TOOLSETS ?= core,all
.PHONY: agent-eval
agent-eval: ## Run coding agents against Gregale tasks; deploys real apps, needs GREGALE_EVAL_TOKEN (AGENT_EVAL_AGENTS, AGENT_EVAL_TOOLSETS, AGENT_EVAL_TASKS, AGENT_EVAL_REPEAT)
	python3 scripts/agent-eval/agent_eval.py run --agents $(AGENT_EVAL_AGENTS) --toolsets $(AGENT_EVAL_TOOLSETS) $(if $(AGENT_EVAL_TASKS),--tasks $(AGENT_EVAL_TASKS)) --repeat $(or $(AGENT_EVAL_REPEAT),1)

.PHONY: text-encoding-check-test
text-encoding-check-test: ## Exercise the text-encoding gate against fixture trees in both directions
	bash scripts/ci/check_text_encoding_test.sh

.PHONY: shell-quoting-check-test
shell-quoting-check-test: ## Exercise the shell-quoting gate against fixture trees in both directions
	python3 scripts/ci/check_shell_quoting_test.py

.PHONY: deploy-action-head-check
deploy-action-head-check: ## Verify stale branch and invalid release-tag pushes cannot submit Action deployments, and that the Action reads the deployment id
	@bash scripts/ci/test_deploy_action_head.sh
	@bash scripts/ci/deploy_action_deployment_id_test.sh

.PHONY: cli-install-check
cli-install-check: ## Hermetic curl installer tests and the cli-channel pointer job (ADR-20261025092617)
	@bash scripts/install_test.sh
	@python3 scripts/ci/cli_channel_test.py
	@bash scripts/ci/advance-cli-channel_test.sh

.PHONY: deploy-action-cli-check
deploy-action-cli-check: ## Verify the deploy Action unpacks and checks the gzip-compressed vendored CLI
	@bash scripts/ci/deploy_action_cli_test.sh

.PHONY: verify-action-ref-contents-check
verify-action-ref-contents-check: ## Verify release.yml's Contents API check accepts a pinned ref that vendors the bare CLI
	@bash scripts/ci/verify-action-ref-contents_test.sh

.PHONY: release-scripts-check
release-scripts-check: ## Verify release.yml's moving Action tag (stable tags, forward only) and rendered release notes
	@bash scripts/ci/advance-action-major-tag_test.sh
	@bash scripts/ci/render-release-notes_test.sh

.PHONY: environment-preflight-action-check
environment-preflight-action-check: ## Verify the OIDC capability and promotion gate contract in the environment preflight Action
	@bash scripts/ci/test_environment_preflight_action.sh

.PHONY: preview-verification-action-check
preview-verification-action-check: ## Verify the protected preview and staged production Actions and release watch cards
	@python3 -I scripts/ci/test_preview_verification_action.py
	@python3 -IB scripts/ci/test_preview_browser_check_action.py
	@python3 -I scripts/ci/test_staged_production_action.py
	@node scripts/ci/rebuild-watch-card-test.mjs
	@node scripts/ci/github-push-watch-card-test.mjs

.PHONY: postgres-recovery-action-check
postgres-recovery-action-check: ## Exercise the packaged PostgreSQL release check from a consumer checkout
	@bash scripts/ci/test_postgres_recovery_action.sh

.PHONY: postgres-schema-baseline-action-check
postgres-schema-baseline-action-check: ## Verify PostgreSQL baseline PR checks from exact consumer commits
	@python3 scripts/ci/test_postgres_schema_baseline_action.py

.PHONY: postgres-migration-action-check
postgres-migration-action-check: ## Verify the packaged PostgreSQL migration Action from a consumer checkout
	@node --test scripts/ci/test_postgres_migration_action.mjs

.PHONY: postgres-restore-drill-action-check
postgres-restore-drill-action-check: ## Verify the packaged PostgreSQL restore drill Action from a consumer checkout
	@node --test scripts/ci/test_postgres_restore_drill_action.mjs scripts/ci/test_postgres_restore_drill_verify_action.mjs

.PHONY: route-release-review-action-check
route-release-review-action-check: ## Verify the settled window and saved artifact contract in the Routes review Action
	@python3 -B scripts/ci/route_release_review_action_test.py

.PHONY: canary-alert-test
canary-alert-test: ## Exercise the synthetic-canary Alertmanager payload against a fixture receiver
	bash scripts/ops/canary_alert_test.sh

.PHONY: canary-heartbeat-test
canary-heartbeat-test: ## Verify scheduled-canary heartbeat eligibility, transport failures and credential redaction
	python3 scripts/ops/canary_heartbeat_test.py

.PHONY: canary-transport-test
canary-transport-test: ## Verify bounded canary SSH preflight and independent notification fallback
	python3 scripts/ops/canary_transport_test.py

.PHONY: post-deployment-monitoring-test
post-deployment-monitoring-test: ## Verify deployment-monitoring transport, evidence retention and recovery ordering
	python3 scripts/ci/post_deployment_monitoring_test.py

.PHONY: monitoring-qualification-test
monitoring-qualification-test: ## Verify manual notification qualification, cleanup, evidence binding and receipt semantics
	python3 scripts/ops/monitoring_qualification_test.py

# coverage-floor: assert per-package coverage ≥ floor for each ship-blocking
# package. Floors live beside the verifier in .claude/ci/coverage_floor.py.
# Reads every coverage/cover-shard*.out and unions repeated source blocks,
# using the same parser as check-state-coverage. Excludes generated sqlc.
# The floor is a fixed line the suite must stay above,
# not a moving goalpost (mirrors codecov.yml project.default.target).
# Wired into the state aggregate and remaining package CI jobs (see ci.yml).
.PHONY: coverage-floor
coverage-floor: ## Assert ship-blocking package floors across all coverage/cover-shard*.out
	@bash -c 'set -e; COVERDIR="$${COVERDIR:-$(COVERAGE_DIR)}"; \
	  test -d "$$COVERDIR" || { echo "coverage dir $$COVERDIR not found — run \`make test\` with -coverprofile first"; exit 1; }; \
	  shopt -s nullglob; \
	  files=($$COVERDIR/cover-shard*.out); \
	  if [ $${#files[@]} -eq 0 ]; then echo "coverage-floor: no coverage/cover-shard*.out files; run \`make test\` with -coverprofile first"; exit 1; fi; \
	  exec python3 .claude/ci/coverage_floor.py "$${files[@]}"'

.PHONY: test-property
test-property: ## Property-based invariant tests (no KVM, no DB needed). §6.2 invariants land here.
	$(GO) test -race -count=1 -timeout=10m ./tests/property/...

# Mutation testing (cmd/mutate): flip one operator at a time and check that a
# test notices. Survivors are lines tests execute but do not pin down. Slow —
# every mutant recompiles the package — so it runs weekly in
# .github/workflows/mutation.yml, not in PR CI. Locally, narrow it with
# MUTATE_SHARD=i/n, or MUTATE_FLAGS=-list to see mutants without running them.
MUTATE_WORKERS ?= 2
MUTATE_SHARD   ?= 1/1
MUTATE_FLAGS   ?=
MUTATE = $(GO_DEV_ENV) GOMEMLIMIT=$(GO_TEST_MEMLIMIT) $(GO) run ./cmd/mutate -workers $(MUTATE_WORKERS) -shard $(MUTATE_SHARD) -testflags=$(GO_TEST_LDFLAGS) $(MUTATE_FLAGS)

.PHONY: test-mutation-billing
test-mutation-billing: ## Mutation testing of pkg/billing against its own tests (MUTATE_SHARD=i/n, MUTATE_WORKERS=n, MUTATE_FLAGS=-list|-json f)
	$(MUTATE) -pkg ./pkg/billing

.PHONY: test-mutation-ledger
test-mutation-ledger: ## Mutation testing of the schedd admission ledger (pkg/sched/admission*.go) against its tests + tests/property
	$(MUTATE) -pkg ./pkg/sched -files 'admission*.go' -tests 'admission*_test.go,*ledger*_test.go,flexible_reserve_test.go,stage_capacity_test.go,vcpu_combined_test.go,frozen_test.go,cpu_admission_test.go,state_machine_edges_test.go' -also ./tests/property

.PHONY: coverage
coverage: ## Aggregate coverage/cover-shard*.out and print a sorted table per package.
	@mkdir -p $(COVERAGE_DIR) ; \
	shopt -s nullglob ; \
	files=($${COVERDIR:-$(COVERAGE_DIR)}/cover-shard*.out) ; \
	if [ $${#files[@]} -eq 0 ]; then echo "no coverage/cover-shard*.out files; run \`make test\` first"; exit 1; fi ; \
	python3 - "$${files[@]}" <<-'EOF'
	import re, sys
	from collections import defaultdict
	stmts = defaultdict(lambda: [0, 0])
	re_line = re.compile(r"^github\.com/[^/]+/faas/(\S+):\d+:\s+(\S+)\s+(\d+)(?:\s+(\d+))?$")
	for path in sys.argv[1:]:
	    with open(path) as f:
	        for line in f:
	            m = re_line.match(line)
	            if not m: continue
	            file_, _, count, stmts_str = m.groups()
	            pkg = file_.split("/", 1)[0]
	            if "/sqlc/" in file_: continue
	            stmts[pkg][0] += int(stmts_str or 0)
	            if int(count) > 0:
	                stmts[pkg][1] += int(stmts_str or 0)
	print(f"{'package':<40} {'pct':>6}  hit / stmts")
	for pkg, (tot, hit) in sorted(stmts.items(), key=lambda kv: -(kv[1][1]*100/max(kv[1][0],1))):
	    pct = hit * 100 / max(tot, 1)
	    print(f"{pkg:<40} {pct:>5.1f}%  {hit} / {tot}")
	EOF


.PHONY: migrations-check
migrations-check: ## Static legacy-contiguity + timestamp-ID checks (no Postgres needed; no -race: static checks have no concurrency)
	$(GO) test -tags no_pg -count=1 -run 'TestMigrations' ./migrations/...

RNG_ADDON_ZIG_VERSION := 0.16.0
RNG_ADDON_FLAGS := -target x86_64-linux-gnu -shared -fPIC -nostdlib -fno-stack-protector -O2 -Wl,--build-id=none -s

.PHONY: rng-addon rng-addon-check
rng-addon: ## Rebuild guest-init's restore reseed addon from reseed.c (ADR-687; needs zig $(RNG_ADDON_ZIG_VERSION))
	@test "$$(zig version 2>/dev/null)" = "$(RNG_ADDON_ZIG_VERSION)" || { echo "rng-addon: need zig $(RNG_ADDON_ZIG_VERSION), have '$$(zig version 2>/dev/null)'"; exit 1; }
	zig cc $(RNG_ADDON_FLAGS) -o guest/init/rngpreload/reseed.node guest/init/rngpreload/reseed.c

rng-addon-check: ## Verify the committed reseed.node is the reproducible build of reseed.c (ADR-687)
	@test "$$(zig version 2>/dev/null)" = "$(RNG_ADDON_ZIG_VERSION)" || { echo "rng-addon-check: need zig $(RNG_ADDON_ZIG_VERSION), have '$$(zig version 2>/dev/null)'"; exit 1; }
	@tmp=$$(mktemp -d) && trap 'rm -rf "$$tmp"' EXIT && \
	  zig cc $(RNG_ADDON_FLAGS) -o "$$tmp/reseed.node" guest/init/rngpreload/reseed.c && \
	  cmp -s "$$tmp/reseed.node" guest/init/rngpreload/reseed.node || \
	  { echo "rng-addon-check: committed reseed.node is not the build of reseed.c; run make rng-addon"; exit 1; }
	@echo "rng-addon-check: OK"

# The single-file Node tracing bundle guest-init preloads when the app's base
# image has no /opt/gregale/tracing (ADR-958 amendment 2026-12-24). npm ci uses
# the runner images' lockfile, so both ship the same OpenTelemetry versions.
TRACING_BUNDLE := guest/init/tracingbundle/node-tracing.cjs.gz
define build_tracing_bundle
	tmp=$$(mktemp -d) && trap 'rm -rf "$$tmp"' EXIT && \
	  cp guest/tracing/node/package.json guest/tracing/node/package-lock.json guest/tracing/node.cjs "$$tmp/" && \
	  (cd "$$tmp" && npm ci --ignore-scripts --no-audit --no-fund --silent && \
	    npx --no-install esbuild node.cjs --bundle --minify --platform=node --target=node18 \
	      --define:GREGALE_TRACING_BUNDLED=true --log-level=warning --outfile=bundle.cjs) && \
	  python3 -c 'import gzip,sys; sys.stdout.buffer.write(gzip.compress(open(sys.argv[1],"rb").read(), 9, mtime=0))' "$$tmp/bundle.cjs"
endef

.PHONY: tracing-bundle tracing-bundle-check
tracing-bundle: ## Rebuild guest-init's Node tracing bundle from guest/tracing (ADR-958; needs npm)
	@mkdir -p $(dir $(TRACING_BUNDLE)); $(build_tracing_bundle) > $(TRACING_BUNDLE).tmp && mv $(TRACING_BUNDLE).tmp $(TRACING_BUNDLE)

tracing-bundle-check: ## Verify the committed Node tracing bundle is the build of guest/tracing (ADR-958; compares uncompressed bytes)
	@out=$$(mktemp) && ($(build_tracing_bundle)) > "$$out" && \
	  if [ "$$(gunzip -c < "$$out" | shasum -a 256)" != "$$(gunzip -c < $(TRACING_BUNDLE) | shasum -a 256)" ]; then \
	    echo "tracing-bundle-check: $(TRACING_BUNDLE) is not the build of guest/tracing; run make tracing-bundle"; rm -f "$$out"; exit 1; fi; \
	  rm -f "$$out"; echo "tracing-bundle-check: OK"

.PHONY: migration-new
migration-new: ## Create timestamped migration: make migration-new NAME=add_job_priority
	@test -n "$(NAME)" || (echo "NAME is required, e.g. make migration-new NAME=add_job_priority"; exit 1)
	@$(GO) run ./cmd/migration-new -name "$(NAME)" $(if $(AFTER),-after "$(AFTER)")

.PHONY: grafana-jq-check
grafana-jq-check: ## Validate every Grafana dashboard JSON parses cleanly (jq -e .). PR #837 (ADR-091 Amendment 1, issue #561) wired this into `test`.
	@for f in deploy/grafana/*.json deploy/ansible/roles/grafana/files/*.json; do \
	  if [ -f "$$f" ]; then \
	    jq -e . "$$f" > /dev/null || (echo "grafana-jq-check: parse failed $$f"; exit 1); \
	  fi; \
	done
	@jq -e . examples/event-acknowledgment-monitoring/preparation-dashboard.json > /dev/null

.PHONY: grafana-mirror-check
grafana-mirror-check: ## SHA-256 byte-identity check for deploy/grafana/ → deploy/ansible/roles/grafana/files/ mirror. PR #837 (ADR-091 Amendment 1, issue #561) wired this into `test`.
	@for source in deploy/grafana/*.json; do \
	  f=$$(basename "$$source"); \
	  test -f "deploy/ansible/roles/grafana/files/$$f" || { echo "grafana-mirror-check: $$f is missing its Ansible mirror"; exit 1; }; \
	  if [ -f "deploy/grafana/$$f" ] && [ -f "deploy/ansible/roles/grafana/files/$$f" ]; then \
	    a=$$(shasum -a 256 "deploy/grafana/$$f" | awk '{print $$1}'); \
	    b=$$(shasum -a 256 "deploy/ansible/roles/grafana/files/$$f" | awk '{print $$1}'); \
	    if [ "$$a" != "$$b" ]; then \
	      echo "grafana-mirror-check: $$f mismatch (deploy/grafana/ vs deploy/ansible/roles/grafana/files/)"; exit 1; \
	    fi; \
	  fi; \
	done

.PHONY: prometheus-alert-metadata-check
prometheus-alert-metadata-check: ## Assert every checked-in Prometheus alert has a family label and an existing runbook.
	bash scripts/ci/check_prometheus_alert_metadata.sh $(CURDIR)

.PHONY: alertmanager-config-check
alertmanager-config-check: ## Render alertmanager.yml for every delivery shape; amtool must parse it and route page/warn/watchdog as the role promises (AMTOOL= to skip the pinned download)
	bash scripts/ci/check_alertmanager_config.sh $(CURDIR)
	promtool test rules pkg/promqlrules/testdata/watchdog.test.yml

.PHONY: verify-secrets
verify-secrets: ## PR-P4: assert /etc/faas/sealed.env (or the file passed via SECRETS_FILE) is shaped correctly. CI runs this on every PR.
	@test -x deploy/scripts/verify-secrets.sh || (echo "deploy/scripts/verify-secrets.sh missing or not executable" ; exit 1)
	@SECRETS_FILE=$${SECRETS_FILE:-/etc/faas/sealed.env} bash deploy/scripts/verify-secrets.sh

.PHONY: hobby-route-audit
hobby-route-audit: ## Tier A (ADR-093): Hobby-tier app audit. Read-only harness that lists Hobby tenants, pulls /v1/apps/{slug}/routes, counts __route_other__ vs real-route entries. Exit 1 if any app is saturated. Needs FAAS_API_BASE + FAAS_TOKEN.
	@test -x deploy/scripts/adr093-hobby-audit.sh || (echo "deploy/scripts/adr093-hobby-audit.sh missing or not executable" ; exit 1)
	@bash deploy/scripts/adr093-hobby-audit.sh

.PHONY: test-load
test-load: ## Hot-path load test (1k rps, //go:build load) — spec §14 M4 row 2. Needs ≥ 2 vCPU.
	$(GO) test -tags=load -race -count=1 -v -timeout=10m ./pkg/gateway/...

.PHONY: test-outbound-resilience
test-outbound-resilience: ## Deadline, pool saturation/recovery and retry regressions; optional DATABASE_URL for Postgres
	$(GO_TEST) -race -p=1 -count=1 -timeout=10m -run 'Test(Arch_ApidWarmsPoolBeforeBgBefore|BoundedPool|PoolConfig|PoolCollector|DaemonMinConnections|ConnectionWarmup|CanceledAcquires|OutboundRedisPool|ClientDeadline|RemoteCompilerDeadline|AMQPCallInterruptsStalledBroker|Delay|Cancellation|AcquireDeadline|QueryDeadline)' ./pkg/db ./pkg/pgpoolbounds ./pkg/gateway ./pkg/outbound ./pkg/livequery ./pkg/retry ./pkg/sched

.PHONY: test-outbound-resilience-load
test-outbound-resilience-load: ## Explicit Postgres/Redis fixtures: concurrency, latency, pool recovery and retry accounting
	@test -n "$$FAAS_RESILIENCE_DATABASE_URL" -a -n "$$FAAS_RESILIENCE_REDIS_URL" || (echo 'Set FAAS_RESILIENCE_DATABASE_URL and FAAS_RESILIENCE_REDIS_URL to isolated test services'; exit 1)
	$(GO_TEST) -race -p=1 -tags=load -count=1 -timeout=3m -v ./tests/outboundresilience

.PHONY: gateway-bench
gateway-bench: ## Bench gatewayd-internal cold/hot/concurrent paths with -race; emits ns/op + allocs/op
	$(GO) test -race -bench=. -benchmem -run=^$ ./pkg/gateway/

.PHONY: test-metal
# RUN_REGEX is the ENVIRONMENT-passed `-run` filter. Use it instead of putting
# a regex in RUN_ARGS: RUN_ARGS is expanded by Make and then re-parsed by the
# shell, so an alternation like ^(TestA|TestB)$ loses its trailing anchor to
# Make ($ is Make syntax) and then dies in the shell on the unquoted ( and |
# — `syntax error near unexpected token '('`. That silently ran ZERO tests on
# the native e2e gate (dispatch 34760212826, 2026-09-13). Read from the
# environment and quoted here, the regex reaches go test byte-for-byte.
test-metal: ## Integration tests tagged //go:build metal — needs KVM + root (RUN_REGEX=<re> filters via -run)
	@set -eu; helper_dir=$$(mktemp -d); trap 'rm -rf "$$helper_dir"' EXIT; \
	  CGO_ENABLED=$(BUILD_CGO_ENABLED) $(GO) build $(GO_BUILD_FLAGS) -o "$$helper_dir/vmmd" ./cmd/vmmd; \
	  CGO_ENABLED=0 $(GO) build -o "$$helper_dir/vmmd-jail-helper" ./cmd/vmmd-jail-helper; \
	  CGO_ENABLED=0 $(GO) build -o "$$helper_dir/vmmd-guestdisk" ./cmd/vmmd-guestdisk; \
	  if [ -n "$${RUN_REGEX:-}" ]; then set -- -run "$$RUN_REGEX"; else set --; fi; \
	  FAAS_TEST_VMMD_BINARY="$$helper_dir/vmmd" $(GO) test -tags "$${FAAS_METAL_TEST_TAGS:-metal}" -race -count=1 $(RUN_ARGS) "$$@" $(PKGS)

.PHONY: sandbox-isolation-binaries
sandbox-isolation-binaries: ## Build what scripts/test-sandbox-isolation.sh needs from this checkout into BIN=<dir>
	@test -n "$(BIN)" || (echo "BIN=<dir> is required" >&2; exit 2)
	@mkdir -p "$(BIN)"
	CGO_ENABLED=0 $(GO) build -trimpath -buildvcs=false -tags grpcnotrace -o "$(BIN)/guest-init" ./guest/init
	CGO_ENABLED=0 $(GO) build -trimpath -buildvcs=false -tags metal,grpcnotrace -o "$(BIN)/vmmd" ./cmd/vmmd
	$(GO) test -c -tags metal -o "$(BIN)/fcvm.metal.test" ./pkg/fcvm

.PHONY: test-function-background-native
test-function-background-native: ## Strict Node execution lifetime/capture/thaw gate on the isolated native KVM host (ADR-20261018030610)
	@test "$$(id -u)" = 0 || (echo "requires root on the isolated native KVM acceptance host" >&2; exit 1)
	@test -c /dev/kvm || (echo "/dev/kvm missing; native qualification cannot skip" >&2; exit 1)
	@test -r /etc/faas/builder-acceptance-host || (echo "requires the designated isolated acceptance host" >&2; exit 1)
	@set -eu; helper_dir=$$(mktemp -d); trap 'rm -rf "$$helper_dir"' EXIT; \
	  CGO_ENABLED=0 $(GO) build -tags metal,function_background_native -o "$$helper_dir/guest-init" ./guest/init; \
	  CGO_ENABLED=0 $(GO) build -tags metal,function_background_native -o "$$helper_dir/node22-runner" ./guest/runners/node22; \
	  CGO_ENABLED=0 $(GO) build -tags metal,function_background_native -o "$$helper_dir/node24-runner" ./guest/runners/node24; \
	  FAAS_GUEST_INIT="$$helper_dir/guest-init" FAAS_E2E_FUNCTION_RUNNER_NODE22="$$helper_dir/node22-runner" \
	  FAAS_E2E_FUNCTION_RUNNER_NODE24="$$helper_dir/node24-runner" \
	  FAAS_REQUIRE_FUNCTION_BACKGROUND_METAL=1 $(GO) test -tags metal,function_background_native \
	  -race -count=1 -v -run '^TestFunction(Background|ResourcesPostgres|MigrationAdmissionPostgres)Metal$$' -timeout 90m ./cmd/e2e
	$(MAKE) leakcheck

.PHONY: test-function-migration-native
test-function-migration-native: ## Guarded Node22/24 migration, replies and coordinator restart on native KVM hosts (ADR-20261018030616)
	@test -n "$${FAAS_FUNCTION_MIGRATION_NATIVE_CONFIG:-}" || (echo "FAAS_FUNCTION_MIGRATION_NATIVE_CONFIG must name the isolated two-host fixture" >&2; exit 1)
	@test -n "$${FAAS_FUNCTION_MIGRATION_NATIVE_EVIDENCE:-}" || (echo "FAAS_FUNCTION_MIGRATION_NATIVE_EVIDENCE must name a new private directory outside this checkout" >&2; exit 1)
	python3 scripts/ci/function-migration-native.py --config "$$FAAS_FUNCTION_MIGRATION_NATIVE_CONFIG" --out "$$FAAS_FUNCTION_MIGRATION_NATIVE_EVIDENCE"

.PHONY: test-metal-builder
test-metal-builder: ## Native KVM builder acceptance — requires staged release assets and root
	@test -c /dev/kvm || (echo "/dev/kvm missing; run on the native KVM acceptance host" >&2; exit 1)
	@test -r "$$FAAS_TEST_KERNEL" || (echo "FAAS_TEST_KERNEL must name the staged kernel" >&2; exit 1)
	@test -r "$$FAAS_TEST_BASE_ROOTFS" || (echo "FAAS_TEST_BASE_ROOTFS must name the staged minimal base" >&2; exit 1)
	@test -x "$$FAAS_GUEST_INIT" || (echo "FAAS_GUEST_INIT must name the staged guest-init" >&2; exit 1)
	@test -r "$$FAAS_BUILDER_BASE_PATH" || (echo "FAAS_BUILDER_BASE_PATH must name the staged builder base" >&2; exit 1)
	@test -n "$$FAAS_TEST_FC_VERSION" || (echo "FAAS_TEST_FC_VERSION must match the installed Firecracker release" >&2; exit 1)
	@set -eu; helper_dir=$$(mktemp -d); trap 'rm -rf "$$helper_dir"' EXIT; \
	  CGO_ENABLED=$(BUILD_CGO_ENABLED) $(GO) build $(GO_BUILD_FLAGS) -o "$$helper_dir/vmmd" ./cmd/vmmd; \
	  CGO_ENABLED=0 $(GO) build -o "$$helper_dir/vmmd-jail-helper" ./cmd/vmmd-jail-helper; \
	  CGO_ENABLED=0 $(GO) build -o "$$helper_dir/vmmd-guestdisk" ./cmd/vmmd-guestdisk; \
	  FAAS_TEST_VMMD_BINARY="$$helper_dir/vmmd" FAAS_METAL_BUILD_ACCEPTANCE=1 \
	  $(GO) test -tags metal -race -count=1 -run '^TestMetalBuilderAcceptance$$' \
	  -v -timeout "$${METAL_BUILDER_TIMEOUT:-30m}" ./pkg/fcvm
	$(MAKE) leakcheck

.PHONY: leakcheck
leakcheck: ## Assert zero leaked netns/TAPs/jail uids/cgroups after tests
	@bash deploy/scripts/leakcheck.sh

.PHONY: e2e
e2e: ## End-to-end tests in cmd/e2e (needs Postgres reachable; metal subset via test-metal). Issue M7.
	@command -v psql >/dev/null 2>&1 || (echo "psql not on PATH; e2e needs DATABASE_URL set to a reachable Postgres" ; exit 1)
	@test -n "$$DATABASE_URL" || (echo "DATABASE_URL not set; set it to a reachable Postgres to run e2e" ; exit 1)
	# -timeout=20m: PR #541 added ~50 themed apply e2e tests, each
	# spawning `go build` for 7 daemons via pkg/e2etest.buildBinaries.
	# Cumulative wall time hit 15m on CI; 20m gives headroom for
	# reruns + cold-cache cold-runner edge cases.
	$(GO) test -race -count=1 -timeout=20m ./cmd/e2e/...

# E2E_GENERAL_RUN narrows e2e-general to one test group.
E2E_GENERAL_RUN ?= ^TestE2E_(NormalPath|Routes|RouteReleaseGateModes)_

.PHONY: e2e-general
e2e-general: ## Focused KVM-free general-path and routes acceptance gate (real daemons + Postgres; needs DATABASE_URL).
	@command -v psql >/dev/null 2>&1 || (echo "psql not on PATH; e2e-general needs DATABASE_URL set to a reachable Postgres" ; exit 1)
	@test -n "$$DATABASE_URL" || (echo "DATABASE_URL not set; set it to a reachable Postgres to run e2e-general" ; exit 1)
	@test -z "$$FAAS_SKIP_PG_TESTS" || (echo "Unset FAAS_SKIP_PG_TESTS; e2e-general refuses a skipped run" ; exit 1)
	@psql "$$DATABASE_URL" -v ON_ERROR_STOP=1 -Atqc 'select 1' >/dev/null || (echo "Postgres is not reachable; e2e-general refuses a green no-op run" ; exit 1)
	# The routes tests wait for closed one-minute telemetry windows (about
	# four minutes each).
	$(GO) test -race -count=1 -timeout=30m -run '$(E2E_GENERAL_RUN)' ./cmd/e2e/...

.PHONY: e2e-start
e2e-start: ## Gregale start acceptance: real CLI/daemons/Postgres, simulated build and VM boundary (Linux, no KVM).
	@test "$$(uname -s)" = Linux || (echo "e2e-start requires Linux terminal support" >&2; exit 1)
	@command -v python3 >/dev/null 2>&1 || (echo "Python 3 is required for the Start live-runner API contracts" >&2; exit 1)
	@test -z "$$FAAS_SKIP_PG_TESTS" || (echo "Unset FAAS_SKIP_PG_TESTS; e2e-start refuses a skipped run" >&2; exit 1)
	@test -z "$$FAAS_E2E_BIN_DIR" || (echo "Unset FAAS_E2E_BIN_DIR; e2e-start builds current daemon binaries" >&2; exit 1)
	@command -v psql >/dev/null 2>&1 || (echo "psql not on PATH; e2e-start needs reachable PostgreSQL" >&2; exit 1)
	@test -n "$$DATABASE_URL" || (echo "DATABASE_URL is required for e2e-start" >&2; exit 1)
	@psql "$$DATABASE_URL" -v ON_ERROR_STOP=1 -Atqc 'select 1' >/dev/null || (echo "PostgreSQL is unreachable; e2e-start refuses a green no-op run" >&2; exit 1)
	$(GO) test -race -count=1 -timeout=20m -run '^TestE2E_Start_' ./cmd/e2e/...

.PHONY: e2e-journeys
e2e-journeys: ## Customer journey suite against a deployed Gregale through the released CLI (TIER=smoke|full, RUN=<re>; tests/journeys/README.md)
	@bash scripts/e2e-journeys.sh --tier "$(or $(TIER),smoke)" $(if $(RUN),--run '$(RUN)')

.PHONY: e2e-sandbox
e2e-sandbox: ## Live Paddle sandbox walk (operator-only; PR-P3). Reads secrets from secrets/.env.sandbox — NEVER committed.
	@test -f secrets/.env.sandbox || (echo "secrets/.env.sandbox missing; create it with FAAS_PADDLE_SANDBOX_API_KEY + FAAS_PADDLE_SANDBOX_WEBHOOK_SECRET from api.sandbox.paddle.com" ; exit 1)
	@test -n "$$DATABASE_URL" || (echo "DATABASE_URL not set; set it to a reachable Postgres to run e2e-sandbox" ; exit 1)
	# Operator-only: the test self-skips unless FAAS_PADDLE_SANDBOX_E2E=1
	# is exported. The build tag keeps the file out of `go test ./...`
	# CI runs. The secrets file is gitignored.
	FAAS_PADDLE_SANDBOX_E2E=1 $(GO) test -tags paddle_sandbox_e2e -race -count=1 -run=PaddleSandbox -timeout=10m ./cmd/e2e/...

.PHONY: e2e-kafka
e2e-kafka: ## ADR-20261231180000: broker trigger e2e. Set FAAS_TEST_KAFKA_ADDR, FAAS_TEST_REDIS_ADDR and DATABASE_URL for real brokers.
	$(GO) test -count=1 -run TestBrokerE2E -timeout=15m ./pkg/sched

.PHONY: doctor-paddle
doctor-paddle: ## PR-P4 operator smoke: run `gregale billing status --watch` for 60s + tail faas-apid journal for paddle_webhook.verify_failed lines. Operator-only.
	@test -x ./bin/gregale || (echo "./bin/gregale missing; run \`make build\` first" ; exit 1)
	@echo "→ Watching billing status for 60s (Ctrl-C to exit early)…"
	@timeout 60 ./bin/gregale billing status --watch || true
	@echo "→ Tailing faas-apid journal for paddle_webhook.verify_failed (last 5 min)…"
	@if command -v journalctl >/dev/null 2>&1; then \
		journalctl -u faas-apid --since "5 min ago" --no-pager | grep paddle_webhook.verify_failed || echo "no verify_failed lines in last 5 min"; \
	else \
		echo "journalctl not on PATH; on a Mac dev box, run \`make doctor-paddle\` on the actual control-plane node"; \
	fi

.PHONY: backup-pg
backup-pg: ## Take a Postgres base backup into /var/lib/pgsql/basebackup/basebackup-<UTC>/ (spec §14 M8)
	@test -d /var/lib/pgsql/basebackup || (echo "/var/lib/pgsql/basebackup missing — run the postgres role first" ; exit 1)
	@sudo -u postgres pg_basebackup -Ft -z -D /var/lib/pgsql/basebackup/basebackup-$$(date -u +%Y-%m-%dT%H%M%SZ) -P -X fetch --checkpoint=fast --label=faas-m8-nightly

.PHONY: backup-restore-drill
backup-restore-drill: ## Run the destructive M8 restore drill on the control plane as root
	sudo bash "$(CURDIR)/deploy/scripts/faas-m8-restore-drill.sh"

.PHONY: backup-restore-drill-preflight
backup-restore-drill-preflight: ## Validate the M8 restore drill without stopping services or changing files
	sudo bash "$(CURDIR)/deploy/scripts/faas-m8-restore-drill.sh" --preflight-only

.PHONY: lint-drill
lint-drill: ## Static lint of restore, backup-retention, and TLS drill scripts
	bash deploy/scripts/faas-m8-restore-drill_test.sh
	bash deploy/scripts/faas-tls-cutover-drill_test.sh
	bash deploy/scripts/pg-restore-verify_test.sh
	bash deploy/scripts/faas-pg-basebackup-push_test.sh
	bash deploy/scripts/faas-pg-wal-prune_test.sh
	bash deploy/scripts/faas-pg-backup-contract-preflight_test.sh
	bash deploy/scripts/frontend-security-headers-smoke_test.sh
	bash deploy/scripts/faas-check-compute-edges_test.sh
	bash deploy/scripts/faas-app-edge-pilot-check_test.sh
	bash deploy/scripts/cloudflare-app-edge-tunnel_test.sh
	bash deploy/scripts/cloudflare-s3-tunnel_test.sh
	bash tests/load/s3-gateway/run_test.sh
	bash tests/load/edge/run_test.sh
	bash deploy/scripts/cloudflare-app-dns_test.sh
	bash deploy/scripts/cloudflare-origin-pull_test.sh
	bash deploy/scripts/gcp-compute-edge-address_test.sh
	bash deploy/ansible/roles/cp_state_backup/files/faas-cp-state-backup_test.sh

.PHONY: m8-evidence-check
m8-evidence-check: ## Fail when the executed M8 restore-drill record is missing or older than 30 days
	bash deploy/scripts/check-restore-drill-evidence.sh

.PHONY: eviction-dryrun
eviction-dryrun: ## Issue #255: deterministic RAM-pressure eviction drill + evidence record
	$(GO) run ./cmd/eviction-dryrun

.PHONY: tls-cutover-drill
tls-cutover-drill: ## Issue #252: current-edge TLS cutover drill (dry-run by default)
	@case "$(TLS_CUTOVER_MODE)" in \
	  dry-run|execute) ;; \
	  *) echo "TLS_CUTOVER_MODE must be dry-run or execute" >&2; exit 2 ;; \
	esac
	bash deploy/scripts/faas-tls-cutover-drill.sh --$(TLS_CUTOVER_MODE)

.PHONY: backup-push-pg
backup-push-pg: ## Push and verify completed basebackups off-host (issue #250)
	@sudo systemctl start faas-pg-basebackup-push.service
	@sudo journalctl -u faas-pg-basebackup-push.service -n 50 --no-pager

.PHONY: backup-restore-verify
backup-restore-verify: ## T-7 throwaway restore verify from off-host storage (issue #250)
	sudo bash deploy/scripts/pg-restore-verify.sh

.PHONY: lint-pg-restore-verify
lint-pg-restore-verify: ## Static lint of the off-host restore-verify script (issue #250)
	bash deploy/scripts/pg-restore-verify_test.sh

.PHONY: metal-lima
metal-lima: ## Run metal tests locally on an M3+ Mac via Lima nested KVM (see deploy/lima/README.md)
	@limactl list -q 2>/dev/null | grep -qx faas-metal || limactl start deploy/lima/faas-metal.yaml --tty=false
	limactl shell --workdir "$(CURDIR)" faas-metal sudo ./deploy/lima/run-metal.sh

.PHONY: native-m9-acceptance
.PHONY: native-dev-bridge-acceptance
.PHONY: native-start-acceptance test-start-native-acceptance
native-start-acceptance: ## Qualify Start deploy/edit/configuration/recovery and park/wake against a dedicated native fleet
	@GO="$(GO)" bash scripts/ci/run-native-start-acceptance.sh

test-start-native-acceptance: ## Portable Start live-runner contracts and source detection; no native qualification claim
	@python3 scripts/ci/start-native_test.py
	@$(GO) test ./scripts/ci/start-relay -count=1
	@$(GO) test ./cmd/gregale -run '^TestStartNativeFixtureDetection$$' -count=1

.PHONY: native-scenario-restart-acceptance test-scenario-restart-acceptance test-scenario-dependency-postgres
native-scenario-restart-acceptance: ## Verify native checkout batches, restart checkpoint matrix, pending recovery, failure/cancellation and cleanup
	@GO="$(GO)" bash scripts/ci/run-native-scenario-restart-acceptance.sh

test-scenario-restart-acceptance: ## Portable native-gate contracts, Node fixtures and manifest checks; no native VM claim
	@python3 scripts/ci/scenario-restart-native_test.py
	@python3 scripts/ci/scenario-dependency-postgres_test.py
	@node --test examples/scenario-checkout/test/checkout.test.mjs examples/scenario-checkout/test/durable.test.mjs examples/scenario-checkout/test/batch.test.mjs examples/scenario-checkout/test/native-probe.test.mjs examples/scenario-checkout/test/pool-exhaustion.test.mjs examples/scenario-http-write/test/write.test.mjs examples/scenario-http-write/test/in-flight.test.mjs examples/scenario-http-write/test/retry-budget.test.mjs examples/scenario-http-write/test/circuit-breaker.test.mjs examples/scenario-http-write/test/bulkhead.test.mjs examples/scenario-http-write/test/combined.test.mjs examples/scenario-http-write/test/isolation.test.mjs examples/scenario-http-write/test/request-correlation.test.mjs examples/scenario-http-write/test/pg-commit-proxy.test.mjs
	@$(GO) test ./cmd/gregale -run '^TestNativePoolCancellationRealCommandAndProxy$$|^TestNativeTransportNegativeAssertionsRealTCP$$|^TestRequestDeadline|^TestPoolExhaustion|^TestConnectionLeak|^TestDeclared.*Campaign|^TestCheckout.*ExampleManifest$$|^TestScenarioNativeAcceptanceHarness$$|^TestHTTPInFlightExampleManifest$$|^TestHTTPRestartMatrix|^TestHTTPDependencyRestart|^TestScenarioSecretEnvironment|^TestScenarioRestartInFlight' -race -count=1

test-scenario-dependency-postgres: ## Verify dependency crash/replay and plaintext/TLS COMMIT faults, latency, bandwidth, read cuts, SSL/auth connection stalls, deployed COMMIT acknowledgement loss/deadlines, bandwidth restrictions, deployed read interruption/SSLRequest stalls, application retry budgets/circuit breakers/bulkheads, combined policies, repeated outage/recovery cycles, dependency isolation and recovery against Postgres 16
	@node --test examples/scenario-http-write/test/pg-commit-proxy.test.mjs
	@python3 scripts/ci/scenario-dependency-postgres_test.py
	@python3 scripts/ci/scenario-dependency-postgres.py

.PHONY: native-profiling-acceptance
native-profiling-acceptance: ## Qualify deployed CPU profiling, request counters and native restore with evidence
	@result=0; bash scripts/ci/run-native-profiling-acceptance.sh || result=$$?; \
	python3 scripts/ci/profile-verdict.py --evidence "$${GREGALE_PROFILE_EVIDENCE:-profile-native-evidence}" || result=1; \
	exit $$result

native-dev-bridge-acceptance: ## Verify Dev Bridge against designated native split-box fixtures and public TLS
	@bash scripts/ci/run-native-dev-bridge-acceptance.sh

native-m9-acceptance: ## M9: qualify real migration, lost acknowledgement, vmmd restart and replacement protection on native x86
	@GO="$(GO)" bash scripts/ci/run-native-m9-acceptance.sh

.PHONY: native-m9-drain-acceptance
native-m9-drain-acceptance: ## Qualify the real drain API, schedd restart, automatic migration and maintenance completion on native x86
	@GO="$(GO)" bash scripts/ci/run-native-m9-acceptance.sh --scenario drain

.PHONY: native-m9-heartbeat-smoke test-native-m9-contracts
native-m9-heartbeat-smoke: ## Separate native two-node heartbeat smoke (does not qualify migration recovery)
	@bash scripts/ci/run-native-m9-heartbeat-smoke.sh

test-native-m9-contracts: ## Portable migration/drain verdicts, API and peer guards, and in-memory fixture tests; no KVM claim
	@python3 scripts/ci/native-m9-gate_test.py
	@python3 scripts/ci/native-m9-drain_test.py
	@python3 tests/native/m9/native_m9_peer_test.py
	@node --test tests/native/m9/fixture/server.test.mjs
	@$(GO) test -race -count=1 ./tests/native/m9

.PHONY: metal-lima-m5
metal-lima-m5: ## Run the M5 §14 deploy-to-park cold-boot acceptance on Lima (subtest 1 only)
	@limactl list -q 2>/dev/null | grep -qx faas-metal || limactl start deploy/lima/faas-metal.yaml --tty=false
	limactl shell --workdir "$(CURDIR)" faas-metal sudo env RUN_TARGET=./cmd/e2e/ ./deploy/lima/run-metal.sh -run 'TestDeployWakeMetal/deploy-then-parked'

.PHONY: metal-lima-api-hosting
metal-lima-api-hosting: ## Run API-hosting acceptance (full selects supported fixtures; qualify also runs candidates)
	@limactl list -q 2>/dev/null | grep -qx faas-metal || limactl start deploy/lima/faas-metal.yaml --tty=false
	limactl shell --workdir "$(CURDIR)" faas-metal sudo env $(if $(filter full,$(FAAS_E2E_API_HOSTING_CATALOG)),FAAS_E2E_API_HOSTING_CATALOG=full) $(if $(filter qualify,$(FAAS_E2E_API_HOSTING_CATALOG)),FAAS_E2E_API_HOSTING_CATALOG=qualify) RUN_TARGET=./cmd/e2e/ ./deploy/lima/run-metal.sh -run '^Test(BuildMetal|CatalogRuntimeParityMetal|SourceDeployWakeMetal)$$'

.PHONY: metal-soak
metal-soak: ## Issue #587 PR-A.8: 30-min mixed WS/HTTP/Upgrade drain soak on Lima (1-node). Verifies gateway_drain_wait_seconds histogram + gateway_inflight_requests gauge end-to-end. Pre-req: make metal-lima green.
	@limactl list -q 2>/dev/null | grep -qx faas-metal || { echo "faas-metal not started — run 'make metal-lima' first" >&2; exit 1; }
	limactl shell --workdir "$(CURDIR)" faas-metal sudo ./deploy/lima/run-metal-soak.sh

.PHONY: metal-lima-2node
metal-lima-2node: ## Deprecated M9 compatibility alias; run the native x86 split-box acceptance
	@echo "metal-lima-2node is retired; use 'make native-m9-acceptance' on the native x86 pair" >&2
	@$(MAKE) native-m9-acceptance

.PHONY: metal-lima-splitbox
metal-lima-splitbox: ## Issue #911 / ADR-110 PR-7: two-role Lima harness (control-plane + compute-only) — drives gregalectl manifest validate + render + release install + doctor end-to-end
	@limactl list -q 2>/dev/null | grep -qx faas-metal-splitbox-cp || limactl start --name faas-metal-splitbox-cp deploy/lima/faas-metal-splitbox.yaml --tty=false
	@limactl list -q 2>/dev/null | grep -qx faas-metal-splitbox-cx || limactl start --name faas-metal-splitbox-cx deploy/lima/faas-metal-splitbox.yaml --tty=false
	limactl shell --workdir "$(CURDIR)" faas-metal-splitbox-cp sudo env FAAS_BOX_ROLE=control-plane FAAS_HOST_NAME=fsn-1 ./deploy/lima/run-metal-splitbox.sh
	limactl shell --workdir "$(CURDIR)" faas-metal-splitbox-cx sudo env FAAS_BOX_ROLE=compute-only  FAAS_HOST_NAME=fsn-2 ./deploy/lima/run-metal-splitbox.sh

.PHONY: ha-failover-drill
ha-failover-drill: ## Tier A8 / ADR-083: active-passive HA fail-over drill on the two-node Lima fleet (§14 M8)
	# Reuses the existing Tier A5 two-node fleet (faas-metal +
	# faas-metal-2b) — no separate 2node-ha.yaml config exists
	# (review finding #1: the previous target referenced a
	# config that wasn't in the repo). The drill itself is the
	# acceptance script + the manual operator steps in
	# docs/runbooks/active-passive-ha.md §Procedure; the
	# validation matrix in §Acceptance is what a green run
	# asserts. Pre-req: tier-A5 / ADR-066 two-node fleet
	# acceptance (make metal-lima-2node) must already be green.
	@limactl list -q 2>/dev/null | grep -qx faas-metal || { echo "faas-metal not started — run 'make metal-lima-2node' first" >&2; exit 1; }
	@limactl list -q 2>/dev/null | grep -qx faas-metal-2b || { echo "faas-metal-2b not started — run 'make metal-lima-2node' first" >&2; exit 1; }
	@bash -c 'set -e; \
	  echo "ha-failover-drill: see docs/runbooks/active-passive-ha.md for the 7-step procedure."; \
	  echo "  Step 1: deploy a hello app on node-A."; \
	  echo "  Step 2: psql: SELECT name, active FROM compute_nodes; — both active."; \
	  echo "  Step 3: limactl shell faas-metal sudo psql -c \"UPDATE compute_nodes SET active=false WHERE name=\$$(limactl shell faas-metal hostname)\""; \
	  echo "  Step 4: within HADNSRecordStaleSeconds=30s the failing node's StandbyState gauge hits 3 (draining);"; \
	  echo "          activePassiveFailoversTotal{outcome=\"dns_stale\"} bumps on the dying node (manual provider, review finding #14);"; \
	  echo "          the surviving node's StandbyState flips to 2 (warm) within HAStandbyWarmupIntervalMS."; \
	  echo "  Step 5: drain the FAAS_DNS_PROVIDER=manual curl from the dying node's stderr (the operator's job)."; \
	  echo "  Step 6: curl https://<app>.node-b.faas/ — must return 200 OK, latency \$$\le$$ 350 ms (Tier A5 budget)."; \
	  echo "  Step 7: limactl shell faas-metal-2b curl -s localhost:9100/metrics | grep active_passive_failovers_total — confirm dns_stale > 0."; \
	  exit 0'

.PHONY: lint-incompatible-mods
lint-incompatible-mods: ## CI: fail if any direct go.mod require is +incompatible
	@bash scripts/ci/check_no_incompatible_deps.sh

.PHONY: ha-write-redirect-drill
ha-write-redirect-drill: ## Tier A9 / ADR-089: standby write-redirect drill on the two-node Lima fleet (§14 M9)
	# Read-only drill (per ADR-089 §Open follow-ups): assumes the
	# active-passive topology is already configured (make
	# metal-lima-2node must be green; the prior tier-A8
	# ha-failover-drill must have run at least once).
	#
	# Pre-flights both Limas (faas-metal + faas-metal-2b); fails
	# closed if either is missing. The drill itself is the
	# acceptance script + the manual operator steps in
	# docs/runbooks/standby-write-redirect.md §Procedure; the
	# validation matrix in §Acceptance is what a green run
	# asserts. No UPDATE compute_nodes toggling — the drill
	# exercises the relay/redirect paths under steady-state
	# leader identity, not under failover.
	@limactl list -q 2>/dev/null | grep -qx faas-metal || { echo "faas-metal not started — run 'make metal-lima-2node' first" >&2; exit 1; }
	@limactl list -q 2>/dev/null | grep -qx faas-metal-2b || { echo "faas-metal-2b not started — run 'make metal-lima-2node' first" >&2; exit 1; }
	@bash -c 'set -e; \
	  echo "ha-write-redirect-drill: see docs/runbooks/standby-write-redirect.md for the 7-step procedure."; \
	  echo "  Pre-flight: both Limas running; mTLS cert material at /etc/faas/tls/gatewayd/egress-client.{crt,key}"; \
	  echo "              and CA at /etc/faas/tls/gatewayd/ca.crt on both boxes (ADR-052 keep set)."; \
	  echo "              Both boxes must run with FAAS_LEADER_REDIRECT_TLS_CERT set so the writeGate is"; \
	  echo "              constructed (the opt-in flag for the Tier A9 gate, ADR-089 §Decision #1)."; \
	  echo "  Step 1: read the active-passive decision from each box. The leader identity is refreshed"; \
	  echo "          on every compute_node_changed pg_notify event (Tier A8 / ADR-083):"; \
	  echo "          limactl shell faas-metal    curl -s localhost:9100/metrics | grep gateway_standby_state"; \
	  echo "          limactl shell faas-metal-2b curl -s localhost:9100/metrics | grep gateway_standby_state"; \
	  echo "          lex-min(name) is the leader (StandbyState=2/warm); the other is the standby."; \
	  echo "          limactl shell faas-metal    curl -s localhost:9100/metrics | grep gateway_standby_state"; \
	  echo "          limactl shell faas-metal-2b curl -s localhost:9100/metrics | grep gateway_standby_state"; \
	  echo "          lex-min(name) is the leader (StandbyState=2/warm); the other is the standby."; \
	  echo "  Step 2: capture baseline counter on the standby:"; \
	  echo "          limactl shell <standby> curl -s localhost:9100/metrics | grep gatewayd_internal_write_redirect_total"; \
	  echo "  Step 3: bearer write to the standby — should relay via mTLS to the leader and increment"; \
	  echo "          outcome=\"relayed\", auth_kind=\"bearer\" by exactly 1:"; \
	  echo "          limactl shell <standby> curl -H \"Authorization: Bearer <drill-token>\" -X POST \\"; \
	  echo "            -d \"{\\\"slug\\\":\\\"drill-<uuid>\\\",\\\"runtime\\\":\\\"node22\\\"}\" \\"; \
	  echo "            https://127.0.0.1:8080/v1/apps"; \
	  echo "  Step 4: cookie write to the standby — should 307-redirect to the leader and increment"; \
	  echo "          outcome=\"redirect_307\", auth_kind=\"cookie\" by exactly 1:"; \
	  echo "          limactl shell <standby> curl -i --cookie \"faas_sid=<drill-session>\" \\"; \
	  echo "            -X POST -d \"{\\\"slug\\\":\\\"drill-<uuid>\\\"}\" \\"; \
	  echo "            https://127.0.0.1:8080/v1/apps"; \
	  echo "  Step 5: verify both counters advanced and the 307 carries Retry-After: 5 + Location: https://<leader>/..."; \
	  echo "  Step 6: flip the leader via psql (operator-driven, NOT the drill) and re-run steps 3-4"; \
	  echo "          to confirm the counter vocabulary still drives with the new leader identity."; \
	  echo "  Step 7: limactl shell <standby> curl -s localhost:9100/metrics | grep gatewayd_internal_write_redirect_total \\"; \
	  echo "          — confirm relayed and redirect_307 both >= 1; same_box and leader_unreachable are 0."; \
	  echo "  The full read-only drill is automated by deploy/lima/run-ha-write-redirect.sh — exit codes 0/1/2/3/4"; \
	  echo "  mirror the Tier A8 ha-failover-drill. Run the script directly when the operator wants a non-"; \
	  echo "  interactive pass; the bash block above is the manual form."; \
	  exit 0'

.PHONY: lint-changed
lint-changed: ## golangci-lint only what your change touches (ci-light's selection vs origin/main) + teststorecheck + sealdomaincheck + problemdetailcheck; BASE=<ref>, DRY_RUN=1
	@$(GO_DEV_ENV) GO=$(GO) bash scripts/lint-changed.sh

.PHONY: lint
lint: egress-check lint-incompatible-mods image-validate sealed-env-scope-check seal-domain-scope-check pq-crypto-check problem-detail-check runbook-sql-check text-encoding-check shell-quoting-check adr-number-uniqueness-check trimpath-check check-durable-entity-sdk-contract check-binding-runner-sync ## golangci-lint via go tool (matches CI version v2.14.0) + repository policy gates
	@python3 scripts/ci/check_gosec_baseline.py
	@$(GO_DEV_ENV) GO="$(GO)" python3 scripts/ci/lint_go_shard.py --shard 1 --shards 1 -- $(GO) tool golangci-lint

.PHONY: runbook-sql-check
runbook-sql-check: ## Reject mutating SQL in normal operator docs; emergency recipes live under docs/break-glass
	@python3 scripts/ci/check_runbook_mutating_sql.py

.PHONY: committed-binaries-check
committed-binaries-check: ## Reject committed ELF/Mach-O/PE executables outside the justified allowlist (ADR-131)
	@python3 scripts/ci/check_committed_binaries_test.py
	@python3 scripts/ci/check_committed_binaries.py

.PHONY: action-pin-check
action-pin-check: ## Require third-party GitHub Actions pinned to a commit SHA (`owner/repo@<sha> # vN`)
	@python3 scripts/ci/check_action_pins_test.py
	@python3 scripts/ci/check_action_pins.py

.PHONY: postmortem
postmortem: ## Create docs/postmortems/YYYY-MM-DD-NAME.md from the post-mortem template (NAME required)
	@test -n "$(NAME)" || (echo "NAME is required, e.g. make postmortem NAME=api-outage" >&2; exit 2)
	@slug=$$(printf '%s' "$(NAME)" | LC_ALL=C tr -cs 'A-Za-z0-9' '-' | sed -e 's/^-//' -e 's/-$$//'); \
	test -n "$$slug" || { echo "NAME must contain at least one letter or number" >&2; exit 2; }; \
	path="docs/postmortems/$$(date -u +%F)-$$slug.md"; \
	test ! -e "$$path" || { echo "postmortem already exists: $$path" >&2; exit 1; }; \
	sed "s/YYYY-MM-DD/$$(date -u +%F)/g; s/short-name/$$slug/g" docs/postmortems/TEMPLATE.md > "$$path"; \
	echo "created $$path; fill it in, then add it to docs/postmortems/INDEX.md"

.PHONY: test-postmortems
test-postmortems: ## Validate completed post-mortems and INDEX links
	bash scripts/ci/check_postmortems.sh $(CURDIR)

.PHONY: test-runtime-bootstraps
test-runtime-bootstraps: ## Startup-safety checks for the guest Node/Python profiling and tracing preloads (ADR-819, ADR-958)
	python3 tests/profiling/bootstrap_test.py
	python3 tests/tracing/bootstrap_test.py

.PHONY: test-issue-capture
test-issue-capture: ## Automatic issue capture hooks against real framework releases (ADR-20261223211542)
	npm ci --prefix tests/issuecapture --ignore-scripts --no-audit --no-fund
	node --test tests/issuecapture/node_frameworks_test.cjs
	python3 -m venv tests/issuecapture/.venv
	tests/issuecapture/.venv/bin/pip install -q -r tests/issuecapture/requirements.txt
	ISSUE_CAPTURE_PYTHON=$(CURDIR)/tests/issuecapture/.venv/bin/python python3 tests/issuecapture/python_frameworks_test.py

# ADR-111: packer-builder syntax gate. Delegates to deploy/packer/Makefile:image-validate,
# which loops `packer validate -syntax-only` over every *.pkr.hcl. Works
# without cloud creds; gates PR #928. install-packer.sh is the deterministic
# installer. The outer target SKIPS when packer isn't on PATH (CI installs it
# via scripts/install-packer.sh in the packer-validate job before invoking
# `make image-validate`); a dev box without packer isn't broken — install via
# `scripts/install-packer.sh` and rerun.
.PHONY: image-validate
image-validate: ## ADR-111 Packer-builder syntax gate (skips when packer not on PATH; CI installs)
	@if command -v packer >/dev/null 2>&1; then \
	  $(MAKE) -C deploy/packer image-validate; \
	else \
	  echo "image-validate: SKIP (packer not on PATH — install via scripts/install-packer.sh)"; \
	fi

.PHONY: scan
scan: ## Supply-chain source scan: govulncheck (HIGH+) + syft SBOM (issue #299)
	@command -v govulncheck >/dev/null 2>&1 || $(GO) install golang.org/x/vuln/cmd/govulncheck@v$(GOVULNCHECK_VERSION)
	@command -v syft >/dev/null 2>&1 || { echo "syft required: https://github.com/anchore/syft/releases" >&2; exit 1; }
	govulncheck -mode=source ./...
	@mkdir -p bin
	syft dir:. -o cyclonedx-json=bin/sbom.json --source-version "$$(git rev-parse --short HEAD)" --source-type directory

.PHONY: scan-images
scan-images: ## Scan concrete locally-loaded OCI refs (IMAGE_REFS="ref1 ref2 ...")
	@test -n "$(IMAGE_REFS)" || { echo "IMAGE_REFS is required; use concrete docker image refs" >&2; exit 2; }
	@command -v grype >/dev/null 2>&1 || { echo "grype required: https://github.com/anchore/grype/releases" >&2; exit 1; }
	@for ref in $(IMAGE_REFS); do \
	  echo "Scanning docker:$$ref"; \
	  bash scripts/ci/scan-oci-image.sh docker "$$ref" linux/amd64; \
	done

.PHONY: public-endpoint-check
public-endpoint-check: ## Validate the public HTTPS/Caddy endpoint (PUBLIC_ENDPOINT_URL required)
	@test -n "$(PUBLIC_ENDPOINT_URL)" || { echo "PUBLIC_ENDPOINT_URL is required (example: https://my-api.gregale.dev)" >&2; exit 2; }
	@PUBLIC_ENDPOINT_URL="$(PUBLIC_ENDPOINT_URL)" PUBLIC_PLATFORM_API_URL="$(PUBLIC_PLATFORM_API_URL)" PUBLIC_HTTP_URL="$(PUBLIC_HTTP_URL)" PUBLIC_ENDPOINT_PATH="$(PUBLIC_ENDPOINT_PATH)" bash scripts/ci/check_public_endpoint.sh

.PHONY: check-compute-edges
check-compute-edges: ## ADR-1343 §5: probe every compute node's app edge and tunnel connector from the control plane (CP_SSH=user@host)
	@test -n "$(CP_SSH)" || { echo "CP_SSH is required (the control plane's SSH destination)" >&2; exit 2; }
	ssh "$(CP_SSH)" 'bash -s' < deploy/scripts/faas-check-compute-edges.sh

.PHONY: systemd-hardening-check
systemd-hardening-check: ## Static release gate for production systemd isolation directives
	bash scripts/ci/check_systemd_hardening.sh $(CURDIR)
	bash scripts/ci/check_systemd_hardening_test.sh

.PHONY: canary-artifact-retention-test
canary-artifact-retention-test: ## Test bounded validation-artifact inventory, safety proofs, and cleanup
	python3 scripts/ops/faas_canary_artifacts_test.py

.PHONY: go-cache-retention-test
go-cache-retention-test: ## Test the acceptance-host Go build cache trim (disk high/low water, lock, entry guards)
	python3 scripts/ops/faas_go_cache_trim_test.py

.PHONY: serving-probe-test
serving-probe-test: ## Test the compute-node serving probe (ADR-20261023124955 §5)
	python3 scripts/ops/faas_serving_probe_test.py
	python3 scripts/ops/serving_probe_coverage_test.py

.PHONY: cgroup-metrics-test
cgroup-metrics-test: ## Test the per-slice cgroup metrics collector (ADR-20261023124955)
	python3 scripts/ops/faas_cgroup_metrics_test.py

.PHONY: tetragon-events-test
tetragon-events-test: ## Test the guest-escape event reader (ADR-20261110183000)
	python3 scripts/ops/faas_tetragon_events_test.py

.PHONY: postgres-activity-metrics-test
postgres-activity-metrics-test: ## Test the control-plane PostgreSQL activity collector
	python3 scripts/ops/faas_postgres_activity_metrics_test.py

.PHONY: obs-gate-test
obs-gate-test: ## Test the observability go/no-go check (ADR-20261023124955 §7)
	python3 scripts/ops/obs_gate_test.py

.PHONY: notification-receiver-metrics-test
notification-receiver-metrics-test: ## Test receiver transport observations and counter-reset handling
	python3 scripts/ops/notification_receiver_metrics_test.py
	python3 scripts/ops/notification_drill_test.py

.PHONY: notification-delivery-check
notification-delivery-check: ## Qualify local receipt, recovery, receiver failure and watchdog loss with pinned monitoring binaries
	bash scripts/ci/check_notification_delivery.sh $(CURDIR)

.PHONY: gcp-public-beta-policy-test
gcp-public-beta-policy-test: ## Test the read-only GCP production policy and IAM transformer
	python3 scripts/ops/gcp_public_beta_audit_test.py
	python3 scripts/ops/gcp_public_beta_iam_test.py
	python3 deploy/scripts/faas-rclone-backup-identity_test.py
	bash -n scripts/ops/gcp_public_beta_converge.sh
	bash scripts/ops/gcp_custom_domain_tls_test.sh
	bash scripts/ops/gcp_provision_compute_test.sh
	bash -n scripts/ops/gcp_retire_compute.sh

.PHONY: otlp-unit-check
otlp-unit-check: ## Verify every instrumented daemon loads the operator-owned OTLP environment
	bash scripts/ci/check_otlp_units.sh $(CURDIR)

.PHONY: sealed-env-scope-check
sealed-env-scope-check: ## Static gate: /etc/faas/sealed.env is loaded only by faas-apid.service (issue #585, ADR-127)
	@bash scripts/ci/check_sealed_env_scope.sh $(CURDIR)

.PHONY: seal-domain-scope-check
seal-domain-scope-check: ## Static gate: private age identities, direct identity loaders and unsealed bytea columns only shrink (ADR 20261022111812)
	@$(GO) run ./scripts/ci/sealdomaincheck -root $(CURDIR)

.PHONY: pq-crypto-check
pq-crypto-check: ## Static gate: no classic-only age keys outside pkg/agekey, TLS keeps X25519MLKEM768 and no GODEBUG turns it off (ADR-20261203090749)
	@$(GO) run ./scripts/ci/pqcryptocheck -root $(CURDIR)

.PHONY: problem-detail-check
problem-detail-check: ## Static gate: a 5xx problem detail never carries error text (log it; api.DetailServerFailure)
	@$(GO) run ./scripts/ci/problemdetailcheck -root $(CURDIR)

.PHONY: text-encoding-check
text-encoding-check: ## Static gate: no JSON built with fmt %q, no free text truncated with a byte slice
	@bash scripts/ci/check_text_encoding.sh $(CURDIR)

.PHONY: shell-quoting-check
shell-quoting-check: ## Static gate: no value interpolated into hand-written shell quotes (CodeQL go/unsafe-quoting)
	@python3 scripts/ci/check_shell_quoting.py $(CURDIR)

.PHONY: manifest-ansible
manifest-ansible: ## Generate a manifest-owned Ansible inventory and host_vars tree (MANIFEST + ANSIBLE_GENERATED_DIR required)
	@test -n "$(MANIFEST)" || (echo "MANIFEST is required (example: MANIFEST=deploy/manifest/splitbox.yaml)" >&2; exit 2)
	test -x ./bin/gregalectl || $(GO) build -o ./bin/gregalectl ./cmd/gregalectl
	./bin/gregalectl manifest ansible --manifest-file "$(MANIFEST)" --output-dir "$${ANSIBLE_GENERATED_DIR:-$(CURDIR)/deploy/ansible/.generated}"

.PHONY: bootstrap-control-plane
bootstrap-control-plane: ansible-preflight ## Bootstrap the control-plane group. Honors $ANSIBLE_LIMIT (default control_plane).
	@test -f deploy/ansible/bootstrap.yml || (echo "deploy/ansible/bootstrap.yml missing — run on the control-plane / compute node, not the dev box"; exit 1)
	$(ANSIBLE_PLAYBOOK) -i $(ANSIBLE_INVENTORY) deploy/ansible/bootstrap.yml --limit $${ANSIBLE_LIMIT:-control_plane}

.PHONY: bootstrap-compute
bootstrap-compute: ansible-preflight ## Bootstrap the compute-nodes group. Honors $ANSIBLE_LIMIT (default compute_nodes).
	@test -f deploy/ansible/bootstrap.yml || (echo "deploy/ansible/bootstrap.yml missing — run on the control-plane / compute node, not the dev box"; exit 1)
	$(ANSIBLE_PLAYBOOK) -i $(ANSIBLE_INVENTORY) deploy/ansible/bootstrap.yml --limit $${ANSIBLE_LIMIT:-compute_nodes}

.PHONY: bootstrap-database-nodes
bootstrap-database-nodes: ansible-preflight ## ADR-1027: authorize pgproxyd on the control plane, then converge every database node (firewall + pgproxyd).
	$(ANSIBLE_PLAYBOOK) -i $(ANSIBLE_INVENTORY) deploy/ansible/database_node.yml

.PHONY: bootstrap-tenant-egress-gateway
bootstrap-tenant-egress-gateway: ansible-preflight ## ADR-372: converge the tenant egress gateway, then register every compute node with it.
	$(ANSIBLE_PLAYBOOK) -i $(ANSIBLE_INVENTORY) deploy/ansible/tenant_egress_gateway.yml

.PHONY: bootstrap-agent-egress-gateway
bootstrap-agent-egress-gateway: ansible-preflight ## ADR-20261117185346: converge the agent egress gateway, then register every compute node with it.
	$(ANSIBLE_PLAYBOOK) -i $(ANSIBLE_INVENTORY) deploy/ansible/agent_egress_gateway.yml

.PHONY: bootstrap-gateway-observability
bootstrap-gateway-observability: ansible-preflight ## ADR-20261117185346 amendment 2026-11-19: wg-obs, Alloy and scrape targets for the egress gateway hosts.
	$(ANSIBLE_PLAYBOOK) -i $(ANSIBLE_INVENTORY) deploy/ansible/gateway_observability.yml

.PHONY: bootstrap-postgres-standby
bootstrap-postgres-standby: ## ADR-1344 §8: seed and converge the warm-standby PostgreSQL replica (converge the control plane first).
	$(ANSIBLE_PLAYBOOK) -i $(ANSIBLE_INVENTORY) deploy/ansible/postgres_standby.yml

.PHONY: postgres-promote
postgres-promote: ## ADR-1344 §8: promote the warm standby. PROMOTE_MODE=planned, or PROMOTE_MODE=failover FENCED_PRIMARY=<host> after fencing it. Then docs/runbooks/ControlPlaneFailover.md.
	@test -n "$(PROMOTE_MODE)" || (echo "PROMOTE_MODE=planned|failover is required" >&2; exit 2)
	$(ANSIBLE_PLAYBOOK) -i $(ANSIBLE_INVENTORY) deploy/ansible/postgres_promote.yml -e faas_promote_mode=$(PROMOTE_MODE) -e faas_promote_fenced_primary=$(FENCED_PRIMARY)

.PHONY: standby-takeover
standby-takeover: ## ADR-1344 §8: install the staged control-plane files on the promoted standby, before bootstrapping it as the control plane.
	$(ANSIBLE_PLAYBOOK) -i $(ANSIBLE_INVENTORY) deploy/ansible/standby_takeover.yml

.PHONY: bootstrap-fleet-runner
bootstrap-fleet-runner: ## Install the pinned trusted runner. Gets a short-lived registration token via gh or the controller environment.
	@if [ -n "$${FAAS_RUNNER_REGISTRATION_TOKEN:-}" ]; then \
		$(ANSIBLE_PLAYBOOK) -i $(ANSIBLE_INVENTORY) deploy/ansible/fleet_runner.yml; \
	elif command -v gh >/dev/null 2>&1; then \
		FAAS_RUNNER_REGISTRATION_TOKEN="$$(gh api --method POST repos/$${GREGALE_GITHUB_REPO:-poyrazK/faas}/actions/runners/registration-token --jq .token)" \
			$(ANSIBLE_PLAYBOOK) -i $(ANSIBLE_INVENTORY) deploy/ansible/fleet_runner.yml; \
	else \
		echo "FAAS_RUNNER_REGISTRATION_TOKEN is required (or install/authenticate gh on the controller)" >&2; \
		exit 2; \
	fi

.PHONY: ansible-preflight
ansible-preflight: ## Gather and validate peer facts before a role-limited bare-metal bootstrap
	@test -f deploy/ansible/preflight.yml || (echo "deploy/ansible/preflight.yml missing"; exit 1)
	@mkdir -p .cache/ansible
	$(ANSIBLE_PLAYBOOK) -i $(ANSIBLE_INVENTORY) deploy/ansible/preflight.yml

.PHONY: ansible-syntax-check
ansible-syntax-check: ## Validate the bare-metal Ansible playbooks with the production config
	$(ANSIBLE_PLAYBOOK) -i $(ANSIBLE_INVENTORY) deploy/ansible/preflight.yml --syntax-check
	$(ANSIBLE_PLAYBOOK) -i $(ANSIBLE_INVENTORY) deploy/ansible/bootstrap.yml --syntax-check
	$(ANSIBLE_PLAYBOOK) -i $(ANSIBLE_INVENTORY) deploy/ansible/site.yml --syntax-check
	$(ANSIBLE_PLAYBOOK) -i $(ANSIBLE_INVENTORY) deploy/ansible/verify.yml --syntax-check
	$(ANSIBLE_PLAYBOOK) -i $(ANSIBLE_INVENTORY) deploy/ansible/scale_check.yml --syntax-check
	$(ANSIBLE_PLAYBOOK) -i $(ANSIBLE_INVENTORY) deploy/ansible/fleet_runner.yml --syntax-check
	$(ANSIBLE_PLAYBOOK) -i $(ANSIBLE_INVENTORY) deploy/ansible/node_join.yml --syntax-check
	$(ANSIBLE_PLAYBOOK) -i $(ANSIBLE_INVENTORY) deploy/ansible/node_join_control_plane.yml --syntax-check
	$(ANSIBLE_PLAYBOOK) -i $(ANSIBLE_INVENTORY) deploy/ansible/postgres_standby.yml --syntax-check
	$(ANSIBLE_PLAYBOOK) -i $(ANSIBLE_INVENTORY) deploy/ansible/postgres_promote.yml --syntax-check
	$(ANSIBLE_PLAYBOOK) -i $(ANSIBLE_INVENTORY) deploy/ansible/standby_takeover.yml --syntax-check
	$(ANSIBLE_PLAYBOOK) -i $(ANSIBLE_INVENTORY) deploy/ansible/cp_state_restore.yml --syntax-check
	$(ANSIBLE_PLAYBOOK) -i $(ANSIBLE_INVENTORY) deploy/ansible/object_storage_reconcile.yml --syntax-check
	$(ANSIBLE_PLAYBOOK) -i $(ANSIBLE_INVENTORY) deploy/ansible/kernel_patch_reboot.yml --syntax-check

.PHONY: ansible-lint
ansible-lint: ## Lint deploy/ansible at the production profile (config: deploy/ansible/.ansible-lint) — ADR-143
	cd deploy/ansible && ansible-lint --offline --nocolor .

.PHONY: ansible-scale-check
ansible-scale-check: ## Render the example manifest and RUN scale_check.yml (not just --syntax-check) — ADR-143
	test -x ./bin/gregalectl || $(GO) build -o ./bin/gregalectl ./cmd/gregalectl
	rm -rf .cache/ansible-scale-check && ./bin/gregalectl manifest ansible --manifest-file deploy/manifest/examples/splitbox.example.yaml --output-dir $(CURDIR)/.cache/ansible-scale-check
	cd deploy/ansible && $(ANSIBLE_PLAYBOOK) -i $(CURDIR)/.cache/ansible-scale-check/inventory/hosts.ini scale_check.yml

.PHONY: env-contract-check
# Keep both the static delivery-path scanner and the generated contract tests
# behind one target so CI and local verification exercise the same gate.
env-contract-check: ## Every FAAS_* a daemon reads is declared + delivered; docs/ops/env-contract.md in sync — ADR-143
	bash scripts/ci/check_env_contract.sh
	$(GO) test -count=1 ./pkg/daemonunitspec/ -run 'TestEnvContract|TestDaemonsYAML'

.PHONY: verify-fleet
verify-fleet: ## Strict post-activation verification: every required daemon enabled, active, probe-answering; gregalectl doctor — ADR-143
	$(ANSIBLE_PLAYBOOK) -i $(ANSIBLE_INVENTORY) deploy/ansible/verify.yml

.PHONY: object-storage-reconcile
object-storage-reconcile: ## After a PostgreSQL restore: compare the object bucket catalog with each provider, read-only; ACCEPT=1 once findings are handled (ADR 20261025111015)
	$(ANSIBLE_PLAYBOOK) -i $(ANSIBLE_INVENTORY) deploy/ansible/object_storage_reconcile.yml $(if $(ACCEPT),-e faas_object_storage_reconcile_accept=true)

.PHONY: manifest-scale-check
manifest-scale-check: ## Validate manifest/Ansible generation at 1, 10, 100, and 1000 compute nodes
	GREGALE_ANSIBLE_SCALE_CHECK=1 $(GO) test -count=1 -timeout=5m ./pkg/manifest ./cmd/gregalectl -run 'Test(FleetValidateComputeNodeScale|RenderManifestAnsibleFiles_ScaleMatrix)$$'

.PHONY: node-claim-check
node-claim-check: ## Validate checked-in provider-neutral ComputeNodeClaim examples
	@test -x ./bin/gregalectl || $(GO) build -o ./bin/gregalectl ./cmd/gregalectl
	@for f in deploy/claims/*.yaml; do \
	  test -f "$$f" || continue; \
		./bin/gregalectl deploy claim validate --file "$$f"; \
	done
	$(ANSIBLE_PLAYBOOK) -i $(ANSIBLE_INVENTORY) deploy/ansible/node_join.yml --syntax-check
	$(ANSIBLE_PLAYBOOK) -i $(ANSIBLE_INVENTORY) deploy/ansible/node_join_control_plane.yml --syntax-check

.PHONY: tidy
tidy: ## go mod tidy
	$(GO) mod tidy

# Egress policy (spec §11). Source of truth is pkg/netns/policy.go's
# HostPolicy.Render(). The Go-rendered artifact under
# deploy/ansible/roles/nftables/files/policy_nftables.conf is what
# the role-specific bootstrap target ships to the host at
# /etc/nftables.conf when
# ansible_render=true (the default). With the ADR-055 Jinja2
# template active, ansible now DOES render the per-host file
# at bootstrap time, so the committed artifact is the canonical
# default-values render (the cross-check target below pins the
# two against each other).
#
# Per-host rendering (ADR-055): public_iface and masquerade_cidr
# are read from FAAS_PUBLIC_IFACE / FAAS_MASQUERADE_CIDR env vars
# (forwarded by cmd/faas-nft-render). The committed artifact uses
# the package defaults (eth0 + 10.100.0.0/16); a Hetzner compute
# node invokes the binary with the env overrides, captures the
# output, and the ansible template ships THAT to the host.
#
# Commit 2 (Mega-PR-C) moved the Jinja2 template from
# roles/nftables/files/ to roles/nftables/templates/ so ansible's
# `template:` module resolves at deploy time. The artifact path
# stays at the legacy files/ location — the committed static is
# a fallback for operators running `make egress-render` to
# refresh the canonical-default ruleset; ansible renders the
# per-host file at bootstrap directly from templates/.
EGRESS_ARTIFACT := deploy/ansible/roles/nftables/files/policy_nftables.conf
EGRESS_JINJA2 := deploy/ansible/roles/nftables/templates/policy_nftables.conf.j2

.PHONY: egress-render
egress-render: ## (re)generate the host nft ruleset artifact from pkg/netns/policy.go
	@mkdir -p $(dir $(EGRESS_ARTIFACT))
	@$(GO) run ./cmd/faas-nft-render > $(EGRESS_ARTIFACT)
	@echo "wrote $(EGRESS_ARTIFACT)"

# Cross-check (ADR-055 §Cross-check contract). The Go render is
# the source of truth; the Jinja2 template is a per-host
# verifier. Both must produce byte-identical output for the
# default values (eth0 + 10.100.0.0/16). A regression in either
# surface fails the build. The nightly deploy-config workflow runs every row
# (egress-render-matrix, through egress-check); dispatch it on a branch that
# changes either renderer.
#
# Trailing-newline normalization: Go's HostPolicy.Render() ends
# its output with a final `\n` (the closing brace of the
# `table inet faas` block); Jinja2 by default does not emit a
# trailing newline after the same `}`. Both are functionally
# equivalent when fed to `nft -c -f`, so the comparison normalizes
# trailing newlines on both sides to a single canonical form.
# This mirrors what cmd/e2e/sec11_sweep_test.go's
# TestSec11_PerHostEgressTemplating does.
.PHONY: egress-render-cross-check
egress-render-cross-check: ## Cheap Go ↔ Jinja2 byte-equality smoke for the canonical default-local input
	@FAAS_EGRESS_ROW_SELECTOR=default-local bash scripts/egress-render-cross-check.sh $(CURDIR)

# CI matrix (ADR-055): exercise the renderer for a non-default
# public_iface to confirm the substitution path works under the
# test rig. The Jinja2 template is rendered with the same value
# and the two MUST match. This is the load-bearing contract for
# a Hetzner compute node on `ens5`.
#
# Mega-PR-C: the matrix now exercises the overlay + v6 branches
# too. Its rows are the canonical input space the
# Ansible host_vars can carry; a future Hetzner multi-host fleet
# populates overlay_cidrs with the per-box /14 slices and
# masquerade_cidr_v6 with the ULA pool. The script
# `scripts/egress-render-cross-check.sh` is the shared body —
# keeping the row table in one place avoids the cross-check and
# matrix diverging over time.
.PHONY: egress-render-matrix
egress-render-matrix: ## Render + cross-check every row of scripts/egress-render-cross-check.sh
	@bash scripts/egress-render-cross-check.sh $(CURDIR)

.PHONY: egress-check
egress-check: egress-render-matrix ## Cross-check the Go render against the Jinja2 template + nft -c -f if available + bridge-name guard test
	# Post-ADR-055: there is no committed static artifact any more —
	# the Jinja2 template `policy_nftables.conf.j2` is the
	# ansible-side verifier, the Go renderer is the source of truth,
	# and the byte-equality of the two surfaces for the default
	# values is what this gate enforces (delegated to
	# egress-render-matrix via the prerequisite above).
	@bash scripts/egress-render-cross-check_test.sh
	@bash -c 'set -e; status=0; \
	  if command -v nft >/dev/null 2>&1; then \
	    if go run ./cmd/faas-nft-render > /tmp/faas-egress-check.conf && nft -c -f /tmp/faas-egress-check.conf 2>/tmp/faas-egress.stderr; then \
	      echo "egress-check: nft -c -f OK"; \
	    elif grep -Eq "Could not process rule:.*(Operation not permitted|Permission denied)" /tmp/faas-egress.stderr 2>/dev/null; then \
	      echo "egress-check: nft -c -f SKIPPED: kernel sandbox rejected rules (sandboxed CI runner)"; \
	      echo "(Go cross-check + bridge-name guard still run; live kernel check skipped)"; \
	    else \
	      echo "egress-check: nft -c -f FAILED:"; \
	      cat /tmp/faas-egress.stderr; \
	      status=1; \
	    fi; \
	  else \
	    echo "egress-check: nft not on PATH; live kernel check skipped (macOS dev OK)"; \
	  fi; \
	  if go test -count=1 -run TestTenantBridgeMatches ./pkg/netns/... >/dev/null; then \
	    echo "egress-check: bridge-name guard OK"; \
	  else \
	    echo "egress-check: TestTenantBridgeMatches FAILED"; \
	    status=1; \
	  fi; \
	  exit $$status'

.PHONY: clean
clean: ## Remove build artifacts
	rm -rf $(BINDIR)

# M5+ Postgres/sqlc tooling. The pgx-backed Store applies migrations on
# startup (goose.SetBaseFS over migrations.FS); sqlc.yaml is committed for
# the day sqlc is available in the build environment (pganalyze/pg_query_go
# currently fails to compile on macOS SDKs — tracked separately).
# sqlc install path. CI drops the tarball at $$HOME/.local/sqlc/bin/sqlc
# (see .github/workflows/ci.yml `install sqlc` step); the same path is
# the local-dev convention so make sqlc-check works without a `go
# install` round-trip and compiling sqlc's large dependency tree.
SQLC         ?= $(HOME)/.local/sqlc/bin/sqlc
# Bumped from v1.27.0 (IAM-3) — v1.27.0's pg_query_go cgo clashes with
# the macOS SDK strchrnul declaration and `go install` fails on this
# host. v1.31.1 ships a fixed pg_query_go. Generated output for the
# existing queries + the IAM-3 additions is byte-identical to what
# v1.27.0 would have produced (verified by sqlc-check passing).
SQLC_VER     ?= v1.31.1
# Mirror the CI workflow pin; never bump one without the other. The
# Makefile falls back to `go install` (where the host Go permits) when
# the tarball download is unreachable (offline dev box). The local
# path resolves to GOPATH/bin/sqlc on those hosts.
# Note: tag is /v$(SQLC_VER)/ (SQLC_VER already starts with v), but the
# asset name drops the `v` prefix (sqlc_1.31.1_linux_amd64.tar.gz, not
# sqlc_v1.31.1_...) — matches CI's SQLC_TARBALL="sqlc_${SQLC_VERSION}_linux_amd64.tar.gz"
# pattern (SQLC_VERSION="1.31.1", no v prefix).
SQLC_URL     ?= https://github.com/sqlc-dev/sqlc/releases/download/$(SQLC_VER)/sqlc_$(patsubst v%,%,$(SQLC_VER))_linux_amd64.tar.gz

.PHONY: sqlc
sqlc: ## Install sqlc at the pinned version (idempotent)
	@set -e; if command -v $(SQLC) >/dev/null 2>&1; then \
	  $(SQLC) version 2>&1 | grep -q $(SQLC_VER) && { echo "sqlc $(SQLC_VER) installed"; exit 0; }; \
	fi; \
	mkdir -p "$(HOME)/.local/sqlc/bin"; \
	tar_path="$$(mktemp)"; \
	if command -v curl >/dev/null 2>&1; then \
	  curl --fail --silent --show-error --location --output "$$tar_path" "$(SQLC_URL)" || { \
	    echo "make sqlc: curl download failed; falling back to go install" >&2; \
	    GOFLAGS='' GOBIN="$$(go env GOPATH)/bin" go install github.com/sqlc-dev/sqlc/cmd/sqlc@$(SQLC_VER); \
	    exit 0; \
	  }; \
	else \
	  GOFLAGS='' GOBIN="$$(go env GOPATH)/bin" go install github.com/sqlc-dev/sqlc/cmd/sqlc@$(SQLC_VER); \
	  exit 0; \
	fi; \
	tar --extract --gzip --file "$$tar_path" --directory "$$(dirname $$tar_path)"; \
	cp "$$(dirname $$tar_path)/sqlc" "$(HOME)/.local/sqlc/bin/sqlc"; \
	chmod +x "$(HOME)/.local/sqlc/bin/sqlc"; \
	echo "sqlc $(SQLC_VER) installed at $(HOME)/.local/sqlc/bin/sqlc"

.PHONY: sqlc-generate
sqlc-generate: sqlc ## (re)generate every SQLC package from its queries and schema
	$(SQLC) generate

.PHONY: sqlc-check
sqlc-check: sqlc ## CI gate: verify checked-in sqlc output matches what would be regenerated
	@set -e; tmp=$$(mktemp -d); \
	  trap 'rm -rf "$$tmp"' EXIT; \
	  mkdir -p "$$tmp/pkg/productemail" "$$tmp/pkg/datapipeline" "$$tmp/pkg/state" "$$tmp/pkg/db" "$$tmp/pkg/managedpostgres/connectionfence" "$$tmp/pkg/managedpostgres/copyinventory" "$$tmp/pkg/managedpostgres/copyroles" "$$tmp/pkg/managedpostgres/copydatabases" "$$tmp/pkg/managedpostgres/copycontents" "$$tmp/pkg/managedpostgres/credentialdelivery"; \
	  cp pkg/datapipeline/queries.sql pkg/datapipeline/schema.sql pkg/datapipeline/catalog_schema.sql "$$tmp/pkg/datapipeline/"; \
	  mkdir -p "$$tmp/pkg/connectioncapacity"; \
	  cp pkg/connectioncapacity/queries.sql pkg/connectioncapacity/schema.sql "$$tmp/pkg/connectioncapacity/"; \
	  cp sqlc.yaml schema.sql "$$tmp/"; \
	  mkdir -p "$$tmp/pkg/agentmcp/mcpdb"; \
	  cp pkg/agentmcp/mcpdb/queries.sql "$$tmp/pkg/agentmcp/mcpdb/"; \
	  mkdir -p "$$tmp/pkg/apid/mailoutbox"; \
	  cp pkg/apid/mailoutbox/queries.sql pkg/apid/mailoutbox/schema.sql "$$tmp/pkg/apid/mailoutbox/"; \
	  mkdir -p "$$tmp/pkg/internalmail"; \
	  cp pkg/internalmail/queries.sql pkg/internalmail/retention_queries.sql pkg/internalmail/operations_queries.sql pkg/internalmail/domain_queries.sql pkg/internalmail/control_queries.sql pkg/internalmail/producer_queries.sql pkg/internalmail/timing_queries.sql pkg/internalmail/pacing_queries.sql pkg/internalmail/relay_health_queries.sql pkg/internalmail/reputation_queries.sql pkg/internalmail/event_feed_queries.sql pkg/internalmail/producer_scheduler_queries.sql pkg/internalmail/producer_lifecycle_queries.sql pkg/internalmail/encryption_queries.sql pkg/internalmail/suppression_queries.sql pkg/internalmail/recovery_queries.sql pkg/internalmail/schema.sql "$$tmp/pkg/internalmail/"; \
	  cp pkg/productemail/queries.sql pkg/productemail/schema.sql "$$tmp/pkg/productemail/"; \
	  mkdir -p "$$tmp/pkg/mcpmanagement/statepg"; \
	  cp pkg/mcpmanagement/statepg/queries.sql pkg/mcpmanagement/statepg/schema.sql "$$tmp/pkg/mcpmanagement/statepg/"; \
	  mkdir -p "$$tmp/pkg/ci/db"; \
	  cp pkg/ci/db/*.sql "$$tmp/pkg/ci/db/"; \
	  for source_package in pkg/state/toolpublicationdb pkg/referrals pkg/apid/support pkg/edgecert/certpg pkg/signd/signpg pkg/secretd/secretpg pkg/neond/neondpg pkg/releasehistory pkg/state/accountrisk pkg/state/signupfacts pkg/state/docsfeedback pkg/state/abusestrikes pkg/state/supportgrants pkg/state/realtimettl pkg/state/realtimebulk pkg/state/livekeys pkg/state/agents pkg/state/tenantconnections pkg/state/market pkg/state/webagents pkg/state/agentcontexts pkg/state/dataapiusage pkg/state/dataapimcp pkg/state/dataapibudget pkg/state/orgaccess pkg/state/resourceownership pkg/state/orgmoves pkg/state/envchanges pkg/state/appquota pkg/state/applabels pkg/state/resourcelabels pkg/state/scenariopg pkg/state/scenariopgfault pkg/state/scenarioobj pkg/rehearsalpg/runtime pkg/managedpostgres/credentialprobe pkg/tasktoolbinding/probedb; do \
	    mkdir -p "$$tmp/$$source_package"; \
	    cp "$$source_package/queries.sql" "$$source_package/schema.sql" "$$tmp/$$source_package/"; \
	  done; \
	  mkdir -p "$$tmp/pkg/s3replication"; \
	  cp pkg/s3replication/backfill_queries.sql pkg/s3replication/qualification_queries.sql pkg/s3replication/metrics_queries.sql pkg/s3replication/work_queries.sql pkg/s3replication/audit_queries.sql pkg/s3replication/repair_queries.sql "$$tmp/pkg/s3replication/"; \
	  cp pkg/state/*queries.sql "$$tmp/pkg/state/"; \
	  cp pkg/state/event*_queries.sql pkg/state/entity_outbox_delivery_queries.sql "$$tmp/pkg/state/"; \
	  cp pkg/state/binding_verification_run_queries.sql pkg/state/project_binding_verification_run_queries.sql pkg/state/queue_binding_canary_queries.sql pkg/state/project_release_staging_queries.sql "$$tmp/pkg/state/"; \
	  cp pkg/db/migration_recovery_queries.sql "$$tmp/pkg/db/"; \
	  cp pkg/managedpostgres/connectionfence/queries.sql pkg/managedpostgres/connectionfence/bootstrap.sql pkg/managedpostgres/connectionfence/schema.sql "$$tmp/pkg/managedpostgres/connectionfence/"; \
	  cp pkg/managedpostgres/copyinventory/queries.sql pkg/managedpostgres/copyinventory/schema.sql "$$tmp/pkg/managedpostgres/copyinventory/"; \
	  cp pkg/managedpostgres/copyroles/queries.sql pkg/managedpostgres/copyroles/memberships.sql pkg/managedpostgres/copyroles/schema.sql "$$tmp/pkg/managedpostgres/copyroles/"; \
	  cp pkg/managedpostgres/copycontents/queries.sql pkg/managedpostgres/copycontents/schema.sql "$$tmp/pkg/managedpostgres/copycontents/"; \
	  cp pkg/managedpostgres/copydatabases/queries.sql pkg/managedpostgres/copydatabases/maintenance.sql pkg/managedpostgres/copydatabases/verification.sql pkg/managedpostgres/copydatabases/verification_retries.sql pkg/managedpostgres/copydatabases/schema.sql "$$tmp/pkg/managedpostgres/copydatabases/"; \
	  cp pkg/managedpostgres/credentialdelivery/probe_queries.sql pkg/managedpostgres/credentialdelivery/probe_schema.sql "$$tmp/pkg/managedpostgres/credentialdelivery/"; \
	  mkdir -p "$$tmp/pkg/e2etest/migrationprobe"; \
	  cp pkg/e2etest/migrationprobe/queries.sql pkg/e2etest/migrationprobe/schema.sql "$$tmp/pkg/e2etest/migrationprobe/"; \
	  mkdir -p "$$tmp/pkg/managedpostgres/connectioncapacity"; \
	  cp pkg/managedpostgres/connectioncapacity/queries.sql pkg/managedpostgres/connectioncapacity/schema.sql "$$tmp/pkg/managedpostgres/connectioncapacity/"; \
	  (cd "$$tmp" && $(SQLC) generate); \
	  for package in pkg/agentmcp/mcpdb pkg/s3replication/backfilldb pkg/s3replication/qualificationdb pkg/s3replication/metricsdb pkg/s3replication/workdb pkg/state/toolpublicationdb pkg/state/responsecachepublicationdb pkg/state/postgresdatabasetaskdb pkg/referrals/sqlc pkg/state/accountrisk/sqlc pkg/state/signupfacts/sqlc pkg/state/docsfeedback/sqlc pkg/state/abusestrikes/sqlc pkg/state/supportgrants/sqlc pkg/apid/support/sqlc pkg/edgecert/certpg/sqlc pkg/signd/signpg/sqlc pkg/secretd/secretpg/sqlc pkg/apid/mailoutbox/sqlc pkg/releasehistory/sqlc pkg/internalmail/sqlc pkg/productemail/sqlc pkg/mcpmanagement/statepg/sqlc pkg/ci/db/sqlc pkg/state/realtimettl/sqlc pkg/state/realtimebulk/sqlc pkg/state/livekeys/sqlc pkg/state/agents/sqlc pkg/state/tenantconnections/sqlc pkg/state/market/sqlc pkg/state/webagents/sqlc pkg/state/agentcontexts/sqlc pkg/state/dataapibudget/sqlc pkg/state/orgaccess/sqlc pkg/state/envchanges/sqlc pkg/state/resourceownership/sqlc pkg/state/appquota/sqlc pkg/state/scenariopg/sqlc pkg/state/scenariopgfault/sqlc pkg/state/scenarioobj/sqlc pkg/rehearsalpg/runtime/sqlc pkg/state/sqlc pkg/db/migrationsqlc pkg/managedpostgres/connectionfence/sqlc pkg/managedpostgres/copyinventory/sqlc pkg/managedpostgres/copyroles/sqlc pkg/managedpostgres/copydatabases/sqlc pkg/managedpostgres/copycontents/sqlc pkg/managedpostgres/credentialdelivery/sqlc pkg/managedpostgres/credentialprobe/sqlc pkg/tasktoolbinding/probedb pkg/managedpostgres/connectioncapacity/sqlc pkg/connectioncapacity/sqlc pkg/datapipeline/sqlc pkg/e2etest/migrationprobe/sqlc; do \
	    diff -r "$$package" "$$tmp/$$package" || \
	      { echo "sqlc-check: generated $$package is out of sync; run 'make sqlc-generate' and commit the diff"; exit 1; }; \
	  done
	@echo "sqlc-check: OK"

.PHONY: migrate-up
migrate-up: ## Apply all pending migrations against $DATABASE_URL (idempotent)
	@command -v psql >/dev/null 2>&1 || (echo "psql not on PATH"; exit 1)
	@test -n "$$DATABASE_URL" || (echo "DATABASE_URL not set"; exit 1)
	@go run ./cmd/migrate

# schema.sql is the merged source-of-truth schema sqlc consumes. sqlc
# v1.27.0 does not merge `create table if not exists` statements across
# migration files, so pointing sqlc at migrations/ diverges from the live
# schema wherever a migration adds columns to an existing table. Idempotent:
# re-running produces byte-identical output (verified by the deterministic
# `pg_dump -s` output against an unchanged schema).
#
# The Go binary at cmd/schema-dump owns the flow: open pool, apply
# migrations via db.MigrateUp, shell to pg_dump -s, strip pg_dump version
# noise with compiled regexes (cmd/schema-dump/main_test.go::TestStripNoise).
# Putting it behind os/exec means failure modes (pg_dump missing, DSN
# invalid, regex mismatch) surface with explicit Go errors instead of
# opaque sed exit codes. DATABASE_URL must be set; pg_dump must be on
# PATH.
.PHONY: schema-dump
schema-dump: ## Regenerate schema.sql from a live Postgres (source of truth for sqlc)
	@command -v pg_dump >/dev/null 2>&1 || (echo "pg_dump not on PATH; install postgresql-client"; exit 1)
	@$(GO) run ./cmd/schema-dump -o schema.sql

# OpenAPI spec gate. The spec is the source of truth for documentation;
# the code is the source of truth for behavior. The gate is the bridge —
# `make spec-check` fails the PR if anything drifts.
#
# Mirrors the `proto-check` / `sqlc-check` / `egress-check` pattern: a
# checked-in artifact + a regenerate-and-diff verification. The vacuum
# binary is pinned via `go install …@v0.29.10` (same pattern as
# `protoc-gen-go@v1.36.11` and `sqlc@v1.27.0`).
#
# `pkg/apid/openapi.yaml` is a generated copy of `api/openapi.yaml` used
# by `//go:embed` (go:embed only resolves inside the package directory).
# The copy is checked in so the binary is self-contained at build time;
# `make spec-check` regenerates it AND asserts the working tree is clean
# so a missed copy fails CI rather than silently shipping stale bytes.
VACUUM     := $(or $(GOBIN),$(shell go env GOPATH)/bin)/vacuum
VACUUM_VER := v0.29.10
SPEC       := api/openapi.yaml
SPEC_EMBED := pkg/apid/openapi.yaml
VACUUM_RULES := api/vacuum.yaml

.PHONY: spec-install
spec-install: ## Install vacuum at the pinned version (idempotent)
	# CI installs vacuum in its own workflow step (ci.yml) and appends its
	# bin dir to $GITHUB_PATH, so `vacuum` resolves on PATH in the next
	# step. Locally, `make spec-check` first-run will fall through to
	# `go install` if vacuum isn't on PATH yet. Each line is its own shell
	# statement so this guard stays bash -e safe.
	@if command -v vacuum >/dev/null 2>&1; then \
	  vacuum version 2>&1 | grep -q "$(patsubst v%,%,$(VACUUM_VER))" && { echo "vacuum $(VACUUM_VER) installed"; exit 0; }; \
	fi; \
	GOFLAGS='' GOBIN=$(or $(GOBIN),$(shell go env GOPATH)/bin) go install github.com/daveshanley/vacuum@$(VACUUM_VER)

.PHONY: spec-sync
spec-sync: ## Sync the //go:embed copy of the spec from api/openapi.yaml
	@cmp -s $(SPEC) $(SPEC_EMBED) || cp $(SPEC) $(SPEC_EMBED)
	@echo "spec-sync: $(SPEC_EMBED) matches $(SPEC)"

.PHONY: spec-lint
spec-lint: spec-install ## vacuum lint (style + rules) on the OpenAPI spec
	@vacuum lint -r $(VACUUM_RULES) $(SPEC)

.PHONY: spec-check
spec-check: spec-install spec-lint spec-sync denylist-md subprocessor-md pricing-md error-codes-md docs-links-check ## CI gate: vacuum lint + AST parity + generated docs drift (runs in PR CI)
	# No -race: the AST tests are pure CPU (no I/O, no goroutines). -race
	# would double the wall time without adding signal.
	@$(GO) test -count=1 -run TestSpecCompliance ./scripts/ci/speccompliance
	@git diff --exit-code -- $(SPEC) $(SPEC_EMBED) $(VACUUM_RULES) docs/denylist.md docs/egress-denylist.md docs/compliance/subprocessors.md docs/plans.md docs/error-codes.md || \
	  (echo "spec-check: drift (spec or generated docs) — re-run 'make spec-check' or hand-fix to match"; exit 1)
	@echo "spec-check: OK"

.PHONY: images-lock-check
images-lock-check: ## CI gate: every images/*.Dockerfile FROM is digest-pinned via images/Dockerfile.lock (issue #197 B3.5 + B3.6)
	# Two pure-stdlib Python scripts (no install) run the gate:
	#   1. images_lock_check.py        — lock -> Dockerfile direction
	#                                    (entry exists, digest is real
	#                                    not REPLACE_ME, Dockerfile line
	#                                    matches `pinned_in_dockerfile`).
	#   2. audit_dockerfile_froms.py   — Dockerfile -> lock direction
	#                                    (every non-scratch FROM is
	#                                    either digest-pinned or covered
	#                                    by the lock; bare tags fail).
	# A failed images-lock-update leaves REPLACE_ME in the lock; the
	# gate stops the PR before it reaches main. Operator runs
	# `make images-lock-update` to resolve the real digests.
	@python3 scripts/ci/images_lock_check.py
	@python3 scripts/ci/audit_dockerfile_froms.py
	@echo "images-lock-check: OK"

.PHONY: images-lock-update
images-lock-update: ## Operator-only: resolve current registry digests, update Dockerfile.lock + FROM lines (issue #197 B3.5 + B3.6)
	# Skipped here on purpose — the resolver needs `crane` (or
	# `docker buildx imagetools inspect`) and registry credentials
	# the CI runner doesn't have. The operator runs the resolver
	# locally once at PR-merge time:
	#   python3 scripts/ci/images_lock_update.py --repo-root .
	# The script rewrites BOTH images/Dockerfile.lock (the source of
	# truth) and the matching `FROM ...@sha256:` line in each
	# Dockerfile. The CI gate above then accepts the PR.
	@echo "images-lock-update: not implemented in CI; run scripts/ci/images_lock_update.py locally"

.PHONY: denylist-md
denylist-md: ## Regenerate docs/denylist.md (operators) and docs/egress-denylist.md (customers) from the shared egress catalog
	# Pure-Go generator — no template strings, no timestamps. Deterministic
	# order (v4 by prefix asc, v6 by prefix asc, SMTP by port asc) so the
	# git diff stays reviewable.
	@$(GO) run ./cmd/denylist-md > docs/denylist.md
	@$(GO) run ./cmd/denylist-md -customer > docs/egress-denylist.md
	@echo "denylist-md: docs/denylist.md and docs/egress-denylist.md regenerated"

.PHONY: subprocessor-md
subprocessor-md: ## Regenerate docs/compliance/subprocessors.md from docs/compliance/subprocessors.json
	# Pure-Go generator — same shape as denylist-md. Enforces the DPA §7
	# 30-day notice window: any sub-processor entry with an effective_date
	# younger than notice_published_at + 30d fails the run. Order: by id
	# ascending so the diff stays reviewable.
	@$(GO) run ./cmd/subprocessor-md > docs/compliance/subprocessors.md
	@echo "subprocessor-md: docs/compliance/subprocessors.md regenerated"

.PHONY: capabilities-md
capabilities-md: ## Regenerate the API-hosting capability matrix from the product registry
	@$(GO) run ./cmd/capabilities-md > docs/capabilities.md
	@echo "capabilities-md: docs/capabilities.md regenerated"

.PHONY: capabilities-check
capabilities-check: ## Verify the product capability registry and generated matrix are in sync
	@$(GO) run ./cmd/capabilities-md > /tmp/faas-capabilities.md
	@cmp -s /tmp/faas-capabilities.md docs/capabilities.md || (echo "docs/capabilities.md is stale; run 'make capabilities-md'"; diff -u docs/capabilities.md /tmp/faas-capabilities.md || true; exit 1)
	@echo "capabilities-check: OK"

.PHONY: capability-coverage-check
capability-coverage-check: ## CI gate: every customer entry point maps to a row of docs/ga-capability-inventory.md (ADR-20261023115741)
	@python3 -I scripts/ga/capability_coverage_test.py
	@python3 -I scripts/ga/capability_coverage.py
	@python3 -I scripts/ci/require_capabilities_test.py

.PHONY: sdk-spec
sdk-spec: ## Regenerate sdk/openapi.yaml, the GA and beta spec the SDKs are generated from (ADR-20261023115741)
	@$(GO) run ./cmd/sdk-spec > sdk/openapi.yaml
	@echo "sdk-spec: sdk/openapi.yaml regenerated; run 'make sdk-gen-node sdk-gen-python'"

.PHONY: sdk-spec-check
sdk-spec-check: ## Verify sdk/openapi.yaml matches api/openapi.yaml and the product catalog
	@$(GO) run ./cmd/sdk-spec > /tmp/faas-sdk-openapi.yaml
	@cmp -s /tmp/faas-sdk-openapi.yaml sdk/openapi.yaml || (echo "sdk/openapi.yaml is stale; run 'make sdk-spec' and regenerate the SDKs"; exit 1)
	@echo "sdk-spec-check: OK"

.PHONY: standards-md
standards-md: ## Regenerate the standards compatibility matrix from the standards registry
	@$(GO) run ./cmd/standards-md > docs/standards.md
	@echo "standards-md: docs/standards.md regenerated"

.PHONY: standards-check
standards-check: ## Verify the standards registry and generated matrix are in sync
	@$(GO) run ./cmd/standards-md > /tmp/faas-standards.md
	@cmp -s /tmp/faas-standards.md docs/standards.md || (echo "docs/standards.md is stale; run 'make standards-md'"; diff -u docs/standards.md /tmp/faas-standards.md || true; exit 1)
	@echo "standards-check: OK"

.PHONY: standards-conformance
standards-conformance: ## Validate AsyncAPI and verify standards evidence references
	@$(GO) run ./cmd/standards-conformance

.PHONY: standards-contract-check
standards-contract-check: ## Run official-schema and SDK interoperability checks for event/trace contracts
	@$(GO) test -count=1 -run 'Test(AsyncAPI|OTLPHTTPConformance|CloudEvents|Webhook_Dispatch_CloudEventsStructured)' ./pkg/productstandards ./pkg/gateway ./pkg/events ./pkg/webhookout

.PHONY: focus-contract-check
focus-contract-check: ## Check FOCUS invoice projection, refresh, ownership, and CLI operations
	@$(GO_TEST) -count=1 -run '^TestFOCUS|^TestInactiveAccount_CanStillPay$$' ./pkg/focus/... ./pkg/api ./pkg/apid/apidserver ./cmd/gregale
	@$(GO) test -count=1 -run '^TestInvoiceSnapshot|^TestInvoiceRefresh|^TestMemInvoiceRefresh|^TestMemInvoiceDetails|^TestMemInvoiceLifecycle|^TestInvoiceDetailsValidation' ./pkg/billing ./pkg/billing/stripe ./pkg/billing/paddle ./pkg/billing/polar ./pkg/state

.PHONY: pricing-md
pricing-md: ## Regenerate customer plan/pricing page from api limits
	@$(GO) run ./cmd/pricing-md > docs/plans.md
	@echo "pricing-md: docs/plans.md regenerated"

.PHONY: error-codes-md
error-codes-md: ## Regenerate docs/error-codes.md, the customer error code reference, from the problems the API builds
	# Codes of unpublished areas are listed in docs/error-codes-unpublished.txt.
	@$(GO) run ./cmd/errorcodes-md > docs/error-codes.md.tmp && mv docs/error-codes.md.tmp docs/error-codes.md || (rm -f docs/error-codes.md.tmp; exit 1)
	@echo "error-codes-md: docs/error-codes.md regenerated"

.PHONY: pricing-check
pricing-check: ## Verify generated customer pricing is in sync
	@$(GO) run ./cmd/pricing-md > /tmp/faas-plans.md
	@cmp -s /tmp/faas-plans.md docs/plans.md || (echo "docs/plans.md is stale; run 'make pricing-md'"; diff -u docs/plans.md /tmp/faas-plans.md || true; exit 1)
	@echo "pricing-check: OK"

.PHONY: docs-links-check
docs-links-check: ## Verify every Gregale docs URL maps to a customer page source
	@$(GO) run ./cmd/docs-links-check
	@python3 scripts/ops/check_live_docs_test.py

.PHONY: docs-commands-check
docs-commands-check: ## Verify every gregale command in the customer docs runs as written, in the command tree's names
	@$(GO) test -count=1 -run '^(TestDocsCommandsRunAsWritten|TestDocsSpellCommandsInTheTree)$$' ./cmd/gregale

.PHONY: docs-live-check
docs-live-check: ## Verify deployed docs headings and require real 404s (DOCS_BASE_URL optional)
	@python3 scripts/ops/check_live_docs.py $(if $(DOCS_BASE_URL),--base-url "$(DOCS_BASE_URL)")

.PHONY: api-hosting-contract-check
api-hosting-contract-check: ## Run the metal-free API framework fixture contract
	@$(GO) run ./cmd/api-hosting-contract

.PHONY: api-hosting-scorecard-check
api-hosting-scorecard-check: ## Validate API-hosting release targets and evidence locators
	@$(GO) run ./cmd/api-hosting-scorecard

.PHONY: sdk-check
sdk-check: ## CI gate: every OpenAPI route has a typed SDK method on pkg/api.Client
	# Pure-read AST/YAML diff (no I/O, no goroutines), so the recipe
	# mirrors spec-check's shape exactly. The script exits 1 when a
	# spec route has no SDK method; warnings about extra SDK helpers
	# (List*All, ExportAccount) are non-fatal so adding helpers
	# ahead of spec work isn't blocked.
	@$(GO) run ./cmd/sdk-coverage

.PHONY: object-storage-qualify
object-storage-qualify: ## Operator-only: run the opt-in live object-storage provider qualification
	@FAAS_OBJECT_STORAGE_LIVE_TEST=1 $(GO) test ./pkg/objectstorage -run '^TestLiveProviderQualification$$' -count=1 -v

.PHONY: object-storage-download-qualify
object-storage-download-qualify: ## Operator-only: record live verified-download qualification for one backend
	@python3 scripts/ops/s3_download_qualification.py record --go "$(GO)" \
		--config "$${FAAS_OBJECT_STORAGE_CONFIG:?set the isolated qualification config}" \
		--backend "$${FAAS_OBJECT_STORAGE_TEST_BACKEND:?set the backend ID}" \
		--region "$${FAAS_OBJECT_STORAGE_TEST_REGION:?set the backend region}" \
		--evidence-dir "$${GREGALE_S3_DOWNLOAD_EVIDENCE_DIR:?set the evidence directory}"

.PHONY: object-storage-download-preflight
object-storage-download-preflight: ## Read-only: check the candidate registry for matching live download qualification
	@python3 scripts/ops/s3_download_qualification.py check \
		--config "$${GREGALE_S3_RELEASE_CONFIG:?set the candidate storage registry}" \
		--commit "$${GREGALE_S3_RELEASE_COMMIT:?set the candidate release commit}" \
		--evidence-dir "$${GREGALE_S3_DOWNLOAD_EVIDENCE_DIR:?set the evidence directory}"

.PHONY: object-storage-gateway-smoke
object-storage-gateway-smoke: ## Operator-only: exercise s3.gregale.dev and delete all temporary data
	@deploy/scripts/s3-gateway-smoke.sh

.PHONY: object-storage-release-preflight
object-storage-release-preflight: ## Read-only gate for object-storage config and compute-binding routes
	@deploy/scripts/object-storage-release-preflight.sh

.PHONY: disposable-execution-release-smoke
disposable-execution-release-smoke: ## Operator-only: compare disposable-runs capability with a production run
	@deploy/scripts/disposable-execution-release-smoke.sh

.PHONY: managed-postgres-qualify
managed-postgres-qualify: ## Operator-only: run the explicit staging managed PostgreSQL provider qualification
	@$(GO) run ./cmd/managed-postgres-qualify

.PHONY: managed-postgres-qualify-verify
managed-postgres-qualify-verify: ## Operator-only: verify a saved staging managed PostgreSQL qualification approval
	@$(GO) run ./cmd/managed-postgres-qualify --verify

.PHONY: sdk-gen-node
sdk-gen-node: ## Regenerate sdk/node/src/generated from api/openapi.yaml
	@cd sdk/node && npm run gen

.PHONY: sdk-gen-node-check
sdk-gen-node-check: ## Regenerate + assert clean diff (CI's `sdk-gen-node` job)
	@cd sdk/node && npm run gen:check

.PHONY: sdk-gen-node-twice
sdk-gen-node-twice: ## Determinism check: regen twice, must produce zero diff
	@cd sdk/node && npm run gen:check
	@cd sdk/node && npm run gen:check
	@echo "sdk-gen-node-twice: OK"

.PHONY: sdk-smoke-node
sdk-smoke-node: ## Build fakeapid fixture + run Node SDK smoke test
	@cd sdk/fakeapid && go build -o bin/fakeapid .
	@cd sdk/node && npm ci && npm run test:smoke

.PHONY: terraform-provider-check
terraform-provider-check: ## Build and test the Terraform/OpenTofu provider module
	@cd terraform-provider-gregale && go test ./...
	@echo "terraform-provider-check: OK"

.PHONY: sdk-unit-node
sdk-unit-node: ## Run Node SDK unit tests (no fixture required)
	@cd sdk/node && npm ci && npm run test:unit

.PHONY: data-api-check data-api-acceptance data-api-packaging-check data-api-browser-acceptance
data-api-check: ## Runtime and typed application client unit checks
	@bash scripts/test-data-api.sh

data-api-acceptance: ## Disposable PostgreSQL/PostgREST application API acceptance
	@bash scripts/test-data-api.sh --integration

.PHONY: data-api-load-check data-api-load-verify
data-api-load-check: ## Portable Data API load verifier bounds, evidence and failure contracts
	@node --test tests/data-api/load/*.test.mjs

data-api-load-verify: ## Concurrent REST/RPC and recovery checks on a disposable local PostgreSQL fixture
	@bash scripts/test-data-api-load.sh

data-api-browser-acceptance: ## Real browser CORS acceptance with disposable PostgreSQL
	@DATA_API_BROWSER_REQUIRED=1 bash scripts/test-data-api.sh --integration

data-api-packaging-check: ## Reproducible CLI/SDK bundle and fresh starter installation
	@bash scripts/test-data-api-packaging.sh

.PHONY: test-auth-app
test-auth-app: ## Application Auth template and @gregale/auth SDK unit tests (ADR-1190); needs Node 22+ and npm
	@scratch="$$(mktemp -d)" && trap 'rm -rf "$$scratch"' EXIT && \
	  cp -R cmd/gregale/templates/auth "$$scratch/template" && (cd "$$scratch/template" && npm ci --ignore-scripts --no-audit --no-fund >/dev/null && npm test) && \
	  cp -R sdk/auth "$$scratch/sdk" && rm -rf "$$scratch/sdk/dist" "$$scratch/sdk/node_modules" && (cd "$$scratch/sdk" && npm ci --ignore-scripts --no-audit --no-fund >/dev/null && npm test)

.PHONY: test-analytics-browser
test-analytics-browser: ## @gregale/analytics-browser (ADR-20261220100138 §8) unit tests; needs Node 22+ and npm
	@cd sdk/analytics-browser && npm ci --ignore-scripts --no-audit --no-fund >/dev/null && npm test

.PHONY: test-issues-browser
test-issues-browser: ## @gregale/issues-browser (ADR-20261230093736) unit tests; needs Node 22+ and npm
	@cd sdk/issues-browser && npm ci --ignore-scripts --no-audit --no-fund >/dev/null && npm test

.PHONY: test-agents-sandbox
test-agents-sandbox: ## @gregale/agents-sandbox (OpenAI Agents SDK backend, ADR-20261027090013 §8) unit tests; needs Node 22+ and npm
	@cd sdk/agents-sandbox && npm ci --ignore-scripts --no-audit --no-fund >/dev/null && npm test

.PHONY: test-sandbox-e2b
test-sandbox-e2b: ## @gregale/sandbox-e2b (E2B-compatible client, ADR-20261027090013 §12) unit tests; needs Node 22+ and npm
	@cd sdk/sandbox-e2b && npm ci --ignore-scripts --no-audit --no-fund >/dev/null && npm test

.PHONY: test-sandbox-e2b-python
test-sandbox-e2b-python: ## gregale-sandbox-e2b (E2B-compatible Python client, ADR-20261027090013 §12) unit tests; needs Python 3.12+, no packages
	@cd sdk/sandbox-e2b-python && PYTHONDONTWRITEBYTECODE=1 PYTHONPATH=src python3 -m unittest discover -s tests

.PHONY: test-langchain-gregale
test-langchain-gregale: ## langchain-gregale (Deep Agents sandbox backend, ADR-20261027090013 §12) unit tests against the pinned Deep Agents; needs Python 3.12+ and network for pip
	@cd sdk/langchain-gregale && { [ -x .venv/bin/python ] || python3 -m venv .venv; } && \
	  .venv/bin/pip install -q --disable-pip-version-check -r requirements-test.txt && \
	  PYTHONDONTWRITEBYTECODE=1 PYTHONPATH=src:../sandbox-e2b-python/src .venv/bin/python -m unittest discover -s tests

.PHONY: test-openai-agents-gregale
test-openai-agents-gregale: ## openai-agents-gregale (OpenAI Agents SDK sandbox client for Python, ADR-20261027090013 §12) unit tests against the pinned openai-agents; needs Python 3.12+ and network for pip
	@cd sdk/openai-agents-gregale && { [ -x .venv/bin/python ] || python3 -m venv .venv; } && \
	  .venv/bin/pip install -q --disable-pip-version-check -r requirements-test.txt && \
	  PYTHONDONTWRITEBYTECODE=1 PYTHONPATH=src:../sandbox-e2b-python/src .venv/bin/python -m unittest discover -s tests

.PHONY: test-mastra-sandbox
test-mastra-sandbox: ## @gregale/mastra-sandbox (Mastra workspace sandbox, ADR-20261027090013 §12) unit tests against the pinned @mastra/core; needs Node 22.13+ and npm
	@cd sdk/sandbox-e2b && npm ci --ignore-scripts --no-audit --no-fund >/dev/null && npm run build >/dev/null
	@cd sdk/mastra-sandbox && npm ci --ignore-scripts --no-audit --no-fund >/dev/null && npm test

.PHONY: test-acp-gregale
test-acp-gregale: ## acp-gregale (Agent Client Protocol agents in a session, ADR-20261027090013 §12) unit tests against the pinned agent-client-protocol; needs Python 3.12+ and network for pip
	@cd sdk/acp-gregale && { [ -x .venv/bin/python ] || python3 -m venv .venv; } && \
	  .venv/bin/pip install -q --disable-pip-version-check -r requirements-test.txt && \
	  PYTHONDONTWRITEBYTECODE=1 PYTHONPATH=src:../sandbox-e2b-python/src .venv/bin/python -m unittest discover -s tests

.PHONY: test-harbor-gregale
test-harbor-gregale: ## harbor-gregale (Harbor eval environment, ADR-20261027090013 §12) unit tests against the pinned Harbor; needs Python 3.12+ and network for pip
	@cd sdk/harbor-gregale && { [ -x .venv/bin/python ] || python3 -m venv .venv; } && \
	  .venv/bin/pip install -q --disable-pip-version-check -r requirements-test.txt && \
	  PYTHONDONTWRITEBYTECODE=1 PYTHONPATH=src:../sandbox-e2b-python/src .venv/bin/python -m unittest discover -s tests

.PHONY: test-verifiers-gregale
test-verifiers-gregale: ## verifiers-gregale (verifiers RL runtime, ADR-20261027090013 §12) unit tests against the pinned verifiers; needs Python 3.11+ and network for pip
	@cd sdk/verifiers-gregale && { [ -x .venv/bin/python ] || python3 -m venv .venv; } && \
	  .venv/bin/pip install -q --disable-pip-version-check -r requirements-test.txt && \
	  PYTHONDONTWRITEBYTECODE=1 PYTHONPATH=src:../sandbox-e2b-python/src .venv/bin/python -m unittest discover -s tests

.PHONY: test-acp-sandbox
test-acp-sandbox: ## @gregale/acp-sandbox (Agent Client Protocol agents in a session, ADR-20261027090013 §12) unit tests against the pinned @agentclientprotocol/sdk; needs Node 22.13+ and npm
	@cd sdk/sandbox-e2b && npm ci --ignore-scripts --no-audit --no-fund >/dev/null && npm run build >/dev/null
	@cd sdk/acp-sandbox && npm ci --ignore-scripts --no-audit --no-fund >/dev/null && npm test

SANDBOX_SMOKE_ADAPTERS ?= langchain-gregale openai-agents-gregale acp-gregale harbor-gregale verifiers-gregale deepagents-sandbox mastra-sandbox acp-sandbox

SANDBOX_SDK_OUT ?= dist/sandbox-sdk

.PHONY: sandbox-sdk-pack
sandbox-sdk-pack: ## Pack the sandbox SDKs (sdk/SANDBOX_SDK_VERSION) into $(SANDBOX_SDK_OUT) as npm tarballs and wheels for beta accounts, then install them in a clean project and venv and import each; LIVE=1 also runs the adapter live smokes against the installed copies (needs GREGALE_API_KEY)
	@python3 scripts/sandbox_sdk_pack.py check
	@rm -rf $(SANDBOX_SDK_OUT)
	@python3 scripts/sandbox_sdk_pack.py pack --out $(SANDBOX_SDK_OUT)
	@python3 scripts/sandbox_sdk_pack.py verify --out $(SANDBOX_SDK_OUT) $(if $(LIVE),--live)

.PHONY: sandbox-adapters-smoke
sandbox-adapters-smoke: ## Live smoke of the sandbox framework adapters against a deployed Gregale: opens and closes real sessions; needs GREGALE_API_KEY (GREGALE_API_BASE, GREGALE_SMOKE_LABEL, ADAPTERS="a b" optional), Python 3.12+, Node 22.13+
	@test -n "$$GREGALE_API_KEY" || { echo "sandbox-adapters-smoke: set GREGALE_API_KEY" >&2; exit 2; }
	@set -e; for a in $(or $(ADAPTERS),$(SANDBOX_SMOKE_ADAPTERS)); do \
	  echo "== $$a"; \
	  case $$a in \
	  langchain-gregale|openai-agents-gregale|acp-gregale|harbor-gregale|verifiers-gregale) \
	    ( cd sdk/$$a && { [ -x .venv/bin/python ] || python3 -m venv .venv; } && \
	      .venv/bin/pip install -q --disable-pip-version-check -r requirements-test.txt && \
	      PYTHONDONTWRITEBYTECODE=1 PYTHONPATH=src:../sandbox-e2b-python/src .venv/bin/python smoke/live.py ) || exit 1 ;; \
	  deepagents-sandbox|mastra-sandbox|acp-sandbox) \
	    ( cd sdk/sandbox-e2b && npm ci --ignore-scripts --no-audit --no-fund >/dev/null && npm run build >/dev/null ) || exit 1; \
	    ( cd sdk/$$a && npm ci --ignore-scripts --no-audit --no-fund >/dev/null && npm run -s test:build && \
	      node dist-test/test/live-smoke.js ) || exit 1 ;; \
	  *) echo "sandbox-adapters-smoke: unknown adapter $$a" >&2; exit 2 ;; \
	  esac; \
	done

.PHONY: test-sandbox-agents-example
test-sandbox-agents-example: ## examples/sandbox-agents through the real Claude Agent SDK, Pydantic AI, CrewAI, Google ADK and Vercel AI SDK, with a local fake model; needs Python 3.12 or 3.13, Node 22.10+ and npm
	@cd sdk/sandbox-e2b && npm ci --ignore-scripts --no-audit --no-fund >/dev/null && npm run build >/dev/null
	@cd examples/sandbox-agents/node && npm ci --ignore-scripts --no-audit --no-fund >/dev/null && \
	  npm install --no-save --ignore-scripts --no-audit --no-fund ../../../sdk/sandbox-e2b >/dev/null && npm test
	@set -e; cd examples/sandbox-agents/python; for a in claude_agent pydantic_agent crewai_agent adk_agent; do \
	  v=$$(mktemp -d); $(SANDBOX_AGENTS_PYTHON) -m venv $$v; $$v/bin/pip install -q --disable-pip-version-check -r requirements-$$a.txt; \
	  PYTHONDONTWRITEBYTECODE=1 PYTHONPATH=../../../sdk/sandbox-e2b-python/src $$v/bin/python test_agents.py $$a || { rm -rf $$v; exit 1; }; \
	  rm -rf $$v; done

# CrewAI does not run on Python 3.14 yet.
SANDBOX_AGENTS_PYTHON ?= $(shell command -v python3.12 || command -v python3.13 || echo python3)

.PHONY: test-deepagents-sandbox
test-deepagents-sandbox: ## @gregale/deepagents-sandbox (Deep Agents TypeScript backend, ADR-20261027090013 §12) unit tests against the pinned deepagents; needs Node 22.13+ and npm
	@cd sdk/sandbox-e2b && npm ci --ignore-scripts --no-audit --no-fund >/dev/null && npm run build >/dev/null
	@cd sdk/deepagents-sandbox && npm ci --ignore-scripts --no-audit --no-fund >/dev/null && npm test

.PHONY: auth-staging-check auth-staging-canary
auth-staging-check: ## Application Auth canary harness contracts without provider calls (ADR-1190)
	@node --test tests/auth/staging/*.test.mjs

auth-staging-canary: ## Opt-in application Auth native acceptance through Gregale's remote builder (ADR-1190)
	@bash scripts/ci/run-auth-staging-canary.sh

.PHONY: data-api-staging-check data-api-staging-canary data-api-staging-smoke
data-api-staging-check: ## Staging canary harness contracts without provider calls
	@npm run build --prefix sdk/data
	@node --test tests/data-api/staging/*.test.mjs

data-api-staging-canary: ## Opt-in isolated Data API deployment through Gregale's remote builder
	@bash scripts/ci/run-data-api-staging-canary.sh

data-api-staging-smoke: ## Opt-in Data API staging check for candidate readiness, schema sync and SDK behavior
	@bash scripts/ci/run-data-api-staging-canary.sh --mode smoke

.PHONY: sdk-gen-python
sdk-gen-python: ## Regenerate sdk/python/gregale from api/openapi.yaml
	@cd sdk/python && .venv/bin/python scripts/gen.py

.PHONY: sdk-gen-python-check
sdk-gen-python-check: ## Regenerate + assert clean diff (CI's `sdk-gen-python` job)
	@cd sdk/python && .venv/bin/python scripts/gen.py
	@git diff --exit-code -- sdk/python/gregale/

.PHONY: sdk-gen-python-twice
sdk-gen-python-twice: ## Determinism check: regen twice, must produce zero diff
	@cd sdk/python && .venv/bin/python scripts/gen.py
	@cd sdk/python && .venv/bin/python scripts/gen.py
	@git diff --exit-code -- sdk/python/gregale/
	@echo "sdk-gen-python-twice: OK"

.PHONY: sdk-gen
sdk-gen: ## (re)generate every generated SDK + assert clean diff vs HEAD
	# Aggregator for issue #266 PR 7. Composes the per-SDK `-check`
	# recipes (sdk-gen-{node,python}-check), each of which already
	# asserts `git diff --exit-code` against its own sub-tree. We do
	# NOT add a top-level `git diff --exit-code -- sdk/` here — it
	# would be redundant with the two per-SDK diffs and would mask
	# per-SDK attribution on failure. The Go SDK at sdk/go/ is
	# hand-written (extracted from pkg/api/ in PR 2); its spec-sync
	# invariant is covered by `make sdk-check`, a separate concern.
	@$(MAKE) sdk-gen-node-check
	@$(MAKE) sdk-gen-python-check
	@echo "sdk-gen: OK"

# Issue #745 (DEPLOY-PROV-9) pre-PR aggregator. Mirrors the
# required-status-check list enforced by the main branch ruleset
# (see docs/ci-required-checks.md). Local devs can run this before
# `git push` to surface drift without waiting 4-5 min for CI to
# evaluate. Does NOT cover jobs that require Postgres service
# containers (lint+build / unit-tests / e2e) — those run in CI only.
#
# Order matters: spec-check runs first because it catches the
# api/openapi.yaml ↔ pkg/apid/openapi.yaml drift that motivated the
# issue; sdk-gen runs last so a successful pre-pr implies every
# downstream artefact is in sync with the spec.
.PHONY: pre-pr
pre-pr: ## Pre-PR drift check: every regenerate-and-diff gate that runs in CI
	@echo "==> pre-pr: capabilities-check (product registry ↔ generated matrix)"
	@$(MAKE) capabilities-check
	@echo "==> pre-pr: capability-coverage-check (entry points ↔ capability inventory)"
	@$(MAKE) capability-coverage-check
	@echo "==> pre-pr: sdk-spec-check (sdk/openapi.yaml ↔ spec + catalog)"
	@$(MAKE) sdk-spec-check
	@echo "==> pre-pr: pricing-check (plan limits ↔ customer pricing)"
	@$(MAKE) pricing-check
	@echo "==> pre-pr: docs-links-check (docs URLs ↔ customer pages)"
	@$(MAKE) docs-links-check
	@echo "==> pre-pr: api-hosting-contract-check (metal-free fixture matrix)"
	@$(MAKE) api-hosting-contract-check
	@echo "==> pre-pr: api-hosting-scorecard-check (release evidence contract)"
	@$(MAKE) api-hosting-scorecard-check
	@echo "==> pre-pr: spec-check (api/openapi.yaml ↔ pkg/apid/openapi.yaml)"
	@$(MAKE) spec-check
	@echo "==> pre-pr: proto-check (checked-in *.pb.go matches protoc)"
	@$(MAKE) proto-check
	@echo "==> pre-pr: sqlc-check (checked-in sqlc output matches regenerated)"
	@$(MAKE) sqlc-check
	@echo "==> pre-pr: egress-check (nftables render + Go cross-check)"
	@$(MAKE) egress-check
	@echo "==> pre-pr: environment-preflight-action-check (OIDC scopes + promotion gate contract)"
	@$(MAKE) environment-preflight-action-check
	@echo "==> pre-pr: postgres-schema-baseline-action-check (reviewed digest manifest at PR head)"
	@$(MAKE) postgres-schema-baseline-action-check
	@echo "==> pre-pr: postgres-migration-action-check (exact PR commit-pair rehearsal)"
	@$(MAKE) postgres-migration-action-check
	@echo "==> pre-pr: sdk-gen (node + python SDK regenerated, no diff)"
	@$(MAKE) sdk-gen
	@echo "pre-pr: OK (every drift gate clean)"

.PHONY: sdk-smoke-python
sdk-smoke-python: ## Build fakeapid fixture + run Python SDK smoke + unit tests
	@cd sdk/fakeapid && go build -o bin/fakeapid .
	@cd sdk/python && .venv/bin/python -m pip install --quiet -e .
	@cd sdk/python && .venv/bin/python -m pip install --quiet pytest pytest-asyncio
	@cd sdk/python && .venv/bin/python -m pytest tests/ --ignore=tests/debug_chain.py

.PHONY: sdk-unit-python
sdk-unit-python: ## Run Python SDK unit tests (no fixture required)
	@cd sdk/python && .venv/bin/python -m pytest tests/test_client.py tests/test_sse.py tests/test_dev_bridge.py tests/test_flags.py tests/test_flags_attributes.py tests/test_flags_track.py tests/test_object_storage_runtime.py tests/test_trigger_batch.py

.PHONY: test-flags
test-flags: ## Validate customer-aware flag release, SDK and request evidence against disposable Postgres
	@test -n "$(DATABASE_URL)" || (echo "DATABASE_URL is required for Flags acceptance"; exit 1)
	@cd sdk/node && npm ci --ignore-scripts --no-audit --no-fund && npm run build && npm run test:build && node --test dist-test/test/flags.test.js dist-test/test/flags-attributes.test.js dist-test/test/flags-track.test.js
	@cd sdk/go && $(GO) test -count=1 ./...
	@$(GO) test -p 1 ./pkg/flags ./pkg/workloadidentity
	@DATABASE_URL="$(DATABASE_URL)" $(GO) test -p 1 ./pkg/flagsintegration
	@DATABASE_URL="$(DATABASE_URL)" $(GO_TEST) -p 1 ./pkg/state -run '^TestPg_FeatureFlag' -count=1
	@$(GO) test -p 1 ./pkg/gateway -run 'TestFeatureFlag|TestFlagEvidence|TestFlagKill|TestFlagRequestAttributes|TestClientAttributeHeaders' -count=1
	@GREGALE_FLAGS_ACCEPTANCE=1 DATABASE_URL="$(DATABASE_URL)" $(GO_TEST) -p 1 ./pkg/apid/apidserver -run '^TestFeatureFlag' -count=1
	@$(GO) test -p 1 ./cmd/gregale -run '^(TestCmdFlags|TestFlags)' -count=1

.PHONY: test-flags-metal
test-flags-metal: ## Validate Node Flags refresh after native VM restore (root, KVM, FAAS_TEST_KERNEL, FAAS_BUILDER_BASE_PATH)
	@test "$$(id -u)" -eq 0 || (echo "test-flags-metal must run as root" >&2; exit 1)
	@test -c /dev/kvm || (echo "/dev/kvm is required for test-flags-metal" >&2; exit 1)
	@test -r "$$FAAS_TEST_KERNEL" || (echo "FAAS_TEST_KERNEL must name a readable kernel" >&2; exit 1)
	@test -r "$$FAAS_BUILDER_BASE_PATH" || (echo "FAAS_BUILDER_BASE_PATH must name a readable builder base" >&2; exit 1)
	@cd sdk/node && npm ci --ignore-scripts --no-audit --no-fund && npm run build
	@RUN_REGEX='^TestFeatureFlagsNativeParkRestoreMetal$$' $(MAKE) test-metal PKGS=./cmd/e2e/...

PROMTOOL ?= promtool
.PHONY: test-ci-observability
test-ci-observability: grafana-mirror-check grafana-jq-check prometheus-alert-metadata-check ## Internal CI metrics, quiet-default alerts and dashboard contracts; no KVM or provider access.
	$(GO) test -race -count=1 ./pkg/ci -run '^TestCI(HealthMetrics|WorkerConfiguration)'
	$(GO) test -count=1 ./pkg/promqlrules -run '^TestCIAlertsAndDashboard'
	$(PROMTOOL) check rules deploy/ansible/roles/prometheus/files/faas.rules.yml
	$(PROMTOOL) test rules pkg/promqlrules/testdata/internal_ci.test.yml
	$(PROMTOOL) test rules pkg/promqlrules/testdata/s3_replication.test.yml

.PHONY: test-environment-gitops-core
test-environment-gitops-core: ## Strict contract, planner, worker, and real PostgreSQL lease/revision acceptance (no KVM).
	@test -n "$$DATABASE_URL" || (echo "DATABASE_URL is required; GitOps core acceptance refuses a skipped PostgreSQL run"; exit 1)
	@GREGALE_GITOPS_ACCEPTANCE=1 $(GO) test -p 1 ./pkg/environmentsync/... ./pkg/environmentgitops ./pkg/gregalemanifest -count=1

.PHONY: test-environment-gitops-native
test-environment-gitops-native: ## Isolated native API/worker/queue and source scheduled-Job acceptance with strict pass and leak gates.
	@GO="$(GO)" bash scripts/test-environment-gitops-native.sh

.PHONY: test-environment-gitops-report
test-environment-gitops-report: ## Test structured native acceptance evidence; no KVM or database required.
	@python3 scripts/gitops_native_report_test.py
	@python3 scripts/ci/gitops_native_ci_test.py
	@bash -n scripts/ci/run-gitops-native-acceptance.sh

.PHONY: test-environment-gitops-controls
test-environment-gitops-controls: test-environment-gitops-core ## API/CLI/dashboard review workflows and SDK contracts; does not replace native runtime acceptance.
	@$(GO_TEST) -p 1 ./pkg/apid/apidserver ./cmd/gregale ./pkg/dashboard ./scripts/ci/speccompliance -run '^(TestEnvironmentGit(Ops.*|Source(Polling|Metrics).*)|TestStubGithubdProtectedBranchEvidenceCannotQualify|TestSpecCompliance)$$' -count=1
	@$(GO) test -p 1 ./pkg/gitapproval ./pkg/githubd ./pkg/githubdgrpc -run '^Test(HTTP(ProtectedBranch|ReviewedMerge)Evidence.*|(ProtectedBranch|ReviewedMerge)Evidence.*|ServerSplitBoxListenerPreservesLocalSocketAndRestrictsRemoteMethods)$$' -count=1
	@$(GO) test -p 1 ./pkg/promqlrules -run '^TestEnvironmentGitSourceAlertsStayInternal$$' -count=1
	@promtool check rules deploy/ansible/roles/prometheus/files/faas.rules.yml
	@promtool test rules pkg/promqlrules/testdata/environment_git_sources.test.yml
	@$(GO) test -p 1 ./pkg/state -run '^TestPgStoreEdgeRule(Batch|MutationLock)' -count=1
	@$(GO) test -p 1 ./pkg/state -run '^Test(Mem|Pg)StoreConformance$$/^(runtime_input_receipt.*|scoped_runtime_changes.*|snapshot_publication_fences_runtime_config_changes|invocation_environment.*|keyed_invocation_environment.*|queue_batch_admission.*|queue_demand_uses_captured_environment|worker_pool_history_is_generation_scoped|worker_account_capacity_is_shared_and_released|worker_admission_identity_cannot_be_reinterpreted|queue_binding_consumer_publication_is_atomic|queue_binding_environment_identity_is_scoped_and_retained|queue_binding_retirement_holds_work_and_retains_receipts|queue_binding_identity_survives_rename_replacement_and_replay|queue_dead_letter_replay_rearms_original_receipt|queue_consumer_and_trigger_share_account_quota)$$' -count=1
	@$(GO) test -p 1 ./pkg/state -run '^(TestPgQueue(Consumer.*|Replay.*|Binding(Retirement|Admission).*)|TestPgWorkerAccountReservationRace)$$' -count=1
	@$(GO_TEST) -p 1 ./pkg/apid/apidserver -run '^(TestHTTPFunctionPushQueueBinding|TestQueueBinding.*|TestConfigureQueueWorkload.*|TestQueueEnvironmentHTTP.*|TestPGQueueEnvironmentHTTP.*)$$' -count=1
	@$(GO) test -p 1 ./migrations -run '^(TestMigration(EnvironmentGitOpsQueueIntent|InvocationDeploymentScope|InvocationQueueBindingIdentity|QueueBindingEnvironmentScope|QueueReplayDeliveryFence|QueueConsumerBindingIdentity).*|TestEnvironmentGitOpsMigrationsReplayRetainsIdentityAndLeases|TestEnvironmentGitApprovalProvenance.*)$$' -count=1
	@$(GO) test -p 1 ./pkg/state -run '^(TestPg_InvocationScope.*|TestResolveInvocationVersionUsesCapturedProjectScope)$$' -count=1
	@$(GO) test -p 1 ./pkg/sched -run '^(TestDrain_StoredScope.*|TestWakeCoord_Scope.*|TestEnsureWake_SeparateScopes.*|TestLedgerRolloutScope.*|TestEngineSeedLedgerPreservesDeploymentScope)$$' -count=1
	@$(GO) test -p 1 ./pkg/sched -run '^(TestWorkerScoped.*|TestWorkerAccountCapacityPrecedesVMAdmissionAndPrime)$$' -count=1
	@$(GO) test -p 1 ./pkg/sched/targets ./cmd/schedd -run '^(TestTrigger_ReconcilesScopedWorkerPools|TestQueueDemandAggregatesSameNameAcrossEnvironmentBindings)$$' -count=1
	@$(GO) test -p 1 ./pkg/sched -run '^(TestQueuePollerLinksTriggerAndInvocationOutcomes|TestQueuePollerRequiresAuthoritativeBindingIdentity|TestQueuePollerBindingIdentitySurvivesRename|TestQueuePollerEnvironmentIdentity.*|TestQueueReplay.*|TestNamedQueuePollerSharesWorkReservationsAndFencesAcknowledgement|TestBuildDispatchEnvelope_DurableIdentityIsTyped|TestQueueBatchDispatchPreservesCapturedScopes)$$' -count=1
	@$(GO) test -p 1 ./pkg/gateway -run '^TestHandleInvocationDispatchBatch_DurableIdentity$$' -count=1
	@$(GO) test -p 1 ./cmd/gatewayd-internal -run '^(TestSynthAdapterStoredScope.*|TestSynthAdapterPlatformTenant.*|TestSynthBatch.*)$$' -count=1
	@$(GO_TEST) -p 1 ./pkg/apid/apidserver -run '^TestReplayInvocation_(PreservesCapturedEnvironment|BoundQueueRetainsDeliveryIdentity)$$' -count=1
	@$(GO) test -p 1 ./pkg/state/conformance -run '^TestConformanceCoverage$$' -count=1
	@$(GO) test -p 1 ./pkg/sched -run '^(TestRefreshRuntimeConfig.*|TestRuntimeConfig.*)$$' -count=1
	@$(GO) test -p 1 ./pkg/vmmdgrpc -run '^TestMigrationAdoptionAcknowledges.*$$' -count=1
	@cd sdk/go && $(GO) test -p 1 ./... -run '^TestEnvironmentGitOps' -count=1
	@cd sdk/node && npm run test:build && node --test --test-concurrency=1 dist-test/test/environment-gitops.test.js dist-test/test/queue-batch-identity.test.js dist-test/test/queue-consumer-ownership.test.js
	@cd sdk/python && python3 -m pytest tests/test_environment_gitops.py tests/test_queue_batch_identity.py tests/test_queue_consumer_ownership.py -q
.PHONY: test-issues
test-issues: ## Real PostgreSQL and SDK process acceptance for Gregale Issues
	@bash scripts/test-issues.sh


.PHONY: udp-deployment-check
udp-deployment-check: ## Render opt-in UDP environment, source policy and systemd contracts without applying them
	python3 scripts/ci/test_udp_deployment.py

.PHONY: udp-alert-check
udp-alert-check: ## Verify UDP ingress alert syntax and pressure/failure versus normal completion behavior
	promtool check rules deploy/ansible/roles/prometheus/files/faas.rules.yml
	promtool test rules deploy/ansible/roles/prometheus/files/udp.rules.test.yml

.PHONY: udp-postgres-check
.PHONY: tcp-tls-alert-check
.PHONY: commit-alert-check
commit-alert-check: ## Verify Commit backlog, unknown observation, blocked-event and recovery alerts
	promtool check rules deploy/ansible/roles/prometheus/files/faas.rules.yml
	promtool test rules deploy/ansible/roles/prometheus/files/commit.rules.test.yml

tcp-tls-alert-check: ## Verify raw TCP TLS certificate availability and expiry alerts
	promtool check rules deploy/ansible/roles/prometheus/files/faas.rules.yml
	promtool test rules deploy/ansible/roles/prometheus/files/tcp-tls.rules.test.yml

.PHONY: host-alert-check
host-alert-check: ## Verify host disk, inode, memory, clock, node_exporter and PostgreSQL availability alerts
	promtool check rules deploy/ansible/roles/prometheus/files/faas.rules.yml
	promtool test rules pkg/promqlrules/testdata/host_resources.test.yml

udp-postgres-check: ## Require real PostgreSQL passes for UDP store/migration tests; rejects skips
	bash scripts/ci/udp-postgres-check.sh

.PHONY: udp-contract-check
udp-contract-check: udp-deployment-check udp-alert-check ## Require portable UDP socket, transport, intent, API and CLI race contracts; rejects skips
	@python3 scripts/ci/container-contract-check_test.py
	python3 scripts/ci/udp-contract-check.py

.PHONY: test-companion-scratch-contract
test-companion-scratch-contract: ## Linux/x86_64 root acceptance for ephemeral companion scratch capacity and isolation
	@GO="$(GO)" bash scripts/ci/companion-scratch-contract.sh

.PHONY: tcp-tls-deployment-check
tcp-tls-deployment-check: ## Verify TCP TLS path validation and environment rendering locally
	ansible-playbook -i localhost, -c local deploy/ansible/tests/tcp_tls_config.yml
.PHONY: issues-smoke
issues-smoke: ## Send controlled Gregale Issues failures to an explicitly confirmed staging API
	@npm run build --prefix sdk/node
	@node tests/issues-smoke/run.mjs

.PHONY: test-commit-sdk
test-commit-sdk:
	sh scripts/test-commit-sdk.sh

.PHONY: test-operation-sdk test-customer-operation-sdk check-operation-sdk-schema
test-operation-sdk:
	sh scripts/test-operation-sdk.sh

test-customer-operation-sdk: test-operation-sdk
	sh scripts/test-customer-operation-sdk.sh

check-operation-sdk-schema:
	python3 scripts/gen-operation-inbox-schema.py --check

.PHONY: check-durable-entity-sdk-contract
check-durable-entity-sdk-contract:
	python3 scripts/gen-durable-entity-contract.py --check

.PHONY: obs-rule-catalog-generate obs-rule-catalog-check
obs-rule-catalog-generate: ## Regenerate the explicit operator alert expectation sets
	$(GO) run ./cmd/obs-rule-catalog -root .

obs-rule-catalog-check: ## Verify the operator alert catalog matches shipped sources
	$(GO) run ./cmd/obs-rule-catalog -root . -check

.PHONY: test-data-repair-native
test-data-repair-native: ## Repair rehearsal acceptance on a designated native Linux KVM host
	@GO="$(GO)" "$${PYTHON:-python3}" scripts/ci/run-data-repair-native.py
.PHONY: issues-grouping-eval
issues-grouping-eval: ## Compare grouping strategies against the labeled offline corpus
	$(GO) run ./cmd/issues-grouping-eval

.PHONY: issues-grouping-check
issues-grouping-check: ## Check newly incorrect grouping pairs against the reviewed synthetic baseline
	$(GO) run ./cmd/issues-grouping-eval -strategy cause-chain-v1 -baseline pkg/issues/evaluation/testdata/cause-chain-v1.baseline.json -check

.PHONY: check-binding-runner-sync
check-binding-runner-sync:
	python3 scripts/sync_binding_runner.py --check

.PHONY: check-wsync-sdk-sync
check-wsync-sdk-sync: ## sdk/go/internal/wsync is pkg/wsync's copy (rewrite: python3 scripts/sync_wsync_sdk.py)
	python3 scripts/sync_wsync_sdk.py --check
.PHONY: test-data-pipeline
test-data-pipeline: ## Real TLS Postgres replication and signed HTTP acceptance (Docker, Node, Go)
	@$(GO_DEV_ENV) GOMEMLIMIT=$(GO_TEST_MEMLIMIT) bash scripts/test-data-pipeline.sh

.PHONY: first-hour-check
first-hour-check: agent-eval-test ## Validate first-hour evidence and agent task graders without deploying
	@$(GO_TEST) -p 1 ./tests/journeys -run '^TestHarnessFirstHour' -count=1
