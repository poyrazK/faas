from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.postgres_restore_switch_probe_status import (
    PostgresRestoreSwitchProbeStatus,
    check_postgres_restore_switch_probe_status,
)
from ..types import UNSET, Unset

T = TypeVar("T", bound="PostgresRestoreSwitchProbe")


@_attrs_define
class PostgresRestoreSwitchProbe:
    """Result of verifying the restored binding and rehearsed HTTP response."""

    status: PostgresRestoreSwitchProbeStatus
    code: str
    """Machine-readable reason for the restore switch probe outcome."""
    detail: str
    next_action: str | Unset = UNSET
    """Stable follow-up action when verification cannot pass."""
    environment_key: str | Unset = UNSET
    checked_at: datetime.datetime | Unset = UNSET
    http_status: int | Unset = UNSET
    content_check: str | Unset = UNSET
    """Exact response digest comparison result."""
    target_fingerprint: str | Unset = UNSET
    """Opaque fingerprint of the configuration and restored binding observed by the probe."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        status: str = self.status

        code = self.code

        detail = self.detail

        next_action = self.next_action

        environment_key = self.environment_key

        checked_at: str | Unset = UNSET
        if not isinstance(self.checked_at, Unset):
            checked_at = self.checked_at.isoformat()

        http_status = self.http_status

        content_check = self.content_check

        target_fingerprint = self.target_fingerprint

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "status": status,
                "code": code,
                "detail": detail,
            }
        )
        if next_action is not UNSET:
            field_dict["next_action"] = next_action
        if environment_key is not UNSET:
            field_dict["environment_key"] = environment_key
        if checked_at is not UNSET:
            field_dict["checked_at"] = checked_at
        if http_status is not UNSET:
            field_dict["http_status"] = http_status
        if content_check is not UNSET:
            field_dict["content_check"] = content_check
        if target_fingerprint is not UNSET:
            field_dict["target_fingerprint"] = target_fingerprint

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        status = check_postgres_restore_switch_probe_status(d.pop("status"))

        code = d.pop("code")

        detail = d.pop("detail")

        next_action = d.pop("next_action", UNSET)

        environment_key = d.pop("environment_key", UNSET)

        _checked_at = d.pop("checked_at", UNSET)
        checked_at: datetime.datetime | Unset
        if isinstance(_checked_at, Unset):
            checked_at = UNSET
        else:
            checked_at = datetime.datetime.fromisoformat(_checked_at)

        http_status = d.pop("http_status", UNSET)

        content_check = d.pop("content_check", UNSET)

        target_fingerprint = d.pop("target_fingerprint", UNSET)

        postgres_restore_switch_probe = cls(
            status=status,
            code=code,
            detail=detail,
            next_action=next_action,
            environment_key=environment_key,
            checked_at=checked_at,
            http_status=http_status,
            content_check=content_check,
            target_fingerprint=target_fingerprint,
        )

        postgres_restore_switch_probe.additional_properties = d
        return postgres_restore_switch_probe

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
