from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.postgres_promotion_timeline_snapshot_status import (
    PostgresPromotionTimelineSnapshotStatus,
    check_postgres_promotion_timeline_snapshot_status,
)
from ..types import UNSET, Unset

T = TypeVar("T", bound="PostgresPromotionTimelineSnapshot")


@_attrs_define
class PostgresPromotionTimelineSnapshot:
    """The saved observation timestamp and result used by release verification."""

    status: PostgresPromotionTimelineSnapshotStatus
    code: str
    schema_version: int | Unset = UNSET
    saved_at: datetime.datetime | Unset = UNSET
    expires_at: datetime.datetime | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        status: str = self.status

        code = self.code

        schema_version = self.schema_version

        saved_at: str | Unset = UNSET
        if not isinstance(self.saved_at, Unset):
            saved_at = self.saved_at.isoformat()

        expires_at: str | Unset = UNSET
        if not isinstance(self.expires_at, Unset):
            expires_at = self.expires_at.isoformat()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "status": status,
                "code": code,
            }
        )
        if schema_version is not UNSET:
            field_dict["schema_version"] = schema_version
        if saved_at is not UNSET:
            field_dict["saved_at"] = saved_at
        if expires_at is not UNSET:
            field_dict["expires_at"] = expires_at

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        status = check_postgres_promotion_timeline_snapshot_status(d.pop("status"))

        code = d.pop("code")

        schema_version = d.pop("schema_version", UNSET)

        _saved_at = d.pop("saved_at", UNSET)
        saved_at: datetime.datetime | Unset
        if isinstance(_saved_at, Unset):
            saved_at = UNSET
        else:
            saved_at = datetime.datetime.fromisoformat(_saved_at)

        _expires_at = d.pop("expires_at", UNSET)
        expires_at: datetime.datetime | Unset
        if isinstance(_expires_at, Unset):
            expires_at = UNSET
        else:
            expires_at = datetime.datetime.fromisoformat(_expires_at)

        postgres_promotion_timeline_snapshot = cls(
            status=status,
            code=code,
            schema_version=schema_version,
            saved_at=saved_at,
            expires_at=expires_at,
        )

        postgres_promotion_timeline_snapshot.additional_properties = d
        return postgres_promotion_timeline_snapshot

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
