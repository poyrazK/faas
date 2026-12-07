from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

T = TypeVar("T", bound="SecretHistoryPurgeResponse")


@_attrs_define
class SecretHistoryPurgeResponse:
    """A history purge of one key; the key's current value is unchanged."""

    key: str
    purged: int
    """Number of retained earlier values destroyed."""
    scope: str | Unset = UNSET
    """Deployment scope of an app key; absent for a group key."""
    group: str | Unset = UNSET
    """Secret group of a group key; absent for an app key."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        key = self.key

        purged = self.purged

        scope = self.scope

        group = self.group

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "key": key,
                "purged": purged,
            }
        )
        if scope is not UNSET:
            field_dict["scope"] = scope
        if group is not UNSET:
            field_dict["group"] = group

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        key = d.pop("key")

        purged = d.pop("purged")

        scope = d.pop("scope", UNSET)

        group = d.pop("group", UNSET)

        secret_history_purge_response = cls(
            key=key,
            purged=purged,
            scope=scope,
            group=group,
        )

        secret_history_purge_response.additional_properties = d
        return secret_history_purge_response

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
