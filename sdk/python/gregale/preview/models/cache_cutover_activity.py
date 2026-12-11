from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.cache_cutover_activity_state import CacheCutoverActivityState, check_cache_cutover_activity_state
from ..types import UNSET, Unset

T = TypeVar("T", bound="CacheCutoverActivity")


@_attrs_define
class CacheCutoverActivity:
    """Sampled gateway estimates for eligible GET responses in the first minute after a production cache cutover."""

    state: CacheCutoverActivityState
    eligible_gets: int | Unset = UNSET
    fresh_hits: int | Unset = UNSET
    app_wakes: int | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        state: str = self.state

        eligible_gets = self.eligible_gets

        fresh_hits = self.fresh_hits

        app_wakes = self.app_wakes

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "state": state,
            }
        )
        if eligible_gets is not UNSET:
            field_dict["eligible_gets"] = eligible_gets
        if fresh_hits is not UNSET:
            field_dict["fresh_hits"] = fresh_hits
        if app_wakes is not UNSET:
            field_dict["app_wakes"] = app_wakes

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        state = check_cache_cutover_activity_state(d.pop("state"))

        eligible_gets = d.pop("eligible_gets", UNSET)

        fresh_hits = d.pop("fresh_hits", UNSET)

        app_wakes = d.pop("app_wakes", UNSET)

        cache_cutover_activity = cls(
            state=state,
            eligible_gets=eligible_gets,
            fresh_hits=fresh_hits,
            app_wakes=app_wakes,
        )

        cache_cutover_activity.additional_properties = d
        return cache_cutover_activity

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
