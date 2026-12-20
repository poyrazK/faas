from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.insight_funnel_segment_filter import InsightFunnelSegmentFilter


T = TypeVar("T", bound="InsightFixValidationCohortSource")


@_attrs_define
class InsightFixValidationCohortSource:
    """Saved fix comparison behind this cohort. The parent funnel range contains the post-fix entry window."""

    review_id: UUID
    recovery_id: UUID
    activation_id: UUID
    segment: InsightFunnelSegmentFilter
    """Selects the returned segment using the same property on the matched funnel entry event."""
    observation_until: datetime.datetime
    """Saved comparison cutoff after the conversion window."""
    release_id: UUID | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        review_id = str(self.review_id)

        recovery_id = str(self.recovery_id)

        activation_id = str(self.activation_id)

        segment = self.segment.to_dict()

        observation_until = self.observation_until.isoformat()

        release_id: str | Unset = UNSET
        if not isinstance(self.release_id, Unset):
            release_id = str(self.release_id)

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "review_id": review_id,
                "recovery_id": recovery_id,
                "activation_id": activation_id,
                "segment": segment,
                "observation_until": observation_until,
            }
        )
        if release_id is not UNSET:
            field_dict["release_id"] = release_id

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.insight_funnel_segment_filter import InsightFunnelSegmentFilter

        d = dict(src_dict)
        review_id = UUID(d.pop("review_id"))

        recovery_id = UUID(d.pop("recovery_id"))

        activation_id = UUID(d.pop("activation_id"))

        segment = InsightFunnelSegmentFilter.from_dict(d.pop("segment"))

        observation_until = datetime.datetime.fromisoformat(d.pop("observation_until"))

        _release_id = d.pop("release_id", UNSET)
        release_id: UUID | Unset
        if isinstance(_release_id, Unset):
            release_id = UNSET
        else:
            release_id = UUID(_release_id)

        insight_fix_validation_cohort_source = cls(
            review_id=review_id,
            recovery_id=recovery_id,
            activation_id=activation_id,
            segment=segment,
            observation_until=observation_until,
            release_id=release_id,
        )

        insight_fix_validation_cohort_source.additional_properties = d
        return insight_fix_validation_cohort_source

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
