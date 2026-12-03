from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.project_release_impact_timeline_baseline_membership import (
    ProjectReleaseImpactTimelineBaselineMembership,
    check_project_release_impact_timeline_baseline_membership,
)
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.project_release_config_publication_page import (
        ProjectReleaseConfigPublicationPage,
    )
    from ..models.project_release_flag_publication_page import (
        ProjectReleaseFlagPublicationPage,
    )
    from ..models.project_release_gateway_edit_page import ProjectReleaseGatewayEditPage
    from ..models.project_release_impact_timeline_transition import (
        ProjectReleaseImpactTimelineTransition,
    )
    from ..models.project_release_sealed_variable_change_page import (
        ProjectReleaseSealedVariableChangePage,
    )


T = TypeVar("T", bound="ProjectReleaseImpactTimeline")


@_attrs_define
class ProjectReleaseImpactTimeline:
    """Review of the target and intervening activations, newest first. Continuation pages exclude the target."""

    baseline_membership: ProjectReleaseImpactTimelineBaselineMembership
    """ Availability of full post-activation membership at the selected baseline for restoration checks. """
    items: list[ProjectReleaseImpactTimelineTransition]
    next_before: str | Unset = UNSET
    """ Pass this cursor as intervening_before for the next page with the same selected activation pair. """
    flag_publications: ProjectReleaseFlagPublicationPage | Unset = UNSET
    """ Recorded flag version publications within the selected interval, newest version first. """
    gateway_edits: ProjectReleaseGatewayEditPage | Unset = UNSET
    """ Retained edits to app-owned gateway rules for authorized workloads in the selected environment at the time
    of the edit. """
    config_publications: ProjectReleaseConfigPublicationPage | Unset = UNSET
    """ Configuration versions recorded after the baseline through the target, in descending version order. """
    sealed_variable_changes: ProjectReleaseSealedVariableChangePage | Unset = UNSET
    """ Recorded shared sealed variable changes after the baseline through the target, newest first. """
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        baseline_membership: str = self.baseline_membership

        items = []
        for items_item_data in self.items:
            items_item = items_item_data.to_dict()
            items.append(items_item)

        next_before = self.next_before

        flag_publications: dict[str, Any] | Unset = UNSET
        if not isinstance(self.flag_publications, Unset):
            flag_publications = self.flag_publications.to_dict()

        gateway_edits: dict[str, Any] | Unset = UNSET
        if not isinstance(self.gateway_edits, Unset):
            gateway_edits = self.gateway_edits.to_dict()

        config_publications: dict[str, Any] | Unset = UNSET
        if not isinstance(self.config_publications, Unset):
            config_publications = self.config_publications.to_dict()

        sealed_variable_changes: dict[str, Any] | Unset = UNSET
        if not isinstance(self.sealed_variable_changes, Unset):
            sealed_variable_changes = self.sealed_variable_changes.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "baseline_membership": baseline_membership,
                "items": items,
            }
        )
        if next_before is not UNSET:
            field_dict["next_before"] = next_before
        if flag_publications is not UNSET:
            field_dict["flag_publications"] = flag_publications
        if gateway_edits is not UNSET:
            field_dict["gateway_edits"] = gateway_edits
        if config_publications is not UNSET:
            field_dict["config_publications"] = config_publications
        if sealed_variable_changes is not UNSET:
            field_dict["sealed_variable_changes"] = sealed_variable_changes

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.project_release_config_publication_page import (
            ProjectReleaseConfigPublicationPage,
        )
        from ..models.project_release_flag_publication_page import (
            ProjectReleaseFlagPublicationPage,
        )
        from ..models.project_release_gateway_edit_page import (
            ProjectReleaseGatewayEditPage,
        )
        from ..models.project_release_impact_timeline_transition import (
            ProjectReleaseImpactTimelineTransition,
        )
        from ..models.project_release_sealed_variable_change_page import (
            ProjectReleaseSealedVariableChangePage,
        )

        d = dict(src_dict)
        baseline_membership = check_project_release_impact_timeline_baseline_membership(
            d.pop("baseline_membership")
        )

        items = []
        _items = d.pop("items")
        for items_item_data in _items:
            items_item = ProjectReleaseImpactTimelineTransition.from_dict(
                items_item_data
            )

            items.append(items_item)

        next_before = d.pop("next_before", UNSET)

        _flag_publications = d.pop("flag_publications", UNSET)
        flag_publications: ProjectReleaseFlagPublicationPage | Unset
        if isinstance(_flag_publications, Unset):
            flag_publications = UNSET
        else:
            flag_publications = ProjectReleaseFlagPublicationPage.from_dict(
                _flag_publications
            )

        _gateway_edits = d.pop("gateway_edits", UNSET)
        gateway_edits: ProjectReleaseGatewayEditPage | Unset
        if isinstance(_gateway_edits, Unset):
            gateway_edits = UNSET
        else:
            gateway_edits = ProjectReleaseGatewayEditPage.from_dict(_gateway_edits)

        _config_publications = d.pop("config_publications", UNSET)
        config_publications: ProjectReleaseConfigPublicationPage | Unset
        if isinstance(_config_publications, Unset):
            config_publications = UNSET
        else:
            config_publications = ProjectReleaseConfigPublicationPage.from_dict(
                _config_publications
            )

        _sealed_variable_changes = d.pop("sealed_variable_changes", UNSET)
        sealed_variable_changes: ProjectReleaseSealedVariableChangePage | Unset
        if isinstance(_sealed_variable_changes, Unset):
            sealed_variable_changes = UNSET
        else:
            sealed_variable_changes = ProjectReleaseSealedVariableChangePage.from_dict(
                _sealed_variable_changes
            )

        project_release_impact_timeline = cls(
            baseline_membership=baseline_membership,
            items=items,
            next_before=next_before,
            flag_publications=flag_publications,
            gateway_edits=gateway_edits,
            config_publications=config_publications,
            sealed_variable_changes=sealed_variable_changes,
        )

        project_release_impact_timeline.additional_properties = d
        return project_release_impact_timeline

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
