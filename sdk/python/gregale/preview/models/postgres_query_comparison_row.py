from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.postgres_query_comparison_metrics import PostgresQueryComparisonMetrics


T = TypeVar("T", bound="PostgresQueryComparisonRow")


@_attrs_define
class PostgresQueryComparisonRow:
    """The measured before and after impact for a single query fingerprint."""

    query_id: str
    verdict: str
    code: str
    before: PostgresQueryComparisonMetrics | Unset = UNSET
    """The call count and execution metrics observed for a query in a comparison window."""
    after: PostgresQueryComparisonMetrics | Unset = UNSET
    """The call count and execution metrics observed for a query in a comparison window."""
    latency_increased: bool | Unset = UNSET
    call_rate_increased: bool | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        query_id = self.query_id

        verdict = self.verdict

        code = self.code

        before: dict[str, Any] | Unset = UNSET
        if not isinstance(self.before, Unset):
            before = self.before.to_dict()

        after: dict[str, Any] | Unset = UNSET
        if not isinstance(self.after, Unset):
            after = self.after.to_dict()

        latency_increased = self.latency_increased

        call_rate_increased = self.call_rate_increased

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "query_id": query_id,
                "verdict": verdict,
                "code": code,
            }
        )
        if before is not UNSET:
            field_dict["before"] = before
        if after is not UNSET:
            field_dict["after"] = after
        if latency_increased is not UNSET:
            field_dict["latency_increased"] = latency_increased
        if call_rate_increased is not UNSET:
            field_dict["call_rate_increased"] = call_rate_increased

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.postgres_query_comparison_metrics import PostgresQueryComparisonMetrics

        d = dict(src_dict)
        query_id = d.pop("query_id")

        verdict = d.pop("verdict")

        code = d.pop("code")

        _before = d.pop("before", UNSET)
        before: PostgresQueryComparisonMetrics | Unset
        if isinstance(_before, Unset):
            before = UNSET
        else:
            before = PostgresQueryComparisonMetrics.from_dict(_before)

        _after = d.pop("after", UNSET)
        after: PostgresQueryComparisonMetrics | Unset
        if isinstance(_after, Unset):
            after = UNSET
        else:
            after = PostgresQueryComparisonMetrics.from_dict(_after)

        latency_increased = d.pop("latency_increased", UNSET)

        call_rate_increased = d.pop("call_rate_increased", UNSET)

        postgres_query_comparison_row = cls(
            query_id=query_id,
            verdict=verdict,
            code=code,
            before=before,
            after=after,
            latency_increased=latency_increased,
            call_rate_increased=call_rate_increased,
        )

        postgres_query_comparison_row.additional_properties = d
        return postgres_query_comparison_row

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
