from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

T = TypeVar("T", bound="RunSecretSyncRequest")


@_attrs_define
class RunSecretSyncRequest:
    """Options for running a sync now."""

    confirm_removals: bool | Unset = UNSET
    """Apply a run held as paused_large_removal once."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        confirm_removals = self.confirm_removals

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update({})
        if confirm_removals is not UNSET:
            field_dict["confirm_removals"] = confirm_removals

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        confirm_removals = d.pop("confirm_removals", UNSET)

        run_secret_sync_request = cls(
            confirm_removals=confirm_removals,
        )

        run_secret_sync_request.additional_properties = d
        return run_secret_sync_request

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
