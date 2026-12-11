from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

T = TypeVar("T", bound="PostgresPromotionTimelineArguments")


@_attrs_define
class PostgresPromotionTimelineArguments:
    """The project, environment and promotion identifiers used to read a timeline."""

    project: str
    environment: str
    promotion_id: UUID
    saved: bool
    """Select the saved evidence."""
    by_binding: bool
    """Include per-binding counts."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        project = self.project

        environment = self.environment

        promotion_id = str(self.promotion_id)

        saved = self.saved

        by_binding = self.by_binding

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "project": project,
                "environment": environment,
                "promotion_id": promotion_id,
                "saved": saved,
                "by_binding": by_binding,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        project = d.pop("project")

        environment = d.pop("environment")

        promotion_id = UUID(d.pop("promotion_id"))

        saved = d.pop("saved")

        by_binding = d.pop("by_binding")

        postgres_promotion_timeline_arguments = cls(
            project=project,
            environment=environment,
            promotion_id=promotion_id,
            saved=saved,
            by_binding=by_binding,
        )

        postgres_promotion_timeline_arguments.additional_properties = d
        return postgres_promotion_timeline_arguments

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
