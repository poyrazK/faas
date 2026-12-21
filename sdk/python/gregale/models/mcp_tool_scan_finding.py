from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.mcp_tool_scan_finding_kind import MCPToolScanFindingKind, check_mcp_tool_scan_finding_kind
from ..models.mcp_tool_scan_finding_severity import MCPToolScanFindingSeverity, check_mcp_tool_scan_finding_severity
from ..types import UNSET, Unset

T = TypeVar("T", bound="MCPToolScanFinding")


@_attrs_define
class MCPToolScanFinding:
    """One rule match of a tool safety scan."""

    rule: str
    """Such as instruction_override, concealment, sensitive_file or exfiltration."""
    severity: MCPToolScanFindingSeverity
    kind: MCPToolScanFindingKind
    name: str
    path: str
    """JSON pointer to the matched text within the item."""
    excerpt: str | Unset = UNSET
    """The matched text, escaped and at most 120 characters."""
    text_sha256: str | Unset = UNSET
    """SHA-256 of the whole field; a review covers exactly this text."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        rule = self.rule

        severity: str = self.severity

        kind: str = self.kind

        name = self.name

        path = self.path

        excerpt = self.excerpt

        text_sha256 = self.text_sha256

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "rule": rule,
                "severity": severity,
                "kind": kind,
                "name": name,
                "path": path,
            }
        )
        if excerpt is not UNSET:
            field_dict["excerpt"] = excerpt
        if text_sha256 is not UNSET:
            field_dict["text_sha256"] = text_sha256

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        rule = d.pop("rule")

        severity = check_mcp_tool_scan_finding_severity(d.pop("severity"))

        kind = check_mcp_tool_scan_finding_kind(d.pop("kind"))

        name = d.pop("name")

        path = d.pop("path")

        excerpt = d.pop("excerpt", UNSET)

        text_sha256 = d.pop("text_sha256", UNSET)

        mcp_tool_scan_finding = cls(
            rule=rule,
            severity=severity,
            kind=kind,
            name=name,
            path=path,
            excerpt=excerpt,
            text_sha256=text_sha256,
        )

        mcp_tool_scan_finding.additional_properties = d
        return mcp_tool_scan_finding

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
