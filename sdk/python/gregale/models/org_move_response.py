from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import Any, TypeVar, cast
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.org_move_response_kind import OrgMoveResponseKind, check_org_move_response_kind
from ..types import UNSET, Unset

T = TypeVar("T", bound="OrgMoveResponse")


@_attrs_define
class OrgMoveResponse:
    """A committed move, or what a dry run would move. A dry run records nothing, so it has no id or created_at."""

    kind: OrgMoveResponseKind
    name: str
    from_org: str
    to_org: str
    app_ids: list[UUID]
    database_ids: list[UUID]
    """Managed PostgreSQL databases that moved with the apps."""
    id: UUID | Unset = UNSET
    created_at: datetime.datetime | Unset = UNSET
    apps: list[str] | Unset = UNSET
    """Slugs of the apps that moved, in `app_ids` order."""
    databases: list[str] | Unset = UNSET
    """Names of the databases that moved, in `database_ids` order."""
    dry_run: bool | Unset = UNSET
    """Set when the request was a dry run; nothing moved."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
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

        id: str | Unset = UNSET
        if not isinstance(self.id, Unset):
            id = str(self.id)

        created_at: str | Unset = UNSET
        if not isinstance(self.created_at, Unset):
            created_at = self.created_at.isoformat()

        apps: list[str] | Unset = UNSET
        if not isinstance(self.apps, Unset):
            apps = self.apps

        databases: list[str] | Unset = UNSET
        if not isinstance(self.databases, Unset):
            databases = self.databases

        dry_run = self.dry_run

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "kind": kind,
                "name": name,
                "from_org": from_org,
                "to_org": to_org,
                "app_ids": app_ids,
                "database_ids": database_ids,
            }
        )
        if id is not UNSET:
            field_dict["id"] = id
        if created_at is not UNSET:
            field_dict["created_at"] = created_at
        if apps is not UNSET:
            field_dict["apps"] = apps
        if databases is not UNSET:
            field_dict["databases"] = databases
        if dry_run is not UNSET:
            field_dict["dry_run"] = dry_run

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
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

        _id = d.pop("id", UNSET)
        id: UUID | Unset
        if isinstance(_id, Unset):
            id = UNSET
        else:
            id = UUID(_id)

        _created_at = d.pop("created_at", UNSET)
        created_at: datetime.datetime | Unset
        if isinstance(_created_at, Unset):
            created_at = UNSET
        else:
            created_at = datetime.datetime.fromisoformat(_created_at)

        apps = cast(list[str], d.pop("apps", UNSET))

        databases = cast(list[str], d.pop("databases", UNSET))

        dry_run = d.pop("dry_run", UNSET)

        org_move_response = cls(
            kind=kind,
            name=name,
            from_org=from_org,
            to_org=to_org,
            app_ids=app_ids,
            database_ids=database_ids,
            id=id,
            created_at=created_at,
            apps=apps,
            databases=databases,
            dry_run=dry_run,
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
