from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.postgres_restore_switch_check_current_target import (
    PostgresRestoreSwitchCheckCurrentTarget,
    check_postgres_restore_switch_check_current_target,
)
from ..models.postgres_restore_switch_check_status import (
    PostgresRestoreSwitchCheckStatus,
    check_postgres_restore_switch_check_status,
)
from ..types import UNSET, Unset

T = TypeVar("T", bound="PostgresRestoreSwitchCheck")


@_attrs_define
class PostgresRestoreSwitchCheck:
    """Freshness verdict for the latest recorded application verification probe."""

    passed: bool
    status: PostgresRestoreSwitchCheckStatus
    code: str
    detail: str
    next_action: str
    evaluated_at: datetime.datetime
    max_age_seconds: float
    evidence_attempt_id: UUID | Unset = UNSET
    evidence_age_seconds: float | Unset = UNSET
    require_current: bool | Unset = UNSET
    """Included when the request requires a current target."""
    current_target: PostgresRestoreSwitchCheckCurrentTarget | Unset = UNSET
    """Current target observation. not_checked means the recorded evidence blocked the gate first."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        passed = self.passed

        status: str = self.status

        code = self.code

        detail = self.detail

        next_action = self.next_action

        evaluated_at = self.evaluated_at.isoformat()

        max_age_seconds = self.max_age_seconds

        evidence_attempt_id: str | Unset = UNSET
        if not isinstance(self.evidence_attempt_id, Unset):
            evidence_attempt_id = str(self.evidence_attempt_id)

        evidence_age_seconds = self.evidence_age_seconds

        require_current = self.require_current

        current_target: str | Unset = UNSET
        if not isinstance(self.current_target, Unset):
            current_target = self.current_target

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "passed": passed,
                "status": status,
                "code": code,
                "detail": detail,
                "next_action": next_action,
                "evaluated_at": evaluated_at,
                "max_age_seconds": max_age_seconds,
            }
        )
        if evidence_attempt_id is not UNSET:
            field_dict["evidence_attempt_id"] = evidence_attempt_id
        if evidence_age_seconds is not UNSET:
            field_dict["evidence_age_seconds"] = evidence_age_seconds
        if require_current is not UNSET:
            field_dict["require_current"] = require_current
        if current_target is not UNSET:
            field_dict["current_target"] = current_target

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        passed = d.pop("passed")

        status = check_postgres_restore_switch_check_status(d.pop("status"))

        code = d.pop("code")

        detail = d.pop("detail")

        next_action = d.pop("next_action")

        evaluated_at = datetime.datetime.fromisoformat(d.pop("evaluated_at"))

        max_age_seconds = d.pop("max_age_seconds")

        _evidence_attempt_id = d.pop("evidence_attempt_id", UNSET)
        evidence_attempt_id: UUID | Unset
        if isinstance(_evidence_attempt_id, Unset):
            evidence_attempt_id = UNSET
        else:
            evidence_attempt_id = UUID(_evidence_attempt_id)

        evidence_age_seconds = d.pop("evidence_age_seconds", UNSET)

        require_current = d.pop("require_current", UNSET)

        _current_target = d.pop("current_target", UNSET)
        current_target: PostgresRestoreSwitchCheckCurrentTarget | Unset
        if isinstance(_current_target, Unset):
            current_target = UNSET
        else:
            current_target = check_postgres_restore_switch_check_current_target(_current_target)

        postgres_restore_switch_check = cls(
            passed=passed,
            status=status,
            code=code,
            detail=detail,
            next_action=next_action,
            evaluated_at=evaluated_at,
            max_age_seconds=max_age_seconds,
            evidence_attempt_id=evidence_attempt_id,
            evidence_age_seconds=evidence_age_seconds,
            require_current=require_current,
            current_target=current_target,
        )

        postgres_restore_switch_check.additional_properties = d
        return postgres_restore_switch_check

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
