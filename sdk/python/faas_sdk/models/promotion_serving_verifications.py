from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.comparison_canary_abort_receipt import ComparisonCanaryAbortReceipt
    from ..models.comparison_canary_advance_receipt import ComparisonCanaryAdvanceReceipt
    from ..models.comparison_canary_verification import ComparisonCanaryVerification
    from ..models.promotion_serving_verification import PromotionServingVerification
    from ..models.promotion_serving_verifications_repairs import PromotionServingVerificationsRepairs


T = TypeVar("T", bound="PromotionServingVerifications")


@_attrs_define
class PromotionServingVerifications:
    """The recorded serving checks associated with a promotion."""

    staged_preview_check_id: str | Unset = UNSET
    staged_preview_comparison_url: str | Unset = UNSET
    """Authenticated source link for the saved preview rollout."""
    production: PromotionServingVerification | Unset = UNSET
    """The observed production response and its serving deployment after promotion."""
    predecessor: PromotionServingVerification | Unset = UNSET
    """The observed production response and its serving deployment after promotion."""
    comparison_canary: ComparisonCanaryVerification | Unset = _attrs_field(default=UNSET, kw_only=True)
    """The verification associated with a reviewed comparison canary stage."""
    repairs: PromotionServingVerificationsRepairs | Unset = UNSET
    """Retained exact-route repair proofs keyed by the source promotion attempt, regression incident, or replay
    comparison."""
    comparison_abort: ComparisonCanaryAbortReceipt | Unset = UNSET
    """Committed exact abort and predecessor restoration. Current production traffic and the original GET are
    reported separately."""
    comparison_advances: list[ComparisonCanaryAdvanceReceipt] | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        staged_preview_check_id = self.staged_preview_check_id

        staged_preview_comparison_url = self.staged_preview_comparison_url

        production: dict[str, Any] | Unset = UNSET
        if not isinstance(self.production, Unset):
            production = self.production.to_dict()

        predecessor: dict[str, Any] | Unset = UNSET
        if not isinstance(self.predecessor, Unset):
            predecessor = self.predecessor.to_dict()

        comparison_canary: dict[str, Any] | Unset = UNSET
        if not isinstance(self.comparison_canary, Unset):
            comparison_canary = self.comparison_canary.to_dict()

        repairs: dict[str, Any] | Unset = UNSET
        if not isinstance(self.repairs, Unset):
            repairs = self.repairs.to_dict()

        comparison_abort: dict[str, Any] | Unset = UNSET
        if not isinstance(self.comparison_abort, Unset):
            comparison_abort = self.comparison_abort.to_dict()

        comparison_advances: list[dict[str, Any]] | Unset = UNSET
        if not isinstance(self.comparison_advances, Unset):
            comparison_advances = []
            for comparison_advances_item_data in self.comparison_advances:
                comparison_advances_item = comparison_advances_item_data.to_dict()
                comparison_advances.append(comparison_advances_item)

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update({})
        if staged_preview_check_id is not UNSET:
            field_dict["staged_preview_check_id"] = staged_preview_check_id
        if staged_preview_comparison_url is not UNSET:
            field_dict["staged_preview_comparison_url"] = staged_preview_comparison_url
        if production is not UNSET:
            field_dict["production"] = production
        if predecessor is not UNSET:
            field_dict["predecessor"] = predecessor
        if comparison_canary is not UNSET:
            field_dict["comparison_canary"] = comparison_canary
        if repairs is not UNSET:
            field_dict["repairs"] = repairs
        if comparison_abort is not UNSET:
            field_dict["comparison_abort"] = comparison_abort
        if comparison_advances is not UNSET:
            field_dict["comparison_advances"] = comparison_advances

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.comparison_canary_abort_receipt import ComparisonCanaryAbortReceipt
        from ..models.comparison_canary_advance_receipt import ComparisonCanaryAdvanceReceipt
        from ..models.comparison_canary_verification import ComparisonCanaryVerification
        from ..models.promotion_serving_verification import PromotionServingVerification
        from ..models.promotion_serving_verifications_repairs import PromotionServingVerificationsRepairs

        d = dict(src_dict)
        staged_preview_check_id = d.pop("staged_preview_check_id", UNSET)

        staged_preview_comparison_url = d.pop("staged_preview_comparison_url", UNSET)

        _production = d.pop("production", UNSET)
        production: PromotionServingVerification | Unset
        if isinstance(_production, Unset):
            production = UNSET
        else:
            production = PromotionServingVerification.from_dict(_production)

        _predecessor = d.pop("predecessor", UNSET)
        predecessor: PromotionServingVerification | Unset
        if isinstance(_predecessor, Unset):
            predecessor = UNSET
        else:
            predecessor = PromotionServingVerification.from_dict(_predecessor)

        _comparison_canary = d.pop("comparison_canary", UNSET)
        comparison_canary: ComparisonCanaryVerification | Unset
        if isinstance(_comparison_canary, Unset):
            comparison_canary = UNSET
        else:
            comparison_canary = ComparisonCanaryVerification.from_dict(_comparison_canary)

        _repairs = d.pop("repairs", UNSET)
        repairs: PromotionServingVerificationsRepairs | Unset
        if isinstance(_repairs, Unset):
            repairs = UNSET
        else:
            repairs = PromotionServingVerificationsRepairs.from_dict(_repairs)

        _comparison_abort = d.pop("comparison_abort", UNSET)
        comparison_abort: ComparisonCanaryAbortReceipt | Unset
        if isinstance(_comparison_abort, Unset):
            comparison_abort = UNSET
        else:
            comparison_abort = ComparisonCanaryAbortReceipt.from_dict(_comparison_abort)

        _comparison_advances = d.pop("comparison_advances", UNSET)
        comparison_advances: list[ComparisonCanaryAdvanceReceipt] | Unset = UNSET
        if _comparison_advances is not UNSET:
            comparison_advances = []
            for comparison_advances_item_data in _comparison_advances:
                comparison_advances_item = ComparisonCanaryAdvanceReceipt.from_dict(comparison_advances_item_data)

                comparison_advances.append(comparison_advances_item)

        promotion_serving_verifications = cls(
            staged_preview_check_id=staged_preview_check_id,
            staged_preview_comparison_url=staged_preview_comparison_url,
            production=production,
            predecessor=predecessor,
            comparison_canary=comparison_canary,
            repairs=repairs,
            comparison_abort=comparison_abort,
            comparison_advances=comparison_advances,
        )

        promotion_serving_verifications.additional_properties = d
        return promotion_serving_verifications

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
