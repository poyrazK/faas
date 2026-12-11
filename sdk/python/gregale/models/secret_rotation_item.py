from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.secret_rotation_item_kind import SecretRotationItemKind, check_secret_rotation_item_kind
from ..models.secret_rotation_item_policy_source import (
    SecretRotationItemPolicySource,
    check_secret_rotation_item_policy_source,
)
from ..models.secret_rotation_item_status import SecretRotationItemStatus, check_secret_rotation_item_status
from ..types import UNSET, Unset

T = TypeVar("T", bound="SecretRotationItem")


@_attrs_define
class SecretRotationItem:
    """One sealed key with a rotation policy; the target fields are those of SecretRotationTarget. Never a value."""

    kind: SecretRotationItemKind
    value_changed_at: datetime.datetime
    every_days: int
    policy_source: SecretRotationItemPolicySource
    """Whether the key's own policy or the owner default covers it."""
    due_at: datetime.datetime
    status: SecretRotationItemStatus
    app: str | Unset = UNSET
    scope: str | Unset = UNSET
    group: str | Unset = UNSET
    project: str | Unset = UNSET
    environment: str | Unset = UNSET
    default: bool | Unset = UNSET
    key: str | Unset = UNSET
    overdue_days: int | Unset = UNSET
    """Whole days past due; absent unless overdue."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        kind: str = self.kind

        value_changed_at = self.value_changed_at.isoformat()

        every_days = self.every_days

        policy_source: str = self.policy_source

        due_at = self.due_at.isoformat()

        status: str = self.status

        app = self.app

        scope = self.scope

        group = self.group

        project = self.project

        environment = self.environment

        default = self.default

        key = self.key

        overdue_days = self.overdue_days

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "kind": kind,
                "value_changed_at": value_changed_at,
                "every_days": every_days,
                "policy_source": policy_source,
                "due_at": due_at,
                "status": status,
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
        if overdue_days is not UNSET:
            field_dict["overdue_days"] = overdue_days

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        kind = check_secret_rotation_item_kind(d.pop("kind"))

        value_changed_at = datetime.datetime.fromisoformat(d.pop("value_changed_at"))

        every_days = d.pop("every_days")

        policy_source = check_secret_rotation_item_policy_source(d.pop("policy_source"))

        due_at = datetime.datetime.fromisoformat(d.pop("due_at"))

        status = check_secret_rotation_item_status(d.pop("status"))

        app = d.pop("app", UNSET)

        scope = d.pop("scope", UNSET)

        group = d.pop("group", UNSET)

        project = d.pop("project", UNSET)

        environment = d.pop("environment", UNSET)

        default = d.pop("default", UNSET)

        key = d.pop("key", UNSET)

        overdue_days = d.pop("overdue_days", UNSET)

        secret_rotation_item = cls(
            kind=kind,
            value_changed_at=value_changed_at,
            every_days=every_days,
            policy_source=policy_source,
            due_at=due_at,
            status=status,
            app=app,
            scope=scope,
            group=group,
            project=project,
            environment=environment,
            default=default,
            key=key,
            overdue_days=overdue_days,
        )

        secret_rotation_item.additional_properties = d
        return secret_rotation_item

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
