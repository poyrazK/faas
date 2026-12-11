from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.set_postgres_promotion_query_alert_request import SetPostgresPromotionQueryAlertRequest


T = TypeVar("T", bound="SetPostgresPromotionQueryCapturePolicyRequest")


@_attrs_define
class SetPostgresPromotionQueryCapturePolicyRequest:
    """Choose which bound database to sample after promotion and configure its alert."""

    binding_id: str
    """A ready binding UUID, or an empty string to disable future capture."""
    regression_alert: SetPostgresPromotionQueryAlertRequest | Unset = UNSET
    """Select a regression receiver and the thresholds that qualify a query alert."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        binding_id = self.binding_id

        regression_alert: dict[str, Any] | Unset = UNSET
        if not isinstance(self.regression_alert, Unset):
            regression_alert = self.regression_alert.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "binding_id": binding_id,
            }
        )
        if regression_alert is not UNSET:
            field_dict["regression_alert"] = regression_alert

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.set_postgres_promotion_query_alert_request import SetPostgresPromotionQueryAlertRequest

        d = dict(src_dict)
        binding_id = d.pop("binding_id")

        _regression_alert = d.pop("regression_alert", UNSET)
        regression_alert: SetPostgresPromotionQueryAlertRequest | Unset
        if isinstance(_regression_alert, Unset):
            regression_alert = UNSET
        else:
            regression_alert = SetPostgresPromotionQueryAlertRequest.from_dict(_regression_alert)

        set_postgres_promotion_query_capture_policy_request = cls(
            binding_id=binding_id,
            regression_alert=regression_alert,
        )

        set_postgres_promotion_query_capture_policy_request.additional_properties = d
        return set_postgres_promotion_query_capture_policy_request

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
