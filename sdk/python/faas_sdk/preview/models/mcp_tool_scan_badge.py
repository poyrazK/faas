from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.mcp_tool_scan_badge_source import MCPToolScanBadgeSource, check_mcp_tool_scan_badge_source
from ..models.mcp_tool_scan_badge_status import MCPToolScanBadgeStatus, check_mcp_tool_scan_badge_status
from ..types import UNSET, Unset

T = TypeVar("T", bound="MCPToolScanBadge")


@_attrs_define
class MCPToolScanBadge:
    """What a public listing shows of the tool safety scan."""

    rule_set: int
    scanned_at: datetime.datetime
    source: MCPToolScanBadgeSource
    """listing: the tools the seller published; deployment: the tools the live deployment served to the deploy
    check."""
    status: MCPToolScanBadgeStatus
    """clean: no high-severity findings; reviewed: the seller shipped reviewed_high findings with an audited
    reason."""
    reviewed_high: int | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        rule_set = self.rule_set

        scanned_at = self.scanned_at.isoformat()

        source: str = self.source

        status: str = self.status

        reviewed_high = self.reviewed_high

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "rule_set": rule_set,
                "scanned_at": scanned_at,
                "source": source,
                "status": status,
            }
        )
        if reviewed_high is not UNSET:
            field_dict["reviewed_high"] = reviewed_high

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        rule_set = d.pop("rule_set")

        scanned_at = datetime.datetime.fromisoformat(d.pop("scanned_at"))

        source = check_mcp_tool_scan_badge_source(d.pop("source"))

        status = check_mcp_tool_scan_badge_status(d.pop("status"))

        reviewed_high = d.pop("reviewed_high", UNSET)

        mcp_tool_scan_badge = cls(
            rule_set=rule_set,
            scanned_at=scanned_at,
            source=source,
            status=status,
            reviewed_high=reviewed_high,
        )

        mcp_tool_scan_badge.additional_properties = d
        return mcp_tool_scan_badge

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
