package state

import "fmt"

// DeploymentVolumeError refuses a deployment whose named volume has no
// version to read (ADR-20261228093500 §2). The database raises it as the
// deployment is created, or as a replaced one is served again.
type DeploymentVolumeError struct {
	Volume string
	// Gone: a rollback's version was deleted since.
	Gone bool
}

func (e *DeploymentVolumeError) Error() string {
	if e.Gone {
		return fmt.Sprintf("state: the version of volume %s the deployment read is gone", e.Volume)
	}
	return fmt.Sprintf("state: volume %s has no stored version", e.Volume)
}

// JobVolumeError refuses a job run for a named volume its job attaches
// (ADR-20261228093500 §4). The database raises it as the run is created.
type JobVolumeError struct {
	Volume string
	// OneTask: the job writes the volume and the run has several tasks.
	// Otherwise the volume has no stored version to read.
	OneTask bool
}

func (e *JobVolumeError) Error() string {
	if e.OneTask {
		return fmt.Sprintf("state: a job run that writes volume %s has one task", e.Volume)
	}
	return fmt.Sprintf("state: volume %s has no stored version", e.Volume)
}
