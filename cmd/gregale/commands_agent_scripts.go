// adr: 20270101112736
package main

// `gregale agent script`: Python scripts that repeat an agent's task without
// its model. `gregale agent run start --script` follows one.

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"text/tabwriter"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

const (
	agentScriptUsage       = "usage: gregale agent script <set|list|get|delete> <agent> [args]"
	agentScriptSetUsage    = "usage: gregale agent script set <agent> <name> --file FILE [--json]"
	agentScriptListUsage   = "usage: gregale agent script list <agent> [--json]"
	agentScriptGetUsage    = "usage: gregale agent script get <agent> <name> [--json]"
	agentScriptDeleteUsage = "usage: gregale agent script delete <agent> <name>"
)

func cmdAgentScript(args []string) int {
	if len(args) > 0 {
		switch args[0] {
		case "set":
			return cmdAgentScriptSet(args[1:])
		case subList:
			return cmdAgentScriptList(args[1:])
		case "get":
			return cmdAgentScriptGet(args[1:])
		case "delete":
			return cmdAgentScriptDelete(args[1:])
		}
	}
	PrintUsage(os.Stderr, agentScriptUsage, "agents")
	return 1
}

// agentScriptArgs reads the arguments a script command takes; nil when they
// are not all there.
func agentScriptArgs(fs *flag.FlagSet, args []string, n int) []string {
	if err := parseInterspersed(fs, args); err != nil || fs.NArg() != n {
		return nil
	}
	for _, arg := range fs.Args() {
		if arg == "" {
			return nil
		}
	}
	return fs.Args()
}

func cmdAgentScriptSet(args []string) int {
	fs := newFlagSet("agents script set", flag.ContinueOnError)
	file := fs.String("file", "", "the Python script")
	names := agentScriptArgs(fs, args, 2)
	if names == nil || *file == "" {
		PrintUsage(os.Stderr, agentScriptSetUsage, "agents")
		return 1
	}
	source, err := readAgentScript(*file)
	if err != nil {
		return printErr("Could not read the script", err)
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	script, err := client.PutAgentScript(context.Background(), names[0], names[1], api.PutAgentScriptRequest{Source: source})
	if err != nil {
		return printErr("Could not save the script", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(script))
	}
	PrintOK(osStdout, "Script %s saved, revision %d. Run it: gregale agent run start %s --script %s", terminalSafe(script.Name), script.Revision,
		terminalSafe(names[0]), terminalSafe(script.Name))
	return 0
}

// readAgentScript reads no more than a script may hold, so a wrong path, like
// a log or a device, is refused at once.
func readAgentScript(path string) (string, error) {
	f, err := openCustomerFile(path)
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	source, err := io.ReadAll(io.LimitReader(f, api.AgentScriptMaxBytes+1))
	if err != nil {
		return "", err
	}
	if len(source) > api.AgentScriptMaxBytes {
		return "", fmt.Errorf("%s is larger than %d KiB", path, api.AgentScriptMaxBytes>>10)
	}
	return string(source), nil
}

func cmdAgentScriptList(args []string) int {
	names := agentScriptArgs(newFlagSet("agents script list", flag.ContinueOnError), args, 1)
	if names == nil {
		PrintUsage(os.Stderr, agentScriptListUsage, "agents")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	scripts, err := client.ListAgentScripts(context.Background(), names[0])
	if err != nil {
		return printErr("Could not list the agent's scripts", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(scripts))
	}
	if len(scripts.Items) == 0 {
		_, _ = fmt.Fprintf(osStdout, "No scripts. Save one: gregale agent script set %s NAME --file FILE\n", terminalSafe(names[0]))
		return 0
	}
	tw := tabwriter.NewWriter(osStdout, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "NAME\tREVISION\tUPDATED")
	for _, s := range scripts.Items {
		_, _ = fmt.Fprintf(tw, "%s\t%d\t%s\n", terminalSafe(s.Name), s.Revision, s.UpdatedAt.UTC().Format(time.RFC3339))
	}
	_ = tw.Flush()
	return 0
}

func cmdAgentScriptGet(args []string) int {
	names := agentScriptArgs(newFlagSet("agents script get", flag.ContinueOnError), args, 2)
	if names == nil {
		PrintUsage(os.Stderr, agentScriptGetUsage, "agents")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	script, err := client.GetAgentScript(context.Background(), names[0], names[1])
	if err != nil {
		return printErr("Could not read the script", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(script))
	}
	_, _ = io.WriteString(osStdout, script.Source)
	return 0
}

func cmdAgentScriptDelete(args []string) int {
	names := agentScriptArgs(newFlagSet("agents script delete", flag.ContinueOnError), args, 2)
	if names == nil {
		PrintUsage(os.Stderr, agentScriptDeleteUsage, "agents")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	if err := client.DeleteAgentScript(context.Background(), names[0], names[1]); err != nil {
		return printErr("Could not delete the script", err)
	}
	PrintOK(osStdout, "Script %s deleted. Runs that started with it go on.", terminalSafe(names[1]))
	return 0
}

// agentRunScriptText is a run's script on one line.
func agentRunScriptText(s *api.AgentRunScript) string {
	text := fmt.Sprintf("%s (revision %d), %s", s.Name, s.Revision, s.State)
	if s.StoppedAtStep != "" {
		text += " at step " + s.StoppedAtStep
	}
	return text
}
