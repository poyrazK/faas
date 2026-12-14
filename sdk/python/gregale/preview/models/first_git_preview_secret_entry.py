from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.first_git_preview_secret_entry_scope import (
    FirstGitPreviewSecretEntryScope,
    check_first_git_preview_secret_entry_scope,
)

T = TypeVar("T", bound="FirstGitPreviewSecretEntry")


@_attrs_define
class FirstGitPreviewSecretEntry:
    """A signed-in owner handoff for a missing private preview configuration key."""

    key: str
    scope: FirstGitPreviewSecretEntryScope
    entry_url: str
    expires_at: datetime.datetime
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        key = self.key

        scope: str = self.scope

        entry_url = self.entry_url

        expires_at = self.expires_at.isoformat()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "key": key,
                "scope": scope,
                "entry_url": entry_url,
                "expires_at": expires_at,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        key = d.pop("key")

        scope = check_first_git_preview_secret_entry_scope(d.pop("scope"))

        entry_url = d.pop("entry_url")

        expires_at = datetime.datetime.fromisoformat(d.pop("expires_at"))

        first_git_preview_secret_entry = cls(
            key=key,
            scope=scope,
            entry_url=entry_url,
            expires_at=expires_at,
        )

        first_git_preview_secret_entry.additional_properties = d
        return first_git_preview_secret_entry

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
