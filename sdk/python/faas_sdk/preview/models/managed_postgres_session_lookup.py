from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.managed_postgres_session_lookup_status import (
    ManagedPostgresSessionLookupStatus,
    check_managed_postgres_session_lookup_status,
)
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.managed_postgres_session import ManagedPostgresSession


T = TypeVar("T", bound="ManagedPostgresSessionLookup")


@_attrs_define
class ManagedPostgresSessionLookup:
    """Result of an exact session inspection on the selected primary."""

    pid: int
    status: ManagedPostgresSessionLookupStatus
    sampled_at: datetime.datetime | Unset = UNSET
    session: ManagedPostgresSession | Unset = UNSET
    """ Connection and execution state for a sampled database session. """
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        pid = self.pid

        status: str = self.status

        sampled_at: str | Unset = UNSET
        if not isinstance(self.sampled_at, Unset):
            sampled_at = self.sampled_at.isoformat()

        session: dict[str, Any] | Unset = UNSET
        if not isinstance(self.session, Unset):
            session = self.session.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "pid": pid,
                "status": status,
            }
        )
        if sampled_at is not UNSET:
            field_dict["sampled_at"] = sampled_at
        if session is not UNSET:
            field_dict["session"] = session

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.managed_postgres_session import ManagedPostgresSession

        d = dict(src_dict)
        pid = d.pop("pid")

        status = check_managed_postgres_session_lookup_status(d.pop("status"))

        _sampled_at = d.pop("sampled_at", UNSET)
        sampled_at: datetime.datetime | Unset
        if isinstance(_sampled_at, Unset):
            sampled_at = UNSET
        else:
            sampled_at = datetime.datetime.fromisoformat(_sampled_at)

        _session = d.pop("session", UNSET)
        session: ManagedPostgresSession | Unset
        if isinstance(_session, Unset):
            session = UNSET
        else:
            session = ManagedPostgresSession.from_dict(_session)

        managed_postgres_session_lookup = cls(
            pid=pid,
            status=status,
            sampled_at=sampled_at,
            session=session,
        )

        managed_postgres_session_lookup.additional_properties = d
        return managed_postgres_session_lookup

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
