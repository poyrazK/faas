from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define

from ..types import UNSET, Unset

T = TypeVar("T", bound="ReduceAgentConnectionAccessBody")


@_attrs_define
class ReduceAgentConnectionAccessBody:
    inspect_only: bool | Unset = UNSET
    keep_projects: list[UUID] | Unset = UNSET

    def to_dict(self) -> dict[str, Any]:
        inspect_only = self.inspect_only

        keep_projects: list[str] | Unset = UNSET
        if not isinstance(self.keep_projects, Unset):
            keep_projects = []
            for keep_projects_item_data in self.keep_projects:
                keep_projects_item = str(keep_projects_item_data)
                keep_projects.append(keep_projects_item)

        field_dict: dict[str, Any] = {}

        field_dict.update({})
        if inspect_only is not UNSET:
            field_dict["inspect_only"] = inspect_only
        if keep_projects is not UNSET:
            field_dict["keep_projects"] = keep_projects

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        inspect_only = d.pop("inspect_only", UNSET)

        _keep_projects = d.pop("keep_projects", UNSET)
        keep_projects: list[UUID] | Unset = UNSET
        if _keep_projects is not UNSET:
            keep_projects = []
            for keep_projects_item_data in _keep_projects:
                keep_projects_item = UUID(keep_projects_item_data)

                keep_projects.append(keep_projects_item)

        reduce_agent_connection_access_body = cls(
            inspect_only=inspect_only,
            keep_projects=keep_projects,
        )

        return reduce_agent_connection_access_body
