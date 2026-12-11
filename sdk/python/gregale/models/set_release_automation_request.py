from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.set_release_automation_request_rollout import (
    SetReleaseAutomationRequestRollout,
    check_set_release_automation_request_rollout,
)
from ..types import UNSET, Unset

T = TypeVar("T", bound="SetReleaseAutomationRequest")


@_attrs_define
class SetReleaseAutomationRequest:
    """Change the app’s automatic promotion policy with its expected generation."""

    enabled: bool
    expected_generation: int
    rollout: SetReleaseAutomationRequestRollout | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        enabled = self.enabled

        expected_generation = self.expected_generation

        rollout: str | Unset = UNSET
        if not isinstance(self.rollout, Unset):
            rollout = self.rollout

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "enabled": enabled,
                "expected_generation": expected_generation,
            }
        )
        if rollout is not UNSET:
            field_dict["rollout"] = rollout

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        enabled = d.pop("enabled")

        expected_generation = d.pop("expected_generation")

        _rollout = d.pop("rollout", UNSET)
        rollout: SetReleaseAutomationRequestRollout | Unset
        if isinstance(_rollout, Unset):
            rollout = UNSET
        else:
            rollout = check_set_release_automation_request_rollout(_rollout)

        set_release_automation_request = cls(
            enabled=enabled,
            expected_generation=expected_generation,
            rollout=rollout,
        )

        set_release_automation_request.additional_properties = d
        return set_release_automation_request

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
