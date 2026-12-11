from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.cache_refresh_impact_state import CacheRefreshImpactState, check_cache_refresh_impact_state
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.cache_refresh_impact_change import CacheRefreshImpactChange
    from ..models.cache_refresh_impact_window import CacheRefreshImpactWindow


T = TypeVar("T", bound="CacheRefreshImpact")


@_attrs_define
class CacheRefreshImpact:
    """Mode-switch comparison with counts shown only when both windows have telemetry."""

    state: CacheRefreshImpactState
    change: CacheRefreshImpactChange | Unset = UNSET
    """The recorded change to the cache rule’s refresh mode."""
    before: CacheRefreshImpactWindow | Unset = UNSET
    """Request and wake counts for one complete comparison window."""
    after: CacheRefreshImpactWindow | Unset = UNSET
    """Request and wake counts for one complete comparison window."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        state: str = self.state

        change: dict[str, Any] | Unset = UNSET
        if not isinstance(self.change, Unset):
            change = self.change.to_dict()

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
        if change is not UNSET:
            field_dict["change"] = change
        if before is not UNSET:
            field_dict["before"] = before
        if after is not UNSET:
            field_dict["after"] = after

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.cache_refresh_impact_change import CacheRefreshImpactChange
        from ..models.cache_refresh_impact_window import CacheRefreshImpactWindow

        d = dict(src_dict)
        state = check_cache_refresh_impact_state(d.pop("state"))

        _change = d.pop("change", UNSET)
        change: CacheRefreshImpactChange | Unset
        if isinstance(_change, Unset):
            change = UNSET
        else:
            change = CacheRefreshImpactChange.from_dict(_change)

        _before = d.pop("before", UNSET)
        before: CacheRefreshImpactWindow | Unset
        if isinstance(_before, Unset):
            before = UNSET
        else:
            before = CacheRefreshImpactWindow.from_dict(_before)

        _after = d.pop("after", UNSET)
        after: CacheRefreshImpactWindow | Unset
        if isinstance(_after, Unset):
            after = UNSET
        else:
            after = CacheRefreshImpactWindow.from_dict(_after)

        cache_refresh_impact = cls(
            state=state,
            change=change,
            before=before,
            after=after,
        )

        cache_refresh_impact.additional_properties = d
        return cache_refresh_impact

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
