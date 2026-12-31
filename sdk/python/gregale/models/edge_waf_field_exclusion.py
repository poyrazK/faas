from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

T = TypeVar("T", bound="EdgeWAFFieldExclusion")


@_attrs_define
class EdgeWAFFieldExclusion:
    """Leaves one CRS rule out of scoring when all it matched in a request is one field. The rule still scores every other
    field and path.

    """

    rule_id: int
    field: str
    """The field as detections name it in waf_locations, such as ARGS:json.body, REQUEST_HEADERS:x-api-version or
    REQUEST_COOKIES:prefs. ARGS covers query and body arguments. A * segment stands for an array index."""
    path: str | Unset = UNSET
    """Exact decoded request path, or omitted for every path the rule covers. An {id} segment stands for a number,
    UUID or other id. A trailing slash is ignored."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        rule_id = self.rule_id

        field = self.field

        path = self.path

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "rule_id": rule_id,
                "field": field,
            }
        )
        if path is not UNSET:
            field_dict["path"] = path

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        rule_id = d.pop("rule_id")

        field = d.pop("field")

        path = d.pop("path", UNSET)

        edge_waf_field_exclusion = cls(
            rule_id=rule_id,
            field=field,
            path=path,
        )

        edge_waf_field_exclusion.additional_properties = d
        return edge_waf_field_exclusion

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
