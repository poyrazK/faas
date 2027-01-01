from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

T = TypeVar("T", bound="HostedAgentPresetStats")


@_attrs_define
class HostedAgentPresetStats:
    """How the tries of one harness preset went."""

    preset: str
    runs: int
    tries: int
    passed: int
    failed: int
    won: int
    model_spend_millicents: int
    p50_ms: int
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        preset = self.preset

        runs = self.runs

        tries = self.tries

        passed = self.passed

        failed = self.failed

        won = self.won

        model_spend_millicents = self.model_spend_millicents

        p50_ms = self.p50_ms

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "preset": preset,
                "runs": runs,
                "tries": tries,
                "passed": passed,
                "failed": failed,
                "won": won,
                "model_spend_millicents": model_spend_millicents,
                "p50_ms": p50_ms,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        preset = d.pop("preset")

        runs = d.pop("runs")

        tries = d.pop("tries")

        passed = d.pop("passed")

        failed = d.pop("failed")

        won = d.pop("won")

        model_spend_millicents = d.pop("model_spend_millicents")

        p50_ms = d.pop("p50_ms")

        hosted_agent_preset_stats = cls(
            preset=preset,
            runs=runs,
            tries=tries,
            passed=passed,
            failed=failed,
            won=won,
            model_spend_millicents=model_spend_millicents,
            p50_ms=p50_ms,
        )

        hosted_agent_preset_stats.additional_properties = d
        return hosted_agent_preset_stats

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
