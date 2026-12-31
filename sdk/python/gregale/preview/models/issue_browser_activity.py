from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.issue_browser_activity_kind import IssueBrowserActivityKind, check_issue_browser_activity_kind
from ..types import UNSET, Unset

T = TypeVar("T", bound="IssueBrowserActivity")


@_attrs_define
class IssueBrowserActivity:
    """One page change or failed request shortly before the error."""

    occurred_at: datetime.datetime
    kind: IssueBrowserActivityKind
    path: str
    """Path only; a query string or fragment is removed."""
    method: str | Unset = UNSET
    """Request method in capitals; required for a request."""
    status: int | Unset = UNSET
    """Response status; 0 or absent when no response arrived."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        occurred_at = self.occurred_at.isoformat()

        kind: str = self.kind

        path = self.path

        method = self.method

        status = self.status

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "occurred_at": occurred_at,
                "kind": kind,
                "path": path,
            }
        )
        if method is not UNSET:
            field_dict["method"] = method
        if status is not UNSET:
            field_dict["status"] = status

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        occurred_at = datetime.datetime.fromisoformat(d.pop("occurred_at"))

        kind = check_issue_browser_activity_kind(d.pop("kind"))

        path = d.pop("path")

        method = d.pop("method", UNSET)

        status = d.pop("status", UNSET)

        issue_browser_activity = cls(
            occurred_at=occurred_at,
            kind=kind,
            path=path,
            method=method,
            status=status,
        )

        issue_browser_activity.additional_properties = d
        return issue_browser_activity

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
