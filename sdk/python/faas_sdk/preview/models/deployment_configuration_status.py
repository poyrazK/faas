from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.deployment_configuration_status_postgres_changes import (
    DeploymentConfigurationStatusPostgresChanges,
    check_deployment_configuration_status_postgres_changes,
)
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.deployment_cron_activation_status import DeploymentCronActivationStatus


T = TypeVar("T", bound="DeploymentConfigurationStatus")


@_attrs_define
class DeploymentConfigurationStatus:
    """Cron activation and pending self-managed Postgres Changes for this deployment. CLI-owned settings are additionally
    reflected in CLI receipts.

    """

    complete: bool
    """True when no deferred cron activation is recorded or the tracked intent was activated."""
    crons: DeploymentCronActivationStatus
    """The latest retained cron intent for this deployment. Activated records historical completion even after a
    later deployment changes schedules."""
    postgres_changes: DeploymentConfigurationStatusPostgresChanges | Unset = UNSET
    """Pending activation or local installation of a self-managed Postgres Changes feed for this deployment.
    Omitted when no setup remains pending."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        complete = self.complete

        crons = self.crons.to_dict()

        postgres_changes: str | Unset = UNSET
        if not isinstance(self.postgres_changes, Unset):
            postgres_changes = self.postgres_changes

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "complete": complete,
                "crons": crons,
            }
        )
        if postgres_changes is not UNSET:
            field_dict["postgres_changes"] = postgres_changes

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.deployment_cron_activation_status import DeploymentCronActivationStatus

        d = dict(src_dict)
        complete = d.pop("complete")

        crons = DeploymentCronActivationStatus.from_dict(d.pop("crons"))

        _postgres_changes = d.pop("postgres_changes", UNSET)
        postgres_changes: DeploymentConfigurationStatusPostgresChanges | Unset
        if isinstance(_postgres_changes, Unset):
            postgres_changes = UNSET
        else:
            postgres_changes = check_deployment_configuration_status_postgres_changes(_postgres_changes)

        deployment_configuration_status = cls(
            complete=complete,
            crons=crons,
            postgres_changes=postgres_changes,
        )

        deployment_configuration_status.additional_properties = d
        return deployment_configuration_status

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
