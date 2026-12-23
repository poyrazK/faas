from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.postgres_restore_switch_probe import PostgresRestoreSwitchProbe


T = TypeVar("T", bound="PostgresRestoreSwitchVerification")


@_attrs_define
class PostgresRestoreSwitchVerification:
    """The restore switch phase and independent live application verification."""

    switch_id: UUID
    switch_phase: str
    app: str
    app_id: UUID
    scope: str
    deployment_id: UUID
    verification: PostgresRestoreSwitchProbe
    """Result of verifying the restored binding and rehearsed HTTP response."""
    target_database_id: UUID | Unset = UNSET
    rehearsal_run_id: UUID | Unset = UNSET
    attempt_id: UUID | Unset = UNSET
    """Stable ID of the recorded verification attempt."""
    attempted_at: datetime.datetime | Unset = UNSET
    """Time the verification attempt started."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        switch_id = str(self.switch_id)

        switch_phase = self.switch_phase

        app = self.app

        app_id = str(self.app_id)

        scope = self.scope

        deployment_id = str(self.deployment_id)

        verification = self.verification.to_dict()

        target_database_id: str | Unset = UNSET
        if not isinstance(self.target_database_id, Unset):
            target_database_id = str(self.target_database_id)

        rehearsal_run_id: str | Unset = UNSET
        if not isinstance(self.rehearsal_run_id, Unset):
            rehearsal_run_id = str(self.rehearsal_run_id)

        attempt_id: str | Unset = UNSET
        if not isinstance(self.attempt_id, Unset):
            attempt_id = str(self.attempt_id)

        attempted_at: str | Unset = UNSET
        if not isinstance(self.attempted_at, Unset):
            attempted_at = self.attempted_at.isoformat()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "switch_id": switch_id,
                "switch_phase": switch_phase,
                "app": app,
                "app_id": app_id,
                "scope": scope,
                "deployment_id": deployment_id,
                "verification": verification,
            }
        )
        if target_database_id is not UNSET:
            field_dict["target_database_id"] = target_database_id
        if rehearsal_run_id is not UNSET:
            field_dict["rehearsal_run_id"] = rehearsal_run_id
        if attempt_id is not UNSET:
            field_dict["attempt_id"] = attempt_id
        if attempted_at is not UNSET:
            field_dict["attempted_at"] = attempted_at

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.postgres_restore_switch_probe import PostgresRestoreSwitchProbe

        d = dict(src_dict)
        switch_id = UUID(d.pop("switch_id"))

        switch_phase = d.pop("switch_phase")

        app = d.pop("app")

        app_id = UUID(d.pop("app_id"))

        scope = d.pop("scope")

        deployment_id = UUID(d.pop("deployment_id"))

        verification = PostgresRestoreSwitchProbe.from_dict(d.pop("verification"))

        _target_database_id = d.pop("target_database_id", UNSET)
        target_database_id: UUID | Unset
        if isinstance(_target_database_id, Unset):
            target_database_id = UNSET
        else:
            target_database_id = UUID(_target_database_id)

        _rehearsal_run_id = d.pop("rehearsal_run_id", UNSET)
        rehearsal_run_id: UUID | Unset
        if isinstance(_rehearsal_run_id, Unset):
            rehearsal_run_id = UNSET
        else:
            rehearsal_run_id = UUID(_rehearsal_run_id)

        _attempt_id = d.pop("attempt_id", UNSET)
        attempt_id: UUID | Unset
        if isinstance(_attempt_id, Unset):
            attempt_id = UNSET
        else:
            attempt_id = UUID(_attempt_id)

        _attempted_at = d.pop("attempted_at", UNSET)
        attempted_at: datetime.datetime | Unset
        if isinstance(_attempted_at, Unset):
            attempted_at = UNSET
        else:
            attempted_at = datetime.datetime.fromisoformat(_attempted_at)

        postgres_restore_switch_verification = cls(
            switch_id=switch_id,
            switch_phase=switch_phase,
            app=app,
            app_id=app_id,
            scope=scope,
            deployment_id=deployment_id,
            verification=verification,
            target_database_id=target_database_id,
            rehearsal_run_id=rehearsal_run_id,
            attempt_id=attempt_id,
            attempted_at=attempted_at,
        )

        postgres_restore_switch_verification.additional_properties = d
        return postgres_restore_switch_verification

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
