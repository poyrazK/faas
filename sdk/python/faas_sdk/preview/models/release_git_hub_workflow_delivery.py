from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.release_git_hub_production_smoke import ReleaseGitHubProductionSmoke


T = TypeVar("T", bound="ReleaseGitHubWorkflowDelivery")


@_attrs_define
class ReleaseGitHubWorkflowDelivery:
    """The saved delivery status for a release verification workflow."""

    status: str
    event_id: str
    delivered_at: datetime.datetime | Unset = UNSET
    smoke: ReleaseGitHubProductionSmoke | Unset = UNSET
    """GitHub Actions smoke-check evidence for the promoted release."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        status = self.status

        event_id = self.event_id

        delivered_at: str | Unset = UNSET
        if not isinstance(self.delivered_at, Unset):
            delivered_at = self.delivered_at.isoformat()

        smoke: dict[str, Any] | Unset = UNSET
        if not isinstance(self.smoke, Unset):
            smoke = self.smoke.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "status": status,
                "event_id": event_id,
            }
        )
        if delivered_at is not UNSET:
            field_dict["delivered_at"] = delivered_at
        if smoke is not UNSET:
            field_dict["smoke"] = smoke

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.release_git_hub_production_smoke import ReleaseGitHubProductionSmoke

        d = dict(src_dict)
        status = d.pop("status")

        event_id = d.pop("event_id")

        _delivered_at = d.pop("delivered_at", UNSET)
        delivered_at: datetime.datetime | Unset
        if isinstance(_delivered_at, Unset):
            delivered_at = UNSET
        else:
            delivered_at = datetime.datetime.fromisoformat(_delivered_at)

        _smoke = d.pop("smoke", UNSET)
        smoke: ReleaseGitHubProductionSmoke | Unset
        if isinstance(_smoke, Unset):
            smoke = UNSET
        else:
            smoke = ReleaseGitHubProductionSmoke.from_dict(_smoke)

        release_git_hub_workflow_delivery = cls(
            status=status,
            event_id=event_id,
            delivered_at=delivered_at,
            smoke=smoke,
        )

        release_git_hub_workflow_delivery.additional_properties = d
        return release_git_hub_workflow_delivery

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
