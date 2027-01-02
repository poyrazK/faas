package main

// `gregale sandbox package policy` reads, replaces and clears the account's
// rules for the npm and PyPI packages its sandbox sessions install
// (ADR-20270101150000), and the flags that give one session stricter ones.

import (
	"context"
	"flag"
	"fmt"
	"os"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
)

const (
	sandboxPackagePolicyUsage      = "usage: gregale sandbox package policy <get|set|clear>"
	sandboxPackagePolicyGetUsage   = "usage: gregale sandbox package policy get"
	sandboxPackagePolicySetUsage   = "usage: gregale sandbox package policy set [--malware off|report|block] [--min-package-age DAYS] [--age-exempt-package PACKAGE]... [--deny-package PACKAGE]..."
	sandboxPackagePolicyClearUsage = "usage: gregale sandbox package policy clear"
)

// sandboxPackageFlags are the package rule flags of a command.
type sandboxPackageFlags struct {
	malware      *string
	minAge       *int
	exempt, deny multiFlag
}

func addSandboxPackageFlags(fs *flag.FlagSet) *sandboxPackageFlags {
	f := &sandboxPackageFlags{
		malware: fs.String("malware", "", "packages on the public malware list: off, report or block"),
		minAge:  fs.Int("min-package-age", 0, "refuse package versions published less than this many days ago (3 is a good start)"),
	}
	fs.Var(&f.exempt, "age-exempt-package", "skip the age rule for a package: npm:NAME[@VERSION] or pypi:NAME[@VERSION] (repeatable)")
	fs.Var(&f.deny, "deny-package", "refuse a package: npm:NAME[@VERSION] or pypi:NAME[@VERSION] (repeatable)")
	return f
}

// rules are the flags' rules, nil when none was given.
func (f *sandboxPackageFlags) rules() *api.SandboxPackages {
	if *f.malware == "" && *f.minAge == 0 && len(f.exempt)+len(f.deny) == 0 {
		return nil
	}
	return &api.SandboxPackages{Malware: *f.malware, MinAgeDays: *f.minAge, AgeExempt: f.exempt, Deny: f.deny}
}

func cmdSandboxPackagePolicy(args []string) int {
	if len(args) == 0 {
		PrintUsage(os.Stderr, sandboxPackagePolicyUsage, "sandbox-package-policy")
		return 1
	}
	switch args[0] {
	case subGet:
		if len(args) != 1 {
			PrintUsage(os.Stderr, sandboxPackagePolicyGetUsage, "sandbox-package-policy")
			return 1
		}
		return sandboxPackagePolicyRun(nil)
	case "set":
		fs := newFlagSet("sandbox package policy set", flag.ContinueOnError)
		rules := addSandboxPackageFlags(fs)
		if err := fs.Parse(args[1:]); err != nil {
			return 1
		}
		if rejectUnexpectedFlagArgs(fs) || fs.NArg() != 0 {
			PrintUsage(os.Stderr, sandboxPackagePolicySetUsage, "sandbox-package-policy")
			return 1
		}
		put := rules.rules()
		if put == nil {
			printCommandValidation(os.Stderr, "give --malware, --min-package-age or --deny-package; `gregale sandbox package policy clear` removes the policy\n")
			return 1
		}
		return sandboxPackagePolicyRun(put)
	case "clear":
		if len(args) != 1 {
			PrintUsage(os.Stderr, sandboxPackagePolicyClearUsage, "sandbox-package-policy")
			return 1
		}
		return sandboxPackagePolicyRun(&api.SandboxPackages{})
	}
	PrintUsage(os.Stderr, sandboxPackagePolicyUsage, "sandbox-package-policy")
	return 1
}

// sandboxPackagePolicyRun reads the policy, or replaces it with put.
func sandboxPackagePolicyRun(put *api.SandboxPackages) int {
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	var out api.SandboxPackagePolicy
	if put == nil {
		out, err = client.SandboxPackagePolicy(context.Background())
	} else {
		out, err = client.PutSandboxPackagePolicy(context.Background(), *put)
	}
	if err != nil {
		if put == nil {
			return printErr("Could not read the sandbox package policy", err)
		}
		return printErr("Could not change the sandbox package policy", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(out))
	}
	if put != nil {
		PrintOK(osStdout, "Sandbox package policy saved; sessions started from now on take it")
	}
	printSandboxPackages(out.Effective)
	return 0
}

// printSandboxPackages writes the rules in force.
func printSandboxPackages(p api.SandboxPackages) {
	malware := map[string]string{api.SandboxPackageMalwareBlock: "known malware is blocked",
		api.SandboxPackageMalwareReport: "known malware is recorded, not blocked"}[p.Malware]
	if malware == "" {
		malware = "known malware is not checked"
	}
	_, _ = fmt.Fprintf(osStdout, "  malware  %s\n", malware)
	if p.MinAgeDays > 0 {
		_, _ = fmt.Fprintf(osStdout, "  age      versions published less than %d day%s ago are refused\n", p.MinAgeDays, pluralOne(p.MinAgeDays))
		if len(p.AgeExempt) > 0 {
			_, _ = fmt.Fprintf(osStdout, "           except %s\n", strings.Join(p.AgeExempt, ", "))
		}
	}
	if len(p.Deny) > 0 {
		_, _ = fmt.Fprintf(osStdout, "  deny     %s\n", strings.Join(p.Deny, ", "))
	}
}
