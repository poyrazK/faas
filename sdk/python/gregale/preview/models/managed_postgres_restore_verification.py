from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.managed_postgres_restore_verification_status import (
    ManagedPostgresRestoreVerificationStatus,
    check_managed_postgres_restore_verification_status,
)
from ..models.managed_postgres_restore_verification_target_state import (
    ManagedPostgresRestoreVerificationTargetState,
    check_managed_postgres_restore_verification_target_state,
)
from ..types import UNSET, Unset

T = TypeVar("T", bound="ManagedPostgresRestoreVerification")


@_attrs_define
class ManagedPostgresRestoreVerification:
    """Latest recorded provider lineage verification for a visible restore of the selected source's current data resource.
    Included in single-database reads. A verified result describes provider lineage. SQL checks are performed
    separately.

    """

    status: ManagedPostgresRestoreVerificationStatus
    code: str
    """Stable reason for the restore verification status."""
    detail: str
    """Explanation of the restore verification status."""
    point_in_time: datetime.datetime | Unset = UNSET
    """Restore point of the verified copy."""
    verified_at: datetime.datetime | Unset = UNSET
    """When provider lineage verification was first recorded."""
    target_database_id: str | Unset = UNSET
    """Gregale ID of the verified copy."""
    target_state: ManagedPostgresRestoreVerificationTargetState | Unset = UNSET
    """Current lifecycle state of the verified copy."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        status: str = self.status

        code = self.code

        detail = self.detail

        point_in_time: str | Unset = UNSET
        if not isinstance(self.point_in_time, Unset):
            point_in_time = self.point_in_time.isoformat()

        verified_at: str | Unset = UNSET
        if not isinstance(self.verified_at, Unset):
            verified_at = self.verified_at.isoformat()

        target_database_id = self.target_database_id

        target_state: str | Unset = UNSET
        if not isinstance(self.target_state, Unset):
            target_state = self.target_state

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "status": status,
                "code": code,
                "detail": detail,
            }
        )
        if point_in_time is not UNSET:
            field_dict["point_in_time"] = point_in_time
        if verified_at is not UNSET:
            field_dict["verified_at"] = verified_at
        if target_database_id is not UNSET:
            field_dict["target_database_id"] = target_database_id
        if target_state is not UNSET:
            field_dict["target_state"] = target_state

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        status = check_managed_postgres_restore_verification_status(d.pop("status"))

        code = d.pop("code")

        detail = d.pop("detail")

        _point_in_time = d.pop("point_in_time", UNSET)
        point_in_time: datetime.datetime | Unset
        if isinstance(_point_in_time, Unset):
            point_in_time = UNSET
        else:
            point_in_time = datetime.datetime.fromisoformat(_point_in_time)

        _verified_at = d.pop("verified_at", UNSET)
        verified_at: datetime.datetime | Unset
        if isinstance(_verified_at, Unset):
            verified_at = UNSET
        else:
            verified_at = datetime.datetime.fromisoformat(_verified_at)

        target_database_id = d.pop("target_database_id", UNSET)

        _target_state = d.pop("target_state", UNSET)
        target_state: ManagedPostgresRestoreVerificationTargetState | Unset
        if isinstance(_target_state, Unset):
            target_state = UNSET
        else:
            target_state = check_managed_postgres_restore_verification_target_state(_target_state)

        managed_postgres_restore_verification = cls(
            status=status,
            code=code,
            detail=detail,
            point_in_time=point_in_time,
            verified_at=verified_at,
            target_database_id=target_database_id,
            target_state=target_state,
        )

        managed_postgres_restore_verification.additional_properties = d
        return managed_postgres_restore_verification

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
