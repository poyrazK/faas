from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define

from ..models.event_replay_backfill_job_response_consumer_kind import (
    EventReplayBackfillJobResponseConsumerKind,
    check_event_replay_backfill_job_response_consumer_kind,
)
from ..models.event_replay_backfill_job_response_duplicate_policy import (
    EventReplayBackfillJobResponseDuplicatePolicy,
    check_event_replay_backfill_job_response_duplicate_policy,
)
from ..models.event_replay_backfill_job_response_last_failure import (
    EventReplayBackfillJobResponseLastFailure,
    check_event_replay_backfill_job_response_last_failure,
)
from ..models.event_replay_backfill_job_response_state import (
    EventReplayBackfillJobResponseState,
    check_event_replay_backfill_job_response_state,
)
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.event_recovery_execution_summary import EventRecoveryExecutionSummary
    from ..models.event_replay_backfill_progress import EventReplayBackfillProgress


T = TypeVar("T", bound="EventReplayBackfillJobResponse")


@_attrs_define
class EventReplayBackfillJobResponse:
    """Progress and immutable selection details for one durable event backfill."""

    id: UUID
    app_slug: str
    consumer_kind: EventReplayBackfillJobResponseConsumerKind
    from_: datetime.datetime
    until: datetime.datetime
    cutoff_at: datetime.datetime
    """Fixed exclusive acceptance cutoff."""
    history_complete: bool
    """Always false; retained receipts are not an archive."""
    duplicate_policy: EventReplayBackfillJobResponseDuplicatePolicy
    state: EventReplayBackfillJobResponseState
    """cancelled: ended by a cancel request. expired: no progress for 24 hours. failed: processing failed ten times
    in a row; see last_failure."""
    scan_complete: bool
    """Whether the retained range has been fully examined."""
    progress: EventReplayBackfillProgress
    """Durable scan outcomes and current routing state for a backfill job."""
    created_at: datetime.datetime
    updated_at: datetime.datetime
    release_deployment_id: UUID | Unset = UNSET
    """Rolled-back deployment whose recovery approved this job."""
    execution: EventRecoveryExecutionSummary | Unset = UNSET
    """Observations of admitted execution- and workflow-mode recovery and release recovery backfill items. Both
    modes prefer the first saved terminal result, then live evidence of the exact admitted generation. Later native
    resumes report superseded only without an earlier saved terminal result. Missing evidence without a saved result
    is unknown. Native failed/dead runs count as failed. Counts sum to tracked_count and are separate from job
    admission state. Omitted for routing recovery. Saved results in both modes share recovery job retention."""
    workflow_name: str | Unset = UNSET
    """Workflow name for workflow jobs."""
    workflow_revision: str | Unset = UNSET
    """Fingerprint of the captured workflow recipient definition for workflow jobs."""
    subscription_id: UUID | Unset = UNSET
    """Ordinary subscription ID for application jobs."""
    subscription_revision: str | Unset = UNSET
    """Fingerprint of the subscription declaration snapshotted when an application job was created."""
    earliest_retained_at: datetime.datetime | Unset = UNSET
    """Account-wide earliest event surviving when the job was created; does not establish complete coverage."""
    last_failure: EventReplayBackfillJobResponseLastFailure | Unset = UNSET
    """Class of the most recent processing failure while the job backs off or after it failed."""
    completed_at: datetime.datetime | Unset = UNSET

    def to_dict(self) -> dict[str, Any]:
        id = str(self.id)

        app_slug = self.app_slug

        consumer_kind: str = self.consumer_kind

        from_ = self.from_.isoformat()

        until = self.until.isoformat()

        cutoff_at = self.cutoff_at.isoformat()

        history_complete = self.history_complete

        duplicate_policy: str = self.duplicate_policy

        state: str = self.state

        scan_complete = self.scan_complete

        progress = self.progress.to_dict()

        created_at = self.created_at.isoformat()

        updated_at = self.updated_at.isoformat()

        release_deployment_id: str | Unset = UNSET
        if not isinstance(self.release_deployment_id, Unset):
            release_deployment_id = str(self.release_deployment_id)

        execution: dict[str, Any] | Unset = UNSET
        if not isinstance(self.execution, Unset):
            execution = self.execution.to_dict()

        workflow_name = self.workflow_name

        workflow_revision = self.workflow_revision

        subscription_id: str | Unset = UNSET
        if not isinstance(self.subscription_id, Unset):
            subscription_id = str(self.subscription_id)

        subscription_revision = self.subscription_revision

        earliest_retained_at: str | Unset = UNSET
        if not isinstance(self.earliest_retained_at, Unset):
            earliest_retained_at = self.earliest_retained_at.isoformat()

        last_failure: str | Unset = UNSET
        if not isinstance(self.last_failure, Unset):
            last_failure = self.last_failure

        completed_at: str | Unset = UNSET
        if not isinstance(self.completed_at, Unset):
            completed_at = self.completed_at.isoformat()

        field_dict: dict[str, Any] = {}

        field_dict.update(
            {
                "id": id,
                "app_slug": app_slug,
                "consumer_kind": consumer_kind,
                "from": from_,
                "until": until,
                "cutoff_at": cutoff_at,
                "history_complete": history_complete,
                "duplicate_policy": duplicate_policy,
                "state": state,
                "scan_complete": scan_complete,
                "progress": progress,
                "created_at": created_at,
                "updated_at": updated_at,
            }
        )
        if release_deployment_id is not UNSET:
            field_dict["release_deployment_id"] = release_deployment_id
        if execution is not UNSET:
            field_dict["execution"] = execution
        if workflow_name is not UNSET:
            field_dict["workflow_name"] = workflow_name
        if workflow_revision is not UNSET:
            field_dict["workflow_revision"] = workflow_revision
        if subscription_id is not UNSET:
            field_dict["subscription_id"] = subscription_id
        if subscription_revision is not UNSET:
            field_dict["subscription_revision"] = subscription_revision
        if earliest_retained_at is not UNSET:
            field_dict["earliest_retained_at"] = earliest_retained_at
        if last_failure is not UNSET:
            field_dict["last_failure"] = last_failure
        if completed_at is not UNSET:
            field_dict["completed_at"] = completed_at

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.event_recovery_execution_summary import EventRecoveryExecutionSummary
        from ..models.event_replay_backfill_progress import EventReplayBackfillProgress

        d = dict(src_dict)
        id = UUID(d.pop("id"))

        app_slug = d.pop("app_slug")

        consumer_kind = check_event_replay_backfill_job_response_consumer_kind(d.pop("consumer_kind"))

        from_ = datetime.datetime.fromisoformat(d.pop("from"))

        until = datetime.datetime.fromisoformat(d.pop("until"))

        cutoff_at = datetime.datetime.fromisoformat(d.pop("cutoff_at"))

        history_complete = d.pop("history_complete")

        duplicate_policy = check_event_replay_backfill_job_response_duplicate_policy(d.pop("duplicate_policy"))

        state = check_event_replay_backfill_job_response_state(d.pop("state"))

        scan_complete = d.pop("scan_complete")

        progress = EventReplayBackfillProgress.from_dict(d.pop("progress"))

        created_at = datetime.datetime.fromisoformat(d.pop("created_at"))

        updated_at = datetime.datetime.fromisoformat(d.pop("updated_at"))

        _release_deployment_id = d.pop("release_deployment_id", UNSET)
        release_deployment_id: UUID | Unset
        if isinstance(_release_deployment_id, Unset):
            release_deployment_id = UNSET
        else:
            release_deployment_id = UUID(_release_deployment_id)

        _execution = d.pop("execution", UNSET)
        execution: EventRecoveryExecutionSummary | Unset
        if isinstance(_execution, Unset):
            execution = UNSET
        else:
            execution = EventRecoveryExecutionSummary.from_dict(_execution)

        workflow_name = d.pop("workflow_name", UNSET)

        workflow_revision = d.pop("workflow_revision", UNSET)

        _subscription_id = d.pop("subscription_id", UNSET)
        subscription_id: UUID | Unset
        if isinstance(_subscription_id, Unset):
            subscription_id = UNSET
        else:
            subscription_id = UUID(_subscription_id)

        subscription_revision = d.pop("subscription_revision", UNSET)

        _earliest_retained_at = d.pop("earliest_retained_at", UNSET)
        earliest_retained_at: datetime.datetime | Unset
        if isinstance(_earliest_retained_at, Unset):
            earliest_retained_at = UNSET
        else:
            earliest_retained_at = datetime.datetime.fromisoformat(_earliest_retained_at)

        _last_failure = d.pop("last_failure", UNSET)
        last_failure: EventReplayBackfillJobResponseLastFailure | Unset
        if isinstance(_last_failure, Unset):
            last_failure = UNSET
        else:
            last_failure = check_event_replay_backfill_job_response_last_failure(_last_failure)

        _completed_at = d.pop("completed_at", UNSET)
        completed_at: datetime.datetime | Unset
        if isinstance(_completed_at, Unset):
            completed_at = UNSET
        else:
            completed_at = datetime.datetime.fromisoformat(_completed_at)

        event_replay_backfill_job_response = cls(
            id=id,
            app_slug=app_slug,
            consumer_kind=consumer_kind,
            from_=from_,
            until=until,
            cutoff_at=cutoff_at,
            history_complete=history_complete,
            duplicate_policy=duplicate_policy,
            state=state,
            scan_complete=scan_complete,
            progress=progress,
            created_at=created_at,
            updated_at=updated_at,
            release_deployment_id=release_deployment_id,
            execution=execution,
            workflow_name=workflow_name,
            workflow_revision=workflow_revision,
            subscription_id=subscription_id,
            subscription_revision=subscription_revision,
            earliest_retained_at=earliest_retained_at,
            last_failure=last_failure,
            completed_at=completed_at,
        )

        return event_replay_backfill_job_response
