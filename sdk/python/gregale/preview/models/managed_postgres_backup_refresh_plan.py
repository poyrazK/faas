from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

T = TypeVar("T", bound="ManagedPostgresBackupRefreshPlan")


@_attrs_define
class ManagedPostgresBackupRefreshPlan:
    """A review of the schedule and destination that an on-demand backup would use."""

    database_id: UUID
    bucket_app_id: UUID
    bucket_id: UUID
    daily_at_utc: str
    next_run_at: datetime.datetime
    plan_digest: str
    promotion_readiness_notice: str | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        database_id = str(self.database_id)

        bucket_app_id = str(self.bucket_app_id)

        bucket_id = str(self.bucket_id)

        daily_at_utc = self.daily_at_utc

        next_run_at = self.next_run_at.isoformat()

        plan_digest = self.plan_digest

        promotion_readiness_notice = self.promotion_readiness_notice

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "database_id": database_id,
                "bucket_app_id": bucket_app_id,
                "bucket_id": bucket_id,
                "daily_at_utc": daily_at_utc,
                "next_run_at": next_run_at,
                "plan_digest": plan_digest,
            }
        )
        if promotion_readiness_notice is not UNSET:
            field_dict["promotion_readiness_notice"] = promotion_readiness_notice

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        database_id = UUID(d.pop("database_id"))

        bucket_app_id = UUID(d.pop("bucket_app_id"))

        bucket_id = UUID(d.pop("bucket_id"))

        daily_at_utc = d.pop("daily_at_utc")

        next_run_at = datetime.datetime.fromisoformat(d.pop("next_run_at"))

        plan_digest = d.pop("plan_digest")

        promotion_readiness_notice = d.pop("promotion_readiness_notice", UNSET)

        managed_postgres_backup_refresh_plan = cls(
            database_id=database_id,
            bucket_app_id=bucket_app_id,
            bucket_id=bucket_id,
            daily_at_utc=daily_at_utc,
            next_run_at=next_run_at,
            plan_digest=plan_digest,
            promotion_readiness_notice=promotion_readiness_notice,
        )

        managed_postgres_backup_refresh_plan.additional_properties = d
        return managed_postgres_backup_refresh_plan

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
