from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

if TYPE_CHECKING:
    from ..models.promotion_serving_verification import PromotionServingVerification


T = TypeVar("T", bound="PromotionServingVerificationsRepairs")


@_attrs_define
class PromotionServingVerificationsRepairs:
    """Retained exact-route repair proofs keyed by the source promotion attempt, regression incident, or replay comparison."""

    additional_properties: dict[str, PromotionServingVerification] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:

        field_dict: dict[str, Any] = {}
        for prop_name, prop in self.additional_properties.items():
            field_dict[prop_name] = prop.to_dict()

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.promotion_serving_verification import PromotionServingVerification

        d = dict(src_dict)
        promotion_serving_verifications_repairs = cls()

        additional_properties = {}
        for prop_name, prop_dict in d.items():
            additional_property = PromotionServingVerification.from_dict(prop_dict)

            additional_properties[prop_name] = additional_property

        promotion_serving_verifications_repairs.additional_properties = additional_properties
        return promotion_serving_verifications_repairs

    @property
    def additional_keys(self) -> list[str]:
        return list(self.additional_properties.keys())

    def __getitem__(self, key: str) -> PromotionServingVerification:
        return self.additional_properties[key]

    def __setitem__(self, key: str, value: PromotionServingVerification) -> None:
        self.additional_properties[key] = value

    def __delitem__(self, key: str) -> None:
        del self.additional_properties[key]

    def __contains__(self, key: str) -> bool:
        return key in self.additional_properties
