from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.issue_automatic_capture_setting import IssueAutomaticCaptureSetting, check_issue_automatic_capture_setting
from ..types import UNSET, Unset

T = TypeVar("T", bound="IssueAutomaticCapture")


@_attrs_define
class IssueAutomaticCapture:
    """The app's automatic issue capture setting. Absent from an issue list when the account cannot use automatic capture."""

    suggested: bool
    """True when nobody chose a setting and this page has an open HTTP 5xx issue, whose exception and stack trace
    automatic capture could have recorded."""
    setting: IssueAutomaticCaptureSetting | Unset = UNSET
    """Absent when the owner never chose, which means off."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        suggested = self.suggested

        setting: str | Unset = UNSET
        if not isinstance(self.setting, Unset):
            setting = self.setting

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "suggested": suggested,
            }
        )
        if setting is not UNSET:
            field_dict["setting"] = setting

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        suggested = d.pop("suggested")

        _setting = d.pop("setting", UNSET)
        setting: IssueAutomaticCaptureSetting | Unset
        if isinstance(_setting, Unset):
            setting = UNSET
        else:
            setting = check_issue_automatic_capture_setting(_setting)

        issue_automatic_capture = cls(
            suggested=suggested,
            setting=setting,
        )

        issue_automatic_capture.additional_properties = d
        return issue_automatic_capture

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
