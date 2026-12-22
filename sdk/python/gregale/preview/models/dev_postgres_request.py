from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

T = TypeVar("T", bound="DevPostgresRequest")


@_attrs_define
class DevPostgresRequest:
    """Opts the developer environment into an isolated managed PostgreSQL database."""

    region: str | Unset = UNSET
    """Optional placement region; omitted uses the platform default. Refused with source_database_id, because a copy
    lives in its source's region."""
    source_database_id: UUID | Unset = UNSET
    """Starts the developer database as a copy of this managed PostgreSQL database, whose previews setting must be copy
    or masked. The copy is taken once and is purged with the environment."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        region = self.region

        source_database_id: str | Unset = UNSET
        if not isinstance(self.source_database_id, Unset):
            source_database_id = str(self.source_database_id)

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update({})
        if region is not UNSET:
            field_dict["region"] = region
        if source_database_id is not UNSET:
            field_dict["source_database_id"] = source_database_id

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        region = d.pop("region", UNSET)

        _source_database_id = d.pop("source_database_id", UNSET)
        source_database_id: UUID | Unset
        if isinstance(_source_database_id, Unset):
            source_database_id = UNSET
        else:
            source_database_id = UUID(_source_database_id)

        dev_postgres_request = cls(
            region=region,
            source_database_id=source_database_id,
        )

        dev_postgres_request.additional_properties = d
        return dev_postgres_request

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
