from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.org_move_request_kind import OrgMoveRequestKind, check_org_move_request_kind
from ..types import UNSET, Unset

T = TypeVar("T", bound="OrgMoveRequest")


@_attrs_define
class OrgMoveRequest:
    """POST /v1/orgs/{slug}/moves body."""

    kind: OrgMoveRequestKind
    """A project moves with every app in it; `app` moves one app that is not in a project."""
    name: str
    """The project's slug in `from_org`, or the app's slug."""
    from_org: str | Unset = UNSET
    """Slug of the organization the project or app is in now, a personal account's included. Omitted, an app is
    found by its slug and a project in the caller's personal account."""
    dry_run: bool | Unset = UNSET
    """Run every check and list what would move without moving it."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        kind: str = self.kind

        name = self.name

        from_org = self.from_org

        dry_run = self.dry_run

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "kind": kind,
                "name": name,
            }
        )
        if from_org is not UNSET:
            field_dict["from_org"] = from_org
        if dry_run is not UNSET:
            field_dict["dry_run"] = dry_run

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        kind = check_org_move_request_kind(d.pop("kind"))

        name = d.pop("name")

        from_org = d.pop("from_org", UNSET)

        dry_run = d.pop("dry_run", UNSET)

        org_move_request = cls(
            kind=kind,
            name=name,
            from_org=from_org,
            dry_run=dry_run,
        )

        org_move_request.additional_properties = d
        return org_move_request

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
