from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.issue import Issue
    from ..models.issue_automatic_capture import IssueAutomaticCapture


T = TypeVar("T", bound="ListIssuesResponse")


@_attrs_define
class ListIssuesResponse:
    """A bounded page of grouped issues with an opaque continuation cursor."""

    items: list[Issue]
    next_cursor: str | Unset = UNSET
    automatic_capture: IssueAutomaticCapture | Unset = UNSET
    """The app's automatic issue capture setting. Absent from an issue list when the account cannot use automatic
    capture."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        items = []
        for items_item_data in self.items:
            items_item = items_item_data.to_dict()
            items.append(items_item)

        next_cursor = self.next_cursor

        automatic_capture: dict[str, Any] | Unset = UNSET
        if not isinstance(self.automatic_capture, Unset):
            automatic_capture = self.automatic_capture.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "items": items,
            }
        )
        if next_cursor is not UNSET:
            field_dict["next_cursor"] = next_cursor
        if automatic_capture is not UNSET:
            field_dict["automatic_capture"] = automatic_capture

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.issue import Issue
        from ..models.issue_automatic_capture import IssueAutomaticCapture

        d = dict(src_dict)
        items = []
        _items = d.pop("items")
        for items_item_data in _items:
            items_item = Issue.from_dict(items_item_data)

            items.append(items_item)

        next_cursor = d.pop("next_cursor", UNSET)

        _automatic_capture = d.pop("automatic_capture", UNSET)
        automatic_capture: IssueAutomaticCapture | Unset
        if isinstance(_automatic_capture, Unset):
            automatic_capture = UNSET
        else:
            automatic_capture = IssueAutomaticCapture.from_dict(_automatic_capture)

        list_issues_response = cls(
            items=items,
            next_cursor=next_cursor,
            automatic_capture=automatic_capture,
        )

        list_issues_response.additional_properties = d
        return list_issues_response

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
