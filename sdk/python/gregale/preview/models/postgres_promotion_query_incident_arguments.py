from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

T = TypeVar("T", bound="PostgresPromotionQueryIncidentArguments")


@_attrs_define
class PostgresPromotionQueryIncidentArguments:
    """The workload and observation bounds for reopening a query incident."""

    app: str
    project: str
    environment: str
    database: UUID
    promotion_id: UUID
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        app = self.app

        project = self.project

        environment = self.environment

        database = str(self.database)

        promotion_id = str(self.promotion_id)

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "app": app,
                "project": project,
                "environment": environment,
                "database": database,
                "promotion_id": promotion_id,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        app = d.pop("app")

        project = d.pop("project")

        environment = d.pop("environment")

        database = UUID(d.pop("database"))

        promotion_id = UUID(d.pop("promotion_id"))

        postgres_promotion_query_incident_arguments = cls(
            app=app,
            project=project,
            environment=environment,
            database=database,
            promotion_id=promotion_id,
        )

        postgres_promotion_query_incident_arguments.additional_properties = d
        return postgres_promotion_query_incident_arguments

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
