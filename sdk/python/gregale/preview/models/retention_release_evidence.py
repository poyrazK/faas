from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

if TYPE_CHECKING:
    from ..models.insight_retention import InsightRetention
    from ..models.insight_retention_request import InsightRetentionRequest


T = TypeVar("T", bound="RetentionReleaseEvidence")


@_attrs_define
class RetentionReleaseEvidence:
    """Retention release evidence."""

    query: InsightRetentionRequest
    """A retention query."""
    result: InsightRetention
    """A retention result."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        query = self.query.to_dict()

        result = self.result.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "query": query,
                "result": result,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.insight_retention import InsightRetention
        from ..models.insight_retention_request import InsightRetentionRequest

        d = dict(src_dict)
        query = InsightRetentionRequest.from_dict(d.pop("query"))

        result = InsightRetention.from_dict(d.pop("result"))

        retention_release_evidence = cls(
            query=query,
            result=result,
        )

        retention_release_evidence.additional_properties = d
        return retention_release_evidence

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
