from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar, cast

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.agent_approval_settings_response_source import (
    AgentApprovalSettingsResponseSource,
    check_agent_approval_settings_response_source,
)
from ..types import UNSET, Unset

T = TypeVar("T", bound="AgentApprovalSettingsResponse")


@_attrs_define
class AgentApprovalSettingsResponse:
    """The approval setting that applies to the account's agents or to one agent."""

    approval_categories: list[str]
    """Kinds of action a person must approve, the organization's floor included."""
    source: AgentApprovalSettingsResponseSource
    """Where the setting comes from."""
    connection_id: str | Unset = UNSET
    """The agent connection; absent for the account default."""
    floor: list[str] | Unset = UNSET
    """The organization's minimum, when it set one."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        approval_categories = self.approval_categories

        source: str = self.source

        connection_id = self.connection_id

        floor: list[str] | Unset = UNSET
        if not isinstance(self.floor, Unset):
            floor = self.floor

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "approval_categories": approval_categories,
                "source": source,
            }
        )
        if connection_id is not UNSET:
            field_dict["connection_id"] = connection_id
        if floor is not UNSET:
            field_dict["floor"] = floor

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        approval_categories = cast(list[str], d.pop("approval_categories"))

        source = check_agent_approval_settings_response_source(d.pop("source"))

        connection_id = d.pop("connection_id", UNSET)

        floor = cast(list[str], d.pop("floor", UNSET))

        agent_approval_settings_response = cls(
            approval_categories=approval_categories,
            source=source,
            connection_id=connection_id,
            floor=floor,
        )

        agent_approval_settings_response.additional_properties = d
        return agent_approval_settings_response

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
