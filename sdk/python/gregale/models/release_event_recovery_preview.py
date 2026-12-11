from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.release_event_recovery_preview_skipped import ReleaseEventRecoveryPreviewSkipped
    from ..models.release_event_recovery_receipt import ReleaseEventRecoveryReceipt
    from ..models.release_event_recovery_target import ReleaseEventRecoveryTarget


T = TypeVar("T", bound="ReleaseEventRecoveryPreview")


@_attrs_define
class ReleaseEventRecoveryPreview:
    """One page of confirmed misses during a release window that ended in rollback."""

    deployment_id: str
    restored_deployment_id: str
    cutover_at: datetime.datetime
    rollback_at: datetime.datetime
    retention_gap: bool
    """The recorded window may include receipts outside retained history."""
    targets: list[ReleaseEventRecoveryTarget]
    examined_count: int
    skipped: ReleaseEventRecoveryPreviewSkipped
    receipts: list[ReleaseEventRecoveryReceipt]
    earliest_retained_at: datetime.datetime | Unset = UNSET
    subscription_id: UUID | Unset = UNSET
    next_cursor: str | Unset = UNSET
    selection: str | Unset = UNSET
    """Opaque identifier for the confirmed receipts on this page."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        deployment_id = self.deployment_id

        restored_deployment_id = self.restored_deployment_id

        cutover_at = self.cutover_at.isoformat()

        rollback_at = self.rollback_at.isoformat()

        retention_gap = self.retention_gap

        targets = []
        for targets_item_data in self.targets:
            targets_item = targets_item_data.to_dict()
            targets.append(targets_item)

        examined_count = self.examined_count

        skipped = self.skipped.to_dict()

        receipts = []
        for receipts_item_data in self.receipts:
            receipts_item = receipts_item_data.to_dict()
            receipts.append(receipts_item)

        earliest_retained_at: str | Unset = UNSET
        if not isinstance(self.earliest_retained_at, Unset):
            earliest_retained_at = self.earliest_retained_at.isoformat()

        subscription_id: str | Unset = UNSET
        if not isinstance(self.subscription_id, Unset):
            subscription_id = str(self.subscription_id)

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
                "retention_gap": retention_gap,
                "targets": targets,
                "examined_count": examined_count,
                "skipped": skipped,
                "receipts": receipts,
            }
        )
        if earliest_retained_at is not UNSET:
            field_dict["earliest_retained_at"] = earliest_retained_at
        if subscription_id is not UNSET:
            field_dict["subscription_id"] = subscription_id
        if next_cursor is not UNSET:
            field_dict["next_cursor"] = next_cursor
        if selection is not UNSET:
            field_dict["selection"] = selection

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.release_event_recovery_preview_skipped import ReleaseEventRecoveryPreviewSkipped
        from ..models.release_event_recovery_receipt import ReleaseEventRecoveryReceipt
        from ..models.release_event_recovery_target import ReleaseEventRecoveryTarget

        d = dict(src_dict)
        deployment_id = d.pop("deployment_id")

        restored_deployment_id = d.pop("restored_deployment_id")

        cutover_at = datetime.datetime.fromisoformat(d.pop("cutover_at"))

        rollback_at = datetime.datetime.fromisoformat(d.pop("rollback_at"))

        retention_gap = d.pop("retention_gap")

        targets = []
        _targets = d.pop("targets")
        for targets_item_data in _targets:
            targets_item = ReleaseEventRecoveryTarget.from_dict(targets_item_data)

            targets.append(targets_item)

        examined_count = d.pop("examined_count")

        skipped = ReleaseEventRecoveryPreviewSkipped.from_dict(d.pop("skipped"))

        receipts = []
        _receipts = d.pop("receipts")
        for receipts_item_data in _receipts:
            receipts_item = ReleaseEventRecoveryReceipt.from_dict(receipts_item_data)

            receipts.append(receipts_item)

        _earliest_retained_at = d.pop("earliest_retained_at", UNSET)
        earliest_retained_at: datetime.datetime | Unset
        if isinstance(_earliest_retained_at, Unset):
            earliest_retained_at = UNSET
        else:
            earliest_retained_at = datetime.datetime.fromisoformat(_earliest_retained_at)

        _subscription_id = d.pop("subscription_id", UNSET)
        subscription_id: UUID | Unset
        if isinstance(_subscription_id, Unset):
            subscription_id = UNSET
        else:
            subscription_id = UUID(_subscription_id)

        next_cursor = d.pop("next_cursor", UNSET)

        selection = d.pop("selection", UNSET)

        release_event_recovery_preview = cls(
            deployment_id=deployment_id,
            restored_deployment_id=restored_deployment_id,
            cutover_at=cutover_at,
            rollback_at=rollback_at,
            retention_gap=retention_gap,
            targets=targets,
            examined_count=examined_count,
            skipped=skipped,
            receipts=receipts,
            earliest_retained_at=earliest_retained_at,
            subscription_id=subscription_id,
            next_cursor=next_cursor,
            selection=selection,
        )

        release_event_recovery_preview.additional_properties = d
        return release_event_recovery_preview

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
