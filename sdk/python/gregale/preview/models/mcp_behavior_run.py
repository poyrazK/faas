from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

if TYPE_CHECKING:
    from ..models.mcp_behavior_result import MCPBehaviorResult


T = TypeVar("T", bound="MCPBehaviorRun")


@_attrs_define
class MCPBehaviorRun:
    """One production candidate's run of the listing's behavior checks."""

    checks_sha256: str
    """SHA-256 of the checks that ran."""
    passed: int
    failed: int
    results: list[MCPBehaviorResult]
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        checks_sha256 = self.checks_sha256

        passed = self.passed

        failed = self.failed

        results = []
        for results_item_data in self.results:
            results_item = results_item_data.to_dict()
            results.append(results_item)

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "checks_sha256": checks_sha256,
                "passed": passed,
                "failed": failed,
                "results": results,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.mcp_behavior_result import MCPBehaviorResult

        d = dict(src_dict)
        checks_sha256 = d.pop("checks_sha256")

        passed = d.pop("passed")

        failed = d.pop("failed")

        results = []
        _results = d.pop("results")
        for results_item_data in _results:
            results_item = MCPBehaviorResult.from_dict(results_item_data)

            results.append(results_item)

        mcp_behavior_run = cls(
            checks_sha256=checks_sha256,
            passed=passed,
            failed=failed,
            results=results,
        )

        mcp_behavior_run.additional_properties = d
        return mcp_behavior_run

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
