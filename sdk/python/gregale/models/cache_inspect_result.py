from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.cache_inspect_result_reason import CacheInspectResultReason, check_cache_inspect_result_reason
from ..models.cache_inspect_result_state import CacheInspectResultState, check_cache_inspect_result_state
from ..models.cache_inspect_result_tier import CacheInspectResultTier, check_cache_inspect_result_tier
from ..types import UNSET, Unset

T = TypeVar("T", bound="CacheInspectResult")


@_attrs_define
class CacheInspectResult:
    """Cache state and metadata from a gateway’s anonymous GET variant."""

    state: CacheInspectResultState
    tier: CacheInspectResultTier | Unset = UNSET
    """The tier with the entry or the last tier checked."""
    reason: CacheInspectResultReason | Unset = UNSET
    age_seconds: int | Unset = UNSET
    """Age of an observed entry."""
    fresh_for_seconds: int | Unset = UNSET
    """Whole seconds of freshness remaining for an observed entry."""
    content_version: str | Unset = UNSET
    """A valid X-Content-Version header from the observed cached copy, when available."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        state: str = self.state

        tier: str | Unset = UNSET
        if not isinstance(self.tier, Unset):
            tier = self.tier

        reason: str | Unset = UNSET
        if not isinstance(self.reason, Unset):
            reason = self.reason

        age_seconds = self.age_seconds

        fresh_for_seconds = self.fresh_for_seconds

        content_version = self.content_version

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "state": state,
            }
        )
        if tier is not UNSET:
            field_dict["tier"] = tier
        if reason is not UNSET:
            field_dict["reason"] = reason
        if age_seconds is not UNSET:
            field_dict["age_seconds"] = age_seconds
        if fresh_for_seconds is not UNSET:
            field_dict["fresh_for_seconds"] = fresh_for_seconds
        if content_version is not UNSET:
            field_dict["content_version"] = content_version

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        state = check_cache_inspect_result_state(d.pop("state"))

        _tier = d.pop("tier", UNSET)
        tier: CacheInspectResultTier | Unset
        if isinstance(_tier, Unset):
            tier = UNSET
        else:
            tier = check_cache_inspect_result_tier(_tier)

        _reason = d.pop("reason", UNSET)
        reason: CacheInspectResultReason | Unset
        if isinstance(_reason, Unset):
            reason = UNSET
        else:
            reason = check_cache_inspect_result_reason(_reason)

        age_seconds = d.pop("age_seconds", UNSET)

        fresh_for_seconds = d.pop("fresh_for_seconds", UNSET)

        content_version = d.pop("content_version", UNSET)

        cache_inspect_result = cls(
            state=state,
            tier=tier,
            reason=reason,
            age_seconds=age_seconds,
            fresh_for_seconds=fresh_for_seconds,
            content_version=content_version,
        )

        cache_inspect_result.additional_properties = d
        return cache_inspect_result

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
