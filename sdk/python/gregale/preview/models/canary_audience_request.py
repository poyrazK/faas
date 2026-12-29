from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar, cast

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

T = TypeVar("T", bound="CanaryAudienceRequest")


@_attrs_define
class CanaryAudienceRequest:
    """A customer stage: only these customers get the new release first, then the canary continues to everyone. Preview."""

    customers: list[str] | Unset = UNSET
    """Platform customer IDs. A deploy request may also use `ref:EXTERNAL_REF`; the stored audience holds the ID."""
    plans: list[str] | Unset = UNSET
    """Names of the account's customer plans."""
    cohorts: list[str] | Unset = UNSET
    """Cohort keys of the project's production environment."""
    duration: str | Unset = UNSET
    """Shortest time the stage lasts, from 5m to 24h; default 1h. The stage also waits for 20 requests from the
    chosen customers, and the release is aborted 24 hours after the set time without them."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        customers: list[str] | Unset = UNSET
        if not isinstance(self.customers, Unset):
            customers = self.customers

        plans: list[str] | Unset = UNSET
        if not isinstance(self.plans, Unset):
            plans = self.plans

        cohorts: list[str] | Unset = UNSET
        if not isinstance(self.cohorts, Unset):
            cohorts = self.cohorts

        duration = self.duration

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update({})
        if customers is not UNSET:
            field_dict["customers"] = customers
        if plans is not UNSET:
            field_dict["plans"] = plans
        if cohorts is not UNSET:
            field_dict["cohorts"] = cohorts
        if duration is not UNSET:
            field_dict["duration"] = duration

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        customers = cast(list[str], d.pop("customers", UNSET))

        plans = cast(list[str], d.pop("plans", UNSET))

        cohorts = cast(list[str], d.pop("cohorts", UNSET))

        duration = d.pop("duration", UNSET)

        canary_audience_request = cls(
            customers=customers,
            plans=plans,
            cohorts=cohorts,
            duration=duration,
        )

        canary_audience_request.additional_properties = d
        return canary_audience_request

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
