from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.regression_incident_kind import RegressionIncidentKind, check_regression_incident_kind
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.regression_incident_repair import RegressionIncidentRepair
    from ..models.regression_incident_sample import RegressionIncidentSample


T = TypeVar("T", bound="RegressionIncident")


@_attrs_define
class RegressionIncident:
    """The deployment comparison recorded when the 5xx regression was detected."""

    app_id: UUID
    deployment_id: UUID
    baseline_deployment_id: UUID
    route: str
    """The exact route label tracked by the detector."""
    kind: RegressionIncidentKind
    window_start: datetime.datetime
    window_end: datetime.datetime
    request_count: int
    baseline_request_count: int
    error_count: int
    baseline_error_count: int
    error_rate_pct: float
    baseline_error_rate_pct: float
    sample: RegressionIncidentSample | Unset = UNSET
    """One specific failed request captured at detection. The reference remains when the row expires."""
    repair: RegressionIncidentRepair | Unset = UNSET
    """The reviewed draft registered for a production regression incident."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        app_id = str(self.app_id)

        deployment_id = str(self.deployment_id)

        baseline_deployment_id = str(self.baseline_deployment_id)

        route = self.route

        kind: str = self.kind

        window_start = self.window_start.isoformat()

        window_end = self.window_end.isoformat()

        request_count = self.request_count

        baseline_request_count = self.baseline_request_count

        error_count = self.error_count

        baseline_error_count = self.baseline_error_count

        error_rate_pct = self.error_rate_pct

        baseline_error_rate_pct = self.baseline_error_rate_pct

        sample: dict[str, Any] | Unset = UNSET
        if not isinstance(self.sample, Unset):
            sample = self.sample.to_dict()

        repair: dict[str, Any] | Unset = UNSET
        if not isinstance(self.repair, Unset):
            repair = self.repair.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "app_id": app_id,
                "deployment_id": deployment_id,
                "baseline_deployment_id": baseline_deployment_id,
                "route": route,
                "kind": kind,
                "window_start": window_start,
                "window_end": window_end,
                "request_count": request_count,
                "baseline_request_count": baseline_request_count,
                "error_count": error_count,
                "baseline_error_count": baseline_error_count,
                "error_rate_pct": error_rate_pct,
                "baseline_error_rate_pct": baseline_error_rate_pct,
            }
        )
        if sample is not UNSET:
            field_dict["sample"] = sample
        if repair is not UNSET:
            field_dict["repair"] = repair

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.regression_incident_repair import RegressionIncidentRepair
        from ..models.regression_incident_sample import RegressionIncidentSample

        d = dict(src_dict)
        app_id = UUID(d.pop("app_id"))

        deployment_id = UUID(d.pop("deployment_id"))

        baseline_deployment_id = UUID(d.pop("baseline_deployment_id"))

        route = d.pop("route")

        kind = check_regression_incident_kind(d.pop("kind"))

        window_start = datetime.datetime.fromisoformat(d.pop("window_start"))

        window_end = datetime.datetime.fromisoformat(d.pop("window_end"))

        request_count = d.pop("request_count")

        baseline_request_count = d.pop("baseline_request_count")

        error_count = d.pop("error_count")

        baseline_error_count = d.pop("baseline_error_count")

        error_rate_pct = d.pop("error_rate_pct")

        baseline_error_rate_pct = d.pop("baseline_error_rate_pct")

        _sample = d.pop("sample", UNSET)
        sample: RegressionIncidentSample | Unset
        if isinstance(_sample, Unset):
            sample = UNSET
        else:
            sample = RegressionIncidentSample.from_dict(_sample)

        _repair = d.pop("repair", UNSET)
        repair: RegressionIncidentRepair | Unset
        if isinstance(_repair, Unset):
            repair = UNSET
        else:
            repair = RegressionIncidentRepair.from_dict(_repair)

        regression_incident = cls(
            app_id=app_id,
            deployment_id=deployment_id,
            baseline_deployment_id=baseline_deployment_id,
            route=route,
            kind=kind,
            window_start=window_start,
            window_end=window_end,
            request_count=request_count,
            baseline_request_count=baseline_request_count,
            error_count=error_count,
            baseline_error_count=baseline_error_count,
            error_rate_pct=error_rate_pct,
            baseline_error_rate_pct=baseline_error_rate_pct,
            sample=sample,
            repair=repair,
        )

        regression_incident.additional_properties = d
        return regression_incident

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
