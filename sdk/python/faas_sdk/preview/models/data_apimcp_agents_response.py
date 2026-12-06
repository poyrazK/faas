from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.data_apimcp_agents_response_mode import (
    DataAPIMCPAgentsResponseMode,
    check_data_apimcp_agents_response_mode,
)

if TYPE_CHECKING:
    from ..models.data_apimcp_agent_scope import DataAPIMCPAgentScope


T = TypeVar("T", bound="DataAPIMCPAgentsResponse")


@_attrs_define
class DataAPIMCPAgentsResponse:
    """A Data API's agents mode and agent scopes."""

    app: str
    mode: DataAPIMCPAgentsResponseMode
    agents: list[DataAPIMCPAgentScope]
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        app = self.app

        mode: str = self.mode

        agents = []
        for agents_item_data in self.agents:
            agents_item = agents_item_data.to_dict()
            agents.append(agents_item)

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "app": app,
                "mode": mode,
                "agents": agents,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.data_apimcp_agent_scope import DataAPIMCPAgentScope

        d = dict(src_dict)
        app = d.pop("app")

        mode = check_data_apimcp_agents_response_mode(d.pop("mode"))

        agents = []
        _agents = d.pop("agents")
        for agents_item_data in _agents:
            agents_item = DataAPIMCPAgentScope.from_dict(agents_item_data)

            agents.append(agents_item)

        data_apimcp_agents_response = cls(
            app=app,
            mode=mode,
            agents=agents,
        )

        data_apimcp_agents_response.additional_properties = d
        return data_apimcp_agents_response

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
