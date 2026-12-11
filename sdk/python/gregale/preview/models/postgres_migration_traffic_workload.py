from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar, cast

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.postgres_migration_traffic_workload_status import (
    PostgresMigrationTrafficWorkloadStatus,
    check_postgres_migration_traffic_workload_status,
)
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.postgres_migration_traffic import PostgresMigrationTraffic
    from ..models.postgres_migration_traffic_budget import PostgresMigrationTrafficBudget
    from ..models.postgres_migration_traffic_coverage import PostgresMigrationTrafficCoverage


T = TypeVar("T", bound="PostgresMigrationTrafficWorkload")


@_attrs_define
class PostgresMigrationTrafficWorkload:
    """The name, evidence and repeatable replay inputs for a synthetic traffic workload."""

    name: str
    status: PostgresMigrationTrafficWorkloadStatus
    path: str | Unset = UNSET
    """Repository-relative migration filename when probing one file."""
    traffic: PostgresMigrationTraffic | Unset = UNSET
    """Baseline and overlapping runtime queries for one candidate migration file."""
    traffic_coverage: PostgresMigrationTrafficCoverage | Unset = UNSET
    """Coverage of the flagged migration files by the synthetic traffic probes."""
    budget: PostgresMigrationTrafficBudget | Unset = UNSET
    """Decision for the sampled read and write against the required candidate migration files."""
    replay_args: list[str] | Unset = UNSET
    """Commit-pinned local replay arguments for a confirmed failure of this workload."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        name = self.name

        status: str = self.status

        path = self.path

        traffic: dict[str, Any] | Unset = UNSET
        if not isinstance(self.traffic, Unset):
            traffic = self.traffic.to_dict()

        traffic_coverage: dict[str, Any] | Unset = UNSET
        if not isinstance(self.traffic_coverage, Unset):
            traffic_coverage = self.traffic_coverage.to_dict()

        budget: dict[str, Any] | Unset = UNSET
        if not isinstance(self.budget, Unset):
            budget = self.budget.to_dict()

        replay_args: list[str] | Unset = UNSET
        if not isinstance(self.replay_args, Unset):
            replay_args = self.replay_args

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "name": name,
                "status": status,
            }
        )
        if path is not UNSET:
            field_dict["path"] = path
        if traffic is not UNSET:
            field_dict["traffic"] = traffic
        if traffic_coverage is not UNSET:
            field_dict["traffic_coverage"] = traffic_coverage
        if budget is not UNSET:
            field_dict["budget"] = budget
        if replay_args is not UNSET:
            field_dict["replay_args"] = replay_args

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.postgres_migration_traffic import PostgresMigrationTraffic
        from ..models.postgres_migration_traffic_budget import PostgresMigrationTrafficBudget
        from ..models.postgres_migration_traffic_coverage import PostgresMigrationTrafficCoverage

        d = dict(src_dict)
        name = d.pop("name")

        status = check_postgres_migration_traffic_workload_status(d.pop("status"))

        path = d.pop("path", UNSET)

        _traffic = d.pop("traffic", UNSET)
        traffic: PostgresMigrationTraffic | Unset
        if isinstance(_traffic, Unset):
            traffic = UNSET
        else:
            traffic = PostgresMigrationTraffic.from_dict(_traffic)

        _traffic_coverage = d.pop("traffic_coverage", UNSET)
        traffic_coverage: PostgresMigrationTrafficCoverage | Unset
        if isinstance(_traffic_coverage, Unset):
            traffic_coverage = UNSET
        else:
            traffic_coverage = PostgresMigrationTrafficCoverage.from_dict(_traffic_coverage)

        _budget = d.pop("budget", UNSET)
        budget: PostgresMigrationTrafficBudget | Unset
        if isinstance(_budget, Unset):
            budget = UNSET
        else:
            budget = PostgresMigrationTrafficBudget.from_dict(_budget)

        replay_args = cast(list[str], d.pop("replay_args", UNSET))

        postgres_migration_traffic_workload = cls(
            name=name,
            status=status,
            path=path,
            traffic=traffic,
            traffic_coverage=traffic_coverage,
            budget=budget,
            replay_args=replay_args,
        )

        postgres_migration_traffic_workload.additional_properties = d
        return postgres_migration_traffic_workload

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
