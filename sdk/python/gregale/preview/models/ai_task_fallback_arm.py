from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

if TYPE_CHECKING:
    from ..models.ai_task_fallback_group import AITaskFallbackGroup


T = TypeVar("T", bound="AITaskFallbackArm")


@_attrs_define
class AITaskFallbackArm:
    """A later position establishes observed fallback use, including a cached response. Without that evidence a task with
    incomplete settlement is unverified.

    """

    primary_only: AITaskFallbackGroup
    """Exclusive task bucket. Passes require a completed task and positive app verdict. Recorded spend includes all
    positions and failed work."""
    with_fallback: AITaskFallbackGroup
    """Exclusive task bucket. Passes require a completed task and positive app verdict. Recorded spend includes all
    positions and failed work."""
    unverified: AITaskFallbackGroup
    """Exclusive task bucket. Passes require a completed task and positive app verdict. Recorded spend includes all
    positions and failed work."""
    incomplete_settlements: int
    """Tasks with missing charges or incomplete settlement."""
    logical_calls: int
    fallback_calls: int
    backup_millicents: int
    """Recorded charges on positions after the primary only."""
    primary_retries: int
    backup_retries: int
    primary_cache_hits: int
    backup_cache_hits: int
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        primary_only = self.primary_only.to_dict()

        with_fallback = self.with_fallback.to_dict()

        unverified = self.unverified.to_dict()

        incomplete_settlements = self.incomplete_settlements

        logical_calls = self.logical_calls

        fallback_calls = self.fallback_calls

        backup_millicents = self.backup_millicents

        primary_retries = self.primary_retries

        backup_retries = self.backup_retries

        primary_cache_hits = self.primary_cache_hits

        backup_cache_hits = self.backup_cache_hits

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "primary_only": primary_only,
                "with_fallback": with_fallback,
                "unverified": unverified,
                "incomplete_settlements": incomplete_settlements,
                "logical_calls": logical_calls,
                "fallback_calls": fallback_calls,
                "backup_millicents": backup_millicents,
                "primary_retries": primary_retries,
                "backup_retries": backup_retries,
                "primary_cache_hits": primary_cache_hits,
                "backup_cache_hits": backup_cache_hits,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.ai_task_fallback_group import AITaskFallbackGroup

        d = dict(src_dict)
        primary_only = AITaskFallbackGroup.from_dict(d.pop("primary_only"))

        with_fallback = AITaskFallbackGroup.from_dict(d.pop("with_fallback"))

        unverified = AITaskFallbackGroup.from_dict(d.pop("unverified"))

        incomplete_settlements = d.pop("incomplete_settlements")

        logical_calls = d.pop("logical_calls")

        fallback_calls = d.pop("fallback_calls")

        backup_millicents = d.pop("backup_millicents")

        primary_retries = d.pop("primary_retries")

        backup_retries = d.pop("backup_retries")

        primary_cache_hits = d.pop("primary_cache_hits")

        backup_cache_hits = d.pop("backup_cache_hits")

        ai_task_fallback_arm = cls(
            primary_only=primary_only,
            with_fallback=with_fallback,
            unverified=unverified,
            incomplete_settlements=incomplete_settlements,
            logical_calls=logical_calls,
            fallback_calls=fallback_calls,
            backup_millicents=backup_millicents,
            primary_retries=primary_retries,
            backup_retries=backup_retries,
            primary_cache_hits=primary_cache_hits,
            backup_cache_hits=backup_cache_hits,
        )

        ai_task_fallback_arm.additional_properties = d
        return ai_task_fallback_arm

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
