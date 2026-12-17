from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.mcp_listing_tool import MCPListingTool
    from ..models.put_mcp_listing_request_behavior_checks import PutMCPListingRequestBehaviorChecks
    from ..models.put_mcp_listing_request_contract import PutMCPListingRequestContract


T = TypeVar("T", bound="PutMCPListingRequest")


@_attrs_define
class PutMCPListingRequest:
    """A sold MCP server's listing to publish: the tools are those the server lists now."""

    title: str
    endpoint: str
    """The MCP endpoint, https on the app's own host."""
    tools: list[MCPListingTool]
    summary: str | Unset = UNSET
    """One or two sentences on what the server does."""
    registry_name: str | Unset = UNSET
    """MCP registry name, such as io.github.<user>/<server>; enables server.json."""
    show_usage: bool | Unset = UNSET
    """Show the open customer count on the page."""
    show_status: bool | Unset = UNSET
    """Show availability, errors and latency from real calls on the page (needs the server status release to turn
    on)."""
    contract: PutMCPListingRequestContract | Unset = UNSET
    """The live server's format-2 MCP catalog contract, at most 1,000,000 bytes. Production deploys are then held
    to it. Without it a republish keeps the contract production deploys are held to now, and its probe_secret,
    unless drop_contract is set."""
    drop_contract: bool | Unset = UNSET
    """Republish without a contract, which ends the tool contract gate. Exclusive with contract."""
    probe_secret: str | Unset = UNSET
    """App secret holding a bearer token the gate sends when listing a candidate's tools, for a server that checks
    credentials itself. Needs a contract, sent or kept; empty on a republish that keeps the contract keeps the
    current one."""
    scan_review_reason: str | Unset = UNSET
    """Publish despite high-severity tool safety scan findings: the seller's audited reason the flagged text is
    safe. Without it such findings refuse the publish (422 mcp_tool_scan_blocked)."""
    behavior_checks: PutMCPListingRequestBehaviorChecks | Unset = UNSET
    """Example calls with expected results, in the gregale-mcp.tests.json format (version 1, at most 20 cases,
    65,536 bytes), that every production deploy must pass; a deploy that fails one is refused with
    mcp_behavior_failed unless a behavior override admits it. Cases are tool, resource or prompt calls (no auth
    cases). Tool cases may call only tools whose annotations declare readOnlyHint: true. Results match as a JSON
    subset unless a case sets match: exact. Needs a contract. Without it (or with null) a republish keeps the stored
    checks, unless drop_behavior_checks is set."""
    drop_behavior_checks: bool | Unset = UNSET
    """Remove the listing's behavior checks. Exclusive with behavior_checks."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        title = self.title

        endpoint = self.endpoint

        tools = []
        for tools_item_data in self.tools:
            tools_item = tools_item_data.to_dict()
            tools.append(tools_item)

        summary = self.summary

        registry_name = self.registry_name

        show_usage = self.show_usage

        show_status = self.show_status

        contract: dict[str, Any] | Unset = UNSET
        if not isinstance(self.contract, Unset):
            contract = self.contract.to_dict()

        drop_contract = self.drop_contract

        probe_secret = self.probe_secret

        scan_review_reason = self.scan_review_reason

        behavior_checks: dict[str, Any] | Unset = UNSET
        if not isinstance(self.behavior_checks, Unset):
            behavior_checks = self.behavior_checks.to_dict()

        drop_behavior_checks = self.drop_behavior_checks

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "title": title,
                "endpoint": endpoint,
                "tools": tools,
            }
        )
        if summary is not UNSET:
            field_dict["summary"] = summary
        if registry_name is not UNSET:
            field_dict["registry_name"] = registry_name
        if show_usage is not UNSET:
            field_dict["show_usage"] = show_usage
        if show_status is not UNSET:
            field_dict["show_status"] = show_status
        if contract is not UNSET:
            field_dict["contract"] = contract
        if drop_contract is not UNSET:
            field_dict["drop_contract"] = drop_contract
        if probe_secret is not UNSET:
            field_dict["probe_secret"] = probe_secret
        if scan_review_reason is not UNSET:
            field_dict["scan_review_reason"] = scan_review_reason
        if behavior_checks is not UNSET:
            field_dict["behavior_checks"] = behavior_checks
        if drop_behavior_checks is not UNSET:
            field_dict["drop_behavior_checks"] = drop_behavior_checks

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.mcp_listing_tool import MCPListingTool
        from ..models.put_mcp_listing_request_behavior_checks import PutMCPListingRequestBehaviorChecks
        from ..models.put_mcp_listing_request_contract import PutMCPListingRequestContract

        d = dict(src_dict)
        title = d.pop("title")

        endpoint = d.pop("endpoint")

        tools = []
        _tools = d.pop("tools")
        for tools_item_data in _tools:
            tools_item = MCPListingTool.from_dict(tools_item_data)

            tools.append(tools_item)

        summary = d.pop("summary", UNSET)

        registry_name = d.pop("registry_name", UNSET)

        show_usage = d.pop("show_usage", UNSET)

        show_status = d.pop("show_status", UNSET)

        _contract = d.pop("contract", UNSET)
        contract: PutMCPListingRequestContract | Unset
        if isinstance(_contract, Unset):
            contract = UNSET
        else:
            contract = PutMCPListingRequestContract.from_dict(_contract)

        drop_contract = d.pop("drop_contract", UNSET)

        probe_secret = d.pop("probe_secret", UNSET)

        scan_review_reason = d.pop("scan_review_reason", UNSET)

        _behavior_checks = d.pop("behavior_checks", UNSET)
        behavior_checks: PutMCPListingRequestBehaviorChecks | Unset
        if isinstance(_behavior_checks, Unset):
            behavior_checks = UNSET
        else:
            behavior_checks = PutMCPListingRequestBehaviorChecks.from_dict(_behavior_checks)

        drop_behavior_checks = d.pop("drop_behavior_checks", UNSET)

        put_mcp_listing_request = cls(
            title=title,
            endpoint=endpoint,
            tools=tools,
            summary=summary,
            registry_name=registry_name,
            show_usage=show_usage,
            show_status=show_status,
            contract=contract,
            drop_contract=drop_contract,
            probe_secret=probe_secret,
            scan_review_reason=scan_review_reason,
            behavior_checks=behavior_checks,
            drop_behavior_checks=drop_behavior_checks,
        )

        put_mcp_listing_request.additional_properties = d
        return put_mcp_listing_request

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
