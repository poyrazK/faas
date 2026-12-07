from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

T = TypeVar("T", bound="SecretRotationTarget")


@_attrs_define
class SecretRotationTarget:
    """What a rotation policy covers; its fields are part of SetSecretRotationPolicyRequest and SecretRotationPolicy."""

    app: str | Unset = UNSET
    """Slug of the app the policy targets."""
    scope: str | Unset = UNSET
    """With app: deployment scope (default: default)."""
    group: str | Unset = UNSET
    """Secret group name."""
    project: str | Unset = UNSET
    """Slug of the project the policy targets."""
    environment: str | Unset = UNSET
    """With project: environment slug."""
    default: bool | Unset = UNSET
    """The owner default, for every key without its own policy."""
    key: str | Unset = UNSET
    """The key; absent for the owner default."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        app = self.app

        scope = self.scope

        group = self.group

        project = self.project

        environment = self.environment

        default = self.default

        key = self.key

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update({})
        if app is not UNSET:
            field_dict["app"] = app
        if scope is not UNSET:
            field_dict["scope"] = scope
        if group is not UNSET:
            field_dict["group"] = group
        if project is not UNSET:
            field_dict["project"] = project
        if environment is not UNSET:
            field_dict["environment"] = environment
        if default is not UNSET:
            field_dict["default"] = default
        if key is not UNSET:
            field_dict["key"] = key

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        app = d.pop("app", UNSET)

        scope = d.pop("scope", UNSET)

        group = d.pop("group", UNSET)

        project = d.pop("project", UNSET)

        environment = d.pop("environment", UNSET)

        default = d.pop("default", UNSET)

        key = d.pop("key", UNSET)

        secret_rotation_target = cls(
            app=app,
            scope=scope,
            group=group,
            project=project,
            environment=environment,
            default=default,
            key=key,
        )

        secret_rotation_target.additional_properties = d
        return secret_rotation_target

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
