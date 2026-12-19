package api

import "fmt"

// SandboxCommandLimits caps a command and its descendants together. A zero
// field leaves that dimension at the session's existing ceiling.
type SandboxCommandLimits struct {
	CPUMillicores int `json:"cpu_millicores,omitempty" jsonschema:"CPU quota in millicores (10 to 8000). 1000 is one CPU."`
	MemoryMB      int `json:"memory_mb,omitempty" jsonschema:"Memory ceiling in MiB (1 to 16384)."`
	PIDs          int `json:"pids,omitempty" jsonschema:"Maximum tasks including threads (1 to 65536)."`
}

// Validate checks the command's resource caps before launch. The guest's
// root user can change the cgroup hierarchy, so cannot opt into these caps.
func (l *SandboxCommandLimits) Validate(runAs string) *Problem {
	if l == nil {
		return nil
	}
	switch {
	case runAs == "root":
		return ErrValidation("command limits require run_as user")
	case *l == (SandboxCommandLimits{}):
		return ErrValidation("limits must set at least one of cpu_millicores, memory_mb or pids")
	case l.CPUMillicores != 0 && (l.CPUMillicores < 10 || l.CPUMillicores > SandboxEphemeralVCPUBound*1000):
		// Linux requires at least 1 ms of quota per 100 ms period.
		return ErrValidation(fmt.Sprintf("limits.cpu_millicores must be between 10 and %d", SandboxEphemeralVCPUBound*1000))
	case l.MemoryMB < 0 || l.MemoryMB > SandboxEphemeralRAMMBBound:
		return ErrValidation(fmt.Sprintf("limits.memory_mb must be between 1 and %d", SandboxEphemeralRAMMBBound))
	case l.PIDs < 0 || l.PIDs > 65536:
		return ErrValidation("limits.pids must be between 1 and 65536")
	}
	return nil
}
