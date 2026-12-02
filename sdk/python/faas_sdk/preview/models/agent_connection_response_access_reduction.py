from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.agent_connection_response_access_reduction_projects_item import (
        AgentConnectionResponseAccessReductionProjectsItem,
    )


T = TypeVar("T", bound="AgentConnectionResponseAccessReduction")


@_attrs_define
class AgentConnectionResponseAccessReduction:
    can_switch_to_inspect_only: bool
    projects: list[AgentConnectionResponseAccessReductionProjectsItem] | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        can_switch_to_inspect_only = self.can_switch_to_inspect_only

        projects: list[dict[str, Any]] | Unset = UNSET
        if not isinstance(self.projects, Unset):
            projects = []
            for projects_item_data in self.projects:
                projects_item = projects_item_data.to_dict()
                projects.append(projects_item)

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "can_switch_to_inspect_only": can_switch_to_inspect_only,
            }
        )
        if projects is not UNSET:
            field_dict["projects"] = projects

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.agent_connection_response_access_reduction_projects_item import (
            AgentConnectionResponseAccessReductionProjectsItem,
        )

        d = dict(src_dict)
        can_switch_to_inspect_only = d.pop("can_switch_to_inspect_only")

        _projects = d.pop("projects", UNSET)
        projects: list[AgentConnectionResponseAccessReductionProjectsItem] | Unset = UNSET
        if _projects is not UNSET:
            projects = []
            for projects_item_data in _projects:
                projects_item = AgentConnectionResponseAccessReductionProjectsItem.from_dict(projects_item_data)

                projects.append(projects_item)

        agent_connection_response_access_reduction = cls(
            can_switch_to_inspect_only=can_switch_to_inspect_only,
            projects=projects,
        )

        agent_connection_response_access_reduction.additional_properties = d
        return agent_connection_response_access_reduction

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
