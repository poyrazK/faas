from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.release_recovery_retention_evidence_follow_up_days import (
    ReleaseRecoveryRetentionEvidenceFollowUpDays,
    check_release_recovery_retention_evidence_follow_up_days,
)
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.insight_funnel_segment_filter import InsightFunnelSegmentFilter
    from ..models.insight_step_request import InsightStepRequest
    from ..models.release_recovery_retention_group import ReleaseRecoveryRetentionGroup


T = TypeVar("T", bound="ReleaseRecoveryRetentionEvidence")


@_attrs_define
class ReleaseRecoveryRetentionEvidence:
    """Release recovery retention evidence."""

    segment: InsightFunnelSegmentFilter
    """Selects the returned segment using the same property on the matched funnel entry event."""
    path: str
    """Drop-off path from the saved validation. An empty string means no following event."""
    return_: InsightStepRequest
    """A funnel or retention step: an event and property values its events must carry."""
    follow_up_days: ReleaseRecoveryRetentionEvidenceFollowUpDays
    as_of: datetime.datetime
    before: ReleaseRecoveryRetentionGroup
    """Release recovery retention group."""
    after: ReleaseRecoveryRetentionGroup
    """Release recovery retention group."""
    overlap: int
    """Affected accounts present in both groups."""
    before_crosses_fix: bool
    """At least one pre-fix follow-up window reaches the fix activation."""
    release_id: UUID | Unset = UNSET
    gap_pp: float | Unset = UNSET
    """After minus before in percentage points once both groups have complete follow-up and a rate."""
    full_pre_fix_baseline: bool | Unset = UNSET
    """Indicates that the baseline entry window allows every baseline account to complete follow-up before
    activation. Earlier snapshots may omit this field."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        segment = self.segment.to_dict()

        path = self.path

        return_ = self.return_.to_dict()

        follow_up_days: int = self.follow_up_days

        as_of = self.as_of.isoformat()

        before = self.before.to_dict()

        after = self.after.to_dict()

        overlap = self.overlap

        before_crosses_fix = self.before_crosses_fix

        release_id: str | Unset = UNSET
        if not isinstance(self.release_id, Unset):
            release_id = str(self.release_id)

        gap_pp = self.gap_pp

        full_pre_fix_baseline = self.full_pre_fix_baseline

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "segment": segment,
                "path": path,
                "return": return_,
                "follow_up_days": follow_up_days,
                "as_of": as_of,
                "before": before,
                "after": after,
                "overlap": overlap,
                "before_crosses_fix": before_crosses_fix,
            }
        )
        if release_id is not UNSET:
            field_dict["release_id"] = release_id
        if gap_pp is not UNSET:
            field_dict["gap_pp"] = gap_pp
        if full_pre_fix_baseline is not UNSET:
            field_dict["full_pre_fix_baseline"] = full_pre_fix_baseline

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.insight_funnel_segment_filter import InsightFunnelSegmentFilter
        from ..models.insight_step_request import InsightStepRequest
        from ..models.release_recovery_retention_group import ReleaseRecoveryRetentionGroup

        d = dict(src_dict)
        segment = InsightFunnelSegmentFilter.from_dict(d.pop("segment"))

        path = d.pop("path")

        return_ = InsightStepRequest.from_dict(d.pop("return"))

        follow_up_days = check_release_recovery_retention_evidence_follow_up_days(d.pop("follow_up_days"))

        as_of = datetime.datetime.fromisoformat(d.pop("as_of"))

        before = ReleaseRecoveryRetentionGroup.from_dict(d.pop("before"))

        after = ReleaseRecoveryRetentionGroup.from_dict(d.pop("after"))

        overlap = d.pop("overlap")

        before_crosses_fix = d.pop("before_crosses_fix")

        _release_id = d.pop("release_id", UNSET)
        release_id: UUID | Unset
        if isinstance(_release_id, Unset):
            release_id = UNSET
        else:
            release_id = UUID(_release_id)

        gap_pp = d.pop("gap_pp", UNSET)

        full_pre_fix_baseline = d.pop("full_pre_fix_baseline", UNSET)

        release_recovery_retention_evidence = cls(
            segment=segment,
            path=path,
            return_=return_,
            follow_up_days=follow_up_days,
            as_of=as_of,
            before=before,
            after=after,
            overlap=overlap,
            before_crosses_fix=before_crosses_fix,
            release_id=release_id,
            gap_pp=gap_pp,
            full_pre_fix_baseline=full_pre_fix_baseline,
        )

        release_recovery_retention_evidence.additional_properties = d
        return release_recovery_retention_evidence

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
