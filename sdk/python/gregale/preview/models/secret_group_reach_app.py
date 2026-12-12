from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar, cast

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

T = TypeVar("T", bound="SecretGroupReachApp")


@_attrs_define
class SecretGroupReachApp:
    """One app scope a secret group reaches."""

    app: str
    scope: str
    instances: int
    """Booted instances that hold their environment."""
    stale_instances: int
    """Instances that booted before the latest value change."""
    overridden_keys: list[str] | Unset = UNSET
    """The group's keys this app scope sets itself. Its own value wins, so the group's value does not reach it."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        app = self.app

        scope = self.scope

        instances = self.instances

        stale_instances = self.stale_instances

        overridden_keys: list[str] | Unset = UNSET
        if not isinstance(self.overridden_keys, Unset):
            overridden_keys = self.overridden_keys

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "app": app,
                "scope": scope,
                "instances": instances,
                "stale_instances": stale_instances,
            }
        )
        if overridden_keys is not UNSET:
            field_dict["overridden_keys"] = overridden_keys

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        app = d.pop("app")

        scope = d.pop("scope")

        instances = d.pop("instances")

        stale_instances = d.pop("stale_instances")

        overridden_keys = cast(list[str], d.pop("overridden_keys", UNSET))

        secret_group_reach_app = cls(
            app=app,
            scope=scope,
            instances=instances,
            stale_instances=stale_instances,
            overridden_keys=overridden_keys,
        )

        secret_group_reach_app.additional_properties = d
        return secret_group_reach_app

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
