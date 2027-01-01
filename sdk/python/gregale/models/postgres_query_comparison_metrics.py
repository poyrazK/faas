from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

T = TypeVar("T", bound="PostgresQueryComparisonMetrics")


@_attrs_define
class PostgresQueryComparisonMetrics:
    """The call count and execution metrics observed for a query in a comparison window."""

    calls: int
    calls_per_minute: float
    mean_execution_ms: float
    execution_ms_per_minute: float
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        calls = self.calls

        calls_per_minute = self.calls_per_minute

        mean_execution_ms = self.mean_execution_ms

        execution_ms_per_minute = self.execution_ms_per_minute

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "calls": calls,
                "calls_per_minute": calls_per_minute,
                "mean_execution_ms": mean_execution_ms,
                "execution_ms_per_minute": execution_ms_per_minute,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        calls = d.pop("calls")

        calls_per_minute = d.pop("calls_per_minute")

        mean_execution_ms = d.pop("mean_execution_ms")

        execution_ms_per_minute = d.pop("execution_ms_per_minute")

        postgres_query_comparison_metrics = cls(
            calls=calls,
            calls_per_minute=calls_per_minute,
            mean_execution_ms=mean_execution_ms,
            execution_ms_per_minute=execution_ms_per_minute,
        )

        postgres_query_comparison_metrics.additional_properties = d
        return postgres_query_comparison_metrics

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
