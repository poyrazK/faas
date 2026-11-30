from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar, cast
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.scheduled_release_cache_candidate_start import (
    ScheduledReleaseCacheCandidateStart,
    check_scheduled_release_cache_candidate_start,
)
from ..models.scheduled_release_cache_cutover_delay_reason import (
    ScheduledReleaseCacheCutoverDelayReason,
    check_scheduled_release_cache_cutover_delay_reason,
)
from ..models.scheduled_release_cache_outcome import ScheduledReleaseCacheOutcome, check_scheduled_release_cache_outcome
from ..models.scheduled_release_state import ScheduledReleaseState, check_scheduled_release_state
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.canary_preset_spec import CanaryPresetSpec
    from ..models.scheduled_cache_preparation import ScheduledCachePreparation
    from ..models.scheduled_cache_staging import ScheduledCacheStaging


T = TypeVar("T", bound="ScheduledRelease")


@_attrs_define
class ScheduledRelease:
    """A release built ahead of time that starts its rollout at release_at."""

    id: UUID
    app: str
    deployment_id: UUID
    release_at: datetime.datetime
    state: ScheduledReleaseState
    notify_channels: list[str]
    scheduled_by: str
    created_at: datetime.datetime
    updated_at: datetime.datetime
    revision: int | Unset = UNSET
    canary: CanaryPresetSpec | Unset = UNSET
    """The canary ladder a customer asks for on a deploy (A + production-leveling
    Stream F). Preset is the catalog name (none/slow/balanced/aggressive/1-10-50-100/adaptive/
    custom). When Preset is 'custom', Stages is the
    customer-supplied ladder (each entry is percent +
    duration string in time.ParseDuration form, e.g.
    "1% at 30s, 10% at 2m, 100% at 0s").
    The wire-format change (StepDurations removed, Stages
    added) is additive on the consumer side because the
    prior StepDurations field was declared-but-dead — no
    pre-PR client ever sent it.
    """
    override_freeze: str | Unset = UNSET
    """The reason given for releasing into the freezes in overridden_freezes."""
    overridden_freezes: list[UUID] | Unset = UNSET
    outcome_code: str | Unset = UNSET
    """Why a schedule ended without starting, such as release_frozen or not_ready."""
    outcome_detail: str | Unset = UNSET
    started_at: datetime.datetime | Unset = UNSET
    cache_preparation: ScheduledCachePreparation | Unset = UNSET
    """Prepare a saved GET route group for a scheduled cutover to all traffic."""
    cache_outcome: ScheduledReleaseCacheOutcome | Unset = UNSET
    """Cache result once the schedule has been decided."""
    cache_detail: str | Unset = UNSET
    """Why preparation held the release or why it started with regular refresh."""
    cache_candidate_start: ScheduledReleaseCacheCandidateStart | Unset = UNSET
    """Progress or result of the optional scheduled candidate start."""
    cache_candidate_start_detail: str | Unset = UNSET
    """Why the candidate start could not be confirmed."""
    cache_staging: ScheduledCacheStaging | Unset = UNSET
    """Private cache preparation and serving gateway readiness for a pending release."""
    cache_used_prestage: bool | Unset = UNSET
    """The cutover used responses prepared before the scheduled time."""
    cache_cutover_delay_reason: ScheduledReleaseCacheCutoverDelayReason | Unset = UNSET
    """The first observed reason the cutover waited. Omitted if no cause was recorded."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        id = str(self.id)

        app = self.app

        deployment_id = str(self.deployment_id)

        release_at = self.release_at.isoformat()

        state: str = self.state

        notify_channels = self.notify_channels

        scheduled_by = self.scheduled_by

        created_at = self.created_at.isoformat()

        updated_at = self.updated_at.isoformat()

        revision = self.revision

        canary: dict[str, Any] | Unset = UNSET
        if not isinstance(self.canary, Unset):
            canary = self.canary.to_dict()

        override_freeze = self.override_freeze

        overridden_freezes: list[str] | Unset = UNSET
        if not isinstance(self.overridden_freezes, Unset):
            overridden_freezes = []
            for overridden_freezes_item_data in self.overridden_freezes:
                overridden_freezes_item = str(overridden_freezes_item_data)
                overridden_freezes.append(overridden_freezes_item)

        outcome_code = self.outcome_code

        outcome_detail = self.outcome_detail

        started_at: str | Unset = UNSET
        if not isinstance(self.started_at, Unset):
            started_at = self.started_at.isoformat()

        cache_preparation: dict[str, Any] | Unset = UNSET
        if not isinstance(self.cache_preparation, Unset):
            cache_preparation = self.cache_preparation.to_dict()

        cache_outcome: str | Unset = UNSET
        if not isinstance(self.cache_outcome, Unset):
            cache_outcome = self.cache_outcome

        cache_detail = self.cache_detail

        cache_candidate_start: str | Unset = UNSET
        if not isinstance(self.cache_candidate_start, Unset):
            cache_candidate_start = self.cache_candidate_start

        cache_candidate_start_detail = self.cache_candidate_start_detail

        cache_staging: dict[str, Any] | Unset = UNSET
        if not isinstance(self.cache_staging, Unset):
            cache_staging = self.cache_staging.to_dict()

        cache_used_prestage = self.cache_used_prestage

        cache_cutover_delay_reason: str | Unset = UNSET
        if not isinstance(self.cache_cutover_delay_reason, Unset):
            cache_cutover_delay_reason = self.cache_cutover_delay_reason

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "id": id,
                "app": app,
                "deployment_id": deployment_id,
                "release_at": release_at,
                "state": state,
                "notify_channels": notify_channels,
                "scheduled_by": scheduled_by,
                "created_at": created_at,
                "updated_at": updated_at,
            }
        )
        if revision is not UNSET:
            field_dict["revision"] = revision
        if canary is not UNSET:
            field_dict["canary"] = canary
        if override_freeze is not UNSET:
            field_dict["override_freeze"] = override_freeze
        if overridden_freezes is not UNSET:
            field_dict["overridden_freezes"] = overridden_freezes
        if outcome_code is not UNSET:
            field_dict["outcome_code"] = outcome_code
        if outcome_detail is not UNSET:
            field_dict["outcome_detail"] = outcome_detail
        if started_at is not UNSET:
            field_dict["started_at"] = started_at
        if cache_preparation is not UNSET:
            field_dict["cache_preparation"] = cache_preparation
        if cache_outcome is not UNSET:
            field_dict["cache_outcome"] = cache_outcome
        if cache_detail is not UNSET:
            field_dict["cache_detail"] = cache_detail
        if cache_candidate_start is not UNSET:
            field_dict["cache_candidate_start"] = cache_candidate_start
        if cache_candidate_start_detail is not UNSET:
            field_dict["cache_candidate_start_detail"] = cache_candidate_start_detail
        if cache_staging is not UNSET:
            field_dict["cache_staging"] = cache_staging
        if cache_used_prestage is not UNSET:
            field_dict["cache_used_prestage"] = cache_used_prestage
        if cache_cutover_delay_reason is not UNSET:
            field_dict["cache_cutover_delay_reason"] = cache_cutover_delay_reason

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.canary_preset_spec import CanaryPresetSpec
        from ..models.scheduled_cache_preparation import ScheduledCachePreparation
        from ..models.scheduled_cache_staging import ScheduledCacheStaging

        d = dict(src_dict)
        id = UUID(d.pop("id"))

        app = d.pop("app")

        deployment_id = UUID(d.pop("deployment_id"))

        release_at = datetime.datetime.fromisoformat(d.pop("release_at"))

        state = check_scheduled_release_state(d.pop("state"))

        notify_channels = cast(list[str], d.pop("notify_channels"))

        scheduled_by = d.pop("scheduled_by")

        created_at = datetime.datetime.fromisoformat(d.pop("created_at"))

        updated_at = datetime.datetime.fromisoformat(d.pop("updated_at"))

        revision = d.pop("revision", UNSET)

        _canary = d.pop("canary", UNSET)
        canary: CanaryPresetSpec | Unset
        if isinstance(_canary, Unset):
            canary = UNSET
        else:
            canary = CanaryPresetSpec.from_dict(_canary)

        override_freeze = d.pop("override_freeze", UNSET)

        _overridden_freezes = d.pop("overridden_freezes", UNSET)
        overridden_freezes: list[UUID] | Unset = UNSET
        if _overridden_freezes is not UNSET:
            overridden_freezes = []
            for overridden_freezes_item_data in _overridden_freezes:
                overridden_freezes_item = UUID(overridden_freezes_item_data)

                overridden_freezes.append(overridden_freezes_item)

        outcome_code = d.pop("outcome_code", UNSET)

        outcome_detail = d.pop("outcome_detail", UNSET)

        _started_at = d.pop("started_at", UNSET)
        started_at: datetime.datetime | Unset
        if isinstance(_started_at, Unset):
            started_at = UNSET
        else:
            started_at = datetime.datetime.fromisoformat(_started_at)

        _cache_preparation = d.pop("cache_preparation", UNSET)
        cache_preparation: ScheduledCachePreparation | Unset
        if isinstance(_cache_preparation, Unset):
            cache_preparation = UNSET
        else:
            cache_preparation = ScheduledCachePreparation.from_dict(_cache_preparation)

        _cache_outcome = d.pop("cache_outcome", UNSET)
        cache_outcome: ScheduledReleaseCacheOutcome | Unset
        if isinstance(_cache_outcome, Unset):
            cache_outcome = UNSET
        else:
            cache_outcome = check_scheduled_release_cache_outcome(_cache_outcome)

        cache_detail = d.pop("cache_detail", UNSET)

        _cache_candidate_start = d.pop("cache_candidate_start", UNSET)
        cache_candidate_start: ScheduledReleaseCacheCandidateStart | Unset
        if isinstance(_cache_candidate_start, Unset):
            cache_candidate_start = UNSET
        else:
            cache_candidate_start = check_scheduled_release_cache_candidate_start(_cache_candidate_start)

        cache_candidate_start_detail = d.pop("cache_candidate_start_detail", UNSET)

        _cache_staging = d.pop("cache_staging", UNSET)
        cache_staging: ScheduledCacheStaging | Unset
        if isinstance(_cache_staging, Unset):
            cache_staging = UNSET
        else:
            cache_staging = ScheduledCacheStaging.from_dict(_cache_staging)

        cache_used_prestage = d.pop("cache_used_prestage", UNSET)

        _cache_cutover_delay_reason = d.pop("cache_cutover_delay_reason", UNSET)
        cache_cutover_delay_reason: ScheduledReleaseCacheCutoverDelayReason | Unset
        if isinstance(_cache_cutover_delay_reason, Unset):
            cache_cutover_delay_reason = UNSET
        else:
            cache_cutover_delay_reason = check_scheduled_release_cache_cutover_delay_reason(_cache_cutover_delay_reason)

        scheduled_release = cls(
            id=id,
            app=app,
            deployment_id=deployment_id,
            release_at=release_at,
            state=state,
            notify_channels=notify_channels,
            scheduled_by=scheduled_by,
            created_at=created_at,
            updated_at=updated_at,
            revision=revision,
            canary=canary,
            override_freeze=override_freeze,
            overridden_freezes=overridden_freezes,
            outcome_code=outcome_code,
            outcome_detail=outcome_detail,
            started_at=started_at,
            cache_preparation=cache_preparation,
            cache_outcome=cache_outcome,
            cache_detail=cache_detail,
            cache_candidate_start=cache_candidate_start,
            cache_candidate_start_detail=cache_candidate_start_detail,
            cache_staging=cache_staging,
            cache_used_prestage=cache_used_prestage,
            cache_cutover_delay_reason=cache_cutover_delay_reason,
        )

        scheduled_release.additional_properties = d
        return scheduled_release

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
