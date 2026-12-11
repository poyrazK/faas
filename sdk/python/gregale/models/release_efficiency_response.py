from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.release_efficiency_response_status import (
    ReleaseEfficiencyResponseStatus,
    check_release_efficiency_response_status,
)
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.release_efficiency_window import ReleaseEfficiencyWindow


T = TypeVar("T", bound="ReleaseEfficiencyResponse")


@_attrs_define
class ReleaseEfficiencyResponse:
    """Compute and request efficiency before and after a release."""

    status: ReleaseEfficiencyResponseStatus
    deployment_id: UUID
    minimum_successes: int
    baseline: ReleaseEfficiencyWindow | Unset = UNSET
    """One production window compared around a release."""
    current: ReleaseEfficiencyWindow | Unset = UNSET
    """One production window compared around a release."""
    compute_change_percent: float | Unset = UNSET
    """Relative change in metered compute per 1,000 successful HTTP origin requests."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        status: str = self.status

        deployment_id = str(self.deployment_id)

        minimum_successes = self.minimum_successes

        baseline: dict[str, Any] | Unset = UNSET
        if not isinstance(self.baseline, Unset):
            baseline = self.baseline.to_dict()

        current: dict[str, Any] | Unset = UNSET
        if not isinstance(self.current, Unset):
            current = self.current.to_dict()

        compute_change_percent = self.compute_change_percent

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "status": status,
                "deployment_id": deployment_id,
                "minimum_successes": minimum_successes,
            }
        )
        if baseline is not UNSET:
            field_dict["baseline"] = baseline
        if current is not UNSET:
            field_dict["current"] = current
        if compute_change_percent is not UNSET:
            field_dict["compute_change_percent"] = compute_change_percent

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.release_efficiency_window import ReleaseEfficiencyWindow

        d = dict(src_dict)
        status = check_release_efficiency_response_status(d.pop("status"))

        deployment_id = UUID(d.pop("deployment_id"))

        minimum_successes = d.pop("minimum_successes")

        _baseline = d.pop("baseline", UNSET)
        baseline: ReleaseEfficiencyWindow | Unset
        if isinstance(_baseline, Unset):
            baseline = UNSET
        else:
            baseline = ReleaseEfficiencyWindow.from_dict(_baseline)

        _current = d.pop("current", UNSET)
        current: ReleaseEfficiencyWindow | Unset
        if isinstance(_current, Unset):
            current = UNSET
        else:
            current = ReleaseEfficiencyWindow.from_dict(_current)

        compute_change_percent = d.pop("compute_change_percent", UNSET)

        release_efficiency_response = cls(
            status=status,
            deployment_id=deployment_id,
            minimum_successes=minimum_successes,
            baseline=baseline,
            current=current,
            compute_change_percent=compute_change_percent,
        )

        release_efficiency_response.additional_properties = d
        return release_efficiency_response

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
