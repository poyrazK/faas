from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

if TYPE_CHECKING:
    from ..models.release_diff_postgres_bindings import ReleaseDiffPostgresBindings


T = TypeVar("T", bound="ReleaseDiffBindings")


@_attrs_define
class ReleaseDiffBindings:
    """Managed PostgreSQL bindings delivered to the primary workload and the migration task."""

    runtime: ReleaseDiffPostgresBindings
    """Evidence and changes for one kind of managed PostgreSQL binding. Unknown sides are identified separately."""
    migration: ReleaseDiffPostgresBindings
    """Evidence and changes for one kind of managed PostgreSQL binding. Unknown sides are identified separately."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        runtime = self.runtime.to_dict()

        migration = self.migration.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "runtime": runtime,
                "migration": migration,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.release_diff_postgres_bindings import ReleaseDiffPostgresBindings

        d = dict(src_dict)
        runtime = ReleaseDiffPostgresBindings.from_dict(d.pop("runtime"))

        migration = ReleaseDiffPostgresBindings.from_dict(d.pop("migration"))

        release_diff_bindings = cls(
            runtime=runtime,
            migration=migration,
        )

        release_diff_bindings.additional_properties = d
        return release_diff_bindings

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
