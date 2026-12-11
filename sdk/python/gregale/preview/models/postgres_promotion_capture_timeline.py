from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.postgres_promotion_timeline_call import PostgresPromotionTimelineCall
    from ..models.postgres_promotion_timeline_snapshot import PostgresPromotionTimelineSnapshot


T = TypeVar("T", bound="PostgresPromotionCaptureTimeline")


@_attrs_define
class PostgresPromotionCaptureTimeline:
    """Saved timeline availability for an exact promotion."""

    snapshot: PostgresPromotionTimelineSnapshot
    """The saved observation timestamp and result used by release verification."""
    follow_up: PostgresPromotionTimelineCall | Unset = UNSET
    """A tool call for opening the exact PostgreSQL evidence for a promotion."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        snapshot = self.snapshot.to_dict()

        follow_up: dict[str, Any] | Unset = UNSET
        if not isinstance(self.follow_up, Unset):
            follow_up = self.follow_up.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "snapshot": snapshot,
            }
        )
        if follow_up is not UNSET:
            field_dict["follow_up"] = follow_up

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.postgres_promotion_timeline_call import PostgresPromotionTimelineCall
        from ..models.postgres_promotion_timeline_snapshot import PostgresPromotionTimelineSnapshot

        d = dict(src_dict)
        snapshot = PostgresPromotionTimelineSnapshot.from_dict(d.pop("snapshot"))

        _follow_up = d.pop("follow_up", UNSET)
        follow_up: PostgresPromotionTimelineCall | Unset
        if isinstance(_follow_up, Unset):
            follow_up = UNSET
        else:
            follow_up = PostgresPromotionTimelineCall.from_dict(_follow_up)

        postgres_promotion_capture_timeline = cls(
            snapshot=snapshot,
            follow_up=follow_up,
        )

        postgres_promotion_capture_timeline.additional_properties = d
        return postgres_promotion_capture_timeline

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
