from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.comparison_canary_verification_status import (
    ComparisonCanaryVerificationStatus,
    check_comparison_canary_verification_status,
)
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.promotion_serving_verification import PromotionServingVerification


T = TypeVar("T", bound="ComparisonCanaryVerification")


@_attrs_define
class ComparisonCanaryVerification:
    """The verification associated with a reviewed comparison canary stage."""

    status: ComparisonCanaryVerificationStatus
    candidate: PromotionServingVerification | Unset = UNSET
    """The observed production response and its serving deployment after promotion."""
    predecessor: PromotionServingVerification | Unset = UNSET
    """The observed production response and its serving deployment after promotion."""
    restoration: PromotionServingVerification | Unset = UNSET
    """The observed production response and its serving deployment after promotion."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        status: str = self.status

        candidate: dict[str, Any] | Unset = UNSET
        if not isinstance(self.candidate, Unset):
            candidate = self.candidate.to_dict()

        predecessor: dict[str, Any] | Unset = UNSET
        if not isinstance(self.predecessor, Unset):
            predecessor = self.predecessor.to_dict()

        restoration: dict[str, Any] | Unset = UNSET
        if not isinstance(self.restoration, Unset):
            restoration = self.restoration.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "status": status,
            }
        )
        if candidate is not UNSET:
            field_dict["candidate"] = candidate
        if predecessor is not UNSET:
            field_dict["predecessor"] = predecessor
        if restoration is not UNSET:
            field_dict["restoration"] = restoration

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.promotion_serving_verification import PromotionServingVerification

        d = dict(src_dict)
        status = check_comparison_canary_verification_status(d.pop("status"))

        _candidate = d.pop("candidate", UNSET)
        candidate: PromotionServingVerification | Unset
        if isinstance(_candidate, Unset):
            candidate = UNSET
        else:
            candidate = PromotionServingVerification.from_dict(_candidate)

        _predecessor = d.pop("predecessor", UNSET)
        predecessor: PromotionServingVerification | Unset
        if isinstance(_predecessor, Unset):
            predecessor = UNSET
        else:
            predecessor = PromotionServingVerification.from_dict(_predecessor)

        _restoration = d.pop("restoration", UNSET)
        restoration: PromotionServingVerification | Unset
        if isinstance(_restoration, Unset):
            restoration = UNSET
        else:
            restoration = PromotionServingVerification.from_dict(_restoration)

        comparison_canary_verification = cls(
            status=status,
            candidate=candidate,
            predecessor=predecessor,
            restoration=restoration,
        )

        comparison_canary_verification.additional_properties = d
        return comparison_canary_verification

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
