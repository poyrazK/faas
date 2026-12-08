package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// localTestRemoteDomain is the hosted platform's app domain. Besides a
// loopback origin, --base-url accepts one of its apps' default HTTPS hosts,
// so a smoke or load scenario can run against a live deployment without a
// localhost reverse proxy. Other hosts stay refused: the local engine must
// not become a load generator pointed at somebody else's site.
const localTestRemoteDomain = "gregale.dev"

func validateLocalTestURL(raw string) (string, error) {
	parsed, err := url.Parse(raw)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" || parsed.User != nil || parsed.RawQuery != "" || parsed.ForceQuery || parsed.Fragment != "" || strings.Contains(raw, "#") || (parsed.Path != "" && parsed.Path != "/") {
		return "", errors.New("--base-url must be an origin, such as http://localhost:3000 or https://my-app.gregale.dev, without a path, credentials, query, or fragment")
	}
	host := parsed.Hostname()
	if port := parsed.Port(); port != "" {
		number, err := strconv.Atoi(port)
		if err != nil || number < 1 || number > 65535 {
			return "", errors.New("--base-url port must be between 1 and 65535")
		}
	}
	if isGregaleAppHost(host) {
		if parsed.Scheme != "https" || parsed.Port() != "" {
			return "", errors.New("a Gregale app --base-url must be https://<app>." + localTestRemoteDomain + " without a port")
		}
		return strings.TrimSuffix(parsed.String(), "/"), nil
	}
	if parsed.Scheme != "http" {
		return "", errors.New("--engine local accepts http:// loopback origins or https://<app>." + localTestRemoteDomain)
	}
	if !strings.EqualFold(host, "localhost") {
		address := net.ParseIP(host)
		if address == nil || !address.IsLoopback() {
			return "", errors.New("--engine local accepts only localhost, a loopback IP address, or https://<app>." + localTestRemoteDomain)
		}
	}
	return strings.TrimSuffix(parsed.String(), "/"), nil
}

// isGregaleAppHost reports whether host is exactly <slug>.gregale.dev.
func isGregaleAppHost(host string) bool {
	label, ok := strings.CutSuffix(strings.ToLower(host), "."+localTestRemoteDomain)
	return ok && label != "" && !strings.Contains(label, ".") && api.ValidAppSlug(label)
}

func validateLocalTestScenario(scenario testScenario) error {
	if err := validateTestScenarioExecution(scenario, "local"); err != nil {
		return err
	}
	if scenario.WaitFor.QueueIdle || len(scenario.WaitFor.Invocations) > 0 || len(scenario.WaitFor.Objects) > 0 || len(scenario.WaitFor.Deliveries) > 0 {
		return errors.New("--engine local cannot evaluate platform wait_for conditions; use real-vm for those checks")
	}
	return validateTestLocalAppSpec(scenario.Local)
}

func localTestConsumerEnv(scenario testScenario) ([]string, error) {
	env := make([]string, 0, len(scenario.Consumers)*2)
	keys := make(map[string]string, len(scenario.Consumers))
	for _, consumer := range scenario.Consumers {
		prefix := "GREGALE_TEST_CONSUMER_" + strings.ToUpper(strings.ReplaceAll(consumer.Name, "-", "_"))
		for _, suffix := range []string{"_KEY", "_ID"} {
			if value := os.Getenv(prefix + suffix); value != "" {
				env = append(env, prefix+suffix+"="+value)
				if suffix == "_KEY" {
					keys[consumer.Name] = value
				}
			}
		}
	}
	for _, step := range append(append([]testHTTPRequest{}, scenario.Requests...), scenario.Checks...) {
		if step.As != "" && keys[step.As] == "" {
			key := "GREGALE_TEST_CONSUMER_" + strings.ToUpper(strings.ReplaceAll(step.As, "-", "_")) + "_KEY"
			return nil, fmt.Errorf("local consumer %q needs %s in the environment", step.As, key)
		}
	}
	return env, nil
}

func runLocalTest(parent context.Context, name string, scenario testScenario, manifestDir, baseURL string, data testDataCase) (receipt testRunReceipt) {
	return runLocalTestWithLoad(parent, name, scenario, manifestDir, baseURL, data, nil)
}

func runLocalTestWithLoad(parent context.Context, name string, scenario testScenario, manifestDir, baseURL string, data testDataCase, load *testLoadConfig) (receipt testRunReceipt) {
	receipt = testRunReceipt{Behavior: newTestBehaviorEvidence(scenario.Behavior), Scenario: name, Profile: "local", Engine: "local", Case: data.Name, Status: "failed", StartedAt: time.Now().UTC()}
	warnLocalIgnoredPlatformSettings(name, scenario)
	parent = withTestGRPCScenario(parent, scenario.GRPC, manifestDir)
	if load != nil {
		receipt.Load = newTestLoadEvidence(load)
	}
	firstPhase := "setup"
	if scenario.Local != nil {
		firstPhase = "startup"
		receipt.LocalApp = &testLocalAppEvidence{Shutdown: "not_started"}
	}
	phases := newTestPhaseRecorder(firstPhase)
	defer func() {
		receipt.Phases = phases.finish(receipt.Status)
		receipt.FinishedAt = time.Now().UTC()
		receipt.DurationMS = receipt.FinishedAt.Sub(receipt.StartedAt).Milliseconds()
	}()
	var err error
	if scenario.Local == nil {
		baseURL, err = validateLocalTestURL(baseURL)
		if err != nil {
			receipt.Error = err.Error()
			return
		}
	}
	if err := validateLocalTestScenario(scenario); err != nil {
		receipt.Error = err.Error()
		return
	}
	consumerEnv, err := localTestConsumerEnv(scenario)
	if err != nil {
		receipt.Error = err.Error()
		return
	}
	random := make([]byte, 16)
	if _, err := rand.Read(random); err != nil {
		receipt.Error = fmt.Sprintf("create local run identity: %v", err)
		return
	}
	receipt.RunID = hex.EncodeToString(random)
	source := scenario.Source
	if source == "" {
		source = "."
	}
	sourceDir, err := resolveDeploySourceDir(manifestDir, source)
	if err != nil {
		receipt.Error = fmt.Sprintf("local source directory: %v", err)
		return
	}
	behavior, err := prepareTestBehavior(sourceDir, scenario, &receipt)
	if err != nil {
		receipt.Error = fmt.Sprintf("prepare behavior evidence: %v", err)
		return
	}
	defer behavior.finish(&receipt)
	timeout := 15 * time.Minute
	if scenario.Timeout != "" {
		timeout, _ = time.ParseDuration(scenario.Timeout)
	}
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()
	ctx, appCancel := context.WithCancelCause(ctx)
	defer appCancel(nil)
	caseValues := data.Values
	if caseValues == nil {
		caseValues = map[string]any{}
	}
	dataJSON, err := encodeTestDataCase(caseValues)
	if err != nil {
		receipt.Error = fmt.Sprintf("encode case data: %v", err)
		return
	}
	behavior.bindCaseData(dataJSON)
	var reservation net.Listener
	var host, port string
	if scenario.Local != nil {
		reservation, baseURL, host, port, err = reserveLocalAppEndpoint(baseURL)
		if err != nil {
			receipt.Error = err.Error()
			return
		}
		defer func() { _ = reservation.Close() }()
	}
	env := append(testCommandBaseEnv(), consumerEnv...)
	env = append(env,
		"GREGALE_TEST_URL="+baseURL,
		"GREGALE_TEST_RUN_ID="+receipt.RunID,
		"GREGALE_TEST_ENGINE=local",
		"GREGALE_TEST_PROFILE=local",
		"GREGALE_TEST_SCENARIO="+name,
		"GREGALE_TEST_CASE="+data.Name,
		"GREGALE_TEST_DATA_JSON="+string(dataJSON),
	)
	env = behavior.commandEnv(env)
	if load != nil {
		env = append(env,
			"GREGALE_TEST_LOAD=1",
			"GREGALE_TEST_LOAD_VUS="+strconv.Itoa(load.VUs),
			"GREGALE_TEST_LOAD_MODE="+receipt.Load.Mode,
			"GREGALE_TEST_LOAD_ITERATIONS="+strconv.Itoa(load.Iterations),
			"GREGALE_TEST_LOAD_DURATION="+load.Duration.String(),
			"GREGALE_TEST_LOAD_MAX_VUS="+strconv.Itoa(load.maxVUs()),
			"GREGALE_TEST_LOAD_PACING="+load.Pacing.String(),
			"GREGALE_TEST_LOAD_RATE="+strconv.Itoa(load.Rate),
		)
	}
	if scenario.Local != nil {
		env = localAppCommandEnv(env, host, port)
	}
	loadEvidencePath := ""
	defer func() {
		if loadEvidencePath != "" {
			if err := os.Remove(loadEvidencePath); err != nil && !os.IsNotExist(err) {
				receipt.addCleanupError("remove private load evidence file")
			}
		}
	}()
	var app *managedLocalApp
	defer func() {
		behavior.finish(&receipt)
		if app != nil {
			if err := app.failure(); err != nil {
				receipt.Error, receipt.Status = err.Error(), "failed"
			}
		}
		phases.advance("cleanup", receipt.Status)
		cleanupCtx, cleanupCancel := context.WithTimeout(context.WithoutCancel(ctx), 45*time.Second)
		defer cleanupCancel()
		for _, command := range scenario.Cleanup {
			if err := runTestCommand(cleanupCtx, sourceDir, env, command); err != nil {
				receipt.addCleanupError(fmt.Sprintf("local fixture cleanup: %v", err))
			}
		}
		if app != nil {
			phases.advance("shutdown", receipt.Status)
			if err := app.stop(scenario.Local.shutdownTimeout(), receipt.LocalApp); err != nil {
				receipt.addCleanupError(err.Error())
			}
			if err := app.failure(); err != nil {
				receipt.Error, receipt.Status = err.Error(), "failed"
			}
			if receipt.Status != "passed" {
				printLocalAppFailureLog(app)
			}
		}
	}()
	if scenario.Local != nil {
		app, err = startManagedLocalApp(ctx, appCancel, scenario.Local, sourceDir, env, baseURL, host, port, reservation)
		if err != nil {
			receipt.Error = err.Error()
			return
		}
		if err := app.waitReady(ctx, baseURL, scenario.Local, receipt.LocalApp); err != nil {
			receipt.Error = err.Error()
			return
		}
		phases.advance("setup", "passed")
	}
	for _, command := range scenario.Setup {
		if err := runTestCommand(ctx, sourceDir, env, command); err != nil {
			receipt.Error = fmt.Sprintf("local fixture setup: %v", err)
			return
		}
	}
	phases.advance("requests", "passed")
	if len(scenario.Trigger) > 0 {
		if err := runTestCommand(ctx, sourceDir, env, scenario.Trigger); err != nil {
			receipt.Error = fmt.Sprintf("local trigger command: %v", err)
			return
		}
	}
	if load != nil {
		phases.advance("load", "passed")
		steps := append(append([]testHTTPRequest{}, scenario.Requests...), scenario.Checks...)
		receipt.Load, err = runTestLoad(ctx, baseURL, receipt.RunID, consumerEnv, steps, data.Values, load)
		var evidenceErr error
		env, loadEvidencePath, evidenceErr = testLoadEvidenceCommandEnv(env, receipt.Load)
		err = errors.Join(err, evidenceErr)
		if err != nil {
			receipt.Error = err.Error()
			return
		}
		phases.advance("checks", "passed")
	} else {
		captures := make(map[string]string)
		requestEvidence, err := runTestHTTPRequestsWithData(ctx, baseURL, receipt.RunID, consumerEnv, scenario.Requests, captures, data.Values)
		receipt.Requests = append(receipt.Requests, requestEvidence...)
		if err != nil {
			receipt.Error = fmt.Sprintf("local request: %v", err)
			return
		}
		phases.advance("checks", "passed")
		requestEvidence, err = runTestHTTPRequestsWithData(ctx, baseURL, receipt.RunID, consumerEnv, scenario.Checks, captures, data.Values)
		receipt.Requests = append(receipt.Requests, requestEvidence...)
		if err != nil {
			receipt.Error = fmt.Sprintf("local check: %v", err)
			return
		}
	}
	if len(scenario.Command) > 0 {
		if err := runTestCommand(ctx, sourceDir, env, scenario.Command); err != nil {
			receipt.Error = fmt.Sprintf("local assertion command: %v", err)
			return
		}
	}
	receipt.Status = "passed"
	return
}

// Keep complete evidence available during assertions and cleanup without
// exceeding the OS environment-string bound. Small reports retain the original
// inline variable for existing commands; the file works for reports of any size.
func testLoadEvidenceCommandEnv(env []string, evidence *testLoadEvidence) ([]string, string, error) {
	body, err := json.Marshal(evidence)
	if err != nil {
		return env, "", fmt.Errorf("encode load evidence: %w", err)
	}
	file, err := os.CreateTemp("", "gregale-load-evidence-*.json")
	if err != nil {
		return env, "", fmt.Errorf("create private load evidence: %w", err)
	}
	_, writeErr := file.Write(body)
	err = errors.Join(writeErr, file.Close())
	if err != nil {
		return env, file.Name(), fmt.Errorf("write private load evidence: %w", err)
	}
	env = append(env, "GREGALE_TEST_LOAD_FILE="+file.Name())
	if len(body) <= testDataCaseJSONLimit {
		env = append(env, "GREGALE_TEST_LOAD_JSON="+string(body))
	}
	return env, file.Name(), nil
}
