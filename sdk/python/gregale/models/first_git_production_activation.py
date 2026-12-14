from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.first_git_production_activation_visibility import (
    FirstGitProductionActivationVisibility,
    check_first_git_production_activation_visibility,
)
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.promotion_serving_verification import PromotionServingVerification


T = TypeVar("T", bound="FirstGitProductionActivation")


@_attrs_define
class FirstGitProductionActivation:
    """The review or retained receipt for activating the first public release."""

    production_url: str
    traffic_percent: int
    visibility: FirstGitProductionActivationVisibility | Unset = UNSET
    review_token: str | Unset = UNSET
    review_expires_at: datetime.datetime | Unset = UNSET
    accepted_at: datetime.datetime | Unset = UNSET
    proof: PromotionServingVerification | Unset = UNSET
    """The observed production response and its serving deployment after promotion."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        production_url = self.production_url

        traffic_percent = self.traffic_percent

        visibility: str | Unset = UNSET
        if not isinstance(self.visibility, Unset):
            visibility = self.visibility

        review_token = self.review_token

        review_expires_at: str | Unset = UNSET
        if not isinstance(self.review_expires_at, Unset):
            review_expires_at = self.review_expires_at.isoformat()

        accepted_at: str | Unset = UNSET
        if not isinstance(self.accepted_at, Unset):
            accepted_at = self.accepted_at.isoformat()

        proof: dict[str, Any] | Unset = UNSET
        if not isinstance(self.proof, Unset):
            proof = self.proof.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "production_url": production_url,
                "traffic_percent": traffic_percent,
            }
        )
        if visibility is not UNSET:
            field_dict["visibility"] = visibility
        if review_token is not UNSET:
            field_dict["review_token"] = review_token
        if review_expires_at is not UNSET:
            field_dict["review_expires_at"] = review_expires_at
        if accepted_at is not UNSET:
            field_dict["accepted_at"] = accepted_at
        if proof is not UNSET:
            field_dict["proof"] = proof

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.promotion_serving_verification import PromotionServingVerification

        d = dict(src_dict)
        production_url = d.pop("production_url")

        traffic_percent = d.pop("traffic_percent")

        _visibility = d.pop("visibility", UNSET)
        visibility: FirstGitProductionActivationVisibility | Unset
        if isinstance(_visibility, Unset):
            visibility = UNSET
        else:
            visibility = check_first_git_production_activation_visibility(_visibility)

        review_token = d.pop("review_token", UNSET)

        _review_expires_at = d.pop("review_expires_at", UNSET)
        review_expires_at: datetime.datetime | Unset
        if isinstance(_review_expires_at, Unset):
            review_expires_at = UNSET
        else:
            review_expires_at = datetime.datetime.fromisoformat(_review_expires_at)

        _accepted_at = d.pop("accepted_at", UNSET)
        accepted_at: datetime.datetime | Unset
        if isinstance(_accepted_at, Unset):
            accepted_at = UNSET
        else:
            accepted_at = datetime.datetime.fromisoformat(_accepted_at)

        _proof = d.pop("proof", UNSET)
        proof: PromotionServingVerification | Unset
        if isinstance(_proof, Unset):
            proof = UNSET
        else:
            proof = PromotionServingVerification.from_dict(_proof)

        first_git_production_activation = cls(
            production_url=production_url,
            traffic_percent=traffic_percent,
            visibility=visibility,
            review_token=review_token,
            review_expires_at=review_expires_at,
            accepted_at=accepted_at,
            proof=proof,
        )

        first_git_production_activation.additional_properties = d
        return first_git_production_activation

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
