from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.postgres_promotion_capture_readiness import PostgresPromotionCaptureReadiness
    from ..models.postgres_promotion_query_alert_policy import PostgresPromotionQueryAlertPolicy


T = TypeVar("T", bound="PostgresPromotionQueryCapturePolicy")


@_attrs_define
class PostgresPromotionQueryCapturePolicy:
    """The selected binding for post-promotion query sampling and any saved alert settings."""

    environment_id: UUID
    binding_id: UUID | Unset = UNSET
    database_id: UUID | Unset = UNSET
    app_id: UUID | Unset = UNSET
    enabled_at: datetime.datetime | Unset = UNSET
    regression_alert: PostgresPromotionQueryAlertPolicy | Unset = UNSET
    """The retained receiver and regression thresholds for PostgreSQL promotion alerts."""
    readiness: PostgresPromotionCaptureReadiness | Unset = UNSET
    """Point-in-time readiness for capturing a comparison and using the configured regression webhook, if any."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        environment_id = str(self.environment_id)

        binding_id: str | Unset = UNSET
        if not isinstance(self.binding_id, Unset):
            binding_id = str(self.binding_id)

        database_id: str | Unset = UNSET
        if not isinstance(self.database_id, Unset):
            database_id = str(self.database_id)

        app_id: str | Unset = UNSET
        if not isinstance(self.app_id, Unset):
            app_id = str(self.app_id)

        enabled_at: str | Unset = UNSET
        if not isinstance(self.enabled_at, Unset):
            enabled_at = self.enabled_at.isoformat()

        regression_alert: dict[str, Any] | Unset = UNSET
        if not isinstance(self.regression_alert, Unset):
            regression_alert = self.regression_alert.to_dict()

        readiness: dict[str, Any] | Unset = UNSET
        if not isinstance(self.readiness, Unset):
            readiness = self.readiness.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "environment_id": environment_id,
            }
        )
        if binding_id is not UNSET:
            field_dict["binding_id"] = binding_id
        if database_id is not UNSET:
            field_dict["database_id"] = database_id
        if app_id is not UNSET:
            field_dict["app_id"] = app_id
        if enabled_at is not UNSET:
            field_dict["enabled_at"] = enabled_at
        if regression_alert is not UNSET:
            field_dict["regression_alert"] = regression_alert
        if readiness is not UNSET:
            field_dict["readiness"] = readiness

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.postgres_promotion_capture_readiness import PostgresPromotionCaptureReadiness
        from ..models.postgres_promotion_query_alert_policy import PostgresPromotionQueryAlertPolicy

        d = dict(src_dict)
        environment_id = UUID(d.pop("environment_id"))

        _binding_id = d.pop("binding_id", UNSET)
        binding_id: UUID | Unset
        if isinstance(_binding_id, Unset):
            binding_id = UNSET
        else:
            binding_id = UUID(_binding_id)

        _database_id = d.pop("database_id", UNSET)
        database_id: UUID | Unset
        if isinstance(_database_id, Unset):
            database_id = UNSET
        else:
            database_id = UUID(_database_id)

        _app_id = d.pop("app_id", UNSET)
        app_id: UUID | Unset
        if isinstance(_app_id, Unset):
            app_id = UNSET
        else:
            app_id = UUID(_app_id)

        _enabled_at = d.pop("enabled_at", UNSET)
        enabled_at: datetime.datetime | Unset
        if isinstance(_enabled_at, Unset):
            enabled_at = UNSET
        else:
            enabled_at = datetime.datetime.fromisoformat(_enabled_at)

        _regression_alert = d.pop("regression_alert", UNSET)
        regression_alert: PostgresPromotionQueryAlertPolicy | Unset
        if isinstance(_regression_alert, Unset):
            regression_alert = UNSET
        else:
            regression_alert = PostgresPromotionQueryAlertPolicy.from_dict(_regression_alert)

        _readiness = d.pop("readiness", UNSET)
        readiness: PostgresPromotionCaptureReadiness | Unset
        if isinstance(_readiness, Unset):
            readiness = UNSET
        else:
            readiness = PostgresPromotionCaptureReadiness.from_dict(_readiness)

        postgres_promotion_query_capture_policy = cls(
            environment_id=environment_id,
            binding_id=binding_id,
            database_id=database_id,
            app_id=app_id,
            enabled_at=enabled_at,
            regression_alert=regression_alert,
            readiness=readiness,
        )

        postgres_promotion_query_capture_policy.additional_properties = d
        return postgres_promotion_query_capture_policy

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
