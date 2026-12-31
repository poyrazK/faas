from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar, cast

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

T = TypeVar("T", bound="CreateIssueBrowserKeyRequest")


@_attrs_define
class CreateIssueBrowserKeyRequest:
    """A new browser key for one app."""

    name: str
    allowed_origins: list[str]
    """https origins such as https://shop.example; http only for localhost."""
    environment: str | Unset = UNSET
    """Environment its errors are filed under; application, the default, is production."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        name = self.name

        allowed_origins = self.allowed_origins

        environment = self.environment

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "name": name,
                "allowed_origins": allowed_origins,
            }
        )
        if environment is not UNSET:
            field_dict["environment"] = environment

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        name = d.pop("name")

        allowed_origins = cast(list[str], d.pop("allowed_origins"))

        environment = d.pop("environment", UNSET)

        create_issue_browser_key_request = cls(
            name=name,
            allowed_origins=allowed_origins,
            environment=environment,
        )

        create_issue_browser_key_request.additional_properties = d
        return create_issue_browser_key_request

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
