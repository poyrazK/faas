from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.project_environment_backup_alert_item import ProjectEnvironmentBackupAlertItem


T = TypeVar("T", bound="ProjectEnvironmentBackupAlertPage")


@_attrs_define
class ProjectEnvironmentBackupAlertPage:
    """A page of backup alerts across the selected project environments."""

    items: list[ProjectEnvironmentBackupAlertItem]
    coverage_complete: bool
    """Whether every recorded candidate on this page could be evaluated."""
    next_cursor: str | Unset = UNSET
    """Cursor for the next page of candidates."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        items = []
        for items_item_data in self.items:
            items_item = items_item_data.to_dict()
            items.append(items_item)

        coverage_complete = self.coverage_complete

        next_cursor = self.next_cursor

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "items": items,
                "coverage_complete": coverage_complete,
            }
        )
        if next_cursor is not UNSET:
            field_dict["next_cursor"] = next_cursor

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.project_environment_backup_alert_item import ProjectEnvironmentBackupAlertItem

        d = dict(src_dict)
        items = []
        _items = d.pop("items")
        for items_item_data in _items:
            items_item = ProjectEnvironmentBackupAlertItem.from_dict(items_item_data)

            items.append(items_item)

        coverage_complete = d.pop("coverage_complete")

        next_cursor = d.pop("next_cursor", UNSET)

        project_environment_backup_alert_page = cls(
            items=items,
            coverage_complete=coverage_complete,
            next_cursor=next_cursor,
        )

        project_environment_backup_alert_page.additional_properties = d
        return project_environment_backup_alert_page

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
