from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.project_environment_backup_coverage_item import ProjectEnvironmentBackupCoverageItem
    from ..models.project_environment_backup_coverage_page_counts import ProjectEnvironmentBackupCoveragePageCounts


T = TypeVar("T", bound="ProjectEnvironmentBackupCoveragePage")


@_attrs_define
class ProjectEnvironmentBackupCoveragePage:
    """A page of backup coverage verdicts for selected environments."""

    items: list[ProjectEnvironmentBackupCoverageItem]
    counts: ProjectEnvironmentBackupCoveragePageCounts
    """Number of visible rows per status on this page."""
    observed_at: datetime.datetime
    coverage_complete: bool
    """Whether the page's protected environment inventory is complete."""
    next_cursor: str | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        items = []
        for items_item_data in self.items:
            items_item = items_item_data.to_dict()
            items.append(items_item)

        counts = self.counts.to_dict()

        observed_at = self.observed_at.isoformat()

        coverage_complete = self.coverage_complete

        next_cursor = self.next_cursor

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "items": items,
                "counts": counts,
                "observed_at": observed_at,
                "coverage_complete": coverage_complete,
            }
        )
        if next_cursor is not UNSET:
            field_dict["next_cursor"] = next_cursor

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.project_environment_backup_coverage_item import ProjectEnvironmentBackupCoverageItem
        from ..models.project_environment_backup_coverage_page_counts import ProjectEnvironmentBackupCoveragePageCounts

        d = dict(src_dict)
        items = []
        _items = d.pop("items")
        for items_item_data in _items:
            items_item = ProjectEnvironmentBackupCoverageItem.from_dict(items_item_data)

            items.append(items_item)

        counts = ProjectEnvironmentBackupCoveragePageCounts.from_dict(d.pop("counts"))

        observed_at = datetime.datetime.fromisoformat(d.pop("observed_at"))

        coverage_complete = d.pop("coverage_complete")

        next_cursor = d.pop("next_cursor", UNSET)

        project_environment_backup_coverage_page = cls(
            items=items,
            counts=counts,
            observed_at=observed_at,
            coverage_complete=coverage_complete,
            next_cursor=next_cursor,
        )

        project_environment_backup_coverage_page.additional_properties = d
        return project_environment_backup_coverage_page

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
