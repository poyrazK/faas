from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar, cast
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

T = TypeVar("T", bound="ProjectReleaseWorkloadConfigAdoptionCounts")


@_attrs_define
class ProjectReleaseWorkloadConfigAdoptionCounts:
    """Counts of running instances that match, differ from, or lack evidence for the selected keys."""

    app_id: UUID
    app_slug: str
    keys: list[str]
    key_count: int
    """Total distinct keys found in retained edits for the workload."""
    checked_key_count: int
    running: int
    matching: int
    """Instances with evidence matching every checked key."""
    different: int
    """Instances with evidence of at least one different checked key."""
    unknown: int
    """Instances lacking sufficient comparable evidence."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        app_id = str(self.app_id)

        app_slug = self.app_slug

        keys = self.keys

        key_count = self.key_count

        checked_key_count = self.checked_key_count

        running = self.running

        matching = self.matching

        different = self.different

        unknown = self.unknown

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "app_id": app_id,
                "app_slug": app_slug,
                "keys": keys,
                "key_count": key_count,
                "checked_key_count": checked_key_count,
                "running": running,
                "matching": matching,
                "different": different,
                "unknown": unknown,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        app_id = UUID(d.pop("app_id"))

        app_slug = d.pop("app_slug")

        keys = cast(list[str], d.pop("keys"))

        key_count = d.pop("key_count")

        checked_key_count = d.pop("checked_key_count")

        running = d.pop("running")

        matching = d.pop("matching")

        different = d.pop("different")

        unknown = d.pop("unknown")

        project_release_workload_config_adoption_counts = cls(
            app_id=app_id,
            app_slug=app_slug,
            keys=keys,
            key_count=key_count,
            checked_key_count=checked_key_count,
            running=running,
            matching=matching,
            different=different,
            unknown=unknown,
        )

        project_release_workload_config_adoption_counts.additional_properties = d
        return project_release_workload_config_adoption_counts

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
