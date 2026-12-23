from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.sandbox_job_revision_summary_definition import SandboxJobRevisionSummaryDefinition


T = TypeVar("T", bound="SandboxJobRevisionSummary")


@_attrs_define
class SandboxJobRevisionSummary:
    """Retained execution counts and measurements for a single sandbox job revision."""

    definition: SandboxJobRevisionSummaryDefinition
    ram_mb: int
    timeout_seconds: int
    docker: bool
    jobs: int
    cancelled: int
    successes: int
    retried_jobs: int
    timed_jobs: int
    compute_jobs: int
    success_rate: float | Unset = UNSET
    retry_rate: float | Unset = UNSET
    median_command_ms: float | Unset = UNSET
    mean_compute_mb_seconds: float | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        definition = self.definition.to_dict()

        ram_mb = self.ram_mb

        timeout_seconds = self.timeout_seconds

        docker = self.docker

        jobs = self.jobs

        cancelled = self.cancelled

        successes = self.successes

        retried_jobs = self.retried_jobs

        timed_jobs = self.timed_jobs

        compute_jobs = self.compute_jobs

        success_rate = self.success_rate

        retry_rate = self.retry_rate

        median_command_ms = self.median_command_ms

        mean_compute_mb_seconds = self.mean_compute_mb_seconds

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "definition": definition,
                "ram_mb": ram_mb,
                "timeout_seconds": timeout_seconds,
                "docker": docker,
                "jobs": jobs,
                "cancelled": cancelled,
                "successes": successes,
                "retried_jobs": retried_jobs,
                "timed_jobs": timed_jobs,
                "compute_jobs": compute_jobs,
            }
        )
        if success_rate is not UNSET:
            field_dict["success_rate"] = success_rate
        if retry_rate is not UNSET:
            field_dict["retry_rate"] = retry_rate
        if median_command_ms is not UNSET:
            field_dict["median_command_ms"] = median_command_ms
        if mean_compute_mb_seconds is not UNSET:
            field_dict["mean_compute_mb_seconds"] = mean_compute_mb_seconds

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.sandbox_job_revision_summary_definition import SandboxJobRevisionSummaryDefinition

        d = dict(src_dict)
        definition = SandboxJobRevisionSummaryDefinition.from_dict(d.pop("definition"))

        ram_mb = d.pop("ram_mb")

        timeout_seconds = d.pop("timeout_seconds")

        docker = d.pop("docker")

        jobs = d.pop("jobs")

        cancelled = d.pop("cancelled")

        successes = d.pop("successes")

        retried_jobs = d.pop("retried_jobs")

        timed_jobs = d.pop("timed_jobs")

        compute_jobs = d.pop("compute_jobs")

        success_rate = d.pop("success_rate", UNSET)

        retry_rate = d.pop("retry_rate", UNSET)

        median_command_ms = d.pop("median_command_ms", UNSET)

        mean_compute_mb_seconds = d.pop("mean_compute_mb_seconds", UNSET)

        sandbox_job_revision_summary = cls(
            definition=definition,
            ram_mb=ram_mb,
            timeout_seconds=timeout_seconds,
            docker=docker,
            jobs=jobs,
            cancelled=cancelled,
            successes=successes,
            retried_jobs=retried_jobs,
            timed_jobs=timed_jobs,
            compute_jobs=compute_jobs,
            success_rate=success_rate,
            retry_rate=retry_rate,
            median_command_ms=median_command_ms,
            mean_compute_mb_seconds=mean_compute_mb_seconds,
        )

        sandbox_job_revision_summary.additional_properties = d
        return sandbox_job_revision_summary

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
