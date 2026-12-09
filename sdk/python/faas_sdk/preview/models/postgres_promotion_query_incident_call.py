from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.postgres_promotion_query_incident_call_tool import (
    PostgresPromotionQueryIncidentCallTool,
    check_postgres_promotion_query_incident_call_tool,
)

if TYPE_CHECKING:
    from ..models.postgres_promotion_query_incident_arguments import PostgresPromotionQueryIncidentArguments


T = TypeVar("T", bound="PostgresPromotionQueryIncidentCall")


@_attrs_define
class PostgresPromotionQueryIncidentCall:
    """A read-only tool call to review retained PostgreSQL query regression evidence."""

    tool: PostgresPromotionQueryIncidentCallTool
    arguments: PostgresPromotionQueryIncidentArguments
    """The workload and observation bounds for reopening a query incident."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        tool: str = self.tool

        arguments = self.arguments.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "tool": tool,
                "arguments": arguments,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.postgres_promotion_query_incident_arguments import PostgresPromotionQueryIncidentArguments

        d = dict(src_dict)
        tool = check_postgres_promotion_query_incident_call_tool(d.pop("tool"))

        arguments = PostgresPromotionQueryIncidentArguments.from_dict(d.pop("arguments"))

        postgres_promotion_query_incident_call = cls(
            tool=tool,
            arguments=arguments,
        )

        postgres_promotion_query_incident_call.additional_properties = d
        return postgres_promotion_query_incident_call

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
