from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.postgres_migration_traffic_outcome import (
    PostgresMigrationTrafficOutcome,
    check_postgres_migration_traffic_outcome,
)
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.postgres_migration_traffic_phase import PostgresMigrationTrafficPhase


T = TypeVar("T", bound="PostgresMigrationTraffic")


@_attrs_define
class PostgresMigrationTraffic:
    """Baseline and overlapping runtime queries for one candidate migration file."""

    outcome: PostgresMigrationTrafficOutcome
    lock_budget_ms: int
    """Configured lock timeout for each workload query in milliseconds."""
    code: str | Unset = UNSET
    """Machine-readable reason when the workload was not measured."""
    path: str | Unset = UNSET
    """Repository-relative filename of the migration that was measured."""
    baseline: PostgresMigrationTrafficPhase | Unset = UNSET
    """One read and one write sample, when available, from a rehearsal phase."""
    during: PostgresMigrationTrafficPhase | Unset = UNSET
    """One read and one write sample, when available, from a rehearsal phase."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        outcome: str = self.outcome

        lock_budget_ms = self.lock_budget_ms

        code = self.code

        path = self.path

        baseline: dict[str, Any] | Unset = UNSET
        if not isinstance(self.baseline, Unset):
            baseline = self.baseline.to_dict()

        during: dict[str, Any] | Unset = UNSET
        if not isinstance(self.during, Unset):
            during = self.during.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "outcome": outcome,
                "lock_budget_ms": lock_budget_ms,
            }
        )
        if code is not UNSET:
            field_dict["code"] = code
        if path is not UNSET:
            field_dict["path"] = path
        if baseline is not UNSET:
            field_dict["baseline"] = baseline
        if during is not UNSET:
            field_dict["during"] = during

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.postgres_migration_traffic_phase import PostgresMigrationTrafficPhase

        d = dict(src_dict)
        outcome = check_postgres_migration_traffic_outcome(d.pop("outcome"))

        lock_budget_ms = d.pop("lock_budget_ms")

        code = d.pop("code", UNSET)

        path = d.pop("path", UNSET)

        _baseline = d.pop("baseline", UNSET)
        baseline: PostgresMigrationTrafficPhase | Unset
        if isinstance(_baseline, Unset):
            baseline = UNSET
        else:
            baseline = PostgresMigrationTrafficPhase.from_dict(_baseline)

        _during = d.pop("during", UNSET)
        during: PostgresMigrationTrafficPhase | Unset
        if isinstance(_during, Unset):
            during = UNSET
        else:
            during = PostgresMigrationTrafficPhase.from_dict(_during)

        postgres_migration_traffic = cls(
            outcome=outcome,
            lock_budget_ms=lock_budget_ms,
            code=code,
            path=path,
            baseline=baseline,
            during=during,
        )

        postgres_migration_traffic.additional_properties = d
        return postgres_migration_traffic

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
