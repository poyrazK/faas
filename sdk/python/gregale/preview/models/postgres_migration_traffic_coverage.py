from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.postgres_migration_traffic_coverage_analysis_code import (
    PostgresMigrationTrafficCoverageAnalysisCode,
    check_postgres_migration_traffic_coverage_analysis_code,
)
from ..models.postgres_migration_traffic_coverage_mode import (
    PostgresMigrationTrafficCoverageMode,
    check_postgres_migration_traffic_coverage_mode,
)
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.postgres_migration_traffic_file import PostgresMigrationTrafficFile


T = TypeVar("T", bound="PostgresMigrationTrafficCoverage")


@_attrs_define
class PostgresMigrationTrafficCoverage:
    """Coverage of the flagged migration files by the synthetic traffic probes."""

    mode: PostgresMigrationTrafficCoverageMode
    probe_limit: int
    files: list[PostgresMigrationTrafficFile]
    analysis_code: PostgresMigrationTrafficCoverageAnalysisCode | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        mode: str = self.mode

        probe_limit = self.probe_limit

        files = []
        for files_item_data in self.files:
            files_item = files_item_data.to_dict()
            files.append(files_item)

        analysis_code: str | Unset = UNSET
        if not isinstance(self.analysis_code, Unset):
            analysis_code = self.analysis_code

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "mode": mode,
                "probe_limit": probe_limit,
                "files": files,
            }
        )
        if analysis_code is not UNSET:
            field_dict["analysis_code"] = analysis_code

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.postgres_migration_traffic_file import PostgresMigrationTrafficFile

        d = dict(src_dict)
        mode = check_postgres_migration_traffic_coverage_mode(d.pop("mode"))

        probe_limit = d.pop("probe_limit")

        files = []
        _files = d.pop("files")
        for files_item_data in _files:
            files_item = PostgresMigrationTrafficFile.from_dict(files_item_data)

            files.append(files_item)

        _analysis_code = d.pop("analysis_code", UNSET)
        analysis_code: PostgresMigrationTrafficCoverageAnalysisCode | Unset
        if isinstance(_analysis_code, Unset):
            analysis_code = UNSET
        else:
            analysis_code = check_postgres_migration_traffic_coverage_analysis_code(_analysis_code)

        postgres_migration_traffic_coverage = cls(
            mode=mode,
            probe_limit=probe_limit,
            files=files,
            analysis_code=analysis_code,
        )

        postgres_migration_traffic_coverage.additional_properties = d
        return postgres_migration_traffic_coverage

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
