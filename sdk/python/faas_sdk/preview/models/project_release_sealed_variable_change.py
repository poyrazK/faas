from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.project_release_sealed_variable_change_operation import (
    ProjectReleaseSealedVariableChangeOperation,
    check_project_release_sealed_variable_change_operation,
)

T = TypeVar("T", bound="ProjectReleaseSealedVariableChange")


@_attrs_define
class ProjectReleaseSealedVariableChange:
    """Metadata about a committed shared sealed variable change."""

    id: UUID
    key: str
    operation: ProjectReleaseSealedVariableChangeOperation
    recorded_at: datetime.datetime
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        id = str(self.id)

        key = self.key

        operation: str = self.operation

        recorded_at = self.recorded_at.isoformat()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "id": id,
                "key": key,
                "operation": operation,
                "recorded_at": recorded_at,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        id = UUID(d.pop("id"))

        key = d.pop("key")

        operation = check_project_release_sealed_variable_change_operation(
            d.pop("operation")
        )

        recorded_at = datetime.datetime.fromisoformat(d.pop("recorded_at"))

        project_release_sealed_variable_change = cls(
            id=id,
            key=key,
            operation=operation,
            recorded_at=recorded_at,
        )

        project_release_sealed_variable_change.additional_properties = d
        return project_release_sealed_variable_change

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
