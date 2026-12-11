from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

T = TypeVar("T", bound="PutMCPListingRequestBehaviorChecks")


@_attrs_define
class PutMCPListingRequestBehaviorChecks:
    """Example calls with expected results, in the gregale-mcp.tests.json format (version 1, at most 20 cases, 65,536
    bytes), that every production deploy must pass; a deploy that fails one is refused with mcp_behavior_failed unless a
    behavior override admits it. Cases are tool, resource or prompt calls (no auth cases). Tool cases may call only
    tools whose annotations declare readOnlyHint: true. Results match as a JSON subset unless a case sets match: exact.
    Needs a contract. Without it (or with null) a republish keeps the stored checks, unless drop_behavior_checks is set.

    """

    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        put_mcp_listing_request_behavior_checks = cls()

        put_mcp_listing_request_behavior_checks.additional_properties = d
        return put_mcp_listing_request_behavior_checks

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
