from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

T = TypeVar("T", bound="StagedDeploymentCheckAccess")


@_attrs_define
class StagedDeploymentCheckAccess:
    """Short-lived credentials scoped to the selected staged deployment check."""

    deployment_id: UUID
    access_url: str
    """Private exact-deployment access link with a short-lived credential in the fragment."""
    path: str
    """App-relative staged GET path."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        deployment_id = str(self.deployment_id)

        access_url = self.access_url

        path = self.path

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "deployment_id": deployment_id,
                "access_url": access_url,
                "path": path,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        deployment_id = UUID(d.pop("deployment_id"))

        access_url = d.pop("access_url")

        path = d.pop("path")

        staged_deployment_check_access = cls(
            deployment_id=deployment_id,
            access_url=access_url,
            path=path,
        )

        staged_deployment_check_access.additional_properties = d
        return staged_deployment_check_access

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
