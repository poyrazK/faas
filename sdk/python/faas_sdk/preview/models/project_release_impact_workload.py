from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.project_release_impact_workload_release_task_status import (
    ProjectReleaseImpactWorkloadReleaseTaskStatus,
    check_project_release_impact_workload_release_task_status,
)
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.project_release_impact_breaking_change import (
        ProjectReleaseImpactBreakingChange,
    )
    from ..models.project_release_impact_coverage import ProjectReleaseImpactCoverage
    from ..models.project_release_impact_postgres_switch import (
        ProjectReleaseImpactPostgresSwitch,
    )


T = TypeVar("T", bound="ProjectReleaseImpactWorkload")


@_attrs_define
class ProjectReleaseImpactWorkload:
    app_id: UUID
    coverage: ProjectReleaseImpactCoverage
    api_breaking_count: int
    """ Total verified breaking changes. The list of examples may be capped. """
    api_breaking: list[ProjectReleaseImpactBreakingChange] | Unset = UNSET
    postgres_switches: list[ProjectReleaseImpactPostgresSwitch] | Unset = UNSET
    release_task_status: ProjectReleaseImpactWorkloadReleaseTaskStatus | Unset = UNSET
    """ Observed outcome of the target deployment's release task. """
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        app_id = str(self.app_id)

        coverage = self.coverage.to_dict()

        api_breaking_count = self.api_breaking_count

        api_breaking: list[dict[str, Any]] | Unset = UNSET
        if not isinstance(self.api_breaking, Unset):
            api_breaking = []
            for api_breaking_item_data in self.api_breaking:
                api_breaking_item = api_breaking_item_data.to_dict()
                api_breaking.append(api_breaking_item)

        postgres_switches: list[dict[str, Any]] | Unset = UNSET
        if not isinstance(self.postgres_switches, Unset):
            postgres_switches = []
            for postgres_switches_item_data in self.postgres_switches:
                postgres_switches_item = postgres_switches_item_data.to_dict()
                postgres_switches.append(postgres_switches_item)

        release_task_status: str | Unset = UNSET
        if not isinstance(self.release_task_status, Unset):
            release_task_status = self.release_task_status

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "app_id": app_id,
                "coverage": coverage,
                "api_breaking_count": api_breaking_count,
            }
        )
        if api_breaking is not UNSET:
            field_dict["api_breaking"] = api_breaking
        if postgres_switches is not UNSET:
            field_dict["postgres_switches"] = postgres_switches
        if release_task_status is not UNSET:
            field_dict["release_task_status"] = release_task_status

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.project_release_impact_breaking_change import (
            ProjectReleaseImpactBreakingChange,
        )
        from ..models.project_release_impact_coverage import (
            ProjectReleaseImpactCoverage,
        )
        from ..models.project_release_impact_postgres_switch import (
            ProjectReleaseImpactPostgresSwitch,
        )

        d = dict(src_dict)
        app_id = UUID(d.pop("app_id"))

        coverage = ProjectReleaseImpactCoverage.from_dict(d.pop("coverage"))

        api_breaking_count = d.pop("api_breaking_count")

        _api_breaking = d.pop("api_breaking", UNSET)
        api_breaking: list[ProjectReleaseImpactBreakingChange] | Unset = UNSET
        if _api_breaking is not UNSET:
            api_breaking = []
            for api_breaking_item_data in _api_breaking:
                api_breaking_item = ProjectReleaseImpactBreakingChange.from_dict(
                    api_breaking_item_data
                )

                api_breaking.append(api_breaking_item)

        _postgres_switches = d.pop("postgres_switches", UNSET)
        postgres_switches: list[ProjectReleaseImpactPostgresSwitch] | Unset = UNSET
        if _postgres_switches is not UNSET:
            postgres_switches = []
            for postgres_switches_item_data in _postgres_switches:
                postgres_switches_item = ProjectReleaseImpactPostgresSwitch.from_dict(
                    postgres_switches_item_data
                )

                postgres_switches.append(postgres_switches_item)

        _release_task_status = d.pop("release_task_status", UNSET)
        release_task_status: ProjectReleaseImpactWorkloadReleaseTaskStatus | Unset
        if isinstance(_release_task_status, Unset):
            release_task_status = UNSET
        else:
            release_task_status = (
                check_project_release_impact_workload_release_task_status(
                    _release_task_status
                )
            )

        project_release_impact_workload = cls(
            app_id=app_id,
            coverage=coverage,
            api_breaking_count=api_breaking_count,
            api_breaking=api_breaking,
            postgres_switches=postgres_switches,
            release_task_status=release_task_status,
        )

        project_release_impact_workload.additional_properties = d
        return project_release_impact_workload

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
