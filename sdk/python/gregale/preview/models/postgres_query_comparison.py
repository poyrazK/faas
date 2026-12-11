from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.postgres_query_comparison_row import PostgresQueryComparisonRow
    from ..models.postgres_query_comparison_window import PostgresQueryComparisonWindow


T = TypeVar("T", bound="PostgresQueryComparison")


@_attrs_define
class PostgresQueryComparison:
    """A comparison of ranked query fingerprints using matched database windows."""

    schema_version: int
    verdict: str
    code: str
    before: PostgresQueryComparisonWindow
    """The duration and sampling coverage used to normalize observed query metrics."""
    after: PostgresQueryComparisonWindow
    """The duration and sampling coverage used to normalize observed query metrics."""
    queries: list[PostgresQueryComparisonRow]
    next_step: str | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        schema_version = self.schema_version

        verdict = self.verdict

        code = self.code

        before = self.before.to_dict()

        after = self.after.to_dict()

        queries = []
        for queries_item_data in self.queries:
            queries_item = queries_item_data.to_dict()
            queries.append(queries_item)

        next_step = self.next_step

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "schema_version": schema_version,
                "verdict": verdict,
                "code": code,
                "before": before,
                "after": after,
                "queries": queries,
            }
        )
        if next_step is not UNSET:
            field_dict["next_step"] = next_step

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.postgres_query_comparison_row import PostgresQueryComparisonRow
        from ..models.postgres_query_comparison_window import PostgresQueryComparisonWindow

        d = dict(src_dict)
        schema_version = d.pop("schema_version")

        verdict = d.pop("verdict")

        code = d.pop("code")

        before = PostgresQueryComparisonWindow.from_dict(d.pop("before"))

        after = PostgresQueryComparisonWindow.from_dict(d.pop("after"))

        queries = []
        _queries = d.pop("queries")
        for queries_item_data in _queries:
            queries_item = PostgresQueryComparisonRow.from_dict(queries_item_data)

            queries.append(queries_item)

        next_step = d.pop("next_step", UNSET)

        postgres_query_comparison = cls(
            schema_version=schema_version,
            verdict=verdict,
            code=code,
            before=before,
            after=after,
            queries=queries,
            next_step=next_step,
        )

        postgres_query_comparison.additional_properties = d
        return postgres_query_comparison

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
