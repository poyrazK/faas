from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

T = TypeVar("T", bound="CacheWakeRefillEvidence")


@_attrs_define
class CacheWakeRefillEvidence:
    """Observed opportunities and results for refilling a route after an app wake."""

    completed: int
    used: int
    suggest_pause: bool
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        completed = self.completed

        used = self.used

        suggest_pause = self.suggest_pause

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "completed": completed,
                "used": used,
                "suggest_pause": suggest_pause,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        completed = d.pop("completed")

        used = d.pop("used")

        suggest_pause = d.pop("suggest_pause")

        cache_wake_refill_evidence = cls(
            completed=completed,
            used=used,
            suggest_pause=suggest_pause,
        )

        cache_wake_refill_evidence.additional_properties = d
        return cache_wake_refill_evidence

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
