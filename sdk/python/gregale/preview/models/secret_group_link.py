from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.secret_group_link_target import SecretGroupLinkTarget, check_secret_group_link_target
from ..types import UNSET, Unset

T = TypeVar("T", bound="SecretGroupLink")


@_attrs_define
class SecretGroupLink:
    """One place a secret group's keys reach."""

    id: str
    target: SecretGroupLinkTarget
    created_at: datetime.datetime
    project: str | Unset = UNSET
    """Project slug of an environment link."""
    environment: str | Unset = UNSET
    """Project environment slug of an environment link."""
    app: str | Unset = UNSET
    """App slug of an app link."""
    scope: str | Unset = UNSET
    """Deployment scope of an app link."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        id = self.id

        target: str = self.target

        created_at = self.created_at.isoformat()

        project = self.project

        environment = self.environment

        app = self.app

        scope = self.scope

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "id": id,
                "target": target,
                "created_at": created_at,
            }
        )
        if project is not UNSET:
            field_dict["project"] = project
        if environment is not UNSET:
            field_dict["environment"] = environment
        if app is not UNSET:
            field_dict["app"] = app
        if scope is not UNSET:
            field_dict["scope"] = scope

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        id = d.pop("id")

        target = check_secret_group_link_target(d.pop("target"))

        created_at = datetime.datetime.fromisoformat(d.pop("created_at"))

        project = d.pop("project", UNSET)

        environment = d.pop("environment", UNSET)

        app = d.pop("app", UNSET)

        scope = d.pop("scope", UNSET)

        secret_group_link = cls(
            id=id,
            target=target,
            created_at=created_at,
            project=project,
            environment=environment,
            app=app,
            scope=scope,
        )

        secret_group_link.additional_properties = d
        return secret_group_link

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
