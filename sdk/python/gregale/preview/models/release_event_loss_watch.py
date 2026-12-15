from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.release_event_loss_watch_on_breach import (
    ReleaseEventLossWatchOnBreach,
    check_release_event_loss_watch_on_breach,
)
from ..models.release_event_loss_watch_reason import ReleaseEventLossWatchReason, check_release_event_loss_watch_reason
from ..models.release_event_loss_watch_status import ReleaseEventLossWatchStatus, check_release_event_loss_watch_status
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.release_event_loss_rollback import ReleaseEventLossRollback
    from ..models.release_event_recovery_receipt import ReleaseEventRecoveryReceipt


T = TypeVar("T", bound="ReleaseEventLossWatch")


@_attrs_define
class ReleaseEventLossWatch:
    """Observed event routing losses after production cutover."""

    deployment_id: UUID
    status: ReleaseEventLossWatchStatus
    reason: ReleaseEventLossWatchReason
    started_at: datetime.datetime
    deadline_at: datetime.datetime
    min_events: int
    max_event_loss: int
    examined_count: int
    matched_count: int
    """Confirmed receipts that would have matched the predecessor."""
    lost_event_count: int
    unknown_count: int
    incomplete: bool
    """Evidence has missing or unverified receipts."""
    examples: list[ReleaseEventRecoveryReceipt]
    predecessor_deployment_id: UUID | Unset = UNSET
    observed_at: datetime.datetime | Unset = UNSET
    finished_at: datetime.datetime | Unset = UNSET
    alerted_at: datetime.datetime | Unset = UNSET
    recovery_url: str | Unset = UNSET
    """Recovery preview after the exact predecessor has been restored and is still active."""
    on_breach: ReleaseEventLossWatchOnBreach | Unset = UNSET
    """Optional automatic rollback action. Omission uses alerting."""
    rollback: ReleaseEventLossRollback | Unset = UNSET
    """Current outcome of the automatic checked rollback requested by an event watch."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        deployment_id = str(self.deployment_id)

        status: str = self.status

        reason: str = self.reason

        started_at = self.started_at.isoformat()

        deadline_at = self.deadline_at.isoformat()

        min_events = self.min_events

        max_event_loss = self.max_event_loss

        examined_count = self.examined_count

        matched_count = self.matched_count

        lost_event_count = self.lost_event_count

        unknown_count = self.unknown_count

        incomplete = self.incomplete

        examples = []
        for examples_item_data in self.examples:
            examples_item = examples_item_data.to_dict()
            examples.append(examples_item)

        predecessor_deployment_id: str | Unset = UNSET
        if not isinstance(self.predecessor_deployment_id, Unset):
            predecessor_deployment_id = str(self.predecessor_deployment_id)

        observed_at: str | Unset = UNSET
        if not isinstance(self.observed_at, Unset):
            observed_at = self.observed_at.isoformat()

        finished_at: str | Unset = UNSET
        if not isinstance(self.finished_at, Unset):
            finished_at = self.finished_at.isoformat()

        alerted_at: str | Unset = UNSET
        if not isinstance(self.alerted_at, Unset):
            alerted_at = self.alerted_at.isoformat()

        recovery_url = self.recovery_url

        on_breach: str | Unset = UNSET
        if not isinstance(self.on_breach, Unset):
            on_breach = self.on_breach

        rollback: dict[str, Any] | Unset = UNSET
        if not isinstance(self.rollback, Unset):
            rollback = self.rollback.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "deployment_id": deployment_id,
                "status": status,
                "reason": reason,
                "started_at": started_at,
                "deadline_at": deadline_at,
                "min_events": min_events,
                "max_event_loss": max_event_loss,
                "examined_count": examined_count,
                "matched_count": matched_count,
                "lost_event_count": lost_event_count,
                "unknown_count": unknown_count,
                "incomplete": incomplete,
                "examples": examples,
            }
        )
        if predecessor_deployment_id is not UNSET:
            field_dict["predecessor_deployment_id"] = predecessor_deployment_id
        if observed_at is not UNSET:
            field_dict["observed_at"] = observed_at
        if finished_at is not UNSET:
            field_dict["finished_at"] = finished_at
        if alerted_at is not UNSET:
            field_dict["alerted_at"] = alerted_at
        if recovery_url is not UNSET:
            field_dict["recovery_url"] = recovery_url
        if on_breach is not UNSET:
            field_dict["on_breach"] = on_breach
        if rollback is not UNSET:
            field_dict["rollback"] = rollback

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.release_event_loss_rollback import ReleaseEventLossRollback
        from ..models.release_event_recovery_receipt import ReleaseEventRecoveryReceipt

        d = dict(src_dict)
        deployment_id = UUID(d.pop("deployment_id"))

        status = check_release_event_loss_watch_status(d.pop("status"))

        reason = check_release_event_loss_watch_reason(d.pop("reason"))

        started_at = datetime.datetime.fromisoformat(d.pop("started_at"))

        deadline_at = datetime.datetime.fromisoformat(d.pop("deadline_at"))

        min_events = d.pop("min_events")

        max_event_loss = d.pop("max_event_loss")

        examined_count = d.pop("examined_count")

        matched_count = d.pop("matched_count")

        lost_event_count = d.pop("lost_event_count")

        unknown_count = d.pop("unknown_count")

        incomplete = d.pop("incomplete")

        examples = []
        _examples = d.pop("examples")
        for examples_item_data in _examples:
            examples_item = ReleaseEventRecoveryReceipt.from_dict(examples_item_data)

            examples.append(examples_item)

        _predecessor_deployment_id = d.pop("predecessor_deployment_id", UNSET)
        predecessor_deployment_id: UUID | Unset
        if isinstance(_predecessor_deployment_id, Unset):
            predecessor_deployment_id = UNSET
        else:
            predecessor_deployment_id = UUID(_predecessor_deployment_id)

        _observed_at = d.pop("observed_at", UNSET)
        observed_at: datetime.datetime | Unset
        if isinstance(_observed_at, Unset):
            observed_at = UNSET
        else:
            observed_at = datetime.datetime.fromisoformat(_observed_at)

        _finished_at = d.pop("finished_at", UNSET)
        finished_at: datetime.datetime | Unset
        if isinstance(_finished_at, Unset):
            finished_at = UNSET
        else:
            finished_at = datetime.datetime.fromisoformat(_finished_at)

        _alerted_at = d.pop("alerted_at", UNSET)
        alerted_at: datetime.datetime | Unset
        if isinstance(_alerted_at, Unset):
            alerted_at = UNSET
        else:
            alerted_at = datetime.datetime.fromisoformat(_alerted_at)

        recovery_url = d.pop("recovery_url", UNSET)

        _on_breach = d.pop("on_breach", UNSET)
        on_breach: ReleaseEventLossWatchOnBreach | Unset
        if isinstance(_on_breach, Unset):
            on_breach = UNSET
        else:
            on_breach = check_release_event_loss_watch_on_breach(_on_breach)

        _rollback = d.pop("rollback", UNSET)
        rollback: ReleaseEventLossRollback | Unset
        if isinstance(_rollback, Unset):
            rollback = UNSET
        else:
            rollback = ReleaseEventLossRollback.from_dict(_rollback)

        release_event_loss_watch = cls(
            deployment_id=deployment_id,
            status=status,
            reason=reason,
            started_at=started_at,
            deadline_at=deadline_at,
            min_events=min_events,
            max_event_loss=max_event_loss,
            examined_count=examined_count,
            matched_count=matched_count,
            lost_event_count=lost_event_count,
            unknown_count=unknown_count,
            incomplete=incomplete,
            examples=examples,
            predecessor_deployment_id=predecessor_deployment_id,
            observed_at=observed_at,
            finished_at=finished_at,
            alerted_at=alerted_at,
            recovery_url=recovery_url,
            on_breach=on_breach,
            rollback=rollback,
        )

        release_event_loss_watch.additional_properties = d
        return release_event_loss_watch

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
