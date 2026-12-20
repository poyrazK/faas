from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

if TYPE_CHECKING:
    from ..models.ai_comparison_answer import AIComparisonAnswer


T = TypeVar("T", bound="AIComparisonPair")


@_attrs_define
class AIComparisonPair:
    """Baseline and candidate answers to one case with the judge's verdict."""

    id: str
    baseline: AIComparisonAnswer
    """One target's answer to a comparison case."""
    candidate: AIComparisonAnswer
    """One target's answer to a comparison case."""
    verdict: str
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        id = self.id

        baseline = self.baseline.to_dict()

        candidate = self.candidate.to_dict()

        verdict = self.verdict

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "id": id,
                "baseline": baseline,
                "candidate": candidate,
                "verdict": verdict,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.ai_comparison_answer import AIComparisonAnswer

        d = dict(src_dict)
        id = d.pop("id")

        baseline = AIComparisonAnswer.from_dict(d.pop("baseline"))

        candidate = AIComparisonAnswer.from_dict(d.pop("candidate"))

        verdict = d.pop("verdict")

        ai_comparison_pair = cls(
            id=id,
            baseline=baseline,
            candidate=candidate,
            verdict=verdict,
        )

        ai_comparison_pair.additional_properties = d
        return ai_comparison_pair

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
