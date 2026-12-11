from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

T = TypeVar("T", bound="PreparedCachePromotionRequest")


@_attrs_define
class PreparedCachePromotionRequest:
    """The saved cache plan and readiness attempt to use when promoting a production candidate."""

    cache_plan_version: datetime.datetime
    """Version of the saved cache plan chosen for promotion."""
    cache_attempt_id: UUID | Unset = UNSET
    """Caller-generated attempt ID for reading gateway readiness while promotion is in progress."""
    expected_serving_deployment_id: UUID | Unset = UNSET
    max_verification_age: str | Unset = UNSET
    allow_unsupported: bool | Unset = UNSET
    require_application_ack: bool | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        cache_plan_version = self.cache_plan_version.isoformat()

        cache_attempt_id: str | Unset = UNSET
        if not isinstance(self.cache_attempt_id, Unset):
            cache_attempt_id = str(self.cache_attempt_id)

        expected_serving_deployment_id: str | Unset = UNSET
        if not isinstance(self.expected_serving_deployment_id, Unset):
            expected_serving_deployment_id = str(self.expected_serving_deployment_id)

        max_verification_age = self.max_verification_age

        allow_unsupported = self.allow_unsupported

        require_application_ack = self.require_application_ack

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "cache_plan_version": cache_plan_version,
            }
        )
        if cache_attempt_id is not UNSET:
            field_dict["cache_attempt_id"] = cache_attempt_id
        if expected_serving_deployment_id is not UNSET:
            field_dict["expected_serving_deployment_id"] = expected_serving_deployment_id
        if max_verification_age is not UNSET:
            field_dict["max_verification_age"] = max_verification_age
        if allow_unsupported is not UNSET:
            field_dict["allow_unsupported"] = allow_unsupported
        if require_application_ack is not UNSET:
            field_dict["require_application_ack"] = require_application_ack

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        cache_plan_version = datetime.datetime.fromisoformat(d.pop("cache_plan_version"))

        _cache_attempt_id = d.pop("cache_attempt_id", UNSET)
        cache_attempt_id: UUID | Unset
        if isinstance(_cache_attempt_id, Unset):
            cache_attempt_id = UNSET
        else:
            cache_attempt_id = UUID(_cache_attempt_id)

        _expected_serving_deployment_id = d.pop("expected_serving_deployment_id", UNSET)
        expected_serving_deployment_id: UUID | Unset
        if isinstance(_expected_serving_deployment_id, Unset):
            expected_serving_deployment_id = UNSET
        else:
            expected_serving_deployment_id = UUID(_expected_serving_deployment_id)

        max_verification_age = d.pop("max_verification_age", UNSET)

        allow_unsupported = d.pop("allow_unsupported", UNSET)

        require_application_ack = d.pop("require_application_ack", UNSET)

        prepared_cache_promotion_request = cls(
            cache_plan_version=cache_plan_version,
            cache_attempt_id=cache_attempt_id,
            expected_serving_deployment_id=expected_serving_deployment_id,
            max_verification_age=max_verification_age,
            allow_unsupported=allow_unsupported,
            require_application_ack=require_application_ack,
        )

        prepared_cache_promotion_request.additional_properties = d
        return prepared_cache_promotion_request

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
