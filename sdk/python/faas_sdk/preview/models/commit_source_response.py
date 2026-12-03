from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.commit_source_response_contract_version import (
    CommitSourceResponseContractVersion,
    check_commit_source_response_contract_version,
)
from ..models.commit_source_response_destination import (
    CommitSourceResponseDestination,
    check_commit_source_response_destination,
)
from ..types import UNSET, Unset

T = TypeVar("T", bound="CommitSourceResponse")


@_attrs_define
class CommitSourceResponse:
    """Commit source destination, enabled state and latest bounded relay health observation."""

    id: UUID
    name: str
    enabled: bool
    contract_version: CommitSourceResponseContractVersion
    allow_tenant_selection: bool
    app_id: UUID | Unset = UNSET
    """Destination app. Absent after its app is permanently deleted."""
    operation_policy: str | Unset = UNSET
    """Immutable managed Operations policy. Absent for legacy internal sources and event destinations."""
    relay_status: str | Unset = UNSET
    last_checked_at: datetime.datetime | Unset = UNSET
    pending_events: int | Unset = UNSET
    blocked_events: int | Unset = UNSET
    oldest_pending_at: datetime.datetime | Unset = UNSET
    destination: CommitSourceResponseDestination | Unset = "operation"
    poll_interval_ms: int | Unset = UNSET
    """Configured poll interval in milliseconds for Postgres row-change sources."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        id = str(self.id)

        name = self.name

        enabled = self.enabled

        contract_version: int = self.contract_version

        allow_tenant_selection = self.allow_tenant_selection

        app_id: str | Unset = UNSET
        if not isinstance(self.app_id, Unset):
            app_id = str(self.app_id)

        operation_policy = self.operation_policy

        relay_status = self.relay_status

        last_checked_at: str | Unset = UNSET
        if not isinstance(self.last_checked_at, Unset):
            last_checked_at = self.last_checked_at.isoformat()

        pending_events = self.pending_events

        blocked_events = self.blocked_events

        oldest_pending_at: str | Unset = UNSET
        if not isinstance(self.oldest_pending_at, Unset):
            oldest_pending_at = self.oldest_pending_at.isoformat()

        destination: str | Unset = UNSET
        if not isinstance(self.destination, Unset):
            destination = self.destination

        poll_interval_ms = self.poll_interval_ms

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "id": id,
                "name": name,
                "enabled": enabled,
                "contract_version": contract_version,
                "allow_tenant_selection": allow_tenant_selection,
            }
        )
        if app_id is not UNSET:
            field_dict["app_id"] = app_id
        if operation_policy is not UNSET:
            field_dict["operation_policy"] = operation_policy
        if relay_status is not UNSET:
            field_dict["relay_status"] = relay_status
        if last_checked_at is not UNSET:
            field_dict["last_checked_at"] = last_checked_at
        if pending_events is not UNSET:
            field_dict["pending_events"] = pending_events
        if blocked_events is not UNSET:
            field_dict["blocked_events"] = blocked_events
        if oldest_pending_at is not UNSET:
            field_dict["oldest_pending_at"] = oldest_pending_at
        if destination is not UNSET:
            field_dict["destination"] = destination
        if poll_interval_ms is not UNSET:
            field_dict["poll_interval_ms"] = poll_interval_ms

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        id = UUID(d.pop("id"))

        name = d.pop("name")

        enabled = d.pop("enabled")

        contract_version = check_commit_source_response_contract_version(d.pop("contract_version"))

        allow_tenant_selection = d.pop("allow_tenant_selection")

        _app_id = d.pop("app_id", UNSET)
        app_id: UUID | Unset
        if isinstance(_app_id, Unset):
            app_id = UNSET
        else:
            app_id = UUID(_app_id)

        operation_policy = d.pop("operation_policy", UNSET)

        relay_status = d.pop("relay_status", UNSET)

        _last_checked_at = d.pop("last_checked_at", UNSET)
        last_checked_at: datetime.datetime | Unset
        if isinstance(_last_checked_at, Unset):
            last_checked_at = UNSET
        else:
            last_checked_at = datetime.datetime.fromisoformat(_last_checked_at)

        pending_events = d.pop("pending_events", UNSET)

        blocked_events = d.pop("blocked_events", UNSET)

        _oldest_pending_at = d.pop("oldest_pending_at", UNSET)
        oldest_pending_at: datetime.datetime | Unset
        if isinstance(_oldest_pending_at, Unset):
            oldest_pending_at = UNSET
        else:
            oldest_pending_at = datetime.datetime.fromisoformat(_oldest_pending_at)

        _destination = d.pop("destination", UNSET)
        destination: CommitSourceResponseDestination | Unset
        if isinstance(_destination, Unset):
            destination = UNSET
        else:
            destination = check_commit_source_response_destination(_destination)

        poll_interval_ms = d.pop("poll_interval_ms", UNSET)

        commit_source_response = cls(
            id=id,
            name=name,
            enabled=enabled,
            contract_version=contract_version,
            allow_tenant_selection=allow_tenant_selection,
            app_id=app_id,
            operation_policy=operation_policy,
            relay_status=relay_status,
            last_checked_at=last_checked_at,
            pending_events=pending_events,
            blocked_events=blocked_events,
            oldest_pending_at=oldest_pending_at,
            destination=destination,
            poll_interval_ms=poll_interval_ms,
        )

        commit_source_response.additional_properties = d
        return commit_source_response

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
