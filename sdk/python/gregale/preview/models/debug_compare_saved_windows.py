from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.debug_compare_interval import DebugCompareInterval


T = TypeVar("T", bound="DebugCompareSavedWindows")


@_attrs_define
class DebugCompareSavedWindows:
    """Exact effective windows from an earlier comparison. Replaces since and until."""

    baseline: DebugCompareInterval
    """The start and exclusive end of a telemetry interval."""
    target: DebugCompareInterval | Unset = UNSET
    """The start and exclusive end of a telemetry interval."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        baseline = self.baseline.to_dict()

        target: dict[str, Any] | Unset = UNSET
        if not isinstance(self.target, Unset):
            target = self.target.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "baseline": baseline,
            }
        )
        if target is not UNSET:
            field_dict["target"] = target

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.debug_compare_interval import DebugCompareInterval

        d = dict(src_dict)
        baseline = DebugCompareInterval.from_dict(d.pop("baseline"))

        _target = d.pop("target", UNSET)
        target: DebugCompareInterval | Unset
        if isinstance(_target, Unset):
            target = UNSET
        else:
            target = DebugCompareInterval.from_dict(_target)

        debug_compare_saved_windows = cls(
            baseline=baseline,
            target=target,
        )

        debug_compare_saved_windows.additional_properties = d
        return debug_compare_saved_windows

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
