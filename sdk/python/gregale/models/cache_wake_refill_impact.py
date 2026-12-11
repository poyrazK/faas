from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.cache_wake_refill_impact_state import CacheWakeRefillImpactState, check_cache_wake_refill_impact_state
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.cache_wake_refill_window import CacheWakeRefillWindow


T = TypeVar("T", bound="CacheWakeRefillImpact")


@_attrs_define
class CacheWakeRefillImpact:
    """Refill and wake observations before and after the route was paused."""

    state: CacheWakeRefillImpactState
    before: CacheWakeRefillWindow | Unset = UNSET
    """Refill activity and app wakes observed during one comparison window."""
    after: CacheWakeRefillWindow | Unset = UNSET
    """Refill activity and app wakes observed during one comparison window."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        state: str = self.state

        before: dict[str, Any] | Unset = UNSET
        if not isinstance(self.before, Unset):
            before = self.before.to_dict()

        after: dict[str, Any] | Unset = UNSET
        if not isinstance(self.after, Unset):
            after = self.after.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "state": state,
            }
        )
        if before is not UNSET:
            field_dict["before"] = before
        if after is not UNSET:
            field_dict["after"] = after

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.cache_wake_refill_window import CacheWakeRefillWindow

        d = dict(src_dict)
        state = check_cache_wake_refill_impact_state(d.pop("state"))

        _before = d.pop("before", UNSET)
        before: CacheWakeRefillWindow | Unset
        if isinstance(_before, Unset):
            before = UNSET
        else:
            before = CacheWakeRefillWindow.from_dict(_before)

        _after = d.pop("after", UNSET)
        after: CacheWakeRefillWindow | Unset
        if isinstance(_after, Unset):
            after = UNSET
        else:
            after = CacheWakeRefillWindow.from_dict(_after)

        cache_wake_refill_impact = cls(
            state=state,
            before=before,
            after=after,
        )

        cache_wake_refill_impact.additional_properties = d
        return cache_wake_refill_impact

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
