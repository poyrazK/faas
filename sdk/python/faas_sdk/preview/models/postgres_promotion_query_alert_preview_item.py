from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.postgres_promotion_query_alert_preview_item_baseline_verdict import (
    PostgresPromotionQueryAlertPreviewItemBaselineVerdict,
    check_postgres_promotion_query_alert_preview_item_baseline_verdict,
)
from ..models.postgres_promotion_query_alert_preview_item_change import (
    PostgresPromotionQueryAlertPreviewItemChange,
    check_postgres_promotion_query_alert_preview_item_change,
)
from ..models.postgres_promotion_query_alert_preview_item_proposed_verdict import (
    PostgresPromotionQueryAlertPreviewItemProposedVerdict,
    check_postgres_promotion_query_alert_preview_item_proposed_verdict,
)
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.postgres_promotion_query_incident_call import PostgresPromotionQueryIncidentCall


T = TypeVar("T", bound="PostgresPromotionQueryAlertPreviewItem")


@_attrs_define
class PostgresPromotionQueryAlertPreviewItem:
    """One promotion's comparison and predicted alert decision."""

    promotion_id: UUID
    completed_at: datetime.datetime
    baseline_verdict: PostgresPromotionQueryAlertPreviewItemBaselineVerdict
    proposed_verdict: PostgresPromotionQueryAlertPreviewItemProposedVerdict
    change: PostgresPromotionQueryAlertPreviewItemChange
    comparison_code: str | Unset = UNSET
    follow_up: PostgresPromotionQueryIncidentCall | Unset = UNSET
    """A read-only tool call to review retained PostgreSQL query regression evidence."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        promotion_id = str(self.promotion_id)

        completed_at = self.completed_at.isoformat()

        baseline_verdict: str = self.baseline_verdict

        proposed_verdict: str = self.proposed_verdict

        change: str = self.change

        comparison_code = self.comparison_code

        follow_up: dict[str, Any] | Unset = UNSET
        if not isinstance(self.follow_up, Unset):
            follow_up = self.follow_up.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "promotion_id": promotion_id,
                "completed_at": completed_at,
                "baseline_verdict": baseline_verdict,
                "proposed_verdict": proposed_verdict,
                "change": change,
            }
        )
        if comparison_code is not UNSET:
            field_dict["comparison_code"] = comparison_code
        if follow_up is not UNSET:
            field_dict["follow_up"] = follow_up

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.postgres_promotion_query_incident_call import PostgresPromotionQueryIncidentCall

        d = dict(src_dict)
        promotion_id = UUID(d.pop("promotion_id"))

        completed_at = datetime.datetime.fromisoformat(d.pop("completed_at"))

        baseline_verdict = check_postgres_promotion_query_alert_preview_item_baseline_verdict(d.pop("baseline_verdict"))

        proposed_verdict = check_postgres_promotion_query_alert_preview_item_proposed_verdict(d.pop("proposed_verdict"))

        change = check_postgres_promotion_query_alert_preview_item_change(d.pop("change"))

        comparison_code = d.pop("comparison_code", UNSET)

        _follow_up = d.pop("follow_up", UNSET)
        follow_up: PostgresPromotionQueryIncidentCall | Unset
        if isinstance(_follow_up, Unset):
            follow_up = UNSET
        else:
            follow_up = PostgresPromotionQueryIncidentCall.from_dict(_follow_up)

        postgres_promotion_query_alert_preview_item = cls(
            promotion_id=promotion_id,
            completed_at=completed_at,
            baseline_verdict=baseline_verdict,
            proposed_verdict=proposed_verdict,
            change=change,
            comparison_code=comparison_code,
            follow_up=follow_up,
        )

        postgres_promotion_query_alert_preview_item.additional_properties = d
        return postgres_promotion_query_alert_preview_item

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
