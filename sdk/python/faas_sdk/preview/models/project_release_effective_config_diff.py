from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.project_release_impact_evidence import ProjectReleaseImpactEvidence, check_project_release_impact_evidence

if TYPE_CHECKING:
    from ..models.project_release_effective_config_key import ProjectReleaseEffectiveConfigKey


T = TypeVar("T", bound="ProjectReleaseEffectiveConfigDiff")


@_attrs_define
class ProjectReleaseEffectiveConfigDiff:
    """Effective project and workload configuration changes, including masked and unknown keys."""

    app_id: UUID
    app_slug: str
    coverage: ProjectReleaseImpactEvidence
    """Availability and applicability of the captured evidence for an individual check."""
    changed_count: int
    """Added, removed, or changed resolved values."""
    source_change_count: int
    """Keys with equal resolved value and a different source."""
    masked_count: int
    """Shared changes masked by unchanged workload overrides."""
    unknown_count: int
    """Known candidate keys with insufficient plain evidence."""
    keys: list[ProjectReleaseEffectiveConfigKey]
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        app_id = str(self.app_id)

        app_slug = self.app_slug

        coverage: str = self.coverage

        changed_count = self.changed_count

        source_change_count = self.source_change_count

        masked_count = self.masked_count

        unknown_count = self.unknown_count

        keys = []
        for keys_item_data in self.keys:
            keys_item = keys_item_data.to_dict()
            keys.append(keys_item)

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "app_id": app_id,
                "app_slug": app_slug,
                "coverage": coverage,
                "changed_count": changed_count,
                "source_change_count": source_change_count,
                "masked_count": masked_count,
                "unknown_count": unknown_count,
                "keys": keys,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.project_release_effective_config_key import ProjectReleaseEffectiveConfigKey

        d = dict(src_dict)
        app_id = UUID(d.pop("app_id"))

        app_slug = d.pop("app_slug")

        coverage = check_project_release_impact_evidence(d.pop("coverage"))

        changed_count = d.pop("changed_count")

        source_change_count = d.pop("source_change_count")

        masked_count = d.pop("masked_count")

        unknown_count = d.pop("unknown_count")

        keys = []
        _keys = d.pop("keys")
        for keys_item_data in _keys:
            keys_item = ProjectReleaseEffectiveConfigKey.from_dict(keys_item_data)

            keys.append(keys_item)

        project_release_effective_config_diff = cls(
            app_id=app_id,
            app_slug=app_slug,
            coverage=coverage,
            changed_count=changed_count,
            source_change_count=source_change_count,
            masked_count=masked_count,
            unknown_count=unknown_count,
            keys=keys,
        )

        project_release_effective_config_diff.additional_properties = d
        return project_release_effective_config_diff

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
