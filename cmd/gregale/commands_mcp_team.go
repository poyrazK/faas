package main

// adr: 20261209184216 — consumer teams for sold MCP servers and APIs. A team
// member runs these verbs with their own consumer key from
// GREGALE_CONSUMER_KEY, never an argument; no Gregale login is involved.

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

const mcpTeamUsage = "usage: gregale mcp server team list|invite|remove|role|cap|transfer|usage --app SLUG [ARGS] [flags]"

type mcpTeamOptions struct {
	verb, slug, role string
	all              bool
	months           int
	args             []string
}

func cmdMCPTeam(args []string) int {
	if len(args) == 0 {
		return printErr("MCP team", errors.New(mcpTeamUsage))
	}
	o := mcpTeamOptions{verb: args[0]}
	fs := newFlagSet("mcp-team-"+o.verb, flag.ContinueOnError)
	fs.StringVar(&o.slug, "app", "", "app slug")
	fs.StringVar(&o.role, "role", "", "admin or member (invite; default member)")
	fs.BoolVar(&o.all, "all", false, "include removed members (list)")
	fs.IntVar(&o.months, "months", 1, "whole UTC months, the current one included (usage)")
	timeout := fs.Duration("timeout", 30*time.Second, "API deadline")
	if err := parseInterspersed(fs, args[1:]); err != nil {
		return 1
	}
	if o.slug == "" || *timeout <= 0 {
		return printErr("MCP team", errors.New(mcpTeamUsage))
	}
	o.args = fs.Args()
	key := strings.TrimSpace(os.Getenv(consumerKeyEnv))
	if !api.ValidConsumerKeyFormat(key) {
		return printErr("MCP team", fmt.Errorf("set %s to your consumer key for this API", consumerKeyEnv))
	}
	ctx, cancel := context.WithTimeout(context.Background(), *timeout)
	defer cancel()
	return mcpTeam(ctx, NewClient(apiBase(), key), o)
}

// mcpTeamArgs checks the verb's positional count.
func mcpTeamArgs(o mcpTeamOptions, n int, usage string) error {
	if len(o.args) != n {
		return fmt.Errorf("usage: gregale mcp server team %s --app SLUG %s", o.verb, usage)
	}
	return nil
}

func mcpTeam(ctx context.Context, c *Client, o mcpTeamOptions) int {
	switch o.verb {
	case "list":
		return mcpTeamList(ctx, c, o)
	case "invite":
		return mcpTeamInvite(ctx, c, o)
	case "remove":
		if err := mcpTeamArgs(o, 1, "MEMBER_ID"); err != nil {
			return printErr("MCP team", err)
		}
		out, err := c.RemoveConsumerTeamMember(ctx, o.slug, o.args[0])
		if err != nil {
			return printErr("Could not remove the member", err)
		}
		if jsonOutput {
			return jsonOut(writeJSON(out))
		}
		PrintOK(osStdout, "%s removed; %d of their keys revoked", mcpTeamWho(out.Member), out.KeysRevoked)
		return 0
	case "role", "cap":
		return mcpTeamUpdate(ctx, c, o)
	case "transfer":
		if err := mcpTeamArgs(o, 1, "MEMBER_ID"); err != nil {
			return printErr("MCP team", err)
		}
		if err := c.TransferConsumerTeam(ctx, o.slug, o.args[0]); err != nil {
			return printErr("Could not transfer ownership", err)
		}
		PrintOK(osStdout, "%s is now the owner; you are an admin", o.args[0])
		return 0
	case "usage":
		return mcpTeamUsageCmd(ctx, c, o)
	}
	return printErr("MCP team", errors.New(mcpTeamUsage))
}

func mcpTeamList(ctx context.Context, c *Client, o mcpTeamOptions) int {
	if err := mcpTeamArgs(o, 0, "[--all]"); err != nil {
		return printErr("MCP team", err)
	}
	out, err := c.ConsumerTeam(ctx, o.slug, o.all)
	if err != nil {
		return printErr("Could not read the team", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(out))
	}
	renderMCPTeam(osStdout, out)
	return 0
}

func mcpTeamInvite(ctx context.Context, c *Client, o mcpTeamOptions) int {
	if err := mcpTeamArgs(o, 1, "EMAIL [--role admin|member]"); err != nil {
		return printErr("MCP team", err)
	}
	if o.role != "" && !api.ValidConsumerTeamInviteRole(o.role) {
		return printErr("MCP team", errors.New("--role must be admin or member"))
	}
	out, err := c.InviteConsumerTeamMember(ctx, o.slug, api.InviteConsumerTeamMemberRequest{Email: o.args[0], Role: o.role})
	if err != nil {
		return printErr("Could not invite", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(out))
	}
	PrintOK(osStdout, "Invited %s as %s (member %s)", out.Member.Email, out.Member.Role, out.Member.ID)
	_, _ = fmt.Fprintf(osStdout, "Join link (valid 7 days, shown once):\n  %s\n", out.JoinURL)
	return 0
}

func mcpTeamUpdate(ctx context.Context, c *Client, o mcpTeamOptions) int {
	var req api.UpdateConsumerTeamMemberRequest
	if o.verb == "role" {
		if err := mcpTeamArgs(o, 2, "MEMBER_ID admin|member"); err != nil {
			return printErr("MCP team", err)
		}
		if !api.ValidConsumerTeamInviteRole(o.args[1]) {
			return printErr("MCP team", errors.New("the role must be admin or member; use transfer to change the owner"))
		}
		req.Role = &o.args[1]
	} else {
		if err := mcpTeamArgs(o, 2, "MEMBER_ID UNITS (0 for none)"); err != nil {
			return printErr("MCP team", err)
		}
		n, err := strconv.ParseInt(o.args[1], 10, 64)
		if err != nil || n < 0 {
			return printErr("MCP team", errors.New("the cap must be 0 (none) or a positive number of units per month"))
		}
		req.MonthlyUnitCap = &n
	}
	out, err := c.UpdateConsumerTeamMember(ctx, o.slug, o.args[0], req)
	if err != nil {
		return printErr("Could not change the member", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(out))
	}
	PrintOK(osStdout, "%s: %s, cap %s", mcpTeamWho(out), out.Role, mcpTeamCap(out.MonthlyUnitCap))
	return 0
}

func mcpTeamUsageCmd(ctx context.Context, c *Client, o mcpTeamOptions) int {
	if err := mcpTeamArgs(o, 0, "[--months N]"); err != nil {
		return printErr("MCP team", err)
	}
	if o.months < 1 || o.months > api.ConsumerTeamUsageMonthsMax {
		return printErr("MCP team", fmt.Errorf("--months must be 1 to %d", api.ConsumerTeamUsageMonthsMax))
	}
	out, err := c.ConsumerTeamUsage(ctx, o.slug, o.months)
	if err != nil {
		return printErr("Could not read the team's usage", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(out))
	}
	_, _ = fmt.Fprintf(osStdout, "%s to %s\n", out.From.Format(time.DateOnly), out.To.Format(time.DateOnly))
	tw := tabwriter.NewWriter(osStdout, 0, 2, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "MEMBER\tROLE\tREQUESTS\tERRORS\tUNITS")
	for _, m := range out.Members {
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%d\t%d\t%d\n", mcpTeamOr(m.Email, m.MemberID), m.Role, m.Requests, m.Errors, m.BillableUnits)
	}
	_ = tw.Flush()
	return 0
}

func renderMCPTeam(w io.Writer, t api.ConsumerTeamResponse) {
	_, _ = fmt.Fprintf(w, "%d of %d seats used; you are the %s\n", t.SeatsUsed, t.Seats, t.YourRole)
	tw := tabwriter.NewWriter(w, 0, 2, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "ID\tEMAIL\tROLE\tSTATUS\tMONTHLY CAP")
	for _, m := range t.Members {
		id := m.ID
		if m.ID == t.You {
			id += " (you)"
		}
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", id, mcpTeamOr(m.Email, "-"), m.Role, m.Status, mcpTeamCap(m.MonthlyUnitCap))
	}
	_ = tw.Flush()
	if t.PageURL != "" {
		_, _ = fmt.Fprintf(w, "Team page (valid 1 hour):\n  %s\n", t.PageURL)
	}
}

func mcpTeamWho(m api.ConsumerTeamMember) string { return mcpTeamOr(m.Email, m.ID) }

func mcpTeamOr(s, fallback string) string {
	if s == "" {
		return fallback
	}
	return s
}

func mcpTeamCap(n int64) string {
	if n == 0 {
		return "none"
	}
	return strconv.FormatInt(n, 10) + " units"
}
