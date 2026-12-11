from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.project_release_gateway_rollout_status import (
    ProjectReleaseGatewayRolloutStatus,
    check_project_release_gateway_rollout_status,
)
from ..types import UNSET, Unset

T = TypeVar("T", bound="ProjectReleaseGatewayRollout")


@_attrs_define
class ProjectReleaseGatewayRollout:
    """Current replay progress for the recorded edit across registered serving gateways. Counts apply when status is
    observed.

    """

    status: ProjectReleaseGatewayRolloutStatus
    serving: int
    caught_up: int
    """Gateways with fresh progress at or beyond the edit."""
    behind: int
    """Gateways with fresh progress before the edit."""
    unknown: int
    """Gateways without fresh progress from their current process."""
    observed_at: datetime.datetime | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        status: str = self.status

        serving = self.serving

        caught_up = self.caught_up

        behind = self.behind

        unknown = self.unknown

        observed_at: str | Unset = UNSET
        if not isinstance(self.observed_at, Unset):
            observed_at = self.observed_at.isoformat()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "status": status,
                "serving": serving,
                "caught_up": caught_up,
                "behind": behind,
                "unknown": unknown,
            }
        )
        if observed_at is not UNSET:
            field_dict["observed_at"] = observed_at

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        status = check_project_release_gateway_rollout_status(d.pop("status"))

        serving = d.pop("serving")

        caught_up = d.pop("caught_up")

        behind = d.pop("behind")

        unknown = d.pop("unknown")

        _observed_at = d.pop("observed_at", UNSET)
        observed_at: datetime.datetime | Unset
        if isinstance(_observed_at, Unset):
            observed_at = UNSET
        else:
            observed_at = datetime.datetime.fromisoformat(_observed_at)

        project_release_gateway_rollout = cls(
            status=status,
            serving=serving,
            caught_up=caught_up,
            behind=behind,
            unknown=unknown,
            observed_at=observed_at,
        )

        project_release_gateway_rollout.additional_properties = d
        return project_release_gateway_rollout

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
