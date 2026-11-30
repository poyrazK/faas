from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.cache_check_result_outcome import CacheCheckResultOutcome, check_cache_check_result_outcome
from ..models.cache_check_result_reason import CacheCheckResultReason, check_cache_check_result_reason
from ..types import UNSET, Unset

T = TypeVar("T", bound="CacheCheckResult")


@_attrs_define
class CacheCheckResult:
    """The HTTP status and cache decision observed during a live route check."""

    status: int
    """The HTTP status returned by the live request."""
    outcome: CacheCheckResultOutcome
    reason: CacheCheckResultReason | Unset = UNSET
    age_seconds: int | Unset = UNSET
    """The age of a confirmed cached response when available."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        status = self.status

        outcome: str = self.outcome

        reason: str | Unset = UNSET
        if not isinstance(self.reason, Unset):
            reason = self.reason

        age_seconds = self.age_seconds

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "status": status,
                "outcome": outcome,
            }
        )
        if reason is not UNSET:
            field_dict["reason"] = reason
        if age_seconds is not UNSET:
            field_dict["age_seconds"] = age_seconds

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        status = d.pop("status")

        outcome = check_cache_check_result_outcome(d.pop("outcome"))

        _reason = d.pop("reason", UNSET)
        reason: CacheCheckResultReason | Unset
        if isinstance(_reason, Unset):
            reason = UNSET
        else:
            reason = check_cache_check_result_reason(_reason)

        age_seconds = d.pop("age_seconds", UNSET)

        cache_check_result = cls(
            status=status,
            outcome=outcome,
            reason=reason,
            age_seconds=age_seconds,
        )

        cache_check_result.additional_properties = d
        return cache_check_result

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
