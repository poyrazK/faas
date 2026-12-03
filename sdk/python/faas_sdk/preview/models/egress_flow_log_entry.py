from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.egress_flow_log_entry_protocol import EgressFlowLogEntryProtocol, check_egress_flow_log_entry_protocol
from ..types import UNSET, Unset

T = TypeVar("T", bound="EgressFlowLogEntry")


@_attrs_define
class EgressFlowLogEntry:
    """A destination address and port a tenant guest opened a new flow to, or tried to and was blocked."""

    observed_at: datetime.datetime
    node: str
    account_id: str
    app_id: str
    instance_id: str
    remote_ip: str
    remote_port: int
    protocol: EgressFlowLogEntryProtocol
    blocked: bool
    """The egress policy dropped this attempt."""
    source_ip: str | Unset = UNSET
    """The static egress address the flow left from; absent for the node's shared egress address."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        observed_at = self.observed_at.isoformat()

        node = self.node

        account_id = self.account_id

        app_id = self.app_id

        instance_id = self.instance_id

        remote_ip = self.remote_ip

        remote_port = self.remote_port

        protocol: str = self.protocol

        blocked = self.blocked

        source_ip = self.source_ip

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "observed_at": observed_at,
                "node": node,
                "account_id": account_id,
                "app_id": app_id,
                "instance_id": instance_id,
                "remote_ip": remote_ip,
                "remote_port": remote_port,
                "protocol": protocol,
                "blocked": blocked,
            }
        )
        if source_ip is not UNSET:
            field_dict["source_ip"] = source_ip

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        observed_at = datetime.datetime.fromisoformat(d.pop("observed_at"))

        node = d.pop("node")

        account_id = d.pop("account_id")

        app_id = d.pop("app_id")

        instance_id = d.pop("instance_id")

        remote_ip = d.pop("remote_ip")

        remote_port = d.pop("remote_port")

        protocol = check_egress_flow_log_entry_protocol(d.pop("protocol"))

        blocked = d.pop("blocked")

        source_ip = d.pop("source_ip", UNSET)

        egress_flow_log_entry = cls(
            observed_at=observed_at,
            node=node,
            account_id=account_id,
            app_id=app_id,
            instance_id=instance_id,
            remote_ip=remote_ip,
            remote_port=remote_port,
            protocol=protocol,
            blocked=blocked,
            source_ip=source_ip,
        )

        egress_flow_log_entry.additional_properties = d
        return egress_flow_log_entry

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
