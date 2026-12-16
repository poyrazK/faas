from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

T = TypeVar("T", bound="AgentConnectionPauseView")


@_attrs_define
class AgentConnectionPauseView:
    """A pause the failure breaker started. It names the last failed write, never its body."""

    paused_at: datetime.datetime
    paused_until: datetime.datetime
    failures: int
    """Failed writes in a row that started the pause."""
    last_method: str
    last_path: str
    last_status: int
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        paused_at = self.paused_at.isoformat()

        paused_until = self.paused_until.isoformat()

        failures = self.failures

        last_method = self.last_method

        last_path = self.last_path

        last_status = self.last_status

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "paused_at": paused_at,
                "paused_until": paused_until,
                "failures": failures,
                "last_method": last_method,
                "last_path": last_path,
                "last_status": last_status,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        paused_at = datetime.datetime.fromisoformat(d.pop("paused_at"))

        paused_until = datetime.datetime.fromisoformat(d.pop("paused_until"))

        failures = d.pop("failures")

        last_method = d.pop("last_method")

        last_path = d.pop("last_path")

        last_status = d.pop("last_status")

        agent_connection_pause_view = cls(
            paused_at=paused_at,
            paused_until=paused_until,
            failures=failures,
            last_method=last_method,
            last_path=last_path,
            last_status=last_status,
        )

        agent_connection_pause_view.additional_properties = d
        return agent_connection_pause_view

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
