from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

T = TypeVar("T", bound="ReleaseDiffFlagRollout")


@_attrs_define
class ReleaseDiffFlagRollout:
    """Configured percentages for a retained rule. Positions are one-based in each release."""

    baseline_rule: int
    target_rule: int
    baseline_basis_points: int
    target_basis_points: int
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        baseline_rule = self.baseline_rule

        target_rule = self.target_rule

        baseline_basis_points = self.baseline_basis_points

        target_basis_points = self.target_basis_points

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "baseline_rule": baseline_rule,
                "target_rule": target_rule,
                "baseline_basis_points": baseline_basis_points,
                "target_basis_points": target_basis_points,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        baseline_rule = d.pop("baseline_rule")

        target_rule = d.pop("target_rule")

        baseline_basis_points = d.pop("baseline_basis_points")

        target_basis_points = d.pop("target_basis_points")

        release_diff_flag_rollout = cls(
            baseline_rule=baseline_rule,
            target_rule=target_rule,
            baseline_basis_points=baseline_basis_points,
            target_basis_points=target_basis_points,
        )

        release_diff_flag_rollout.additional_properties = d
        return release_diff_flag_rollout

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
