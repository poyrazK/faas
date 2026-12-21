from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.customer_health_reason_code import CustomerHealthReasonCode, check_customer_health_reason_code
from ..types import UNSET, Unset

T = TypeVar("T", bound="CustomerHealthReason")


@_attrs_define
class CustomerHealthReason:
    """One reason a customer health score lost points, with the points it cost and the observed value."""

    code: CustomerHealthReasonCode
    """Stable reason code."""
    points: int
    """Points the reason cost."""
    observed: int | Unset = UNSET
    """The value behind it: a drop in percent, a count, or days left."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        code: str = self.code

        points = self.points

        observed = self.observed

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "code": code,
                "points": points,
            }
        )
        if observed is not UNSET:
            field_dict["observed"] = observed

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        code = check_customer_health_reason_code(d.pop("code"))

        points = d.pop("points")

        observed = d.pop("observed", UNSET)

        customer_health_reason = cls(
            code=code,
            points=points,
            observed=observed,
        )

        customer_health_reason.additional_properties = d
        return customer_health_reason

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
