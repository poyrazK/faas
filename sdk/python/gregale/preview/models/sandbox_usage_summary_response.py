from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.sandbox_usage_summary_response_billing_mode import (
    SandboxUsageSummaryResponseBillingMode,
    check_sandbox_usage_summary_response_billing_mode,
)

T = TypeVar("T", bound="SandboxUsageSummaryResponse")


@_attrs_define
class SandboxUsageSummaryResponse:
    """One UTC calendar month of sandbox session running time (ADR-20261214155209 amendment 1)."""

    billing_mode: SandboxUsageSummaryResponseBillingMode
    """The platform's sandbox billing mode now."""
    sessions: int
    """Sessions with billed running time this month."""
    gb_hours: float
    """Billed sandbox running time. Already part of used_gb_hours and draws on the same allowance."""
    shadow_gb_hours: float
    """Running time measured while billing was in shadow mode: what would have been billed. Not billed and not part
    of used_gb_hours."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        billing_mode: str = self.billing_mode

        sessions = self.sessions

        gb_hours = self.gb_hours

        shadow_gb_hours = self.shadow_gb_hours

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "billing_mode": billing_mode,
                "sessions": sessions,
                "gb_hours": gb_hours,
                "shadow_gb_hours": shadow_gb_hours,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        billing_mode = check_sandbox_usage_summary_response_billing_mode(d.pop("billing_mode"))

        sessions = d.pop("sessions")

        gb_hours = d.pop("gb_hours")

        shadow_gb_hours = d.pop("shadow_gb_hours")

        sandbox_usage_summary_response = cls(
            billing_mode=billing_mode,
            sessions=sessions,
            gb_hours=gb_hours,
            shadow_gb_hours=shadow_gb_hours,
        )

        sandbox_usage_summary_response.additional_properties = d
        return sandbox_usage_summary_response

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
