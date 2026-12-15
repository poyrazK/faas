from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.project_release_change_kind import ProjectReleaseChangeKind, check_project_release_change_kind
from ..models.project_release_impact_evidence import ProjectReleaseImpactEvidence, check_project_release_impact_evidence
from ..types import UNSET, Unset

T = TypeVar("T", bound="ProjectReleaseChangeSource")


@_attrs_define
class ProjectReleaseChangeSource:
    """Coverage and the earliest available time for a source of release timeline events."""

    kind: ProjectReleaseChangeKind
    """The source category of an event in the unified project release timeline."""
    coverage: ProjectReleaseImpactEvidence
    """Availability and applicability of the captured evidence for an individual check."""
    available_from: datetime.datetime | Unset = UNSET
    """Earliest covered time when the source has a known recording or retention boundary."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        kind: str = self.kind

        coverage: str = self.coverage

        available_from: str | Unset = UNSET
        if not isinstance(self.available_from, Unset):
            available_from = self.available_from.isoformat()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "kind": kind,
                "coverage": coverage,
            }
        )
        if available_from is not UNSET:
            field_dict["available_from"] = available_from

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        kind = check_project_release_change_kind(d.pop("kind"))

        coverage = check_project_release_impact_evidence(d.pop("coverage"))

        _available_from = d.pop("available_from", UNSET)
        available_from: datetime.datetime | Unset
        if isinstance(_available_from, Unset):
            available_from = UNSET
        else:
            available_from = datetime.datetime.fromisoformat(_available_from)

        project_release_change_source = cls(
            kind=kind,
            coverage=coverage,
            available_from=available_from,
        )

        project_release_change_source.additional_properties = d
        return project_release_change_source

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
