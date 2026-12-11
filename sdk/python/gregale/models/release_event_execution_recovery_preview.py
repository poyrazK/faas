from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.event_recovery_item import EventRecoveryItem
    from ..models.release_event_execution_recovery_preview_skipped import ReleaseEventExecutionRecoveryPreviewSkipped


T = TypeVar("T", bound="ReleaseEventExecutionRecoveryPreview")


@_attrs_define
class ReleaseEventExecutionRecoveryPreview:
    """Confirmed terminal handler failures eligible for replay after a release rollback."""

    deployment_id: UUID
    restored_deployment_id: UUID
    cutover_at: datetime.datetime
    rollback_at: datetime.datetime
    examined_count: int
    skipped: ReleaseEventExecutionRecoveryPreviewSkipped
    executions: list[EventRecoveryItem]
    next_cursor: str | Unset = UNSET
    selection: str | Unset = UNSET
    """Selection for the eligible deliveries on this page."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        deployment_id = str(self.deployment_id)

        restored_deployment_id = str(self.restored_deployment_id)

        cutover_at = self.cutover_at.isoformat()

        rollback_at = self.rollback_at.isoformat()

        examined_count = self.examined_count

        skipped = self.skipped.to_dict()

        executions = []
        for executions_item_data in self.executions:
            executions_item = executions_item_data.to_dict()
            executions.append(executions_item)

        next_cursor = self.next_cursor

        selection = self.selection

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "deployment_id": deployment_id,
                "restored_deployment_id": restored_deployment_id,
                "cutover_at": cutover_at,
                "rollback_at": rollback_at,
                "examined_count": examined_count,
                "skipped": skipped,
                "executions": executions,
            }
        )
        if next_cursor is not UNSET:
            field_dict["next_cursor"] = next_cursor
        if selection is not UNSET:
            field_dict["selection"] = selection

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.event_recovery_item import EventRecoveryItem
        from ..models.release_event_execution_recovery_preview_skipped import (
            ReleaseEventExecutionRecoveryPreviewSkipped,
        )

        d = dict(src_dict)
        deployment_id = UUID(d.pop("deployment_id"))

        restored_deployment_id = UUID(d.pop("restored_deployment_id"))

        cutover_at = datetime.datetime.fromisoformat(d.pop("cutover_at"))

        rollback_at = datetime.datetime.fromisoformat(d.pop("rollback_at"))

        examined_count = d.pop("examined_count")

        skipped = ReleaseEventExecutionRecoveryPreviewSkipped.from_dict(d.pop("skipped"))

        executions = []
        _executions = d.pop("executions")
        for executions_item_data in _executions:
            executions_item = EventRecoveryItem.from_dict(executions_item_data)

            executions.append(executions_item)

        next_cursor = d.pop("next_cursor", UNSET)

        selection = d.pop("selection", UNSET)

        release_event_execution_recovery_preview = cls(
            deployment_id=deployment_id,
            restored_deployment_id=restored_deployment_id,
            cutover_at=cutover_at,
            rollback_at=rollback_at,
            examined_count=examined_count,
            skipped=skipped,
            executions=executions,
            next_cursor=next_cursor,
            selection=selection,
        )

        release_event_execution_recovery_preview.additional_properties = d
        return release_event_execution_recovery_preview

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
