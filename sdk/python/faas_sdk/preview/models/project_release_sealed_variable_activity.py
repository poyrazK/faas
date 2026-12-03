from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.project_release_sealed_variable_activity_latest_operation import (
    ProjectReleaseSealedVariableActivityLatestOperation,
    check_project_release_sealed_variable_activity_latest_operation,
)
from ..models.project_release_sealed_variable_activity_lifecycle import (
    ProjectReleaseSealedVariableActivityLifecycle,
    check_project_release_sealed_variable_activity_lifecycle,
)
from ..types import UNSET, Unset

T = TypeVar("T", bound="ProjectReleaseSealedVariableActivity")


@_attrs_define
class ProjectReleaseSealedVariableActivity:
    """Recorded additions, rotations, and removals for a sealed key, with its latest operation."""

    key: str
    additions: int
    rotations: int
    removals: int
    latest_operation: ProjectReleaseSealedVariableActivityLatestOperation
    latest_recorded_at: datetime.datetime
    lifecycle: ProjectReleaseSealedVariableActivityLifecycle | Unset = UNSET
    """Key lifecycle confirmed by the journal across the full comparison window."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        key = self.key

        additions = self.additions

        rotations = self.rotations

        removals = self.removals

        latest_operation: str = self.latest_operation

        latest_recorded_at = self.latest_recorded_at.isoformat()

        lifecycle: str | Unset = UNSET
        if not isinstance(self.lifecycle, Unset):
            lifecycle = self.lifecycle

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "key": key,
                "additions": additions,
                "rotations": rotations,
                "removals": removals,
                "latest_operation": latest_operation,
                "latest_recorded_at": latest_recorded_at,
            }
        )
        if lifecycle is not UNSET:
            field_dict["lifecycle"] = lifecycle

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        key = d.pop("key")

        additions = d.pop("additions")

        rotations = d.pop("rotations")

        removals = d.pop("removals")

        latest_operation = check_project_release_sealed_variable_activity_latest_operation(d.pop("latest_operation"))

        latest_recorded_at = datetime.datetime.fromisoformat(d.pop("latest_recorded_at"))

        _lifecycle = d.pop("lifecycle", UNSET)
        lifecycle: ProjectReleaseSealedVariableActivityLifecycle | Unset
        if isinstance(_lifecycle, Unset):
            lifecycle = UNSET
        else:
            lifecycle = check_project_release_sealed_variable_activity_lifecycle(_lifecycle)

        project_release_sealed_variable_activity = cls(
            key=key,
            additions=additions,
            rotations=rotations,
            removals=removals,
            latest_operation=latest_operation,
            latest_recorded_at=latest_recorded_at,
            lifecycle=lifecycle,
        )

        project_release_sealed_variable_activity.additional_properties = d
        return project_release_sealed_variable_activity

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
