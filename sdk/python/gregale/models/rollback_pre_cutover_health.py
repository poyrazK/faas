from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.database_switch_probe import DatabaseSwitchProbe


T = TypeVar("T", bound="RollbackPreCutoverHealth")


@_attrs_define
class RollbackPreCutoverHealth:
    """Attributed GET checks of the prepared revision while its traffic weight is zero. Routing requires fresh evidence for
    every saved path.

    """

    status: str
    """ One of pending, checking, passed or failed. """
    started_at: datetime.datetime | Unset = UNSET
    checked_at: datetime.datetime | Unset = UNSET
    probes: list[DatabaseSwitchProbe] | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        status = self.status

        started_at: str | Unset = UNSET
        if not isinstance(self.started_at, Unset):
            started_at = self.started_at.isoformat()

        checked_at: str | Unset = UNSET
        if not isinstance(self.checked_at, Unset):
            checked_at = self.checked_at.isoformat()

        probes: list[dict[str, Any]] | Unset = UNSET
        if not isinstance(self.probes, Unset):
            probes = []
            for probes_item_data in self.probes:
                probes_item = probes_item_data.to_dict()
                probes.append(probes_item)

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "status": status,
            }
        )
        if started_at is not UNSET:
            field_dict["started_at"] = started_at
        if checked_at is not UNSET:
            field_dict["checked_at"] = checked_at
        if probes is not UNSET:
            field_dict["probes"] = probes

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.database_switch_probe import DatabaseSwitchProbe

        d = dict(src_dict)
        status = d.pop("status")

        _started_at = d.pop("started_at", UNSET)
        started_at: datetime.datetime | Unset
        if isinstance(_started_at, Unset):
            started_at = UNSET
        else:
            started_at = datetime.datetime.fromisoformat(_started_at)

        _checked_at = d.pop("checked_at", UNSET)
        checked_at: datetime.datetime | Unset
        if isinstance(_checked_at, Unset):
            checked_at = UNSET
        else:
            checked_at = datetime.datetime.fromisoformat(_checked_at)

        _probes = d.pop("probes", UNSET)
        probes: list[DatabaseSwitchProbe] | Unset = UNSET
        if _probes is not UNSET:
            probes = []
            for probes_item_data in _probes:
                probes_item = DatabaseSwitchProbe.from_dict(probes_item_data)

                probes.append(probes_item)

        rollback_pre_cutover_health = cls(
            status=status,
            started_at=started_at,
            checked_at=checked_at,
            probes=probes,
        )

        rollback_pre_cutover_health.additional_properties = d
        return rollback_pre_cutover_health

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
