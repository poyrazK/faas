from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.project_release_activation import ProjectReleaseActivation
    from ..models.release_recovery_validation_period import ReleaseRecoveryValidationPeriod
    from ..models.release_recovery_validation_retention_snapshots import ReleaseRecoveryValidationRetentionSnapshots
    from ..models.release_recovery_validation_segments import ReleaseRecoveryValidationSegments


T = TypeVar("T", bound="ReleaseRecoveryValidation")


@_attrs_define
class ReleaseRecoveryValidation:
    """Release recovery validation."""

    before: ReleaseRecoveryValidationPeriod
    """Release recovery validation period."""
    after: ReleaseRecoveryValidationPeriod
    """Release recovery validation period."""
    observation_until: datetime.datetime
    saved_at: datetime.datetime
    release_id: UUID | Unset = UNSET
    """Release selected as the fix when this comparison was saved. Older evidence may retain only the activation
    ID."""
    overlapping_release: ProjectReleaseActivation | Unset = UNSET
    """A committed switch of the project release graph."""
    segments: ReleaseRecoveryValidationSegments | Unset = UNSET
    """Release recovery validation segments."""
    retention_snapshots: ReleaseRecoveryValidationRetentionSnapshots | Unset = UNSET
    """Saved aggregate retention comparisons keyed by segment index and then follow-up days."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        before = self.before.to_dict()

        after = self.after.to_dict()

        observation_until = self.observation_until.isoformat()

        saved_at = self.saved_at.isoformat()

        release_id: str | Unset = UNSET
        if not isinstance(self.release_id, Unset):
            release_id = str(self.release_id)

        overlapping_release: dict[str, Any] | Unset = UNSET
        if not isinstance(self.overlapping_release, Unset):
            overlapping_release = self.overlapping_release.to_dict()

        segments: dict[str, Any] | Unset = UNSET
        if not isinstance(self.segments, Unset):
            segments = self.segments.to_dict()

        retention_snapshots: dict[str, Any] | Unset = UNSET
        if not isinstance(self.retention_snapshots, Unset):
            retention_snapshots = self.retention_snapshots.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "before": before,
                "after": after,
                "observation_until": observation_until,
                "saved_at": saved_at,
            }
        )
        if release_id is not UNSET:
            field_dict["release_id"] = release_id
        if overlapping_release is not UNSET:
            field_dict["overlapping_release"] = overlapping_release
        if segments is not UNSET:
            field_dict["segments"] = segments
        if retention_snapshots is not UNSET:
            field_dict["retention_snapshots"] = retention_snapshots

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.project_release_activation import ProjectReleaseActivation
        from ..models.release_recovery_validation_period import ReleaseRecoveryValidationPeriod
        from ..models.release_recovery_validation_retention_snapshots import ReleaseRecoveryValidationRetentionSnapshots
        from ..models.release_recovery_validation_segments import ReleaseRecoveryValidationSegments

        d = dict(src_dict)
        before = ReleaseRecoveryValidationPeriod.from_dict(d.pop("before"))

        after = ReleaseRecoveryValidationPeriod.from_dict(d.pop("after"))

        observation_until = datetime.datetime.fromisoformat(d.pop("observation_until"))

        saved_at = datetime.datetime.fromisoformat(d.pop("saved_at"))

        _release_id = d.pop("release_id", UNSET)
        release_id: UUID | Unset
        if isinstance(_release_id, Unset):
            release_id = UNSET
        else:
            release_id = UUID(_release_id)

        _overlapping_release = d.pop("overlapping_release", UNSET)
        overlapping_release: ProjectReleaseActivation | Unset
        if isinstance(_overlapping_release, Unset):
            overlapping_release = UNSET
        else:
            overlapping_release = ProjectReleaseActivation.from_dict(_overlapping_release)

        _segments = d.pop("segments", UNSET)
        segments: ReleaseRecoveryValidationSegments | Unset
        if isinstance(_segments, Unset):
            segments = UNSET
        else:
            segments = ReleaseRecoveryValidationSegments.from_dict(_segments)

        _retention_snapshots = d.pop("retention_snapshots", UNSET)
        retention_snapshots: ReleaseRecoveryValidationRetentionSnapshots | Unset
        if isinstance(_retention_snapshots, Unset):
            retention_snapshots = UNSET
        else:
            retention_snapshots = ReleaseRecoveryValidationRetentionSnapshots.from_dict(_retention_snapshots)

        release_recovery_validation = cls(
            before=before,
            after=after,
            observation_until=observation_until,
            saved_at=saved_at,
            release_id=release_id,
            overlapping_release=overlapping_release,
            segments=segments,
            retention_snapshots=retention_snapshots,
        )

        release_recovery_validation.additional_properties = d
        return release_recovery_validation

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
