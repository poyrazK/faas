from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

T = TypeVar("T", bound="ConfigFile")


@_attrs_define
class ConfigFile:
    """A Compose config written into the app's filesystem at deploy time. A changed config deploys a new version."""

    target: str
    """Absolute path of the file in the app."""
    content: str
    """The file's bytes, base64-encoded (at most 64 KiB)."""
    mode: int | Unset = UNSET
    """File permission bits; omitted means 0444."""
    environment: str | Unset = UNSET
    """For a config declared with environment: or external:, the variable or app secret whose value guest-init
    writes at target before the app starts; content is then empty."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        target = self.target

        content = self.content

        mode = self.mode

        environment = self.environment

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "target": target,
                "content": content,
            }
        )
        if mode is not UNSET:
            field_dict["mode"] = mode
        if environment is not UNSET:
            field_dict["environment"] = environment

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        target = d.pop("target")

        content = d.pop("content")

        mode = d.pop("mode", UNSET)

        environment = d.pop("environment", UNSET)

        config_file = cls(
            target=target,
            content=content,
            mode=mode,
            environment=environment,
        )

        config_file.additional_properties = d
        return config_file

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
