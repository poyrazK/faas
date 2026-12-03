from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.project_release_change_event import ProjectReleaseChangeEvent
    from ..models.project_release_change_source import ProjectReleaseChangeSource
    from ..models.project_release_config_adoption import ProjectReleaseConfigAdoption
    from ..models.project_release_effective_config_summary import ProjectReleaseEffectiveConfigSummary
    from ..models.project_release_gateway_edit_batch import ProjectReleaseGatewayEditBatch
    from ..models.project_release_workload_config_adoption import ProjectReleaseWorkloadConfigAdoption
    from ..models.project_release_workload_config_summary import ProjectReleaseWorkloadConfigSummary


T = TypeVar("T", bound="ProjectReleaseChangeTimeline")


@_attrs_define
class ProjectReleaseChangeTimeline:
    """Recorded changes in the selected activation window, newest first."""

    items: list[ProjectReleaseChangeEvent]
    sources: list[ProjectReleaseChangeSource]
    through: datetime.datetime | Unset = UNSET
    """ Inclusive cutoff for changes since the selected activation. Pass as change_through to reopen this window.
    """
    gateway_policies: list[ProjectReleaseGatewayEditBatch] | Unset = UNSET
    """ Policy evidence for gateway edits on this page, matched by policy_batch_id. """
    runtime_config_adoption: ProjectReleaseConfigAdoption | Unset = UNSET
    """ Plain configuration versions observed on currently running instances of the selected target graph. """
    effective_config: ProjectReleaseEffectiveConfigSummary | Unset = UNSET
    """ Net plain-input comparisons for authorized workloads in the captured graph. """
    workload_config_adoption: ProjectReleaseWorkloadConfigAdoption | Unset = UNSET
    """ Current observations for the active graph, using the keys recorded in the pinned review window. """
    workload_config: ProjectReleaseWorkloadConfigSummary | Unset = UNSET
    """ Net changes to saved plain workload overrides for the captured graph. """
    next_before: str | Unset = UNSET
    """ Pass as change_before with the same activation window and change kind. """
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        items = []
        for items_item_data in self.items:
            items_item = items_item_data.to_dict()
            items.append(items_item)

        sources = []
        for sources_item_data in self.sources:
            sources_item = sources_item_data.to_dict()
            sources.append(sources_item)

        through: str | Unset = UNSET
        if not isinstance(self.through, Unset):
            through = self.through.isoformat()

        gateway_policies: list[dict[str, Any]] | Unset = UNSET
        if not isinstance(self.gateway_policies, Unset):
            gateway_policies = []
            for gateway_policies_item_data in self.gateway_policies:
                gateway_policies_item = gateway_policies_item_data.to_dict()
                gateway_policies.append(gateway_policies_item)

        runtime_config_adoption: dict[str, Any] | Unset = UNSET
        if not isinstance(self.runtime_config_adoption, Unset):
            runtime_config_adoption = self.runtime_config_adoption.to_dict()

        effective_config: dict[str, Any] | Unset = UNSET
        if not isinstance(self.effective_config, Unset):
            effective_config = self.effective_config.to_dict()

        workload_config_adoption: dict[str, Any] | Unset = UNSET
        if not isinstance(self.workload_config_adoption, Unset):
            workload_config_adoption = self.workload_config_adoption.to_dict()

        workload_config: dict[str, Any] | Unset = UNSET
        if not isinstance(self.workload_config, Unset):
            workload_config = self.workload_config.to_dict()

        next_before = self.next_before

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "items": items,
                "sources": sources,
            }
        )
        if through is not UNSET:
            field_dict["through"] = through
        if gateway_policies is not UNSET:
            field_dict["gateway_policies"] = gateway_policies
        if runtime_config_adoption is not UNSET:
            field_dict["runtime_config_adoption"] = runtime_config_adoption
        if effective_config is not UNSET:
            field_dict["effective_config"] = effective_config
        if workload_config_adoption is not UNSET:
            field_dict["workload_config_adoption"] = workload_config_adoption
        if workload_config is not UNSET:
            field_dict["workload_config"] = workload_config
        if next_before is not UNSET:
            field_dict["next_before"] = next_before

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.project_release_change_event import ProjectReleaseChangeEvent
        from ..models.project_release_change_source import ProjectReleaseChangeSource
        from ..models.project_release_config_adoption import ProjectReleaseConfigAdoption
        from ..models.project_release_effective_config_summary import ProjectReleaseEffectiveConfigSummary
        from ..models.project_release_gateway_edit_batch import ProjectReleaseGatewayEditBatch
        from ..models.project_release_workload_config_adoption import ProjectReleaseWorkloadConfigAdoption
        from ..models.project_release_workload_config_summary import ProjectReleaseWorkloadConfigSummary

        d = dict(src_dict)
        items = []
        _items = d.pop("items")
        for items_item_data in _items:
            items_item = ProjectReleaseChangeEvent.from_dict(items_item_data)

            items.append(items_item)

        sources = []
        _sources = d.pop("sources")
        for sources_item_data in _sources:
            sources_item = ProjectReleaseChangeSource.from_dict(sources_item_data)

            sources.append(sources_item)

        _through = d.pop("through", UNSET)
        through: datetime.datetime | Unset
        if isinstance(_through, Unset):
            through = UNSET
        else:
            through = datetime.datetime.fromisoformat(_through)

        _gateway_policies = d.pop("gateway_policies", UNSET)
        gateway_policies: list[ProjectReleaseGatewayEditBatch] | Unset = UNSET
        if _gateway_policies is not UNSET:
            gateway_policies = []
            for gateway_policies_item_data in _gateway_policies:
                gateway_policies_item = ProjectReleaseGatewayEditBatch.from_dict(gateway_policies_item_data)

                gateway_policies.append(gateway_policies_item)

        _runtime_config_adoption = d.pop("runtime_config_adoption", UNSET)
        runtime_config_adoption: ProjectReleaseConfigAdoption | Unset
        if isinstance(_runtime_config_adoption, Unset):
            runtime_config_adoption = UNSET
        else:
            runtime_config_adoption = ProjectReleaseConfigAdoption.from_dict(_runtime_config_adoption)

        _effective_config = d.pop("effective_config", UNSET)
        effective_config: ProjectReleaseEffectiveConfigSummary | Unset
        if isinstance(_effective_config, Unset):
            effective_config = UNSET
        else:
            effective_config = ProjectReleaseEffectiveConfigSummary.from_dict(_effective_config)

        _workload_config_adoption = d.pop("workload_config_adoption", UNSET)
        workload_config_adoption: ProjectReleaseWorkloadConfigAdoption | Unset
        if isinstance(_workload_config_adoption, Unset):
            workload_config_adoption = UNSET
        else:
            workload_config_adoption = ProjectReleaseWorkloadConfigAdoption.from_dict(_workload_config_adoption)

        _workload_config = d.pop("workload_config", UNSET)
        workload_config: ProjectReleaseWorkloadConfigSummary | Unset
        if isinstance(_workload_config, Unset):
            workload_config = UNSET
        else:
            workload_config = ProjectReleaseWorkloadConfigSummary.from_dict(_workload_config)

        next_before = d.pop("next_before", UNSET)

        project_release_change_timeline = cls(
            items=items,
            sources=sources,
            through=through,
            gateway_policies=gateway_policies,
            runtime_config_adoption=runtime_config_adoption,
            effective_config=effective_config,
            workload_config_adoption=workload_config_adoption,
            workload_config=workload_config,
            next_before=next_before,
        )

        project_release_change_timeline.additional_properties = d
        return project_release_change_timeline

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
