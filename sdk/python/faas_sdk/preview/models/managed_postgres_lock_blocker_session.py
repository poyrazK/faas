from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

T = TypeVar("T", bound="ManagedPostgresLockBlockerSession")


@_attrs_define
class ManagedPostgresLockBlockerSession:
    """Session context from the same primary activity sample as the lock relationships."""

    pid: int
    state: str
    """ PostgreSQL session state. """
    waiting_on_lock: bool
    """ Whether the blocker was also waiting on a lock. """
    transaction_age_ms: int | Unset = UNSET
    """ Age of the open transaction at sample time. """
    application_name: str | Unset = UNSET
    """ Client-reported application name from the same activity sample. """
    wait_event_type: str | Unset = UNSET
    """ PostgreSQL wait event type at sample time. """
    wait_event: str | Unset = UNSET
    """ PostgreSQL wait event at sample time. """
    backend_start: datetime.datetime | Unset = UNSET
    """ Start time of the PostgreSQL client backend. """
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        pid = self.pid

        state = self.state

        waiting_on_lock = self.waiting_on_lock

        transaction_age_ms = self.transaction_age_ms

        application_name = self.application_name

        wait_event_type = self.wait_event_type

        wait_event = self.wait_event

        backend_start: str | Unset = UNSET
        if not isinstance(self.backend_start, Unset):
            backend_start = self.backend_start.isoformat()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "pid": pid,
                "state": state,
                "waiting_on_lock": waiting_on_lock,
            }
        )
        if transaction_age_ms is not UNSET:
            field_dict["transaction_age_ms"] = transaction_age_ms
        if application_name is not UNSET:
            field_dict["application_name"] = application_name
        if wait_event_type is not UNSET:
            field_dict["wait_event_type"] = wait_event_type
        if wait_event is not UNSET:
            field_dict["wait_event"] = wait_event
        if backend_start is not UNSET:
            field_dict["backend_start"] = backend_start

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        pid = d.pop("pid")

        state = d.pop("state")

        waiting_on_lock = d.pop("waiting_on_lock")

        transaction_age_ms = d.pop("transaction_age_ms", UNSET)

        application_name = d.pop("application_name", UNSET)

        wait_event_type = d.pop("wait_event_type", UNSET)

        wait_event = d.pop("wait_event", UNSET)

        _backend_start = d.pop("backend_start", UNSET)
        backend_start: datetime.datetime | Unset
        if isinstance(_backend_start, Unset):
            backend_start = UNSET
        else:
            backend_start = datetime.datetime.fromisoformat(_backend_start)

        managed_postgres_lock_blocker_session = cls(
            pid=pid,
            state=state,
            waiting_on_lock=waiting_on_lock,
            transaction_age_ms=transaction_age_ms,
            application_name=application_name,
            wait_event_type=wait_event_type,
            wait_event=wait_event,
            backend_start=backend_start,
        )

        managed_postgres_lock_blocker_session.additional_properties = d
        return managed_postgres_lock_blocker_session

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
