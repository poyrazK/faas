from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.project_release_change_kind import ProjectReleaseChangeKind, check_project_release_change_kind
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.project_release_config_publication import ProjectReleaseConfigPublication
    from ..models.project_release_flag_publication import ProjectReleaseFlagPublication
    from ..models.project_release_gateway_edit import ProjectReleaseGatewayEdit
    from ..models.project_release_impact_timeline_transition import ProjectReleaseImpactTimelineTransition
    from ..models.project_release_sealed_variable_change import ProjectReleaseSealedVariableChange
    from ..models.project_release_workload_config_diff import ProjectReleaseWorkloadConfigDiff


T = TypeVar("T", bound="ProjectReleaseChangeEvent")


@_attrs_define
class ProjectReleaseChangeEvent:
    """Recorded event with evidence in the property matching its kind. IDs are unique within each kind."""

    id: str
    kind: ProjectReleaseChangeKind
    """The source category of an event in the unified project release timeline."""
    recorded_at: datetime.datetime
    activation: ProjectReleaseImpactTimelineTransition | Unset = UNSET
    """Changes from the graph immediately before this activation to the graph after it."""
    config: ProjectReleaseConfigPublication | Unset = UNSET
    """A configuration publication event with its recorded key changes and evidence coverage."""
    flag: ProjectReleaseFlagPublication | Unset = UNSET
    """Environment flag publication and its redacted comparison with the previous version."""
    gateway: ProjectReleaseGatewayEdit | Unset = UNSET
    """Metadata from a recorded app-owned rule mutation."""
    sealed: ProjectReleaseSealedVariableChange | Unset = UNSET
    """Metadata about a committed shared sealed variable change."""
    workload_config: ProjectReleaseWorkloadConfigDiff | Unset = UNSET
    """Changes to plain workload variable keys. Values and secret metadata are omitted."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        id = self.id

        kind: str = self.kind

        recorded_at = self.recorded_at.isoformat()

        activation: dict[str, Any] | Unset = UNSET
        if not isinstance(self.activation, Unset):
            activation = self.activation.to_dict()

        config: dict[str, Any] | Unset = UNSET
        if not isinstance(self.config, Unset):
            config = self.config.to_dict()

        flag: dict[str, Any] | Unset = UNSET
        if not isinstance(self.flag, Unset):
            flag = self.flag.to_dict()

        gateway: dict[str, Any] | Unset = UNSET
        if not isinstance(self.gateway, Unset):
            gateway = self.gateway.to_dict()

        sealed: dict[str, Any] | Unset = UNSET
        if not isinstance(self.sealed, Unset):
            sealed = self.sealed.to_dict()

        workload_config: dict[str, Any] | Unset = UNSET
        if not isinstance(self.workload_config, Unset):
            workload_config = self.workload_config.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "id": id,
                "kind": kind,
                "recorded_at": recorded_at,
            }
        )
        if activation is not UNSET:
            field_dict["activation"] = activation
        if config is not UNSET:
            field_dict["config"] = config
        if flag is not UNSET:
            field_dict["flag"] = flag
        if gateway is not UNSET:
            field_dict["gateway"] = gateway
        if sealed is not UNSET:
            field_dict["sealed"] = sealed
        if workload_config is not UNSET:
            field_dict["workload_config"] = workload_config

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.project_release_config_publication import ProjectReleaseConfigPublication
        from ..models.project_release_flag_publication import ProjectReleaseFlagPublication
        from ..models.project_release_gateway_edit import ProjectReleaseGatewayEdit
        from ..models.project_release_impact_timeline_transition import ProjectReleaseImpactTimelineTransition
        from ..models.project_release_sealed_variable_change import ProjectReleaseSealedVariableChange
        from ..models.project_release_workload_config_diff import ProjectReleaseWorkloadConfigDiff

        d = dict(src_dict)
        id = d.pop("id")

        kind = check_project_release_change_kind(d.pop("kind"))

        recorded_at = datetime.datetime.fromisoformat(d.pop("recorded_at"))

        _activation = d.pop("activation", UNSET)
        activation: ProjectReleaseImpactTimelineTransition | Unset
        if isinstance(_activation, Unset):
            activation = UNSET
        else:
            activation = ProjectReleaseImpactTimelineTransition.from_dict(_activation)

        _config = d.pop("config", UNSET)
        config: ProjectReleaseConfigPublication | Unset
        if isinstance(_config, Unset):
            config = UNSET
        else:
            config = ProjectReleaseConfigPublication.from_dict(_config)

        _flag = d.pop("flag", UNSET)
        flag: ProjectReleaseFlagPublication | Unset
        if isinstance(_flag, Unset):
            flag = UNSET
        else:
            flag = ProjectReleaseFlagPublication.from_dict(_flag)

        _gateway = d.pop("gateway", UNSET)
        gateway: ProjectReleaseGatewayEdit | Unset
        if isinstance(_gateway, Unset):
            gateway = UNSET
        else:
            gateway = ProjectReleaseGatewayEdit.from_dict(_gateway)

        _sealed = d.pop("sealed", UNSET)
        sealed: ProjectReleaseSealedVariableChange | Unset
        if isinstance(_sealed, Unset):
            sealed = UNSET
        else:
            sealed = ProjectReleaseSealedVariableChange.from_dict(_sealed)

        _workload_config = d.pop("workload_config", UNSET)
        workload_config: ProjectReleaseWorkloadConfigDiff | Unset
        if isinstance(_workload_config, Unset):
            workload_config = UNSET
        else:
            workload_config = ProjectReleaseWorkloadConfigDiff.from_dict(_workload_config)

        project_release_change_event = cls(
            id=id,
            kind=kind,
            recorded_at=recorded_at,
            activation=activation,
            config=config,
            flag=flag,
            gateway=gateway,
            sealed=sealed,
            workload_config=workload_config,
        )

        project_release_change_event.additional_properties = d
        return project_release_change_event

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
