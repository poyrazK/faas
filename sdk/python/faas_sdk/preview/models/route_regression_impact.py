from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

T = TypeVar("T", bound="RouteRegressionImpact")


@_attrs_define
class RouteRegressionImpact:
    """
    Attributes:
        expected_min (float):
        expected_max (float):
        excess_min (float):
        excess_max (float):
    """

    expected_min: float
    expected_max: float
    excess_min: float
    excess_max: float
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        expected_min = self.expected_min

        expected_max = self.expected_max

        excess_min = self.excess_min

        excess_max = self.excess_max

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "expected_min": expected_min,
                "expected_max": expected_max,
                "excess_min": excess_min,
                "excess_max": excess_max,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        expected_min = d.pop("expected_min")

        expected_max = d.pop("expected_max")

        excess_min = d.pop("excess_min")

        excess_max = d.pop("excess_max")

        route_regression_impact = cls(
            expected_min=expected_min,
            expected_max=expected_max,
            excess_min=excess_min,
            excess_max=excess_max,
        )

        route_regression_impact.additional_properties = d
        return route_regression_impact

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
