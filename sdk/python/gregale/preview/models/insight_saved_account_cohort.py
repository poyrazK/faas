from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.insight_saved_account_cohort_source import InsightSavedAccountCohortSource
    from ..models.retention_follow_up_progress import RetentionFollowUpProgress


T = TypeVar("T", bound="InsightSavedAccountCohort")


@_attrs_define
class InsightSavedAccountCohort:
    """Insight saved account cohort."""

    id: UUID
    name: str
    source: InsightSavedAccountCohortSource
    """Insight saved account cohort source."""
    captured_at: datetime.datetime
    accounts: int
    """Number of accounts captured at save time."""
    retention_follow_up_result: RetentionFollowUpProgress | Unset = UNSET
    """Retention follow up progress."""
    retention_alert_available: bool | Unset = UNSET
    """Whether the original retention alert can still be opened. Present for retention follow-ups with a scheduled
    closeout."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        id = str(self.id)

        name = self.name

        source = self.source.to_dict()

        captured_at = self.captured_at.isoformat()

        accounts = self.accounts

        retention_follow_up_result: dict[str, Any] | Unset = UNSET
        if not isinstance(self.retention_follow_up_result, Unset):
            retention_follow_up_result = self.retention_follow_up_result.to_dict()

        retention_alert_available = self.retention_alert_available

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "id": id,
                "name": name,
                "source": source,
                "captured_at": captured_at,
                "accounts": accounts,
            }
        )
        if retention_follow_up_result is not UNSET:
            field_dict["retention_follow_up_result"] = retention_follow_up_result
        if retention_alert_available is not UNSET:
            field_dict["retention_alert_available"] = retention_alert_available

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.insight_saved_account_cohort_source import InsightSavedAccountCohortSource
        from ..models.retention_follow_up_progress import RetentionFollowUpProgress

        d = dict(src_dict)
        id = UUID(d.pop("id"))

        name = d.pop("name")

        source = InsightSavedAccountCohortSource.from_dict(d.pop("source"))

        captured_at = datetime.datetime.fromisoformat(d.pop("captured_at"))

        accounts = d.pop("accounts")

        _retention_follow_up_result = d.pop("retention_follow_up_result", UNSET)
        retention_follow_up_result: RetentionFollowUpProgress | Unset
        if isinstance(_retention_follow_up_result, Unset):
            retention_follow_up_result = UNSET
        else:
            retention_follow_up_result = RetentionFollowUpProgress.from_dict(_retention_follow_up_result)

        retention_alert_available = d.pop("retention_alert_available", UNSET)

        insight_saved_account_cohort = cls(
            id=id,
            name=name,
            source=source,
            captured_at=captured_at,
            accounts=accounts,
            retention_follow_up_result=retention_follow_up_result,
            retention_alert_available=retention_alert_available,
        )

        insight_saved_account_cohort.additional_properties = d
        return insight_saved_account_cohort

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
