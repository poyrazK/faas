from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.mcp_tool_scan_finding import MCPToolScanFinding


T = TypeVar("T", bound="MCPToolScan")


@_attrs_define
class MCPToolScan:
    """A deterministic tool safety scan of the tool, prompt and resource text clients' models read (ADR-20261128135329)."""

    rule_set: int
    """The scanner rule set version."""
    scanned_at: datetime.datetime
    high: int
    medium: int
    low: int
    findings: list[MCPToolScanFinding]
    truncated: bool | Unset = UNSET
    """More findings matched than the 100 kept."""
    review: str | Unset = UNSET
    """The seller's reason for publishing despite high findings."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        rule_set = self.rule_set

        scanned_at = self.scanned_at.isoformat()

        high = self.high

        medium = self.medium

        low = self.low

        findings = []
        for findings_item_data in self.findings:
            findings_item = findings_item_data.to_dict()
            findings.append(findings_item)

        truncated = self.truncated

        review = self.review

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "rule_set": rule_set,
                "scanned_at": scanned_at,
                "high": high,
                "medium": medium,
                "low": low,
                "findings": findings,
            }
        )
        if truncated is not UNSET:
            field_dict["truncated"] = truncated
        if review is not UNSET:
            field_dict["review"] = review

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.mcp_tool_scan_finding import MCPToolScanFinding

        d = dict(src_dict)
        rule_set = d.pop("rule_set")

        scanned_at = datetime.datetime.fromisoformat(d.pop("scanned_at"))

        high = d.pop("high")

        medium = d.pop("medium")

        low = d.pop("low")

        findings = []
        _findings = d.pop("findings")
        for findings_item_data in _findings:
            findings_item = MCPToolScanFinding.from_dict(findings_item_data)

            findings.append(findings_item)

        truncated = d.pop("truncated", UNSET)

        review = d.pop("review", UNSET)

        mcp_tool_scan = cls(
            rule_set=rule_set,
            scanned_at=scanned_at,
            high=high,
            medium=medium,
            low=low,
            findings=findings,
            truncated=truncated,
            review=review,
        )

        mcp_tool_scan.additional_properties = d
        return mcp_tool_scan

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
