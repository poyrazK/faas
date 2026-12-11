from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar, cast

from attrs import define as _attrs_define

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.deployment_healthcheck import DeploymentHealthcheck
    from ..models.plan_workload import PlanWorkload
    from ..models.workload_port import WorkloadPort


T = TypeVar("T", bound="ProjectDeploymentCheckWorkload")


@_attrs_define
class ProjectDeploymentCheckWorkload:
    """Planned workload and provided key names used by metadata-only deployment readiness checks."""

    workload: PlanWorkload
    """One discovered unit of work. Mirrors reposcan.Workload."""
    readiness_check: DeploymentHealthcheck | Unset = UNSET
    """Startup healthcheck shape on the deploy-time override object. Exactly one of `path` (HTTP) or `grpc`
    (standard gRPC health
    Check) selects the startup admission action. The gRPC probe uses the
    app's published port; an empty service checks overall server health.

    Validation rules (enforced):
    - Exactly one of `path` and `grpc` must be set.
    - `path`, when set, must start with `/`.
    - `grpc.service` is optional and limited to 256 characters.
    - `interval_s`, `timeout_s`, `retries` must be `>= 0`.
    - Missing tuning fields default to 0; the host readiness deadline is
      resolved separately from the app's plan and startup policy.

    OCI `test` argv and `start_period_s` remain deploy metadata; the host
    readiness gate uses only the selected HTTP path or gRPC health RPC.
    """
    internal_ports: list[WorkloadPort] | Unset = UNSET
    source_manifest_present: bool | Unset = UNSET
    """Whether a Gregale manifest exists in the selected source. Omitted means this was not checked."""
    command_shell: bool | Unset = UNSET
    release_command: list[str] | Unset = UNSET
    release_command_shell: bool | Unset = UNSET
    provided_keys: list[str] | Unset = UNSET
    """Key names proposed by a separate secrets input; values are never included."""

    def to_dict(self) -> dict[str, Any]:
        workload = self.workload.to_dict()

        readiness_check: dict[str, Any] | Unset = UNSET
        if not isinstance(self.readiness_check, Unset):
            readiness_check = self.readiness_check.to_dict()

        internal_ports: list[dict[str, Any]] | Unset = UNSET
        if not isinstance(self.internal_ports, Unset):
            internal_ports = []
            for internal_ports_item_data in self.internal_ports:
                internal_ports_item = internal_ports_item_data.to_dict()
                internal_ports.append(internal_ports_item)

        source_manifest_present = self.source_manifest_present

        command_shell = self.command_shell

        release_command: list[str] | Unset = UNSET
        if not isinstance(self.release_command, Unset):
            release_command = self.release_command

        release_command_shell = self.release_command_shell

        provided_keys: list[str] | Unset = UNSET
        if not isinstance(self.provided_keys, Unset):
            provided_keys = self.provided_keys

        field_dict: dict[str, Any] = {}

        field_dict.update(
            {
                "workload": workload,
            }
        )
        if readiness_check is not UNSET:
            field_dict["readiness_check"] = readiness_check
        if internal_ports is not UNSET:
            field_dict["internal_ports"] = internal_ports
        if source_manifest_present is not UNSET:
            field_dict["source_manifest_present"] = source_manifest_present
        if command_shell is not UNSET:
            field_dict["command_shell"] = command_shell
        if release_command is not UNSET:
            field_dict["release_command"] = release_command
        if release_command_shell is not UNSET:
            field_dict["release_command_shell"] = release_command_shell
        if provided_keys is not UNSET:
            field_dict["provided_keys"] = provided_keys

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.deployment_healthcheck import DeploymentHealthcheck
        from ..models.plan_workload import PlanWorkload
        from ..models.workload_port import WorkloadPort

        d = dict(src_dict)
        workload = PlanWorkload.from_dict(d.pop("workload"))

        _readiness_check = d.pop("readiness_check", UNSET)
        readiness_check: DeploymentHealthcheck | Unset
        if isinstance(_readiness_check, Unset):
            readiness_check = UNSET
        else:
            readiness_check = DeploymentHealthcheck.from_dict(_readiness_check)

        _internal_ports = d.pop("internal_ports", UNSET)
        internal_ports: list[WorkloadPort] | Unset = UNSET
        if _internal_ports is not UNSET:
            internal_ports = []
            for internal_ports_item_data in _internal_ports:
                internal_ports_item = WorkloadPort.from_dict(internal_ports_item_data)

                internal_ports.append(internal_ports_item)

        source_manifest_present = d.pop("source_manifest_present", UNSET)

        command_shell = d.pop("command_shell", UNSET)

        release_command = cast(list[str], d.pop("release_command", UNSET))

        release_command_shell = d.pop("release_command_shell", UNSET)

        provided_keys = cast(list[str], d.pop("provided_keys", UNSET))

        project_deployment_check_workload = cls(
            workload=workload,
            readiness_check=readiness_check,
            internal_ports=internal_ports,
            source_manifest_present=source_manifest_present,
            command_shell=command_shell,
            release_command=release_command,
            release_command_shell=release_command_shell,
            provided_keys=provided_keys,
        )

        return project_deployment_check_workload
