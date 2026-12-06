from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.secret_rotation_policy_kind import SecretRotationPolicyKind, check_secret_rotation_policy_kind
from ..types import UNSET, Unset

T = TypeVar("T", bound="SecretRotationPolicy")


@_attrs_define
class SecretRotationPolicy:
    """One stored rotation policy, its target named by slug (see SecretRotationTarget)."""

    kind: SecretRotationPolicyKind
    every_days: int
    updated_at: datetime.datetime
    app: str | Unset = UNSET
    scope: str | Unset = UNSET
    group: str | Unset = UNSET
    project: str | Unset = UNSET
    environment: str | Unset = UNSET
    default: bool | Unset = UNSET
    key: str | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        kind: str = self.kind

        every_days = self.every_days

        updated_at = self.updated_at.isoformat()

        app = self.app

        scope = self.scope

        group = self.group

        project = self.project

        environment = self.environment

        default = self.default

        key = self.key

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "kind": kind,
                "every_days": every_days,
                "updated_at": updated_at,
            }
        )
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
        kind = check_secret_rotation_policy_kind(d.pop("kind"))

        every_days = d.pop("every_days")

        updated_at = datetime.datetime.fromisoformat(d.pop("updated_at"))

        app = d.pop("app", UNSET)

        scope = d.pop("scope", UNSET)

        group = d.pop("group", UNSET)

        project = d.pop("project", UNSET)

        environment = d.pop("environment", UNSET)

        default = d.pop("default", UNSET)

        key = d.pop("key", UNSET)

        secret_rotation_policy = cls(
            kind=kind,
            every_days=every_days,
            updated_at=updated_at,
            app=app,
            scope=scope,
            group=group,
            project=project,
            environment=environment,
            default=default,
            key=key,
        )

        secret_rotation_policy.additional_properties = d
        return secret_rotation_policy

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
