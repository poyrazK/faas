from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.project_release_sealed_variable_change_page_coverage import (
    ProjectReleaseSealedVariableChangePageCoverage,
    check_project_release_sealed_variable_change_page_coverage,
)
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.project_release_sealed_variable_change import (
        ProjectReleaseSealedVariableChange,
    )


T = TypeVar("T", bound="ProjectReleaseSealedVariableChangePage")


@_attrs_define
class ProjectReleaseSealedVariableChangePage:
    """Recorded shared sealed variable changes after the baseline through the target, newest first."""

    coverage: ProjectReleaseSealedVariableChangePageCoverage
    items: list[ProjectReleaseSealedVariableChange]
    recording_started_at: datetime.datetime | Unset = UNSET
    """ Earliest time covered by the journal for this environment. """
    next_before: str | Unset = UNSET
    """ Pass as sealed_before for the next page with the same selected activation pair. """
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        coverage: str = self.coverage

        items = []
        for items_item_data in self.items:
            items_item = items_item_data.to_dict()
            items.append(items_item)

        recording_started_at: str | Unset = UNSET
        if not isinstance(self.recording_started_at, Unset):
            recording_started_at = self.recording_started_at.isoformat()

        next_before = self.next_before

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "coverage": coverage,
                "items": items,
            }
        )
        if recording_started_at is not UNSET:
            field_dict["recording_started_at"] = recording_started_at
        if next_before is not UNSET:
            field_dict["next_before"] = next_before

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.project_release_sealed_variable_change import (
            ProjectReleaseSealedVariableChange,
        )

        d = dict(src_dict)
        coverage = check_project_release_sealed_variable_change_page_coverage(
            d.pop("coverage")
        )

        items = []
        _items = d.pop("items")
        for items_item_data in _items:
            items_item = ProjectReleaseSealedVariableChange.from_dict(items_item_data)

            items.append(items_item)

        _recording_started_at = d.pop("recording_started_at", UNSET)
        recording_started_at: datetime.datetime | Unset
        if isinstance(_recording_started_at, Unset):
            recording_started_at = UNSET
        else:
            recording_started_at = datetime.datetime.fromisoformat(
                _recording_started_at
            )

        next_before = d.pop("next_before", UNSET)

        project_release_sealed_variable_change_page = cls(
            coverage=coverage,
            items=items,
            recording_started_at=recording_started_at,
            next_before=next_before,
        )

        project_release_sealed_variable_change_page.additional_properties = d
        return project_release_sealed_variable_change_page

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
