from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.mcp_listing_response_behavior_checks import MCPListingResponseBehaviorChecks
    from ..models.mcp_listing_tool import MCPListingTool
    from ..models.mcp_tool_scan import MCPToolScan


T = TypeVar("T", bound="MCPListingResponse")


@_attrs_define
class MCPListingResponse:
    """A sold MCP server's published listing, as its owner sees it."""

    app: str
    title: str
    summary: str
    """What the server does, as the seller wrote it."""
    endpoint: str
    tools: list[MCPListingTool]
    show_usage: bool
    version: int
    """Bumped on every publish."""
    published_at: datetime.datetime
    page_url: str
    """The public listing page."""
    registry_name: str | Unset = UNSET
    show_status: bool | Unset = UNSET
    server_json_url: str | Unset = UNSET
    """The registry server.json, when registry_name is set."""
    contract_sha256: str | Unset = UNSET
    """The published tool contract's digest; absent when the listing is not gated."""
    probe_secret: str | Unset = UNSET
    """The app secret the gate sends as a bearer token."""
    tool_scan: MCPToolScan | Unset = UNSET
    """A deterministic tool safety scan of the tool, prompt and resource text clients' models read."""
    behavior_checks: MCPListingResponseBehaviorChecks | Unset = UNSET
    """The stored behavior checks, every comparison's match explicit."""
    behavior_checks_sha256: str | Unset = UNSET
    """SHA-256 of the stored behavior checks."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        app = self.app

        title = self.title

        summary = self.summary

        endpoint = self.endpoint

        tools = []
        for tools_item_data in self.tools:
            tools_item = tools_item_data.to_dict()
            tools.append(tools_item)

        show_usage = self.show_usage

        version = self.version

        published_at = self.published_at.isoformat()

        page_url = self.page_url

        registry_name = self.registry_name

        show_status = self.show_status

        server_json_url = self.server_json_url

        contract_sha256 = self.contract_sha256

        probe_secret = self.probe_secret

        tool_scan: dict[str, Any] | Unset = UNSET
        if not isinstance(self.tool_scan, Unset):
            tool_scan = self.tool_scan.to_dict()

        behavior_checks: dict[str, Any] | Unset = UNSET
        if not isinstance(self.behavior_checks, Unset):
            behavior_checks = self.behavior_checks.to_dict()

        behavior_checks_sha256 = self.behavior_checks_sha256

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "app": app,
                "title": title,
                "summary": summary,
                "endpoint": endpoint,
                "tools": tools,
                "show_usage": show_usage,
                "version": version,
                "published_at": published_at,
                "page_url": page_url,
            }
        )
        if registry_name is not UNSET:
            field_dict["registry_name"] = registry_name
        if show_status is not UNSET:
            field_dict["show_status"] = show_status
        if server_json_url is not UNSET:
            field_dict["server_json_url"] = server_json_url
        if contract_sha256 is not UNSET:
            field_dict["contract_sha256"] = contract_sha256
        if probe_secret is not UNSET:
            field_dict["probe_secret"] = probe_secret
        if tool_scan is not UNSET:
            field_dict["tool_scan"] = tool_scan
        if behavior_checks is not UNSET:
            field_dict["behavior_checks"] = behavior_checks
        if behavior_checks_sha256 is not UNSET:
            field_dict["behavior_checks_sha256"] = behavior_checks_sha256

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.mcp_listing_response_behavior_checks import MCPListingResponseBehaviorChecks
        from ..models.mcp_listing_tool import MCPListingTool
        from ..models.mcp_tool_scan import MCPToolScan

        d = dict(src_dict)
        app = d.pop("app")

        title = d.pop("title")

        summary = d.pop("summary")

        endpoint = d.pop("endpoint")

        tools = []
        _tools = d.pop("tools")
        for tools_item_data in _tools:
            tools_item = MCPListingTool.from_dict(tools_item_data)

            tools.append(tools_item)

        show_usage = d.pop("show_usage")

        version = d.pop("version")

        published_at = datetime.datetime.fromisoformat(d.pop("published_at"))

        page_url = d.pop("page_url")

        registry_name = d.pop("registry_name", UNSET)

        show_status = d.pop("show_status", UNSET)

        server_json_url = d.pop("server_json_url", UNSET)

        contract_sha256 = d.pop("contract_sha256", UNSET)

        probe_secret = d.pop("probe_secret", UNSET)

        _tool_scan = d.pop("tool_scan", UNSET)
        tool_scan: MCPToolScan | Unset
        if isinstance(_tool_scan, Unset):
            tool_scan = UNSET
        else:
            tool_scan = MCPToolScan.from_dict(_tool_scan)

        _behavior_checks = d.pop("behavior_checks", UNSET)
        behavior_checks: MCPListingResponseBehaviorChecks | Unset
        if isinstance(_behavior_checks, Unset):
            behavior_checks = UNSET
        else:
            behavior_checks = MCPListingResponseBehaviorChecks.from_dict(_behavior_checks)

        behavior_checks_sha256 = d.pop("behavior_checks_sha256", UNSET)

        mcp_listing_response = cls(
            app=app,
            title=title,
            summary=summary,
            endpoint=endpoint,
            tools=tools,
            show_usage=show_usage,
            version=version,
            published_at=published_at,
            page_url=page_url,
            registry_name=registry_name,
            show_status=show_status,
            server_json_url=server_json_url,
            contract_sha256=contract_sha256,
            probe_secret=probe_secret,
            tool_scan=tool_scan,
            behavior_checks=behavior_checks,
            behavior_checks_sha256=behavior_checks_sha256,
        )

        mcp_listing_response.additional_properties = d
        return mcp_listing_response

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
