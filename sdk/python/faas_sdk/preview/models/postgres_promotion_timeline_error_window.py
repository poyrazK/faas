from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.postgres_promotion_timeline_sql_state_counts import PostgresPromotionTimelineSQLStateCounts


T = TypeVar("T", bound="PostgresPromotionTimelineErrorWindow")


@_attrs_define
class PostgresPromotionTimelineErrorWindow:
    """The observed PostgreSQL query errors for one comparison window."""

    status: str
    code: str
    from_: datetime.datetime | Unset = UNSET
    until: datetime.datetime | Unset = UNSET
    retry_at: datetime.datetime | Unset = UNSET
    collection_enabled_now: bool | Unset = UNSET
    counts: PostgresPromotionTimelineSQLStateCounts | Unset = UNSET
    """One SQLSTATE count in the retained PostgreSQL error evidence."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        status = self.status

        code = self.code

        from_: str | Unset = UNSET
        if not isinstance(self.from_, Unset):
            from_ = self.from_.isoformat()

        until: str | Unset = UNSET
        if not isinstance(self.until, Unset):
            until = self.until.isoformat()

        retry_at: str | Unset = UNSET
        if not isinstance(self.retry_at, Unset):
            retry_at = self.retry_at.isoformat()

        collection_enabled_now = self.collection_enabled_now

        counts: dict[str, Any] | Unset = UNSET
        if not isinstance(self.counts, Unset):
            counts = self.counts.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "status": status,
                "code": code,
            }
        )
        if from_ is not UNSET:
            field_dict["from"] = from_
        if until is not UNSET:
            field_dict["until"] = until
        if retry_at is not UNSET:
            field_dict["retry_at"] = retry_at
        if collection_enabled_now is not UNSET:
            field_dict["collection_enabled_now"] = collection_enabled_now
        if counts is not UNSET:
            field_dict["counts"] = counts

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.postgres_promotion_timeline_sql_state_counts import PostgresPromotionTimelineSQLStateCounts

        d = dict(src_dict)
        status = d.pop("status")

        code = d.pop("code")

        _from_ = d.pop("from", UNSET)
        from_: datetime.datetime | Unset
        if isinstance(_from_, Unset):
            from_ = UNSET
        else:
            from_ = datetime.datetime.fromisoformat(_from_)

        _until = d.pop("until", UNSET)
        until: datetime.datetime | Unset
        if isinstance(_until, Unset):
            until = UNSET
        else:
            until = datetime.datetime.fromisoformat(_until)

        _retry_at = d.pop("retry_at", UNSET)
        retry_at: datetime.datetime | Unset
        if isinstance(_retry_at, Unset):
            retry_at = UNSET
        else:
            retry_at = datetime.datetime.fromisoformat(_retry_at)

        collection_enabled_now = d.pop("collection_enabled_now", UNSET)

        _counts = d.pop("counts", UNSET)
        counts: PostgresPromotionTimelineSQLStateCounts | Unset
        if isinstance(_counts, Unset):
            counts = UNSET
        else:
            counts = PostgresPromotionTimelineSQLStateCounts.from_dict(_counts)

        postgres_promotion_timeline_error_window = cls(
            status=status,
            code=code,
            from_=from_,
            until=until,
            retry_at=retry_at,
            collection_enabled_now=collection_enabled_now,
            counts=counts,
        )

        postgres_promotion_timeline_error_window.additional_properties = d
        return postgres_promotion_timeline_error_window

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
