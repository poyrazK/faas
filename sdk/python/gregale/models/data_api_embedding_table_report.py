from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define

from ..types import UNSET, Unset

T = TypeVar("T", bound="DataAPIEmbeddingTableReport")


@_attrs_define
class DataAPIEmbeddingTableReport:
    """One embedded table's progress. oldest_pending_at is present exactly when rows are pending."""

    table: str
    model: str
    """The embedding model the table uses."""
    pending: int
    """Rows waiting to be embedded."""
    failed: int
    """Rows that failed every attempt, kept until queued again in SQL."""
    oldest_pending_at: datetime.datetime | Unset = UNSET
    """When the oldest waiting row was queued."""
    last_failure_code: str | Unset = UNSET
    """The code of the latest failure."""

    def to_dict(self) -> dict[str, Any]:
        table = self.table

        model = self.model

        pending = self.pending

        failed = self.failed

        oldest_pending_at: str | Unset = UNSET
        if not isinstance(self.oldest_pending_at, Unset):
            oldest_pending_at = self.oldest_pending_at.isoformat()

        last_failure_code = self.last_failure_code

        field_dict: dict[str, Any] = {}

        field_dict.update(
            {
                "table": table,
                "model": model,
                "pending": pending,
                "failed": failed,
            }
        )
        if oldest_pending_at is not UNSET:
            field_dict["oldest_pending_at"] = oldest_pending_at
        if last_failure_code is not UNSET:
            field_dict["last_failure_code"] = last_failure_code

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        table = d.pop("table")

        model = d.pop("model")

        pending = d.pop("pending")

        failed = d.pop("failed")

        _oldest_pending_at = d.pop("oldest_pending_at", UNSET)
        oldest_pending_at: datetime.datetime | Unset
        if isinstance(_oldest_pending_at, Unset):
            oldest_pending_at = UNSET
        else:
            oldest_pending_at = datetime.datetime.fromisoformat(_oldest_pending_at)

        last_failure_code = d.pop("last_failure_code", UNSET)

        data_api_embedding_table_report = cls(
            table=table,
            model=model,
            pending=pending,
            failed=failed,
            oldest_pending_at=oldest_pending_at,
            last_failure_code=last_failure_code,
        )

        return data_api_embedding_table_report
