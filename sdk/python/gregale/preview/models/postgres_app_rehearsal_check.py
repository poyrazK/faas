from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.postgres_app_rehearsal_check_status import (
    PostgresAppRehearsalCheckStatus,
    check_postgres_app_rehearsal_check_status,
)
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.postgres_app_rehearsal import PostgresAppRehearsal


T = TypeVar("T", bound="PostgresAppRehearsalCheck")


@_attrs_define
class PostgresAppRehearsalCheck:
    """Freshness and outcome of the latest rehearsal for the app's selected database binding."""

    app: str
    app_id: UUID
    scope: str
    source_database_id: UUID
    passed: bool
    status: PostgresAppRehearsalCheckStatus
    code: str
    detail: str
    next_action: str
    evaluated_at: datetime.datetime
    max_age_seconds: float
    project_id: UUID | Unset = UNSET
    environment_id: UUID | Unset = UNSET
    evidence_run_id: UUID | Unset = UNSET
    """Qualifying run ID when the check passes."""
    evidence_age_seconds: float | Unset = UNSET
    """Age of the latest completed HTTP evidence when known."""
    latest_attempt: PostgresAppRehearsal | Unset = UNSET
    """Lifecycle and evidence receipt for an isolated PostgreSQL app recovery rehearsal."""
    last_success: PostgresAppRehearsal | Unset = UNSET
    """Lifecycle and evidence receipt for an isolated PostgreSQL app recovery rehearsal."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        app = self.app

        app_id = str(self.app_id)

        scope = self.scope

        source_database_id = str(self.source_database_id)

        passed = self.passed

        status: str = self.status

        code = self.code

        detail = self.detail

        next_action = self.next_action

        evaluated_at = self.evaluated_at.isoformat()

        max_age_seconds = self.max_age_seconds

        project_id: str | Unset = UNSET
        if not isinstance(self.project_id, Unset):
            project_id = str(self.project_id)

        environment_id: str | Unset = UNSET
        if not isinstance(self.environment_id, Unset):
            environment_id = str(self.environment_id)

        evidence_run_id: str | Unset = UNSET
        if not isinstance(self.evidence_run_id, Unset):
            evidence_run_id = str(self.evidence_run_id)

        evidence_age_seconds = self.evidence_age_seconds

        latest_attempt: dict[str, Any] | Unset = UNSET
        if not isinstance(self.latest_attempt, Unset):
            latest_attempt = self.latest_attempt.to_dict()

        last_success: dict[str, Any] | Unset = UNSET
        if not isinstance(self.last_success, Unset):
            last_success = self.last_success.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "app": app,
                "app_id": app_id,
                "scope": scope,
                "source_database_id": source_database_id,
                "passed": passed,
                "status": status,
                "code": code,
                "detail": detail,
                "next_action": next_action,
                "evaluated_at": evaluated_at,
                "max_age_seconds": max_age_seconds,
            }
        )
        if project_id is not UNSET:
            field_dict["project_id"] = project_id
        if environment_id is not UNSET:
            field_dict["environment_id"] = environment_id
        if evidence_run_id is not UNSET:
            field_dict["evidence_run_id"] = evidence_run_id
        if evidence_age_seconds is not UNSET:
            field_dict["evidence_age_seconds"] = evidence_age_seconds
        if latest_attempt is not UNSET:
            field_dict["latest_attempt"] = latest_attempt
        if last_success is not UNSET:
            field_dict["last_success"] = last_success

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.postgres_app_rehearsal import PostgresAppRehearsal

        d = dict(src_dict)
        app = d.pop("app")

        app_id = UUID(d.pop("app_id"))

        scope = d.pop("scope")

        source_database_id = UUID(d.pop("source_database_id"))

        passed = d.pop("passed")

        status = check_postgres_app_rehearsal_check_status(d.pop("status"))

        code = d.pop("code")

        detail = d.pop("detail")

        next_action = d.pop("next_action")

        evaluated_at = datetime.datetime.fromisoformat(d.pop("evaluated_at"))

        max_age_seconds = d.pop("max_age_seconds")

        _project_id = d.pop("project_id", UNSET)
        project_id: UUID | Unset
        if isinstance(_project_id, Unset):
            project_id = UNSET
        else:
            project_id = UUID(_project_id)

        _environment_id = d.pop("environment_id", UNSET)
        environment_id: UUID | Unset
        if isinstance(_environment_id, Unset):
            environment_id = UNSET
        else:
            environment_id = UUID(_environment_id)

        _evidence_run_id = d.pop("evidence_run_id", UNSET)
        evidence_run_id: UUID | Unset
        if isinstance(_evidence_run_id, Unset):
            evidence_run_id = UNSET
        else:
            evidence_run_id = UUID(_evidence_run_id)

        evidence_age_seconds = d.pop("evidence_age_seconds", UNSET)

        _latest_attempt = d.pop("latest_attempt", UNSET)
        latest_attempt: PostgresAppRehearsal | Unset
        if isinstance(_latest_attempt, Unset):
            latest_attempt = UNSET
        else:
            latest_attempt = PostgresAppRehearsal.from_dict(_latest_attempt)

        _last_success = d.pop("last_success", UNSET)
        last_success: PostgresAppRehearsal | Unset
        if isinstance(_last_success, Unset):
            last_success = UNSET
        else:
            last_success = PostgresAppRehearsal.from_dict(_last_success)

        postgres_app_rehearsal_check = cls(
            app=app,
            app_id=app_id,
            scope=scope,
            source_database_id=source_database_id,
            passed=passed,
            status=status,
            code=code,
            detail=detail,
            next_action=next_action,
            evaluated_at=evaluated_at,
            max_age_seconds=max_age_seconds,
            project_id=project_id,
            environment_id=environment_id,
            evidence_run_id=evidence_run_id,
            evidence_age_seconds=evidence_age_seconds,
            latest_attempt=latest_attempt,
            last_success=last_success,
        )

        postgres_app_rehearsal_check.additional_properties = d
        return postgres_app_rehearsal_check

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
