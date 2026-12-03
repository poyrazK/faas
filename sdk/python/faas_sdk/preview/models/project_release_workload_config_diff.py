from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.project_release_impact_evidence import ProjectReleaseImpactEvidence, check_project_release_impact_evidence
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.project_release_environment_config_change import ProjectReleaseEnvironmentConfigChange


T = TypeVar("T", bound="ProjectReleaseWorkloadConfigDiff")


@_attrs_define
class ProjectReleaseWorkloadConfigDiff:
    """Changes to plain workload variable keys. Values and secret metadata are omitted."""

    app_id: UUID
    app_slug: str
    coverage: ProjectReleaseImpactEvidence
    """ Availability and applicability of the captured evidence for an individual check. """
    change_count: int
    """ Total changed keys including keys omitted from changes. """
    changes: list[ProjectReleaseEnvironmentConfigChange]
    scope: str | Unset = UNSET
    """ Configuration scope of the captured deployment. """
    from_revision: int | Unset = UNSET
    to_revision: int | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        app_id = str(self.app_id)

        app_slug = self.app_slug

        coverage: str = self.coverage

        change_count = self.change_count

        changes = []
        for changes_item_data in self.changes:
            changes_item = changes_item_data.to_dict()
            changes.append(changes_item)

        scope = self.scope

        from_revision = self.from_revision

        to_revision = self.to_revision

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "app_id": app_id,
                "app_slug": app_slug,
                "coverage": coverage,
                "change_count": change_count,
                "changes": changes,
            }
        )
        if scope is not UNSET:
            field_dict["scope"] = scope
        if from_revision is not UNSET:
            field_dict["from_revision"] = from_revision
        if to_revision is not UNSET:
            field_dict["to_revision"] = to_revision

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.project_release_environment_config_change import ProjectReleaseEnvironmentConfigChange

        d = dict(src_dict)
        app_id = UUID(d.pop("app_id"))

        app_slug = d.pop("app_slug")

        coverage = check_project_release_impact_evidence(d.pop("coverage"))

        change_count = d.pop("change_count")

        changes = []
        _changes = d.pop("changes")
        for changes_item_data in _changes:
            changes_item = ProjectReleaseEnvironmentConfigChange.from_dict(changes_item_data)

            changes.append(changes_item)

        scope = d.pop("scope", UNSET)

        from_revision = d.pop("from_revision", UNSET)

        to_revision = d.pop("to_revision", UNSET)

        project_release_workload_config_diff = cls(
            app_id=app_id,
            app_slug=app_slug,
            coverage=coverage,
            change_count=change_count,
            changes=changes,
            scope=scope,
            from_revision=from_revision,
            to_revision=to_revision,
        )

        project_release_workload_config_diff.additional_properties = d
        return project_release_workload_config_diff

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
