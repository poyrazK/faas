from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

T = TypeVar("T", bound="ReleasePerformancePromotion")


@_attrs_define
class ReleasePerformancePromotion:
    """A committed change from split canary traffic to a single release at 100%."""

    id: UUID
    scope: str
    last_stage_id: UUID
    baseline_deployment_id: UUID
    target_deployment_id: UUID
    promoted_at: datetime.datetime
    full_traffic_ended_at: datetime.datetime | Unset = UNSET
    rollout_started_at: datetime.datetime | Unset = UNSET
    baseline_full_started_at: datetime.datetime | Unset = UNSET
    """ Start of verified continuous 100% stable traffic before the canary. """
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        id = str(self.id)

        scope = self.scope

        last_stage_id = str(self.last_stage_id)

        baseline_deployment_id = str(self.baseline_deployment_id)

        target_deployment_id = str(self.target_deployment_id)

        promoted_at = self.promoted_at.isoformat()

        full_traffic_ended_at: str | Unset = UNSET
        if not isinstance(self.full_traffic_ended_at, Unset):
            full_traffic_ended_at = self.full_traffic_ended_at.isoformat()

        rollout_started_at: str | Unset = UNSET
        if not isinstance(self.rollout_started_at, Unset):
            rollout_started_at = self.rollout_started_at.isoformat()

        baseline_full_started_at: str | Unset = UNSET
        if not isinstance(self.baseline_full_started_at, Unset):
            baseline_full_started_at = self.baseline_full_started_at.isoformat()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "id": id,
                "scope": scope,
                "last_stage_id": last_stage_id,
                "baseline_deployment_id": baseline_deployment_id,
                "target_deployment_id": target_deployment_id,
                "promoted_at": promoted_at,
            }
        )
        if full_traffic_ended_at is not UNSET:
            field_dict["full_traffic_ended_at"] = full_traffic_ended_at
        if rollout_started_at is not UNSET:
            field_dict["rollout_started_at"] = rollout_started_at
        if baseline_full_started_at is not UNSET:
            field_dict["baseline_full_started_at"] = baseline_full_started_at

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        id = UUID(d.pop("id"))

        scope = d.pop("scope")

        last_stage_id = UUID(d.pop("last_stage_id"))

        baseline_deployment_id = UUID(d.pop("baseline_deployment_id"))

        target_deployment_id = UUID(d.pop("target_deployment_id"))

        promoted_at = datetime.datetime.fromisoformat(d.pop("promoted_at"))

        _full_traffic_ended_at = d.pop("full_traffic_ended_at", UNSET)
        full_traffic_ended_at: datetime.datetime | Unset
        if isinstance(_full_traffic_ended_at, Unset):
            full_traffic_ended_at = UNSET
        else:
            full_traffic_ended_at = datetime.datetime.fromisoformat(_full_traffic_ended_at)

        _rollout_started_at = d.pop("rollout_started_at", UNSET)
        rollout_started_at: datetime.datetime | Unset
        if isinstance(_rollout_started_at, Unset):
            rollout_started_at = UNSET
        else:
            rollout_started_at = datetime.datetime.fromisoformat(_rollout_started_at)

        _baseline_full_started_at = d.pop("baseline_full_started_at", UNSET)
        baseline_full_started_at: datetime.datetime | Unset
        if isinstance(_baseline_full_started_at, Unset):
            baseline_full_started_at = UNSET
        else:
            baseline_full_started_at = datetime.datetime.fromisoformat(_baseline_full_started_at)

        release_performance_promotion = cls(
            id=id,
            scope=scope,
            last_stage_id=last_stage_id,
            baseline_deployment_id=baseline_deployment_id,
            target_deployment_id=target_deployment_id,
            promoted_at=promoted_at,
            full_traffic_ended_at=full_traffic_ended_at,
            rollout_started_at=rollout_started_at,
            baseline_full_started_at=baseline_full_started_at,
        )

        release_performance_promotion.additional_properties = d
        return release_performance_promotion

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
