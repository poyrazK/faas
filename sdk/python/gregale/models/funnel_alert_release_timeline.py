from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

if TYPE_CHECKING:
    from ..models.project_release_activation import ProjectReleaseActivation


T = TypeVar("T", bound="FunnelAlertReleaseTimeline")


@_attrs_define
class FunnelAlertReleaseTimeline:
    """The most recent release activations and rollbacks captured for the comparison window, in chronological order."""

    from_: datetime.datetime
    """Start of the previous entry period (inclusive)."""
    until: datetime.datetime
    """End of the latest conversion window (exclusive)."""
    activations: list[ProjectReleaseActivation]
    truncated: bool
    """More release changes were recorded within the window."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        from_ = self.from_.isoformat()

        until = self.until.isoformat()

        activations = []
        for activations_item_data in self.activations:
            activations_item = activations_item_data.to_dict()
            activations.append(activations_item)

        truncated = self.truncated

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "from": from_,
                "until": until,
                "activations": activations,
                "truncated": truncated,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.project_release_activation import ProjectReleaseActivation

        d = dict(src_dict)
        from_ = datetime.datetime.fromisoformat(d.pop("from"))

        until = datetime.datetime.fromisoformat(d.pop("until"))

        activations = []
        _activations = d.pop("activations")
        for activations_item_data in _activations:
            activations_item = ProjectReleaseActivation.from_dict(activations_item_data)

            activations.append(activations_item)

        truncated = d.pop("truncated")

        funnel_alert_release_timeline = cls(
            from_=from_,
            until=until,
            activations=activations,
            truncated=truncated,
        )

        funnel_alert_release_timeline.additional_properties = d
        return funnel_alert_release_timeline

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
