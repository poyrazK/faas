from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.managed_postgres_recovery_alert import ManagedPostgresRecoveryAlert
    from ..models.managed_postgres_recovery_alert_policy import ManagedPostgresRecoveryAlertPolicy


T = TypeVar("T", bound="ManagedPostgresRecoveryAlerts")


@_attrs_define
class ManagedPostgresRecoveryAlerts:
    """The database recovery alert policy and retained alert history."""

    database_id: UUID
    alerts: list[ManagedPostgresRecoveryAlert]
    policy: ManagedPostgresRecoveryAlertPolicy | Unset = UNSET
    """Evidence requirements, freshness, schedule-blocker and portable backup thresholds for recovery alerts."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        database_id = str(self.database_id)

        alerts = []
        for alerts_item_data in self.alerts:
            alerts_item = alerts_item_data.to_dict()
            alerts.append(alerts_item)

        policy: dict[str, Any] | Unset = UNSET
        if not isinstance(self.policy, Unset):
            policy = self.policy.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "database_id": database_id,
                "alerts": alerts,
            }
        )
        if policy is not UNSET:
            field_dict["policy"] = policy

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.managed_postgres_recovery_alert import ManagedPostgresRecoveryAlert
        from ..models.managed_postgres_recovery_alert_policy import ManagedPostgresRecoveryAlertPolicy

        d = dict(src_dict)
        database_id = UUID(d.pop("database_id"))

        alerts = []
        _alerts = d.pop("alerts")
        for alerts_item_data in _alerts:
            alerts_item = ManagedPostgresRecoveryAlert.from_dict(alerts_item_data)

            alerts.append(alerts_item)

        _policy = d.pop("policy", UNSET)
        policy: ManagedPostgresRecoveryAlertPolicy | Unset
        if isinstance(_policy, Unset):
            policy = UNSET
        else:
            policy = ManagedPostgresRecoveryAlertPolicy.from_dict(_policy)

        managed_postgres_recovery_alerts = cls(
            database_id=database_id,
            alerts=alerts,
            policy=policy,
        )

        managed_postgres_recovery_alerts.additional_properties = d
        return managed_postgres_recovery_alerts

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
