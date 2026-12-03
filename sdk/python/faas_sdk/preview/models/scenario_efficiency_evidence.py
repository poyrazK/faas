from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.scenario_efficiency_evidence_status import (
    ScenarioEfficiencyEvidenceStatus,
    check_scenario_efficiency_evidence_status,
)
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.release_efficiency_measurements import ReleaseEfficiencyMeasurements


T = TypeVar("T", bound="ScenarioEfficiencyEvidence")


@_attrs_define
class ScenarioEfficiencyEvidence:
    """Settled compute and request measurements for one rehearsal window."""

    status: ScenarioEfficiencyEvidenceStatus
    requests: int
    successes: int
    metrics: ReleaseEfficiencyMeasurements | Unset = UNSET
    """Compute and request measurements for one window."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        status: str = self.status

        requests = self.requests

        successes = self.successes

        metrics: dict[str, Any] | Unset = UNSET
        if not isinstance(self.metrics, Unset):
            metrics = self.metrics.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "status": status,
                "requests": requests,
                "successes": successes,
            }
        )
        if metrics is not UNSET:
            field_dict["metrics"] = metrics

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.release_efficiency_measurements import ReleaseEfficiencyMeasurements

        d = dict(src_dict)
        status = check_scenario_efficiency_evidence_status(d.pop("status"))

        requests = d.pop("requests")

        successes = d.pop("successes")

        _metrics = d.pop("metrics", UNSET)
        metrics: ReleaseEfficiencyMeasurements | Unset
        if isinstance(_metrics, Unset):
            metrics = UNSET
        else:
            metrics = ReleaseEfficiencyMeasurements.from_dict(_metrics)

        scenario_efficiency_evidence = cls(
            status=status,
            requests=requests,
            successes=successes,
            metrics=metrics,
        )

        scenario_efficiency_evidence.additional_properties = d
        return scenario_efficiency_evidence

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
