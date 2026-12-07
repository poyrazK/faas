from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.postgres_promotion_verification_status import (
    PostgresPromotionVerificationStatus,
    check_postgres_promotion_verification_status,
)
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.postgres_promotion_query_alert_thresholds import PostgresPromotionQueryAlertThresholds
    from ..models.postgres_promotion_query_incident_call import PostgresPromotionQueryIncidentCall
    from ..models.postgres_promotion_verification_explanation import PostgresPromotionVerificationExplanation


T = TypeVar("T", bound="PostgresPromotionVerification")


@_attrs_define
class PostgresPromotionVerification:
    """The PostgreSQL evidence and readiness verdict for verifying a specific promoted release."""

    promotion_id: UUID
    project_id: UUID
    project: str
    environment_id: UUID
    environment: str
    from_environment: str
    status: PostgresPromotionVerificationStatus
    code: str
    thresholds: PostgresPromotionQueryAlertThresholds
    """The latency and execution-time thresholds used to detect a query regression."""
    checked_at: datetime.datetime
    previous_release_id: UUID | Unset = UNSET
    target_release_id: UUID | Unset = UNSET
    database_id: UUID | Unset = UNSET
    retry_at: datetime.datetime | Unset = UNSET
    captured_at: datetime.datetime | Unset = UNSET
    expires_at: datetime.datetime | Unset = UNSET
    follow_up: PostgresPromotionQueryIncidentCall | Unset = UNSET
    """A read-only tool call to review retained PostgreSQL query regression evidence."""
    explanation: PostgresPromotionVerificationExplanation | Unset = UNSET
    """A reason and any threshold that contributed to the release verification verdict."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        promotion_id = str(self.promotion_id)

        project_id = str(self.project_id)

        project = self.project

        environment_id = str(self.environment_id)

        environment = self.environment

        from_environment = self.from_environment

        status: str = self.status

        code = self.code

        thresholds = self.thresholds.to_dict()

        checked_at = self.checked_at.isoformat()

        previous_release_id: str | Unset = UNSET
        if not isinstance(self.previous_release_id, Unset):
            previous_release_id = str(self.previous_release_id)

        target_release_id: str | Unset = UNSET
        if not isinstance(self.target_release_id, Unset):
            target_release_id = str(self.target_release_id)

        database_id: str | Unset = UNSET
        if not isinstance(self.database_id, Unset):
            database_id = str(self.database_id)

        retry_at: str | Unset = UNSET
        if not isinstance(self.retry_at, Unset):
            retry_at = self.retry_at.isoformat()

        captured_at: str | Unset = UNSET
        if not isinstance(self.captured_at, Unset):
            captured_at = self.captured_at.isoformat()

        expires_at: str | Unset = UNSET
        if not isinstance(self.expires_at, Unset):
            expires_at = self.expires_at.isoformat()

        follow_up: dict[str, Any] | Unset = UNSET
        if not isinstance(self.follow_up, Unset):
            follow_up = self.follow_up.to_dict()

        explanation: dict[str, Any] | Unset = UNSET
        if not isinstance(self.explanation, Unset):
            explanation = self.explanation.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "promotion_id": promotion_id,
                "project_id": project_id,
                "project": project,
                "environment_id": environment_id,
                "environment": environment,
                "from_environment": from_environment,
                "status": status,
                "code": code,
                "thresholds": thresholds,
                "checked_at": checked_at,
            }
        )
        if previous_release_id is not UNSET:
            field_dict["previous_release_id"] = previous_release_id
        if target_release_id is not UNSET:
            field_dict["target_release_id"] = target_release_id
        if database_id is not UNSET:
            field_dict["database_id"] = database_id
        if retry_at is not UNSET:
            field_dict["retry_at"] = retry_at
        if captured_at is not UNSET:
            field_dict["captured_at"] = captured_at
        if expires_at is not UNSET:
            field_dict["expires_at"] = expires_at
        if follow_up is not UNSET:
            field_dict["follow_up"] = follow_up
        if explanation is not UNSET:
            field_dict["explanation"] = explanation

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.postgres_promotion_query_alert_thresholds import PostgresPromotionQueryAlertThresholds
        from ..models.postgres_promotion_query_incident_call import PostgresPromotionQueryIncidentCall
        from ..models.postgres_promotion_verification_explanation import PostgresPromotionVerificationExplanation

        d = dict(src_dict)
        promotion_id = UUID(d.pop("promotion_id"))

        project_id = UUID(d.pop("project_id"))

        project = d.pop("project")

        environment_id = UUID(d.pop("environment_id"))

        environment = d.pop("environment")

        from_environment = d.pop("from_environment")

        status = check_postgres_promotion_verification_status(d.pop("status"))

        code = d.pop("code")

        thresholds = PostgresPromotionQueryAlertThresholds.from_dict(d.pop("thresholds"))

        checked_at = datetime.datetime.fromisoformat(d.pop("checked_at"))

        _previous_release_id = d.pop("previous_release_id", UNSET)
        previous_release_id: UUID | Unset
        if isinstance(_previous_release_id, Unset):
            previous_release_id = UNSET
        else:
            previous_release_id = UUID(_previous_release_id)

        _target_release_id = d.pop("target_release_id", UNSET)
        target_release_id: UUID | Unset
        if isinstance(_target_release_id, Unset):
            target_release_id = UNSET
        else:
            target_release_id = UUID(_target_release_id)

        _database_id = d.pop("database_id", UNSET)
        database_id: UUID | Unset
        if isinstance(_database_id, Unset):
            database_id = UNSET
        else:
            database_id = UUID(_database_id)

        _retry_at = d.pop("retry_at", UNSET)
        retry_at: datetime.datetime | Unset
        if isinstance(_retry_at, Unset):
            retry_at = UNSET
        else:
            retry_at = datetime.datetime.fromisoformat(_retry_at)

        _captured_at = d.pop("captured_at", UNSET)
        captured_at: datetime.datetime | Unset
        if isinstance(_captured_at, Unset):
            captured_at = UNSET
        else:
            captured_at = datetime.datetime.fromisoformat(_captured_at)

        _expires_at = d.pop("expires_at", UNSET)
        expires_at: datetime.datetime | Unset
        if isinstance(_expires_at, Unset):
            expires_at = UNSET
        else:
            expires_at = datetime.datetime.fromisoformat(_expires_at)

        _follow_up = d.pop("follow_up", UNSET)
        follow_up: PostgresPromotionQueryIncidentCall | Unset
        if isinstance(_follow_up, Unset):
            follow_up = UNSET
        else:
            follow_up = PostgresPromotionQueryIncidentCall.from_dict(_follow_up)

        _explanation = d.pop("explanation", UNSET)
        explanation: PostgresPromotionVerificationExplanation | Unset
        if isinstance(_explanation, Unset):
            explanation = UNSET
        else:
            explanation = PostgresPromotionVerificationExplanation.from_dict(_explanation)

        postgres_promotion_verification = cls(
            promotion_id=promotion_id,
            project_id=project_id,
            project=project,
            environment_id=environment_id,
            environment=environment,
            from_environment=from_environment,
            status=status,
            code=code,
            thresholds=thresholds,
            checked_at=checked_at,
            previous_release_id=previous_release_id,
            target_release_id=target_release_id,
            database_id=database_id,
            retry_at=retry_at,
            captured_at=captured_at,
            expires_at=expires_at,
            follow_up=follow_up,
            explanation=explanation,
        )

        postgres_promotion_verification.additional_properties = d
        return postgres_promotion_verification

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
