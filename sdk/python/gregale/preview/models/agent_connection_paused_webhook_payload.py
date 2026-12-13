from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

T = TypeVar("T", bound="AgentConnectionPausedWebhookPayload")


@_attrs_define
class AgentConnectionPausedWebhookPayload:
    """Delivered with agent.connection.paused: an agent connection's failure breaker paused its writes, at most once per
    connection an hour. It never carries a request or response body.

    """

    key_id: UUID
    """The paused agent key."""
    agent_name: str
    """The connection's label."""
    failures: int
    """Failed writes in a row that paused it."""
    last_method: str
    """HTTP method of the last failed write."""
    last_path: str
    """Path of the last failed write."""
    last_status: int
    """Status the last failed write answered."""
    paused_until: datetime.datetime
    """When its writes resume by themselves."""
    org_id: UUID | Unset = UNSET
    """The organization the key acts in, when it acts in one."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        key_id = str(self.key_id)

        agent_name = self.agent_name

        failures = self.failures

        last_method = self.last_method

        last_path = self.last_path

        last_status = self.last_status

        paused_until = self.paused_until.isoformat()

        org_id: str | Unset = UNSET
        if not isinstance(self.org_id, Unset):
            org_id = str(self.org_id)

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "key_id": key_id,
                "agent_name": agent_name,
                "failures": failures,
                "last_method": last_method,
                "last_path": last_path,
                "last_status": last_status,
                "paused_until": paused_until,
            }
        )
        if org_id is not UNSET:
            field_dict["org_id"] = org_id

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        key_id = UUID(d.pop("key_id"))

        agent_name = d.pop("agent_name")

        failures = d.pop("failures")

        last_method = d.pop("last_method")

        last_path = d.pop("last_path")

        last_status = d.pop("last_status")

        paused_until = datetime.datetime.fromisoformat(d.pop("paused_until"))

        _org_id = d.pop("org_id", UNSET)
        org_id: UUID | Unset
        if isinstance(_org_id, Unset):
            org_id = UNSET
        else:
            org_id = UUID(_org_id)

        agent_connection_paused_webhook_payload = cls(
            key_id=key_id,
            agent_name=agent_name,
            failures=failures,
            last_method=last_method,
            last_path=last_path,
            last_status=last_status,
            paused_until=paused_until,
            org_id=org_id,
        )

        agent_connection_paused_webhook_payload.additional_properties = d
        return agent_connection_paused_webhook_payload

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
