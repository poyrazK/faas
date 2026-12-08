from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

if TYPE_CHECKING:
    from ..models.secret_rotation_policy import SecretRotationPolicy


T = TypeVar("T", bound="SecretRotationPoliciesResponse")


@_attrs_define
class SecretRotationPoliciesResponse:
    """An owner's rotation policies."""

    policies: list[SecretRotationPolicy]
    default_days: int
    """The owner default's interval in days; 0 when there is none."""
    limit: int
    """SecretRotationPolicyCountMax."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        policies = []
        for policies_item_data in self.policies:
            policies_item = policies_item_data.to_dict()
            policies.append(policies_item)

        default_days = self.default_days

        limit = self.limit

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "policies": policies,
                "default_days": default_days,
                "limit": limit,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.secret_rotation_policy import SecretRotationPolicy

        d = dict(src_dict)
        policies = []
        _policies = d.pop("policies")
        for policies_item_data in _policies:
            policies_item = SecretRotationPolicy.from_dict(policies_item_data)

            policies.append(policies_item)

        default_days = d.pop("default_days")

        limit = d.pop("limit")

        secret_rotation_policies_response = cls(
            policies=policies,
            default_days=default_days,
            limit=limit,
        )

        secret_rotation_policies_response.additional_properties = d
        return secret_rotation_policies_response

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
