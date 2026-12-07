from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

T = TypeVar("T", bound="ManagedPostgresErrorHistoryExactWindow")


@_attrs_define
class ManagedPostgresErrorHistoryExactWindow:
    """The database, time bounds and optional binding for an exact query error lookback."""

    database_id: UUID
    from_: datetime.datetime
    until: datetime.datetime
    binding: str | Unset = UNSET
    """Binding UUID or unattributed."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        database_id = str(self.database_id)

        from_ = self.from_.isoformat()

        until = self.until.isoformat()

        binding = self.binding

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "database_id": database_id,
                "from": from_,
                "until": until,
            }
        )
        if binding is not UNSET:
            field_dict["binding"] = binding

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        database_id = UUID(d.pop("database_id"))

        from_ = datetime.datetime.fromisoformat(d.pop("from"))

        until = datetime.datetime.fromisoformat(d.pop("until"))

        binding = d.pop("binding", UNSET)

        managed_postgres_error_history_exact_window = cls(
            database_id=database_id,
            from_=from_,
            until=until,
            binding=binding,
        )

        managed_postgres_error_history_exact_window.additional_properties = d
        return managed_postgres_error_history_exact_window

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
