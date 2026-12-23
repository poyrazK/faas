from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.postgres_app_rehearsal_admission_status import (
    PostgresAppRehearsalAdmissionStatus,
    check_postgres_app_rehearsal_admission_status,
)
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.postgres_app_rehearsal_app_capacity import PostgresAppRehearsalAppCapacity


T = TypeVar("T", bound="PostgresAppRehearsalAdmission")


@_attrs_define
class PostgresAppRehearsalAdmission:
    """Readiness verdict for starting a PostgreSQL recovery rehearsal with an isolated app."""

    status: PostgresAppRehearsalAdmissionStatus
    code: str
    detail: str
    next_action: str
    checked_at: datetime.datetime
    app_capacity: PostgresAppRehearsalAppCapacity | Unset = UNSET
    """Used and available app capacity when computing rehearsal admission for the restored copy."""
    runtime_config_fingerprint: str | Unset = UNSET
    """Fingerprint of the serving deployment's effective runtime configuration. Present when the rehearsal is ready
    for approval."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        status: str = self.status

        code = self.code

        detail = self.detail

        next_action = self.next_action

        checked_at = self.checked_at.isoformat()

        app_capacity: dict[str, Any] | Unset = UNSET
        if not isinstance(self.app_capacity, Unset):
            app_capacity = self.app_capacity.to_dict()

        runtime_config_fingerprint = self.runtime_config_fingerprint

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "status": status,
                "code": code,
                "detail": detail,
                "next_action": next_action,
                "checked_at": checked_at,
            }
        )
        if app_capacity is not UNSET:
            field_dict["app_capacity"] = app_capacity
        if runtime_config_fingerprint is not UNSET:
            field_dict["runtime_config_fingerprint"] = runtime_config_fingerprint

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.postgres_app_rehearsal_app_capacity import PostgresAppRehearsalAppCapacity

        d = dict(src_dict)
        status = check_postgres_app_rehearsal_admission_status(d.pop("status"))

        code = d.pop("code")

        detail = d.pop("detail")

        next_action = d.pop("next_action")

        checked_at = datetime.datetime.fromisoformat(d.pop("checked_at"))

        _app_capacity = d.pop("app_capacity", UNSET)
        app_capacity: PostgresAppRehearsalAppCapacity | Unset
        if isinstance(_app_capacity, Unset):
            app_capacity = UNSET
        else:
            app_capacity = PostgresAppRehearsalAppCapacity.from_dict(_app_capacity)

        runtime_config_fingerprint = d.pop("runtime_config_fingerprint", UNSET)

        postgres_app_rehearsal_admission = cls(
            status=status,
            code=code,
            detail=detail,
            next_action=next_action,
            checked_at=checked_at,
            app_capacity=app_capacity,
            runtime_config_fingerprint=runtime_config_fingerprint,
        )

        postgres_app_rehearsal_admission.additional_properties = d
        return postgres_app_rehearsal_admission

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
