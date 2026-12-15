from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.route_regression_path_sample_path import (
    RouteRegressionPathSamplePath,
    check_route_regression_path_sample_path,
)

T = TypeVar("T", bound="RouteRegressionPathSample")


@_attrs_define
class RouteRegressionPathSample:
    """Sample requests that took one execution path during a regression."""

    path: RouteRegressionPathSamplePath
    requests: int
    over_budget: int
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        path: str = self.path

        requests = self.requests

        over_budget = self.over_budget

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "path": path,
                "requests": requests,
                "over_budget": over_budget,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        path = check_route_regression_path_sample_path(d.pop("path"))

        requests = d.pop("requests")

        over_budget = d.pop("over_budget")

        route_regression_path_sample = cls(
            path=path,
            requests=requests,
            over_budget=over_budget,
        )

        route_regression_path_sample.additional_properties = d
        return route_regression_path_sample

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
