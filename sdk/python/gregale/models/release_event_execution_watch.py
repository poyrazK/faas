from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.release_event_execution_watch_on_breach import (
    ReleaseEventExecutionWatchOnBreach,
    check_release_event_execution_watch_on_breach,
)
from ..models.release_event_execution_watch_reason import (
    ReleaseEventExecutionWatchReason,
    check_release_event_execution_watch_reason,
)
from ..models.release_event_execution_watch_status import (
    ReleaseEventExecutionWatchStatus,
    check_release_event_execution_watch_status,
)
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.release_event_loss_rollback import ReleaseEventLossRollback
    from ..models.release_event_recovery_receipt import ReleaseEventRecoveryReceipt


T = TypeVar("T", bound="ReleaseEventExecutionWatch")


@_attrs_define
class ReleaseEventExecutionWatch:
    """Confirmed outcomes for original event deliveries after a production cutover."""

    deployment_id: UUID
    status: ReleaseEventExecutionWatchStatus
    reason: ReleaseEventExecutionWatchReason
    started_at: datetime.datetime
    deadline_at: datetime.datetime
    min_events: int
    max_failed_events: int
    confirmed_events: int
    """Distinct receipts with a confirmed success or handler failure on this deployment."""
    failed_events: int
    """Distinct receipts with at least one confirmed failed attempt on this deployment."""
    confirmed_terminal_events: int
    """Distinct receipts with a confirmed success, terminal failure or dead letter on this deployment."""
    terminal_failed_events: int
    """Distinct receipts with a confirmed terminal failure or dead letter on this deployment."""
    succeeded: int
    retried: int
    failed: int
    dead_lettered: int
    pending: int
    unknown: int
    truncated: bool
    examples: list[ReleaseEventRecoveryReceipt]
    predecessor_deployment_id: UUID | Unset = UNSET
    on_breach: ReleaseEventExecutionWatchOnBreach | Unset = UNSET
    """Optional action for breaches of the terminal failure budget."""
    max_terminal_failed_events: int | Unset = UNSET
    """Distinct receipts with terminal failures allowed before checked rollback."""
    rollback: ReleaseEventLossRollback | Unset = UNSET
    """Current outcome of the automatic checked rollback requested by an event watch."""
    observed_at: datetime.datetime | Unset = UNSET
    finished_at: datetime.datetime | Unset = UNSET
    alerted_at: datetime.datetime | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        deployment_id = str(self.deployment_id)

        status: str = self.status

        reason: str = self.reason

        started_at = self.started_at.isoformat()

        deadline_at = self.deadline_at.isoformat()

        min_events = self.min_events

        max_failed_events = self.max_failed_events

        confirmed_events = self.confirmed_events

        failed_events = self.failed_events

        confirmed_terminal_events = self.confirmed_terminal_events

        terminal_failed_events = self.terminal_failed_events

        succeeded = self.succeeded

        retried = self.retried

        failed = self.failed

        dead_lettered = self.dead_lettered

        pending = self.pending

        unknown = self.unknown

        truncated = self.truncated

        examples = []
        for examples_item_data in self.examples:
            examples_item = examples_item_data.to_dict()
            examples.append(examples_item)

        predecessor_deployment_id: str | Unset = UNSET
        if not isinstance(self.predecessor_deployment_id, Unset):
            predecessor_deployment_id = str(self.predecessor_deployment_id)

        on_breach: str | Unset = UNSET
        if not isinstance(self.on_breach, Unset):
            on_breach = self.on_breach

        max_terminal_failed_events = self.max_terminal_failed_events

        rollback: dict[str, Any] | Unset = UNSET
        if not isinstance(self.rollback, Unset):
            rollback = self.rollback.to_dict()

        observed_at: str | Unset = UNSET
        if not isinstance(self.observed_at, Unset):
            observed_at = self.observed_at.isoformat()

        finished_at: str | Unset = UNSET
        if not isinstance(self.finished_at, Unset):
            finished_at = self.finished_at.isoformat()

        alerted_at: str | Unset = UNSET
        if not isinstance(self.alerted_at, Unset):
            alerted_at = self.alerted_at.isoformat()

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
                "max_failed_events": max_failed_events,
                "confirmed_events": confirmed_events,
                "failed_events": failed_events,
                "confirmed_terminal_events": confirmed_terminal_events,
                "terminal_failed_events": terminal_failed_events,
                "succeeded": succeeded,
                "retried": retried,
                "failed": failed,
                "dead_lettered": dead_lettered,
                "pending": pending,
                "unknown": unknown,
                "truncated": truncated,
                "examples": examples,
            }
        )
        if predecessor_deployment_id is not UNSET:
            field_dict["predecessor_deployment_id"] = predecessor_deployment_id
        if on_breach is not UNSET:
            field_dict["on_breach"] = on_breach
        if max_terminal_failed_events is not UNSET:
            field_dict["max_terminal_failed_events"] = max_terminal_failed_events
        if rollback is not UNSET:
            field_dict["rollback"] = rollback
        if observed_at is not UNSET:
            field_dict["observed_at"] = observed_at
        if finished_at is not UNSET:
            field_dict["finished_at"] = finished_at
        if alerted_at is not UNSET:
            field_dict["alerted_at"] = alerted_at

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.release_event_loss_rollback import ReleaseEventLossRollback
        from ..models.release_event_recovery_receipt import ReleaseEventRecoveryReceipt

        d = dict(src_dict)
        deployment_id = UUID(d.pop("deployment_id"))

        status = check_release_event_execution_watch_status(d.pop("status"))

        reason = check_release_event_execution_watch_reason(d.pop("reason"))

        started_at = datetime.datetime.fromisoformat(d.pop("started_at"))

        deadline_at = datetime.datetime.fromisoformat(d.pop("deadline_at"))

        min_events = d.pop("min_events")

        max_failed_events = d.pop("max_failed_events")

        confirmed_events = d.pop("confirmed_events")

        failed_events = d.pop("failed_events")

        confirmed_terminal_events = d.pop("confirmed_terminal_events")

        terminal_failed_events = d.pop("terminal_failed_events")

        succeeded = d.pop("succeeded")

        retried = d.pop("retried")

        failed = d.pop("failed")

        dead_lettered = d.pop("dead_lettered")

        pending = d.pop("pending")

        unknown = d.pop("unknown")

        truncated = d.pop("truncated")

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

        _on_breach = d.pop("on_breach", UNSET)
        on_breach: ReleaseEventExecutionWatchOnBreach | Unset
        if isinstance(_on_breach, Unset):
            on_breach = UNSET
        else:
            on_breach = check_release_event_execution_watch_on_breach(_on_breach)

        max_terminal_failed_events = d.pop("max_terminal_failed_events", UNSET)

        _rollback = d.pop("rollback", UNSET)
        rollback: ReleaseEventLossRollback | Unset
        if isinstance(_rollback, Unset):
            rollback = UNSET
        else:
            rollback = ReleaseEventLossRollback.from_dict(_rollback)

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

        release_event_execution_watch = cls(
            deployment_id=deployment_id,
            status=status,
            reason=reason,
            started_at=started_at,
            deadline_at=deadline_at,
            min_events=min_events,
            max_failed_events=max_failed_events,
            confirmed_events=confirmed_events,
            failed_events=failed_events,
            confirmed_terminal_events=confirmed_terminal_events,
            terminal_failed_events=terminal_failed_events,
            succeeded=succeeded,
            retried=retried,
            failed=failed,
            dead_lettered=dead_lettered,
            pending=pending,
            unknown=unknown,
            truncated=truncated,
            examples=examples,
            predecessor_deployment_id=predecessor_deployment_id,
            on_breach=on_breach,
            max_terminal_failed_events=max_terminal_failed_events,
            rollback=rollback,
            observed_at=observed_at,
            finished_at=finished_at,
            alerted_at=alerted_at,
        )

        release_event_execution_watch.additional_properties = d
        return release_event_execution_watch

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
