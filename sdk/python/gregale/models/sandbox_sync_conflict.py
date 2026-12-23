from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

T = TypeVar("T", bound="SandboxSyncConflict")


@_attrs_define
class SandboxSyncConflict:
    """A path a workspace sync refused: what the push sent (local), what the sandbox holds (remote) and what the push
    expected there (base), each a version such as f:<sha256>, s:<sha256> for a link, or - for absent.

    """

    path: str
    """Path relative to the synced directory."""
    local: str
    remote: str
    base: str
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        path = self.path

        local = self.local

        remote = self.remote

        base = self.base

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "path": path,
                "local": local,
                "remote": remote,
                "base": base,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        path = d.pop("path")

        local = d.pop("local")

        remote = d.pop("remote")

        base = d.pop("base")

        sandbox_sync_conflict = cls(
            path=path,
            local=local,
            remote=remote,
            base=base,
        )

        sandbox_sync_conflict.additional_properties = d
        return sandbox_sync_conflict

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
