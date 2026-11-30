from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.org_move_response_kind import OrgMoveResponseKind, check_org_move_response_kind

T = TypeVar("T", bound="OrgMoveResponse")


@_attrs_define
class OrgMoveResponse:
    """A committed move."""

    id: UUID
    kind: OrgMoveResponseKind
    name: str
    from_org: str
    to_org: str
    app_ids: list[UUID]
    database_ids: list[UUID]
    """Managed PostgreSQL databases that moved with the apps."""
    created_at: datetime.datetime
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        id = str(self.id)

        kind: str = self.kind

        name = self.name

        from_org = self.from_org

        to_org = self.to_org

        app_ids = []
        for app_ids_item_data in self.app_ids:
            app_ids_item = str(app_ids_item_data)
            app_ids.append(app_ids_item)

        database_ids = []
        for database_ids_item_data in self.database_ids:
            database_ids_item = str(database_ids_item_data)
            database_ids.append(database_ids_item)

        created_at = self.created_at.isoformat()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "id": id,
                "kind": kind,
                "name": name,
                "from_org": from_org,
                "to_org": to_org,
                "app_ids": app_ids,
                "database_ids": database_ids,
                "created_at": created_at,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        id = UUID(d.pop("id"))

        kind = check_org_move_response_kind(d.pop("kind"))

        name = d.pop("name")

        from_org = d.pop("from_org")

        to_org = d.pop("to_org")

        app_ids = []
        _app_ids = d.pop("app_ids")
        for app_ids_item_data in _app_ids:
            app_ids_item = UUID(app_ids_item_data)

            app_ids.append(app_ids_item)

        database_ids = []
        _database_ids = d.pop("database_ids")
        for database_ids_item_data in _database_ids:
            database_ids_item = UUID(database_ids_item_data)

            database_ids.append(database_ids_item)

        created_at = datetime.datetime.fromisoformat(d.pop("created_at"))

        org_move_response = cls(
            id=id,
            kind=kind,
            name=name,
            from_org=from_org,
            to_org=to_org,
            app_ids=app_ids,
            database_ids=database_ids,
            created_at=created_at,
        )

        org_move_response.additional_properties = d
        return org_move_response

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
