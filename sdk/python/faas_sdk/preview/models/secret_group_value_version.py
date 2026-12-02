from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.secret_group_value_version_replaced_by import (
    SecretGroupValueVersionReplacedBy,
    check_secret_group_value_version_replaced_by,
)

T = TypeVar("T", bound="SecretGroupValueVersion")


@_attrs_define
class SecretGroupValueVersion:
    """One retained earlier value of a group key. Metadata only; the value is never returned."""

    version: int
    kid: str
    value_hash: str
    """Per-owner HMAC fingerprint of this earlier value."""
    replaced_by: SecretGroupValueVersionReplacedBy
    """set: a new value replaced it; delete: the key was unset."""
    replaced_at: datetime.datetime
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        version = self.version

        kid = self.kid

        value_hash = self.value_hash

        replaced_by: str = self.replaced_by

        replaced_at = self.replaced_at.isoformat()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "version": version,
                "kid": kid,
                "value_hash": value_hash,
                "replaced_by": replaced_by,
                "replaced_at": replaced_at,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        version = d.pop("version")

        kid = d.pop("kid")

        value_hash = d.pop("value_hash")

        replaced_by = check_secret_group_value_version_replaced_by(d.pop("replaced_by"))

        replaced_at = datetime.datetime.fromisoformat(d.pop("replaced_at"))

        secret_group_value_version = cls(
            version=version,
            kid=kid,
            value_hash=value_hash,
            replaced_by=replaced_by,
            replaced_at=replaced_at,
        )

        secret_group_value_version.additional_properties = d
        return secret_group_value_version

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
