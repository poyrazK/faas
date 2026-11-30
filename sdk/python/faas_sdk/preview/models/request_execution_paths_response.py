from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar, cast
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.request_execution_cohort import RequestExecutionCohort


T = TypeVar("T", bound="RequestExecutionPathsResponse")


@_attrs_define
class RequestExecutionPathsResponse:
    """How an app's requests were served (warm, restored or booted) in a window."""

    from_: datetime.datetime
    until: datetime.datetime
    window_clamped: bool
    budget_ms: int
    truncated: bool
    cohorts: list[RequestExecutionCohort]
    matched_minutes: list[datetime.datetime] | Unset = UNSET
    """Echoes the explicit minute subset when supplied."""
    deployment_id: UUID | Unset = UNSET
    """Echoes the deployment filter when supplied."""
    telemetry_complete: bool | Unset = UNSET
    telemetry_gaps: list[str] | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        from_ = self.from_.isoformat()

        until = self.until.isoformat()

        window_clamped = self.window_clamped

        budget_ms = self.budget_ms

        truncated = self.truncated

        cohorts = []
        for cohorts_item_data in self.cohorts:
            cohorts_item = cohorts_item_data.to_dict()
            cohorts.append(cohorts_item)

        matched_minutes: list[str] | Unset = UNSET
        if not isinstance(self.matched_minutes, Unset):
            matched_minutes = []
            for matched_minutes_item_data in self.matched_minutes:
                matched_minutes_item = matched_minutes_item_data.isoformat()
                matched_minutes.append(matched_minutes_item)

        deployment_id: str | Unset = UNSET
        if not isinstance(self.deployment_id, Unset):
            deployment_id = str(self.deployment_id)

        telemetry_complete = self.telemetry_complete

        telemetry_gaps: list[str] | Unset = UNSET
        if not isinstance(self.telemetry_gaps, Unset):
            telemetry_gaps = self.telemetry_gaps

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "from": from_,
                "until": until,
                "window_clamped": window_clamped,
                "budget_ms": budget_ms,
                "truncated": truncated,
                "cohorts": cohorts,
            }
        )
        if matched_minutes is not UNSET:
            field_dict["matched_minutes"] = matched_minutes
        if deployment_id is not UNSET:
            field_dict["deployment_id"] = deployment_id
        if telemetry_complete is not UNSET:
            field_dict["telemetry_complete"] = telemetry_complete
        if telemetry_gaps is not UNSET:
            field_dict["telemetry_gaps"] = telemetry_gaps

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.request_execution_cohort import RequestExecutionCohort

        d = dict(src_dict)
        from_ = datetime.datetime.fromisoformat(d.pop("from"))

        until = datetime.datetime.fromisoformat(d.pop("until"))

        window_clamped = d.pop("window_clamped")

        budget_ms = d.pop("budget_ms")

        truncated = d.pop("truncated")

        cohorts = []
        _cohorts = d.pop("cohorts")
        for cohorts_item_data in _cohorts:
            cohorts_item = RequestExecutionCohort.from_dict(cohorts_item_data)

            cohorts.append(cohorts_item)

        _matched_minutes = d.pop("matched_minutes", UNSET)
        matched_minutes: list[datetime.datetime] | Unset = UNSET
        if _matched_minutes is not UNSET:
            matched_minutes = []
            for matched_minutes_item_data in _matched_minutes:
                matched_minutes_item = datetime.datetime.fromisoformat(matched_minutes_item_data)

                matched_minutes.append(matched_minutes_item)

        _deployment_id = d.pop("deployment_id", UNSET)
        deployment_id: UUID | Unset
        if isinstance(_deployment_id, Unset):
            deployment_id = UNSET
        else:
            deployment_id = UUID(_deployment_id)

        telemetry_complete = d.pop("telemetry_complete", UNSET)

        telemetry_gaps = cast(list[str], d.pop("telemetry_gaps", UNSET))

        request_execution_paths_response = cls(
            from_=from_,
            until=until,
            window_clamped=window_clamped,
            budget_ms=budget_ms,
            truncated=truncated,
            cohorts=cohorts,
            matched_minutes=matched_minutes,
            deployment_id=deployment_id,
            telemetry_complete=telemetry_complete,
            telemetry_gaps=telemetry_gaps,
        )

        request_execution_paths_response.additional_properties = d
        return request_execution_paths_response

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
