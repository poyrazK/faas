package main

// gregalectl waf-emergency library and add --from-library: the starter rules
// for widely exploited CVEs ship in this binary (edgewaf.EmergencyLibrary),
// so an operator adds a vetted rule by its id with the exact text the
// library tests and the false-positive corpus checked.

import (
	"errors"
	"fmt"
	"strings"
	"text/tabwriter"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/edgewaf"
)

// errWAFEmergencyLibraryBroken marks a library embedded in this binary that
// does not parse: a broken build, not an operator's mistake.
var errWAFEmergencyLibraryBroken = errors.New("embedded rule library")

// cmdWAFEmergencyLibrary lists the library, or prints one rule. It reads
// nothing from apid.
func cmdWAFEmergencyLibrary(args []string) int {
	fs := flagsFlagSet("waf-emergency library")
	id := fs.String("id", "", "print this rule's SecRule")
	if err := fs.Parse(args); err != nil || !wafEmergencyNoPositional(fs, "library") {
		return 2
	}
	set, err := edgewaf.EmergencyLibrary()
	if err != nil {
		_, _ = fmt.Fprintf(osStderr, "gregalectl waf-emergency library: %v\n", err)
		return 1
	}
	if want := strings.TrimSpace(*id); want != "" {
		return printWAFEmergencyLibraryRule(want)
	}
	if jsonEnabled() {
		return emitOperatorJSON(set)
	}
	tw := tabwriter.NewWriter(osStdout, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "ID\tREFERENCE\tTITLE")
	for _, r := range set.Rules {
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\n", r.ID, r.Reference, r.Title)
	}
	_ = tw.Flush()
	_, _ = fmt.Fprintln(osStdout, "add one in observe: gregalectl waf-emergency add --from-library <ID> --reason \"...\" --yes")
	return 0
}

func printWAFEmergencyLibraryRule(id string) int {
	r, found, err := edgewaf.EmergencyLibraryRule(id)
	switch {
	case err != nil:
		_, _ = fmt.Fprintf(osStderr, "gregalectl waf-emergency library: %v\n", err)
		return 1
	case !found:
		_, _ = fmt.Fprintf(osStderr, "gregalectl waf-emergency library: no library rule %q\n", id)
		return 2
	case jsonEnabled():
		return emitOperatorJSON(r)
	}
	_, _ = fmt.Fprintf(osStdout, "# %s %s: %s\n%s\n", r.ID, r.Reference, r.Title, r.Rule)
	return 0
}

// wafEmergencyAddRule is the rule add writes, without its mode: the library
// rule named by fromLibrary, or one built from the other flags.
func wafEmergencyAddRule(fromLibrary, id, title, reference, ruleFile string) (api.EdgeWAFEmergencyRule, error) {
	fromLibrary = strings.TrimSpace(fromLibrary)
	if fromLibrary == "" {
		rule, err := readWAFEmergencyRule(ruleFile)
		if err != nil {
			return api.EdgeWAFEmergencyRule{}, err
		}
		return api.EdgeWAFEmergencyRule{ID: strings.TrimSpace(id), Title: strings.TrimSpace(title),
			Reference: strings.TrimSpace(reference), Rule: rule}, nil
	}
	if strings.TrimSpace(title) != "" || strings.TrimSpace(reference) != "" || strings.TrimSpace(ruleFile) != "" {
		return api.EdgeWAFEmergencyRule{}, errors.New("--from-library takes the title, reference and rule from the library; drop --title, --reference and --rule-file")
	}
	if id = strings.TrimSpace(id); id != "" && id != fromLibrary {
		return api.EdgeWAFEmergencyRule{}, fmt.Errorf("--id %s does not match --from-library %s; drop --id", id, fromLibrary)
	}
	r, found, err := edgewaf.EmergencyLibraryRule(fromLibrary)
	if err != nil {
		return api.EdgeWAFEmergencyRule{}, fmt.Errorf("%w: %w", errWAFEmergencyLibraryBroken, err)
	}
	if !found {
		return api.EdgeWAFEmergencyRule{}, fmt.Errorf("no library rule %q; gregalectl waf-emergency library lists them", fromLibrary)
	}
	return r, nil
}
