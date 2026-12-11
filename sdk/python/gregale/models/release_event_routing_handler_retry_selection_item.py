from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.release_event_routing_handler_retry_selection_item_capacity_wait_scope import (
    ReleaseEventRoutingHandlerRetrySelectionItemCapacityWaitScope,
    check_release_event_routing_handler_retry_selection_item_capacity_wait_scope,
)
from ..models.release_event_routing_handler_retry_selection_item_last_attempt_trigger import (
    ReleaseEventRoutingHandlerRetrySelectionItemLastAttemptTrigger,
    check_release_event_routing_handler_retry_selection_item_last_attempt_trigger,
)
from ..models.release_event_routing_handler_retry_selection_item_outcome import (
    ReleaseEventRoutingHandlerRetrySelectionItemOutcome,
    check_release_event_routing_handler_retry_selection_item_outcome,
)
from ..models.release_event_routing_handler_retry_selection_item_reason import (
    ReleaseEventRoutingHandlerRetrySelectionItemReason,
    check_release_event_routing_handler_retry_selection_item_reason,
)
from ..models.release_event_routing_handler_retry_selection_item_state import (
    ReleaseEventRoutingHandlerRetrySelectionItemState,
    check_release_event_routing_handler_retry_selection_item_state,
)
from ..models.release_event_routing_handler_retry_selection_item_wait_reason import (
    ReleaseEventRoutingHandlerRetrySelectionItemWaitReason,
    check_release_event_routing_handler_retry_selection_item_wait_reason,
)
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.event_recovery_execution import EventRecoveryExecution
    from ..models.release_event_routing_handler_retry_item_recovery import ReleaseEventRoutingHandlerRetryItemRecovery


T = TypeVar("T", bound="ReleaseEventRoutingHandlerRetrySelectionItem")


@_attrs_define
class ReleaseEventRoutingHandlerRetrySelectionItem:
    """The scheduling and execution status of a single selected handler replay."""

    position: int
    """One-based position in the original routing retry batch."""
    state: ReleaseEventRoutingHandlerRetrySelectionItemState
    reason: ReleaseEventRoutingHandlerRetrySelectionItemReason | Unset = UNSET
    wait_reason: ReleaseEventRoutingHandlerRetrySelectionItemWaitReason | Unset = UNSET
    """Last recorded reason while the item is waiting."""
    capacity_wait_scope: ReleaseEventRoutingHandlerRetrySelectionItemCapacityWaitScope | Unset = UNSET
    """Delivery limit that blocked the item at its latest capacity check. Present when a capacity scope was
    recorded."""
    capacity_wait_started_at: datetime.datetime | Unset = UNSET
    """Start of the current continuous capacity wait. It is preserved if the blocking scope changes during the
    wait."""
    next_attempt_at: datetime.datetime | Unset = UNSET
    """Earliest scheduled attempt for a pending or waiting item."""
    last_attempt_trigger: ReleaseEventRoutingHandlerRetrySelectionItemLastAttemptTrigger | Unset = UNSET
    """What made the item ready for its latest attempt. Present once an attempt is recorded."""
    last_attempt_at: datetime.datetime | Unset = UNSET
    """When the worker started the latest recorded attempt."""
    receipt_protection_until: datetime.datetime | Unset = UNSET
    """Active receipt hold deadline for this pending or waiting item. Present while the exact receipt is retained
    and protected."""
    outcome: ReleaseEventRoutingHandlerRetrySelectionItemOutcome | Unset = UNSET
    """Outcome used in the selection completion counts. Failed includes dead-lettered, expired, and superseded
    replays."""
    recovery: ReleaseEventRoutingHandlerRetryItemRecovery | Unset = UNSET
    """Recovery details for the original invocation and the exact retry generation."""
    replay_invocation_id: UUID | Unset = UNSET
    """Replay linked to the batch item when this selection processed it."""
    replay_execution: EventRecoveryExecution | Unset = UNSET
    """Read-only observation of the exact admitted replay, workflow resume, or release recovery backfill
    invocation. Invocation mode prefers saved confirmed terminal results, retained with the recovery job. Workflow
    mode prefers saved terminal results for the admitted resume, then live retained run and resume evidence. Missing
    evidence without a saved result is unknown. Native failed/dead runs both report failed. Pending and running
    workflow states report queued and running; awaiting_event also reports running. Without a saved result, later
    native resumes report superseded with no completion time. Saved native results survive workflow-history pruning
    for the recovery job retention period; the first confirmed terminal result wins across later resumes. Omitted
    for routing recovery and items not admitted."""
    cancelled_by_operator: bool | Unset = UNSET
    """True when the item was skipped because an operator cancelled the selection."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        position = self.position

        state: str = self.state

        reason: str | Unset = UNSET
        if not isinstance(self.reason, Unset):
            reason = self.reason

        wait_reason: str | Unset = UNSET
        if not isinstance(self.wait_reason, Unset):
            wait_reason = self.wait_reason

        capacity_wait_scope: str | Unset = UNSET
        if not isinstance(self.capacity_wait_scope, Unset):
            capacity_wait_scope = self.capacity_wait_scope

        capacity_wait_started_at: str | Unset = UNSET
        if not isinstance(self.capacity_wait_started_at, Unset):
            capacity_wait_started_at = self.capacity_wait_started_at.isoformat()

        next_attempt_at: str | Unset = UNSET
        if not isinstance(self.next_attempt_at, Unset):
            next_attempt_at = self.next_attempt_at.isoformat()

        last_attempt_trigger: str | Unset = UNSET
        if not isinstance(self.last_attempt_trigger, Unset):
            last_attempt_trigger = self.last_attempt_trigger

        last_attempt_at: str | Unset = UNSET
        if not isinstance(self.last_attempt_at, Unset):
            last_attempt_at = self.last_attempt_at.isoformat()

        receipt_protection_until: str | Unset = UNSET
        if not isinstance(self.receipt_protection_until, Unset):
            receipt_protection_until = self.receipt_protection_until.isoformat()

        outcome: str | Unset = UNSET
        if not isinstance(self.outcome, Unset):
            outcome = self.outcome

        recovery: dict[str, Any] | Unset = UNSET
        if not isinstance(self.recovery, Unset):
            recovery = self.recovery.to_dict()

        replay_invocation_id: str | Unset = UNSET
        if not isinstance(self.replay_invocation_id, Unset):
            replay_invocation_id = str(self.replay_invocation_id)

        replay_execution: dict[str, Any] | Unset = UNSET
        if not isinstance(self.replay_execution, Unset):
            replay_execution = self.replay_execution.to_dict()

        cancelled_by_operator = self.cancelled_by_operator

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "position": position,
                "state": state,
            }
        )
        if reason is not UNSET:
            field_dict["reason"] = reason
        if wait_reason is not UNSET:
            field_dict["wait_reason"] = wait_reason
        if capacity_wait_scope is not UNSET:
            field_dict["capacity_wait_scope"] = capacity_wait_scope
        if capacity_wait_started_at is not UNSET:
            field_dict["capacity_wait_started_at"] = capacity_wait_started_at
        if next_attempt_at is not UNSET:
            field_dict["next_attempt_at"] = next_attempt_at
        if last_attempt_trigger is not UNSET:
            field_dict["last_attempt_trigger"] = last_attempt_trigger
        if last_attempt_at is not UNSET:
            field_dict["last_attempt_at"] = last_attempt_at
        if receipt_protection_until is not UNSET:
            field_dict["receipt_protection_until"] = receipt_protection_until
        if outcome is not UNSET:
            field_dict["outcome"] = outcome
        if recovery is not UNSET:
            field_dict["recovery"] = recovery
        if replay_invocation_id is not UNSET:
            field_dict["replay_invocation_id"] = replay_invocation_id
        if replay_execution is not UNSET:
            field_dict["replay_execution"] = replay_execution
        if cancelled_by_operator is not UNSET:
            field_dict["cancelled_by_operator"] = cancelled_by_operator

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.event_recovery_execution import EventRecoveryExecution
        from ..models.release_event_routing_handler_retry_item_recovery import (
            ReleaseEventRoutingHandlerRetryItemRecovery,
        )

        d = dict(src_dict)
        position = d.pop("position")

        state = check_release_event_routing_handler_retry_selection_item_state(d.pop("state"))

        _reason = d.pop("reason", UNSET)
        reason: ReleaseEventRoutingHandlerRetrySelectionItemReason | Unset
        if isinstance(_reason, Unset):
            reason = UNSET
        else:
            reason = check_release_event_routing_handler_retry_selection_item_reason(_reason)

        _wait_reason = d.pop("wait_reason", UNSET)
        wait_reason: ReleaseEventRoutingHandlerRetrySelectionItemWaitReason | Unset
        if isinstance(_wait_reason, Unset):
            wait_reason = UNSET
        else:
            wait_reason = check_release_event_routing_handler_retry_selection_item_wait_reason(_wait_reason)

        _capacity_wait_scope = d.pop("capacity_wait_scope", UNSET)
        capacity_wait_scope: ReleaseEventRoutingHandlerRetrySelectionItemCapacityWaitScope | Unset
        if isinstance(_capacity_wait_scope, Unset):
            capacity_wait_scope = UNSET
        else:
            capacity_wait_scope = check_release_event_routing_handler_retry_selection_item_capacity_wait_scope(
                _capacity_wait_scope
            )

        _capacity_wait_started_at = d.pop("capacity_wait_started_at", UNSET)
        capacity_wait_started_at: datetime.datetime | Unset
        if isinstance(_capacity_wait_started_at, Unset):
            capacity_wait_started_at = UNSET
        else:
            capacity_wait_started_at = datetime.datetime.fromisoformat(_capacity_wait_started_at)

        _next_attempt_at = d.pop("next_attempt_at", UNSET)
        next_attempt_at: datetime.datetime | Unset
        if isinstance(_next_attempt_at, Unset):
            next_attempt_at = UNSET
        else:
            next_attempt_at = datetime.datetime.fromisoformat(_next_attempt_at)

        _last_attempt_trigger = d.pop("last_attempt_trigger", UNSET)
        last_attempt_trigger: ReleaseEventRoutingHandlerRetrySelectionItemLastAttemptTrigger | Unset
        if isinstance(_last_attempt_trigger, Unset):
            last_attempt_trigger = UNSET
        else:
            last_attempt_trigger = check_release_event_routing_handler_retry_selection_item_last_attempt_trigger(
                _last_attempt_trigger
            )

        _last_attempt_at = d.pop("last_attempt_at", UNSET)
        last_attempt_at: datetime.datetime | Unset
        if isinstance(_last_attempt_at, Unset):
            last_attempt_at = UNSET
        else:
            last_attempt_at = datetime.datetime.fromisoformat(_last_attempt_at)

        _receipt_protection_until = d.pop("receipt_protection_until", UNSET)
        receipt_protection_until: datetime.datetime | Unset
        if isinstance(_receipt_protection_until, Unset):
            receipt_protection_until = UNSET
        else:
            receipt_protection_until = datetime.datetime.fromisoformat(_receipt_protection_until)

        _outcome = d.pop("outcome", UNSET)
        outcome: ReleaseEventRoutingHandlerRetrySelectionItemOutcome | Unset
        if isinstance(_outcome, Unset):
            outcome = UNSET
        else:
            outcome = check_release_event_routing_handler_retry_selection_item_outcome(_outcome)

        _recovery = d.pop("recovery", UNSET)
        recovery: ReleaseEventRoutingHandlerRetryItemRecovery | Unset
        if isinstance(_recovery, Unset):
            recovery = UNSET
        else:
            recovery = ReleaseEventRoutingHandlerRetryItemRecovery.from_dict(_recovery)

        _replay_invocation_id = d.pop("replay_invocation_id", UNSET)
        replay_invocation_id: UUID | Unset
        if isinstance(_replay_invocation_id, Unset):
            replay_invocation_id = UNSET
        else:
            replay_invocation_id = UUID(_replay_invocation_id)

        _replay_execution = d.pop("replay_execution", UNSET)
        replay_execution: EventRecoveryExecution | Unset
        if isinstance(_replay_execution, Unset):
            replay_execution = UNSET
        else:
            replay_execution = EventRecoveryExecution.from_dict(_replay_execution)

        cancelled_by_operator = d.pop("cancelled_by_operator", UNSET)

        release_event_routing_handler_retry_selection_item = cls(
            position=position,
            state=state,
            reason=reason,
            wait_reason=wait_reason,
            capacity_wait_scope=capacity_wait_scope,
            capacity_wait_started_at=capacity_wait_started_at,
            next_attempt_at=next_attempt_at,
            last_attempt_trigger=last_attempt_trigger,
            last_attempt_at=last_attempt_at,
            receipt_protection_until=receipt_protection_until,
            outcome=outcome,
            recovery=recovery,
            replay_invocation_id=replay_invocation_id,
            replay_execution=replay_execution,
            cancelled_by_operator=cancelled_by_operator,
        )

        release_event_routing_handler_retry_selection_item.additional_properties = d
        return release_event_routing_handler_retry_selection_item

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
