from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.deployment_traffic_change import DeploymentTrafficChange
    from ..models.insight_funnel_period_comparison import InsightFunnelPeriodComparison
    from ..models.project_release_activation import ProjectReleaseActivation


T = TypeVar("T", bound="InsightFunnelDeploymentComparison")


@_attrs_define
class InsightFunnelDeploymentComparison:
    """Fully observed funnel entry periods on each side of a deploy."""

    change: DeploymentTrafficChange
    """The moment one deployment of an app took all of the environment's traffic from a different deployment."""
    comparison: InsightFunnelPeriodComparison
    """Insight funnel period comparison."""
    observation_until: datetime.datetime
    """When the last entrant after the deploy ran out of time to convert (exclusive)."""
    overlapping_changes: list[DeploymentTrafficChange]
    """The newest other deploys of any app in the project within the observed periods."""
    overlapping_release: ProjectReleaseActivation | Unset = UNSET
    """A committed switch of the project release graph."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        change = self.change.to_dict()

        comparison = self.comparison.to_dict()

        observation_until = self.observation_until.isoformat()

        overlapping_changes = []
        for overlapping_changes_item_data in self.overlapping_changes:
            overlapping_changes_item = overlapping_changes_item_data.to_dict()
            overlapping_changes.append(overlapping_changes_item)

        overlapping_release: dict[str, Any] | Unset = UNSET
        if not isinstance(self.overlapping_release, Unset):
            overlapping_release = self.overlapping_release.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "change": change,
                "comparison": comparison,
                "observation_until": observation_until,
                "overlapping_changes": overlapping_changes,
            }
        )
        if overlapping_release is not UNSET:
            field_dict["overlapping_release"] = overlapping_release

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.deployment_traffic_change import DeploymentTrafficChange
        from ..models.insight_funnel_period_comparison import InsightFunnelPeriodComparison
        from ..models.project_release_activation import ProjectReleaseActivation

        d = dict(src_dict)
        change = DeploymentTrafficChange.from_dict(d.pop("change"))

        comparison = InsightFunnelPeriodComparison.from_dict(d.pop("comparison"))

        observation_until = datetime.datetime.fromisoformat(d.pop("observation_until"))

        overlapping_changes = []
        _overlapping_changes = d.pop("overlapping_changes")
        for overlapping_changes_item_data in _overlapping_changes:
            overlapping_changes_item = DeploymentTrafficChange.from_dict(overlapping_changes_item_data)

            overlapping_changes.append(overlapping_changes_item)

        _overlapping_release = d.pop("overlapping_release", UNSET)
        overlapping_release: ProjectReleaseActivation | Unset
        if isinstance(_overlapping_release, Unset):
            overlapping_release = UNSET
        else:
            overlapping_release = ProjectReleaseActivation.from_dict(_overlapping_release)

        insight_funnel_deployment_comparison = cls(
            change=change,
            comparison=comparison,
            observation_until=observation_until,
            overlapping_changes=overlapping_changes,
            overlapping_release=overlapping_release,
        )

        insight_funnel_deployment_comparison.additional_properties = d
        return insight_funnel_deployment_comparison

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
