from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.promotion_serving_verification_status import (
    PromotionServingVerificationStatus,
    check_promotion_serving_verification_status,
)
from ..types import UNSET, Unset

T = TypeVar("T", bound="PromotionServingVerification")


@_attrs_define
class PromotionServingVerification:
    """The observed production response and its serving deployment after promotion."""

    status: PromotionServingVerificationStatus
    expected_deployment_id: str
    checked_at: datetime.datetime
    observed_deployment_id: str | Unset = UNSET
    url: str | Unset = UNSET
    http_status: int | Unset = UNSET
    request_id: str | Unset = UNSET
    """Gateway request ID of the attributed production response when captured."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        status: str = self.status

        expected_deployment_id = self.expected_deployment_id

        checked_at = self.checked_at.isoformat()

        observed_deployment_id = self.observed_deployment_id

        url = self.url

        http_status = self.http_status

        request_id = self.request_id

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "status": status,
                "expected_deployment_id": expected_deployment_id,
                "checked_at": checked_at,
            }
        )
        if observed_deployment_id is not UNSET:
            field_dict["observed_deployment_id"] = observed_deployment_id
        if url is not UNSET:
            field_dict["url"] = url
        if http_status is not UNSET:
            field_dict["http_status"] = http_status
        if request_id is not UNSET:
            field_dict["request_id"] = request_id

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        status = check_promotion_serving_verification_status(d.pop("status"))

        expected_deployment_id = d.pop("expected_deployment_id")

        checked_at = datetime.datetime.fromisoformat(d.pop("checked_at"))

        observed_deployment_id = d.pop("observed_deployment_id", UNSET)

        url = d.pop("url", UNSET)

        http_status = d.pop("http_status", UNSET)

        request_id = d.pop("request_id", UNSET)

        promotion_serving_verification = cls(
            status=status,
            expected_deployment_id=expected_deployment_id,
            checked_at=checked_at,
            observed_deployment_id=observed_deployment_id,
            url=url,
            http_status=http_status,
            request_id=request_id,
        )

        promotion_serving_verification.additional_properties = d
        return promotion_serving_verification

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
