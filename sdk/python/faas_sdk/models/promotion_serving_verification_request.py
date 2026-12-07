from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.production_repair_verification_target import ProductionRepairVerificationTarget


T = TypeVar("T", bound="PromotionServingVerificationRequest")


@_attrs_define
class PromotionServingVerificationRequest:
    """Select the production path and exact promotion attempt to verify."""

    predecessor: bool | Unset = UNSET
    """Check the predecessor after guarded rollback."""
    repair: ProductionRepairVerificationTarget | Unset = UNSET
    """Check the original GET against the promoted merge of the exact repair PR. Supply one of from_promotion,
    from_incident, or from_comparison."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        predecessor = self.predecessor

        repair: dict[str, Any] | Unset = UNSET
        if not isinstance(self.repair, Unset):
            repair = self.repair.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update({})
        if predecessor is not UNSET:
            field_dict["predecessor"] = predecessor
        if repair is not UNSET:
            field_dict["repair"] = repair

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.production_repair_verification_target import ProductionRepairVerificationTarget

        d = dict(src_dict)
        predecessor = d.pop("predecessor", UNSET)

        _repair = d.pop("repair", UNSET)
        repair: ProductionRepairVerificationTarget | Unset
        if isinstance(_repair, Unset):
            repair = UNSET
        else:
            repair = ProductionRepairVerificationTarget.from_dict(_repair)

        promotion_serving_verification_request = cls(
            predecessor=predecessor,
            repair=repair,
        )

        promotion_serving_verification_request.additional_properties = d
        return promotion_serving_verification_request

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
