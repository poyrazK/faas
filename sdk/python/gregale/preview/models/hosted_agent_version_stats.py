from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

T = TypeVar("T", bound="HostedAgentVersionStats")


@_attrs_define
class HostedAgentVersionStats:
    """One version's share of a hosted agent's statistics. Times are in milliseconds and spend is in thousandths of a cent."""

    version: int
    runs: int
    succeeded: int
    failed: int
    model_spend_millicents: int
    model_calls: int
    p50_ms: int
    p95_ms: int
    looped: int | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        version = self.version

        runs = self.runs

        succeeded = self.succeeded

        failed = self.failed

        model_spend_millicents = self.model_spend_millicents

        model_calls = self.model_calls

        p50_ms = self.p50_ms

        p95_ms = self.p95_ms

        looped = self.looped

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "version": version,
                "runs": runs,
                "succeeded": succeeded,
                "failed": failed,
                "model_spend_millicents": model_spend_millicents,
                "model_calls": model_calls,
                "p50_ms": p50_ms,
                "p95_ms": p95_ms,
            }
        )
        if looped is not UNSET:
            field_dict["looped"] = looped

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        version = d.pop("version")

        runs = d.pop("runs")

        succeeded = d.pop("succeeded")

        failed = d.pop("failed")

        model_spend_millicents = d.pop("model_spend_millicents")

        model_calls = d.pop("model_calls")

        p50_ms = d.pop("p50_ms")

        p95_ms = d.pop("p95_ms")

        looped = d.pop("looped", UNSET)

        hosted_agent_version_stats = cls(
            version=version,
            runs=runs,
            succeeded=succeeded,
            failed=failed,
            model_spend_millicents=model_spend_millicents,
            model_calls=model_calls,
            p50_ms=p50_ms,
            p95_ms=p95_ms,
            looped=looped,
        )

        hosted_agent_version_stats.additional_properties = d
        return hosted_agent_version_stats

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
