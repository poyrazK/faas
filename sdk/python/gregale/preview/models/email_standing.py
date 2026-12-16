from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.email_standing_state import EmailStandingState, check_email_standing_state
from ..types import UNSET, Unset

T = TypeVar("T", bound="EmailStanding")


@_attrs_define
class EmailStanding:
    """The account's sending standing. Paused, suspended and held accounts cannot send until Gregale reviews them."""

    state: EmailStandingState
    reason: str | Unset = UNSET
    samples: int | Unset = UNSET
    bounces: int | Unset = UNSET
    complaints: int | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        state: str = self.state

        reason = self.reason

        samples = self.samples

        bounces = self.bounces

        complaints = self.complaints

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "state": state,
            }
        )
        if reason is not UNSET:
            field_dict["reason"] = reason
        if samples is not UNSET:
            field_dict["samples"] = samples
        if bounces is not UNSET:
            field_dict["bounces"] = bounces
        if complaints is not UNSET:
            field_dict["complaints"] = complaints

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        state = check_email_standing_state(d.pop("state"))

        reason = d.pop("reason", UNSET)

        samples = d.pop("samples", UNSET)

        bounces = d.pop("bounces", UNSET)

        complaints = d.pop("complaints", UNSET)

        email_standing = cls(
            state=state,
            reason=reason,
            samples=samples,
            bounces=bounces,
            complaints=complaints,
        )

        email_standing.additional_properties = d
        return email_standing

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
