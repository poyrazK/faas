package apidserver

import (
	"net/http"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/executionprofiles"
	"github.com/onebox-faas/faas/pkg/state"
)

// runExtensionsCapability owns the routes for stored files, contracts, run
// controls, tasks and pipelines in the capability catalog.
const runExtensionsCapability = "run-extensions"

func (s *server) getExecutionCapabilities(w http.ResponseWriter, r *http.Request, acct state.Account) {
	planLimits, _ := acct.Plan.ExecutionLimits()
	planEntitled := s.executionsEntitled(acct.Plan)
	extensions := planEntitled && acct.Plan.ExecutionExtensionsAllowed()
	// The answer offers an extension only when this account can reach its
	// routes: the capability gate answers 404 on them otherwise.
	extended := extensions && s.executionAPIEnabled && s.executionV2Enabled &&
		(s.capGate == nil || s.capGate.Enabled(runExtensionsCapability, flagSubject(r, acct)))
	response := api.ExecutionCapabilitiesResponse{
		Plan:                string(acct.Plan),
		AdmissionAvailable:  planEntitled && s.executionAPIEnabled,
		PlanEntitled:        planEntitled,
		ControlPlaneEnabled: s.executionAPIEnabled,
		Runtimes: []api.ExecutionRuntime{
			api.ExecutionRuntimeNode22,
			api.ExecutionRuntimeNode24,
			api.ExecutionRuntimePython312,
			api.ExecutionRuntimePython313,
		},
		Profiles: []api.ExecutionProfileCapability{
			{Profile: api.ExecutionProfileStandard, Runtimes: []api.ExecutionRuntime{
				api.ExecutionRuntimeNode22,
				api.ExecutionRuntimeNode24,
				api.ExecutionRuntimePython312,
				api.ExecutionRuntimePython313,
			}},
		},
		NetworkModes: []api.ExecutionNetworkMode{api.ExecutionNetworkNone},
	}
	if extensions && s.executionNetworkAllowlistEnabled {
		response.NetworkModes = append(response.NetworkModes, api.ExecutionNetworkAllowlist)
	}
	if s.executionPythonDataEnabled {
		response.Profiles = append(response.Profiles, api.ExecutionProfileCapability{
			Profile: api.ExecutionProfilePythonDataV1, Runtimes: []api.ExecutionRuntime{api.ExecutionRuntimePython313},
			Packages: executionprofiles.Packages(api.ExecutionProfilePythonDataV1),
		})
	}
	response.RunControls = &api.RunControlCapabilities{ConfigurationAvailable: extended, MaxCustomers: api.RunCustomersByPlan[acct.Plan.PlanIndex()], MaxBindings: api.RunBindingsByPlan[acct.Plan.PlanIndex()], HistoryPageSize: api.RunHistoryPageMax}
	response.TaskPipelines = extended && s.executionTasksEnabled && s.executionPipelinesEnabled
	response.ExtendedAdmissions = extended
	response.ArtifactDeliveries = response.ExtendedAdmissions && s.object.ObjectStorageEnabled()
	if response.ExtendedAdmissions {
		limits := acct.Plan.ExecutionFileLimits()
		response.FileLimits = &limits
		response.MaxContractSchemaBytes = api.ExecutionContractSchemaMaxBytes
	}
	response.CustomEnvironments = response.ExtendedAdmissions && s.executionEnvironmentsEnabled && len(s.executionEnvironmentBases) > 0
	if response.CustomEnvironments {
		for _, runtime := range response.Runtimes {
			if s.executionEnvironmentBases[runtime] != "" {
				response.EnvironmentRuntimes = append(response.EnvironmentRuntimes, runtime)
			}
		}
		limits := acct.Plan.ExecutionEnvironmentLimits()
		response.EnvironmentLimits = &limits
	}
	if planEntitled {
		for _, class := range []api.ExecutionClass{api.ExecutionClassStandard, api.ExecutionClassExtended} {
			limits := planLimits.ForClass(class)
			if !limits.Allowed {
				continue
			}
			available := response.AdmissionAvailable
			if class == api.ExecutionClassExtended {
				available = extended && s.executionExtendedEnabled
			}
			response.ExecutionClasses = append(response.ExecutionClasses, api.ExecutionClassCapability{Class: class, DefaultTimeoutMS: limits.DefaultTimeoutMS, MaxTimeoutMS: limits.MaxTimeoutMS, MaxConcurrent: limits.MaxConcurrent, AdmissionAvailable: available})
		}
	}
	if !planEntitled {
		response.UnavailableReasons = append(response.UnavailableReasons, "plan_not_entitled")
	}
	if !s.executionAPIEnabled {
		response.UnavailableReasons = append(response.UnavailableReasons, "control_plane_disabled")
	}
	if planEntitled {
		response.Limits = &api.ExecutionCapabilityLimits{
			MaxConcurrentRuns:      planLimits.MaxConcurrent,
			MaxSourceBytes:         planLimits.MaxSourceBytes,
			MaxInputBytes:          planLimits.MaxInputBytes,
			DefaultOutputBytes:     planLimits.DefaultOutputBytes,
			MaxOutputBytes:         planLimits.MaxOutputBytes,
			DefaultTimeoutMS:       planLimits.DefaultTimeoutMS,
			MaxTimeoutMS:           planLimits.MaxTimeoutMS,
			DefaultMemoryMB:        planLimits.DefaultMemoryMB,
			MaxMemoryMB:            planLimits.MaxMemoryMB,
			DefaultCPUMillicores:   planLimits.DefaultCPUMillicores,
			MaxCPUMillicores:       planLimits.MaxCPUMillicores,
			DefaultEphemeralDiskMB: planLimits.DefaultEphemeralDiskMB,
			MaxEphemeralDiskMB:     planLimits.MaxEphemeralDiskMB,
			PIDsMax:                planLimits.PIDsMax,
			MaxBundleFiles:         api.ExecutionBundleMaxFiles,
			MaxArtifactInputs:      api.ExecutionArtifactInputMaxFiles,
			MaxOutputFiles:         api.ExecutionArtifactMaxFiles,
			MaxArtifactPathBytes:   api.ExecutionArtifactMaxPathBytes,
		}
	}
	writeJSON(w, http.StatusOK, response)
}
