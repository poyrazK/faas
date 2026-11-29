from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

T = TypeVar("T", bound="DataAPIMCPResponse")


@_attrs_define
class DataAPIMCPResponse:
    """The Data API's status and body for an MCP data tool operation."""

    app: str
    status: int
    """The Data API's HTTP status."""
    duration_ms: int
    body: Any | Unset = UNSET
    """The Data API's JSON answer; a non-JSON answer as a string."""
    content_range: str | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        app = self.app

        status = self.status

        duration_ms = self.duration_ms

        body = self.body

        content_range = self.content_range

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "app": app,
                "status": status,
                "duration_ms": duration_ms,
            }
        )
        if body is not UNSET:
            field_dict["body"] = body
        if content_range is not UNSET:
            field_dict["content_range"] = content_range

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        app = d.pop("app")

        status = d.pop("status")

        duration_ms = d.pop("duration_ms")

        body = d.pop("body", UNSET)

        content_range = d.pop("content_range", UNSET)

        data_apimcp_response = cls(
            app=app,
            status=status,
            duration_ms=duration_ms,
            body=body,
            content_range=content_range,
        )

        data_apimcp_response.additional_properties = d
        return data_apimcp_response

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
