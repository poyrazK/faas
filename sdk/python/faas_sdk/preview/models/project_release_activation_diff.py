from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.project_release_activation_diff_membership import (
    ProjectReleaseActivationDiffMembership,
    check_project_release_activation_diff_membership,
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
    from ..models.project_release_activation_page import ProjectReleaseActivationPage
    from ..models.project_release_activation_restored_workload import (
        ProjectReleaseActivationRestoredWorkload,
    )
    from ..models.project_release_change_timeline import ProjectReleaseChangeTimeline
    from ..models.project_release_environment_config_diff import (
        ProjectReleaseEnvironmentConfigDiff,
    )
    from ..models.project_release_gateway_policy_diff import ProjectReleaseGatewayPolicyDiff
    from ..models.project_release_impact_timeline import ProjectReleaseImpactTimeline
    from ..models.project_release_sealed_variable_summary import ProjectReleaseSealedVariableSummary
    from ..models.release_diff_feature_flags import ReleaseDiffFeatureFlags


T = TypeVar("T", bound="ProjectReleaseActivationDiff")


@_attrs_define
class ProjectReleaseActivationDiff:
    project: str
    environment: str
    activation: ProjectReleaseActivation
    """ A committed switch of the project release graph. """
    membership: ProjectReleaseActivationDiffMembership
    """ Partial coverage represents recorded workload switches from older activations. """
    workloads: list[ProjectReleaseActivationChange]
    against_activation: ProjectReleaseActivation | Unset = UNSET
    """ A committed switch of the project release graph. """
    intervening: ProjectReleaseActivationPage | Unset = UNSET
    restored_workloads: list[ProjectReleaseActivationRestoredWorkload] | Unset = UNSET
    """ Workloads whose deployment returned to the baseline after a verified intermediate membership change. """
    unchanged_count: int | Unset = UNSET
    """ Count of unchanged workloads when membership is complete. """
    impact: ProjectReleaseActivationImpact | Unset = UNSET
    """ Observed review findings for the selected comparison and coverage of the underlying workload evidence. """
    impact_timeline: ProjectReleaseImpactTimeline | Unset = UNSET
    """ Review of the target and intervening activations, newest first. Continuation pages exclude the target. """
    change_timeline: ProjectReleaseChangeTimeline | Unset = UNSET
    """ Recorded changes in the selected activation window, newest first. """
    feature_flags: ReleaseDiffFeatureFlags | Unset = UNSET
    """ Redacted changes to the published flag bundles pinned at first traffic for the selected deployments. """
    environment_config: ProjectReleaseEnvironmentConfigDiff | Unset = UNSET
    gateway_policy: ProjectReleaseGatewayPolicyDiff | Unset = UNSET
    """ Gateway policy comparison for authorized workloads in the captured activation. """
    sealed_variables: ProjectReleaseSealedVariableSummary | Unset = UNSET
    """ Sealed variable activity across the pinned activation window. Contains only journal metadata. """
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        project = self.project

        environment = self.environment

        activation = self.activation.to_dict()

        membership: str = self.membership

        workloads = []
        for workloads_item_data in self.workloads:
            workloads_item = workloads_item_data.to_dict()
            workloads.append(workloads_item)

        against_activation: dict[str, Any] | Unset = UNSET
        if not isinstance(self.against_activation, Unset):
            against_activation = self.against_activation.to_dict()

        intervening: dict[str, Any] | Unset = UNSET
        if not isinstance(self.intervening, Unset):
            intervening = self.intervening.to_dict()

        restored_workloads: list[dict[str, Any]] | Unset = UNSET
        if not isinstance(self.restored_workloads, Unset):
            restored_workloads = []
            for restored_workloads_item_data in self.restored_workloads:
                restored_workloads_item = restored_workloads_item_data.to_dict()
                restored_workloads.append(restored_workloads_item)

        unchanged_count = self.unchanged_count

        impact: dict[str, Any] | Unset = UNSET
        if not isinstance(self.impact, Unset):
            impact = self.impact.to_dict()

        impact_timeline: dict[str, Any] | Unset = UNSET
        if not isinstance(self.impact_timeline, Unset):
            impact_timeline = self.impact_timeline.to_dict()

        change_timeline: dict[str, Any] | Unset = UNSET
        if not isinstance(self.change_timeline, Unset):
            change_timeline = self.change_timeline.to_dict()

        feature_flags: dict[str, Any] | Unset = UNSET
        if not isinstance(self.feature_flags, Unset):
            feature_flags = self.feature_flags.to_dict()

        environment_config: dict[str, Any] | Unset = UNSET
        if not isinstance(self.environment_config, Unset):
            environment_config = self.environment_config.to_dict()

        gateway_policy: dict[str, Any] | Unset = UNSET
        if not isinstance(self.gateway_policy, Unset):
            gateway_policy = self.gateway_policy.to_dict()

        sealed_variables: dict[str, Any] | Unset = UNSET
        if not isinstance(self.sealed_variables, Unset):
            sealed_variables = self.sealed_variables.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "project": project,
                "environment": environment,
                "activation": activation,
                "membership": membership,
                "workloads": workloads,
            }
        )
        if against_activation is not UNSET:
            field_dict["against_activation"] = against_activation
        if intervening is not UNSET:
            field_dict["intervening"] = intervening
        if restored_workloads is not UNSET:
            field_dict["restored_workloads"] = restored_workloads
        if unchanged_count is not UNSET:
            field_dict["unchanged_count"] = unchanged_count
        if impact is not UNSET:
            field_dict["impact"] = impact
        if impact_timeline is not UNSET:
            field_dict["impact_timeline"] = impact_timeline
        if change_timeline is not UNSET:
            field_dict["change_timeline"] = change_timeline
        if feature_flags is not UNSET:
            field_dict["feature_flags"] = feature_flags
        if environment_config is not UNSET:
            field_dict["environment_config"] = environment_config
        if gateway_policy is not UNSET:
            field_dict["gateway_policy"] = gateway_policy
        if sealed_variables is not UNSET:
            field_dict["sealed_variables"] = sealed_variables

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
        from ..models.project_release_activation_page import (
            ProjectReleaseActivationPage,
        )
        from ..models.project_release_activation_restored_workload import (
            ProjectReleaseActivationRestoredWorkload,
        )
        from ..models.project_release_change_timeline import (
            ProjectReleaseChangeTimeline,
        )
        from ..models.project_release_environment_config_diff import (
            ProjectReleaseEnvironmentConfigDiff,
        )
        from ..models.project_release_gateway_policy_diff import ProjectReleaseGatewayPolicyDiff
        from ..models.project_release_impact_timeline import (
            ProjectReleaseImpactTimeline,
        )
        from ..models.project_release_sealed_variable_summary import ProjectReleaseSealedVariableSummary
        from ..models.release_diff_feature_flags import ReleaseDiffFeatureFlags

        d = dict(src_dict)
        project = d.pop("project")

        environment = d.pop("environment")

        activation = ProjectReleaseActivation.from_dict(d.pop("activation"))

        membership = check_project_release_activation_diff_membership(
            d.pop("membership")
        )

        workloads = []
        _workloads = d.pop("workloads")
        for workloads_item_data in _workloads:
            workloads_item = ProjectReleaseActivationChange.from_dict(
                workloads_item_data
            )

            workloads.append(workloads_item)

        _against_activation = d.pop("against_activation", UNSET)
        against_activation: ProjectReleaseActivation | Unset
        if isinstance(_against_activation, Unset):
            against_activation = UNSET
        else:
            against_activation = ProjectReleaseActivation.from_dict(_against_activation)

        _intervening = d.pop("intervening", UNSET)
        intervening: ProjectReleaseActivationPage | Unset
        if isinstance(_intervening, Unset):
            intervening = UNSET
        else:
            intervening = ProjectReleaseActivationPage.from_dict(_intervening)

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

        unchanged_count = d.pop("unchanged_count", UNSET)

        _impact = d.pop("impact", UNSET)
        impact: ProjectReleaseActivationImpact | Unset
        if isinstance(_impact, Unset):
            impact = UNSET
        else:
            impact = ProjectReleaseActivationImpact.from_dict(_impact)

        _impact_timeline = d.pop("impact_timeline", UNSET)
        impact_timeline: ProjectReleaseImpactTimeline | Unset
        if isinstance(_impact_timeline, Unset):
            impact_timeline = UNSET
        else:
            impact_timeline = ProjectReleaseImpactTimeline.from_dict(_impact_timeline)

        _change_timeline = d.pop("change_timeline", UNSET)
        change_timeline: ProjectReleaseChangeTimeline | Unset
        if isinstance(_change_timeline, Unset):
            change_timeline = UNSET
        else:
            change_timeline = ProjectReleaseChangeTimeline.from_dict(_change_timeline)

        _feature_flags = d.pop("feature_flags", UNSET)
        feature_flags: ReleaseDiffFeatureFlags | Unset
        if isinstance(_feature_flags, Unset):
            feature_flags = UNSET
        else:
            feature_flags = ReleaseDiffFeatureFlags.from_dict(_feature_flags)

        _environment_config = d.pop("environment_config", UNSET)
        environment_config: ProjectReleaseEnvironmentConfigDiff | Unset
        if isinstance(_environment_config, Unset):
            environment_config = UNSET
        else:
            environment_config = ProjectReleaseEnvironmentConfigDiff.from_dict(
                _environment_config
            )

        _gateway_policy = d.pop("gateway_policy", UNSET)
        gateway_policy: ProjectReleaseGatewayPolicyDiff | Unset
        if isinstance(_gateway_policy, Unset):
            gateway_policy = UNSET
        else:
            gateway_policy = ProjectReleaseGatewayPolicyDiff.from_dict(_gateway_policy)

        _sealed_variables = d.pop("sealed_variables", UNSET)
        sealed_variables: ProjectReleaseSealedVariableSummary | Unset
        if isinstance(_sealed_variables, Unset):
            sealed_variables = UNSET
        else:
            sealed_variables = ProjectReleaseSealedVariableSummary.from_dict(_sealed_variables)

        project_release_activation_diff = cls(
            project=project,
            environment=environment,
            activation=activation,
            membership=membership,
            workloads=workloads,
            against_activation=against_activation,
            intervening=intervening,
            restored_workloads=restored_workloads,
            unchanged_count=unchanged_count,
            impact=impact,
            impact_timeline=impact_timeline,
            change_timeline=change_timeline,
            feature_flags=feature_flags,
            environment_config=environment_config,
            gateway_policy=gateway_policy,
            sealed_variables=sealed_variables,
        )

        project_release_activation_diff.additional_properties = d
        return project_release_activation_diff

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
