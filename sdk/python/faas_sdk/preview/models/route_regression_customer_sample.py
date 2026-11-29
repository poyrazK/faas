from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

T = TypeVar("T", bound="RouteRegressionCustomerSample")


@_attrs_define
class RouteRegressionCustomerSample:
    """
    Attributes:
        requests (int):
        breach_min (int):
        breach_max (int):
    """

    requests: int
    breach_min: int
    breach_max: int
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        requests = self.requests

        breach_min = self.breach_min

        breach_max = self.breach_max

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "requests": requests,
                "breach_min": breach_min,
                "breach_max": breach_max,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        requests = d.pop("requests")

        breach_min = d.pop("breach_min")

        breach_max = d.pop("breach_max")

        route_regression_customer_sample = cls(
            requests=requests,
            breach_min=breach_min,
            breach_max=breach_max,
        )

        route_regression_customer_sample.additional_properties = d
        return route_regression_customer_sample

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
