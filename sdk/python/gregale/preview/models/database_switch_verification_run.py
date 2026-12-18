from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.database_switch_probe import DatabaseSwitchProbe


T = TypeVar("T", bound="DatabaseSwitchVerificationRun")


@_attrs_define
class DatabaseSwitchVerificationRun:
    """A production verification attempt with its outcome, observation window, and latest probe results."""

    id: UUID
    status: str
    """One of checking, passed, failed or skipped."""
    started_at: datetime.datetime
    rounds: int
    successes: int
    """Current streak of successful rounds."""
    finished_at: datetime.datetime | Unset = UNSET
    stable_since: datetime.datetime | Unset = UNSET
    code: str | Unset = UNSET
    probes: list[DatabaseSwitchProbe] | Unset = UNSET
    """Observations from the latest round."""
    last_failure: DatabaseSwitchProbe | Unset = UNSET
    """One HTTP probe and its deployment attribution during production verification."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        id = str(self.id)

        status = self.status

        started_at = self.started_at.isoformat()

        rounds = self.rounds

        successes = self.successes

        finished_at: str | Unset = UNSET
        if not isinstance(self.finished_at, Unset):
            finished_at = self.finished_at.isoformat()

        stable_since: str | Unset = UNSET
        if not isinstance(self.stable_since, Unset):
            stable_since = self.stable_since.isoformat()

        code = self.code

        probes: list[dict[str, Any]] | Unset = UNSET
        if not isinstance(self.probes, Unset):
            probes = []
            for probes_item_data in self.probes:
                probes_item = probes_item_data.to_dict()
                probes.append(probes_item)

        last_failure: dict[str, Any] | Unset = UNSET
        if not isinstance(self.last_failure, Unset):
            last_failure = self.last_failure.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "id": id,
                "status": status,
                "started_at": started_at,
                "rounds": rounds,
                "successes": successes,
            }
        )
        if finished_at is not UNSET:
            field_dict["finished_at"] = finished_at
        if stable_since is not UNSET:
            field_dict["stable_since"] = stable_since
        if code is not UNSET:
            field_dict["code"] = code
        if probes is not UNSET:
            field_dict["probes"] = probes
        if last_failure is not UNSET:
            field_dict["last_failure"] = last_failure

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.database_switch_probe import DatabaseSwitchProbe

        d = dict(src_dict)
        id = UUID(d.pop("id"))

        status = d.pop("status")

        started_at = datetime.datetime.fromisoformat(d.pop("started_at"))

        rounds = d.pop("rounds")

        successes = d.pop("successes")

        _finished_at = d.pop("finished_at", UNSET)
        finished_at: datetime.datetime | Unset
        if isinstance(_finished_at, Unset):
            finished_at = UNSET
        else:
            finished_at = datetime.datetime.fromisoformat(_finished_at)

        _stable_since = d.pop("stable_since", UNSET)
        stable_since: datetime.datetime | Unset
        if isinstance(_stable_since, Unset):
            stable_since = UNSET
        else:
            stable_since = datetime.datetime.fromisoformat(_stable_since)

        code = d.pop("code", UNSET)

        _probes = d.pop("probes", UNSET)
        probes: list[DatabaseSwitchProbe] | Unset = UNSET
        if _probes is not UNSET:
            probes = []
            for probes_item_data in _probes:
                probes_item = DatabaseSwitchProbe.from_dict(probes_item_data)

                probes.append(probes_item)

        _last_failure = d.pop("last_failure", UNSET)
        last_failure: DatabaseSwitchProbe | Unset
        if isinstance(_last_failure, Unset):
            last_failure = UNSET
        else:
            last_failure = DatabaseSwitchProbe.from_dict(_last_failure)

        database_switch_verification_run = cls(
            id=id,
            status=status,
            started_at=started_at,
            rounds=rounds,
            successes=successes,
            finished_at=finished_at,
            stable_since=stable_since,
            code=code,
            probes=probes,
            last_failure=last_failure,
        )

        database_switch_verification_run.additional_properties = d
        return database_switch_verification_run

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
