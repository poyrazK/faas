from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar, cast

from attrs import define as _attrs_define
from attrs import field as _attrs_field

T = TypeVar("T", bound="SetDeploymentCheckPolicyRequest")


@_attrs_define
class SetDeploymentCheckPolicyRequest:
    """Set which named GitHub jobs must pass before a release can be promoted."""

    expected_revision: int
    required_checks: list[str]
    """Required jobs in .github/workflows/FILE.yml:JOB format. An empty array clears the policy."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        expected_revision = self.expected_revision

        required_checks = self.required_checks

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "expected_revision": expected_revision,
                "required_checks": required_checks,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        expected_revision = d.pop("expected_revision")

        required_checks = cast(list[str], d.pop("required_checks"))

        set_deployment_check_policy_request = cls(
            expected_revision=expected_revision,
            required_checks=required_checks,
        )

        set_deployment_check_policy_request.additional_properties = d
        return set_deployment_check_policy_request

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
