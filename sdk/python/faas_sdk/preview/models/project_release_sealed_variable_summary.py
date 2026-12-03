from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.project_release_sealed_variable_summary_coverage import (
    ProjectReleaseSealedVariableSummaryCoverage,
    check_project_release_sealed_variable_summary_coverage,
)
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.project_release_sealed_variable_activity import ProjectReleaseSealedVariableActivity


T = TypeVar("T", bound="ProjectReleaseSealedVariableSummary")


@_attrs_define
class ProjectReleaseSealedVariableSummary:
    """Sealed variable activity across the pinned activation window. Contains only journal metadata."""

    coverage: ProjectReleaseSealedVariableSummaryCoverage
    key_count: int
    """ Total distinct keys with recorded activity in the window. """
    items: list[ProjectReleaseSealedVariableActivity]
    """ Up to 100 keys ordered by latest recorded change, newest first, then by key. """
    recording_started_at: datetime.datetime | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        coverage: str = self.coverage

        key_count = self.key_count

        items = []
        for items_item_data in self.items:
            items_item = items_item_data.to_dict()
            items.append(items_item)

        recording_started_at: str | Unset = UNSET
        if not isinstance(self.recording_started_at, Unset):
            recording_started_at = self.recording_started_at.isoformat()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "coverage": coverage,
                "key_count": key_count,
                "items": items,
            }
        )
        if recording_started_at is not UNSET:
            field_dict["recording_started_at"] = recording_started_at

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.project_release_sealed_variable_activity import ProjectReleaseSealedVariableActivity

        d = dict(src_dict)
        coverage = check_project_release_sealed_variable_summary_coverage(d.pop("coverage"))

        key_count = d.pop("key_count")

        items = []
        _items = d.pop("items")
        for items_item_data in _items:
            items_item = ProjectReleaseSealedVariableActivity.from_dict(items_item_data)

            items.append(items_item)

        _recording_started_at = d.pop("recording_started_at", UNSET)
        recording_started_at: datetime.datetime | Unset
        if isinstance(_recording_started_at, Unset):
            recording_started_at = UNSET
        else:
            recording_started_at = datetime.datetime.fromisoformat(_recording_started_at)

        project_release_sealed_variable_summary = cls(
            coverage=coverage,
            key_count=key_count,
            items=items,
            recording_started_at=recording_started_at,
        )

        project_release_sealed_variable_summary.additional_properties = d
        return project_release_sealed_variable_summary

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
