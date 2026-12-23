from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.unfinished_item_kind import UnfinishedItemKind, check_unfinished_item_kind
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.unfinished_next import UnfinishedNext


T = TypeVar("T", bound="UnfinishedItem")


@_attrs_define
class UnfinishedItem:
    """One flow in progress and the step that continues it."""

    kind: UnfinishedItemKind
    """The flow. New kinds may be added; skip unknown ones."""
    status: str
    """The flow's own status."""
    updated_at: datetime.datetime
    summary: str
    """One line for people."""
    next_: UnfinishedNext
    """The step that continues an unfinished item."""
    operation_id: str | Unset = UNSET
    """First Git preview operation to continue."""
    id: str | Unset = UNSET
    """The agent approval request, release schedule or environment promotion the item names."""
    project: str | Unset = UNSET
    """Project slug of an environment promotion."""
    environment: str | Unset = UNSET
    """Target environment of an environment promotion."""
    deployment_id: str | Unset = UNSET
    app: str | Unset = UNSET
    """Slug of the app the flow deploys."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        kind: str = self.kind

        status = self.status

        updated_at = self.updated_at.isoformat()

        summary = self.summary

        next_ = self.next_.to_dict()

        operation_id = self.operation_id

        id = self.id

        project = self.project

        environment = self.environment

        deployment_id = self.deployment_id

        app = self.app

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "kind": kind,
                "status": status,
                "updated_at": updated_at,
                "summary": summary,
                "next": next_,
            }
        )
        if operation_id is not UNSET:
            field_dict["operation_id"] = operation_id
        if id is not UNSET:
            field_dict["id"] = id
        if project is not UNSET:
            field_dict["project"] = project
        if environment is not UNSET:
            field_dict["environment"] = environment
        if deployment_id is not UNSET:
            field_dict["deployment_id"] = deployment_id
        if app is not UNSET:
            field_dict["app"] = app

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.unfinished_next import UnfinishedNext

        d = dict(src_dict)
        kind = check_unfinished_item_kind(d.pop("kind"))

        status = d.pop("status")

        updated_at = datetime.datetime.fromisoformat(d.pop("updated_at"))

        summary = d.pop("summary")

        next_ = UnfinishedNext.from_dict(d.pop("next"))

        operation_id = d.pop("operation_id", UNSET)

        id = d.pop("id", UNSET)

        project = d.pop("project", UNSET)

        environment = d.pop("environment", UNSET)

        deployment_id = d.pop("deployment_id", UNSET)

        app = d.pop("app", UNSET)

        unfinished_item = cls(
            kind=kind,
            status=status,
            updated_at=updated_at,
            summary=summary,
            next_=next_,
            operation_id=operation_id,
            id=id,
            project=project,
            environment=environment,
            deployment_id=deployment_id,
            app=app,
        )

        unfinished_item.additional_properties = d
        return unfinished_item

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
