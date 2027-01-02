from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.insight_import_status import InsightImportStatus, check_insight_import_status
from ..types import UNSET, Unset

T = TypeVar("T", bound="InsightImport")


@_attrs_define
class InsightImport:
    """One import of event history into an environment."""

    id: UUID
    name: str
    status: InsightImportStatus
    from_: datetime.datetime
    until: datetime.datetime
    next_batch: int
    """The number of the batch the import expects next."""
    accepted: int
    dropped: int
    created_at: datetime.datetime
    completed_at: datetime.datetime | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        id = str(self.id)

        name = self.name

        status: str = self.status

        from_ = self.from_.isoformat()

        until = self.until.isoformat()

        next_batch = self.next_batch

        accepted = self.accepted

        dropped = self.dropped

        created_at = self.created_at.isoformat()

        completed_at: str | Unset = UNSET
        if not isinstance(self.completed_at, Unset):
            completed_at = self.completed_at.isoformat()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "id": id,
                "name": name,
                "status": status,
                "from": from_,
                "until": until,
                "next_batch": next_batch,
                "accepted": accepted,
                "dropped": dropped,
                "created_at": created_at,
            }
        )
        if completed_at is not UNSET:
            field_dict["completed_at"] = completed_at

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        id = UUID(d.pop("id"))

        name = d.pop("name")

        status = check_insight_import_status(d.pop("status"))

        from_ = datetime.datetime.fromisoformat(d.pop("from"))

        until = datetime.datetime.fromisoformat(d.pop("until"))

        next_batch = d.pop("next_batch")

        accepted = d.pop("accepted")

        dropped = d.pop("dropped")

        created_at = datetime.datetime.fromisoformat(d.pop("created_at"))

        _completed_at = d.pop("completed_at", UNSET)
        completed_at: datetime.datetime | Unset
        if isinstance(_completed_at, Unset):
            completed_at = UNSET
        else:
            completed_at = datetime.datetime.fromisoformat(_completed_at)

        insight_import = cls(
            id=id,
            name=name,
            status=status,
            from_=from_,
            until=until,
            next_batch=next_batch,
            accepted=accepted,
            dropped=dropped,
            created_at=created_at,
            completed_at=completed_at,
        )

        insight_import.additional_properties = d
        return insight_import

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
