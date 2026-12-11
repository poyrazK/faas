from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

T = TypeVar("T", bound="CreateSecretGroupLinkRequest")


@_attrs_define
class CreateSecretGroupLinkRequest:
    """Either project and environment, or app with an optional scope (default "default")."""

    project: str | Unset = UNSET
    """Slug of the project whose environment receives the keys."""
    environment: str | Unset = UNSET
    """Slug of that project environment."""
    app: str | Unset = UNSET
    """Slug of the app that receives the keys."""
    scope: str | Unset = UNSET
    """The app's deployment scope; default "default"."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        project = self.project

        environment = self.environment

        app = self.app

        scope = self.scope

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update({})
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
        project = d.pop("project", UNSET)

        environment = d.pop("environment", UNSET)

        app = d.pop("app", UNSET)

        scope = d.pop("scope", UNSET)

        create_secret_group_link_request = cls(
            project=project,
            environment=environment,
            app=app,
            scope=scope,
        )

        create_secret_group_link_request.additional_properties = d
        return create_secret_group_link_request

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
