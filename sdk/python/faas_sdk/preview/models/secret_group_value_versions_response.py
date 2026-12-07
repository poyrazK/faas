from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.secret_group_value import SecretGroupValue
    from ..models.secret_group_value_version import SecretGroupValueVersion


T = TypeVar("T", bound="SecretGroupValueVersionsResponse")


@_attrs_define
class SecretGroupValueVersionsResponse:
    """A group key's current metadata and its retained earlier values, newest first."""

    group: str
    key: str
    versions: list[SecretGroupValueVersion]
    current: SecretGroupValue | Unset = UNSET
    """Metadata of one key of a secret group. The value is write-only."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        group = self.group

        key = self.key

        versions = []
        for versions_item_data in self.versions:
            versions_item = versions_item_data.to_dict()
            versions.append(versions_item)

        current: dict[str, Any] | Unset = UNSET
        if not isinstance(self.current, Unset):
            current = self.current.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "group": group,
                "key": key,
                "versions": versions,
            }
        )
        if current is not UNSET:
            field_dict["current"] = current

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.secret_group_value import SecretGroupValue
        from ..models.secret_group_value_version import SecretGroupValueVersion

        d = dict(src_dict)
        group = d.pop("group")

        key = d.pop("key")

        versions = []
        _versions = d.pop("versions")
        for versions_item_data in _versions:
            versions_item = SecretGroupValueVersion.from_dict(versions_item_data)

            versions.append(versions_item)

        _current = d.pop("current", UNSET)
        current: SecretGroupValue | Unset
        if isinstance(_current, Unset):
            current = UNSET
        else:
            current = SecretGroupValue.from_dict(_current)

        secret_group_value_versions_response = cls(
            group=group,
            key=key,
            versions=versions,
            current=current,
        )

        secret_group_value_versions_response.additional_properties = d
        return secret_group_value_versions_response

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
