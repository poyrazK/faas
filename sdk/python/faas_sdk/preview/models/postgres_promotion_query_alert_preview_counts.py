from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

T = TypeVar("T", bound="PostgresPromotionQueryAlertPreviewCounts")


@_attrs_define
class PostgresPromotionQueryAlertPreviewCounts:
    """Counts of matching, non-matching and inconclusive comparisons in the alert preview."""

    evaluated: int
    comparable: int
    insufficient_evidence: int
    baseline_eligible: int
    proposed_eligible: int
    newly_eligible: int
    no_longer_eligible: int
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        evaluated = self.evaluated

        comparable = self.comparable

        insufficient_evidence = self.insufficient_evidence

        baseline_eligible = self.baseline_eligible

        proposed_eligible = self.proposed_eligible

        newly_eligible = self.newly_eligible

        no_longer_eligible = self.no_longer_eligible

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "evaluated": evaluated,
                "comparable": comparable,
                "insufficient_evidence": insufficient_evidence,
                "baseline_eligible": baseline_eligible,
                "proposed_eligible": proposed_eligible,
                "newly_eligible": newly_eligible,
                "no_longer_eligible": no_longer_eligible,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        evaluated = d.pop("evaluated")

        comparable = d.pop("comparable")

        insufficient_evidence = d.pop("insufficient_evidence")

        baseline_eligible = d.pop("baseline_eligible")

        proposed_eligible = d.pop("proposed_eligible")

        newly_eligible = d.pop("newly_eligible")

        no_longer_eligible = d.pop("no_longer_eligible")

        postgres_promotion_query_alert_preview_counts = cls(
            evaluated=evaluated,
            comparable=comparable,
            insufficient_evidence=insufficient_evidence,
            baseline_eligible=baseline_eligible,
            proposed_eligible=proposed_eligible,
            newly_eligible=newly_eligible,
            no_longer_eligible=no_longer_eligible,
        )

        postgres_promotion_query_alert_preview_counts.additional_properties = d
        return postgres_promotion_query_alert_preview_counts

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
