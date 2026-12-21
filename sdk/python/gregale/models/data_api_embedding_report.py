from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define

from ..models.data_api_embedding_report_version import (
    DataAPIEmbeddingReportVersion,
    check_data_api_embedding_report_version,
)
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.data_api_embedding_table_report import DataAPIEmbeddingTableReport


T = TypeVar("T", bound="DataAPIEmbeddingReport")


@_attrs_define
class DataAPIEmbeddingReport:
    """A runtime's embedding progress report, read from its embedding queue."""

    version: DataAPIEmbeddingReportVersion
    tables: list[DataAPIEmbeddingTableReport]
    last_embedded_at: datetime.datetime | Unset = UNSET

    def to_dict(self) -> dict[str, Any]:
        version: int = self.version

        tables = []
        for tables_item_data in self.tables:
            tables_item = tables_item_data.to_dict()
            tables.append(tables_item)

        last_embedded_at: str | Unset = UNSET
        if not isinstance(self.last_embedded_at, Unset):
            last_embedded_at = self.last_embedded_at.isoformat()

        field_dict: dict[str, Any] = {}

        field_dict.update(
            {
                "version": version,
                "tables": tables,
            }
        )
        if last_embedded_at is not UNSET:
            field_dict["last_embedded_at"] = last_embedded_at

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.data_api_embedding_table_report import DataAPIEmbeddingTableReport

        d = dict(src_dict)
        version = check_data_api_embedding_report_version(d.pop("version"))

        tables = []
        _tables = d.pop("tables")
        for tables_item_data in _tables:
            tables_item = DataAPIEmbeddingTableReport.from_dict(tables_item_data)

            tables.append(tables_item)

        _last_embedded_at = d.pop("last_embedded_at", UNSET)
        last_embedded_at: datetime.datetime | Unset
        if isinstance(_last_embedded_at, Unset):
            last_embedded_at = UNSET
        else:
            last_embedded_at = datetime.datetime.fromisoformat(_last_embedded_at)

        data_api_embedding_report = cls(
            version=version,
            tables=tables,
            last_embedded_at=last_embedded_at,
        )

        return data_api_embedding_report
