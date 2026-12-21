from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.platform_tenant_self_health_response_band import (
    PlatformTenantSelfHealthResponseBand,
    check_platform_tenant_self_health_response_band,
)
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.customer_health_reason import CustomerHealthReason


T = TypeVar("T", bound="PlatformTenantSelfHealthResponse")


@_attrs_define
class PlatformTenantSelfHealthResponse:
    """A tenant's own health score: 100 minus the points each reason cost."""

    tenant_id: UUID
    score: int
    band: PlatformTenantSelfHealthResponseBand
    """healthy from 70, at_risk from 40, critical below; unknown with too little data."""
    reasons: list[CustomerHealthReason]
    """What cost the score points, largest first, at most 5."""
    computed_at: datetime.datetime | Unset = UNSET
    """When the score was computed; absent while unknown."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        tenant_id = str(self.tenant_id)

        score = self.score

        band: str = self.band

        reasons = []
        for reasons_item_data in self.reasons:
            reasons_item = reasons_item_data.to_dict()
            reasons.append(reasons_item)

        computed_at: str | Unset = UNSET
        if not isinstance(self.computed_at, Unset):
            computed_at = self.computed_at.isoformat()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "tenant_id": tenant_id,
                "score": score,
                "band": band,
                "reasons": reasons,
            }
        )
        if computed_at is not UNSET:
            field_dict["computed_at"] = computed_at

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.customer_health_reason import CustomerHealthReason

        d = dict(src_dict)
        tenant_id = UUID(d.pop("tenant_id"))

        score = d.pop("score")

        band = check_platform_tenant_self_health_response_band(d.pop("band"))

        reasons = []
        _reasons = d.pop("reasons")
        for reasons_item_data in _reasons:
            reasons_item = CustomerHealthReason.from_dict(reasons_item_data)

            reasons.append(reasons_item)

        _computed_at = d.pop("computed_at", UNSET)
        computed_at: datetime.datetime | Unset
        if isinstance(_computed_at, Unset):
            computed_at = UNSET
        else:
            computed_at = datetime.datetime.fromisoformat(_computed_at)

        platform_tenant_self_health_response = cls(
            tenant_id=tenant_id,
            score=score,
            band=band,
            reasons=reasons,
            computed_at=computed_at,
        )

        platform_tenant_self_health_response.additional_properties = d
        return platform_tenant_self_health_response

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
