from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.project_backup_schedule_history_item import ProjectBackupScheduleHistoryItem


T = TypeVar("T", bound="ProjectBackupScheduleIssuePage")


@_attrs_define
class ProjectBackupScheduleIssuePage:
    """A page of tracked schedule changes currently requiring investigation."""

    project: str
    project_id: UUID
    items: list[ProjectBackupScheduleHistoryItem]
    """First-run failures, unavailable evidence, or overdue pending runs for current reviewed schedule revisions."""
    coverage_complete: bool
    """Whether this page includes every issue in its candidate range. The API returns true. MCP may omit entries
    outside consent."""
    next_cursor: str | Unset = UNSET
    """Opaque token for the next page of schedule candidates."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        project = self.project

        project_id = str(self.project_id)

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
                "project": project,
                "project_id": project_id,
                "items": items,
                "coverage_complete": coverage_complete,
            }
        )
        if next_cursor is not UNSET:
            field_dict["next_cursor"] = next_cursor

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.project_backup_schedule_history_item import ProjectBackupScheduleHistoryItem

        d = dict(src_dict)
        project = d.pop("project")

        project_id = UUID(d.pop("project_id"))

        items = []
        _items = d.pop("items")
        for items_item_data in _items:
            items_item = ProjectBackupScheduleHistoryItem.from_dict(items_item_data)

            items.append(items_item)

        coverage_complete = d.pop("coverage_complete")

        next_cursor = d.pop("next_cursor", UNSET)

        project_backup_schedule_issue_page = cls(
            project=project,
            project_id=project_id,
            items=items,
            coverage_complete=coverage_complete,
            next_cursor=next_cursor,
        )

        project_backup_schedule_issue_page.additional_properties = d
        return project_backup_schedule_issue_page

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
