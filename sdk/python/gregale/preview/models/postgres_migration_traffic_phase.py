from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.postgres_migration_traffic_sample import PostgresMigrationTrafficSample


T = TypeVar("T", bound="PostgresMigrationTrafficPhase")


@_attrs_define
class PostgresMigrationTrafficPhase:
    """One read and one write sample, when available, from a rehearsal phase."""

    read: PostgresMigrationTrafficSample | Unset = UNSET
    """Sanitized observation from a single runtime-role statement."""
    write: PostgresMigrationTrafficSample | Unset = UNSET
    """Sanitized observation from a single runtime-role statement."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        read: dict[str, Any] | Unset = UNSET
        if not isinstance(self.read, Unset):
            read = self.read.to_dict()

        write: dict[str, Any] | Unset = UNSET
        if not isinstance(self.write, Unset):
            write = self.write.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update({})
        if read is not UNSET:
            field_dict["read"] = read
        if write is not UNSET:
            field_dict["write"] = write

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.postgres_migration_traffic_sample import PostgresMigrationTrafficSample

        d = dict(src_dict)
        _read = d.pop("read", UNSET)
        read: PostgresMigrationTrafficSample | Unset
        if isinstance(_read, Unset):
            read = UNSET
        else:
            read = PostgresMigrationTrafficSample.from_dict(_read)

        _write = d.pop("write", UNSET)
        write: PostgresMigrationTrafficSample | Unset
        if isinstance(_write, Unset):
            write = UNSET
        else:
            write = PostgresMigrationTrafficSample.from_dict(_write)

        postgres_migration_traffic_phase = cls(
            read=read,
            write=write,
        )

        postgres_migration_traffic_phase.additional_properties = d
        return postgres_migration_traffic_phase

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
