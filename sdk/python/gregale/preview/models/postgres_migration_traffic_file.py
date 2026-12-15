from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.postgres_migration_traffic_file_status import (
    PostgresMigrationTrafficFileStatus,
    check_postgres_migration_traffic_file_status,
)
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.postgres_migration_traffic import PostgresMigrationTraffic
    from ..models.postgres_migration_traffic_budget import PostgresMigrationTrafficBudget


T = TypeVar("T", bound="PostgresMigrationTrafficFile")


@_attrs_define
class PostgresMigrationTrafficFile:
    """Classification and traffic evidence for one repository-relative migration file."""

    path: str
    status: PostgresMigrationTrafficFileStatus
    code: str
    """Machine-readable measurement or budget reason."""
    traffic: PostgresMigrationTraffic | Unset = UNSET
    """Baseline and overlapping runtime queries for one candidate migration file."""
    budget: PostgresMigrationTrafficBudget | Unset = UNSET
    """Decision for the sampled read and write against the required candidate migration files."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        path = self.path

        status: str = self.status

        code = self.code

        traffic: dict[str, Any] | Unset = UNSET
        if not isinstance(self.traffic, Unset):
            traffic = self.traffic.to_dict()

        budget: dict[str, Any] | Unset = UNSET
        if not isinstance(self.budget, Unset):
            budget = self.budget.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "path": path,
                "status": status,
                "code": code,
            }
        )
        if traffic is not UNSET:
            field_dict["traffic"] = traffic
        if budget is not UNSET:
            field_dict["budget"] = budget

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.postgres_migration_traffic import PostgresMigrationTraffic
        from ..models.postgres_migration_traffic_budget import PostgresMigrationTrafficBudget

        d = dict(src_dict)
        path = d.pop("path")

        status = check_postgres_migration_traffic_file_status(d.pop("status"))

        code = d.pop("code")

        _traffic = d.pop("traffic", UNSET)
        traffic: PostgresMigrationTraffic | Unset
        if isinstance(_traffic, Unset):
            traffic = UNSET
        else:
            traffic = PostgresMigrationTraffic.from_dict(_traffic)

        _budget = d.pop("budget", UNSET)
        budget: PostgresMigrationTrafficBudget | Unset
        if isinstance(_budget, Unset):
            budget = UNSET
        else:
            budget = PostgresMigrationTrafficBudget.from_dict(_budget)

        postgres_migration_traffic_file = cls(
            path=path,
            status=status,
            code=code,
            traffic=traffic,
            budget=budget,
        )

        postgres_migration_traffic_file.additional_properties = d
        return postgres_migration_traffic_file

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
