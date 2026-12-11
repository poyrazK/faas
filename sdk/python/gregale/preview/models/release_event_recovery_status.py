from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.event_recovery_job import EventRecoveryJob
    from ..models.release_event_recovery_job import ReleaseEventRecoveryJob


T = TypeVar("T", bound="ReleaseEventRecoveryStatus")


@_attrs_define
class ReleaseEventRecoveryStatus:
    """Newest retained event recovery jobs for the release, including approved routing incident backfills."""

    jobs: list[ReleaseEventRecoveryJob]
    truncated: bool | Unset = UNSET
    """More retained jobs exist for this deployment."""
    execution_jobs: list[EventRecoveryJob] | Unset = UNSET
    executions_truncated: bool | Unset = UNSET
    """More retained execution recovery jobs exist for this deployment."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        jobs = []
        for jobs_item_data in self.jobs:
            jobs_item = jobs_item_data.to_dict()
            jobs.append(jobs_item)

        truncated = self.truncated

        execution_jobs: list[dict[str, Any]] | Unset = UNSET
        if not isinstance(self.execution_jobs, Unset):
            execution_jobs = []
            for execution_jobs_item_data in self.execution_jobs:
                execution_jobs_item = execution_jobs_item_data.to_dict()
                execution_jobs.append(execution_jobs_item)

        executions_truncated = self.executions_truncated

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "jobs": jobs,
            }
        )
        if truncated is not UNSET:
            field_dict["truncated"] = truncated
        if execution_jobs is not UNSET:
            field_dict["execution_jobs"] = execution_jobs
        if executions_truncated is not UNSET:
            field_dict["executions_truncated"] = executions_truncated

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.event_recovery_job import EventRecoveryJob
        from ..models.release_event_recovery_job import ReleaseEventRecoveryJob

        d = dict(src_dict)
        jobs = []
        _jobs = d.pop("jobs")
        for jobs_item_data in _jobs:
            jobs_item = ReleaseEventRecoveryJob.from_dict(jobs_item_data)

            jobs.append(jobs_item)

        truncated = d.pop("truncated", UNSET)

        _execution_jobs = d.pop("execution_jobs", UNSET)
        execution_jobs: list[EventRecoveryJob] | Unset = UNSET
        if _execution_jobs is not UNSET:
            execution_jobs = []
            for execution_jobs_item_data in _execution_jobs:
                execution_jobs_item = EventRecoveryJob.from_dict(execution_jobs_item_data)

                execution_jobs.append(execution_jobs_item)

        executions_truncated = d.pop("executions_truncated", UNSET)

        release_event_recovery_status = cls(
            jobs=jobs,
            truncated=truncated,
            execution_jobs=execution_jobs,
            executions_truncated=executions_truncated,
        )

        release_event_recovery_status.additional_properties = d
        return release_event_recovery_status

    @property
    def additional_keys(self) -> list[str]:
        return list(self.additional_properties.keys())

    def __getitem__(self, key: str) -> Any:
        return self.additional_properties[key]

    def __setitem__(self, key: str, value: Any) -> None:
        self.additional_properties[key] = value

    def __delitem__(self, key: str) -> None:
        del self.additional_properties[key]

    def __contains__(self, key: str) -> bool:
        return key in self.additional_properties
