from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

T = TypeVar("T", bound="StartProjectEnvironmentBackupBatchRequest")


@_attrs_define
class StartProjectEnvironmentBackupBatchRequest:
    """The reviewed digest and options for admitting a backup refresh batch."""

    plan_digest: str
    include_at_risk: bool | Unset = UNSET
    """Whether the reviewed plan included at-risk backup selection."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        plan_digest = self.plan_digest

        include_at_risk = self.include_at_risk

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "plan_digest": plan_digest,
            }
        )
        if include_at_risk is not UNSET:
            field_dict["include_at_risk"] = include_at_risk

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        plan_digest = d.pop("plan_digest")

        include_at_risk = d.pop("include_at_risk", UNSET)

        start_project_environment_backup_batch_request = cls(
            plan_digest=plan_digest,
            include_at_risk=include_at_risk,
        )

        start_project_environment_backup_batch_request.additional_properties = d
        return start_project_environment_backup_batch_request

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
