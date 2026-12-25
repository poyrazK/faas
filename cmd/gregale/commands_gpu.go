// adr: 20261224103256
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"math"
	"os"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
)

const gpuUsage = "usage: gregale gpu list\n" +
	"       gregale gpu create NAME --image IMAGE@sha256:DIGEST --gpu CLASS --region REGION --cap USD [--port N] [--health-path PATH] [--max-workers N] [--idle-timeout S] [--request-timeout S] [--env-file PATH] [--registry-user USER --registry-password-file PATH]\n" +
	"       gregale gpu get NAME\n" +
	"       gregale gpu update NAME [create flags except --gpu and --region]\n" +
	"       gregale gpu delete NAME [--yes]\n" +
	"       gregale gpu token list|create|revoke ENDPOINT [TOKEN_NAME]"

var gpuUpdateFlags = []cliFlag{
	{Name: "image", Value: "IMAGE", Short: "container image pinned by sha256 digest"},
	{Name: "cap", Value: "USD", Short: "monthly spend cap in US dollars; workers stop before it is passed"},
	{Name: "port", Value: "N", Short: "port the container serves HTTP on (default 8080)"},
	{Name: "health-path", Value: "PATH", Short: "path that answers 200 once the model is loaded (default /healthz)"},
	{Name: "max-workers", Value: "N", Short: "most GPUs that may run at once (default 1)"},
	{Name: "idle-timeout", Value: "SECONDS", Short: "idle time before a GPU is released (default 60)"},
	{Name: "request-timeout", Value: "SECONDS", Short: "longest request, including a cold start (default 600)"},
	{Name: "env-file", Value: "PATH", Short: "KEY=VALUE lines, stored sealed; on update it replaces every stored value and registry login"},
	{Name: "registry-user", Value: "USER", Short: "user name for a private image's registry"},
	{Name: "registry-password-file", Value: "PATH", Short: "file with the registry password"},
}

var gpuCreateFlags = append([]cliFlag{
	{Name: "gpu", Value: "CLASS", Short: "GPU memory class: gpu-16gb, gpu-24gb, gpu-48gb or gpu-80gb"},
	{Name: "region", Value: "REGION", Short: "region the GPUs run in"},
}, gpuUpdateFlags...)

// gpuCLIEnabled keeps the command out of released help until GPU endpoints open.
func gpuCLIEnabled() bool { return os.Getenv("FAAS_GPU_ENDPOINTS_PREVIEW") == "1" }

func cmdGPU(args []string) int {
	if !gpuCLIEnabled() {
		return unknownCommand("gpu")
	}
	if len(args) == 0 {
		args = []string{"list"}
	}
	switch args[0] {
	case "list":
		return cmdGPUList(args[1:])
	case "create":
		return cmdGPUCreate(args[1:])
	case "get":
		return cmdGPUGet(args[1:])
	case "update":
		return cmdGPUUpdate(args[1:])
	case "delete":
		return cmdGPUDelete(args[1:])
	case "token":
		return cmdGPUToken(args[1:])
	}
	return unknownSubcommandChoices(os.Stderr, "gpu", nestedCliCommand("gpu"), args[0])
}

func gpuUsageErr() int {
	PrintUsage(os.Stderr, gpuUsage, "gpu-endpoints")
	return 1
}

// gpuArgs parses args and logs in; want is the number of positionals.
func gpuArgs(name string, args []string, want int, register func(*flag.FlagSet)) (*flag.FlagSet, *api.Client, int) {
	fs := newFlagSet("gpu "+name, flag.ContinueOnError)
	if register != nil {
		register(fs)
	}
	if err := parseInterspersed(fs, args); err != nil || fs.NArg() != want {
		return nil, nil, gpuUsageErr()
	}
	client, err := authedClient()
	if err != nil {
		return nil, nil, printErr("Not logged in", err)
	}
	return fs, client, 0
}

func gpuByName(ctx context.Context, client *api.Client, name string) (api.GPUEndpoint, error) {
	listed, err := client.ListGPUEndpoints(ctx)
	if err != nil {
		return api.GPUEndpoint{}, err
	}
	for _, endpoint := range listed.Endpoints {
		if endpoint.Name == name || endpoint.ID == name {
			return endpoint, nil
		}
	}
	return api.GPUEndpoint{}, fmt.Errorf("no GPU endpoint named %q", name)
}

func cmdGPUList(args []string) int {
	_, client, code := gpuArgs("list", args, 0, nil)
	if client == nil {
		return code
	}
	listed, err := client.ListGPUEndpoints(context.Background())
	if err != nil {
		return printErr("Could not list GPU endpoints", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(listed))
	}
	_, _ = fmt.Fprintf(osStdout, "GPU endpoints (%d of %d)\n", len(listed.Endpoints), listed.Limit)
	for _, endpoint := range listed.Endpoints {
		_, _ = fmt.Fprintf(osStdout, "  %s  %s  %s  %s of %s this month\n", endpoint.Name, endpoint.GPUClass, gpuState(endpoint), usd(endpoint.SpentThisMonthMillicents), usd(endpoint.MonthlySpendCapMillicents))
	}
	return 0
}

func cmdGPUGet(args []string) int {
	fs, client, code := gpuArgs("get", args, 1, nil)
	if client == nil {
		return code
	}
	endpoint, err := gpuByName(context.Background(), client, fs.Arg(0))
	if err != nil {
		return printErr("Could not read the GPU endpoint", err)
	}
	return printGPU(endpoint)
}

// gpuSpecFlags are the flags shared by create and update.
type gpuSpecFlags struct {
	spec                        api.GPUEndpointSpec
	cap                         float64
	envFile, user, passwordFile string
}

func (g *gpuSpecFlags) register(fs *flag.FlagSet) {
	fs.StringVar(&g.spec.Image, "image", g.spec.Image, "container image pinned by sha256 digest")
	fs.Float64Var(&g.cap, "cap", 0, "monthly spend cap in US dollars")
	fs.IntVar(&g.spec.Port, "port", 8080, "port the container serves HTTP on")
	fs.StringVar(&g.spec.HealthPath, "health-path", "/healthz", "path that answers 200 once the model is loaded")
	fs.IntVar(&g.spec.MaxWorkers, "max-workers", 1, "most GPUs that may run at once")
	fs.IntVar(&g.spec.IdleTimeoutSeconds, "idle-timeout", 60, "idle seconds before a GPU is released")
	fs.IntVar(&g.spec.RequestTimeoutSeconds, "request-timeout", 300, "longest request in seconds, including a cold start")
	fs.StringVar(&g.envFile, "env-file", "", "KEY=VALUE lines, stored sealed")
	fs.StringVar(&g.user, "registry-user", "", "user name for a private image's registry")
	fs.StringVar(&g.passwordFile, "registry-password-file", "", "file with the registry password")
}

func (g *gpuSpecFlags) secrets() (*api.GPUEndpointSecrets, error) {
	if (g.user == "") != (g.passwordFile == "") {
		return nil, errors.New("--registry-user and --registry-password-file go together")
	}
	if g.envFile == "" && g.user == "" {
		return nil, nil
	}
	secrets := &api.GPUEndpointSecrets{}
	if g.envFile != "" {
		raw, err := os.ReadFile(g.envFile) //nolint:forbidigo // a path the user typed
		if err != nil {
			return nil, err
		}
		if secrets.Env, err = parseGPUEnv(string(raw)); err != nil {
			return nil, err
		}
	}
	if g.user != "" {
		raw, err := os.ReadFile(g.passwordFile) //nolint:forbidigo // a path the user typed
		if err != nil {
			return nil, err
		}
		secrets.Registry = &api.GPUEndpointRegistryAuth{Username: g.user, Password: strings.TrimRight(string(raw), "\r\n")}
	}
	return secrets, nil
}

func parseGPUEnv(raw string) (map[string]string, error) {
	values := map[string]string{}
	for number, line := range strings.Split(raw, "\n") {
		line = strings.TrimSuffix(line, "\r")
		if trimmed := strings.TrimSpace(line); trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		if !ok || key == "" {
			// The line may hold a secret, so only its number is shown.
			return nil, fmt.Errorf("line %d of the env file is not KEY=VALUE", number+1)
		}
		values[strings.TrimSpace(key)] = value
	}
	return values, nil
}

func capMillicents(dollars float64) (int64, error) {
	if !(dollars > 0) || dollars > 1_000_000 {
		return 0, errors.New("--cap must be above 0 US dollars")
	}
	return int64(math.Round(dollars * 100_000)), nil
}

func cmdGPUCreate(args []string) int {
	var flags gpuSpecFlags
	fs, client, code := gpuArgs("create", args, 1, func(fs *flag.FlagSet) {
		flags.register(fs)
		fs.StringVar(&flags.spec.GPUClass, "gpu", "", "GPU memory class")
		fs.StringVar(&flags.spec.Region, "region", "", "region the GPUs run in")
	})
	if client == nil {
		return code
	}
	var err error
	if flags.spec.MonthlySpendCapMillicents, err = capMillicents(flags.cap); err != nil {
		return printErr("Could not create the GPU endpoint", err)
	}
	secrets, err := flags.secrets()
	if err != nil {
		return printErr("Could not read the endpoint's secrets", err)
	}
	endpoint, err := client.CreateGPUEndpoint(context.Background(), api.CreateGPUEndpointRequest{Name: fs.Arg(0), GPUEndpointSpec: flags.spec, Secrets: secrets})
	if err != nil {
		return printErr("Could not create the GPU endpoint", err)
	}
	return printGPU(endpoint)
}

func cmdGPUUpdate(args []string) int {
	var flags gpuSpecFlags
	fs, client, code := gpuArgs("update", args, 1, flags.register)
	if client == nil {
		return code
	}
	ctx := context.Background()
	current, err := gpuByName(ctx, client, fs.Arg(0))
	if err != nil {
		return printErr("Could not read the GPU endpoint", err)
	}
	spec := current.GPUEndpointSpec
	fs.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "image":
			spec.Image = flags.spec.Image
		case "port":
			spec.Port = flags.spec.Port
		case "health-path":
			spec.HealthPath = flags.spec.HealthPath
		case "max-workers":
			spec.MaxWorkers = flags.spec.MaxWorkers
		case "idle-timeout":
			spec.IdleTimeoutSeconds = flags.spec.IdleTimeoutSeconds
		case "request-timeout":
			spec.RequestTimeoutSeconds = flags.spec.RequestTimeoutSeconds
		case "cap":
			spec.MonthlySpendCapMillicents, err = capMillicents(flags.cap)
		}
	})
	if err != nil {
		return printErr("Could not update the GPU endpoint", err)
	}
	secrets, err := flags.secrets()
	if err != nil {
		return printErr("Could not read the endpoint's secrets", err)
	}
	endpoint, err := client.UpdateGPUEndpoint(ctx, current.ID, api.UpdateGPUEndpointRequest{Generation: current.Generation, GPUEndpointSpec: spec, Secrets: secrets})
	if err != nil {
		return printErr("Could not update the GPU endpoint", err)
	}
	return printGPU(endpoint)
}

func cmdGPUDelete(args []string) int {
	var yes *bool
	fs, client, code := gpuArgs("delete", args, 1, func(fs *flag.FlagSet) { yes = fs.Bool("yes", false, "do not ask for confirmation") })
	if client == nil {
		return code
	}
	if !*yes {
		return printErr("Not deleted", fmt.Errorf("deleting %s stops its GPUs and revokes its tokens; pass --yes to confirm", fs.Arg(0)))
	}
	ctx := context.Background()
	endpoint, err := gpuByName(ctx, client, fs.Arg(0))
	if err != nil {
		return printErr("Could not read the GPU endpoint", err)
	}
	if endpoint, err = client.DeleteGPUEndpoint(ctx, endpoint.ID); err != nil {
		return printErr("Could not delete the GPU endpoint", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(endpoint))
	}
	_, _ = fmt.Fprintf(osStdout, "Deleting %s. It leaves the list once its last usage is recorded.\n", endpoint.Name)
	return 0
}

func cmdGPUToken(args []string) int {
	verbs := map[string]int{"list": 1, "create": 2, "revoke": 2}
	if len(args) == 0 || verbs[args[0]] == 0 {
		return gpuUsageErr()
	}
	fs, client, code := gpuArgs("token "+args[0], args[1:], verbs[args[0]], nil)
	if client == nil {
		return code
	}
	ctx := context.Background()
	endpoint, err := gpuByName(ctx, client, fs.Arg(0))
	if err != nil {
		return printErr("Could not read the GPU endpoint", err)
	}
	switch args[0] {
	case "create":
		return gpuTokenCreate(ctx, client, endpoint, fs.Arg(1))
	case "revoke":
		if err := client.RevokeGPUEndpointToken(ctx, endpoint.ID, fs.Arg(1)); err != nil {
			return printErr("Could not revoke the token", err)
		}
		_, _ = fmt.Fprintf(osStdout, "Revoked %s. It stops working within a few seconds.\n", fs.Arg(1))
		return 0
	}
	tokens, err := client.ListGPUEndpointTokens(ctx, endpoint.ID)
	if err != nil {
		return printErr("Could not list tokens", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(tokens))
	}
	for _, token := range tokens.Tokens {
		_, _ = fmt.Fprintf(osStdout, "%s  created %s\n", token.Name, token.CreatedAt)
	}
	return 0
}

func gpuTokenCreate(ctx context.Context, client *api.Client, endpoint api.GPUEndpoint, name string) int {
	token, err := client.CreateGPUEndpointToken(ctx, endpoint.ID, name)
	if err != nil {
		return printErr("Could not create the token", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(token))
	}
	_, _ = fmt.Fprintf(osStdout, "%s\nThis is shown once. Send it as a bearer token to %s/\n", token.Token, endpoint.URL)
	return 0
}

func printGPU(endpoint api.GPUEndpoint) int {
	if jsonOutput {
		return jsonOut(writeJSON(endpoint))
	}
	_, _ = fmt.Fprintf(osStdout, "%s  %s\n  URL      %s/\n  GPU      %s in %s, up to %d worker(s), %s per GPU-hour\n  Image    %s\n  Spend    %s of %s this month\n",
		endpoint.Name, gpuState(endpoint), endpoint.URL, endpoint.GPUClass, endpoint.Region, endpoint.MaxWorkers, usd(endpoint.PriceMillicentsPerGPUHour),
		endpoint.Image, usd(endpoint.SpentThisMonthMillicents), usd(endpoint.MonthlySpendCapMillicents))
	if len(endpoint.SecretNames) > 0 {
		_, _ = fmt.Fprintf(osStdout, "  Env      %s\n", strings.Join(endpoint.SecretNames, ", "))
	}
	return 0
}

func gpuState(endpoint api.GPUEndpoint) string {
	switch endpoint.Suspended {
	case "spend_cap":
		return "stopped: monthly spend cap reached"
	case "usage_stale":
		return "stopped: waiting for usage from the GPU provider"
	case "account":
		return "stopped: the account is suspended"
	}
	if endpoint.LastErrorCode != "" {
		return endpoint.State + " (" + endpoint.LastErrorCode + ")"
	}
	return endpoint.State
}

func usd(millicents int64) string { return fmt.Sprintf("$%.2f", float64(millicents)/100_000) }
