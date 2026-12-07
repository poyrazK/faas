from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

if TYPE_CHECKING:
    from ..models.project_promotion_postgres_writer_gate import (
        ProjectPromotionPostgresWriterGate,
    )


T = TypeVar("T", bound="ProjectPromotionPostgresWriterObservation")


@_attrs_define
class ProjectPromotionPostgresWriterObservation:
    """PostgreSQL writer verdict and observation time for one promotion check."""

    checked_at: datetime.datetime
    verdict: ProjectPromotionPostgresWriterGate
    """Read-only writer compatibility verdict for the selected source and destination releases."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        checked_at = self.checked_at.isoformat()

        verdict = self.verdict.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "checked_at": checked_at,
                "verdict": verdict,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.project_promotion_postgres_writer_gate import (
            ProjectPromotionPostgresWriterGate,
        )

        d = dict(src_dict)
        checked_at = datetime.datetime.fromisoformat(d.pop("checked_at"))

        verdict = ProjectPromotionPostgresWriterGate.from_dict(d.pop("verdict"))

        project_promotion_postgres_writer_observation = cls(
            checked_at=checked_at,
            verdict=verdict,
        )

        project_promotion_postgres_writer_observation.additional_properties = d
        return project_promotion_postgres_writer_observation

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
