from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

if TYPE_CHECKING:
    from ..models.mcp_server_status_window import MCPServerStatusWindow


T = TypeVar("T", bound="MCPServerStatusResponse")


@_attrs_define
class MCPServerStatusResponse:
    """A sold MCP server's status from its consumers' real calls over UTC days."""

    app: str
    generated_at: datetime.datetime
    days: int
    window: MCPServerStatusWindow
    """Calls, errors, availability and latency over one span of time."""
    by_day: list[MCPServerStatusWindow]
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        app = self.app

        generated_at = self.generated_at.isoformat()

        days = self.days

        window = self.window.to_dict()

        by_day = []
        for by_day_item_data in self.by_day:
            by_day_item = by_day_item_data.to_dict()
            by_day.append(by_day_item)

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "app": app,
                "generated_at": generated_at,
                "days": days,
                "window": window,
                "by_day": by_day,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.mcp_server_status_window import MCPServerStatusWindow

        d = dict(src_dict)
        app = d.pop("app")

        generated_at = datetime.datetime.fromisoformat(d.pop("generated_at"))

        days = d.pop("days")

        window = MCPServerStatusWindow.from_dict(d.pop("window"))

        by_day = []
        _by_day = d.pop("by_day")
        for by_day_item_data in _by_day:
            by_day_item = MCPServerStatusWindow.from_dict(by_day_item_data)

            by_day.append(by_day_item)

        mcp_server_status_response = cls(
            app=app,
            generated_at=generated_at,
            days=days,
            window=window,
            by_day=by_day,
        )

        mcp_server_status_response.additional_properties = d
        return mcp_server_status_response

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
