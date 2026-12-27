package main

import (
	"errors"
	"fmt"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
)

// sandboxPrivateFlags reads --private-app APP[@ENV], --connector
// NAME:SERVICE[,SERVICE], --private-group and --private-name
// (ADR-20261223130000 §1, ADR-20261226073706 §1). It returns nil when none is set.
func sandboxPrivateFlags(apps, connectors []string, group, name string, count int) (*api.SandboxPrivate, error) {
	if (group == "") != (name == "") {
		return nil, errors.New("--private-group and --private-name go together")
	}
	if name != "" && count > 1 {
		return nil, errors.New("--private-name names one session; create each session of a group on its own, without --count")
	}
	in := &api.SandboxPrivate{Group: group, Name: name}
	for _, v := range apps {
		app, environment, _ := strings.Cut(v, "@")
		in.Apps = append(in.Apps, api.SandboxPrivateApp{App: app, Environment: environment})
	}
	for _, v := range connectors {
		name, services, ok := strings.Cut(v, ":")
		if !ok || services == "" {
			return nil, fmt.Errorf("--connector %q is not NAME:SERVICE[,SERVICE]", v)
		}
		in.Connectors = append(in.Connectors, api.SandboxPrivateConnector{Connector: name, Services: strings.Split(services, ",")})
	}
	if _, problem := api.NormalizeSandboxPrivate(in); problem != nil {
		return nil, errors.New(problem.Detail)
	}
	if len(in.Apps) == 0 && len(in.Connectors) == 0 && group == "" {
		return nil, nil
	}
	return in, nil
}

// printSandboxPrivate shows the names a session can call and its own.
func printSandboxPrivate(p *api.SandboxPrivate) {
	if p == nil {
		return
	}
	for _, a := range p.Apps {
		_, _ = fmt.Fprintf(osStdout, "  calls http://%s  (%s in %s; the app must allow sandboxes there)\n", a.Host, a.App, a.Environment)
	}
	for _, c := range p.Connectors {
		for _, host := range c.Hosts {
			_, _ = fmt.Fprintf(osStdout, "  connects to %s  (through the connector %s)\n", host, c.Connector)
		}
	}
	if p.Group != "" {
		_, _ = fmt.Fprintf(osStdout, "  reached at %s.%s.internal by the group %s\n", p.Name, api.SandboxPrivateGroupLabel, p.Group)
	}
}

// sandboxCallersFlag reads --sandbox-callers: environments separated by
// commas, or none.
func sandboxCallersFlag(v string) (*[]string, error) {
	out := []string{}
	if v != "none" {
		for _, name := range strings.Split(v, ",") {
			if name = strings.TrimSpace(name); name != "" {
				out = append(out, name)
			}
		}
		if len(out) == 0 {
			return nil, errors.New("name the environments, such as production,staging, or none")
		}
	}
	if _, problem := api.NormalizeSandboxCallerEnvironments(out); problem != nil {
		return nil, errors.New(problem.Detail)
	}
	return &out, nil
}
