from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

if TYPE_CHECKING:
    from ..models.ai_task_fallback_arm import AITaskFallbackArm


T = TypeVar("T", bound="AITaskFallbackReview")


@_attrs_define
class AITaskFallbackReview:
    """Optional observational breakdown by assigned route. Never consulted for promotion."""

    control: AITaskFallbackArm
    """A later position establishes observed fallback use, including a cached response. Without that evidence a
    task with incomplete settlement is unverified."""
    candidate: AITaskFallbackArm
    """A later position establishes observed fallback use, including a cached response. Without that evidence a
    task with incomplete settlement is unverified."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        control = self.control.to_dict()

        candidate = self.candidate.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "control": control,
                "candidate": candidate,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.ai_task_fallback_arm import AITaskFallbackArm

        d = dict(src_dict)
        control = AITaskFallbackArm.from_dict(d.pop("control"))

        candidate = AITaskFallbackArm.from_dict(d.pop("candidate"))

        ai_task_fallback_review = cls(
            control=control,
            candidate=candidate,
        )

        ai_task_fallback_review.additional_properties = d
        return ai_task_fallback_review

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
