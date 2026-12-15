from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define

T = TypeVar("T", bound="StartManagedPostgresBackupRefreshRequest")


@_attrs_define
class StartManagedPostgresBackupRefreshRequest:
    """The reviewed digest that authorizes a specific on-demand backup."""

    plan_digest: str
    """Exact digest of the approved schedule and destination."""

    def to_dict(self) -> dict[str, Any]:
        plan_digest = self.plan_digest

        field_dict: dict[str, Any] = {}

        field_dict.update(
            {
                "plan_digest": plan_digest,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        plan_digest = d.pop("plan_digest")

        start_managed_postgres_backup_refresh_request = cls(
            plan_digest=plan_digest,
        )

        return start_managed_postgres_backup_refresh_request
