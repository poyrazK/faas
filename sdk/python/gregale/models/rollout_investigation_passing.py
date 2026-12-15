from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

T = TypeVar("T", bound="RolloutInvestigationPassing")


@_attrs_define
class RolloutInvestigationPassing:
    """Passing result for the predecessor on the same GET path before cutover."""

    deployment_id: UUID
    http_status: int
    checked_at: datetime.datetime
    diff_path: str
    """Authenticated release diff for the predecessor and failed candidate."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        deployment_id = str(self.deployment_id)

        http_status = self.http_status

        checked_at = self.checked_at.isoformat()

        diff_path = self.diff_path

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "deployment_id": deployment_id,
                "http_status": http_status,
                "checked_at": checked_at,
                "diff_path": diff_path,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        deployment_id = UUID(d.pop("deployment_id"))

        http_status = d.pop("http_status")

        checked_at = datetime.datetime.fromisoformat(d.pop("checked_at"))

        diff_path = d.pop("diff_path")

        rollout_investigation_passing = cls(
            deployment_id=deployment_id,
            http_status=http_status,
            checked_at=checked_at,
            diff_path=diff_path,
        )

        rollout_investigation_passing.additional_properties = d
        return rollout_investigation_passing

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
