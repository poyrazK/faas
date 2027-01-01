from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

T = TypeVar("T", bound="SandboxDesktopRunAction")


@_attrs_define
class SandboxDesktopRunAction:
    """One action of a model turn."""

    member: str
    input_: Any | Unset = UNSET
    seq: int | Unset = UNSET
    screenshot_url: str | Unset = UNSET
    error: str | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        member = self.member

        input_ = self.input_

        seq = self.seq

        screenshot_url = self.screenshot_url

        error = self.error

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "member": member,
            }
        )
        if input_ is not UNSET:
            field_dict["input"] = input_
        if seq is not UNSET:
            field_dict["seq"] = seq
        if screenshot_url is not UNSET:
            field_dict["screenshot_url"] = screenshot_url
        if error is not UNSET:
            field_dict["error"] = error

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        member = d.pop("member")

        input_ = d.pop("input", UNSET)

        seq = d.pop("seq", UNSET)

        screenshot_url = d.pop("screenshot_url", UNSET)

        error = d.pop("error", UNSET)

        sandbox_desktop_run_action = cls(
            member=member,
            input_=input_,
            seq=seq,
            screenshot_url=screenshot_url,
            error=error,
        )

        sandbox_desktop_run_action.additional_properties = d
        return sandbox_desktop_run_action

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
