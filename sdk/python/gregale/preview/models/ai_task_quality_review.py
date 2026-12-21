from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar, cast

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.ai_task_quality_projection_break_even_status import (
    AITaskQualityProjectionBreakEvenStatus,
    check_ai_task_quality_projection_break_even_status,
)
from ..models.ai_task_quality_review_action import AITaskQualityReviewAction, check_ai_task_quality_review_action

if TYPE_CHECKING:
    from ..models.ai_task_quality_arm import AITaskQualityArm


T = TypeVar("T", bound="AITaskQualityReview")


@_attrs_define
class AITaskQualityReview:
    """Observation only. Manual promotion always uses the original recommendation."""

    control: AITaskQualityArm
    """Quality and cost measured for one arm of a task study or rollout."""
    candidate: AITaskQualityArm
    """Quality and cost measured for one arm of a task study or rollout."""
    pass_gap_pp: float | None
    """Candidate minus control in percentage points."""
    passes_to_beat_control: int | None
    additional_passes: int | None
    break_even_status: AITaskQualityProjectionBreakEvenStatus
    pass_gap_lower_95_pp: float | None
    pass_gap_upper_95_pp: float | None
    savings_millicents_per_pass: int | None
    lower_95_millicents: int | None
    upper_95_millicents: int | None
    action: AITaskQualityReviewAction
    reasons: list[str]
    disagrees: bool
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        control = self.control.to_dict()

        candidate = self.candidate.to_dict()

        pass_gap_pp: float | None
        pass_gap_pp = self.pass_gap_pp

        passes_to_beat_control: int | None
        passes_to_beat_control = self.passes_to_beat_control

        additional_passes: int | None
        additional_passes = self.additional_passes

        break_even_status: str = self.break_even_status

        pass_gap_lower_95_pp: float | None
        pass_gap_lower_95_pp = self.pass_gap_lower_95_pp

        pass_gap_upper_95_pp: float | None
        pass_gap_upper_95_pp = self.pass_gap_upper_95_pp

        savings_millicents_per_pass: int | None
        savings_millicents_per_pass = self.savings_millicents_per_pass

        lower_95_millicents: int | None
        lower_95_millicents = self.lower_95_millicents

        upper_95_millicents: int | None
        upper_95_millicents = self.upper_95_millicents

        action: str = self.action

        reasons = self.reasons

        disagrees = self.disagrees

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "control": control,
                "candidate": candidate,
                "pass_gap_pp": pass_gap_pp,
                "passes_to_beat_control": passes_to_beat_control,
                "additional_passes": additional_passes,
                "break_even_status": break_even_status,
                "pass_gap_lower_95_pp": pass_gap_lower_95_pp,
                "pass_gap_upper_95_pp": pass_gap_upper_95_pp,
                "savings_millicents_per_pass": savings_millicents_per_pass,
                "lower_95_millicents": lower_95_millicents,
                "upper_95_millicents": upper_95_millicents,
                "action": action,
                "reasons": reasons,
                "disagrees": disagrees,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.ai_task_quality_arm import AITaskQualityArm

        d = dict(src_dict)
        control = AITaskQualityArm.from_dict(d.pop("control"))

        candidate = AITaskQualityArm.from_dict(d.pop("candidate"))

        def _parse_pass_gap_pp(data: object) -> float | None:
            if data is None:
                return data
            return cast(float | None, data)

        pass_gap_pp = _parse_pass_gap_pp(d.pop("pass_gap_pp"))

        def _parse_passes_to_beat_control(data: object) -> int | None:
            if data is None:
                return data
            return cast(int | None, data)

        passes_to_beat_control = _parse_passes_to_beat_control(d.pop("passes_to_beat_control"))

        def _parse_additional_passes(data: object) -> int | None:
            if data is None:
                return data
            return cast(int | None, data)

        additional_passes = _parse_additional_passes(d.pop("additional_passes"))

        break_even_status = check_ai_task_quality_projection_break_even_status(d.pop("break_even_status"))

        def _parse_pass_gap_lower_95_pp(data: object) -> float | None:
            if data is None:
                return data
            return cast(float | None, data)

        pass_gap_lower_95_pp = _parse_pass_gap_lower_95_pp(d.pop("pass_gap_lower_95_pp"))

        def _parse_pass_gap_upper_95_pp(data: object) -> float | None:
            if data is None:
                return data
            return cast(float | None, data)

        pass_gap_upper_95_pp = _parse_pass_gap_upper_95_pp(d.pop("pass_gap_upper_95_pp"))

        def _parse_savings_millicents_per_pass(data: object) -> int | None:
            if data is None:
                return data
            return cast(int | None, data)

        savings_millicents_per_pass = _parse_savings_millicents_per_pass(d.pop("savings_millicents_per_pass"))

        def _parse_lower_95_millicents(data: object) -> int | None:
            if data is None:
                return data
            return cast(int | None, data)

        lower_95_millicents = _parse_lower_95_millicents(d.pop("lower_95_millicents"))

        def _parse_upper_95_millicents(data: object) -> int | None:
            if data is None:
                return data
            return cast(int | None, data)

        upper_95_millicents = _parse_upper_95_millicents(d.pop("upper_95_millicents"))

        action = check_ai_task_quality_review_action(d.pop("action"))

        reasons = cast(list[str], d.pop("reasons"))

        disagrees = d.pop("disagrees")

        ai_task_quality_review = cls(
            control=control,
            candidate=candidate,
            pass_gap_pp=pass_gap_pp,
            passes_to_beat_control=passes_to_beat_control,
            additional_passes=additional_passes,
            break_even_status=break_even_status,
            pass_gap_lower_95_pp=pass_gap_lower_95_pp,
            pass_gap_upper_95_pp=pass_gap_upper_95_pp,
            savings_millicents_per_pass=savings_millicents_per_pass,
            lower_95_millicents=lower_95_millicents,
            upper_95_millicents=upper_95_millicents,
            action=action,
            reasons=reasons,
            disagrees=disagrees,
        )

        ai_task_quality_review.additional_properties = d
        return ai_task_quality_review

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
