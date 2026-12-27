package gregalemanifest

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/verifycontract"
)

// AgentTestConfig is one test case of an agent (ADR-20261223120000 §5).
type AgentTestConfig struct {
	Name string `yaml:"name"`
	// Inputs is the run's inputs, or the path of a JSON file that holds them.
	Inputs any `yaml:"inputs,omitempty"`
	// Checkout is the commit the run starts from, as owner/repo@commit.
	Checkout string `yaml:"checkout,omitempty"`
	// PullRequest is the number of the pull request the run is about, in the
	// checkout's repository.
	PullRequest int64                   `yaml:"pull_request,omitempty"`
	Expect      []AgentTestExpectConfig `yaml:"expect,omitempty"`
	AllowTools  []string                `yaml:"allow_tools,omitempty"`
	Advisory    bool                    `yaml:"advisory,omitempty"`

	// inputs is what Inputs holds once its file is read (ResolveAgents).
	inputs json.RawMessage
}

// AgentTestExpectConfig is one check on the run's result.json.
type AgentTestExpectConfig struct {
	Pointer  string `yaml:"pointer"`
	Equals   any    `yaml:"equals,omitempty"`
	Contains string `yaml:"contains,omitempty"`
	Exists   *bool  `yaml:"exists,omitempty"`
}

var (
	agentTestName = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)
	// The repository rule of a run's checkout (validCheckout), without the
	// names "." and "..". Logins of managed users hold an underscore.
	agentTestCheckout = regexp.MustCompile(`^([A-Za-z0-9._-]{1,100}/[A-Za-z0-9._-]{1,100})@([0-9a-f]{40})$`)
)

func (t *AgentTestConfig) inputsFile() (string, bool) {
	file, ok := t.Inputs.(string)
	return file, ok
}

func (a *AgentConfig) validateTests() error {
	if len(a.Tests) > api.AgentTestsPerAgent {
		return fmt.Errorf("tests: %d exceed the limit of %d per agent", len(a.Tests), api.AgentTestsPerAgent)
	}
	seen := map[string]bool{}
	for i := range a.Tests {
		t := &a.Tests[i]
		if !agentTestName.MatchString(t.Name) {
			return fmt.Errorf("tests[%d].name must be 1-63 characters of a-z, 0-9 and '-'", i)
		}
		if seen[t.Name] {
			return fmt.Errorf("tests: %q is declared twice", t.Name)
		}
		seen[t.Name] = true
		if err := t.validate(a); err != nil {
			return fmt.Errorf("tests.%s: %w", t.Name, err)
		}
	}
	return nil
}

func (t *AgentTestConfig) validate(a *AgentConfig) error {
	if file, ok := t.inputsFile(); ok {
		if err := validAgentFilePath(file); err != nil {
			return fmt.Errorf("inputs %w", err)
		}
	} else if err := t.setInputs(nil); err != nil {
		return err
	}
	if _, err := t.checkout(); err != nil {
		return err
	}
	if t.PullRequest < 0 {
		return errors.New("pull_request must be the number of a pull request")
	}
	if t.PullRequest > 0 && t.Checkout == "" {
		return errors.New("pull_request needs checkout, the commit of the pull request to test with")
	}
	for _, tool := range t.AllowTools {
		if !a.usable(tool) {
			return fmt.Errorf("allow_tools: %q is not a tool the agent may use", tool)
		}
	}
	if len(t.Expect) > api.AgentTestExpectMax {
		return fmt.Errorf("expect: %d checks exceed the limit of %d", len(t.Expect), api.AgentTestExpectMax)
	}
	_, err := t.expectations()
	return err
}

// setInputs keeps the inputs as a JSON object: the given file's content, or
// the value in the manifest.
func (t *AgentTestConfig) setInputs(file []byte) error {
	raw := file
	if raw == nil {
		if t.Inputs == nil {
			return nil
		}
		var err error
		if raw, err = json.Marshal(t.Inputs); err != nil {
			return errors.New("inputs must be a JSON object, or the path of a file that holds one")
		}
	}
	if len(raw) > api.AgentRunInputsMaxBytes {
		return fmt.Errorf("inputs exceed %d bytes", api.AgentRunInputsMaxBytes)
	}
	var object map[string]json.RawMessage
	if err := json.Unmarshal(raw, &object); err != nil || object == nil {
		return errors.New("inputs must be a JSON object, or the path of a file that holds one")
	}
	var compact bytes.Buffer
	if err := json.Compact(&compact, raw); err != nil {
		return fmt.Errorf("inputs: %w", err)
	}
	t.inputs = compact.Bytes()
	return nil
}

func (t *AgentTestConfig) checkout() (*api.AgentCheckout, error) {
	if t.Checkout == "" {
		return nil, nil
	}
	m := agentTestCheckout.FindStringSubmatch(t.Checkout)
	if m == nil {
		return nil, fmt.Errorf("checkout %q must be owner/repo@ and the full 40-character commit SHA", t.Checkout)
	}
	if owner, name, _ := strings.Cut(m[1], "/"); owner == "." || owner == ".." || name == "." || name == ".." {
		return nil, fmt.Errorf("checkout %q does not name a GitHub repository", t.Checkout)
	}
	return &api.AgentCheckout{Repository: m[1], Commit: m[2]}, nil
}

func (t *AgentTestConfig) expectations() ([]api.AgentTestExpect, error) {
	return agentExpectations("expect", t.Expect)
}

// agentExpectations turns the checks of field into the API's.
func agentExpectations(field string, checks []AgentTestExpectConfig) ([]api.AgentTestExpect, error) {
	var out []api.AgentTestExpect
	for i, e := range checks {
		if _, err := verifycontract.ParsePointer(e.Pointer); err != nil {
			return nil, fmt.Errorf("%s[%d].pointer: %w", field, i, err)
		}
		set := 0
		for _, given := range []bool{e.Equals != nil, e.Contains != "", e.Exists != nil} {
			if given {
				set++
			}
		}
		if set != 1 {
			return nil, fmt.Errorf("%s[%d]: set exactly one of equals, contains and exists", field, i)
		}
		check := api.AgentTestExpect{Pointer: e.Pointer, Contains: e.Contains, Exists: e.Exists}
		if e.Equals != nil {
			raw, err := json.Marshal(e.Equals)
			if err != nil {
				return nil, fmt.Errorf("%s[%d].equals: %w", field, i, err)
			}
			check.Equals = raw
		}
		out = append(out, check)
	}
	return out, nil
}

// AgentTests are the cases as an agent version stores them. The section must
// have passed validation and have its files loaded.
func (a *AgentConfig) AgentTests() ([]api.AgentTest, error) {
	var out []api.AgentTest
	for i := range a.Tests {
		t := &a.Tests[i]
		expect, err := t.expectations()
		if err != nil {
			return nil, fmt.Errorf("tests.%s: %w", t.Name, err)
		}
		checkout, err := t.checkout()
		if err != nil {
			return nil, fmt.Errorf("tests.%s: %w", t.Name, err)
		}
		out = append(out, api.AgentTest{Name: t.Name, Inputs: t.inputs, Checkout: checkout, PullRequest: t.PullRequest, Expect: expect,
			AllowTools: slices.Sorted(slices.Values(t.AllowTools)), Advisory: t.Advisory})
	}
	return out, nil
}

func (a *AgentConfig) resolveTests(read func(file string, limit int) ([]byte, error)) error {
	for i := range a.Tests {
		t := &a.Tests[i]
		file, ok := t.inputsFile()
		if !ok {
			continue
		}
		b, err := read(file, api.AgentRunInputsMaxBytes)
		if err != nil {
			return fmt.Errorf("tests.%s: inputs %s: %w", t.Name, file, err)
		}
		if b == nil || strings.TrimSpace(string(b)) == "" {
			return fmt.Errorf("tests.%s: inputs %s is not a file with content in the deployed source", t.Name, file)
		}
		if err := t.setInputs(b); err != nil {
			return fmt.Errorf("tests.%s: %s: %w", t.Name, file, err)
		}
	}
	return nil
}
