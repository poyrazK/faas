from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.postgres_promotion_capture_history_item_comparison_outcome import (
    PostgresPromotionCaptureHistoryItemComparisonOutcome,
    check_postgres_promotion_capture_history_item_comparison_outcome,
)
from ..models.postgres_promotion_capture_history_item_status import (
    PostgresPromotionCaptureHistoryItemStatus,
    check_postgres_promotion_capture_history_item_status,
)
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.postgres_promotion_capture_timeline import PostgresPromotionCaptureTimeline
    from ..models.postgres_promotion_query_incident_call import PostgresPromotionQueryIncidentCall
    from ..models.postgres_promotion_query_notification import PostgresPromotionQueryNotification


T = TypeVar("T", bound="PostgresPromotionCaptureHistoryItem")


@_attrs_define
class PostgresPromotionCaptureHistoryItem:
    """Recorded PostgreSQL capture and delivery evidence for one promotion. Present when PostgreSQL history is requested."""

    status: PostgresPromotionCaptureHistoryItemStatus
    code: str
    comparison_outcome: PostgresPromotionCaptureHistoryItemComparisonOutcome | Unset = UNSET
    """Outcome from the retained comparison, independent of notification thresholds."""
    database_id: UUID | Unset = UNSET
    decided_at: datetime.datetime | Unset = UNSET
    retry_at: datetime.datetime | Unset = UNSET
    captured_at: datetime.datetime | Unset = UNSET
    expires_at: datetime.datetime | Unset = UNSET
    regression_notification: PostgresPromotionQueryNotification | Unset = UNSET
    """Decision or delivery status for the opted-in promotion regression webhook."""
    follow_up: PostgresPromotionQueryIncidentCall | Unset = UNSET
    """A read-only tool call to review retained PostgreSQL query regression evidence."""
    saved_timeline: PostgresPromotionCaptureTimeline | Unset = UNSET
    """Saved timeline availability for an exact promotion."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        status: str = self.status

        code = self.code

        comparison_outcome: str | Unset = UNSET
        if not isinstance(self.comparison_outcome, Unset):
            comparison_outcome = self.comparison_outcome

        database_id: str | Unset = UNSET
        if not isinstance(self.database_id, Unset):
            database_id = str(self.database_id)

        decided_at: str | Unset = UNSET
        if not isinstance(self.decided_at, Unset):
            decided_at = self.decided_at.isoformat()

        retry_at: str | Unset = UNSET
        if not isinstance(self.retry_at, Unset):
            retry_at = self.retry_at.isoformat()

        captured_at: str | Unset = UNSET
        if not isinstance(self.captured_at, Unset):
            captured_at = self.captured_at.isoformat()

        expires_at: str | Unset = UNSET
        if not isinstance(self.expires_at, Unset):
            expires_at = self.expires_at.isoformat()

        regression_notification: dict[str, Any] | Unset = UNSET
        if not isinstance(self.regression_notification, Unset):
            regression_notification = self.regression_notification.to_dict()

        follow_up: dict[str, Any] | Unset = UNSET
        if not isinstance(self.follow_up, Unset):
            follow_up = self.follow_up.to_dict()

        saved_timeline: dict[str, Any] | Unset = UNSET
        if not isinstance(self.saved_timeline, Unset):
            saved_timeline = self.saved_timeline.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "status": status,
                "code": code,
            }
        )
        if comparison_outcome is not UNSET:
            field_dict["comparison_outcome"] = comparison_outcome
        if database_id is not UNSET:
            field_dict["database_id"] = database_id
        if decided_at is not UNSET:
            field_dict["decided_at"] = decided_at
        if retry_at is not UNSET:
            field_dict["retry_at"] = retry_at
        if captured_at is not UNSET:
            field_dict["captured_at"] = captured_at
        if expires_at is not UNSET:
            field_dict["expires_at"] = expires_at
        if regression_notification is not UNSET:
            field_dict["regression_notification"] = regression_notification
        if follow_up is not UNSET:
            field_dict["follow_up"] = follow_up
        if saved_timeline is not UNSET:
            field_dict["saved_timeline"] = saved_timeline

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.postgres_promotion_capture_timeline import PostgresPromotionCaptureTimeline
        from ..models.postgres_promotion_query_incident_call import PostgresPromotionQueryIncidentCall
        from ..models.postgres_promotion_query_notification import PostgresPromotionQueryNotification

        d = dict(src_dict)
        status = check_postgres_promotion_capture_history_item_status(d.pop("status"))

        code = d.pop("code")

        _comparison_outcome = d.pop("comparison_outcome", UNSET)
        comparison_outcome: PostgresPromotionCaptureHistoryItemComparisonOutcome | Unset
        if isinstance(_comparison_outcome, Unset):
            comparison_outcome = UNSET
        else:
            comparison_outcome = check_postgres_promotion_capture_history_item_comparison_outcome(_comparison_outcome)

        _database_id = d.pop("database_id", UNSET)
        database_id: UUID | Unset
        if isinstance(_database_id, Unset):
            database_id = UNSET
        else:
            database_id = UUID(_database_id)

        _decided_at = d.pop("decided_at", UNSET)
        decided_at: datetime.datetime | Unset
        if isinstance(_decided_at, Unset):
            decided_at = UNSET
        else:
            decided_at = datetime.datetime.fromisoformat(_decided_at)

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

        _regression_notification = d.pop("regression_notification", UNSET)
        regression_notification: PostgresPromotionQueryNotification | Unset
        if isinstance(_regression_notification, Unset):
            regression_notification = UNSET
        else:
            regression_notification = PostgresPromotionQueryNotification.from_dict(_regression_notification)

        _follow_up = d.pop("follow_up", UNSET)
        follow_up: PostgresPromotionQueryIncidentCall | Unset
        if isinstance(_follow_up, Unset):
            follow_up = UNSET
        else:
            follow_up = PostgresPromotionQueryIncidentCall.from_dict(_follow_up)

        _saved_timeline = d.pop("saved_timeline", UNSET)
        saved_timeline: PostgresPromotionCaptureTimeline | Unset
        if isinstance(_saved_timeline, Unset):
            saved_timeline = UNSET
        else:
            saved_timeline = PostgresPromotionCaptureTimeline.from_dict(_saved_timeline)

        postgres_promotion_capture_history_item = cls(
            status=status,
            code=code,
            comparison_outcome=comparison_outcome,
            database_id=database_id,
            decided_at=decided_at,
            retry_at=retry_at,
            captured_at=captured_at,
            expires_at=expires_at,
            regression_notification=regression_notification,
            follow_up=follow_up,
            saved_timeline=saved_timeline,
        )

        postgres_promotion_capture_history_item.additional_properties = d
        return postgres_promotion_capture_history_item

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
