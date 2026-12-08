package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/behaviorcompare"
	"github.com/onebox-faas/faas/pkg/chaos"
	"github.com/onebox-faas/faas/pkg/rehearsalobj"
	"github.com/onebox-faas/faas/pkg/rehearsalpg"
	"github.com/onebox-faas/faas/pkg/rehearsalresume"
	"github.com/onebox-faas/faas/pkg/rehearsalwork"
	"github.com/onebox-faas/faas/pkg/wire"
	"gopkg.in/yaml.v3"
)

// Scenario files may declare HTTP checks or run application-owned commands.
// Gregale owns the expiring environment and lifecycle evidence.
type testManifest struct {
	AssertionProfiles map[string]testAssertionProfile `yaml:"assertion_profiles,omitempty"`
	Version           int                             `yaml:"version"`
	Scenarios         map[string]testScenario         `yaml:"scenarios"`
	Suites            map[string]testSuite            `yaml:"suites,omitempty"`
}

type testScenario struct {
	efficiencyIdleGap time.Duration
	SuspendResume     *testSuspendResumeSpec    `yaml:"suspend_resume,omitempty" json:"suspend_resume,omitempty"`
	ManagedWork       *rehearsalwork.Plan       `yaml:"managed_work,omitempty" json:"managed_work,omitempty"`
	ObjectsFixture    *testObjectSpec           `yaml:"objects_fixture,omitempty" json:"objects_fixture,omitempty"`
	PostgresFixture   *testPostgresSpec         `yaml:"postgres_fixture,omitempty" json:"postgres_fixture,omitempty"`
	CommandExecution  *testCommandExecutionSpec `yaml:"command_execution,omitempty" json:"command_execution,omitempty"`
	Actions           *testActionSpec           `yaml:"actions,omitempty" json:"actions,omitempty"`
	Behavior          *testBehaviorSpec         `yaml:"behavior,omitempty" json:"behavior,omitempty"`
	Resilience        *testResilienceSpec       `yaml:"resilience,omitempty"`
	Project           string                    `yaml:"project"`
	Source            string                    `yaml:"source"`
	FromBranch        *testBranchSource         `yaml:"from_branch,omitempty" json:"from_branch,omitempty"`
	Secrets           map[string]string         `yaml:"secrets"`
	Consumers         []testConsumer            `yaml:"consumers"`
	ConsumerAuthMode  string                    `yaml:"consumer_auth_mode"`
	Simulation        []string                  `yaml:"simulation"`
	Services          map[string]testService    `yaml:"services"`
	Trigger           []string                  `yaml:"trigger"`
	Command           []string                  `yaml:"command"`
	GRPC              *testGRPCConfig           `yaml:"grpc,omitempty" json:"grpc,omitempty"`
	Requests          []testHTTPRequest         `yaml:"requests"`
	Checks            []testHTTPRequest         `yaml:"checks"`
	Steps             []testScenarioStep        `yaml:"steps,omitempty"`
	Setup             [][]string                `yaml:"setup"`
	Cleanup           [][]string                `yaml:"cleanup"`
	Postgres          bool                      `yaml:"postgres"`
	Buckets           []testBucket              `yaml:"buckets"`
	WaitFor           testWaitFor               `yaml:"wait_for"`
	Timeout           string                    `yaml:"timeout"`
	Load              *testLoadSpec             `yaml:"load"`
	Local             *testLocalAppSpec         `yaml:"local"`
	TCPPorts          []int                     `yaml:"tcp_ports,omitempty"`
	Chaos             *testChaosSpec            `yaml:"chaos,omitempty"`
}

type testScenarioStep struct {
	Name       string            `yaml:"name"`
	Chaos      *testChaosSpec    `yaml:"chaos,omitempty"`
	ClearChaos bool              `yaml:"clear_chaos,omitempty"`
	Restart    *testRestartSpec  `yaml:"restart,omitempty"`
	Command    []string          `yaml:"command,omitempty"`
	Requests   []testHTTPRequest `yaml:"requests,omitempty"`
	Checks     []testHTTPRequest `yaml:"checks,omitempty"`
	Load       *testLoadSpec     `yaml:"load,omitempty"`
}

type testService struct {
	TCPPorts        []int             `yaml:"tcp_ports,omitempty"`
	Upstream        string            `yaml:"upstream,omitempty"`
	EgressAllowlist []string          `yaml:"egress_allowlist,omitempty"`
	Source          string            `yaml:"source"`
	FromBranch      *testBranchSource `yaml:"from_branch,omitempty"`
	Fixture         string            `yaml:"fixture"`
	FailFirst       int               `yaml:"fail_first"`
	Postgres        bool              `yaml:"postgres"`
	Secrets         map[string]string `yaml:"secrets"`
	AsyncRoutes     []testAsyncRoute  `yaml:"async_routes"`
}

type testAsyncRoute struct {
	Path        string           `yaml:"path"`
	Methods     []string         `yaml:"methods"`
	RetryPolicy *testRetryPolicy `yaml:"retry_policy"`
}

type testRetryPolicy struct {
	MaxAttempts   int     `yaml:"max_attempts"`
	BaseSeconds   float64 `yaml:"base_seconds"`
	MaxSeconds    float64 `yaml:"max_seconds"`
	JitterSeconds float64 `yaml:"jitter_seconds"`
}

type testConsumer struct {
	Name   string   `yaml:"name"`
	Scopes []string `yaml:"scopes"`
}

type testWaitFor struct {
	QueueIdle   bool                   `yaml:"queue_idle"`
	Invocations []testInvocationOutput `yaml:"invocations"`
	Objects     []testObjectOutput     `yaml:"objects"`
	Deliveries  []testDeliveryOutput   `yaml:"deliveries"`
}

type testInvocationOutput struct {
	Service     string `yaml:"service"`
	TriggerKey  string `yaml:"trigger_key"`
	MinAttempts int    `yaml:"min_attempts"`
}

type testInvocationEvidence struct {
	Service  string `json:"service"`
	ID       string `json:"id"`
	State    string `json:"state"`
	Attempts int    `json:"attempts"`
}

type testDeliveryOutput struct {
	Service     string `yaml:"service"`
	MinAttempts int    `yaml:"min_attempts"`
	LastStatus  int    `yaml:"last_status"`
}

type testDeliveryEvidence struct {
	Service  string `json:"service"`
	Attempts int    `json:"attempts"`
	Statuses []int  `json:"statuses"`
}

type testObjectOutput struct {
	Bucket        string `yaml:"bucket"`
	Prefix        string `yaml:"prefix"`
	MinCount      int    `yaml:"min_count"`
	MinTotalBytes int64  `yaml:"min_total_bytes"`
}

type testOutputEvidence struct {
	Bucket     string `json:"bucket"`
	Prefix     string `json:"prefix"`
	Count      int    `json:"count"`
	TotalBytes int64  `json:"total_bytes"`
}

type testBucket struct {
	Name       string `yaml:"name"`
	Service    string `yaml:"service"`
	Prefix     string `yaml:"prefix"`
	Region     string `yaml:"region"`
	Permission string `yaml:"permission"`
}

type testBucketRef struct {
	// ID addresses the bucket in the API; Name is what the workload sees.
	ID      string
	Name    string
	AppSlug string
}

var testBucketPrefixPattern = regexp.MustCompile(`^[A-Z][A-Z0-9_]{0,47}$`)
var testTriggerKeyPattern = regexp.MustCompile(`^[a-z][a-z0-9_]{0,63}$`)

type testWakeEvidence struct {
	Header   string `json:"header,omitempty"`
	WakeID   string `json:"wake_id,omitempty"`
	Method   string `json:"method,omitempty"`
	Status   int    `json:"status,omitempty"`
	Requests int    `json:"requests"`
	// EdgeAnswered counts requests the gateway answered without the VM
	// (the edge health answer); they carry no wake evidence.
	EdgeAnswered int `json:"edge_answered,omitempty"`
}

type testServiceWakeEvidence struct {
	WakeID string `json:"wake_id"`
	Method string `json:"method"`
}

type testServiceHotEvidence struct {
	RequestID       string   `json:"request_id,omitempty"`
	InstanceID      string   `json:"instance_id,omitempty"`
	Status          int      `json:"status,omitempty"`
	Transport       string   `json:"transport,omitempty"`
	NoNewWake       bool     `json:"no_new_wake,omitempty"`
	PlannedRestarts []string `json:"planned_restarts,omitempty"`
}

type testRunReceipt struct {
	Efficiency             []testEfficiencySample             `json:"efficiency,omitempty"`
	SuspendResume          *rehearsalresume.Evidence          `json:"suspend_resume,omitempty"`
	ColdWake               map[string]testServiceWakeEvidence `json:"cold_wake,omitempty"`
	Commands               []testContainedCommandReceipt      `json:"commands,omitempty"`
	Actions                *testActionEvidence                `json:"actions,omitempty"`
	Behavior               *behaviorcompare.Evidence          `json:"behavior,omitempty"`
	Objects                *rehearsalobj.Evidence             `json:"objects,omitempty"`
	Postgres               *rehearsalpg.Evidence              `json:"postgres,omitempty"`
	CampaignSeed           *testCampaignSeedSetting           `json:"campaign_seed,omitempty"`
	Minimization           *testFaultMinimizationEvidence     `json:"minimization,omitempty"`
	Replay                 *testReplayManifest                `json:"replay,omitempty"`
	ReplayOf               string                             `json:"replay_of,omitempty"`
	FailureDiagnostics     *testRecoveryFailureDiagnostics    `json:"failure_diagnostics,omitempty"`
	RecoveryRegression     *testRecoveryRegressionEvidence    `json:"recovery_regression,omitempty"`
	RecoveryWorkloadSHA256 string                             `json:"recovery_workload_sha256,omitempty"`
	SweepRegression        *testSweepRegressionEvidence       `json:"sweep_regression,omitempty"`
	Sweep                  *testFaultSweepSetting             `json:"sweep,omitempty"`
	FaultMatrix            *testFaultMatrixEvidence           `json:"fault_matrix,omitempty"`
	Resilience             *testResilienceEvidence            `json:"resilience,omitempty"`
	Suite                  string                             `json:"suite,omitempty"`
	Scenario               string                             `json:"scenario"`
	Profile                string                             `json:"profile"`
	Engine                 string                             `json:"engine"`
	Case                   string                             `json:"case,omitempty"`
	Attempt                int                                `json:"attempt"`
	StartedAt              time.Time                          `json:"started_at"`
	FinishedAt             time.Time                          `json:"finished_at"`
	DurationMS             int64                              `json:"duration_ms"`
	Phases                 []testPhaseEvidence                `json:"phases,omitempty"`
	RunID                  string                             `json:"run_id,omitempty"`
	DeployRunID            string                             `json:"deploy_run_id,omitempty"`
	AppSlug                string                             `json:"app_slug,omitempty"`
	DeploymentID           string                             `json:"deployment_id,omitempty"`
	SourceSHA256           string                             `json:"source_sha256,omitempty"`
	Services               map[string]string                  `json:"services,omitempty"`
	WorkloadDeploymentIDs  map[string]string                  `json:"workload_deployment_ids,omitempty"`
	WorkloadAppIDs         map[string]string                  `json:"workload_app_ids,omitempty"`
	AsyncRoutes            map[string][]string                `json:"async_routes,omitempty"`
	ServiceWake            map[string]testServiceWakeEvidence `json:"service_wake,omitempty"`
	ServiceHot             map[string]testServiceHotEvidence  `json:"service_hot,omitempty"`
	Status                 string                             `json:"status"`
	SkipReason             string                             `json:"skip_reason,omitempty"`
	Error                  string                             `json:"error,omitempty"`
	CleanupError           string                             `json:"cleanup_error,omitempty"`
	Buckets                []string                           `json:"buckets,omitempty"`
	Evidence               *testWakeEvidence                  `json:"evidence,omitempty"`
	Outputs                []testOutputEvidence               `json:"outputs,omitempty"`
	Invocations            []testInvocationEvidence           `json:"invocations,omitempty"`
	Deliveries             []testDeliveryEvidence             `json:"deliveries,omitempty"`
	QueueIdle              bool                               `json:"queue_idle,omitempty"`
	Diagnostics            map[string]testWorkloadDiagnostics `json:"diagnostics,omitempty"`
	Requests               []testHTTPRequestEvidence          `json:"requests,omitempty"`
	Steps                  []testScenarioStepEvidence         `json:"steps,omitempty"`
	Load                   *testLoadEvidence                  `json:"load,omitempty"`
	LocalApp               *testLocalAppEvidence              `json:"local_app,omitempty"`
	Chaos                  *testChaosEvidence                 `json:"chaos,omitempty"`
	Baseline               *testBaselineEvidence              `json:"baseline,omitempty"`
}

type testScenarioStepEvidence struct {
	Name         string                            `json:"name"`
	StartedAt    time.Time                         `json:"started_at"`
	FinishedAt   time.Time                         `json:"finished_at"`
	DurationMS   int64                             `json:"duration_ms"`
	Status       string                            `json:"status"`
	Chaos        *testChaosEvidence                `json:"chaos,omitempty"`
	FaultCleared bool                              `json:"fault_cleared,omitempty"`
	Restart      *testRestartEvidence              `json:"restart,omitempty"`
	Requests     []testHTTPRequestEvidence         `json:"requests,omitempty"`
	Load         *testLoadEvidence                 `json:"load,omitempty"`
	Relative     *testStagedLoadComparisonEvidence `json:"relative,omitempty"`
	Error        string                            `json:"error,omitempty"`
}

type testStagedLoadComparisonEvidence struct {
	BaselineStep              string                            `json:"baseline_step"`
	Status                    string                            `json:"status"`
	Attempts                  int                               `json:"attempts,omitempty"`
	ElapsedMS                 int64                             `json:"elapsed_ms,omitempty"`
	ConsecutivePasses         int                               `json:"consecutive_passes,omitempty"`
	RequiredConsecutivePasses int                               `json:"required_consecutive_passes,omitempty"`
	Checks                    []testStagedLoadComparisonCheck   `json:"checks,omitempty"`
	History                   []testStagedLoadComparisonAttempt `json:"history,omitempty"`
}

type testStagedLoadComparisonAttempt struct {
	Number            int                             `json:"number"`
	DurationMS        int64                           `json:"duration_ms"`
	Status            string                          `json:"status"`
	LoadStatus        string                          `json:"load_status"`
	ComparisonStatus  string                          `json:"comparison_status"`
	ConsecutivePasses int                             `json:"consecutive_passes"`
	Error             string                          `json:"error,omitempty"`
	Checks            []testStagedLoadComparisonCheck `json:"checks,omitempty"`
}

type testStagedLoadComparisonCheck struct {
	Step             string  `json:"step,omitempty"`
	BaselineHTTPStep string  `json:"baseline_http_step,omitempty"`
	CurrentHTTPStep  string  `json:"current_http_step,omitempty"`
	Metric           string  `json:"metric"`
	Operator         string  `json:"operator"`
	Baseline         float64 `json:"baseline"`
	Current          float64 `json:"current"`
	Delta            float64 `json:"delta"`
	Limit            float64 `json:"limit"`
	Passed           bool    `json:"passed"`
	Error            string  `json:"error,omitempty"`
}

type testChaosEvidence struct {
	CorrelationCounts map[string]int64        `json:"-"`
	ExpiresAt         time.Time               `json:"expires_at"`
	RulesInstalled    int                     `json:"rules_installed"`
	Generation        string                  `json:"-"`
	Rules             []chaos.Rule            `json:"rules"`
	Matches           []testChaosRuleEvidence `json:"matches,omitempty"`
}

type testChaosRuleEvidence struct {
	Rule        chaos.Rule `json:"rule"`
	Matches     int64      `json:"matches"`
	TCPAttempts *int64     `json:"tcp_attempts,omitempty"`
	MinMatches  int64      `json:"min_matches,omitempty"`
}

func cmdTest(args []string) int {
	return cmdTestWithChaos(args, nil)
}

func cmdTestWithChaos(args []string, chaosOverride *testChaosSpec) int {
	if len(args) > 0 && args[0] == "rehearse" {
		if chaosOverride != nil {
			return printErr("Invalid rehearsal", errors.New("rehearsals use the trusted scenario's declared faults"))
		}
		return cmdTestRehearse(args[1:])
	}
	if len(args) > 0 && args[0] == "recovery-trend" {
		if chaosOverride != nil {
			return printErr("Invalid trend options", errors.New("recovery trends cannot override chaos"))
		}
		return cmdTestRecoveryTrend(args[1:])
	}
	if len(args) > 0 && args[0] == "coverage-trend" {
		if chaosOverride != nil {
			return printErr("Invalid trend options", errors.New("coverage trends cannot override chaos"))
		}
		return cmdTestCoverageTrend(args[1:])
	}

	if len(args) > 0 && args[0] == "minimize" {
		if chaosOverride != nil {
			return printErr("Invalid minimization", errors.New("minimization cannot override chaos"))
		}
		return cmdTestMinimize(args[1:])
	}

	if len(args) > 0 && args[0] == "replay" {
		if chaosOverride != nil {
			return printErr("Invalid replay", errors.New("replay cannot override chaos"))
		}
		return cmdTestReplay(args[1:])
	}
	if len(args) > 0 && args[0] == "init" {
		if chaosOverride != nil {
			return printErr("Invalid chaos command", errors.New("chaos injection requires a declared scenario run"))
		}
		return cmdTestInit(args[1:])
	}
	if len(args) > 0 && args[0] == "import" {
		if chaosOverride != nil {
			return printErr("Invalid chaos command", errors.New("chaos injection requires a declared scenario run"))
		}
		return cmdTestImport(args[1:])
	}
	if len(args) > 0 && args[0] == "compare" {
		if chaosOverride != nil {
			return printErr("Invalid chaos command", errors.New("chaos injection requires a declared scenario run"))
		}
		return cmdTestCompare(args[1:])
	}
	if len(args) > 0 && args[0] == "ci" {
		if chaosOverride != nil {
			return printErr("Invalid chaos command", errors.New("chaos injection requires a declared scenario run"))
		}
		return cmdTestCI(args[1:])
	}
	fs := newFlagSet("test", flag.ContinueOnError)
	scenarioName := fs.String("scenario", "", "scenario name from the manifest")
	suiteName := fs.String("suite", "", "named suite from the manifest (runs members in declaration order)")
	failFast := fs.Bool("fail-fast", false, "stop after the first failed run and its cleanup")
	validateOnly := fs.Bool("validate", false, "validate scenario sources without platform access")
	preflightOnly := fs.Bool("preflight", false, "check account capacity before provisioning")
	engine := fs.String("engine", "real-vm", "real-vm, local, or simulated")
	baseURL := fs.String("base-url", "", "loopback origin or https://<app>.gregale.dev (optional with local.command)")
	dataPath := fs.String("data", "", "JSON or CSV case data: one run per row (real-vm: one deploy per profile, shared by every row)")
	load := fs.Bool("load", false, "run native HTTP journeys concurrently with the local engine")
	vus := fs.Int("vus", 0, "concurrent users or arrival-rate concurrency cap (1..50, default 1)")
	rate := fs.Int("rate", 0, "target journeys per second with --load and duration (1..1000)")
	iterations := fs.Int("iterations", 0, "total journeys for --load (1..10000, default 100)")
	duration := fs.String("duration", "", "schedule journeys for this duration with --load (1s..5m)")
	pacing := fs.String("pacing", "", "pause between each user's load journeys (0s..1m)")
	progress := fs.Bool("progress", false, "print live load progress to stderr")
	sweepBaselinePath := fs.String("sweep-baseline", "", "compare resilience sweeps with a saved JSON report")
	recoveryBaselinePath := fs.String("recovery-baseline", "", "compare resilience recovery with a saved successful JSON report")
	baselinePath := fs.String("baseline", "", "compare local load with a saved successful JSON report")
	profile := fs.String("profile", "all", "warm, cold, restored, or all")
	repeat := fs.Int("repeat", 1, "runs per lifecycle profile or local case (1..20)")
	maxWorkloadMinutes := fs.Int("max-workload-minutes", 0, "maximum estimated VM workload-minutes for this command (0 disables guard)")
	manifestPath := fs.String("manifest", "gregale-test.yaml", "scenario manifest path")
	reportPath := fs.String("report", "", "write a JSON report to this path")
	junitPath := fs.String("junit", "", "write a JUnit XML report to this path")
	htmlPath := fs.String("html", "", "write a standalone HTML report to this path")
	verbose := fs.Bool("verbose", false, "stream each test workload's full deploy output")
	if err := fs.Parse(args); err != nil {
		return 1
	}
	if rejectUnexpectedFlagArgs(fs) {
		return 1
	}
	if err := validateTestReportInputs([]string{*manifestPath, *dataPath, *baselinePath, *recoveryBaselinePath, *sweepBaselinePath}, *reportPath, *junitPath, *htmlPath); err != nil {
		return printErr("Invalid test report paths", err)
	}
	testReportSourceExcludes = absoluteTestOutputPaths(*reportPath, *junitPath, *htmlPath)
	testReplayManifestPath = *manifestPath
	testVerboseDeploy = *verbose
	defer func() { testReportSourceExcludes, testReplayManifestPath, testVerboseDeploy = nil, "", false }()
	loadOverrides := testLoadOverrides{VUs: *vus, Iterations: *iterations, Rate: *rate, Duration: *duration, Pacing: *pacing}
	fs.Visit(func(selected *flag.Flag) {
		switch selected.Name {
		case "vus":
			loadOverrides.VUsSet = true
		case "iterations":
			loadOverrides.IterationsSet = true
		case "rate":
			loadOverrides.RateSet = true
		case "duration":
			loadOverrides.DurationSet = true
		case "pacing":
			loadOverrides.PacingSet = true
		}
	})
	if !*load && (loadOverrides.VUsSet || loadOverrides.IterationsSet || loadOverrides.RateSet || loadOverrides.DurationSet || loadOverrides.PacingSet || *progress) {
		return printErr("Invalid load options", errors.New("--vus, --iterations, --rate, --duration, --pacing, and --progress require --load"))
	}
	if *sweepBaselinePath != "" && (*validateOnly || *preflightOnly || *baselinePath != "" || *recoveryBaselinePath != "") {
		return printErr("Invalid sweep baseline options", errors.New("--sweep-baseline requires execution and cannot combine baseline types"))
	}
	if *recoveryBaselinePath != "" && (*validateOnly || *preflightOnly || *baselinePath != "") {
		return printErr("Invalid recovery baseline options", errors.New("--recovery-baseline requires execution and cannot be combined with --baseline"))
	}
	if *baselinePath != "" && (!*load || *validateOnly || *preflightOnly) {
		return printErr("Invalid baseline options", errors.New("--baseline requires --load and test execution"))
	}
	if *repeat < 1 || *repeat > 20 {
		return printErr("Invalid repeat count", errors.New("--repeat must be between 1 and 20"))
	}
	if *maxWorkloadMinutes < 0 {
		return printErr("Invalid workload-minute limit", errors.New("--max-workload-minutes must be zero or greater"))
	}
	if (*validateOnly && *preflightOnly) || ((*validateOnly || *preflightOnly) && (*reportPath != "" || *junitPath != "" || *htmlPath != "")) {
		return printErr("Invalid test options", errors.New("validation and preflight do not run scenarios or write reports"))
	}
	if *scenarioName != "" && *suiteName != "" {
		return printErr("Invalid test selection", errors.New("--scenario and --suite are mutually exclusive"))
	}
	if *scenarioName == "" && *suiteName == "" && !*validateOnly {
		return printErr("Scenario required", errors.New("pass --scenario NAME or --suite NAME"))
	}
	if *failFast && (*validateOnly || *preflightOnly) {
		return printErr("Invalid test options", errors.New("--fail-fast applies only to test execution"))
	}
	if *suiteName != "" {
		if chaosOverride != nil {
			return printErr("Invalid chaos selection", errors.New("chaos injection requires --scenario, not --suite"))
		}
		if *dataPath != "" {
			return printErr("Invalid suite data", errors.New("declare data on suite members instead of using --data with --suite"))
		}
		options := testSuiteOptions{
			Engine: *engine, Profile: *profile, BaseURL: *baseURL, Repeat: *repeat,
			Load: *load, LoadOverrides: loadOverrides, Progress: *progress,
			BaselinePath: *baselinePath, RecoveryBaselinePath: *recoveryBaselinePath, SweepBaselinePath: *sweepBaselinePath,
			MaxWorkloadMinutes: *maxWorkloadMinutes, Validate: *validateOnly, Preflight: *preflightOnly,
		}
		fs.Visit(func(selected *flag.Flag) {
			options.EngineSet = options.EngineSet || selected.Name == "engine"
			options.ProfileSet = options.ProfileSet || selected.Name == "profile"
		})
		return cmdTestSuite(*manifestPath, *suiteName, options, *failFast, *reportPath, *junitPath, *htmlPath)
	}
	if *load && *engine != "local" {
		return printErr("Invalid load engine", errors.New("--load currently requires --engine local"))
	}
	if *engine != "local" && *baseURL != "" {
		return printErr("Invalid local test options", errors.New("--base-url applies only to --engine local"))
	}
	if *engine == "simulated" && *dataPath != "" {
		return printErr("Invalid test case data", errors.New("--data applies only to --engine local or real-vm"))
	}
	var profiles []string
	switch *engine {
	case "real-vm":
		var err error
		profiles, err = selectedTestProfiles(*profile)
		if err != nil {
			return printErr("Invalid profile", err)
		}
	case "simulated", "local":
		explicitProfile := false
		fs.Visit(func(selected *flag.Flag) { explicitProfile = explicitProfile || selected.Name == "profile" })
		if explicitProfile {
			return printErr("Invalid profile", errors.New("--profile applies only to real-vm tests"))
		}
		if *engine == "local" {
			if *maxWorkloadMinutes > 0 {
				return printErr("Invalid local test options", errors.New("--max-workload-minutes applies only to real-vm tests"))
			}
			if *baseURL != "" {
				resolvedURL, err := validateLocalTestURL(*baseURL)
				if err != nil {
					return printErr("Invalid local test URL", err)
				}
				*baseURL = resolvedURL
			}
		}
	default:
		return printErr("Invalid engine", fmt.Errorf("engine %q is invalid; use real-vm, local, or simulated", *engine))
	}
	cases, dataFields, err := readTestData(*dataPath)
	if err != nil {
		return printErr("Invalid test case data", err)
	}
	scenarios, sourceDir, err := readTestManifestForScenario(*manifestPath, *scenarioName, dataFields)
	if err != nil {
		return printErr("Invalid scenario manifest", err)
	}
	for name, scenario := range scenarios {
		if *scenarioName != "" && name != *scenarioName {
			continue
		}
		if err := validateTestReportInputs(testScenarioInputPaths(scenario, sourceDir), *reportPath, *junitPath, *htmlPath); err != nil {
			return printErr("Invalid test report paths", err)
		}
		if err := validateTestGRPCDefinitions(context.Background(), sourceDir, scenario); err != nil {
			return printErr("Invalid scenario manifest", fmt.Errorf("scenario %q: %w", name, err))
		}
		if !*load {
			httpScenario := scenario
			httpScenario.Load = nil
			if err := validateTestHTTPRequestsWithData(httpScenario, dataFields); err != nil {
				return printErr("Invalid scenario execution", fmt.Errorf("scenario %q: %w", name, err))
			}
		} else if err := validateTestGRPCLoad(scenario, true); err != nil {
			return printErr("Invalid scenario execution", fmt.Errorf("scenario %q: %w", name, err))
		}
		if err := validateTestScenarioExecution(scenario, *engine, profiles...); err != nil {
			return printErr("Invalid scenario execution", err)
		}
		if *engine == "real-vm" && hasTestCaseData(cases) {
			if err := validateRealVMCaseData(scenario, false); err != nil {
				return printErr("Invalid case data", fmt.Errorf("scenario %q: %w", name, err))
			}
		}
		if scenario.CommandExecution != nil && *load {
			return printErr("Invalid contained command recipe", errors.New("contained commands do not support load overrides"))
		}
	}
	loadConfigs := make(map[string]*testLoadConfig)
	if *load {
		for name, scenario := range scenarios {
			if *scenarioName != "" && name != *scenarioName {
				continue
			}
			cfg, err := resolveTestLoadConfig(scenario, loadOverrides)
			if err != nil {
				return printErr("Invalid load scenario", fmt.Errorf("scenario %q: %w", name, err))
			}
			if *progress {
				cfg.Progress = func(update testLoadProgress) { printTestLoadProgress(osStderr, update) }
			}
			loadConfigs[name] = cfg
		}
	}
	if *validateOnly {
		// `gregale test chaos --validate` also checks the command-line plan
		// against the scenario's workloads, not only the manifest.
		if chaosOverride != nil {
			scenario, ok := scenarios[*scenarioName]
			if !ok {
				return printErr("Unknown scenario", fmt.Errorf("%q is not declared in %s", *scenarioName, *manifestPath))
			}
			if title, err := applyTestChaosOverride(&scenario, chaosOverride, *engine); err != nil {
				return printErr(title, err)
			}
		}
		return validateTestManifestForEngine(scenarios, sourceDir, *scenarioName, *engine, profiles...)
	}
	if *preflightOnly {
		if *engine != "real-vm" {
			return printErr("Invalid preflight", errors.New("--preflight applies only to real-vm tests"))
		}
		if _, err := collectTestValidation(scenarios, sourceDir, *scenarioName); err != nil {
			return printErr("Invalid scenario source", err)
		}
		// A preflight answers "would this run start?", so it applies the same
		// workload guard the run applies (suite preflights already did).
		if *maxWorkloadMinutes > 0 {
			if estimate := estimateTestWorkloadMinutes(scenarios[*scenarioName], len(profiles)*(*repeat)*testCaseRunCount(cases)); estimate > *maxWorkloadMinutes {
				return printErr("Test resource guard exceeded", fmt.Errorf("up to %d workload-minutes exceed --max-workload-minutes %d; select fewer profiles or attempts, or raise the limit", estimate, *maxWorkloadMinutes))
			}
		}
		client, err := authedClient()
		if err != nil {
			return printErr("Not logged in", err)
		}
		return runTestPreflight(context.Background(), client, *scenarioName, scenarios[*scenarioName], profiles, *repeat)
	}
	scenario, ok := scenarios[*scenarioName]
	if !ok {
		return printErr("Unknown scenario", fmt.Errorf("%q is not declared in %s", *scenarioName, *manifestPath))
	}
	if title, err := applyTestChaosOverride(&scenario, chaosOverride, *engine); err != nil {
		return printErr(title, err)
	}
	if len(scenario.Steps) > 0 && *engine != "real-vm" {
		return printErr("Invalid staged scenario engine", errors.New("staged scenarios require --engine real-vm"))
	}
	if *engine == "real-vm" {
		if err := validateTestCampaignGuidanceOptions(scenario, *scenarioName, profiles, []string{*reportPath, *junitPath, *htmlPath}); err != nil {
			return printErr("Invalid campaign guidance", err)
		}
		if err := validateTestCampaignCoverageBatch(scenario, len(profiles)*(*repeat)); err != nil {
			return printErr("Campaign resource guard exceeded", err)
		}
	}
	if *engine == "real-vm" && *maxWorkloadMinutes > 0 {
		estimate := estimateTestWorkloadMinutes(scenario, len(profiles)*(*repeat)*testCaseRunCount(cases))
		if estimate > *maxWorkloadMinutes {
			return printErr("Test resource guard exceeded", fmt.Errorf("up to %d workload-minutes exceed --max-workload-minutes %d; select fewer profiles or attempts, or raise the limit", estimate, *maxWorkloadMinutes))
		}
	}
	var client *Client
	if *engine == "real-vm" {
		if _, err := collectTestValidation(scenarios, sourceDir, *scenarioName); err != nil {
			return printErr("Invalid scenario source", err)
		}
		client, err = authedClient()
		if err != nil {
			return printErr("Not logged in", err)
		}
	} else if *engine == "simulated" && len(scenario.Simulation) == 0 {
		return printErr("No simulation", errNoSimulationCommand(*scenarioName))
	} else if *engine == "local" {
		if err := validateLocalTestScenario(scenario); err != nil {
			return printErr("Invalid local scenario", err)
		}
		if *baseURL == "" && scenario.Local == nil {
			return printErr("Invalid local test URL", errors.New("--engine local requires --base-url or a local.command in the scenario"))
		}
	}
	prepared := testPreparedScenario{
		Name: *scenarioName, Scenario: scenario, ManifestDir: sourceDir,
		Engine: *engine, Profiles: profiles, Cases: cases, BaseURL: *baseURL, Load: loadConfigs[*scenarioName],
	}
	return executePreparedTests(client, "", []testPreparedScenario{prepared}, *repeat, *failFast, *reportPath, *junitPath, *htmlPath, *baselinePath, *recoveryBaselinePath, *sweepBaselinePath)
}

func selectedTestProfiles(profile string) ([]string, error) {
	switch profile {
	case "all":
		return []string{"warm", "cold", "restored"}, nil
	case "warm", "cold", "restored":
		return []string{profile}, nil
	default:
		return nil, fmt.Errorf("profile %q is invalid; use warm, cold, restored, or all", profile)
	}
}

func readTestManifest(path string, dataFields ...string) (map[string]testScenario, string, error) {
	return readTestManifestForScenario(path, "", dataFields)
}

func readTestManifestForScenario(path, selected string, dataFields []string) (map[string]testScenario, string, error) {
	manifest, dir, err := readTestManifestDocument(path, func(name string, scenario testScenario) []string {
		if selected != "" && name != selected {
			return testHTTPDataFields(scenario)
		}
		return dataFields
	})
	return manifest.Scenarios, dir, err
}

func readTestManifestDocument(path string, fieldsForScenario func(string, testScenario) []string) (testManifest, string, error) {
	absolute, err := filepath.Abs(path)
	if err != nil {
		return testManifest{}, "", err
	}
	data, err := os.ReadFile(absolute)
	if errors.Is(err, os.ErrNotExist) {
		return testManifest{}, "", fmt.Errorf("%s not found; create one with `gregale test init --from openapi.yaml --project NAME` or `gregale test import --from collection.json --project NAME`, or pass --manifest PATH", path)
	}
	if err != nil {
		return testManifest{}, "", err
	}
	return decodeTestManifestDocument(data, absolute, fieldsForScenario)
}

func decodeTestManifestDocument(data []byte, absolute string, fieldsForScenario func(string, testScenario) []string) (testManifest, string, error) {
	var err error
	if len(data) > 1024*1024 {
		return testManifest{}, "", errors.New("scenario manifest exceeds 1 MiB")
	}
	var manifest testManifest
	decoder := yaml.NewDecoder(strings.NewReader(string(data)))
	decoder.KnownFields(true)
	if err := decoder.Decode(&manifest); err != nil {
		return testManifest{}, "", testManifestYAMLError(err)
	}
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		return testManifest{}, "", errors.New("scenario manifest must contain exactly one YAML document")
	}
	if manifest.Version != 1 {
		return testManifest{}, "", errors.New("scenario manifest version must be 1")
	}
	if err := validateTestSuites(manifest); err != nil {
		return testManifest{}, "", err
	}
	if err := validateTestAssertionProfiles(manifest.AssertionProfiles); err != nil {
		return testManifest{}, "", err
	}
	for name, scenario := range manifest.Scenarios {
		scenario, err = expandTestAssertionProfiles(scenario, manifest.AssertionProfiles)
		if err != nil {
			return testManifest{}, "", fmt.Errorf("scenario %q: %w", name, err)
		}
		scenario = resolveTestCampaignGuidancePath(scenario, filepath.Dir(absolute))
		// Chaos rules name the primary workload by its project; accept that
		// name in restart steps too, as the documented `app`.
		for i := range scenario.Steps {
			if r := scenario.Steps[i].Restart; r != nil && r.Workload == scenario.Project {
				r.Workload = "app"
			}
		}
		scenario, err = expandTestOutageCycles(scenario)
		if err != nil {
			return testManifest{}, "", fmt.Errorf("scenario %q: %w", name, err)
		}
		scenario, err = expandTestFaultSweep(scenario)
		if err != nil {
			return testManifest{}, "", fmt.Errorf("scenario %q: %w", name, err)
		}
		if err := validateTestCampaignGuidanceOptions(scenario, name, nil, nil); err != nil {
			return testManifest{}, "", fmt.Errorf("scenario %q: %w", name, err)
		}
		manifest.Scenarios[name] = scenario
		if len(name) < 3 || len(name) > 80 {
			return testManifest{}, "", fmt.Errorf("scenario name %q must be 3 to 80 characters", name)
		}
		if !api.ValidAppSlug(scenario.Project) {
			return testManifest{}, "", fmt.Errorf("scenario %q needs a valid project slug (3 to 40 lowercase letters, digits and hyphens, like my-api); got %q", name, scenario.Project)
		}
		if err := validateTestBehavior(scenario.Behavior); err != nil {
			return testManifest{}, "", fmt.Errorf("scenario %q: %w", name, err)
		}
		if err := validateTestCommandExecution(scenario, "real-vm", "warm"); err != nil {
			return testManifest{}, "", fmt.Errorf("scenario %q: %w", name, err)
		}
		if err := validateTestActions(scenario.Actions); err != nil {
			return testManifest{}, "", fmt.Errorf("scenario %q: %w", name, err)
		}
		if scenario.Behavior != nil {
			if scenario.Resilience != nil {
				return testManifest{}, "", fmt.Errorf("scenario %q: behavior observations currently require runs without resilience expansion", name)
			}
			source := scenario.Source
			if source == "" {
				source = "."
			}
			sourceDir, err := resolveDeploySourceDir(filepath.Dir(absolute), source)
			if err != nil {
				return testManifest{}, "", fmt.Errorf("scenario %q behavior source: %w", name, err)
			}
			if _, _, err := testBehaviorIdentities(sourceDir, scenario.Behavior); err != nil {
				return testManifest{}, "", fmt.Errorf("scenario %q: %w", name, err)
			}
			if _, err := prepareTestObjects(sourceDir, scenario, &testRunReceipt{}); err != nil {
				return testManifest{}, "", fmt.Errorf("scenario %q: %w", name, err)
			}
			if _, err := prepareTestPostgres(sourceDir, scenario, &testRunReceipt{}); err != nil {
				return testManifest{}, "", fmt.Errorf("scenario %q PostgreSQL fixture: %w", name, err)
			}
		}
		if err := validateScenarioTCPService(testService{TCPPorts: scenario.TCPPorts}); err != nil {
			return testManifest{}, "", fmt.Errorf("scenario %q: %w", name, err)
		}
		if err := validateScenarioChaos(scenario); err != nil {
			return testManifest{}, "", fmt.Errorf("scenario %q chaos: %w", name, err)
		}
		if len(scenario.Command) == 0 && len(scenario.Requests) == 0 && len(scenario.Checks) == 0 && len(scenario.Steps) == 0 {
			return testManifest{}, "", fmt.Errorf("scenario %q needs a command, requests, or checks", name)
		}
		if len(scenario.Command) > 0 && scenario.Command[0] == "" {
			return testManifest{}, "", fmt.Errorf("scenario %q has an empty assertion command", name)
		}
		if err := validateTestResilience(scenario); err != nil {
			return testManifest{}, "", fmt.Errorf("scenario %q: %w", name, err)
		}
		fields := fieldsForScenario(name, scenario)
		if err := validateTestHTTPRequestsWithData(scenario, fields); err != nil {
			return testManifest{}, "", fmt.Errorf("scenario %q: %w", name, err)
		}
		if err := validateTestScenarioSteps(scenario, fields); err != nil {
			return testManifest{}, "", fmt.Errorf("scenario %q steps: %w", name, err)
		}
		if err := validateTestGRPCLoad(scenario, false); err != nil {
			return testManifest{}, "", fmt.Errorf("scenario %q: %w", name, err)
		}
		if scenario.Load != nil && scenario.Load.Relative != nil {
			return testManifest{}, "", fmt.Errorf("scenario %q: load.relative is only valid on a staged step", name)
		}
		if scenario.Load != nil && len(scenario.Load.ChaosSchedule) > 0 {
			return testManifest{}, "", fmt.Errorf("scenario %q: load.chaos_schedule is only valid on a staged step load", name)
		}
		if err := validateTestLoadSpec(scenario.Load); err != nil {
			return testManifest{}, "", fmt.Errorf("scenario %q: %w", name, err)
		}
		if err := validateTestLoadStepThresholds(scenario); err != nil {
			return testManifest{}, "", fmt.Errorf("scenario %q: %w", name, err)
		}
		if err := validateTestLocalAppSpec(scenario.Local); err != nil {
			return testManifest{}, "", fmt.Errorf("scenario %q: %w", name, err)
		}
		if len(scenario.Simulation) > 0 && scenario.Simulation[0] == "" {
			return testManifest{}, "", fmt.Errorf("scenario %q has an empty simulation command", name)
		}
		if len(scenario.Services) > 15 {
			return testManifest{}, "", fmt.Errorf("scenario %q may declare at most 15 services", name)
		}
		for service, spec := range scenario.Services {
			switch {
			case service == scenario.Project:
				return testManifest{}, "", fmt.Errorf("scenario %q service %q has the project's name, which names the primary workload; rename the service", name, service)
			case service == "app" && scenarioHasRestartSteps(scenario):
				// Only ambiguous where restart steps name the primary `app`;
				// manifests without restarts keep loading.
				return testManifest{}, "", fmt.Errorf("scenario %q service name \"app\" is reserved for the primary workload in restart steps; rename the service", name)
			case !api.ValidAppSlug(service):
				return testManifest{}, "", fmt.Errorf("scenario %q service %q needs a name of 3 to 40 lowercase letters, digits and hyphens", name, service)
			case len(scenario.Project)+1+len(service) > 40:
				return testManifest{}, "", fmt.Errorf("scenario %q service %q is too long: project and service names together must fit in 39 characters", name, service)
			case (spec.Source == "") == (spec.Fixture == ""):
				return testManifest{}, "", fmt.Errorf("scenario %q service %q needs exactly one source or fixture", name, service)
			}
			if spec.Fixture != "" && !knownScenarioFixture(spec.Fixture) {
				return testManifest{}, "", fmt.Errorf("scenario %q service %q has unknown fixture %q", name, service, spec.Fixture)
			}
			if err := validateScenarioTCPService(spec); err != nil {
				return testManifest{}, "", fmt.Errorf("scenario %q service %q: %w", name, service, err)
			}
			if spec.FailFirst < 0 || spec.FailFirst > 20 || (spec.FailFirst != 0 && spec.Fixture != testDeliverySinkFixture) {
				return testManifest{}, "", fmt.Errorf("scenario %q service %q has invalid fail_first", name, service)
			}
			if spec.Fixture == testDeliverySinkFixture {
				if _, reserved := spec.Secrets["GREGALE_TEST_SINK_FAIL_FIRST"]; reserved {
					return testManifest{}, "", fmt.Errorf("scenario %q service %q sets reserved fixture secret", name, service)
				}
				if _, reserved := spec.Secrets["GREGALE_TEST_SINK_TOKEN"]; reserved {
					return testManifest{}, "", fmt.Errorf("scenario %q service %q sets reserved fixture secret", name, service)
				}
			}
			if spec.Fixture != "" && len(spec.AsyncRoutes) > 0 {
				return testManifest{}, "", fmt.Errorf("scenario %q service %q cannot add async routes to a built-in fixture", name, service)
			}
			seenRoutes := map[string]bool{}
			for _, route := range spec.AsyncRoutes {
				if !strings.HasPrefix(route.Path, "/") || len(route.Path) > 2048 || len(route.Methods) == 0 || len(route.Methods) > 4 {
					return testManifest{}, "", fmt.Errorf("scenario %q service %q has an invalid async route", name, service)
				}
				for _, method := range route.Methods {
					if method != http.MethodPost && method != http.MethodPut && method != http.MethodPatch && method != http.MethodDelete {
						return testManifest{}, "", fmt.Errorf("scenario %q service %q async route has unsupported method %q", name, service, method)
					}
					key := method + " " + route.Path
					if seenRoutes[key] {
						return testManifest{}, "", fmt.Errorf("scenario %q service %q has duplicate async route %s", name, service, key)
					}
					seenRoutes[key] = true
				}
				if route.RetryPolicy != nil {
					if problem := route.RetryPolicy.dto().Validate(); problem != nil {
						return testManifest{}, "", fmt.Errorf("scenario %q service %q async route retry policy: %s", name, service, problem.Detail)
					}
				}
			}
		}
		if len(scenario.Trigger) > 0 && scenario.Trigger[0] == "" {
			return testManifest{}, "", fmt.Errorf("scenario %q has an empty trigger command", name)
		}
		if (scenario.WaitFor.QueueIdle || len(scenario.WaitFor.Invocations) > 0 || len(scenario.WaitFor.Objects) > 0 || len(scenario.WaitFor.Deliveries) > 0) && len(scenario.Trigger) == 0 && len(scenario.Requests) == 0 {
			return testManifest{}, "", fmt.Errorf("scenario %q needs trigger or requests when wait_for is set", name)
		}
		seenTriggerKeys := map[string]bool{}
		for _, invocation := range scenario.WaitFor.Invocations {
			if _, ok := scenario.Services[invocation.Service]; !ok || !testTriggerKeyPattern.MatchString(invocation.TriggerKey) || seenTriggerKeys[invocation.TriggerKey] || invocation.MinAttempts < 0 {
				return testManifest{}, "", fmt.Errorf("scenario %q has an invalid invocation wait condition", name)
			}
			seenTriggerKeys[invocation.TriggerKey] = true
		}
		for _, delivery := range scenario.WaitFor.Deliveries {
			service, ok := scenario.Services[delivery.Service]
			if !ok || service.Fixture != testDeliverySinkFixture || delivery.MinAttempts < 1 || delivery.MinAttempts > 100 ||
				(delivery.LastStatus != 0 && (delivery.LastStatus < 200 || delivery.LastStatus > 599)) {
				return testManifest{}, "", fmt.Errorf("scenario %q has an invalid delivery wait condition for service %q", name, delivery.Service)
			}
		}
		for _, step := range append(append([][]string{}, scenario.Setup...), scenario.Cleanup...) {
			if len(step) == 0 || step[0] == "" {
				return testManifest{}, "", fmt.Errorf("scenario %q has an empty setup or cleanup command", name)
			}
		}
		if scenario.Timeout != "" {
			d, parseErr := time.ParseDuration(scenario.Timeout)
			if parseErr != nil || d < time.Second || d > time.Hour {
				return testManifest{}, "", fmt.Errorf("scenario %q timeout must be a duration between 1 second and 1 hour", name)
			}
		}
		seenBuckets := map[string]bool{}
		for _, bucket := range scenario.Buckets {
			if bucket.Name != sanitizeSlug(bucket.Name) || len(bucket.Name) < 3 || len(bucket.Name) > 30 || seenBuckets[bucket.Name] {
				return testManifest{}, "", fmt.Errorf("scenario %q has an invalid or duplicate bucket name %q", name, bucket.Name)
			}
			seenBuckets[bucket.Name] = true
			if bucket.Permission != "" && bucket.Permission != "read" && bucket.Permission != "write" && bucket.Permission != "read_write" {
				return testManifest{}, "", fmt.Errorf("scenario %q bucket %q has invalid permission", name, bucket.Name)
			}
			if bucket.Service != "" && bucket.Service != scenario.Project {
				if _, ok := scenario.Services[bucket.Service]; !ok {
					return testManifest{}, "", fmt.Errorf("scenario %q bucket %q names unknown service %q", name, bucket.Name, bucket.Service)
				}
			}
			if bucket.Prefix != "" && !testBucketPrefixPattern.MatchString(bucket.Prefix) {
				return testManifest{}, "", fmt.Errorf("scenario %q bucket %q has invalid secret prefix", name, bucket.Name)
			}
		}
		for _, output := range scenario.WaitFor.Objects {
			if !seenBuckets[output.Bucket] || output.MinCount < 1 || output.MinTotalBytes < 0 {
				return testManifest{}, "", fmt.Errorf("scenario %q has an invalid object wait condition for bucket %q", name, output.Bucket)
			}
		}
		if err := validateTestSecrets(scenario.Project, scenario.Secrets, scenario); err != nil {
			return testManifest{}, "", fmt.Errorf("scenario %q: %w", name, err)
		}
		for service, spec := range scenario.Services {
			if err := validateTestSecrets(service, spec.Secrets, scenario); err != nil {
				return testManifest{}, "", fmt.Errorf("scenario %q: %w", name, err)
			}
		}
		if len(scenario.Consumers) > 16 {
			return testManifest{}, "", fmt.Errorf("scenario %q may declare at most 16 consumers", name)
		}
		if scenario.ConsumerAuthMode != "" && scenario.ConsumerAuthMode != api.ConsumerAuthModeOptional && scenario.ConsumerAuthMode != api.ConsumerAuthModeRequired {
			return testManifest{}, "", fmt.Errorf("scenario %q consumer_auth_mode must be optional or required", name)
		}
		seenConsumers := map[string]bool{}
		for _, consumer := range scenario.Consumers {
			if !api.ValidAppSlug(consumer.Name) || seenConsumers[consumer.Name] {
				return testManifest{}, "", fmt.Errorf("scenario %q has invalid or duplicate consumer %q", name, consumer.Name)
			}
			seenConsumers[consumer.Name] = true
			seenScopes := map[string]bool{}
			for _, scope := range consumer.Scopes {
				if (scope != "read" && scope != "write" && scope != "admin") || seenScopes[scope] {
					return testManifest{}, "", fmt.Errorf("scenario %q consumer %q has invalid or duplicate scope", name, consumer.Name)
				}
				seenScopes[scope] = true
			}
		}
	}
	return manifest, filepath.Dir(absolute), nil
}

var testSecretReferencePattern = regexp.MustCompile(`\$\{([^{}]+)\}`)

func validateTestSecrets(workload string, secrets map[string]string, scenario testScenario) error {
	tcpPorts := map[string][]int{scenario.Project: scenario.TCPPorts}
	serviceURLs := map[string]string{scenario.Project: "https://example.test"}
	serviceSlugs := map[string]string{scenario.Project: "example-test"}
	for service, spec := range scenario.Services {
		tcpPorts[service] = spec.TCPPorts
		serviceURLs[service] = "https://example.test"
		serviceSlugs[service] = "example-test"
	}
	buckets := make(map[string]testBucketRef, len(scenario.Buckets))
	for _, bucket := range scenario.Buckets {
		buckets[bucket.Name] = testBucketRef{Name: "example-test"}
	}
	for key, value := range secrets {
		if api.ValidateSecretKey(key) != nil {
			return fmt.Errorf("workload %q has invalid secret key %q", workload, key)
		}
		// The platform sets these in every workload and its value wins, so a
		// declared one was dropped without a word at run time. Other
		// GREGALE_* and FAAS_* names stay app-settable, as in `gregale env set`.
		if key == "PORT" || api.IsPlatformIdentityEnvKey(key) {
			return fmt.Errorf("workload %q secret %q is set by the platform (PORT and the app identity variables such as FAAS_APP_ID) and cannot be overridden; use another name", workload, key)
		}
		if _, err := expandTestSecretValueUsingEnv(value, serviceURLs, serviceSlugs, buckets, "0123456789abcdef0123456789abcdef", "example-run-secret", func(string) (string, bool) { return "example-environment-value", true }, tcpPorts); err != nil {
			return fmt.Errorf("workload %q secret %q: %w", workload, key, err)
		}
	}
	return nil
}

// scenarioInternalServiceURLs maps each scenario workload to the URL other
// workloads reach it at inside the platform, http://<name>.svc.gregale:10081,
// as docs/scenario-tests.md documents. Hunt #9 H9-52: workload secrets used
// to get the public app URL, so service calls never crossed the internal
// HTTP service proxy where HTTP chaos rules act; a rule installed and
// matched nothing.
//
// A service that declares async_routes keeps its public URL: async routes
// act only at the edge, so a sibling must call the public hostname to reach
// the durable 202 queue entry the docs promise. Calls into that service are
// then outside the internal proxy's HTTP chaos rules.
func scenarioInternalServiceURLs(workloads, publicURLs map[string]string, asyncRouted map[string]bool) map[string]string {
	out := make(map[string]string, len(workloads))
	for name := range workloads {
		if asyncRouted[name] && publicURLs[name] != "" {
			out[name] = publicURLs[name]
			continue
		}
		out[name] = fmt.Sprintf("http://%s.%s:%d", name, appNetworkServiceDomain, api.ServiceBindingPort)
	}
	return out
}

// scenarioAsyncRoutedServices names the services that declare async_routes.
func scenarioAsyncRoutedServices(scenario testScenario) map[string]bool {
	out := map[string]bool{}
	for name, service := range scenario.Services {
		if len(service.AsyncRoutes) > 0 {
			out[name] = true
		}
	}
	return out
}

var testSecretEnvironmentPattern = regexp.MustCompile(`^[A-Z_][A-Z0-9_]*$`)

func expandTestSecretValue(value string, serviceURLs, serviceSlugs map[string]string, buckets map[string]testBucketRef, runID, runSecret string, tcpPorts ...map[string][]int) (string, error) {
	return expandTestSecretValueUsingEnv(value, serviceURLs, serviceSlugs, buckets, runID, runSecret, os.LookupEnv, tcpPorts...)
}

func expandTestSecretValueUsingEnv(value string, serviceURLs, serviceSlugs map[string]string, buckets map[string]testBucketRef, runID, runSecret string, lookup func(string) (string, bool), tcpPorts ...map[string][]int) (string, error) {
	var expansionErr error
	expanded := testSecretReferencePattern.ReplaceAllStringFunc(value, func(match string) string {
		if expansionErr != nil {
			return match
		}
		parts := strings.Split(match[2:len(match)-1], ".")
		var replacement string
		var ok bool
		switch {
		case len(parts) == 2 && parts[0] == "env" && testSecretEnvironmentPattern.MatchString(parts[1]):
			replacement, ok = lookup(parts[1])
			ok = ok && replacement != ""
		case len(parts) == 2 && parts[0] == "run" && parts[1] == "id":
			replacement, ok = runID, true
		case len(parts) == 2 && parts[0] == "run" && parts[1] == "secret":
			replacement, ok = runSecret, true
		case len(parts) == 3 && parts[0] == "service" && parts[2] == "url":
			replacement, ok = serviceURLs[parts[1]]
		case len(parts) == 3 && parts[0] == "service" && parts[2] == "host":
			_, ok = serviceSlugs[parts[1]]
			replacement = parts[1] + ".svc.gregale"
		case len(parts) == 3 && parts[0] == "service" && parts[2] == "port":
			if len(tcpPorts) > 0 && len(tcpPorts[0][parts[1]]) == 1 {
				replacement, ok = strconv.Itoa(tcpPorts[0][parts[1]][0]), true
			}
		case len(parts) == 3 && parts[0] == "service" && parts[2] == "slug":
			replacement, ok = serviceSlugs[parts[1]]
		case len(parts) == 3 && parts[0] == "bucket" && parts[2] == "name":
			bucket, exists := buckets[parts[1]]
			replacement, ok = bucket.Name, exists
		}
		if !ok {
			expansionErr = fmt.Errorf("unknown reference %s", match)
			return match
		}
		return replacement
	})
	if expansionErr != nil {
		return "", expansionErr
	}
	if strings.Contains(expanded, "${") {
		return "", errors.New("malformed reference")
	}
	return expanded, nil
}

type testConsumerClient interface {
	CreateAPIConsumer(context.Context, string, api.CreateAPIConsumerRequest) (api.APIConsumerResponse, error)
	CreateConsumerKey(context.Context, string, string, api.CreateConsumerKeyRequest) (api.ConsumerKeyResponse, error)
}

type testAccessClient interface {
	UpdateApp(context.Context, string, api.UpdateAppRequest) (api.AppResponse, error)
}

func configureTestWorkloadAccess(ctx context.Context, client testAccessClient, slug, consumerMode string) error {
	// Paid plans may create developer sessions with an operator API-key gate
	// and a second public-auth gate. Those defaults reject application
	// customer credentials before the request reaches the app. Test sessions
	// are isolated and expiring, so start with those platform gates open.
	closed := false
	req := api.UpdateAppRequest{
		RequireAuthn: &closed,
		PublicAuth:   &api.PublicAuthBlock{Mode: api.AppPublicAuthModeOpen},
	}
	if consumerMode != "" {
		req.ConsumerAuthMode = &consumerMode
	}
	_, err := client.UpdateApp(ctx, slug, req)
	return err
}

func provisionTestConsumers(ctx context.Context, client testConsumerClient, appSlug string, specs []testConsumer, runID string, timeout time.Duration) ([]string, []string, error) {
	if len(specs) == 0 {
		return nil, nil, nil
	}
	expiresAt := time.Now().UTC().Add(timeout + time.Hour)
	env := make([]string, 0, 2*len(specs))
	ids := make([]string, 0, len(specs))
	for _, spec := range specs {
		consumer, err := client.CreateAPIConsumer(ctx, appSlug, api.CreateAPIConsumerRequest{
			ExternalRef: "gregale-test-" + runID + "-" + spec.Name,
			Name:        "Scenario " + spec.Name,
		})
		if err != nil {
			return env, ids, fmt.Errorf("consumer %s: %w", spec.Name, err)
		}
		ids = append(ids, consumer.ID)
		scopes := spec.Scopes
		if len(scopes) == 0 {
			scopes = []string{"read", "write"}
		}
		key, err := client.CreateConsumerKey(ctx, appSlug, consumer.ID, api.CreateConsumerKeyRequest{
			Name: "scenario-" + spec.Name, Scopes: scopes, ExpiresAt: &expiresAt,
		})
		if err != nil {
			return env, ids, fmt.Errorf("consumer %s key: %w", spec.Name, err)
		}
		if key.Key == "" {
			return env, ids, fmt.Errorf("consumer %s key response omitted credential", spec.Name)
		}
		prefix := "GREGALE_TEST_CONSUMER_" + strings.ToUpper(strings.ReplaceAll(spec.Name, "-", "_"))
		env = append(env, prefix+"_ID="+consumer.ID, prefix+"_KEY="+key.Key)
	}
	return env, ids, nil
}

func runSimulatedTest(parent context.Context, name string, scenario testScenario, manifestDir string) (receipt testRunReceipt) {
	receipt = testRunReceipt{Behavior: newTestBehaviorEvidence(scenario.Behavior), Scenario: name, Profile: "simulated", Engine: "simulated", Status: "failed", StartedAt: time.Now().UTC()}
	phases := newTestPhaseRecorder("simulation")
	defer func() {
		receipt.Phases = phases.finish(receipt.Status)
		receipt.FinishedAt = time.Now().UTC()
		receipt.DurationMS = receipt.FinishedAt.Sub(receipt.StartedAt).Milliseconds()
	}()
	if err := validateTestScenarioExecution(scenario, "simulated"); err != nil {
		receipt.Error = err.Error()
		return receipt
	}
	if len(scenario.Simulation) == 0 || scenario.Simulation[0] == "" {
		receipt.Error = "scenario has no simulation command"
		return receipt
	}
	timeout := 15 * time.Minute
	if scenario.Timeout != "" {
		timeout, _ = time.ParseDuration(scenario.Timeout)
	}
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()
	ctx = withTestGRPCScenario(ctx, scenario.GRPC, manifestDir)
	source := scenario.Source
	if source == "" {
		source = "."
	}
	sourceDir, err := resolveDeploySourceDir(manifestDir, source)
	if err != nil {
		receipt.Error = fmt.Sprintf("simulation source directory: %v", err)
		return receipt
	}
	behavior, err := prepareTestBehavior(sourceDir, scenario, &receipt)
	if err != nil {
		receipt.Error = fmt.Sprintf("prepare behavior evidence: %v", err)
		return receipt
	}
	defer behavior.finish(&receipt)
	env := append(testCommandBaseEnv(), "GREGALE_TEST_ENGINE=simulated", "GREGALE_TEST_PROFILE=simulated", "GREGALE_TEST_SCENARIO="+name)
	env = behavior.commandEnv(env)
	if err := runTestCommand(ctx, sourceDir, env, scenario.Simulation); err != nil {
		receipt.Error = fmt.Sprintf("simulation command: %v", err)
		return receipt
	}
	receipt.Status = "passed"
	return receipt
}

func runTestProfile(parent context.Context, client *Client, name string, scenario testScenario, manifestDir, profile string) testRunReceipt {
	return runTestProfileWithCases(parent, client, name, scenario, manifestDir, profile, nil, new([]testCaseRun))
}

// runTestProfileWithCases deploys once and, given case data, runs the
// non-staged scenario once per row on that deploy; rows holds each row's
// results for expandTestCaseReceipts.
func runTestProfileWithCases(parent context.Context, client *Client, name string, scenario testScenario, manifestDir, profile string, cases []testDataCase, rows *[]testCaseRun) (receipt testRunReceipt) {
	receipt = testRunReceipt{Behavior: newTestBehaviorEvidence(scenario.Behavior), Scenario: name, Profile: profile, Engine: "real-vm", Status: "failed", Evidence: &testWakeEvidence{}, StartedAt: time.Now().UTC()}
	phases := newTestPhaseRecorder("provision")
	advancePhase := func(name string) {
		status := "passed"
		if receipt.Error != "" {
			status = "failed"
		}
		phases.advance(name, status)
	}
	beginCleanup := func() {
		if phases.name != "cleanup" {
			advancePhase("cleanup")
		}
	}
	defer func() {
		status := receipt.Status
		if phases.name == "cleanup" {
			status = "passed"
			if receipt.CleanupError != "" {
				status = "failed"
			}
		}
		receipt.Phases = phases.finish(status)
		receipt.FinishedAt = time.Now().UTC()
		receipt.DurationMS = receipt.FinishedAt.Sub(receipt.StartedAt).Milliseconds()
	}()
	if err := validateTestCommandExecution(scenario, "real-vm", profile); err != nil {
		receipt.Error = err.Error()
		return
	}
	random := make([]byte, 16)
	if _, err := rand.Read(random); err != nil {
		receipt.Error = fmt.Sprintf("create test run identity: %v", err)
		return
	}
	receipt.RunID = hex.EncodeToString(random)
	runSecretBytes := make([]byte, 32)
	if _, err := rand.Read(runSecretBytes); err != nil {
		receipt.Error = fmt.Sprintf("create test run secret: %v", err)
		return
	}
	runSecret := hex.EncodeToString(runSecretBytes)
	timeout := 15 * time.Minute
	if scenario.Timeout != "" {
		timeout, _ = time.ParseDuration(scenario.Timeout)
	}
	// Rows share one deploy, so the run's budget and session lease grow
	// with them: the scenario timeout applies per row.
	timeout *= time.Duration(testCaseRunCount(cases))
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()
	ctx = withTestGRPCScenario(ctx, scenario.GRPC, manifestDir)
	source := scenario.Source
	if source == "" {
		source = "."
	}
	sourceDir, err := resolveDeploySourceDir(manifestDir, source)
	if err != nil {
		receipt.Error = fmt.Sprintf("source directory: %v", err)
		return
	}
	behavior, err := prepareTestBehavior(sourceDir, scenario, &receipt)
	if err != nil {
		receipt.Error = fmt.Sprintf("prepare behavior evidence: %v", err)
		return
	}
	defer behavior.finish(&receipt)
	commandFiles, err := prepareTestCommandFiles(sourceDir, scenario)
	if err == nil && scenario.CommandExecution != nil {
		err = behavior.verifyCommandFiles(commandFiles)
	}
	if err != nil {
		receipt.Error = fmt.Sprintf("prepare contained command inputs: %v", err)
		return
	}
	objects, err := prepareTestObjects(sourceDir, scenario, &receipt)
	if err != nil {
		receipt.Error = fmt.Sprintf("prepare object fixture: %v", err)
		return
	}
	defer func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.WithoutCancel(ctx), 45*time.Second)
		defer cleanupCancel()
		objects.cleanup(cleanupCtx, client, &receipt)
	}()
	postgres, err := prepareTestPostgres(sourceDir, scenario, &receipt)
	if err != nil {
		receipt.Error = fmt.Sprintf("prepare PostgreSQL fixture: %v", err)
		return
	}
	defer func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.WithoutCancel(ctx), 45*time.Second)
		defer cleanupCancel()
		postgres.cleanup(cleanupCtx, client, &receipt)
	}()
	config, err := resolveDevSourceConfig(sourceDir)
	if err != nil {
		receipt.Error = fmt.Sprintf("detect app shape: %v", err)
		return
	}
	session, err := client.UpsertDevSession(ctx, scenario.Project, config.sessionRequest(receipt.RunID, scenario.Postgres, "", testSessionLease(timeout), nil))
	if err != nil {
		receipt.Error = fmt.Sprintf("create isolated test environment: %v", err)
		releaseUnconfirmedTestSession(ctx, client, scenario.Project, receipt.RunID, err)
		return
	}
	receipt.AppSlug = session.App.Slug
	receipt.WorkloadAppIDs = map[string]string{scenario.Project: session.App.ID}
	type deployedTestService struct {
		name, project, sourceDir string
		config                   devSourceConfig
		session                  api.DevSessionResponse
		// branch seeds the workload from a simulated environment branch
		// instead of deploying sourceDir (ADR-20261031193635 slice 6b).
		branch *testBranchSource
	}
	workloads := []deployedTestService{{name: scenario.Project, project: scenario.Project, sourceDir: sourceDir, config: config, session: session, branch: scenario.FromBranch}}
	registered := false
	destroyed := false
	destroyWorkloads := func() {
		if destroyed {
			return
		}
		destroyed = true
		beginCleanup()
		cleanupCtx, cleanupCancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Minute)
		defer cleanupCancel()
		allDestroyed := true
		for i := len(workloads) - 1; i >= 0; i-- {
			if err := client.DestroyDevSession(cleanupCtx, workloads[i].project, receipt.RunID); err != nil {
				receipt.addCleanupError(fmt.Sprintf("destroy test workload %s: %v", workloads[i].name, err))
				allDestroyed = false
			}
		}
		if registered && allDestroyed {
			if err := client.DeleteScenarioTest(cleanupCtx, receipt.RunID); err != nil {
				receipt.addCleanupError(fmt.Sprintf("release test service namespace: %v", err))
			}
		}
	}
	defer destroyWorkloads()
	// releaseIfInterrupted runs first in every cleanup path. CI sends SIGKILL
	// seconds after SIGTERM, so an interrupted or timed-out run releases its
	// billable sessions before evidence sealing, cleanup commands or
	// diagnostics, none of which can complete such a run anyway.
	releaseIfInterrupted := func() {
		if ctx.Err() != nil && !destroyed {
			receipt.addCleanupError("run interrupted: " + context.Cause(ctx).Error())
			destroyWorkloads()
		}
	}
	diagnosticSecrets := append(testDiagnosticScenarioSecrets(scenario), client.Token(), runSecret)
	defer func() {
		releaseIfInterrupted()
		// An interrupted run has already destroyed its sessions; there is
		// nothing left to diagnose.
		if destroyed || receipt.Error == "" && receipt.CleanupError == "" {
			return
		}
		diagnosticCtx, diagnosticCancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
		defer diagnosticCancel()
		slugs := make(map[string]string, len(workloads))
		for _, workload := range workloads {
			slugs[workload.name] = workload.session.App.Slug
		}
		collectTestRecoveryFailureDiagnostics(diagnosticCtx, client, &receipt, slugs, diagnosticSecrets)
		receipt.Diagnostics = collectTestDiagnostics(diagnosticCtx, client, slugs, diagnosticSecrets)
	}()
	serviceNames := make([]string, 0, len(scenario.Services))
	for name := range scenario.Services {
		serviceNames = append(serviceNames, name)
	}
	sort.Strings(serviceNames)
	fixtureTokens := make(map[string]string)
	for _, serviceName := range serviceNames {
		spec := scenario.Services[serviceName]
		serviceDir := ""
		if spec.FromBranch != nil {
			projectName := scenario.Project + "-" + serviceName
			serviceSession, err := client.UpsertDevSession(ctx, projectName, devSourceConfig{shape: shapeApp}.sessionRequest(receipt.RunID, false, "", testSessionLease(timeout), nil))
			if err != nil {
				receipt.Error = fmt.Sprintf("create test workload %s: %v", serviceName, err)
				releaseUnconfirmedTestSession(ctx, client, projectName, receipt.RunID, err)
				return
			}
			workloads = append(workloads, deployedTestService{name: serviceName, project: projectName, config: devSourceConfig{shape: shapeApp}, session: serviceSession, branch: spec.FromBranch})
			receipt.WorkloadAppIDs[serviceName] = serviceSession.App.ID
			continue
		}
		if spec.Fixture != "" {
			var cleanup func()
			serviceDir, cleanup, err = materializeScenarioFixture(spec.Fixture)
			if err == nil {
				defer cleanup()
			}
		} else {
			serviceDir, err = resolveDeploySourceDir(manifestDir, spec.Source)
		}
		if err != nil {
			receipt.Error = fmt.Sprintf("source directory for %s: %v", serviceName, err)
			return
		}
		if spec.Fixture == testDeliverySinkFixture {
			secret := make([]byte, 32)
			if _, err := rand.Read(secret); err != nil {
				receipt.Error = fmt.Sprintf("create fixture token for %s: %v", serviceName, err)
				return
			}
			fixtureTokens[serviceName] = hex.EncodeToString(secret)
			diagnosticSecrets = append(diagnosticSecrets, fixtureTokens[serviceName])
		}
		serviceConfig, err := resolveDevSourceConfig(serviceDir)
		if err != nil {
			receipt.Error = fmt.Sprintf("detect app shape for %s: %v", serviceName, err)
			return
		}
		projectName := scenario.Project + "-" + serviceName
		serviceSession, err := client.UpsertDevSession(ctx, projectName, serviceConfig.sessionRequest(receipt.RunID, spec.Postgres, "", testSessionLease(timeout), nil))
		if err != nil {
			receipt.Error = fmt.Sprintf("create test workload %s: %v", serviceName, err)
			releaseUnconfirmedTestSession(ctx, client, projectName, receipt.RunID, err)
			return
		}
		workloads = append(workloads, deployedTestService{name: serviceName, project: projectName, sourceDir: serviceDir, config: serviceConfig, session: serviceSession})
		receipt.WorkloadAppIDs[serviceName] = serviceSession.App.ID
	}
	members := make([]api.ScenarioTestWorkload, 0, len(workloads))
	for _, workload := range workloads {
		members = append(members, api.ScenarioTestWorkload{Workload: workload.name, AppSlug: workload.session.App.Slug})
	}
	registration := api.RegisterScenarioTestRequest{SuspendResume: testSuspendResumePlan(scenario), ColdStart: testColdStartSpec(scenario, profile), Members: members, ManagedWork: scenario.ManagedWork}
	if scenario.CommandExecution != nil {
		registration.CommandVersion = 1
	}
	if scenario.Actions != nil {
		registration.NetworkMode = scenario.Actions.Network
		registration.WebhookMode = scenario.Actions.Webhooks
		registration.ActionEvidenceVersion = api.ScenarioActionSnapshotVersion
		registration.Simulation = scenario.Actions.Simulation
		if registration.Simulation != nil {
			registration.ActionEvidenceVersion = api.ScenarioSimulationSnapshotVersion
		}
	}
	if err := registerScenarioTestRun(ctx, client, receipt.RunID, registration); err != nil {
		receipt.Error = fmt.Sprintf("register isolated service namespace: %v", err) + scenarioTestsOptInHint(err)
		return
	}
	registered = true
	captureActions := func() {}
	if scenario.Actions != nil {
		receipt.Actions = &testActionEvidence{ManagedWorkSHA256: testManagedWorkDigest(scenario), SimulationSHA256: testSimulationPlanDigest(scenario.Actions.Simulation, members), Network: scenario.Actions.Network, Webhooks: scenario.Actions.Webhooks, PolicyVersion: 1, Status: "applied"}
		if scenario.ManagedWork != nil && scenario.ManagedWork.PostgresFault != nil {
			receipt.Actions.PostgresFaultSHA256 = rehearsalpg.Hash(*scenario.ManagedWork.PostgresFault)
		}
		names := make([]string, 0, len(members))
		for _, member := range members {
			names = append(names, member.Workload)
		}
		receipt.Actions.ColdStartSHA256 = testColdStartDigest(scenario, profile, names)
		receipt.Actions.SuspendResumeSHA256 = testSuspendResumeDigest(scenario, names)
		captureActions = newTestActionCollector(ctx, client, &receipt, names)
		defer captureActions()
	}
	internalServices := scenarioInternalServices(manifestDir, scenario)
	for _, workload := range workloads {
		tcpSpec := scenario.Services[workload.name]
		if workload.name == scenario.Project {
			tcpSpec = testService{TCPPorts: scenario.TCPPorts}
		}
		if err := configureScenarioTCP(ctx, client, workload.session.App.Slug, tcpSpec); err != nil {
			receipt.Error = fmt.Sprintf("configure TCP service %s: %v", workload.name, err)
			return
		}
		mode := ""
		if workload.name == scenario.Project {
			mode = scenario.ConsumerAuthMode
		}
		if err := configureTestWorkloadAccess(ctx, client, workload.session.App.Slug, mode); err != nil {
			receipt.Error = fmt.Sprintf("configure test workload %s access: %v", workload.name, err)
			return
		}
		if err := configureTestWorkloadVisibility(ctx, client, workload.session.App.Slug, workload.name != scenario.Project && internalServices[workload.name]); err != nil {
			receipt.Error = fmt.Sprintf("configure test workload %s visibility: %v", workload.name, err)
			return
		}
	}
	consumerIDs := make([]string, 0, len(scenario.Consumers))
	defer func() {
		beginCleanup()
		cleanupCtx, cleanupCancel := context.WithTimeout(context.WithoutCancel(ctx), 45*time.Second)
		defer cleanupCancel()
		for _, id := range consumerIDs {
			if _, err := client.RevokeAPIConsumer(cleanupCtx, session.App.Slug, id); err != nil {
				receipt.addCleanupError(fmt.Sprintf("revoke test consumer %s: %v", id, err))
			}
		}
	}()
	bucketEnv := make([]string, 0, 2*len(scenario.Buckets))
	bucketByName := make(map[string]testBucketRef, len(scenario.Buckets))
	for _, spec := range scenario.Buckets {
		owner := workloads[0]
		if spec.Service != "" {
			for _, workload := range workloads {
				if workload.name == spec.Service {
					owner = workload
					break
				}
			}
		}
		bucketName := spec.Name + "-" + receipt.RunID[:8]
		bucket, err := client.CreateObjectBucket(ctx, owner.session.App.Slug, api.CreateObjectBucketRequest{
			Name: bucketName, Region: spec.Region,
		})
		if err != nil {
			receipt.Error = fmt.Sprintf("create test bucket %s: %v", spec.Name, err)
			return
		}
		receipt.Buckets = append(receipt.Buckets, bucket.Name)
		if bucket, err = waitForTestBucketReady(ctx, client, owner.session.App.Slug, bucket); err != nil {
			receipt.Error = fmt.Sprintf("create test bucket %s: %v", spec.Name, err)
			return
		}
		bucketByName[spec.Name] = testBucketRef{ID: bucket.ID, Name: bucket.Name, AppSlug: owner.session.App.Slug}
		permission := spec.Permission
		if permission == "" {
			permission = "read_write"
		}
		binding, err := client.CreateObjectStorageComputeBinding(ctx, owner.session.App.Slug, bucket.ID, api.CreateObjectStorageComputeBindingRequest{
			Permission: permission, Prefix: spec.Prefix,
		})
		if err != nil {
			receipt.Error = fmt.Sprintf("bind test bucket %s to %s: %v", spec.Name, owner.name, err)
			return
		}
		bucketEnv = append(bucketEnv, "GREGALE_TEST_BUCKET_"+strings.ToUpper(strings.ReplaceAll(spec.Name, "-", "_"))+"="+bucket.Name)
		bucketEnv = append(bucketEnv, "GREGALE_TEST_BUCKET_PREFIX_"+strings.ToUpper(strings.ReplaceAll(spec.Name, "-", "_"))+"="+binding.Prefix)
	}
	tcpPorts := make(map[string][]int, len(workloads))
	// serviceURLs are the public app URLs, for the CLI's own requests and
	// local commands. Workload secrets get the in-platform service URLs
	// instead, except for async-routed services (scenarioInternalServiceURLs).
	serviceURLs := make(map[string]string, len(workloads))
	serviceSlugs := make(map[string]string, len(workloads))
	serviceAppIDs := make(map[string]string, len(workloads))
	for _, workload := range workloads {
		tcpPorts[workload.name] = scenarioTCPPorts(scenario, workload.name)
		appURL := canonicalAppURL(workload.session.App)
		parsed, parseErr := url.Parse(appURL)
		if parseErr != nil || (parsed.Scheme != "https" && parsed.Scheme != "http") || parsed.Host == "" {
			receipt.Error = fmt.Sprintf("test workload %s returned an invalid app URL", workload.name)
			return
		}
		serviceURLs[workload.name] = appURL
		serviceSlugs[workload.name] = workload.session.App.Slug
		serviceAppIDs[workload.name] = workload.session.App.ID
	}
	internalServiceURLs := scenarioInternalServiceURLs(serviceSlugs, serviceURLs, scenarioAsyncRoutedServices(scenario))
	for _, workload := range workloads {
		secrets := scenario.Secrets
		if workload.name != scenario.Project {
			secrets = scenario.Services[workload.name].Secrets
		}
		if token := fixtureTokens[workload.name]; token != "" {
			if err := client.SetSecret(ctx, workload.session.App.Slug, "GREGALE_TEST_SINK_TOKEN", token); err != nil {
				receipt.Error = fmt.Sprintf("set fixture token for %s: %v", workload.name, err)
				return
			}
			if err := client.SetSecret(ctx, workload.session.App.Slug, "GREGALE_TEST_SINK_FAIL_FIRST", fmt.Sprint(scenario.Services[workload.name].FailFirst)); err != nil {
				receipt.Error = fmt.Sprintf("set fixture failure count for %s: %v", workload.name, err)
				return
			}
		}
		if fixture := scenario.Services[workload.name]; fixture.Fixture == testTCPRelayFixture || fixture.Fixture == testTCPEchoFixture {
			values := map[string]string{"GREGALE_TEST_TCP_PORT": strconv.Itoa(fixture.TCPPorts[0])}
			if fixture.Fixture == testTCPRelayFixture {
				values["GREGALE_TEST_TCP_UPSTREAM"] = fixture.Upstream
			}
			for key, value := range values {
				diagnosticSecrets = append(diagnosticSecrets, value)
				if err := client.SetSecret(ctx, workload.session.App.Slug, key, value); err != nil {
					receipt.Error = fmt.Sprintf("set TCP fixture configuration for %s: %v", workload.name, err)
					return
				}
			}
		}
		keys := make([]string, 0, len(secrets))
		for key := range secrets {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		for _, key := range keys {
			value, err := expandTestSecretValue(secrets[key], internalServiceURLs, serviceSlugs, bucketByName, receipt.RunID, runSecret, tcpPorts)
			if err != nil {
				receipt.Error = fmt.Sprintf("resolve secret %s for %s: %v", key, workload.name, err)
				return
			}
			diagnosticSecrets = append(diagnosticSecrets, value)
			if err := client.SetSecret(ctx, workload.session.App.Slug, key, value); err != nil {
				receipt.Error = fmt.Sprintf("set secret %s for %s: %v", key, workload.name, err)
				return
			}
		}
	}
	consumerEnv, createdIDs, err := provisionTestConsumers(ctx, client, session.App.Slug, scenario.Consumers, receipt.RunID, timeout)
	for _, entry := range consumerEnv {
		if _, value, ok := strings.Cut(entry, "="); ok {
			diagnosticSecrets = append(diagnosticSecrets, value)
		}
	}
	consumerIDs = append(consumerIDs, createdIDs...)
	if err != nil {
		receipt.Error = fmt.Sprintf("create test consumers: %v", err)
		return
	}
	// The nested deploy command has its own progress output. Keep --json's
	// stdout as one machine-readable test receipt.
	if err := objects.create(ctx, client, &receipt, session.App.ID); err != nil {
		receipt.Error = "create isolated object fixture: " + err.Error()
		return
	}
	if err := postgres.create(ctx, client, &receipt, session.App.ID); err != nil {
		receipt.Error = "create isolated PostgreSQL fixture: " + err.Error()
		return
	}
	for i := range workloads {
		ready, err := waitForTestWorkloadPostgres(ctx, client, workloads[i].project, receipt.RunID, workloads[i].session, devPostgresReadyWait, devPostgresReadyPoll)
		if err != nil {
			receipt.Error = fmt.Sprintf("PostgreSQL for %s: %v", workloads[i].name, err)
			return
		}
		workloads[i].session = ready
	}
	advancePhase("deploy")
	previousStdout := osStdout
	if jsonOutput {
		osStdout = osStderr
	}
	for _, workload := range workloads {
		var deploymentID string
		var sourceSHA256 string
		deployResult := 0
		if workload.branch != nil {
			var seedErr error
			deploymentID, seedErr = seedTestWorkloadFromBranch(ctx, client, workload.project, receipt.RunID, *workload.branch)
			if seedErr != nil {
				osStdout = previousStdout
				receipt.Error = fmt.Sprintf("branch deployment for %s: %v", workload.name, seedErr)
				return
			}
		} else {
			capture := beginTestDeployCapture(previousStdout, workload.name)
			deployResult = func() int {
				defer capture.restore() // a panic must not leave output in the buffer
				return cmdDeployTarballToExisting(ctx, workload.config.deployArgs(workload.session.App.Slug, workload.sourceDir), true, deployExecution{
					onQueued:            func(dep api.DeploymentResponse) { deploymentID, sourceSHA256 = dep.ID, dep.SourceSHA256 },
					extraSourceExcludes: testReportSourceExcludes,
				})
			}()
			capture.finish(deployResult == 0 && deploymentID != "")
		}
		if deployResult != 0 || deploymentID == "" {
			osStdout = previousStdout
			receipt.Error = fmt.Sprintf("source deployment for %s failed (exit %d)", workload.name, deployResult)
			// A cancelled run still reports why its deploy failed.
			lookupCtx, cancelLookup := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
			output := testReleaseFailureOutput(lookupCtx, client, workload.session.App.Slug, deploymentID, testDiagnosticRedactions(diagnosticSecrets))
			cancelLookup()
			if output != "" {
				receipt.Error += "; release command output (last lines):\n" + output
			}
			return
		}
		if receipt.WorkloadDeploymentIDs == nil {
			receipt.WorkloadDeploymentIDs = map[string]string{}
		}
		receipt.WorkloadDeploymentIDs[workload.name] = deploymentID
		if workload.name == scenario.Project {
			receipt.DeploymentID = deploymentID
			receipt.SourceSHA256 = sourceSHA256
		} else {
			if receipt.Services == nil {
				receipt.Services = make(map[string]string)
			}
			receipt.Services[workload.name] = workload.session.App.Slug
		}
	}
	osStdout = previousStdout
	advancePhase("async_routes")
	for _, workload := range workloads[1:] {
		routes := scenario.Services[workload.name].AsyncRoutes
		if len(routes) == 0 {
			continue
		}
		created, err := createTestAsyncRoutes(ctx, client, workload.session.App.Slug, canonicalAppURL(workload.session.App), routes)
		if err != nil {
			receipt.Error = fmt.Sprintf("configure async routes for %s: %v", workload.name, err)
			return
		}
		if receipt.AsyncRoutes == nil {
			receipt.AsyncRoutes = make(map[string][]string)
		}
		receipt.AsyncRoutes[workload.name] = created
	}
	target, err := url.Parse(canonicalAppURL(session.App))
	if err != nil || target.Scheme == "" || target.Host == "" {
		receipt.Error = "test environment returned an invalid app URL"
		return
	}
	proxy, recorder := newTestProxy(target)
	defer proxy.Close()
	// gRPC steps dial the app itself: the evidence proxy speaks HTTP/1.
	ctx = withTestGRPCDialTarget(ctx, proxy.URL, target.String())
	env := append(testCommandBaseEnv(),
		"GREGALE_TEST_URL="+proxy.URL,
		"GREGALE_TEST_APP_SLUG="+session.App.Slug,
		"GREGALE_TEST_RUN_ID="+receipt.RunID,
		"GREGALE_TEST_PROFILE="+profile,
		"GREGALE_TEST_ENGINE=real-vm",
	)
	env = behavior.commandEnv(env)
	env = append(env, bucketEnv...)
	env = append(env, consumerEnv...)
	for _, workload := range workloads[1:] {
		key := strings.ToUpper(strings.ReplaceAll(workload.name, "-", "_"))
		env = append(env, "GREGALE_TEST_SERVICE_"+key+"_URL="+canonicalAppURL(workload.session.App))
		env = append(env, "GREGALE_TEST_SERVICE_"+key+"_APP_SLUG="+workload.session.App.Slug)
		if token := fixtureTokens[workload.name]; token != "" {
			env = append(env, "GREGALE_TEST_SINK_"+key+"_TOKEN="+token)
		}
	}
	commandRunner := &testContainedCommandRunner{client: client, scenario: scenario, receipt: &receipt, files: commandFiles, serviceSlugs: make(map[string]string)}
	for _, workload := range workloads {
		commandRunner.serviceSlugs[workload.name] = workload.session.App.Slug
	}
	runCommand := func(commandCtx context.Context, stage string, commandEnv, argv []string) error {
		if scenario.CommandExecution != nil {
			return commandRunner.run(commandCtx, stage, commandEnv, argv)
		}
		return runTestCommand(commandCtx, sourceDir, commandEnv, argv)
	}
	defer func() {
		releaseIfInterrupted()
		behavior.finish(&receipt)
		if scenario.CommandExecution == nil && !destroyed {
			captureActions()
		}
		beginCleanup()
		cleanupCtx, cleanupCancel := context.WithTimeout(context.WithoutCancel(ctx), 45*time.Second)
		defer cleanupCancel()
		for _, command := range scenario.Cleanup {
			if err := runCommand(cleanupCtx, "cleanup", env, command); err != nil {
				receipt.addCleanupError(fmt.Sprintf("fixture cleanup: %v", err))
			}
		}
		if scenario.CommandExecution != nil && !destroyed {
			captureActions()
		}
		postgres.finish(cleanupCtx, client, &receipt)
		objects.finish(cleanupCtx, client, &receipt)
	}()
	advancePhase("prepare_profile")
	for _, command := range scenario.Setup {
		if err := runCommand(ctx, "setup", env, command); err != nil {
			receipt.Error = fmt.Sprintf("fixture setup: %v", err)
			return
		}
	}
	for _, workload := range workloads {
		if err := prepareTestProfile(ctx, client, workload.session.App.Slug, profile); err != nil {
			receipt.Error = fmt.Sprintf("prepare %s profile for %s: %v", profile, workload.name, err)
			return
		}
	}
	if scenario.SuspendResume != nil {
		advancePhase("suspend_resume")
		names := make([]string, 0, len(workloads))
		for _, w := range workloads {
			names = append(names, w.name)
		}
		if err := prepareTestSuspendResume(ctx, client, names, &receipt, testSuspendResumePlan(scenario)); err != nil {
			receipt.Error = fmt.Sprintf("suspend/resume checkpoint: %v", err)
			return
		}
	}
	serviceWakeBaseline := make(map[string]map[string]bool, len(workloads)-1)
	serviceRequestBaseline := make(map[string]map[string]bool, len(workloads)-1)
	serviceRequestCutoff := make(map[string]time.Time, len(workloads)-1)
	verifyContainedColdWakes := func() {}
	for _, workload := range workloads {
		if workload.name == scenario.Project && testColdStartSpec(scenario, profile) == nil {
			continue
		}
		timeline, err := client.GetAppWakeTimeline(ctx, workload.session.App.Slug, api.AppWakeTimelineOptions{})
		if err != nil {
			receipt.Error = fmt.Sprintf("read wake baseline for %s: %v", workload.name, err)
			return
		}
		seen := make(map[string]bool, len(timeline.Rows))
		for _, row := range timeline.Rows {
			if row.WakeID != "" {
				seen[row.WakeID] = true
			}
		}
		serviceWakeBaseline[workload.name] = seen
		if profile == "warm" {
			requests, err := client.ListAppDebugRequestsWithOptions(ctx, workload.session.App.Slug, api.DebugTelemetryListOptions{Since: "1h", Limit: 200})
			if err != nil {
				receipt.Error = fmt.Sprintf("read request baseline for %s: %v", workload.name, err)
				return
			}
			cutoff, err := time.Parse(time.RFC3339Nano, requests.WindowEnd)
			if err != nil {
				receipt.Error = fmt.Sprintf("request baseline for %s omitted a valid window end: %v", workload.name, err)
				return
			}
			serviceRequestCutoff[workload.name] = cutoff
			seenRequests := make(map[string]bool, len(requests.Requests))
			for _, request := range requests.Requests {
				if id := testTelemetryRequestKey(request); id != "" {
					seenRequests[id] = true
				}
			}
			serviceRequestBaseline[workload.name] = seenRequests
		}
	}
	if testColdStartSpec(scenario, profile) != nil {
		slugs := map[string]string{}
		for _, w := range workloads {
			slugs[w.name] = w.session.App.Slug
		}
		verified := false
		verifyContainedColdWakes = func() {
			if verified {
				return
			}
			verified = true
			verifyTestContainedColdWakes(ctx, client, slugs, serviceWakeBaseline, &receipt)
		}
		defer verifyContainedColdWakes()
	}

	if scenario.Chaos != nil && len(scenario.Steps) == 0 {
		plan, err := scenario.Chaos.plan()
		if err != nil {
			receipt.Error = fmt.Sprintf("prepare chaos plan: %v", err)
			return
		}
		advancePhase("inject_chaos")
		installed, err := client.InjectScenarioTestChaos(ctx, receipt.RunID, api.InjectScenarioTestChaosRequest{
			DurationMS: plan.DurationMS,
			Rules:      scenarioChaosAPIRules(plan.Rules),
		})
		if err != nil {
			receipt.Error = fmt.Sprintf("install scenario chaos plan: %v", err)
			return
		}
		receipt.Chaos = newTestChaosEvidence(scenario.Chaos, plan, installed)
		defer func() {
			evidenceCtx, evidenceCancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			defer evidenceCancel()
			if err := captureTestChaosMatches(evidenceCtx, client, receipt.RunID, receipt.Chaos); err != nil {
				if receipt.Error != "" {
					receipt.Error += "; "
				}
				receipt.Error += err.Error()
				receipt.Status = "failed"
			}
		}()
	}
	recorder.reset()
	captures := make(map[string]string)
	if len(scenario.Steps) > 0 {
		advancePhase("staged_steps")
		if err := runTestScenarioSteps(ctx, client, sourceDir, proxy.URL, env, consumerEnv, receipt.RunID, scenario.Steps, captures, &receipt); err != nil {
			receipt.Error = err.Error()
		}
	} else {
		// exercise runs the trigger, requests, waits and checks once, with
		// one data row on a shared deploy. It reports whether the run stops
		// before lifecycle evidence.
		exercise := func(runID string, env []string, data map[string]any, phase func(string)) bool {
			captures := make(map[string]string)
			phase("trigger")
			if len(scenario.Trigger) > 0 || len(scenario.Requests) > 0 {
				triggerOutputPath := ""
				if len(scenario.Trigger) > 0 && len(scenario.WaitFor.Invocations) > 0 {
					output, err := os.CreateTemp("", "gregale-test-trigger-*.json")
					if err != nil {
						receipt.Error = fmt.Sprintf("create trigger output: %v", err)
						return true
					}
					triggerOutputPath = output.Name()
					_ = output.Close()
					defer func() { _ = os.Remove(triggerOutputPath) }()
					env = append(env, "GREGALE_TEST_TRIGGER_OUTPUT="+triggerOutputPath)
				}
				if len(scenario.Trigger) > 0 {
					if err := runCommand(ctx, "trigger", env, scenario.Trigger); err != nil {
						receipt.Error = fmt.Sprintf("application trigger command: %v", err)
						receipt.captureWakeEvidence(recorder)
						return true
					}
				}
				var requestEvidence []testHTTPRequestEvidence
				requestEvidence, err = runTestHTTPRequestsWithData(ctx, proxy.URL, runID, consumerEnv, scenario.Requests, captures, data)
				receipt.Requests = append(receipt.Requests, requestEvidence...)
				if err != nil {
					receipt.Error = fmt.Sprintf("application request: %v", err)
					receipt.captureWakeEvidence(recorder)
					return true
				}
				phase("completion")
				triggerValues := make(map[string]string)
				if triggerOutputPath != "" {
					triggerValues, err = readTestTriggerOutput(triggerOutputPath)
					if err != nil {
						receipt.Error = fmt.Sprintf("read application trigger output: %v", err)
						receipt.captureWakeEvidence(recorder)
						return true
					}
				}
				for key, value := range captures {
					if _, exists := triggerValues[key]; exists {
						receipt.Error = fmt.Sprintf("trigger output and HTTP capture both define %s", key)
						receipt.captureWakeEvidence(recorder)
						return true
					}
					triggerValues[key] = value
				}
				for _, condition := range scenario.WaitFor.Invocations {
					evidence, err := waitForTestInvocation(ctx, client, condition, serviceAppIDs[condition.Service], triggerValues[condition.TriggerKey])
					receipt.Invocations = append(receipt.Invocations, evidence)
					if err != nil {
						receipt.Error = fmt.Sprintf("wait for invocation from %s: %v", condition.Service, err)
						receipt.captureWakeEvidence(recorder)
						return true
					}
				}
				slugs := make([]string, 0, len(workloads))
				for _, workload := range workloads {
					slugs = append(slugs, workload.session.App.Slug)
				}
				outputs, err := waitForTestOutputs(ctx, client, slugs, scenario.WaitFor, bucketByName, runID)
				receipt.Outputs = outputs
				if err != nil {
					receipt.Error = fmt.Sprintf("wait for application output: %v", err)
					receipt.captureWakeEvidence(recorder)
					return true
				}
				receipt.QueueIdle = scenario.WaitFor.QueueIdle
				for _, condition := range scenario.WaitFor.Deliveries {
					serviceURL := serviceURLs[condition.Service]
					serviceSlug := serviceSlugs[condition.Service]
					evidence, err := waitForTestDelivery(ctx, client, serviceSlug, serviceURL, fixtureTokens[condition.Service], profile,
						serviceWakeBaseline[condition.Service], condition)
					receipt.Deliveries = append(receipt.Deliveries, evidence)
					if err != nil {
						receipt.Error = fmt.Sprintf("wait for delivery sink %s: %v", condition.Service, err)
						receipt.captureWakeEvidence(recorder)
						return true
					}
				}
			}
			phase("assertions")
			requestEvidence, err := runTestHTTPRequestsWithData(ctx, proxy.URL, runID, consumerEnv, scenario.Checks, captures, data)
			receipt.Requests = append(receipt.Requests, requestEvidence...)
			if err != nil {
				receipt.Error = fmt.Sprintf("application check: %v", err)
			} else if len(scenario.Command) > 0 {
				if err := runCommand(ctx, "assertion", env, scenario.Command); err != nil {
					receipt.Error = fmt.Sprintf("application assertion command: %v", err)
				}
			}
			return false
		}
		if len(cases) == 0 {
			if exercise(receipt.RunID, env, nil, advancePhase) {
				return
			}
		} else {
			*rows = runTestCaseRows(&receipt, env, cases, advancePhase, exercise)
		}
	}
	receipt.captureWakeEvidence(recorder)
	if testCaseRowsFailed(*rows) {
		// The row phases follow the first row; the last one closes failed
		// when any row failed, since receipt.Error holds only deploy errors.
		phases.advance("lifecycle_evidence", "failed")
	} else {
		advancePhase("lifecycle_evidence")
	}
	verifyContainedColdWakes()
	if testColdStartSpec(scenario, profile) == nil {
		if err := verifyTestProfile(ctx, client, session.App.Slug, profile, receipt.Evidence); err != nil {
			if receipt.Error != "" {
				receipt.Error += "; "
			}
			receipt.Error += fmt.Sprintf("lifecycle evidence: %v", err)
		}
		if profile != "warm" {
			receipt.ServiceWake = make(map[string]testServiceWakeEvidence, len(workloads)-1)
			for _, workload := range workloads[1:] {
				wakeBaseline, _ := testServiceRestartBaseline(serviceWakeBaseline[workload.name], receipt.Steps, workload.name)
				evidence, err := verifyTestServiceWake(ctx, client, workload.session.App.Slug, profile, wakeBaseline)
				if err != nil {
					if receipt.Error != "" {
						receipt.Error += "; "
					}
					receipt.Error += fmt.Sprintf("service %s lifecycle evidence: %v", workload.name, err)
				}
				if evidence.WakeID != "" {
					receipt.ServiceWake[workload.name] = evidence
				}
			}
		} else {
			receipt.ServiceHot = make(map[string]testServiceHotEvidence, len(workloads)-1)
			for _, workload := range workloads[1:] {
				var evidence testServiceHotEvidence
				var err error
				wakeBaseline, plannedRestarts := testServiceRestartBaseline(serviceWakeBaseline[workload.name], receipt.Steps, workload.name)
				if len(scenario.Services[workload.name].TCPPorts) > 0 {
					evidence, err = verifyTestServiceTCPHot(ctx, client, workload.session.App.Slug, wakeBaseline)
				} else if len(scenario.Services[workload.name].AsyncRoutes) > 0 && completedTestInvocation(receipt.Invocations, workload.name) {
					// The async dispatcher, not a sibling's HTTP request, calls
					// an async-routed service; its completed invocation is the
					// served request, and the wake timeline proves it ran hot.
					evidence, err = verifyTestServiceTCPHot(ctx, client, workload.session.App.Slug, wakeBaseline)
					evidence.Transport = "async"
				} else {
					evidence, err = verifyTestServiceHot(ctx, client, workload.session.App.Slug,
						wakeBaseline, serviceRequestBaseline[workload.name], serviceRequestCutoff[workload.name])
				}
				evidence.PlannedRestarts = plannedRestarts
				if len(plannedRestarts) > 0 {
					evidence.NoNewWake = false
				}
				if err != nil {
					if receipt.Error != "" {
						receipt.Error += "; "
					}
					receipt.Error += fmt.Sprintf("service %s hot evidence: %v", workload.name, err)
				}
				if evidence.RequestID != "" || evidence.NoNewWake || len(evidence.PlannedRestarts) > 0 {
					receipt.ServiceHot[workload.name] = evidence
				}
			}
		}
	}
	if receipt.Error == "" && receipt.CleanupError == "" {
		receipt.Status = "passed"
	}
	if scenario.efficiencyIdleGap > 0 && receipt.Status == "passed" {
		advancePhase("efficiency")
		receipt.Efficiency = runTestEfficiency(ctx, client, scenario, receipt, proxy.URL)
	}
	advancePhase("cleanup")
	return
}

func (r *testRunReceipt) addCleanupError(message string) {
	if r.CleanupError != "" {
		r.CleanupError += "; "
	}
	r.CleanupError += message
	r.Status = "failed"
}

func runTestScenarioSteps(ctx context.Context, client *Client, sourceDir, baseURL string, env, consumerEnv []string, runID string, steps []testScenarioStep, captures map[string]string, receipt *testRunReceipt) error {
	faultActive := false
	loadEvidenceByStep := make(map[string]*testLoadEvidence, len(steps))
	defer func() {
		if !faultActive {
			return
		}
		cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
		defer cancel()
		if err := client.ClearScenarioTestChaos(cleanupCtx, runID); err != nil {
			receipt.addCleanupError(fmt.Sprintf("clear scenario chaos plan: %v", err))
		}
	}()

	for i, step := range steps {
		evidence := testScenarioStepEvidence{Name: step.Name, StartedAt: time.Now().UTC(), Status: "failed"}
		stepErr := func() error {
			if step.Restart != nil {
				var err error
				evidence.Restart, err = runTestRestart(ctx, client, baseURL, env, consumerEnv, runID, *step.Restart, captures)
				return err
			}
			if step.Chaos != nil {
				plan, err := step.Chaos.plan()
				if err != nil {
					return fmt.Errorf("prepare chaos plan: %w", err)
				}
				installed, err := client.InjectScenarioTestChaos(ctx, runID, api.InjectScenarioTestChaosRequest{
					DurationMS: plan.DurationMS,
					Rules:      scenarioChaosAPIRules(plan.Rules),
				})
				if err != nil {
					return fmt.Errorf("install scenario chaos plan: %w", err)
				}
				faultActive = true
				evidence.Chaos = newTestChaosEvidence(step.Chaos, plan, installed)
			}
			if step.ClearChaos {
				if err := client.ClearScenarioTestChaos(ctx, runID); err != nil {
					return fmt.Errorf("clear scenario chaos plan: %w", err)
				}
				faultActive = false
				evidence.FaultCleared = true
			}
			stepEnv := withTestCommandEnv(env,
				"GREGALE_TEST_STEP", step.Name,
				"GREGALE_TEST_STEP_INDEX", strconv.Itoa(i+1),
			)
			if len(step.Command) > 0 {
				if err := runTestCommand(ctx, sourceDir, stepEnv, step.Command); err != nil {
					return fmt.Errorf("command: %w", err)
				}
			}
			if step.Load != nil {
				var err error
				evidence.Load, evidence.Relative, err = runTestScenarioStepLoad(ctx, client, baseURL, runID,
					consumerEnv, step, captures, loadEvidenceByStep)
				if err != nil {
					return err
				}
				loadEvidenceByStep[step.Name] = evidence.Load
				return nil
			}
			for _, requests := range [][]testHTTPRequest{step.Requests, step.Checks} {
				requestEvidence, err := runTestHTTPRequests(ctx, baseURL, runID, consumerEnv, requests, captures)
				evidence.Requests = append(evidence.Requests, requestEvidence...)
				receipt.Requests = append(receipt.Requests, requestEvidence...)
				if err != nil {
					return fmt.Errorf("HTTP assertion: %w", err)
				}
			}
			return nil
		}()
		if evidence.Chaos != nil {
			evidenceCtx, evidenceCancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			captureErr := captureTestChaosMatches(evidenceCtx, client, runID, evidence.Chaos)
			evidenceCancel()
			if captureErr != nil {
				if stepErr != nil {
					stepErr = fmt.Errorf("%w; %w", stepErr, captureErr)
				} else {
					stepErr = captureErr
				}
			}
		}
		evidence.FinishedAt = time.Now().UTC()
		evidence.DurationMS = evidence.FinishedAt.Sub(evidence.StartedAt).Milliseconds()
		if stepErr != nil {
			evidence.Error = stepErr.Error()
			receipt.Steps = append(receipt.Steps, evidence)
			return fmt.Errorf("step %q: %w", step.Name, stepErr)
		}
		evidence.Status = "passed"
		receipt.Steps = append(receipt.Steps, evidence)
	}
	return nil
}

func runTestScenarioLoadOnce(ctx context.Context, client *Client, baseURL, runID string, consumerEnv []string, steps []testHTTPRequest, captures map[string]string, load *testLoadConfig) (*testLoadEvidence, error) {
	if len(load.ChaosSchedule) == 0 {
		return runTestLoadWithCaptures(ctx, baseURL, runID, consumerEnv, steps, nil, captures, load)
	}
	if client == nil {
		return nil, errors.New("load.chaos_schedule requires the real-vm engine")
	}
	var correlationErr error
	load, correlationErr = withTestRequestCorrelation(load)
	if correlationErr != nil {
		return nil, correlationErr
	}
	loadWithSchedule := *load
	clock := newTestLoadPhaseClock(len(load.ChaosSchedule))
	loadWithSchedule.ChaosPhaseClock = clock
	for _, phase := range load.ChaosSchedule {
		if (phase.RetryAmplification != nil && phase.RetryAmplification.PerRequest) || len(phase.RequestDeadlines) > 0 {
			clock.correlationGate = &sync.RWMutex{}
			clock.correlationGate.Lock()
			loadWithSchedule.CorrelationGate = clock.correlationGate
			break
		}
	}
	started := make(chan time.Time, 1)
	loadWithSchedule.OnStart = func(at time.Time) {
		clock.start(at)
		started <- at
	}
	monitorCtx, cancelMonitor := context.WithCancel(ctx)
	defer cancelMonitor()
	monitorDone := make(chan []testCircuitObservation, 1)
	poolDone := make(chan []testPoolSample, 1)
	go func() {
		poolDone <- monitorTestPoolExhaustion(monitorCtx, baseURL, consumerEnv, load.PoolExhaustion, clock)
	}()
	leakDone := make(chan []testConnectionSample, 1)
	go func() {
		leakDone <- monitorTestConnectionLeaks(monitorCtx, baseURL, consumerEnv, load.ConnectionLeaks, clock)
	}()
	scheduleCtx, cancelSchedule := context.WithCancel(ctx)
	type scheduleOutcome struct {
		result testChaosScheduleResult
		err    error
	}
	scheduleDone := make(chan scheduleOutcome, 1)
	go func() {
		var at time.Time
		select {
		case at = <-started:
		case <-scheduleCtx.Done():
			if clock.correlationGate != nil {
				clock.correlationGate.Unlock()
			}
			monitorDone <- nil
			scheduleDone <- scheduleOutcome{err: scheduleCtx.Err()}
			return
		}
		go func() { monitorDone <- monitorTestCircuitBreakers(monitorCtx, baseURL, consumerEnv, load, clock) }()
		result, err := runTestChaosSchedule(scheduleCtx, client, runID, load.ChaosSchedule, clock, at)
		if err != nil {
			cancelSchedule()
		}
		scheduleDone <- scheduleOutcome{result: result, err: err}
	}()

	report, loadErr := runTestLoadWithCaptures(scheduleCtx, baseURL, runID, consumerEnv, steps, nil, captures, &loadWithSchedule)
	if report == nil || report.DurationMS+1 < float64(load.Duration.Milliseconds()) {
		cancelSchedule()
	}
	outcome := <-scheduleDone
	cancelSchedule()
	cancelMonitor()
	observations := <-monitorDone
	leakSamples := <-leakDone
	poolSamples := <-poolDone
	if report != nil {
		for i, fault := range outcome.result.Phases {
			if i < len(report.ChaosPhases) {
				phase := &report.ChaosPhases[i]
				phase.Chaos = fault
				window := clock.window(i)
				phase.StartedAt, phase.FinishedAt = window.StartedAt, window.FinishedAt
				if !window.StartedAt.IsZero() && !window.FinishedAt.IsZero() {
					phase.ActualDurationMS = window.FinishedAt.Sub(window.StartedAt).Milliseconds()
				}
			}
		}
	}
	if report != nil {
		loadErr = errors.Join(loadErr, applyTestRequestDeadlines(report, load), applyTestRetryAmplification(report, load, outcome.err), applyTestConnectionAttempts(report, load, outcome.err), applyTestCircuitBreakers(report, load, clock, observations, outcome.err))
		loadErr = errors.Join(loadErr, applyTestConnectionLeaks(ctx, baseURL, consumerEnv, report, load, clock, leakSamples, outcome.err))
		loadErr = errors.Join(loadErr, applyTestPoolExhaustion(ctx, baseURL, consumerEnv, report, load, clock, poolSamples, outcome.err))
		loadErr = errors.Join(loadErr, applyTestOutageCycles(report, load, outcome.err))
	}
	if outcome.err != nil && !errors.Is(outcome.err, context.Canceled) {
		if report != nil {
			report.Status = "failed"
		}
		return report, fmt.Errorf("chaos schedule: %w", outcome.err)
	}
	return report, loadErr
}

func runTestScenarioStepLoad(ctx context.Context, client *Client, baseURL, runID string, consumerEnv []string, step testScenarioStep, captures map[string]string, priorLoads map[string]*testLoadEvidence) (*testLoadEvidence, *testStagedLoadComparisonEvidence, error) {
	loadScenario := testScenario{Requests: step.Requests, Checks: step.Checks, Load: step.Load}
	load, err := resolveTestLoadConfig(loadScenario, testLoadOverrides{})
	if err != nil {
		return nil, nil, fmt.Errorf("prepare SLO load: %w", err)
	}
	httpSteps := append(append([]testHTTPRequest{}, step.Requests...), step.Checks...)
	relative := step.Load.Relative
	if relative == nil {
		report, err := runTestScenarioLoadOnce(ctx, client, baseURL, runID, consumerEnv, httpSteps, captures, load)
		if err != nil {
			return report, nil, fmt.Errorf("SLO load: %w", err)
		}
		return report, nil, nil
	}
	baseline := priorLoads[relative.CompareTo]
	if baseline == nil {
		return nil, nil, fmt.Errorf("relative SLO baseline step %q has no load evidence", relative.CompareTo)
	}
	comparison := &testStagedLoadComparisonEvidence{BaselineStep: relative.CompareTo, Status: "failed"}
	retryTimeout, interval := time.Duration(0), time.Second
	requiredConsecutivePasses := 1
	var retryDeadline time.Time
	if relative.Retry != nil {
		retryTimeout, _ = time.ParseDuration(relative.Retry.Timeout)
		if relative.Retry.ConsecutivePasses != nil {
			requiredConsecutivePasses = *relative.Retry.ConsecutivePasses
		}
		if relative.Retry.Interval != "" {
			interval, _ = time.ParseDuration(relative.Retry.Interval)
		}
		retryDeadline = time.Now().Add(retryTimeout)
	}
	comparison.RequiredConsecutivePasses = requiredConsecutivePasses
	recoveryStarted := time.Now()
	var lastLoadErr error
	var lastReport *testLoadEvidence
	totalRequests, consecutivePasses := 0, 0
	for attempt := 1; ; attempt++ {
		if totalRequests >= testLoadMaxRequests {
			return lastReport, comparison, testStagedLoadRetryFailure(comparison, errors.New("recovery retry reached the total HTTP-step limit"))
		}
		attemptStarted := time.Now()
		attemptCtx := ctx
		cancel := func() {}
		attemptRunID := runID
		if relative.Retry != nil {
			attemptCtx, cancel = context.WithDeadline(ctx, retryDeadline)
			attemptRunID = fmt.Sprintf("%s-%s-attempt-%d", runID, step.Name, attempt)
		}
		attemptLoad := *load
		attemptLoad.RequestLimit = testLoadMaxRequests - totalRequests
		report, loadErr := runTestScenarioLoadOnce(attemptCtx, client, baseURL, attemptRunID, consumerEnv, httpSteps, captures, &attemptLoad)
		cancel()
		if report == nil {
			return nil, comparison, errors.New("SLO load returned no evidence")
		}
		totalRequests += report.Requests
		lastReport = report
		check := compareTestStagedLoadRelative(relative.CompareTo, baseline, report, relative)
		comparison.Checks = check.Checks
		comparison.Attempts = attempt
		comparison.ElapsedMS = time.Since(recoveryStarted).Milliseconds()
		attemptPassed := loadErr == nil && check.Status == "passed"
		if attemptPassed {
			consecutivePasses++
		} else {
			consecutivePasses = 0
		}
		comparison.ConsecutivePasses = consecutivePasses
		attemptEvidence := testStagedLoadComparisonAttempt{
			Number: attempt, DurationMS: time.Since(attemptStarted).Milliseconds(),
			Status: "failed", LoadStatus: report.Status, ComparisonStatus: check.Status,
			ConsecutivePasses: consecutivePasses, Checks: check.Checks,
		}
		if loadErr != nil {
			attemptEvidence.Error = loadErr.Error()
		}
		if attemptPassed {
			attemptEvidence.Status = "passed"
		}
		if attemptPassed && consecutivePasses >= requiredConsecutivePasses {
			comparison.Status = "passed"
			comparison.ElapsedMS = time.Since(recoveryStarted).Milliseconds()
			comparison.History = append(comparison.History, attemptEvidence)
			return report, comparison, nil
		}
		comparison.Status = "failed"
		if attemptPassed {
			comparison.Status = "waiting"
		}
		comparison.History = append(comparison.History, attemptEvidence)
		lastLoadErr = loadErr
		if relative.Retry == nil {
			if loadErr != nil {
				return report, comparison, fmt.Errorf("SLO load: %w", loadErr)
			}
			return report, comparison, errors.New(testStagedLoadComparisonFailure(comparison))
		}
		if ctx.Err() != nil {
			comparison.ElapsedMS = time.Since(recoveryStarted).Milliseconds()
			comparison.Status = "failed"
			return report, comparison, fmt.Errorf("recovery wait: %w", ctx.Err())
		}
		comparison.ElapsedMS = time.Since(recoveryStarted).Milliseconds()
		remaining := time.Until(retryDeadline)
		if remaining <= 0 {
			return report, comparison, testStagedLoadRetryFailure(comparison, lastLoadErr)
		}
		if !testStagedRelativeLoadRetryable(report) {
			if loadErr != nil {
				return report, comparison, fmt.Errorf("SLO load: %w", loadErr)
			}
			return report, comparison, errors.New(testStagedLoadComparisonFailure(comparison))
		}
		if attempt >= testLoadRelativeMaxAttempts {
			return report, comparison, testStagedLoadRetryFailure(comparison, lastLoadErr)
		}
		wait := interval
		if wait > remaining {
			wait = remaining
		}
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return report, comparison, fmt.Errorf("recovery wait: %w", ctx.Err())
		case <-timer.C:
		}
		if wait == remaining || time.Until(retryDeadline) <= 0 {
			comparison.ElapsedMS = time.Since(recoveryStarted).Milliseconds()
			return report, comparison, testStagedLoadRetryFailure(comparison, lastLoadErr)
		}
	}
}

func testStagedRelativeLoadRetryable(report *testLoadEvidence) bool {
	if report == nil {
		return false
	}
	switch report.StopReason {
	case "canceled", "scenario_timeout", "time_limit", "request_limit", "dropped_arrivals":
		return false
	default:
		return true
	}
}

func testStagedLoadRetryFailure(comparison *testStagedLoadComparisonEvidence, loadErr error) error {
	comparison.Status = "failed"
	message := fmt.Sprintf("recovery SLO did not pass after %d attempt(s) in %dms", comparison.Attempts, comparison.ElapsedMS)
	incompleteStreak := comparison.ConsecutivePasses > 0 && comparison.ConsecutivePasses < comparison.RequiredConsecutivePasses
	if incompleteStreak {
		message += fmt.Sprintf("; only %d of %d consecutive passing attempts completed", comparison.ConsecutivePasses, comparison.RequiredConsecutivePasses)
	}
	if loadErr != nil {
		return fmt.Errorf("%s; latest load attempt: %w", message, loadErr)
	}
	if incompleteStreak {
		return errors.New(message)
	}
	return fmt.Errorf("%s: %s", message, testStagedLoadComparisonFailure(comparison))
}

func withTestCommandEnv(env []string, pairs ...string) []string {
	out := make([]string, 0, len(env)+len(pairs)/2)
	keys := make(map[string]bool, len(pairs)/2)
	for i := 0; i+1 < len(pairs); i += 2 {
		keys[pairs[i]] = true
	}
	for _, entry := range env {
		key, _, ok := strings.Cut(entry, "=")
		if !ok || !keys[key] {
			out = append(out, entry)
		}
	}
	for i := 0; i+1 < len(pairs); i += 2 {
		out = append(out, pairs[i]+"="+pairs[i+1])
	}
	return out
}

func (r *testRunReceipt) captureWakeEvidence(recorder *testProxyRecorder) {
	evidence := recorder.snapshot()
	r.Evidence = &evidence
}

func prepareTestProfile(ctx context.Context, client *Client, slug, profile string) error {
	switch profile {
	case "warm":
		if err := client.Park(ctx, slug); err != nil {
			return err
		}
		response, err := client.Wake(ctx, slug)
		if err != nil {
			return err
		}
		if response.WakeID == "" {
			return errors.New("wake response omitted wake_id")
		}
		_, err = waitForAppWakeOrInstance(ctx, client, slug, response.WakeID, response.InstanceID, 2*time.Minute, 250*time.Millisecond)
		return err
	case "cold":
		return client.ParkPreviewFresh(ctx, slug)
	case "restored":
		return client.Park(ctx, slug)
	default:
		return fmt.Errorf("unknown profile %q", profile)
	}
}

type testWakeBootClient interface {
	ListWakeTimeline(context.Context, string, string, string, int) (api.WakeTimelineResponse, error)
}

type testServiceWakeClient interface {
	testWakeBootClient
	GetAppWakeTimeline(context.Context, string, api.AppWakeTimelineOptions) (api.AppWakeTimelineResponse, error)
}

func verifyTestProfile(ctx context.Context, client testWakeBootClient, slug, profile string, evidence *testWakeEvidence) error {
	if evidence.Requests == 0 {
		return errors.New("assertion command sent no requests through GREGALE_TEST_URL")
	}
	if evidence.EdgeAnswered == evidence.Requests {
		return errors.New("every request was answered at the edge (the health path never reaches the app); add a request to an application route")
	}
	if profile == "warm" {
		if evidence.Header != wire.HotWakeValue || evidence.WakeID != "" {
			return fmt.Errorf("first request observed wake=%q wake_id=%q; expected hot", evidence.Header, evidence.WakeID)
		}
		return nil
	}
	if evidence.WakeID == "" {
		return fmt.Errorf("first request has no wake_id (wake=%q)", evidence.Header)
	}
	want := "restore"
	wantHeader := wire.RestoredWakeValue
	if profile == "cold" {
		want = "cold_boot"
		wantHeader = wire.ColdWakeValue
	}
	if evidence.Header != wantHeader {
		return fmt.Errorf("first request observed wake=%q; expected %q", evidence.Header, wantHeader)
	}
	method, err := verifyWakeBootMethod(ctx, client, slug, evidence.WakeID, want)
	evidence.Method = method
	return err
}

func verifyTestServiceWake(ctx context.Context, client testServiceWakeClient, slug, profile string, baseline map[string]bool) (testServiceWakeEvidence, error) {
	want := "restore"
	if profile == "cold" {
		want = "cold_boot"
	}
	deadline := time.NewTimer(15 * time.Second)
	defer deadline.Stop()
	ticker := time.NewTicker(200 * time.Millisecond)
	defer ticker.Stop()
	for {
		timeline, err := client.GetAppWakeTimeline(ctx, slug, api.AppWakeTimelineOptions{})
		if err != nil {
			return testServiceWakeEvidence{}, err
		}
		if wakeID := firstNewTestWakeID(timeline.Rows, baseline); wakeID != "" {
			evidence := testServiceWakeEvidence{WakeID: wakeID}
			evidence.Method, err = verifyWakeBootMethod(ctx, client, slug, wakeID, want)
			return evidence, err
		}
		select {
		case <-ctx.Done():
			return testServiceWakeEvidence{}, ctx.Err()
		case <-deadline.C:
			return testServiceWakeEvidence{}, fmt.Errorf("no %s wake observed after scenario trigger", profile)
		case <-ticker.C:
		}
	}
}

type testServiceHotClient interface {
	GetAppWakeTimeline(context.Context, string, api.AppWakeTimelineOptions) (api.AppWakeTimelineResponse, error)
	ListAppDebugRequestsWithOptions(context.Context, string, api.DebugTelemetryListOptions) (api.DebugTelemetryListResponse, error)
}

func testTelemetryRequestKey(request api.DebugTelemetryRequestItem) string {
	if request.ID != "" {
		return request.ID
	}
	return request.RequestID
}

func firstNewTestServiceRequest(requests []api.DebugTelemetryRequestItem, baseline map[string]bool, cutoff time.Time) (api.DebugTelemetryRequestItem, bool) {
	// The debug API returns newest first. An app-handled row has an instance
	// ID; edge rejections cannot attest that the sibling VM served traffic.
	// ReceivedAt excludes a deployment smoke whose telemetry arrived late.
	for i := len(requests) - 1; i >= 0; i-- {
		request := requests[i]
		receivedAt, err := time.Parse(time.RFC3339Nano, request.ReceivedAt)
		if err != nil || !receivedAt.After(cutoff) {
			continue
		}
		if key := testTelemetryRequestKey(request); key != "" && !baseline[key] && request.InstanceID != "" {
			return request, true
		}
	}
	return api.DebugTelemetryRequestItem{}, false
}

// completedTestInvocation reports whether wait_for saw service's invocation
// complete in this run.
func completedTestInvocation(invocations []testInvocationEvidence, service string) bool {
	for _, invocation := range invocations {
		if invocation.Service == service && invocation.State == "completed" {
			return true
		}
	}
	return false
}

func verifyTestServiceHot(ctx context.Context, client testServiceHotClient, slug string,
	wakeBaseline, requestBaseline map[string]bool, cutoff time.Time) (testServiceHotEvidence, error) {
	deadline := time.NewTimer(15 * time.Second)
	defer deadline.Stop()
	ticker := time.NewTicker(200 * time.Millisecond)
	defer ticker.Stop()
	for {
		wakes, err := client.GetAppWakeTimeline(ctx, slug, api.AppWakeTimelineOptions{})
		if err != nil {
			return testServiceHotEvidence{}, err
		}
		if wakeID := firstNewTestWakeID(wakes.Rows, wakeBaseline); wakeID != "" {
			return testServiceHotEvidence{}, fmt.Errorf("service woke during warm scenario (wake %s)", wakeID)
		}
		requests, err := client.ListAppDebugRequestsWithOptions(ctx, slug, api.DebugTelemetryListOptions{Since: "1h", Limit: 200})
		if err != nil {
			return testServiceHotEvidence{}, err
		}
		if request, ok := firstNewTestServiceRequest(requests.Requests, requestBaseline, cutoff); ok {
			evidence := testServiceHotEvidence{RequestID: request.RequestID, InstanceID: request.InstanceID, Status: request.Status}
			if evidence.RequestID == "" {
				evidence.RequestID = request.ID
			}
			if request.ColdBoot {
				return evidence, fmt.Errorf("service request %s required a wake during warm scenario", evidence.RequestID)
			}
			return evidence, nil
		}
		select {
		case <-ctx.Done():
			return testServiceHotEvidence{}, ctx.Err()
		case <-deadline.C:
			return testServiceHotEvidence{}, errors.New("no app-handled service request observed during warm scenario")
		case <-ticker.C:
		}
	}
}

func firstNewTestWakeID(rows []api.WakeTimelineJSONRow, baseline map[string]bool) string {
	// The API returns newest first. Verify the first post-trigger wake, not
	// a later successful retry that could conceal a failed restore.
	for i := len(rows) - 1; i >= 0; i-- {
		if id := rows[i].WakeID; id != "" && !baseline[id] {
			return id
		}
	}
	return ""
}

func verifyWakeBootMethod(ctx context.Context, client testWakeBootClient, slug, wakeID, want string) (string, error) {
	deadline := time.NewTimer(15 * time.Second)
	defer deadline.Stop()
	ticker := time.NewTicker(200 * time.Millisecond)
	defer ticker.Stop()
	observed := ""
	for {
		timeline, err := client.ListWakeTimeline(ctx, slug, wakeID, "", 100)
		if err != nil {
			return observed, err
		}
		for _, event := range timeline.Events {
			if event.Kind != "wake.boot_completed" {
				continue
			}
			method, _ := event.Data["method"].(string)
			if method == want {
				return method, nil
			}
			if method != "" {
				observed = method
			}
		}
		select {
		case <-ctx.Done():
			return observed, ctx.Err()
		case <-deadline.C:
			return observed, fmt.Errorf("expected %s boot; observed %q for wake %s", want, observed, wakeID)
		case <-ticker.C:
		}
	}
}

func scenarioHasRestartSteps(scenario testScenario) bool {
	for _, step := range scenario.Steps {
		if step.Restart != nil {
			return true
		}
	}
	return false
}

// testSessionLease bounds how long a test workload outlives a CLI that was
// killed before cleanup (SIGKILL, a CI job timeout). The CLI still destroys
// every session itself; the lease is only the backstop, so it is the scenario
// timeout plus a margin, never the 24-hour `gregale dev` default that held an
// orphan's developer slot, databases and buckets for a day. The server
// refuses leases below api.DeveloperLeaseMin.
func testSessionLease(timeout time.Duration) time.Duration {
	return max(timeout+30*time.Minute, api.DeveloperLeaseMin)
}

// releaseUnconfirmedTestSession destroys a test session whose create request
// may have committed without its response arriving: an interrupt, a timeout
// or a lost connection. A request the API refused created nothing.
func releaseUnconfirmedTestSession(ctx context.Context, client *Client, project, runID string, createErr error) {
	var apiErr *APIError
	if errors.As(createErr, &apiErr) {
		return
	}
	cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	_ = client.DestroyDevSession(cleanupCtx, project, runID)
}

func runTestCommand(ctx context.Context, dir string, env, argv []string) error {
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	// A canceled shell must also stop the children running the scenario. Bound
	// pipe draining when a descendant retains stdout after the leader exits.
	if configureLocalAppProcess(cmd) == nil {
		cmd.Cancel = func() error { return signalLocalAppProcess(cmd, true) }
	}
	cmd.WaitDelay = 2 * time.Second
	cmd.Dir = dir
	cmd.Env = env
	cmd.Stdout = osStdout
	if jsonOutput {
		cmd.Stdout = osStderr
	}
	cmd.Stderr = osStderr
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return fmt.Errorf("%s: %w", argv[0], ctx.Err())
		}
		return fmt.Errorf("%s: %w", argv[0], err)
	}
	return nil
}

func testCommandBaseEnv() []string {
	base := os.Environ()
	clean := make([]string, 0, len(base))
	for _, entry := range base {
		key, _, _ := strings.Cut(entry, "=")
		if key != tokenEnvVar && key != legacyTokenEnvVar && !strings.HasPrefix(key, "GREGALE_TEST_") {
			clean = append(clean, entry)
		}
	}
	return clean
}

type testOutputClient interface {
	QueueState(context.Context, string) (api.QueueStateResponse, error)
	ListBucketObjects(context.Context, string, string, string, string, int) (api.BucketObjectPage, error)
}

// testBucketLister reads an app's buckets.
type testBucketLister interface {
	ListObjectBuckets(context.Context, string) (api.ObjectBucketList, error)
}

// waitForTestBucketReady waits for a bucket whose create answered while
// provisioning was still being retried (202): bindings need a ready bucket.
func waitForTestBucketReady(ctx context.Context, client testBucketLister, slug string, bucket api.ObjectBucket) (api.ObjectBucket, error) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	for bucket.State != "ready" {
		select {
		case <-ctx.Done():
			return bucket, fmt.Errorf("bucket %s is still %s", bucket.Name, bucket.State)
		case <-time.After(2 * time.Second):
		}
		list, err := client.ListObjectBuckets(ctx, slug)
		if err != nil {
			return bucket, err
		}
		found := false
		for _, item := range list.Items {
			if item.ID == bucket.ID {
				bucket, found = item, true
				break
			}
		}
		if !found {
			return bucket, fmt.Errorf("bucket %s disappeared while provisioning", bucket.Name)
		}
	}
	return bucket, nil
}

func waitForTestOutputs(ctx context.Context, client testOutputClient, slugs []string, conditions testWaitFor, buckets map[string]testBucketRef, runID string) ([]testOutputEvidence, error) {
	if !conditions.QueueIdle && len(conditions.Objects) == 0 {
		return nil, nil
	}
	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()
	idleSamples := 0
	for {
		ready := true
		if conditions.QueueIdle {
			allIdle := true
			for _, slug := range slugs {
				state, err := client.QueueState(ctx, slug)
				if err != nil {
					return nil, fmt.Errorf("read queue state for %s: %w", slug, err)
				}
				if state.Depth != 0 || state.InFlight != 0 {
					allIdle = false
				}
			}
			if allIdle {
				idleSamples++
			} else {
				idleSamples = 0
			}
			ready = idleSamples >= 2
		}
		observed := make([]testOutputEvidence, 0, len(conditions.Objects))
		for _, condition := range conditions.Objects {
			bucket := buckets[condition.Bucket]
			prefix := strings.ReplaceAll(condition.Prefix, "${GREGALE_TEST_RUN_ID}", runID)
			output := testOutputEvidence{Bucket: bucket.Name, Prefix: prefix}
			cursor := ""
			for pages := 0; pages < 100; pages++ {
				page, err := client.ListBucketObjects(ctx, bucket.AppSlug, bucket.ID, prefix, cursor, 100)
				if err != nil {
					return observed, fmt.Errorf("list bucket %s: %w", bucket.Name, err)
				}
				for _, object := range page.Items {
					output.Count++
					output.TotalBytes += object.SizeBytes
				}
				if page.NextCursor == "" {
					break
				}
				if pages == 99 {
					return observed, fmt.Errorf("bucket %s output listing exceeded 10000 objects", bucket.Name)
				}
				cursor = page.NextCursor
			}
			observed = append(observed, output)
			if output.Count < condition.MinCount || output.TotalBytes < condition.MinTotalBytes {
				ready = false
			}
		}
		if ready {
			return observed, nil
		}
		select {
		case <-ctx.Done():
			return observed, fmt.Errorf("completion conditions not reached: %w", ctx.Err())
		case <-ticker.C:
		}
	}
}

type testDeliveryClient interface {
	GetAppWakeTimeline(context.Context, string, api.AppWakeTimelineOptions) (api.AppWakeTimelineResponse, error)
}

func waitForTestDelivery(ctx context.Context, client testDeliveryClient, slug, serviceURL, token, profile string,
	baseline map[string]bool, condition testDeliveryOutput) (testDeliveryEvidence, error) {
	evidence := testDeliveryEvidence{Service: condition.Service}
	url := strings.TrimRight(serviceURL, "/") + "/__gregale_test__/attempts"
	httpClient := &http.Client{Timeout: 30 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}
	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()
	awake := profile == "warm"
	lastIssue := ""
	for {
		if !awake {
			timeline, err := client.GetAppWakeTimeline(ctx, slug, api.AppWakeTimelineOptions{})
			if err != nil {
				return evidence, fmt.Errorf("read sink wake timeline: %w", err)
			}
			awake = firstNewTestWakeID(timeline.Rows, baseline) != ""
		}
		if awake {
			request, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
			if err != nil {
				return evidence, err
			}
			request.Header.Set("Authorization", "Bearer "+token)
			response, err := httpClient.Do(request)
			if err != nil {
				lastIssue = err.Error()
			} else if response.StatusCode >= 500 {
				lastIssue = fmt.Sprintf("HTTP %d", response.StatusCode)
				_ = response.Body.Close()
			} else {
				if response.StatusCode != http.StatusOK {
					_ = response.Body.Close()
					return evidence, fmt.Errorf("read sink attempts: HTTP %d", response.StatusCode)
				}
				var payload struct {
					Attempts []struct {
						Status int `json:"status"`
					} `json:"attempts"`
				}
				err = json.NewDecoder(io.LimitReader(response.Body, 1<<20)).Decode(&payload)
				_ = response.Body.Close()
				if err != nil {
					return evidence, fmt.Errorf("decode sink attempts: %w", err)
				}
				evidence.Statuses = evidence.Statuses[:0]
				for _, attempt := range payload.Attempts {
					evidence.Statuses = append(evidence.Statuses, attempt.Status)
				}
				evidence.Attempts = len(evidence.Statuses)
				lastIssue = fmt.Sprintf("%d attempts", evidence.Attempts)
				if evidence.Attempts >= condition.MinAttempts &&
					(condition.LastStatus == 0 || evidence.Statuses[evidence.Attempts-1] == condition.LastStatus) {
					return evidence, nil
				}
			}
		}
		select {
		case <-ctx.Done():
			return evidence, fmt.Errorf("delivery condition not reached (last read: %s): %w", lastIssue, ctx.Err())
		case <-ticker.C:
		}
	}
}

type testProxyRecorder struct {
	mu       sync.Mutex
	evidence testWakeEvidence
	// evidenceSequence is the request sequence the wake evidence came from.
	evidenceSequence int
}

type testProxyRequestKey struct{}

func (r *testProxyRecorder) reset() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.evidence = testWakeEvidence{}
	r.evidenceSequence = 0
}

func (r *testProxyRecorder) snapshot() testWakeEvidence {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.evidence
}

func newTestProxy(target *url.URL) (*httptest.Server, *testProxyRecorder) {
	recorder := &testProxyRecorder{}
	proxy := httputil.NewSingleHostReverseProxy(target)
	originalDirector := proxy.Director             //nolint:staticcheck // SA1019: fixture mirrors the retained production forwarding contract.
	proxy.Director = func(request *http.Request) { //nolint:staticcheck // SA1019: fixture mirrors the retained production forwarding contract.
		originalDirector(request)
		request.Host = target.Host
	}
	proxy.ModifyResponse = func(response *http.Response) error {
		recorder.mu.Lock()
		defer recorder.mu.Unlock()
		// The gateway answers the health path itself without consulting the
		// VM, so that response carries no wake evidence. production-us hunt
		// #8: `test init` puts GET /healthz first, and every real-VM profile
		// failed with "first request has no wake_id".
		if strings.EqualFold(response.Header.Get("X-Faas-Health-Source"), "edge") {
			recorder.evidence.EdgeAnswered++
			return nil
		}
		// Requests may finish out of order. The earliest request the app
		// served establishes the profile's wake evidence.
		sequence, _ := response.Request.Context().Value(testProxyRequestKey{}).(int)
		if recorder.evidenceSequence == 0 || sequence < recorder.evidenceSequence {
			recorder.evidenceSequence = sequence
			recorder.evidence.Header = response.Header.Get(wire.WakeHeader)
			recorder.evidence.WakeID = response.Header.Get("X-Faas-Wake-ID")
			recorder.evidence.Status = response.StatusCode
		}
		return nil
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		recorder.mu.Lock()
		recorder.evidence.Requests++
		sequence := recorder.evidence.Requests
		recorder.mu.Unlock()
		proxy.ServeHTTP(w, request.WithContext(context.WithValue(request.Context(), testProxyRequestKey{}, sequence)))
	}))
	return server, recorder
}

func writeTestReport(path string, receipts []testRunReceipt) error {
	body, err := json.MarshalIndent(receipts, "", "  ")
	if err != nil {
		return err
	}
	body = append(body, '\n')
	if err := os.WriteFile(path, body, 0o600); err != nil {
		return err
	}
	return nil
}

// errNoSimulationCommand says what --engine simulated needs and what to run
// instead: the bare "has no simulation command" left users guessing which key
// to add (microservices-demo feedback 2026-11-16).
func errNoSimulationCommand(scenario string) error {
	return fmt.Errorf("scenario %q has no simulation command; --engine simulated runs the scenario's `simulation:` command "+
		"(for example `simulation: [node, --test, test/checkout.simulated.test.mjs]` in gregale-test.yaml), "+
		"or run it against a real deployment with --engine real-vm or a local server with --engine local --base-url URL; "+
		"see "+docsSiteURL+"/scenario-tests", scenario)
}
