from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

T = TypeVar("T", bound="StartProjectReleaseRequest")


@_attrs_define
class StartProjectReleaseRequest:
    """Confirms a release start plan."""

    plan_hash: str
    replace_production_values: bool | Unset = False
    """Replace the production values the plan lists as replaced."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        plan_hash = self.plan_hash

        replace_production_values = self.replace_production_values

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "plan_hash": plan_hash,
            }
        )
        if replace_production_values is not UNSET:
            field_dict["replace_production_values"] = replace_production_values

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        plan_hash = d.pop("plan_hash")

        replace_production_values = d.pop("replace_production_values", UNSET)

        start_project_release_request = cls(
            plan_hash=plan_hash,
            replace_production_values=replace_production_values,
        )

        start_project_release_request.additional_properties = d
        return start_project_release_request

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
