from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.app_blocked_egress_destination_reason import (
    AppBlockedEgressDestinationReason,
    check_app_blocked_egress_destination_reason,
)
from ..types import UNSET, Unset

T = TypeVar("T", bound="AppBlockedEgressDestination")


@_attrs_define
class AppBlockedEgressDestination:
    """One blocked destination with why it was blocked and how to allow it."""

    remote_ip: str
    remote_port: int
    protocol: str
    """Transport protocol, such as `tcp` or `udp`."""
    attempts: int
    """Logged attempts in the window. Repeats from one instance within 10 minutes count once."""
    first_seen: datetime.datetime
    last_seen: datetime.datetime
    reason: AppBlockedEgressDestinationReason
    """Why the attempt was blocked: `metadata_address` (link-local or
    cloud metadata), `internal_address` (private or other internal
    range), `non_tcp` (only TCP may leave an app), `mail_port` (SMTP
    25, or 465/587 to a destination outside the allowlist),
    `forbidden_port` (a port closed on every plan), `port_not_open`
    (outside 80, 443 and the app's extra ports), `outside_allowlist`,
    `unresolved_address` (an address the app never looked up through
    the platform resolver), or `other` (allowed by the current
    settings).
    """
    detail: str
    fix: str
    fix_command: str | Unset = UNSET
    """CLI command that changes the setting which would allow the destination, when one exists."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        remote_ip = self.remote_ip

        remote_port = self.remote_port

        protocol = self.protocol

        attempts = self.attempts

        first_seen = self.first_seen.isoformat()

        last_seen = self.last_seen.isoformat()

        reason: str = self.reason

        detail = self.detail

        fix = self.fix

        fix_command = self.fix_command

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "remote_ip": remote_ip,
                "remote_port": remote_port,
                "protocol": protocol,
                "attempts": attempts,
                "first_seen": first_seen,
                "last_seen": last_seen,
                "reason": reason,
                "detail": detail,
                "fix": fix,
            }
        )
        if fix_command is not UNSET:
            field_dict["fix_command"] = fix_command

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        remote_ip = d.pop("remote_ip")

        remote_port = d.pop("remote_port")

        protocol = d.pop("protocol")

        attempts = d.pop("attempts")

        first_seen = datetime.datetime.fromisoformat(d.pop("first_seen"))

        last_seen = datetime.datetime.fromisoformat(d.pop("last_seen"))

        reason = check_app_blocked_egress_destination_reason(d.pop("reason"))

        detail = d.pop("detail")

        fix = d.pop("fix")

        fix_command = d.pop("fix_command", UNSET)

        app_blocked_egress_destination = cls(
            remote_ip=remote_ip,
            remote_port=remote_port,
            protocol=protocol,
            attempts=attempts,
            first_seen=first_seen,
            last_seen=last_seen,
            reason=reason,
            detail=detail,
            fix=fix,
            fix_command=fix_command,
        )

        app_blocked_egress_destination.additional_properties = d
        return app_blocked_egress_destination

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
