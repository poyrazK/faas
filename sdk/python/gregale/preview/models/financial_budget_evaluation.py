from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar, cast

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.financial_budget_meter_amount import FinancialBudgetMeterAmount


T = TypeVar("T", bound="FinancialBudgetEvaluation")


@_attrs_define
class FinancialBudgetEvaluation:
    """Retained evidence boundary; an absent known_millicents means evaluation unavailable, never zero. Partial known costs
    can trigger labelled notifications; stale observations cannot create new alerts.

    """

    period_start: datetime.datetime
    period_end: datetime.datetime
    as_of: datetime.datetime
    evaluated_at: datetime.datetime
    evidence_through_id: int
    coverage_complete: bool
    fresh: bool
    reasons: list[str]
    known_millicents: int | Unset = UNSET
    projectable: bool | Unset = UNSET
    """Every selected meter was sampled enough to project the month: complete coverage, or at least 99% of the
    elapsed minutes with the last hour complete. Projected-overrun alerts need it."""
    projected_millicents: int | Unset = UNSET
    """Month-end amount at the current run rate: an estimate, not an invoice. Absent, with projection_reason, when
    a selected meter has no forecast or the evidence is incomplete or stale."""
    projection_reason: str | Unset = UNSET
    """Why no projection is available, for example compute:insufficient_history (less than a day of evidence) or
    incomplete_evidence."""
    meters: list[FinancialBudgetMeterAmount] | Unset = UNSET
    """known_millicents split by meter, when the budget selects more than one."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        period_start = self.period_start.isoformat()

        period_end = self.period_end.isoformat()

        as_of = self.as_of.isoformat()

        evaluated_at = self.evaluated_at.isoformat()

        evidence_through_id = self.evidence_through_id

        coverage_complete = self.coverage_complete

        fresh = self.fresh

        reasons = self.reasons

        known_millicents = self.known_millicents

        projectable = self.projectable

        projected_millicents = self.projected_millicents

        projection_reason = self.projection_reason

        meters: list[dict[str, Any]] | Unset = UNSET
        if not isinstance(self.meters, Unset):
            meters = []
            for meters_item_data in self.meters:
                meters_item = meters_item_data.to_dict()
                meters.append(meters_item)

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "period_start": period_start,
                "period_end": period_end,
                "as_of": as_of,
                "evaluated_at": evaluated_at,
                "evidence_through_id": evidence_through_id,
                "coverage_complete": coverage_complete,
                "fresh": fresh,
                "reasons": reasons,
            }
        )
        if known_millicents is not UNSET:
            field_dict["known_millicents"] = known_millicents
        if projectable is not UNSET:
            field_dict["projectable"] = projectable
        if projected_millicents is not UNSET:
            field_dict["projected_millicents"] = projected_millicents
        if projection_reason is not UNSET:
            field_dict["projection_reason"] = projection_reason
        if meters is not UNSET:
            field_dict["meters"] = meters

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.financial_budget_meter_amount import FinancialBudgetMeterAmount

        d = dict(src_dict)
        period_start = datetime.datetime.fromisoformat(d.pop("period_start"))

        period_end = datetime.datetime.fromisoformat(d.pop("period_end"))

        as_of = datetime.datetime.fromisoformat(d.pop("as_of"))

        evaluated_at = datetime.datetime.fromisoformat(d.pop("evaluated_at"))

        evidence_through_id = d.pop("evidence_through_id")

        coverage_complete = d.pop("coverage_complete")

        fresh = d.pop("fresh")

        reasons = cast(list[str], d.pop("reasons"))

        known_millicents = d.pop("known_millicents", UNSET)

        projectable = d.pop("projectable", UNSET)

        projected_millicents = d.pop("projected_millicents", UNSET)

        projection_reason = d.pop("projection_reason", UNSET)

        _meters = d.pop("meters", UNSET)
        meters: list[FinancialBudgetMeterAmount] | Unset = UNSET
        if _meters is not UNSET:
            meters = []
            for meters_item_data in _meters:
                meters_item = FinancialBudgetMeterAmount.from_dict(meters_item_data)

                meters.append(meters_item)

        financial_budget_evaluation = cls(
            period_start=period_start,
            period_end=period_end,
            as_of=as_of,
            evaluated_at=evaluated_at,
            evidence_through_id=evidence_through_id,
            coverage_complete=coverage_complete,
            fresh=fresh,
            reasons=reasons,
            known_millicents=known_millicents,
            projectable=projectable,
            projected_millicents=projected_millicents,
            projection_reason=projection_reason,
            meters=meters,
        )

        financial_budget_evaluation.additional_properties = d
        return financial_budget_evaluation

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
