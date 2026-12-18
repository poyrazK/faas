from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

T = TypeVar("T", bound="PutPostgresChangesConnectionBody")


@_attrs_define
class PutPostgresChangesConnectionBody:
    connection_url: str | Unset = UNSET
    capture_id: UUID | Unset = UNSET
    """Marker committed in the customer database."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        connection_url = self.connection_url

        capture_id: str | Unset = UNSET
        if not isinstance(self.capture_id, Unset):
            capture_id = str(self.capture_id)

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update({})
        if connection_url is not UNSET:
            field_dict["connection_url"] = connection_url
        if capture_id is not UNSET:
            field_dict["capture_id"] = capture_id

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        connection_url = d.pop("connection_url", UNSET)

        _capture_id = d.pop("capture_id", UNSET)
        capture_id: UUID | Unset
        if isinstance(_capture_id, Unset):
            capture_id = UNSET
        else:
            capture_id = UUID(_capture_id)

        put_postgres_changes_connection_body = cls(
            connection_url=connection_url,
            capture_id=capture_id,
        )

        put_postgres_changes_connection_body.additional_properties = d
        return put_postgres_changes_connection_body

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
