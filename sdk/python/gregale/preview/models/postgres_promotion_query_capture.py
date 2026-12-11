from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.postgres_promotion_query_capture_status import (
    PostgresPromotionQueryCaptureStatus,
    check_postgres_promotion_query_capture_status,
)
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.postgres_promotion_query_impact import PostgresPromotionQueryImpact
    from ..models.postgres_promotion_query_notification import PostgresPromotionQueryNotification


T = TypeVar("T", bound="PostgresPromotionQueryCapture")


@_attrs_define
class PostgresPromotionQueryCapture:
    """Historical database-wide query evidence saved for one exact promotion. Available with account-wide PostgreSQL read
    access until expires_at.

    """

    promotion_id: UUID
    environment_id: UUID
    database_id: UUID
    app_id: UUID
    previous_release_id: UUID
    target_release_id: UUID
    status: PostgresPromotionQueryCaptureStatus
    ready_at: datetime.datetime
    expires_at: datetime.datetime
    captured_at: datetime.datetime | Unset = UNSET
    regression_notification: PostgresPromotionQueryNotification | Unset = UNSET
    """Decision or delivery status for the opted-in promotion regression webhook."""
    result: PostgresPromotionQueryImpact | Unset = UNSET
    """The observed query change between the preceding and promoted releases."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        promotion_id = str(self.promotion_id)

        environment_id = str(self.environment_id)

        database_id = str(self.database_id)

        app_id = str(self.app_id)

        previous_release_id = str(self.previous_release_id)

        target_release_id = str(self.target_release_id)

        status: str = self.status

        ready_at = self.ready_at.isoformat()

        expires_at = self.expires_at.isoformat()

        captured_at: str | Unset = UNSET
        if not isinstance(self.captured_at, Unset):
            captured_at = self.captured_at.isoformat()

        regression_notification: dict[str, Any] | Unset = UNSET
        if not isinstance(self.regression_notification, Unset):
            regression_notification = self.regression_notification.to_dict()

        result: dict[str, Any] | Unset = UNSET
        if not isinstance(self.result, Unset):
            result = self.result.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "promotion_id": promotion_id,
                "environment_id": environment_id,
                "database_id": database_id,
                "app_id": app_id,
                "previous_release_id": previous_release_id,
                "target_release_id": target_release_id,
                "status": status,
                "ready_at": ready_at,
                "expires_at": expires_at,
            }
        )
        if captured_at is not UNSET:
            field_dict["captured_at"] = captured_at
        if regression_notification is not UNSET:
            field_dict["regression_notification"] = regression_notification
        if result is not UNSET:
            field_dict["result"] = result

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.postgres_promotion_query_impact import PostgresPromotionQueryImpact
        from ..models.postgres_promotion_query_notification import PostgresPromotionQueryNotification

        d = dict(src_dict)
        promotion_id = UUID(d.pop("promotion_id"))

        environment_id = UUID(d.pop("environment_id"))

        database_id = UUID(d.pop("database_id"))

        app_id = UUID(d.pop("app_id"))

        previous_release_id = UUID(d.pop("previous_release_id"))

        target_release_id = UUID(d.pop("target_release_id"))

        status = check_postgres_promotion_query_capture_status(d.pop("status"))

        ready_at = datetime.datetime.fromisoformat(d.pop("ready_at"))

        expires_at = datetime.datetime.fromisoformat(d.pop("expires_at"))

        _captured_at = d.pop("captured_at", UNSET)
        captured_at: datetime.datetime | Unset
        if isinstance(_captured_at, Unset):
            captured_at = UNSET
        else:
            captured_at = datetime.datetime.fromisoformat(_captured_at)

        _regression_notification = d.pop("regression_notification", UNSET)
        regression_notification: PostgresPromotionQueryNotification | Unset
        if isinstance(_regression_notification, Unset):
            regression_notification = UNSET
        else:
            regression_notification = PostgresPromotionQueryNotification.from_dict(_regression_notification)

        _result = d.pop("result", UNSET)
        result: PostgresPromotionQueryImpact | Unset
        if isinstance(_result, Unset):
            result = UNSET
        else:
            result = PostgresPromotionQueryImpact.from_dict(_result)

        postgres_promotion_query_capture = cls(
            promotion_id=promotion_id,
            environment_id=environment_id,
            database_id=database_id,
            app_id=app_id,
            previous_release_id=previous_release_id,
            target_release_id=target_release_id,
            status=status,
            ready_at=ready_at,
            expires_at=expires_at,
            captured_at=captured_at,
            regression_notification=regression_notification,
            result=result,
        )

        postgres_promotion_query_capture.additional_properties = d
        return postgres_promotion_query_capture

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
