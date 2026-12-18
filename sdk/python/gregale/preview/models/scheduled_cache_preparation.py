from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.scheduled_cache_preparation_failure_policy import (
    ScheduledCachePreparationFailurePolicy,
    check_scheduled_cache_preparation_failure_policy,
)
from ..types import UNSET, Unset

T = TypeVar("T", bound="ScheduledCachePreparation")


@_attrs_define
class ScheduledCachePreparation:
    """Prepare a saved GET route group for a scheduled cutover to all traffic."""

    plan_version: datetime.datetime | Unset = UNSET
    """Exact version of the saved enabled cache plan. Omit when turning preparation off."""
    failure_policy: ScheduledCachePreparationFailurePolicy | Unset = "hold"
    """Hold the release and notify its selected channels, continue with regular refresh, or remove preparation from
    this schedule."""
    start_candidate: bool | Unset = UNSET
    """Allow a bounded start of the exact candidate shortly before this schedule is due. Starting it can incur
    compute usage."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        plan_version: str | Unset = UNSET
        if not isinstance(self.plan_version, Unset):
            plan_version = self.plan_version.isoformat()

        failure_policy: str | Unset = UNSET
        if not isinstance(self.failure_policy, Unset):
            failure_policy = self.failure_policy

        start_candidate = self.start_candidate

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update({})
        if plan_version is not UNSET:
            field_dict["plan_version"] = plan_version
        if failure_policy is not UNSET:
            field_dict["failure_policy"] = failure_policy
        if start_candidate is not UNSET:
            field_dict["start_candidate"] = start_candidate

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        _plan_version = d.pop("plan_version", UNSET)
        plan_version: datetime.datetime | Unset
        if isinstance(_plan_version, Unset):
            plan_version = UNSET
        else:
            plan_version = datetime.datetime.fromisoformat(_plan_version)

        _failure_policy = d.pop("failure_policy", UNSET)
        failure_policy: ScheduledCachePreparationFailurePolicy | Unset
        if isinstance(_failure_policy, Unset):
            failure_policy = UNSET
        else:
            failure_policy = check_scheduled_cache_preparation_failure_policy(_failure_policy)

        start_candidate = d.pop("start_candidate", UNSET)

        scheduled_cache_preparation = cls(
            plan_version=plan_version,
            failure_policy=failure_policy,
            start_candidate=start_candidate,
        )

        scheduled_cache_preparation.additional_properties = d
        return scheduled_cache_preparation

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
