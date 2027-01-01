from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

T = TypeVar("T", bound="ProjectPromotionRecoveryBinding")


@_attrs_define
class ProjectPromotionRecoveryBinding:
    """The database binding selected as PostgreSQL recovery evidence for a workload."""

    workload_slug: str
    app_id: UUID
    binding_id: UUID
    environment_key: str
    state: str
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        workload_slug = self.workload_slug

        app_id = str(self.app_id)

        binding_id = str(self.binding_id)

        environment_key = self.environment_key

        state = self.state

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "workload_slug": workload_slug,
                "app_id": app_id,
                "binding_id": binding_id,
                "environment_key": environment_key,
                "state": state,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        workload_slug = d.pop("workload_slug")

        app_id = UUID(d.pop("app_id"))

        binding_id = UUID(d.pop("binding_id"))

        environment_key = d.pop("environment_key")

        state = d.pop("state")

        project_promotion_recovery_binding = cls(
            workload_slug=workload_slug,
            app_id=app_id,
            binding_id=binding_id,
            environment_key=environment_key,
            state=state,
        )

        project_promotion_recovery_binding.additional_properties = d
        return project_promotion_recovery_binding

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
