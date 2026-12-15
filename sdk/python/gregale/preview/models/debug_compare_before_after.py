from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.debug_compare_before_after_source import (
    DebugCompareBeforeAfterSource,
    check_debug_compare_before_after_source,
)
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.debug_compare_window import DebugCompareWindow


T = TypeVar("T", bound="DebugCompareBeforeAfter")


@_attrs_define
class DebugCompareBeforeAfter:
    """Two effective UTC windows for the selected release pair."""

    source: DebugCompareBeforeAfterSource
    baseline_window: DebugCompareWindow
    """The effective comparison window and any retention or settlement adjustments."""
    target_window: DebugCompareWindow
    """The effective comparison window and any retention or settlement adjustments."""
    cutover_at: datetime.datetime | Unset = UNSET
    """Recorded full traffic handoff or promotion for automatic windows."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        source: str = self.source

        baseline_window = self.baseline_window.to_dict()

        target_window = self.target_window.to_dict()

        cutover_at: str | Unset = UNSET
        if not isinstance(self.cutover_at, Unset):
            cutover_at = self.cutover_at.isoformat()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "source": source,
                "baseline_window": baseline_window,
                "target_window": target_window,
            }
        )
        if cutover_at is not UNSET:
            field_dict["cutover_at"] = cutover_at

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.debug_compare_window import DebugCompareWindow

        d = dict(src_dict)
        source = check_debug_compare_before_after_source(d.pop("source"))

        baseline_window = DebugCompareWindow.from_dict(d.pop("baseline_window"))

        target_window = DebugCompareWindow.from_dict(d.pop("target_window"))

        _cutover_at = d.pop("cutover_at", UNSET)
        cutover_at: datetime.datetime | Unset
        if isinstance(_cutover_at, Unset):
            cutover_at = UNSET
        else:
            cutover_at = datetime.datetime.fromisoformat(_cutover_at)

        debug_compare_before_after = cls(
            source=source,
            baseline_window=baseline_window,
            target_window=target_window,
            cutover_at=cutover_at,
        )

        debug_compare_before_after.additional_properties = d
        return debug_compare_before_after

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
