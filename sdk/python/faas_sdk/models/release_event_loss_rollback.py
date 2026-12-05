from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.release_event_loss_rollback_status import (
    ReleaseEventLossRollbackStatus,
    check_release_event_loss_rollback_status,
)
from ..models.release_event_loss_rollback_trigger import (
    ReleaseEventLossRollbackTrigger,
    check_release_event_loss_rollback_trigger,
)
from ..types import UNSET, Unset

T = TypeVar("T", bound="ReleaseEventLossRollback")


@_attrs_define
class ReleaseEventLossRollback:
    """Current outcome of the automatic checked rollback requested by an event watch."""

    status: ReleaseEventLossRollbackStatus
    trigger: ReleaseEventLossRollbackTrigger | Unset = UNSET
    """Event watch that requested the shared operation."""
    target_deployment_id: UUID | Unset = UNSET
    operation_id: UUID | Unset = UNSET
    code: str | Unset = UNSET
    """Stable reason for a blocked or failed action."""
    requested_at: datetime.datetime | Unset = UNSET
    resolved_at: datetime.datetime | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        status: str = self.status

        trigger: str | Unset = UNSET
        if not isinstance(self.trigger, Unset):
            trigger = self.trigger

        target_deployment_id: str | Unset = UNSET
        if not isinstance(self.target_deployment_id, Unset):
            target_deployment_id = str(self.target_deployment_id)

        operation_id: str | Unset = UNSET
        if not isinstance(self.operation_id, Unset):
            operation_id = str(self.operation_id)

        code = self.code

        requested_at: str | Unset = UNSET
        if not isinstance(self.requested_at, Unset):
            requested_at = self.requested_at.isoformat()

        resolved_at: str | Unset = UNSET
        if not isinstance(self.resolved_at, Unset):
            resolved_at = self.resolved_at.isoformat()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "status": status,
            }
        )
        if trigger is not UNSET:
            field_dict["trigger"] = trigger
        if target_deployment_id is not UNSET:
            field_dict["target_deployment_id"] = target_deployment_id
        if operation_id is not UNSET:
            field_dict["operation_id"] = operation_id
        if code is not UNSET:
            field_dict["code"] = code
        if requested_at is not UNSET:
            field_dict["requested_at"] = requested_at
        if resolved_at is not UNSET:
            field_dict["resolved_at"] = resolved_at

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        status = check_release_event_loss_rollback_status(d.pop("status"))

        _trigger = d.pop("trigger", UNSET)
        trigger: ReleaseEventLossRollbackTrigger | Unset
        if isinstance(_trigger, Unset):
            trigger = UNSET
        else:
            trigger = check_release_event_loss_rollback_trigger(_trigger)

        _target_deployment_id = d.pop("target_deployment_id", UNSET)
        target_deployment_id: UUID | Unset
        if isinstance(_target_deployment_id, Unset):
            target_deployment_id = UNSET
        else:
            target_deployment_id = UUID(_target_deployment_id)

        _operation_id = d.pop("operation_id", UNSET)
        operation_id: UUID | Unset
        if isinstance(_operation_id, Unset):
            operation_id = UNSET
        else:
            operation_id = UUID(_operation_id)

        code = d.pop("code", UNSET)

        _requested_at = d.pop("requested_at", UNSET)
        requested_at: datetime.datetime | Unset
        if isinstance(_requested_at, Unset):
            requested_at = UNSET
        else:
            requested_at = datetime.datetime.fromisoformat(_requested_at)

        _resolved_at = d.pop("resolved_at", UNSET)
        resolved_at: datetime.datetime | Unset
        if isinstance(_resolved_at, Unset):
            resolved_at = UNSET
        else:
            resolved_at = datetime.datetime.fromisoformat(_resolved_at)

        release_event_loss_rollback = cls(
            status=status,
            trigger=trigger,
            target_deployment_id=target_deployment_id,
            operation_id=operation_id,
            code=code,
            requested_at=requested_at,
            resolved_at=resolved_at,
        )

        release_event_loss_rollback.additional_properties = d
        return release_event_loss_rollback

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
