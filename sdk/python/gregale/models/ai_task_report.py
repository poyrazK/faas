from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

if TYPE_CHECKING:
    from ..models.ai_task_group import AITaskGroup
    from ..models.ai_task_metrics import AITaskMetrics
    from ..models.ai_task_recommendation import AITaskRecommendation
    from ..models.ai_task_study import AITaskStudy


T = TypeVar("T", bound="AITaskReport")


@_attrs_define
class AITaskReport:
    """A task study's measured results and recommendation."""

    study: AITaskStudy
    """A task study and its current state."""
    as_of: datetime.datetime
    control: AITaskMetrics
    """Counts and cost measured for one study arm."""
    candidate: AITaskMetrics
    """Counts and cost measured for one study arm."""
    groups: list[AITaskGroup]
    recommendation: AITaskRecommendation
    """Recommended next step for a study or rollout, with reasons."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        study = self.study.to_dict()

        as_of = self.as_of.isoformat()

        control = self.control.to_dict()

        candidate = self.candidate.to_dict()

        groups = []
        for groups_item_data in self.groups:
            groups_item = groups_item_data.to_dict()
            groups.append(groups_item)

        recommendation = self.recommendation.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "study": study,
                "as_of": as_of,
                "control": control,
                "candidate": candidate,
                "groups": groups,
                "recommendation": recommendation,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.ai_task_group import AITaskGroup
        from ..models.ai_task_metrics import AITaskMetrics
        from ..models.ai_task_recommendation import AITaskRecommendation
        from ..models.ai_task_study import AITaskStudy

        d = dict(src_dict)
        study = AITaskStudy.from_dict(d.pop("study"))

        as_of = datetime.datetime.fromisoformat(d.pop("as_of"))

        control = AITaskMetrics.from_dict(d.pop("control"))

        candidate = AITaskMetrics.from_dict(d.pop("candidate"))

        groups = []
        _groups = d.pop("groups")
        for groups_item_data in _groups:
            groups_item = AITaskGroup.from_dict(groups_item_data)

            groups.append(groups_item)

        recommendation = AITaskRecommendation.from_dict(d.pop("recommendation"))

        ai_task_report = cls(
            study=study,
            as_of=as_of,
            control=control,
            candidate=candidate,
            groups=groups,
            recommendation=recommendation,
        )

        ai_task_report.additional_properties = d
        return ai_task_report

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
