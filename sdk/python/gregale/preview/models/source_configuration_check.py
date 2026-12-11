from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.source_configuration_check_status import (
    SourceConfigurationCheckStatus,
    check_source_configuration_check_status,
)
from ..types import UNSET, Unset

T = TypeVar("T", bound="SourceConfigurationCheck")


@_attrs_define
class SourceConfigurationCheck:
    """One declared configuration check with a non-secret remediation hint."""

    kind: str
    status: SourceConfigurationCheckStatus
    key: str | Unset = UNSET
    database: str | Unset = UNSET
    access: str | Unset = UNSET
    next_action: str | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        kind = self.kind

        status: str = self.status

        key = self.key

        database = self.database

        access = self.access

        next_action = self.next_action

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "kind": kind,
                "status": status,
            }
        )
        if key is not UNSET:
            field_dict["key"] = key
        if database is not UNSET:
            field_dict["database"] = database
        if access is not UNSET:
            field_dict["access"] = access
        if next_action is not UNSET:
            field_dict["next_action"] = next_action

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        kind = d.pop("kind")

        status = check_source_configuration_check_status(d.pop("status"))

        key = d.pop("key", UNSET)

        database = d.pop("database", UNSET)

        access = d.pop("access", UNSET)

        next_action = d.pop("next_action", UNSET)

        source_configuration_check = cls(
            kind=kind,
            status=status,
            key=key,
            database=database,
            access=access,
            next_action=next_action,
        )

        source_configuration_check.additional_properties = d
        return source_configuration_check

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
