from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.secret_sync_target_kind import SecretSyncTargetKind, check_secret_sync_target_kind
from ..types import UNSET, Unset

T = TypeVar("T", bound="SecretSyncTarget")


@_attrs_define
class SecretSyncTarget:
    """Where a sync writes. Only app targets are offered so far."""

    kind: SecretSyncTargetKind
    app: str | Unset = UNSET
    """Slug of the app the sync writes to."""
    scope: str | Unset = UNSET
    """The secret scope; default when omitted."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        kind: str = self.kind

        app = self.app

        scope = self.scope

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "kind": kind,
            }
        )
        if app is not UNSET:
            field_dict["app"] = app
        if scope is not UNSET:
            field_dict["scope"] = scope

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        kind = check_secret_sync_target_kind(d.pop("kind"))

        app = d.pop("app", UNSET)

        scope = d.pop("scope", UNSET)

        secret_sync_target = cls(
            kind=kind,
            app=app,
            scope=scope,
        )

        secret_sync_target.additional_properties = d
        return secret_sync_target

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
