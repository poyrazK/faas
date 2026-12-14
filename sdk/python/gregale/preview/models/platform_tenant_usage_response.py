from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.platform_tenant_ai_usage_response import PlatformTenantAIUsageResponse
    from ..models.platform_tenant_usage_bucket_response import PlatformTenantUsageBucketResponse


T = TypeVar("T", bound="PlatformTenantUsageResponse")


@_attrs_define
class PlatformTenantUsageResponse:
    """Cross-app raw usage totals with app and consumer, surface, or JWT-rule attribution."""

    tenant_id: UUID
    period_start: datetime.datetime
    period_end: datetime.datetime
    request_count: int
    error_count: int
    billable_units: int
    buckets: list[PlatformTenantUsageBucketResponse]
    as_of: datetime.datetime
    ai_tokens: int | Unset = UNSET
    """AI gateway input plus output tokens the tenant used in the window; no cost (ADR-20261212122309)."""
    ai: list[PlatformTenantAIUsageResponse] | Unset = UNSET
    """AI gateway use per integration and calling app, tokens only."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        tenant_id = str(self.tenant_id)

        period_start = self.period_start.isoformat()

        period_end = self.period_end.isoformat()

        request_count = self.request_count

        error_count = self.error_count

        billable_units = self.billable_units

        buckets = []
        for buckets_item_data in self.buckets:
            buckets_item = buckets_item_data.to_dict()
            buckets.append(buckets_item)

        as_of = self.as_of.isoformat()

        ai_tokens = self.ai_tokens

        ai: list[dict[str, Any]] | Unset = UNSET
        if not isinstance(self.ai, Unset):
            ai = []
            for ai_item_data in self.ai:
                ai_item = ai_item_data.to_dict()
                ai.append(ai_item)

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "tenant_id": tenant_id,
                "period_start": period_start,
                "period_end": period_end,
                "request_count": request_count,
                "error_count": error_count,
                "billable_units": billable_units,
                "buckets": buckets,
                "as_of": as_of,
            }
        )
        if ai_tokens is not UNSET:
            field_dict["ai_tokens"] = ai_tokens
        if ai is not UNSET:
            field_dict["ai"] = ai

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.platform_tenant_ai_usage_response import PlatformTenantAIUsageResponse
        from ..models.platform_tenant_usage_bucket_response import PlatformTenantUsageBucketResponse

        d = dict(src_dict)
        tenant_id = UUID(d.pop("tenant_id"))

        period_start = datetime.datetime.fromisoformat(d.pop("period_start"))

        period_end = datetime.datetime.fromisoformat(d.pop("period_end"))

        request_count = d.pop("request_count")

        error_count = d.pop("error_count")

        billable_units = d.pop("billable_units")

        buckets = []
        _buckets = d.pop("buckets")
        for buckets_item_data in _buckets:
            buckets_item = PlatformTenantUsageBucketResponse.from_dict(buckets_item_data)

            buckets.append(buckets_item)

        as_of = datetime.datetime.fromisoformat(d.pop("as_of"))

        ai_tokens = d.pop("ai_tokens", UNSET)

        _ai = d.pop("ai", UNSET)
        ai: list[PlatformTenantAIUsageResponse] | Unset = UNSET
        if _ai is not UNSET:
            ai = []
            for ai_item_data in _ai:
                ai_item = PlatformTenantAIUsageResponse.from_dict(ai_item_data)

                ai.append(ai_item)

        platform_tenant_usage_response = cls(
            tenant_id=tenant_id,
            period_start=period_start,
            period_end=period_end,
            request_count=request_count,
            error_count=error_count,
            billable_units=billable_units,
            buckets=buckets,
            as_of=as_of,
            ai_tokens=ai_tokens,
            ai=ai,
        )

        platform_tenant_usage_response.additional_properties = d
        return platform_tenant_usage_response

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
