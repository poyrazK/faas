from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.hosted_agent_version import HostedAgentVersion


T = TypeVar("T", bound="HostedAgent")


@_attrs_define
class HostedAgent:
    """A hosted agent. Single reads include its latest version."""

    id: str
    name: str
    latest_version: int
    created_at: datetime.datetime
    updated_at: datetime.datetime
    description: str | Unset = UNSET
    version: HostedAgentVersion | Unset = UNSET
    """One immutable version of a hosted agent."""
    app_id: str | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        id = self.id

        name = self.name

        latest_version = self.latest_version

        created_at = self.created_at.isoformat()

        updated_at = self.updated_at.isoformat()

        description = self.description

        version: dict[str, Any] | Unset = UNSET
        if not isinstance(self.version, Unset):
            version = self.version.to_dict()

        app_id = self.app_id

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "id": id,
                "name": name,
                "latest_version": latest_version,
                "created_at": created_at,
                "updated_at": updated_at,
            }
        )
        if description is not UNSET:
            field_dict["description"] = description
        if version is not UNSET:
            field_dict["version"] = version
        if app_id is not UNSET:
            field_dict["app_id"] = app_id

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.hosted_agent_version import HostedAgentVersion

        d = dict(src_dict)
        id = d.pop("id")

        name = d.pop("name")

        latest_version = d.pop("latest_version")

        created_at = datetime.datetime.fromisoformat(d.pop("created_at"))

        updated_at = datetime.datetime.fromisoformat(d.pop("updated_at"))

        description = d.pop("description", UNSET)

        _version = d.pop("version", UNSET)
        version: HostedAgentVersion | Unset
        if isinstance(_version, Unset):
            version = UNSET
        else:
            version = HostedAgentVersion.from_dict(_version)

        app_id = d.pop("app_id", UNSET)

        hosted_agent = cls(
            id=id,
            name=name,
            latest_version=latest_version,
            created_at=created_at,
            updated_at=updated_at,
            description=description,
            version=version,
            app_id=app_id,
        )

        hosted_agent.additional_properties = d
        return hosted_agent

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
