from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.debug_status_awake_reason import DebugStatusAwakeReason, check_debug_status_awake_reason
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.debug_status_awake_reasons import DebugStatusAwakeReasons


T = TypeVar("T", bound="DebugStatusAwake")


@_attrs_define
class DebugStatusAwake:
    """How much of the last day the app had an instance awake (running, not paused, frozen or parked), from per-second
    guest samples. Present once the measurements cover the whole window. Shown where Gregale has released memory
    warnings to the account.

    """

    percent: int
    window_hours: int
    reasons: DebugStatusAwakeReasons | Unset = UNSET
    """Instance awake seconds by why the app was awake, each instance counted on its own: requests, cpu (its own
    CPU kept it from pausing), net (its own traffic did), pausable (idle and pausing), not_paused (its pause setting
    keeps it running)."""
    reason: DebugStatusAwakeReason | Unset = UNSET
    """What kept the app awake, when it was awake at least 90% of the window for a reason other than pausing.
    Absent for workers."""
    advice: str | Unset = UNSET
    """What would let the app sleep; the same text the app health sleep check gives."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        percent = self.percent

        window_hours = self.window_hours

        reasons: dict[str, Any] | Unset = UNSET
        if not isinstance(self.reasons, Unset):
            reasons = self.reasons.to_dict()

        reason: str | Unset = UNSET
        if not isinstance(self.reason, Unset):
            reason = self.reason

        advice = self.advice

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "percent": percent,
                "window_hours": window_hours,
            }
        )
        if reasons is not UNSET:
            field_dict["reasons"] = reasons
        if reason is not UNSET:
            field_dict["reason"] = reason
        if advice is not UNSET:
            field_dict["advice"] = advice

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.debug_status_awake_reasons import DebugStatusAwakeReasons

        d = dict(src_dict)
        percent = d.pop("percent")

        window_hours = d.pop("window_hours")

        _reasons = d.pop("reasons", UNSET)
        reasons: DebugStatusAwakeReasons | Unset
        if isinstance(_reasons, Unset):
            reasons = UNSET
        else:
            reasons = DebugStatusAwakeReasons.from_dict(_reasons)

        _reason = d.pop("reason", UNSET)
        reason: DebugStatusAwakeReason | Unset
        if isinstance(_reason, Unset):
            reason = UNSET
        else:
            reason = check_debug_status_awake_reason(_reason)

        advice = d.pop("advice", UNSET)

        debug_status_awake = cls(
            percent=percent,
            window_hours=window_hours,
            reasons=reasons,
            reason=reason,
            advice=advice,
        )

        debug_status_awake.additional_properties = d
        return debug_status_awake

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
