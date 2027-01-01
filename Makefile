# GO_TEST_P is the number of test packages that run at once. Empty keeps the Go default (one for each CPU).
# A small machine passes GO_TEST_P=2.
GO_TEST_P ?=
# GO_TEST_RUNS is the number of go test runs of "test" at once. Empty starts all the runs of the job together. A small machine passes
# GO_TEST_RUNS=2: each run then gets more cores, and "test" as a whole can take longer than one run.
GO_TEST_RUNS ?=
# The race detector turns on pointer checks (checkptr) for every package. The SQLite driver is C code that a translator turned into Go,
# and the workflow store runs it on every query. The pointer checks inside that driver cost a quarter to a third of the CPU of the test
# run. Upstream tests the driver with the pointer checks on; the main run skips them for speed. The race detector stays on for all packages.
# GO_TEST_DRIVER_PKGS are the fast packages that use the driver directly. The second run in "test" runs them with the pointer checks
# on for the driver, so a driver upgrade is still checked for pointer misuse on every gate.
GO_TEST_DRIVER_PKGS := ./internal/store/local
# "test" starts one go test run for each flow shard and one for the other packages, all at the same time unless GO_TEST_RUNS limits them. With CMD_SHARD_COUNT above 1,
# cmd/beehest is not one of the other packages: it runs in that number of parts, one go test run each. The CPU work of the runs adds up
# to more than one 4-core CI runner can do in the CI job limit, so CI runs "make test" in several jobs, and GO_TEST_SLICE=<job>/<jobs> picks
# the runs of one job: job 1 runs the other packages, and jobs 2 and up share the flow shards (shard S goes to job 2 + (S - 1) mod (jobs - 1)).
# With C parts of cmd/beehest, each of the jobs 1 to C runs the part of its number, and jobs C + 1 and up share the flow shards.
# The default 1/1 runs everything. Each flow run gets GO_TEST_PROCS cores as GOMAXPROCS, which also sets the -p and -parallel defaults, so
# the runs of one job that are on at once share the cores of the host. The run of the other packages gets the cores that the flow runs leave
# (at least two). When GO_TEST_RUNS limits the runs, it gets the share of one flow run.
GO_CORES := $(shell nproc 2>/dev/null || sysctl -n hw.ncpu)
# The CPU work of a run does not change with its share, so a smaller share takes longer. Each run gets GO_TEST_TIMEOUT. CI sets no
# GO_TEST_RUNS, so all the runs of a job start together and a run ends at the timeout at the latest: a CI job needs a limit above the build
# time plus GO_TEST_TIMEOUT.
GO_TEST_TIMEOUT ?= 18m
GO_TEST_FLAGS := -race -gcflags='modernc.org/...=-d=checkptr=0' -count=1 -timeout $(GO_TEST_TIMEOUT) $(if $(GO_TEST_P),-p $(GO_TEST_P))
# The flow package has about 1500 tests, and under the race detector the run of all of them takes far longer than one run can. "test" lists the tests
# of the package (FLOW_LIST) and scripts/flow-shards.sh gives each listed test to one shard by its recorded time (FLOW_TIMES), the longest
# first, each to the shard with the least planned time. A test with no recorded time goes after the others, so a new test moves no other test.
# "test" fails when a listed test has no recorded time, whatever its time, so the check gives the same answer at any load of the host;
# "test-times-new" runs the listed tests with no recorded time, alone, and adds a line for each to FLOW_TIMES; "test-times" writes the whole
# file again from the reports of the last "test". GO_TEST_TIMEOUT is the one limit on the time of a shard.
# Each shard writes its own coverage profile, and "coverage" merges them with the profile of the other packages (CI jobs hand
# their profiles on as artifacts), so the gate still measures the whole package.
# Each run writes its own test-*.log file and prints it when it ends. "test" fails if any run fails.
# A flow package that does not build lists no test. "test" then writes the build failure to junit-flow-build.xml and still runs the other
# packages, so a tree with test files that do not build (the revert run of the gate) gives a report of every package. The shards then find no
# list and fail, so "test" fails as before.
comma := ,
space := $() $()
FLOW_PKG := ./internal/flow
FLOW_LIST := test-flow-list.log
FLOW_SHARD_FILE := test-flow-shards.log
FLOW_TIMES := scripts/flow-test-times.txt
# The number of flow shards of a local run, which starts all of them at once. .github/workflows/ci.yaml sets a larger number for CI.
FLOW_SHARD_COUNT ?= 15
# test-times-new gives each go test run a -run list of at most this many bytes, so that no argument reaches the limit of one argument (131072 bytes on Linux).
FLOW_RUN_BYTES := 50000
FLOW_SHARDS := $(shell seq 1 $(FLOW_SHARD_COUNT))
# A part of cmd/beehest is a set of its tests and of the scripts of its testdata/e2e, which are subtests of TestScripts. A script takes most of
# its time in waits, so the parts need no recorded times: the units go to the parts in turn, by name. .github/workflows/ci.yaml sets the number.
CMD_PKG := ./cmd/beehest
CMD_SHARD_COUNT ?= 1
CMD_LIST := test-cmd-list.log
CMD_UNITS := test-cmd-units.log
CMD_SHARD_FILE := test-cmd-shards.log
CMD_SHARDS := $(if $(filter 1,$(CMD_SHARD_COUNT)),,$(shell seq 1 $(CMD_SHARD_COUNT)))
CMD_RUN_TARGETS := $(addprefix test-run-cmd-,$(CMD_SHARDS))
FLOW_PROFILES := $(subst $(space),,coverage.out$(foreach s,$(FLOW_SHARDS),$(comma)coverage-flow-$(s).out)$(foreach s,$(CMD_SHARDS),$(comma)coverage-cmd-$(s).out))
GO_TEST_SLICE ?= 1/1
ifneq ($(shell printf '%s' '$(GO_TEST_SLICE)' | grep -Ec '^[1-9][0-9]*/[1-9][0-9]*$$'),1)
$(error GO_TEST_SLICE must be <job>/<jobs>, such as 2/4, not "$(GO_TEST_SLICE)")
endif
SLICE_JOB := $(word 1,$(subst /, ,$(GO_TEST_SLICE)))
SLICE_JOBS := $(word 2,$(subst /, ,$(GO_TEST_SLICE)))
# FIRST_JOBS is the number of jobs before the first job that runs flow shards.
FIRST_JOBS := $(if $(CMD_SHARDS),$(CMD_SHARD_COUNT),1)
ifneq ($(shell [ $(SLICE_JOB) -le $(SLICE_JOBS) ] && [ $$(( $(SLICE_JOBS) - $(FIRST_JOBS) + 1 )) -le $(FLOW_SHARD_COUNT) ] && { [ $(SLICE_JOBS) -eq 1 ] || [ $(SLICE_JOBS) -gt $(FIRST_JOBS) ] || [ $(FIRST_JOBS) -eq 1 ]; } && echo ok),ok)
$(error GO_TEST_SLICE must name a job up to the number of jobs, and a number of jobs that fits $(FLOW_SHARD_COUNT) flow shards and $(CMD_SHARD_COUNT) parts of cmd/beehest, not "$(GO_TEST_SLICE)")
endif
RUN_SHARDS := $(if $(filter 1,$(SLICE_JOBS)),$(FLOW_SHARDS),$(shell [ $(SLICE_JOB) -le $(FIRST_JOBS) ] || seq $$(( $(SLICE_JOB) - $(FIRST_JOBS) )) $$(( $(SLICE_JOBS) - $(FIRST_JOBS) )) $(FLOW_SHARD_COUNT)))
RUN_OTHER := $(if $(filter 1,$(SLICE_JOBS) $(SLICE_JOB)),yes)
RUN_CMD := $(if $(filter 1,$(SLICE_JOBS)),$(CMD_SHARDS),$(filter $(SLICE_JOB),$(CMD_SHARDS)))
RUN_TARGETS := $(if $(RUN_OTHER),test-run-other) $(addprefix test-run-cmd-,$(RUN_CMD)) $(addprefix test-run-flow-,$(RUN_SHARDS))
FLOW_RUN_TARGETS := $(addprefix test-run-flow-,$(FLOW_SHARDS))
GO_TEST_UNITS = $(shell echo $$(( $(words $(RUN_SHARDS)) + 2 * $(words $(RUN_CMD)) + $(if $(RUN_OTHER),2,0) )))
ifneq ($(GO_TEST_RUNS),)
ifneq ($(shell printf '%s' '$(GO_TEST_RUNS)' | grep -Ec '^[1-9][0-9]*$$'),1)
$(error GO_TEST_RUNS must be a whole number of at least 1, not "$(GO_TEST_RUNS)")
endif
endif
# RUNS_LIMITED says that GO_TEST_RUNS is below the number of runs of the job.
RUNS_LIMITED := $(if $(GO_TEST_RUNS),$(shell [ $(GO_TEST_RUNS) -ge $(words $(RUN_TARGETS)) ] || echo yes))
GO_TEST_PROCS ?= $(shell u=$(GO_TEST_UNITS); $(if $(RUNS_LIMITED),u=$(GO_TEST_RUNS);)[ $$u -ge 1 ] || u=1; n=$$(( ($(GO_CORES) + u / 2) / u )); [ $$n -ge 1 ] || n=1; echo $$n)
GO_TEST_PROCS_HEAVY = $(if $(RUNS_LIMITED),$(GO_TEST_PROCS),$(shell m=$$(( 2 * $(GO_TEST_PROCS) )); n=$$(( $(GO_CORES) - $(words $(RUN_SHARDS)) * $(GO_TEST_PROCS) )); [ $$n -ge $$m ] || n=$$m; echo $$n))
ifneq ($(shell printf '%s' '$(GO_TEST_PROCS)' | grep -Ec '^[1-9][0-9]*$$'),1)
$(error GO_TEST_PROCS must be a whole number of at least 1, not "$(GO_TEST_PROCS)")
endif
GOLANGCI_LINT_VERSION := v2.16.0
GOTESTSUM_VERSION := v1.13.0
GO_TEST_COVERAGE_VERSION := v2.20.1
GOVULNCHECK_VERSION := v1.9.0
# GO_INSTALL_DIR is the folder where go install writes a binary: GOBIN when set, else the bin folder of the first GOPATH entry.
GO_INSTALL_DIR = $(or $(shell go env GOBIN),$(firstword $(subst :, ,$(shell go env GOPATH)))/bin)
# GO_TOOL_AT succeeds when the binary that go install writes for $(1) was built from module $(2) at version $(3). make setup reinstalls a tool
# when it fails. It reads the file in GO_INSTALL_DIR, not the first copy on PATH, so an older copy earlier on PATH does not force a reinstall.
GO_TOOL_AT = go version -m "$(GO_INSTALL_DIR)/$(1)" 2>/dev/null | grep -Eq '^[[:space:]]+mod[[:space:]]+$(subst .,\.,$(2))[[:space:]]+$(subst .,\.,$(3))[[:space:]]'
# Each run of "test" goes through gotestsum, which writes one JUnit file (the glob reports/junit-*.xml matches them all) and one go test -json file (reports/json-*.json) in REPORT_DIR. "test" lists the json file of each run that it starts in reports/json-runs.txt, from the same variables that name the runs, before the first run starts; the new-tests step of the gate reads that list.
REPORT_DIR := reports
GOTESTSUM = gotestsum --format standard-quiet --junitfile $(REPORT_DIR)
AI_RULEZ_VERSION := v5.9.2
# scripts/secret-scan.sh, a step of the gate of this project, runs gitleaks. The "git" subcommand exists from 8.19 on.
GITLEAKS_VERSION := v8.30.1
# make mutation and make mutation-pr run gremlins. scripts/mutation-pr.sh reads the JSON report of this version.
GREMLINS_VERSION := v0.8.0
# scripts/notices.sh runs go-licenses.
GO_LICENSES_VERSION := v2.0.1
# make goreleaser-install installs this goreleaser. make setup, the CI snapshot job and the tag workflow in .github/workflows/release.yaml all run it.
GORELEASER_VERSION := v2.20.2
BIN := bin/beehest
REMEDY := bin/remedy

DEADCODE_VERSION := golang.org/x/tools/cmd/deadcode@v0.51.0

.PHONY: setup go-licenses-install notices notices-check go-test-coverage-install govulncheck-install gotestsum-install gitleaks-install golangci-lint-install golangci-lint-version lint-version ai-rulez-version ai-rulez-install contract-tools-install test-real-tools test-real-slurm liter-llm-native deps deadcode build remedy goreleaser-install release-snapshot format format-check lint lint-darwin vet vuln test test-times test-times-new test-examples coverage smoke smoke-agent smoke-sandbox mutation mutation-pr \
	governance-generate governance-validate governance-verify chat-commands clean check check-darwin

setup:  ## Install the Go tools and generate the agent files
	$(MAKE) golangci-lint-install
	$(MAKE) ai-rulez-install
	$(MAKE) go-test-coverage-install govulncheck-install gotestsum-install gitleaks-install go-licenses-install
	$(call GO_TOOL_AT,deadcode,golang.org/x/tools,$(word 2,$(subst @, ,$(DEADCODE_VERSION)))) || go install $(DEADCODE_VERSION)
	go install github.com/go-gremlins/gremlins/cmd/gremlins@$(GREMLINS_VERSION)
	$(MAKE) goreleaser-install
	$(MAKE) governance-generate

# The CI jobs run these targets, so the version of each tool is set once, in the variables at the top of this file.
golangci-lint-install:  ## Install golangci-lint $(GOLANGCI_LINT_VERSION) into the Go bin folder
	go install github.com/golangci/golangci-lint/v2/cmd/golangci-lint@$(GOLANGCI_LINT_VERSION)

go-test-coverage-install:  ## Install go-test-coverage $(GO_TEST_COVERAGE_VERSION) into the Go bin folder
	$(call GO_TOOL_AT,go-test-coverage,github.com/vladopajic/go-test-coverage/v2,$(GO_TEST_COVERAGE_VERSION)) || go install github.com/vladopajic/go-test-coverage/v2@$(GO_TEST_COVERAGE_VERSION)

govulncheck-install:  ## Install govulncheck $(GOVULNCHECK_VERSION) into the Go bin folder
	$(call GO_TOOL_AT,govulncheck,golang.org/x/vuln,$(GOVULNCHECK_VERSION)) || go install golang.org/x/vuln/cmd/govulncheck@$(GOVULNCHECK_VERSION)

gotestsum-install:  ## Install gotestsum $(GOTESTSUM_VERSION) into the Go bin folder
	$(call GO_TOOL_AT,gotestsum,gotest.tools/gotestsum,$(GOTESTSUM_VERSION)) || go install gotest.tools/gotestsum@$(GOTESTSUM_VERSION)

gitleaks-install:  ## Install gitleaks $(GITLEAKS_VERSION) into the Go bin folder
	$(call GO_TOOL_AT,gitleaks,github.com/zricethezav/gitleaks/v8,$(GITLEAKS_VERSION)) || go install github.com/zricethezav/gitleaks/v8@$(GITLEAKS_VERSION)

go-licenses-install:  ## Install go-licenses $(GO_LICENSES_VERSION) into the Go bin folder
	$(call GO_TOOL_AT,go-licenses,github.com/google/go-licenses/v2,$(GO_LICENSES_VERSION)) || go install github.com/google/go-licenses/v2@$(GO_LICENSES_VERSION)

notices: go-licenses-install  ## Write THIRD_PARTY_NOTICES again, after a change of the dependencies
	PATH="$(GO_INSTALL_DIR):$$PATH" sh scripts/notices.sh write

notices-check: go-licenses-install  ## Fail if a linked library has no allowed licence or THIRD_PARTY_NOTICES is not current
	PATH="$(GO_INSTALL_DIR):$$PATH" sh scripts/notices.sh check

golangci-lint-version:  ## Print the golangci-lint version that CI and make setup use
	@echo $(GOLANGCI_LINT_VERSION)

build:  ## Build bin/beehest
	go build -trimpath -o $(BIN) ./cmd/beehest

remedy:  ## Build bin/remedy, the tool of the remediation example (not part of the release)
	go build -trimpath -o $(REMEDY) ./examples/remediation/tools/cmd/remedy

# liter-llm ships its native library as a release download. A script checks the published sum of the archive against the sum pinned in scripts/liter-llm-native.sha256. The script downloads the archive once, checks its bytes against that sum, and unpacks it into the cache folder of the setup tool of liter-llm, so the tool fetches nothing. The tool rewrites the archive in place on every run,
# so the script runs setup once for each version, under a flock that scripts/lockrun.go holds, in a folder of its own, and publishes that folder with one symlink. No tree runs setup against a published folder. Each tree copies the machine-local link file into the package. The package builds with cgo only, so a build with CGO_ENABLED=0 skips it.
LITER_LLM_PKG := internal/agent/literllm
liter-llm-native:  ## Publish the liter-llm native library (sha256 checked) once for each version and write the machine-local link file into $(LITER_LLM_PKG)
	scripts/liter-llm-native.sh $(LITER_LLM_PKG)
goreleaser-install:  ## Install goreleaser $(GORELEASER_VERSION) into the Go bin folder
	goreleaser --version 2>/dev/null | grep -Eq '^GitVersion:[[:space:]]+v?$(subst .,\.,$(patsubst v%,%,$(GORELEASER_VERSION)))[[:space:]]*$$' || go install github.com/goreleaser/goreleaser/v2@$(GORELEASER_VERSION)

release-snapshot:  ## Build release archives without publishing or building the image
	goreleaser release --snapshot --clean --skip=publish,docker

lint-version:  ## Fail unless golangci-lint is the version CI runs
	@golangci-lint version | grep -q "version $(patsubst v%,%,$(GOLANGCI_LINT_VERSION)) " || { echo "golangci-lint $(GOLANGCI_LINT_VERSION) is required: run make setup"; exit 1; }

ai-rulez-install:  ## Install ai-rulez $(AI_RULEZ_VERSION) into the Go bin folder
	sh scripts/install-ai-rulez.sh $(AI_RULEZ_VERSION) "$$(go env GOPATH)/bin"

CONTRACT_TOOLS_DIR ?= $(shell go env GOPATH)/bin

contract-tools-install:  ## Install dolt and bd 1.3.2 (linux amd64) into CONTRACT_TOOLS_DIR for the contract tests against a real bd
	sh scripts/install-contract-tools.sh "$(CONTRACT_TOOLS_DIR)"

REAL_TOOLS_DIR ?= $(shell go env GOPATH)/bin

test-real-tools: gotestsum-install  ## Install the pinned gh, dolt, bd, claude, gemini and opencode, then run the live suite and print the count of tests and skips. Not part of check
	sh scripts/install-real-tools.sh "$(REAL_TOOLS_DIR)"
	PATH="$(REAL_TOOLS_DIR):$$PATH" BEEHEST_REAL_TOOLS=1 BEEHEST_BD_132="$(REAL_TOOLS_DIR)/bd" "$(GO_INSTALL_DIR)/gotestsum" --format standard-verbose -- -count=1 ./internal/realtools/
	PATH="$(REAL_TOOLS_DIR):$$PATH" BEEHEST_REAL_TOOLS=1 "$(GO_INSTALL_DIR)/gotestsum" --format standard-verbose -- -count=1 -run '^TestReal(OpenCode|Gemini)_' ./cmd/beehest/
	PATH="$(REAL_TOOLS_DIR)/opencode2:$(REAL_TOOLS_DIR):$$PATH" BEEHEST_REAL_TOOLS=1 BEEHEST_OPENCODE_2=1 "$(GO_INSTALL_DIR)/gotestsum" --format standard-verbose -- -count=1 -run '^TestRealOpenCode_' ./cmd/beehest/

test-real-slurm: gotestsum-install  ## Start the pinned Slurm container, run the Slurm adapter against it over ssh, and remove the container on every exit. Needs Docker. REAL_SLURM_RUN sets the -run pattern. Not part of check
	GOTESTSUM="$(GO_INSTALL_DIR)/gotestsum" sh scripts/real-slurm.sh

test-real-sky: gotestsum-install  ## Launch a real SkyPilot cluster, run the SkyPilot adapter against it, and delete the cluster on every exit. Needs sky and cloud access, and costs money. REAL_SKY_RUN sets the -run pattern. Not part of check
	GOTESTSUM="$(GO_INSTALL_DIR)/gotestsum" sh scripts/real-sky.sh

ai-rulez-version:  ## Fail unless ai-rulez is the version the gate expects
	@ai-rulez --version | grep -qx "ai-rulez version $(patsubst v%,%,$(AI_RULEZ_VERSION))" || { echo "ai-rulez $(AI_RULEZ_VERSION) is required, found: $$(ai-rulez --version). Run make ai-rulez-install. A new version can add rules: change AI_RULEZ_VERSION in its own pull request."; exit 1; }

format: lint-version  ## Format the Go code (gofumpt and goimports)
	golangci-lint fmt ./...

format-check: lint-version  ## Fail if the Go code is not formatted
	golangci-lint fmt --diff ./...

lint: lint-version  ## Lint the Go code
	golangci-lint run ./...

# GOOS=darwin makes golangci-lint and go vet load the files that build on macOS only, which a Linux run never reads.
lint-darwin: lint-version  ## Lint and vet the Go code as GOOS=darwin
	GOOS=darwin golangci-lint run ./...
	GOOS=darwin go vet ./...

vet:
	go vet ./...

# No package of the module may link DBOS Conductor, the enterprise module, viper or the shell interpreter. net/http and crypto/tls are allowed in dependencies: DBOS links both, and TestRun_OpensNoNetworkSocket proves beehest opens no connection. The depguard rule no-http-client keeps net/http out of beehest's own code.
deps: notices-check  ## Fail if the binary links a forbidden dependency or a licence notice is missing
	@if go list -deps ./... | grep -E '^(go\.dbos\.dev|github\.com/spf13/viper|mvdan\.cc/sh/v3/interp)'; then echo "forbidden dependency in the module"; exit 1; fi

# deadcode -test counts the tests as entry points, so it reports a function that nothing calls, not even a test.
deadcode:  ## Fail if a function is unreachable from main and from the tests
	@out="$$(deadcode -test ./...)" || exit 1; if [ -n "$$out" ]; then echo "$$out"; echo "unreachable functions: delete them"; exit 1; fi

vuln:  ## Fail on a known vulnerability the code can reach
	GOTELEMETRY=off govulncheck ./...

test:  ## Run the Go tests with the race detector and write coverage.out, the flow profiles and the JUnit reports in reports/
	@mkdir -p $(REPORT_DIR); rm -f $(REPORT_DIR)/junit-*.xml $(REPORT_DIR)/json-*.json $(REPORT_DIR)/json-runs.txt coverage.out coverage-flow-*.out coverage-cmd-*.out test-*.log
	@printf '%s\n' $(if $(RUN_OTHER),$(REPORT_DIR)/json-other.json) $(foreach s,$(RUN_CMD),$(REPORT_DIR)/json-cmd-$(s).json) $(foreach s,$(RUN_SHARDS),$(REPORT_DIR)/json-flow-$(s).json) > $(REPORT_DIR)/json-runs.txt
	$(if $(RUN_SHARDS),@go test $(GO_TEST_FLAGS) -list '.*' $(FLOW_PKG) | grep -E '^(Test|Example|Fuzz)' > $(FLOW_LIST); [ -s $(FLOW_LIST) ] || { echo "make test: go test listed no flow tests" >&2; $(GOTESTSUM)/junit-flow-build.xml --jsonfile $(REPORT_DIR)/json-flow-build.json -- $(GO_TEST_FLAGS) -run '^$$' $(FLOW_PKG) > test-flow-build.log 2>&1; echo "== test-flow-build.log"; cat test-flow-build.log; }; sh scripts/flow-shards.sh assign $(FLOW_LIST) $(FLOW_TIMES) $(FLOW_SHARD_COUNT) > $(FLOW_SHARD_FILE))
	@$(MAKE) --no-print-directory -k -j $(GO_TEST_RUNS) $(if $(RUN_OTHER),test-run-other) $(RUN_TARGETS)
	$(if $(RUN_SHARDS),@sh scripts/flow-shards.sh check $(FLOW_LIST) $(FLOW_TIMES) $(FLOW_PKG))
	$(if $(RUN_OTHER),go test -race -count=1 $(GO_TEST_DRIVER_PKGS))
	$(if $(RUN_OTHER),sh scripts/liter-llm-native-test.sh)

# ci-shards prints the number of flow shards and the job matrix of CI, both from FLOW_TIMES. The plan job of ci.yaml reads them.
.PHONY: ci-shards
ci-shards:
	@sh scripts/flow-shards.sh ci $(FLOW_TIMES) $(GO_TEST_TIMEOUT) $(CMD_SHARD_COUNT)

# test-times writes the whole FLOW_TIMES from the JUnit reports of the last "make test". Run "make test" first. test-times-new and
# "flow-shards.sh add" write only the lines that are missing.
test-times:  ## Write the recorded time of each flow test to scripts/flow-test-times.txt from the reports of the last make test
	@sh scripts/flow-shards.sh times $(FLOW_LIST) $(FLOW_TIMES) $(foreach s,$(FLOW_SHARDS),$(REPORT_DIR)/junit-flow-$(s).xml)

# test-times-new runs only the listed tests that have no line in FLOW_TIMES, in runs of FLOW_RUN_BYTES of names, and adds their lines. It changes no
# other line and runs no gate step. Run it on a quiet host.
test-times-new:  ## Run the flow tests with no recorded time and add a line for each to scripts/flow-test-times.txt
	@go test $(GO_TEST_FLAGS) -list '.*' $(FLOW_PKG) | grep -E '^(Test|Example|Fuzz)' > $(FLOW_LIST); [ -s $(FLOW_LIST) ] || { echo "make test-times-new: go test listed no flow tests" >&2; exit 1; }
	@times=$(FLOW_TIMES); [ -f $$times ] || times=/dev/null; \
	mkdir -p $(REPORT_DIR); \
	awk 'FILENAME == ARGV[1] { has[$$2] = 1; next } !($$1 in has) { if (len > 0 && len + length($$1) + 1 > $(FLOW_RUN_BYTES)) { print line; line = ""; len = 0 } line = line (len > 0 ? "|" : "") $$1; len += length($$1) + 1 } END { if (len > 0) print line }' $$times $(FLOW_LIST) > $(REPORT_DIR)/flow-new-runs.txt; \
	[ -s $(REPORT_DIR)/flow-new-runs.txt ] || { echo "make test-times-new: every flow test has a line in $(FLOW_TIMES)"; exit 0; }; \
	n=0; reports=; \
	while read -r names; do \
		n=$$((n + 1)); \
		GOMAXPROCS=$(GO_TEST_PROCS) $(GOTESTSUM)/junit-flow-new-$$n.xml --jsonfile $(REPORT_DIR)/json-flow-new-$$n.json -- $(GO_TEST_FLAGS) -run "^($$names)\$$" $(FLOW_PKG) || exit $$?; \
		reports="$$reports $(REPORT_DIR)/junit-flow-new-$$n.xml"; \
	done < $(REPORT_DIR)/flow-new-runs.txt; \
	sh scripts/flow-shards.sh add $(FLOW_LIST) $(FLOW_TIMES) $$reports

# One run of go test each: the other packages, and the flow tests that FLOW_LIST assigns to the shard. "test" starts the runs of the slice
# together, or GO_TEST_RUNS of them at once, and each run prints its own log when it ends. The recipe of "test" has no $(MAKE) in a line that does work, so make -n runs nothing.
.PHONY: test-run-other $(FLOW_RUN_TARGETS)
test-run-other: liter-llm-native
	GOMAXPROCS=$(GO_TEST_PROCS_HEAVY) $(GOTESTSUM)/junit-other.xml --jsonfile $(REPORT_DIR)/json-other.json -- $(GO_TEST_FLAGS) -covermode=atomic -coverprofile=coverage.out $$(go list ./... | grep -v '/internal/flow$$'$(if $(CMD_SHARDS), | grep -v '/cmd/beehest$$')) > test-other.log 2>&1; \
	rc=$$?; echo "== test-other.log"; cat test-other.log; exit $$rc

# The list of the units of cmd/beehest and their parts. A package that does not build lists no test: the run of no test then puts the build
# failure in a report, and the parts find no list and fail.
.PHONY: test-cmd-list $(CMD_RUN_TARGETS)
test-cmd-list: liter-llm-native
	@go test $(GO_TEST_FLAGS) -list '.*' $(CMD_PKG) | grep -E '^(Test|Example|Fuzz)' > $(CMD_LIST); [ -s $(CMD_LIST) ] || { echo "make test: go test listed no tests of cmd/beehest" >&2; $(GOTESTSUM)/junit-cmd-build.xml --jsonfile $(REPORT_DIR)/json-cmd-build.json -- $(GO_TEST_FLAGS) -run '^$$' $(CMD_PKG) > test-cmd-build.log 2>&1; echo "== test-cmd-build.log"; cat test-cmd-build.log; exit 1; }
	sh scripts/cmd-shards.sh units $(CMD_LIST) $(CMD_PKG)/testdata/e2e > $(CMD_UNITS)
	sh scripts/flow-shards.sh assign $(CMD_UNITS) /dev/null $(CMD_SHARD_COUNT) > $(CMD_SHARD_FILE)

# A part gets the cores of GO_TEST_PROCS_HEAVY, because its scripts run in parallel up to that number. After a run that passes, "check" fails
# the part when its report does not hold each of its tests and scripts. "share" then shows, after a red run too, how near the part, or a flow shard, is to GO_TEST_TIMEOUT.
$(CMD_RUN_TARGETS): test-run-cmd-%: test-cmd-list
	pattern=$$(sh scripts/cmd-shards.sh pattern $(CMD_SHARD_FILE) $*) || exit 1; \
	GOMAXPROCS=$(GO_TEST_PROCS_HEAVY) $(GOTESTSUM)/junit-cmd-$*.xml --jsonfile $(REPORT_DIR)/json-cmd-$*.json -- $(GO_TEST_FLAGS) -covermode=atomic -coverprofile=coverage-cmd-$*.out -run "$$pattern" $(CMD_PKG) > test-cmd-$*.log 2>&1; \
	rc=$$?; echo "== test-cmd-$*.log"; cat test-cmd-$*.log; \
	[ $$rc -ne 0 ] || sh scripts/cmd-shards.sh check $(CMD_SHARD_FILE) $* $(REPORT_DIR)/junit-cmd-$*.xml || exit 1; \
	[ ! -r $(REPORT_DIR)/junit-cmd-$*.xml ] || sh scripts/flow-shards.sh share $(REPORT_DIR)/junit-cmd-$*.xml "cmd part $*" $(GO_TEST_TIMEOUT) || [ $$rc -ne 0 ] || exit 1; \
	exit $$rc

$(FLOW_RUN_TARGETS): test-run-flow-%:
	[ -s $(FLOW_LIST) ] || { echo "make test: no list of the flow tests in $(FLOW_LIST)" >&2; exit 1; }; \
	names=$$(awk -v i=$* '$$2 == i { printf "%s%s", sep, $$1; sep = "|" }' $(FLOW_SHARD_FILE)); \
	GOMAXPROCS=$(GO_TEST_PROCS) $(GOTESTSUM)/junit-flow-$*.xml --jsonfile $(REPORT_DIR)/json-flow-$*.json -- $(GO_TEST_FLAGS) -covermode=atomic -coverprofile=coverage-flow-$*.out -run "^($$names)\$$" $(FLOW_PKG) > test-flow-$*.log 2>&1; \
	rc=$$?; echo "== test-flow-$*.log"; cat test-flow-$*.log; \
	[ ! -r $(REPORT_DIR)/junit-flow-$*.xml ] || sh scripts/flow-shards.sh share $(REPORT_DIR)/junit-flow-$*.xml "flow shard $*" $(GO_TEST_TIMEOUT) || [ $$rc -ne 0 ] || exit 1; \
	exit $$rc

test-examples:  ## Run the tests of the examples alone (a local loop; make test runs them too)
	go test -race -count=1 -timeout 120s ./exampletest/... ./examples/...

coverage:  ## Enforce the coverage gate on coverage.out, the flow profiles and the cmd profiles (run make test first)
	@bad=0; for s in $(FLOW_SHARDS); do [ -s coverage-flow-$$s.out ] || { echo "make coverage: coverage-flow-$$s.out is missing or empty, so shard $$s of make test did not finish (a timeout or a build failure). Run make test again." >&2; bad=1; }; done; for s in $(CMD_SHARDS); do [ -s coverage-cmd-$$s.out ] || { echo "make coverage: coverage-cmd-$$s.out is missing or empty, so part $$s of the cmd/beehest tests did not finish. Run make test again." >&2; bad=1; }; done; [ $$bad -eq 0 ]
	go-test-coverage --config=.go-test-coverage.yml --profile=$(FLOW_PROFILES)

smoke: build remedy  ## Run the built binary: --version prints and exits 0, the version command prints the same line and a build in a git checkout does not print dev, the upload-pack helper of the push answers, and the sandbox smoke gives the right verdict on generated transcripts
	$(BIN) --version | grep -q '^beehest '
	test "$$($(BIN) version)" = "$$($(BIN) --version)"
	if git rev-parse --is-inside-work-tree >/dev/null 2>&1; then test "$$($(BIN) --version)" != "beehest dev"; fi
	$(BIN) --beehest-upload-pack nope / / 2>&1 | grep -q '^beehest upload-pack: '
	$(REMEDY) --help | grep -q '^usage: remedy '
	sh scripts/smoke-sandbox-shapes.sh

smoke-agent: build  ## Run examples/local once with the real claude CLI (costs an agent run; not part of check)
	sh scripts/smoke-agent.sh

smoke-sandbox: build  ## Run two agent steps (three with SMOKE_EXTRA=1) with the real claude CLI and check what the sandbox denies and allows (costs an agent run, at most 0.30 USD; not part of check)
	sh scripts/smoke-sandbox.sh

check-darwin:  ## On a Mac: run the Seatbelt enforcer tests and the contract suite under the real sandbox-exec (not part of check)
	@test "$$(uname -s)" = Darwin || { echo "check-darwin needs a Mac: the Seatbelt code builds on darwin only"; exit 1; }
	go test -count=1 -v -run 'TestEnforcer_PassesTheContractSuite' ./internal/sandbox/seatbelt | grep -v '^=== ' | grep -q -e '--- PASS: TestEnforcer_PassesTheContractSuite' || { echo "the contract suite did not pass under the real enforcer (skipped or failed)"; exit 1; }
	go test -count=1 ./internal/sandbox/...

# Both mutation targets start 4 gremlins workers, set in .gremlins.yaml. To change the count, edit that file.
# Run on one package: make mutation PKG=./internal/cli
# PKG is a folder, never a "..." pattern: gremlins reads "./internal/..." as a folder name, finds no file and passes. The target refuses such a PKG.
mutation:
	@case "$(PKG)" in *...*) echo 'PKG=$(PKG) holds "...": gremlins reads it as a folder name and mutates nothing. Name one folder, such as PKG=./internal/cli'; exit 2;; esac
	gremlins unleash $(or $(PKG),.)

# Per-PR run: mutate only the Go lines that differ from BASE, the branch the pull request targets. BASE is required: make mutation-pr BASE=origin/integration/r1
# Needs git, go, gremlins, jq and timeout (or gtimeout) on the path; MUTATION_TIMEOUT sets the limit, a positive whole number of seconds (default 3600 when the diff changes a non-test Go file in internal/flow or below it, otherwise 1200).
# Starts gremlins once for each changed folder (a folder below another changed folder is covered by the upper one), so the coverage run reads those packages only. MUTATION_TIMEOUT is one deadline for all starts and also the -timeout of the coverage run.
# In internal/flow the tests of the changed test files run first, and each mutant that they do not kill runs against every test of the folder.
# A run that passes the limit, or that leaves a mutant not judged, prints "mutation-pr: no verdict: <reason>" and exits 1.
# Fails when no mutant applies or one lives. A diff with no Go source change is not applicable and passes. A diff whose changed lines hold no operator that gremlins mutates is "no candidate" and passes.
mutation-pr:
	sh scripts/mutation-pr.sh "$(BASE)"

governance-generate: ai-rulez-version  ## Generate the agent files from .ai-rulez/
	ai-rulez generate --no-self-mcp

governance-validate: ai-rulez-version
	ai-rulez validate

governance-verify: governance-validate  ## Validate the config and render it without writing files
	ai-rulez generate --dry-run --no-self-mcp --quiet

docs-blocks:  ## Rewrite the lists of the building blocks in the README and in docs/building-blocks.md from the step modules
	go test ./internal/cli -run 'TestBuildingBlocks_' -count=1 -args -update-blocks

chat-commands:  ## Rewrite the Claude Code, Codex and OpenCode command files from the list in internal/chatcommands
	go test ./cmd/beehest -run 'TestChatCommands_' -count=1 -args -update

clean:
	go clean -cache -testcache

check: format-check lint lint-darwin vet deps deadcode vuln test coverage smoke governance-verify  ## The full gate (same as CI)
