from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.ai_comparison_state import AIComparisonState, check_ai_comparison_state
from ..models.ai_comparison_verdict import AIComparisonVerdict, check_ai_comparison_verdict
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.ai_comparison_excluded import AIComparisonExcluded
    from ..models.ai_comparison_pair import AIComparisonPair
    from ..models.ai_comparison_previews import AIComparisonPreviews
    from ..models.ai_comparison_target import AIComparisonTarget


T = TypeVar("T", bound="AIComparison")


@_attrs_define
class AIComparison:
    """A paired model comparison: plan, quote, progress and verdict."""

    target: int
    state: AIComparisonState
    baseline: AIComparisonTarget
    """Provider and model one side of a comparison runs on."""
    candidate: AIComparisonTarget
    """Provider and model one side of a comparison runs on."""
    judge: AIComparisonTarget
    """Provider and model one side of a comparison runs on."""
    scored: int
    losses: int
    spent_millicents: int
    id: UUID | Unset = UNSET
    previews: AIComparisonPreviews | Unset = UNSET
    eligible: list[UUID] | Unset = UNSET
    excluded: AIComparisonExcluded | Unset = UNSET
    quote: str | Unset = UNSET
    verdict: AIComparisonVerdict | Unset = UNSET
    reason: str | Unset = UNSET
    pairs: list[AIComparisonPair] | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        target = self.target

        state: str = self.state

        baseline = self.baseline.to_dict()

        candidate = self.candidate.to_dict()

        judge = self.judge.to_dict()

        scored = self.scored

        losses = self.losses

        spent_millicents = self.spent_millicents

        id: str | Unset = UNSET
        if not isinstance(self.id, Unset):
            id = str(self.id)

        previews: dict[str, Any] | Unset = UNSET
        if not isinstance(self.previews, Unset):
            previews = self.previews.to_dict()

        eligible: list[str] | Unset = UNSET
        if not isinstance(self.eligible, Unset):
            eligible = []
            for eligible_item_data in self.eligible:
                eligible_item = str(eligible_item_data)
                eligible.append(eligible_item)

        excluded: dict[str, Any] | Unset = UNSET
        if not isinstance(self.excluded, Unset):
            excluded = self.excluded.to_dict()

        quote = self.quote

        verdict: str | Unset = UNSET
        if not isinstance(self.verdict, Unset):
            verdict = self.verdict

        reason = self.reason

        pairs: list[dict[str, Any]] | Unset = UNSET
        if not isinstance(self.pairs, Unset):
            pairs = []
            for pairs_item_data in self.pairs:
                pairs_item = pairs_item_data.to_dict()
                pairs.append(pairs_item)

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "target": target,
                "state": state,
                "baseline": baseline,
                "candidate": candidate,
                "judge": judge,
                "scored": scored,
                "losses": losses,
                "spent_millicents": spent_millicents,
            }
        )
        if id is not UNSET:
            field_dict["id"] = id
        if previews is not UNSET:
            field_dict["previews"] = previews
        if eligible is not UNSET:
            field_dict["eligible"] = eligible
        if excluded is not UNSET:
            field_dict["excluded"] = excluded
        if quote is not UNSET:
            field_dict["quote"] = quote
        if verdict is not UNSET:
            field_dict["verdict"] = verdict
        if reason is not UNSET:
            field_dict["reason"] = reason
        if pairs is not UNSET:
            field_dict["pairs"] = pairs

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.ai_comparison_excluded import AIComparisonExcluded
        from ..models.ai_comparison_pair import AIComparisonPair
        from ..models.ai_comparison_previews import AIComparisonPreviews
        from ..models.ai_comparison_target import AIComparisonTarget

        d = dict(src_dict)
        target = d.pop("target")

        state = check_ai_comparison_state(d.pop("state"))

        baseline = AIComparisonTarget.from_dict(d.pop("baseline"))

        candidate = AIComparisonTarget.from_dict(d.pop("candidate"))

        judge = AIComparisonTarget.from_dict(d.pop("judge"))

        scored = d.pop("scored")

        losses = d.pop("losses")

        spent_millicents = d.pop("spent_millicents")

        _id = d.pop("id", UNSET)
        id: UUID | Unset
        if isinstance(_id, Unset):
            id = UNSET
        else:
            id = UUID(_id)

        _previews = d.pop("previews", UNSET)
        previews: AIComparisonPreviews | Unset
        if isinstance(_previews, Unset):
            previews = UNSET
        else:
            previews = AIComparisonPreviews.from_dict(_previews)

        _eligible = d.pop("eligible", UNSET)
        eligible: list[UUID] | Unset = UNSET
        if _eligible is not UNSET:
            eligible = []
            for eligible_item_data in _eligible:
                eligible_item = UUID(eligible_item_data)

                eligible.append(eligible_item)

        _excluded = d.pop("excluded", UNSET)
        excluded: AIComparisonExcluded | Unset
        if isinstance(_excluded, Unset):
            excluded = UNSET
        else:
            excluded = AIComparisonExcluded.from_dict(_excluded)

        quote = d.pop("quote", UNSET)

        _verdict = d.pop("verdict", UNSET)
        verdict: AIComparisonVerdict | Unset
        if isinstance(_verdict, Unset):
            verdict = UNSET
        else:
            verdict = check_ai_comparison_verdict(_verdict)

        reason = d.pop("reason", UNSET)

        _pairs = d.pop("pairs", UNSET)
        pairs: list[AIComparisonPair] | Unset = UNSET
        if _pairs is not UNSET:
            pairs = []
            for pairs_item_data in _pairs:
                pairs_item = AIComparisonPair.from_dict(pairs_item_data)

                pairs.append(pairs_item)

        ai_comparison = cls(
            target=target,
            state=state,
            baseline=baseline,
            candidate=candidate,
            judge=judge,
            scored=scored,
            losses=losses,
            spent_millicents=spent_millicents,
            id=id,
            previews=previews,
            eligible=eligible,
            excluded=excluded,
            quote=quote,
            verdict=verdict,
            reason=reason,
            pairs=pairs,
        )

        ai_comparison.additional_properties = d
        return ai_comparison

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
