from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

T = TypeVar("T", bound="PreviewBrowserFixComparisonRecheck")


@_attrs_define
class PreviewBrowserFixComparisonRecheck:
    failed_browser_check_id: UUID
    fix_commit_sha: str | Unset = UNSET
    fix_browser_check_id: UUID | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        failed_browser_check_id = str(self.failed_browser_check_id)

        fix_commit_sha = self.fix_commit_sha

        fix_browser_check_id: str | Unset = UNSET
        if not isinstance(self.fix_browser_check_id, Unset):
            fix_browser_check_id = str(self.fix_browser_check_id)

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "failed_browser_check_id": failed_browser_check_id,
            }
        )
        if fix_commit_sha is not UNSET:
            field_dict["fix_commit_sha"] = fix_commit_sha
        if fix_browser_check_id is not UNSET:
            field_dict["fix_browser_check_id"] = fix_browser_check_id

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        failed_browser_check_id = UUID(d.pop("failed_browser_check_id"))

        fix_commit_sha = d.pop("fix_commit_sha", UNSET)

        _fix_browser_check_id = d.pop("fix_browser_check_id", UNSET)
        fix_browser_check_id: UUID | Unset
        if isinstance(_fix_browser_check_id, Unset):
            fix_browser_check_id = UNSET
        else:
            fix_browser_check_id = UUID(_fix_browser_check_id)

        preview_browser_fix_comparison_recheck = cls(
            failed_browser_check_id=failed_browser_check_id,
            fix_commit_sha=fix_commit_sha,
            fix_browser_check_id=fix_browser_check_id,
        )

        preview_browser_fix_comparison_recheck.additional_properties = d
        return preview_browser_fix_comparison_recheck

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
