from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.release_git_hub_production_smoke_attempt_status import (
    ReleaseGitHubProductionSmokeAttemptStatus,
    check_release_git_hub_production_smoke_attempt_status,
)

T = TypeVar("T", bound="ReleaseGitHubProductionSmokeAttempt")


@_attrs_define
class ReleaseGitHubProductionSmokeAttempt:
    """The outcome of a single GitHub workflow attempt against a production release."""

    status: ReleaseGitHubProductionSmokeAttemptStatus
    run_id: str
    run_attempt: int
    job_id: str
    job_url: str
    updated_at: datetime.datetime
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        status: str = self.status

        run_id = self.run_id

        run_attempt = self.run_attempt

        job_id = self.job_id

        job_url = self.job_url

        updated_at = self.updated_at.isoformat()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "status": status,
                "run_id": run_id,
                "run_attempt": run_attempt,
                "job_id": job_id,
                "job_url": job_url,
                "updated_at": updated_at,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        status = check_release_git_hub_production_smoke_attempt_status(d.pop("status"))

        run_id = d.pop("run_id")

        run_attempt = d.pop("run_attempt")

        job_id = d.pop("job_id")

        job_url = d.pop("job_url")

        updated_at = datetime.datetime.fromisoformat(d.pop("updated_at"))

        release_git_hub_production_smoke_attempt = cls(
            status=status,
            run_id=run_id,
            run_attempt=run_attempt,
            job_id=job_id,
            job_url=job_url,
            updated_at=updated_at,
        )

        release_git_hub_production_smoke_attempt.additional_properties = d
        return release_git_hub_production_smoke_attempt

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
