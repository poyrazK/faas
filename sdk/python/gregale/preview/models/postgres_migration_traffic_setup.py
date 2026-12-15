from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar, cast

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.postgres_migration_traffic_setup_coverage import (
    PostgresMigrationTrafficSetupCoverage,
    check_postgres_migration_traffic_setup_coverage,
)
from ..models.postgres_migration_traffic_setup_revision import (
    PostgresMigrationTrafficSetupRevision,
    check_postgres_migration_traffic_setup_revision,
)
from ..models.postgres_migration_traffic_setup_status import (
    PostgresMigrationTrafficSetupStatus,
    check_postgres_migration_traffic_setup_status,
)
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.postgres_migration_traffic_measurement import PostgresMigrationTrafficMeasurement


T = TypeVar("T", bound="PostgresMigrationTrafficSetup")


@_attrs_define
class PostgresMigrationTrafficSetup:
    """Advisory activation status for the current PostgreSQL migration workload."""

    status: PostgresMigrationTrafficSetupStatus
    code: str
    """Reason for the traffic setup status."""
    next_action: str
    path: str | Unset = UNSET
    """Repository-relative workload configuration path."""
    revision: PostgresMigrationTrafficSetupRevision | Unset = UNSET
    coverage: PostgresMigrationTrafficSetupCoverage | Unset = UNSET
    """Per-file coverage required by the verified base workload."""
    workloads: list[str] | Unset = UNSET
    """Required workload names from the verified base commit."""
    measurement: PostgresMigrationTrafficMeasurement | Unset = UNSET
    """Whether an enabled workload produced evidence for the current rehearsal."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        status: str = self.status

        code = self.code

        next_action = self.next_action

        path = self.path

        revision: str | Unset = UNSET
        if not isinstance(self.revision, Unset):
            revision = self.revision

        coverage: str | Unset = UNSET
        if not isinstance(self.coverage, Unset):
            coverage = self.coverage

        workloads: list[str] | Unset = UNSET
        if not isinstance(self.workloads, Unset):
            workloads = self.workloads

        measurement: dict[str, Any] | Unset = UNSET
        if not isinstance(self.measurement, Unset):
            measurement = self.measurement.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "status": status,
                "code": code,
                "next_action": next_action,
            }
        )
        if path is not UNSET:
            field_dict["path"] = path
        if revision is not UNSET:
            field_dict["revision"] = revision
        if coverage is not UNSET:
            field_dict["coverage"] = coverage
        if workloads is not UNSET:
            field_dict["workloads"] = workloads
        if measurement is not UNSET:
            field_dict["measurement"] = measurement

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.postgres_migration_traffic_measurement import PostgresMigrationTrafficMeasurement

        d = dict(src_dict)
        status = check_postgres_migration_traffic_setup_status(d.pop("status"))

        code = d.pop("code")

        next_action = d.pop("next_action")

        path = d.pop("path", UNSET)

        _revision = d.pop("revision", UNSET)
        revision: PostgresMigrationTrafficSetupRevision | Unset
        if isinstance(_revision, Unset):
            revision = UNSET
        else:
            revision = check_postgres_migration_traffic_setup_revision(_revision)

        _coverage = d.pop("coverage", UNSET)
        coverage: PostgresMigrationTrafficSetupCoverage | Unset
        if isinstance(_coverage, Unset):
            coverage = UNSET
        else:
            coverage = check_postgres_migration_traffic_setup_coverage(_coverage)

        workloads = cast(list[str], d.pop("workloads", UNSET))

        _measurement = d.pop("measurement", UNSET)
        measurement: PostgresMigrationTrafficMeasurement | Unset
        if isinstance(_measurement, Unset):
            measurement = UNSET
        else:
            measurement = PostgresMigrationTrafficMeasurement.from_dict(_measurement)

        postgres_migration_traffic_setup = cls(
            status=status,
            code=code,
            next_action=next_action,
            path=path,
            revision=revision,
            coverage=coverage,
            workloads=workloads,
            measurement=measurement,
        )

        postgres_migration_traffic_setup.additional_properties = d
        return postgres_migration_traffic_setup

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
