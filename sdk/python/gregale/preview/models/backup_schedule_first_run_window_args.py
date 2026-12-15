from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

T = TypeVar("T", bound="BackupScheduleFirstRunWindowArgs")


@_attrs_define
class BackupScheduleFirstRunWindowArgs:
    """Scope and reviewed headroom for the earlier schedule preview."""

    project: str
    database: UUID
    window_utc: str
    environment_ids: list[UUID]
    minimum_headroom_seconds: int | Unset = 0
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        project = self.project

        database = str(self.database)

        window_utc = self.window_utc

        environment_ids = []
        for environment_ids_item_data in self.environment_ids:
            environment_ids_item = str(environment_ids_item_data)
            environment_ids.append(environment_ids_item)

        minimum_headroom_seconds = self.minimum_headroom_seconds

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "project": project,
                "database": database,
                "window_utc": window_utc,
                "environment_ids": environment_ids,
            }
        )
        if minimum_headroom_seconds is not UNSET:
            field_dict["minimum_headroom_seconds"] = minimum_headroom_seconds

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        project = d.pop("project")

        database = UUID(d.pop("database"))

        window_utc = d.pop("window_utc")

        environment_ids = []
        _environment_ids = d.pop("environment_ids")
        for environment_ids_item_data in _environment_ids:
            environment_ids_item = UUID(environment_ids_item_data)

            environment_ids.append(environment_ids_item)

        minimum_headroom_seconds = d.pop("minimum_headroom_seconds", UNSET)

        backup_schedule_first_run_window_args = cls(
            project=project,
            database=database,
            window_utc=window_utc,
            environment_ids=environment_ids,
            minimum_headroom_seconds=minimum_headroom_seconds,
        )

        backup_schedule_first_run_window_args.additional_properties = d
        return backup_schedule_first_run_window_args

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
