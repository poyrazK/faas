from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.project_release_impact_timeline_transition_membership import (
    ProjectReleaseImpactTimelineTransitionMembership,
    check_project_release_impact_timeline_transition_membership,
)
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.project_release_activation import ProjectReleaseActivation
    from ..models.project_release_activation_change import (
        ProjectReleaseActivationChange,
    )
    from ..models.project_release_activation_impact import (
        ProjectReleaseActivationImpact,
    )
    from ..models.project_release_activation_restored_workload import (
        ProjectReleaseActivationRestoredWorkload,
    )


T = TypeVar("T", bound="ProjectReleaseImpactTimelineTransition")


@_attrs_define
class ProjectReleaseImpactTimelineTransition:
    """Changes from the graph immediately before this activation to the graph after it."""

    activation: ProjectReleaseActivation
    """ A committed switch of the project release graph. """
    membership: ProjectReleaseImpactTimelineTransitionMembership
    """ Availability of the membership evidence for this transition. """
    workloads: list[ProjectReleaseActivationChange]
    impact: ProjectReleaseActivationImpact
    """ Observed review findings for the selected comparison and coverage of the underlying workload evidence. """
    restored_workloads: list[ProjectReleaseActivationRestoredWorkload] | Unset = UNSET
    """ Workloads that returned to their deployment from the selected baseline at this activation. """
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        activation = self.activation.to_dict()

        membership: str = self.membership

        workloads = []
        for workloads_item_data in self.workloads:
            workloads_item = workloads_item_data.to_dict()
            workloads.append(workloads_item)

        impact = self.impact.to_dict()

        restored_workloads: list[dict[str, Any]] | Unset = UNSET
        if not isinstance(self.restored_workloads, Unset):
            restored_workloads = []
            for restored_workloads_item_data in self.restored_workloads:
                restored_workloads_item = restored_workloads_item_data.to_dict()
                restored_workloads.append(restored_workloads_item)

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "activation": activation,
                "membership": membership,
                "workloads": workloads,
                "impact": impact,
            }
        )
        if restored_workloads is not UNSET:
            field_dict["restored_workloads"] = restored_workloads

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.project_release_activation import ProjectReleaseActivation
        from ..models.project_release_activation_change import (
            ProjectReleaseActivationChange,
        )
        from ..models.project_release_activation_impact import (
            ProjectReleaseActivationImpact,
        )
        from ..models.project_release_activation_restored_workload import (
            ProjectReleaseActivationRestoredWorkload,
        )

        d = dict(src_dict)
        activation = ProjectReleaseActivation.from_dict(d.pop("activation"))

        membership = check_project_release_impact_timeline_transition_membership(
            d.pop("membership")
        )

        workloads = []
        _workloads = d.pop("workloads")
        for workloads_item_data in _workloads:
            workloads_item = ProjectReleaseActivationChange.from_dict(
                workloads_item_data
            )

            workloads.append(workloads_item)

        impact = ProjectReleaseActivationImpact.from_dict(d.pop("impact"))

        _restored_workloads = d.pop("restored_workloads", UNSET)
        restored_workloads: list[ProjectReleaseActivationRestoredWorkload] | Unset = (
            UNSET
        )
        if _restored_workloads is not UNSET:
            restored_workloads = []
            for restored_workloads_item_data in _restored_workloads:
                restored_workloads_item = (
                    ProjectReleaseActivationRestoredWorkload.from_dict(
                        restored_workloads_item_data
                    )
                )

                restored_workloads.append(restored_workloads_item)

        project_release_impact_timeline_transition = cls(
            activation=activation,
            membership=membership,
            workloads=workloads,
            impact=impact,
            restored_workloads=restored_workloads,
        )

        project_release_impact_timeline_transition.additional_properties = d
        return project_release_impact_timeline_transition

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
