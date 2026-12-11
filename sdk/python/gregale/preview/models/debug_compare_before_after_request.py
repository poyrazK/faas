from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

T = TypeVar("T", bound="DebugCompareBeforeAfterRequest")


@_attrs_define
class DebugCompareBeforeAfterRequest:
    """Supply both RFC3339 ends for manual windows or leave both empty to use a recorded full handoff."""

    baseline_until: datetime.datetime | Unset = UNSET
    target_until: datetime.datetime | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        baseline_until: str | Unset = UNSET
        if not isinstance(self.baseline_until, Unset):
            baseline_until = self.baseline_until.isoformat()

        target_until: str | Unset = UNSET
        if not isinstance(self.target_until, Unset):
            target_until = self.target_until.isoformat()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update({})
        if baseline_until is not UNSET:
            field_dict["baseline_until"] = baseline_until
        if target_until is not UNSET:
            field_dict["target_until"] = target_until

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        _baseline_until = d.pop("baseline_until", UNSET)
        baseline_until: datetime.datetime | Unset
        if isinstance(_baseline_until, Unset):
            baseline_until = UNSET
        else:
            baseline_until = datetime.datetime.fromisoformat(_baseline_until)

        _target_until = d.pop("target_until", UNSET)
        target_until: datetime.datetime | Unset
        if isinstance(_target_until, Unset):
            target_until = UNSET
        else:
            target_until = datetime.datetime.fromisoformat(_target_until)

        debug_compare_before_after_request = cls(
            baseline_until=baseline_until,
            target_until=target_until,
        )

        debug_compare_before_after_request.additional_properties = d
        return debug_compare_before_after_request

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
