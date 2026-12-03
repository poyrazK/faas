from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.debug_route_rollout_window import DebugRouteRolloutWindow


T = TypeVar("T", bound="DebugRouteRolloutComparison")


@_attrs_define
class DebugRouteRolloutComparison:
    """Recorded rollout boundaries and available route telemetry for the adjacent full windows."""

    reason: str | Unset = UNSET
    """Stable reason a comparison window is unavailable."""
    started_at: datetime.datetime | Unset = UNSET
    completed_at: datetime.datetime | Unset = UNSET
    deployment_id: UUID | Unset = UNSET
    before: DebugRouteRolloutWindow | Unset = UNSET
    """Observed route request and 5xx counts on one side of a rollout."""
    after: DebugRouteRolloutWindow | Unset = UNSET
    """Observed route request and 5xx counts on one side of a rollout."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        reason = self.reason

        started_at: str | Unset = UNSET
        if not isinstance(self.started_at, Unset):
            started_at = self.started_at.isoformat()

        completed_at: str | Unset = UNSET
        if not isinstance(self.completed_at, Unset):
            completed_at = self.completed_at.isoformat()

        deployment_id: str | Unset = UNSET
        if not isinstance(self.deployment_id, Unset):
            deployment_id = str(self.deployment_id)

        before: dict[str, Any] | Unset = UNSET
        if not isinstance(self.before, Unset):
            before = self.before.to_dict()

        after: dict[str, Any] | Unset = UNSET
        if not isinstance(self.after, Unset):
            after = self.after.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update({})
        if reason is not UNSET:
            field_dict["reason"] = reason
        if started_at is not UNSET:
            field_dict["started_at"] = started_at
        if completed_at is not UNSET:
            field_dict["completed_at"] = completed_at
        if deployment_id is not UNSET:
            field_dict["deployment_id"] = deployment_id
        if before is not UNSET:
            field_dict["before"] = before
        if after is not UNSET:
            field_dict["after"] = after

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.debug_route_rollout_window import DebugRouteRolloutWindow

        d = dict(src_dict)
        reason = d.pop("reason", UNSET)

        _started_at = d.pop("started_at", UNSET)
        started_at: datetime.datetime | Unset
        if isinstance(_started_at, Unset):
            started_at = UNSET
        else:
            started_at = datetime.datetime.fromisoformat(_started_at)

        _completed_at = d.pop("completed_at", UNSET)
        completed_at: datetime.datetime | Unset
        if isinstance(_completed_at, Unset):
            completed_at = UNSET
        else:
            completed_at = datetime.datetime.fromisoformat(_completed_at)

        _deployment_id = d.pop("deployment_id", UNSET)
        deployment_id: UUID | Unset
        if isinstance(_deployment_id, Unset):
            deployment_id = UNSET
        else:
            deployment_id = UUID(_deployment_id)

        _before = d.pop("before", UNSET)
        before: DebugRouteRolloutWindow | Unset
        if isinstance(_before, Unset):
            before = UNSET
        else:
            before = DebugRouteRolloutWindow.from_dict(_before)

        _after = d.pop("after", UNSET)
        after: DebugRouteRolloutWindow | Unset
        if isinstance(_after, Unset):
            after = UNSET
        else:
            after = DebugRouteRolloutWindow.from_dict(_after)

        debug_route_rollout_comparison = cls(
            reason=reason,
            started_at=started_at,
            completed_at=completed_at,
            deployment_id=deployment_id,
            before=before,
            after=after,
        )

        debug_route_rollout_comparison.additional_properties = d
        return debug_route_rollout_comparison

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
