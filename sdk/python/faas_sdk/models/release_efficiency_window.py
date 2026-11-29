from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.release_efficiency_measurements import ReleaseEfficiencyMeasurements


T = TypeVar("T", bound="ReleaseEfficiencyWindow")


@_attrs_define
class ReleaseEfficiencyWindow:
    """One production window compared around a release."""

    from_: datetime.datetime
    until: datetime.datetime
    requests: int
    successful_requests: int
    """Responses with HTTP status 2xx."""
    deployment_id: UUID | Unset = UNSET
    measurements: ReleaseEfficiencyMeasurements | Unset = UNSET
    """Compute and request measurements for one window."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        from_ = self.from_.isoformat()

        until = self.until.isoformat()

        requests = self.requests

        successful_requests = self.successful_requests

        deployment_id: str | Unset = UNSET
        if not isinstance(self.deployment_id, Unset):
            deployment_id = str(self.deployment_id)

        measurements: dict[str, Any] | Unset = UNSET
        if not isinstance(self.measurements, Unset):
            measurements = self.measurements.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "from": from_,
                "until": until,
                "requests": requests,
                "successful_requests": successful_requests,
            }
        )
        if deployment_id is not UNSET:
            field_dict["deployment_id"] = deployment_id
        if measurements is not UNSET:
            field_dict["measurements"] = measurements

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.release_efficiency_measurements import ReleaseEfficiencyMeasurements

        d = dict(src_dict)
        from_ = datetime.datetime.fromisoformat(d.pop("from"))

        until = datetime.datetime.fromisoformat(d.pop("until"))

        requests = d.pop("requests")

        successful_requests = d.pop("successful_requests")

        _deployment_id = d.pop("deployment_id", UNSET)
        deployment_id: UUID | Unset
        if isinstance(_deployment_id, Unset):
            deployment_id = UNSET
        else:
            deployment_id = UUID(_deployment_id)

        _measurements = d.pop("measurements", UNSET)
        measurements: ReleaseEfficiencyMeasurements | Unset
        if isinstance(_measurements, Unset):
            measurements = UNSET
        else:
            measurements = ReleaseEfficiencyMeasurements.from_dict(_measurements)

        release_efficiency_window = cls(
            from_=from_,
            until=until,
            requests=requests,
            successful_requests=successful_requests,
            deployment_id=deployment_id,
            measurements=measurements,
        )

        release_efficiency_window.additional_properties = d
        return release_efficiency_window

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
