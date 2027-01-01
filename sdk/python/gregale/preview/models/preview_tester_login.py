from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.preview_tester_login_secret import PreviewTesterLoginSecret


T = TypeVar("T", bound="PreviewTesterLogin")


@_attrs_define
class PreviewTesterLogin:
    """A login the agent may type into the preview. The agent knows its name, never its value."""

    name: str
    secret: PreviewTesterLoginSecret
    """A value of a secret group."""
    totp: bool | Unset = UNSET
    """The value is the seed of a one-time code; the current code is typed."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        name = self.name

        secret = self.secret.to_dict()

        totp = self.totp

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "name": name,
                "secret": secret,
            }
        )
        if totp is not UNSET:
            field_dict["totp"] = totp

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.preview_tester_login_secret import PreviewTesterLoginSecret

        d = dict(src_dict)
        name = d.pop("name")

        secret = PreviewTesterLoginSecret.from_dict(d.pop("secret"))

        totp = d.pop("totp", UNSET)

        preview_tester_login = cls(
            name=name,
            secret=secret,
            totp=totp,
        )

        preview_tester_login.additional_properties = d
        return preview_tester_login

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
