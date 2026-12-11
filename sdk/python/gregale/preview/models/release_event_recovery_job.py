from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.release_event_recovery_job_state import (
    ReleaseEventRecoveryJobState,
    check_release_event_recovery_job_state,
)
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.event_recovery_execution_summary import EventRecoveryExecutionSummary


T = TypeVar("T", bound="ReleaseEventRecoveryJob")


@_attrs_define
class ReleaseEventRecoveryJob:
    """Routing and execution progress for a job approved after a release rollback."""

    job_id: UUID
    subscription_id: UUID
    items_url: str
    state: ReleaseEventRecoveryJobState
    """Backfill routing state."""
    created_at: datetime.datetime
    selected_count: int
    routing_pending: int
    routing_failed: int
    routing_cancelled: int
    routing_skipped: int
    execution: EventRecoveryExecutionSummary
    """Observations of admitted execution- and workflow-mode recovery and release recovery backfill items. Both
    modes prefer the first saved terminal result, then live evidence of the exact admitted generation. Later native
    resumes report superseded only without an earlier saved terminal result. Missing evidence without a saved result
    is unknown. Native failed/dead runs count as failed. Counts sum to tracked_count and are separate from job
    admission state. Omitted for routing recovery. Saved results in both modes share recovery job retention."""
    routing_incident_id: UUID | Unset = UNSET
    """Incident whose confirmed misses this backfill recovers."""
    completed_at: datetime.datetime | Unset = UNSET
    """When backfill routing finished."""
    verified_at: datetime.datetime | Unset = UNSET
    """When success was recorded for the last selected handler. Present when every selected handler has saved
    success evidence."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        job_id = str(self.job_id)

        subscription_id = str(self.subscription_id)

        items_url = self.items_url

        state: str = self.state

        created_at = self.created_at.isoformat()

        selected_count = self.selected_count

        routing_pending = self.routing_pending

        routing_failed = self.routing_failed

        routing_cancelled = self.routing_cancelled

        routing_skipped = self.routing_skipped

        execution = self.execution.to_dict()

        routing_incident_id: str | Unset = UNSET
        if not isinstance(self.routing_incident_id, Unset):
            routing_incident_id = str(self.routing_incident_id)

        completed_at: str | Unset = UNSET
        if not isinstance(self.completed_at, Unset):
            completed_at = self.completed_at.isoformat()

        verified_at: str | Unset = UNSET
        if not isinstance(self.verified_at, Unset):
            verified_at = self.verified_at.isoformat()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "job_id": job_id,
                "subscription_id": subscription_id,
                "items_url": items_url,
                "state": state,
                "created_at": created_at,
                "selected_count": selected_count,
                "routing_pending": routing_pending,
                "routing_failed": routing_failed,
                "routing_cancelled": routing_cancelled,
                "routing_skipped": routing_skipped,
                "execution": execution,
            }
        )
        if routing_incident_id is not UNSET:
            field_dict["routing_incident_id"] = routing_incident_id
        if completed_at is not UNSET:
            field_dict["completed_at"] = completed_at
        if verified_at is not UNSET:
            field_dict["verified_at"] = verified_at

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.event_recovery_execution_summary import EventRecoveryExecutionSummary

        d = dict(src_dict)
        job_id = UUID(d.pop("job_id"))

        subscription_id = UUID(d.pop("subscription_id"))

        items_url = d.pop("items_url")

        state = check_release_event_recovery_job_state(d.pop("state"))

        created_at = datetime.datetime.fromisoformat(d.pop("created_at"))

        selected_count = d.pop("selected_count")

        routing_pending = d.pop("routing_pending")

        routing_failed = d.pop("routing_failed")

        routing_cancelled = d.pop("routing_cancelled")

        routing_skipped = d.pop("routing_skipped")

        execution = EventRecoveryExecutionSummary.from_dict(d.pop("execution"))

        _routing_incident_id = d.pop("routing_incident_id", UNSET)
        routing_incident_id: UUID | Unset
        if isinstance(_routing_incident_id, Unset):
            routing_incident_id = UNSET
        else:
            routing_incident_id = UUID(_routing_incident_id)

        _completed_at = d.pop("completed_at", UNSET)
        completed_at: datetime.datetime | Unset
        if isinstance(_completed_at, Unset):
            completed_at = UNSET
        else:
            completed_at = datetime.datetime.fromisoformat(_completed_at)

        _verified_at = d.pop("verified_at", UNSET)
        verified_at: datetime.datetime | Unset
        if isinstance(_verified_at, Unset):
            verified_at = UNSET
        else:
            verified_at = datetime.datetime.fromisoformat(_verified_at)

        release_event_recovery_job = cls(
            job_id=job_id,
            subscription_id=subscription_id,
            items_url=items_url,
            state=state,
            created_at=created_at,
            selected_count=selected_count,
            routing_pending=routing_pending,
            routing_failed=routing_failed,
            routing_cancelled=routing_cancelled,
            routing_skipped=routing_skipped,
            execution=execution,
            routing_incident_id=routing_incident_id,
            completed_at=completed_at,
            verified_at=verified_at,
        )

        release_event_recovery_job.additional_properties = d
        return release_event_recovery_job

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
