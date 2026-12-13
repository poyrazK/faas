from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar, cast

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.plan_workload_access import PlanWorkloadAccess, check_plan_workload_access
from ..models.plan_workload_action import PlanWorkloadAction, check_plan_workload_action
from ..models.plan_workload_class import PlanWorkloadClass, check_plan_workload_class
from ..models.plan_workload_image_source import PlanWorkloadImageSource, check_plan_workload_image_source
from ..models.plan_workload_tier import PlanWorkloadTier, check_plan_workload_tier
from ..models.plan_workload_visibility import PlanWorkloadVisibility, check_plan_workload_visibility
from ..models.preview_service_calls_policy import PreviewServiceCallsPolicy, check_preview_service_calls_policy
from ..models.service_binding_policy import ServiceBindingPolicy, check_service_binding_policy
from ..models.service_binding_transport import ServiceBindingTransport, check_service_binding_transport
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.compose_healthcheck import ComposeHealthcheck
    from ..models.compose_process import ComposeProcess
    from ..models.compose_resources import ComposeResources
    from ..models.container_options import ContainerOptions
    from ..models.host_entry import HostEntry
    from ..models.plan_detected_by import PlanDetectedBy
    from ..models.plan_source_host import PlanSourceHost
    from ..models.plan_workload_depends_on_conditions import PlanWorkloadDependsOnConditions
    from ..models.plan_workload_unset_env_key_reasons import PlanWorkloadUnsetEnvKeyReasons
    from ..models.secret_file import SecretFile
    from ..models.service_caller_scopes import ServiceCallerScopes
    from ..models.service_reliability_policies import ServiceReliabilityPolicies
    from ..models.ulimit import Ulimit
    from ..models.workload_uses import WorkloadUses


T = TypeVar("T", bound="PlanWorkload")


@_attrs_define
class PlanWorkload:
    """One discovered unit of work. Mirrors reposcan.Workload."""

    name: str
    root_dir: str
    """Effective build context inside the uploaded repository archive. Workspace manifests and sibling packages
    remain available outside this directory."""
    command: list[str]
    ports: list[int]
    public_url: str | Unset = UNSET
    """Reviewed public HTTPS base URL derived from this app allocation and installation domain. Absent when
    wildcard app URLs are disabled."""
    public_auth_mode: str | Unset = UNSET
    """Public URL auth the app will have after apply (bearer, basic, ...), from the existing app or the plan
    default for a new app. Omitted when the URL accepts anonymous requests."""
    app_slug: str | Unset = UNSET
    """Reviewed Gregale app name. Repository name, dependencies and configuration keys retain their original
    identity. Present for migration scans, existing allocations, and new workloads whose name cannot be a slug,
    which get the project-prefixed name."""
    platform_tenant_required: bool | Unset = UNSET
    """Requested customer identity policy from Compose x-gregale-platform-tenant-required or the request override.
    Omitted preserves existing app policy; new apps default to false."""
    visibility: PlanWorkloadVisibility | Unset = UNSET
    """Present when the app is or will be internal (no public route): an existing internal app, or a new Compose
    service without `ports:`. Omitted means public."""
    access: PlanWorkloadAccess | Unset = UNSET
    """Declared access to the service's public URL (`x-gregale-access` in Compose or
    `project.services.<name>.access` in gregale.yaml): `public` needs no Gregale API key, `key` needs one. Every
    production deploy applies it. Omitted when the source declares none."""
    dockerfile: str | Unset = UNSET
    image: str | Unset = UNSET
    """Normalized prebuilt OCI image for a workload without build. Tags are resolved and pinned by the image worker
    before materialization; stateful images remain managed requirements. Image deployments return a deployment_id
    without a build_id."""
    image_source: PlanWorkloadImageSource | Unset = UNSET
    """local_upload when `gregale deploy --local-images` supplies this service's image from local Docker: it is
    neither built in a builder VM nor pulled from a registry."""
    image_healthcheck: ComposeHealthcheck | Unset = UNSET
    """Partial Compose override for a prebuilt image HEALTHCHECK. Empty test and zero timing/retry values inherit
    image settings. NONE disables the check. Durations retain nanosecond precision; positive durations must be at
    least 1ms."""
    image_process: ComposeProcess | Unset = UNSET
    """Compose process overrides for a prebuilt image. Omitted fields inherit the image's ENTRYPOINT, USER, WORKDIR
    and stop settings."""
    build_target: str | Unset = UNSET
    """Dockerfile stage a source-built Compose service builds (build.target). Omitted builds the final stage."""
    build_args: list[str] | Unset = UNSET
    """Names of the Compose build.args passed to the Dockerfile build, sorted. Values are not returned."""
    go_command: str | Unset = UNSET
    """The cmd/<name> main package this service builds from the root of a Go module with several commands."""
    secret_files: list[SecretFile] | Unset = UNSET
    """Compose secrets written to /run/secrets."""
    config_files_sha256: str | Unset = UNSET
    """SHA-256 identifying the Compose configs written into the service's filesystem, without their content.
    Omitted when it has none."""
    hostname: str | Unset = UNSET
    """The service's Compose hostname, which its guest uses. Omitted when it declares none."""
    extra_hosts: list[HostEntry] | Unset = UNSET
    """The service's Compose extra_hosts, added to its guest's /etc/hosts."""
    ulimits: list[Ulimit] | Unset = UNSET
    """The service's Compose ulimits, set on its app process."""
    container_options: ContainerOptions | Unset = UNSET
    """A Compose service's sysctls, cap_add, cap_drop, shm_size and tmpfs, applied by its guest to the app process
    (ADR-20261213183620)."""
    resources: ComposeResources | Unset = UNSET
    """A Compose service's deploy.replicas and deploy.resources.limits, converted to app settings. Omitted fields
    are undeclared and keep the app's own settings."""
    depends_on: list[str] | Unset = UNSET
    """Compose service dependencies. The apply path validates the graph, deploys in dependency order, and injects
    GREGALE_SERVICE_<NAME>_URL plus GREGALE_SERVICE_<NAME>_HTTPS_URL for workload dependencies."""
    depends_on_conditions: PlanWorkloadDependsOnConditions | Unset = UNSET
    """Explicit Compose dependency conditions. service_started retains admission ordering; service_healthy gates
    release on the captured same-project, same-environment dependency deployment."""
    uses: WorkloadUses | Unset = UNSET
    """A service's cross-app grants from gregale.yaml: what its workload token may call on other apps of the same
    account."""
    release_command: str | Unset = UNSET
    """Command the service runs once before each of its releases goes live (shell string, or exec-form argv joined
    by spaces). Omitted when it declares none."""
    release_command_source: str | Unset = UNSET
    """Where release_command is declared: a Compose service the workload waits for with
    service_completed_successfully, a Procfile release: process, or gregale.yaml release.command."""
    service_binding_policy: ServiceBindingPolicy | Unset = UNSET
    """Caller-side authorization policy for internal service requests. `account` preserves same-account
    reachability; `declared` permits only targets present in the caller's service bindings; `project` also permits
    every service in the caller's own project."""
    service_reliability: ServiceReliabilityPolicies | Unset = UNSET
    """Map of declared target service names to caller-owned reliability policies. Only names in this app's service
    bindings may appear."""
    service_binding_transport: ServiceBindingTransport | Unset = UNSET
    """Scheme used by the canonical GREGALE_SERVICE_<NAME>_URL environment variable. `https` selects the private
    `.internal` alias; `http` preserves the legacy `.svc.gregale` endpoint."""
    preview_service_calls_policy: PreviewServiceCallsPolicy | Unset = UNSET
    """Production target policy for internal service calls from preview apps. `allow` preserves existing behavior;
    `deny` rejects preview callers before waking the target."""
    app_protocol: str | Unset = UNSET
    """Protocol from Compose `x-gregale-app-protocol` (`http1`, `http2` or `grpc`). Omitted when the file sets
    none."""
    streaming: bool | Unset = UNSET
    """Compose `x-gregale-streaming`. Omitted when the file sets none."""
    wake_ahead: bool | Unset = UNSET
    """Compose `x-gregale-wake-ahead`. Omitted when the file sets none."""
    allowed_service_callers: list[str] | Unset = UNSET
    """Target-side service allowlist from Compose `x-gregale-allow-callers`. Omitted permits same-account callers;
    an empty array denies all."""
    allowed_service_call_scopes: ServiceCallerScopes | Unset = UNSET
    """Target-owned service authorization map from logical caller app name to allowed HTTP methods and path
    prefixes. When present, callers missing from the map are denied."""
    class_: PlanWorkloadClass | Unset = UNSET
    schedule: str | Unset = UNSET
    """cron expression when declared (CronJob, render, serverless)"""
    env_keys: list[str] | Unset = UNSET
    """KEYS only — never values; forbids logging secrets"""
    required_env_keys: list[str] | Unset = UNSET
    """Explicit names from .gregale/required-secrets.json. Detected env_keys alone do not establish requirements."""
    unset_env_keys: list[str] | Unset = UNSET
    """Names from env_keys and required_env_keys that will have no value in the selected environment: not
    configured on the app and not provided by the platform. Names only, never values."""
    unset_env_key_reasons: PlanWorkloadUnsetEnvKeyReasons | Unset = UNSET
    """For an unset_env_keys name with a Compose value, why that value is not imported. Never values."""
    source_hosts: list[PlanSourceHost] | Unset = UNSET
    """String literals in the workload's source that dial another service by its Compose name, which does not
    resolve on Gregale. At most a few per workload."""
    imported_env_keys: list[str] | Unset = UNSET
    """Compose environment names whose plain values apply will write, because the project sets x-gregale-env-
    import: true and they are unset. Names only."""
    source: str | Unset = UNSET
    """detector provenance, e.g. compose.yaml: api"""
    tier: PlanWorkloadTier | Unset = UNSET
    action: PlanWorkloadAction | Unset = UNSET
    """Blast-radius projection. create = workload is new to the account; update = existing app matches (root_dir,
    name)."""
    existing_app_id: str | Unset = UNSET
    """App row ID the update targets. Empty iff action == create."""
    detected_by: PlanDetectedBy | Unset = UNSET
    """Structured detection trace for one workload.
    `source` on PlanWorkload carries the same provenance as free
    text ("compose.yaml: api"); this is the machine-readable form
    so a client can branch on the detector without parsing it.

    Additive and optional: absent on any response the server did
    not populate, so existing consumers are unaffected.
    """
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        name = self.name

        root_dir = self.root_dir

        command = self.command

        ports = self.ports

        public_url = self.public_url

        public_auth_mode = self.public_auth_mode

        app_slug = self.app_slug

        platform_tenant_required = self.platform_tenant_required

        visibility: str | Unset = UNSET
        if not isinstance(self.visibility, Unset):
            visibility = self.visibility

        access: str | Unset = UNSET
        if not isinstance(self.access, Unset):
            access = self.access

        dockerfile = self.dockerfile

        image = self.image

        image_source: str | Unset = UNSET
        if not isinstance(self.image_source, Unset):
            image_source = self.image_source

        image_healthcheck: dict[str, Any] | Unset = UNSET
        if not isinstance(self.image_healthcheck, Unset):
            image_healthcheck = self.image_healthcheck.to_dict()

        image_process: dict[str, Any] | Unset = UNSET
        if not isinstance(self.image_process, Unset):
            image_process = self.image_process.to_dict()

        build_target = self.build_target

        build_args: list[str] | Unset = UNSET
        if not isinstance(self.build_args, Unset):
            build_args = self.build_args

        go_command = self.go_command

        secret_files: list[dict[str, Any]] | Unset = UNSET
        if not isinstance(self.secret_files, Unset):
            secret_files = []
            for secret_files_item_data in self.secret_files:
                secret_files_item = secret_files_item_data.to_dict()
                secret_files.append(secret_files_item)

        config_files_sha256 = self.config_files_sha256

        hostname = self.hostname

        extra_hosts: list[dict[str, Any]] | Unset = UNSET
        if not isinstance(self.extra_hosts, Unset):
            extra_hosts = []
            for extra_hosts_item_data in self.extra_hosts:
                extra_hosts_item = extra_hosts_item_data.to_dict()
                extra_hosts.append(extra_hosts_item)

        ulimits: list[dict[str, Any]] | Unset = UNSET
        if not isinstance(self.ulimits, Unset):
            ulimits = []
            for ulimits_item_data in self.ulimits:
                ulimits_item = ulimits_item_data.to_dict()
                ulimits.append(ulimits_item)

        container_options: dict[str, Any] | Unset = UNSET
        if not isinstance(self.container_options, Unset):
            container_options = self.container_options.to_dict()

        resources: dict[str, Any] | Unset = UNSET
        if not isinstance(self.resources, Unset):
            resources = self.resources.to_dict()

        depends_on: list[str] | Unset = UNSET
        if not isinstance(self.depends_on, Unset):
            depends_on = self.depends_on

        depends_on_conditions: dict[str, Any] | Unset = UNSET
        if not isinstance(self.depends_on_conditions, Unset):
            depends_on_conditions = self.depends_on_conditions.to_dict()

        uses: dict[str, Any] | Unset = UNSET
        if not isinstance(self.uses, Unset):
            uses = self.uses.to_dict()

        release_command = self.release_command

        release_command_source = self.release_command_source

        service_binding_policy: str | Unset = UNSET
        if not isinstance(self.service_binding_policy, Unset):
            service_binding_policy = self.service_binding_policy

        service_reliability: dict[str, Any] | Unset = UNSET
        if not isinstance(self.service_reliability, Unset):
            service_reliability = self.service_reliability.to_dict()

        service_binding_transport: str | Unset = UNSET
        if not isinstance(self.service_binding_transport, Unset):
            service_binding_transport = self.service_binding_transport

        preview_service_calls_policy: str | Unset = UNSET
        if not isinstance(self.preview_service_calls_policy, Unset):
            preview_service_calls_policy = self.preview_service_calls_policy

        app_protocol = self.app_protocol

        streaming = self.streaming

        wake_ahead = self.wake_ahead

        allowed_service_callers: list[str] | Unset = UNSET
        if not isinstance(self.allowed_service_callers, Unset):
            allowed_service_callers = self.allowed_service_callers

        allowed_service_call_scopes: dict[str, Any] | Unset = UNSET
        if not isinstance(self.allowed_service_call_scopes, Unset):
            allowed_service_call_scopes = self.allowed_service_call_scopes.to_dict()

        class_: str | Unset = UNSET
        if not isinstance(self.class_, Unset):
            class_ = self.class_

        schedule = self.schedule

        env_keys: list[str] | Unset = UNSET
        if not isinstance(self.env_keys, Unset):
            env_keys = self.env_keys

        required_env_keys: list[str] | Unset = UNSET
        if not isinstance(self.required_env_keys, Unset):
            required_env_keys = self.required_env_keys

        unset_env_keys: list[str] | Unset = UNSET
        if not isinstance(self.unset_env_keys, Unset):
            unset_env_keys = self.unset_env_keys

        unset_env_key_reasons: dict[str, Any] | Unset = UNSET
        if not isinstance(self.unset_env_key_reasons, Unset):
            unset_env_key_reasons = self.unset_env_key_reasons.to_dict()

        source_hosts: list[dict[str, Any]] | Unset = UNSET
        if not isinstance(self.source_hosts, Unset):
            source_hosts = []
            for source_hosts_item_data in self.source_hosts:
                source_hosts_item = source_hosts_item_data.to_dict()
                source_hosts.append(source_hosts_item)

        imported_env_keys: list[str] | Unset = UNSET
        if not isinstance(self.imported_env_keys, Unset):
            imported_env_keys = self.imported_env_keys

        source = self.source

        tier: str | Unset = UNSET
        if not isinstance(self.tier, Unset):
            tier = self.tier

        action: str | Unset = UNSET
        if not isinstance(self.action, Unset):
            action = self.action

        existing_app_id = self.existing_app_id

        detected_by: dict[str, Any] | Unset = UNSET
        if not isinstance(self.detected_by, Unset):
            detected_by = self.detected_by.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "name": name,
                "root_dir": root_dir,
                "command": command,
                "ports": ports,
            }
        )
        if public_url is not UNSET:
            field_dict["public_url"] = public_url
        if public_auth_mode is not UNSET:
            field_dict["public_auth_mode"] = public_auth_mode
        if app_slug is not UNSET:
            field_dict["app_slug"] = app_slug
        if platform_tenant_required is not UNSET:
            field_dict["platform_tenant_required"] = platform_tenant_required
        if visibility is not UNSET:
            field_dict["visibility"] = visibility
        if access is not UNSET:
            field_dict["access"] = access
        if dockerfile is not UNSET:
            field_dict["dockerfile"] = dockerfile
        if image is not UNSET:
            field_dict["image"] = image
        if image_source is not UNSET:
            field_dict["image_source"] = image_source
        if image_healthcheck is not UNSET:
            field_dict["image_healthcheck"] = image_healthcheck
        if image_process is not UNSET:
            field_dict["image_process"] = image_process
        if build_target is not UNSET:
            field_dict["build_target"] = build_target
        if build_args is not UNSET:
            field_dict["build_args"] = build_args
        if go_command is not UNSET:
            field_dict["go_command"] = go_command
        if secret_files is not UNSET:
            field_dict["secret_files"] = secret_files
        if config_files_sha256 is not UNSET:
            field_dict["config_files_sha256"] = config_files_sha256
        if hostname is not UNSET:
            field_dict["hostname"] = hostname
        if extra_hosts is not UNSET:
            field_dict["extra_hosts"] = extra_hosts
        if ulimits is not UNSET:
            field_dict["ulimits"] = ulimits
        if container_options is not UNSET:
            field_dict["container_options"] = container_options
        if resources is not UNSET:
            field_dict["resources"] = resources
        if depends_on is not UNSET:
            field_dict["depends_on"] = depends_on
        if depends_on_conditions is not UNSET:
            field_dict["depends_on_conditions"] = depends_on_conditions
        if uses is not UNSET:
            field_dict["uses"] = uses
        if release_command is not UNSET:
            field_dict["release_command"] = release_command
        if release_command_source is not UNSET:
            field_dict["release_command_source"] = release_command_source
        if service_binding_policy is not UNSET:
            field_dict["service_binding_policy"] = service_binding_policy
        if service_reliability is not UNSET:
            field_dict["service_reliability"] = service_reliability
        if service_binding_transport is not UNSET:
            field_dict["service_binding_transport"] = service_binding_transport
        if preview_service_calls_policy is not UNSET:
            field_dict["preview_service_calls_policy"] = preview_service_calls_policy
        if app_protocol is not UNSET:
            field_dict["app_protocol"] = app_protocol
        if streaming is not UNSET:
            field_dict["streaming"] = streaming
        if wake_ahead is not UNSET:
            field_dict["wake_ahead"] = wake_ahead
        if allowed_service_callers is not UNSET:
            field_dict["allowed_service_callers"] = allowed_service_callers
        if allowed_service_call_scopes is not UNSET:
            field_dict["allowed_service_call_scopes"] = allowed_service_call_scopes
        if class_ is not UNSET:
            field_dict["class"] = class_
        if schedule is not UNSET:
            field_dict["schedule"] = schedule
        if env_keys is not UNSET:
            field_dict["env_keys"] = env_keys
        if required_env_keys is not UNSET:
            field_dict["required_env_keys"] = required_env_keys
        if unset_env_keys is not UNSET:
            field_dict["unset_env_keys"] = unset_env_keys
        if unset_env_key_reasons is not UNSET:
            field_dict["unset_env_key_reasons"] = unset_env_key_reasons
        if source_hosts is not UNSET:
            field_dict["source_hosts"] = source_hosts
        if imported_env_keys is not UNSET:
            field_dict["imported_env_keys"] = imported_env_keys
        if source is not UNSET:
            field_dict["source"] = source
        if tier is not UNSET:
            field_dict["tier"] = tier
        if action is not UNSET:
            field_dict["action"] = action
        if existing_app_id is not UNSET:
            field_dict["existing_app_id"] = existing_app_id
        if detected_by is not UNSET:
            field_dict["detected_by"] = detected_by

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.compose_healthcheck import ComposeHealthcheck
        from ..models.compose_process import ComposeProcess
        from ..models.compose_resources import ComposeResources
        from ..models.container_options import ContainerOptions
        from ..models.host_entry import HostEntry
        from ..models.plan_detected_by import PlanDetectedBy
        from ..models.plan_source_host import PlanSourceHost
        from ..models.plan_workload_depends_on_conditions import PlanWorkloadDependsOnConditions
        from ..models.plan_workload_unset_env_key_reasons import PlanWorkloadUnsetEnvKeyReasons
        from ..models.secret_file import SecretFile
        from ..models.service_caller_scopes import ServiceCallerScopes
        from ..models.service_reliability_policies import ServiceReliabilityPolicies
        from ..models.ulimit import Ulimit
        from ..models.workload_uses import WorkloadUses

        d = dict(src_dict)
        name = d.pop("name")

        root_dir = d.pop("root_dir")

        command = cast(list[str], d.pop("command"))

        ports = cast(list[int], d.pop("ports"))

        public_url = d.pop("public_url", UNSET)

        public_auth_mode = d.pop("public_auth_mode", UNSET)

        app_slug = d.pop("app_slug", UNSET)

        platform_tenant_required = d.pop("platform_tenant_required", UNSET)

        _visibility = d.pop("visibility", UNSET)
        visibility: PlanWorkloadVisibility | Unset
        if isinstance(_visibility, Unset):
            visibility = UNSET
        else:
            visibility = check_plan_workload_visibility(_visibility)

        _access = d.pop("access", UNSET)
        access: PlanWorkloadAccess | Unset
        if isinstance(_access, Unset):
            access = UNSET
        else:
            access = check_plan_workload_access(_access)

        dockerfile = d.pop("dockerfile", UNSET)

        image = d.pop("image", UNSET)

        _image_source = d.pop("image_source", UNSET)
        image_source: PlanWorkloadImageSource | Unset
        if isinstance(_image_source, Unset):
            image_source = UNSET
        else:
            image_source = check_plan_workload_image_source(_image_source)

        _image_healthcheck = d.pop("image_healthcheck", UNSET)
        image_healthcheck: ComposeHealthcheck | Unset
        if isinstance(_image_healthcheck, Unset):
            image_healthcheck = UNSET
        else:
            image_healthcheck = ComposeHealthcheck.from_dict(_image_healthcheck)

        _image_process = d.pop("image_process", UNSET)
        image_process: ComposeProcess | Unset
        if isinstance(_image_process, Unset):
            image_process = UNSET
        else:
            image_process = ComposeProcess.from_dict(_image_process)

        build_target = d.pop("build_target", UNSET)

        build_args = cast(list[str], d.pop("build_args", UNSET))

        go_command = d.pop("go_command", UNSET)

        _secret_files = d.pop("secret_files", UNSET)
        secret_files: list[SecretFile] | Unset = UNSET
        if _secret_files is not UNSET:
            secret_files = []
            for secret_files_item_data in _secret_files:
                secret_files_item = SecretFile.from_dict(secret_files_item_data)

                secret_files.append(secret_files_item)

        config_files_sha256 = d.pop("config_files_sha256", UNSET)

        hostname = d.pop("hostname", UNSET)

        _extra_hosts = d.pop("extra_hosts", UNSET)
        extra_hosts: list[HostEntry] | Unset = UNSET
        if _extra_hosts is not UNSET:
            extra_hosts = []
            for extra_hosts_item_data in _extra_hosts:
                extra_hosts_item = HostEntry.from_dict(extra_hosts_item_data)

                extra_hosts.append(extra_hosts_item)

        _ulimits = d.pop("ulimits", UNSET)
        ulimits: list[Ulimit] | Unset = UNSET
        if _ulimits is not UNSET:
            ulimits = []
            for ulimits_item_data in _ulimits:
                ulimits_item = Ulimit.from_dict(ulimits_item_data)

                ulimits.append(ulimits_item)

        _container_options = d.pop("container_options", UNSET)
        container_options: ContainerOptions | Unset
        if isinstance(_container_options, Unset):
            container_options = UNSET
        else:
            container_options = ContainerOptions.from_dict(_container_options)

        _resources = d.pop("resources", UNSET)
        resources: ComposeResources | Unset
        if isinstance(_resources, Unset):
            resources = UNSET
        else:
            resources = ComposeResources.from_dict(_resources)

        depends_on = cast(list[str], d.pop("depends_on", UNSET))

        _depends_on_conditions = d.pop("depends_on_conditions", UNSET)
        depends_on_conditions: PlanWorkloadDependsOnConditions | Unset
        if isinstance(_depends_on_conditions, Unset):
            depends_on_conditions = UNSET
        else:
            depends_on_conditions = PlanWorkloadDependsOnConditions.from_dict(_depends_on_conditions)

        _uses = d.pop("uses", UNSET)
        uses: WorkloadUses | Unset
        if isinstance(_uses, Unset):
            uses = UNSET
        else:
            uses = WorkloadUses.from_dict(_uses)

        release_command = d.pop("release_command", UNSET)

        release_command_source = d.pop("release_command_source", UNSET)

        _service_binding_policy = d.pop("service_binding_policy", UNSET)
        service_binding_policy: ServiceBindingPolicy | Unset
        if isinstance(_service_binding_policy, Unset):
            service_binding_policy = UNSET
        else:
            service_binding_policy = check_service_binding_policy(_service_binding_policy)

        _service_reliability = d.pop("service_reliability", UNSET)
        service_reliability: ServiceReliabilityPolicies | Unset
        if isinstance(_service_reliability, Unset):
            service_reliability = UNSET
        else:
            service_reliability = ServiceReliabilityPolicies.from_dict(_service_reliability)

        _service_binding_transport = d.pop("service_binding_transport", UNSET)
        service_binding_transport: ServiceBindingTransport | Unset
        if isinstance(_service_binding_transport, Unset):
            service_binding_transport = UNSET
        else:
            service_binding_transport = check_service_binding_transport(_service_binding_transport)

        _preview_service_calls_policy = d.pop("preview_service_calls_policy", UNSET)
        preview_service_calls_policy: PreviewServiceCallsPolicy | Unset
        if isinstance(_preview_service_calls_policy, Unset):
            preview_service_calls_policy = UNSET
        else:
            preview_service_calls_policy = check_preview_service_calls_policy(_preview_service_calls_policy)

        app_protocol = d.pop("app_protocol", UNSET)

        streaming = d.pop("streaming", UNSET)

        wake_ahead = d.pop("wake_ahead", UNSET)

        allowed_service_callers = cast(list[str], d.pop("allowed_service_callers", UNSET))

        _allowed_service_call_scopes = d.pop("allowed_service_call_scopes", UNSET)
        allowed_service_call_scopes: ServiceCallerScopes | Unset
        if isinstance(_allowed_service_call_scopes, Unset):
            allowed_service_call_scopes = UNSET
        else:
            allowed_service_call_scopes = ServiceCallerScopes.from_dict(_allowed_service_call_scopes)

        _class_ = d.pop("class", UNSET)
        class_: PlanWorkloadClass | Unset
        if isinstance(_class_, Unset):
            class_ = UNSET
        else:
            class_ = check_plan_workload_class(_class_)

        schedule = d.pop("schedule", UNSET)

        env_keys = cast(list[str], d.pop("env_keys", UNSET))

        required_env_keys = cast(list[str], d.pop("required_env_keys", UNSET))

        unset_env_keys = cast(list[str], d.pop("unset_env_keys", UNSET))

        _unset_env_key_reasons = d.pop("unset_env_key_reasons", UNSET)
        unset_env_key_reasons: PlanWorkloadUnsetEnvKeyReasons | Unset
        if isinstance(_unset_env_key_reasons, Unset):
            unset_env_key_reasons = UNSET
        else:
            unset_env_key_reasons = PlanWorkloadUnsetEnvKeyReasons.from_dict(_unset_env_key_reasons)

        _source_hosts = d.pop("source_hosts", UNSET)
        source_hosts: list[PlanSourceHost] | Unset = UNSET
        if _source_hosts is not UNSET:
            source_hosts = []
            for source_hosts_item_data in _source_hosts:
                source_hosts_item = PlanSourceHost.from_dict(source_hosts_item_data)

                source_hosts.append(source_hosts_item)

        imported_env_keys = cast(list[str], d.pop("imported_env_keys", UNSET))

        source = d.pop("source", UNSET)

        _tier = d.pop("tier", UNSET)
        tier: PlanWorkloadTier | Unset
        if isinstance(_tier, Unset):
            tier = UNSET
        else:
            tier = check_plan_workload_tier(_tier)

        _action = d.pop("action", UNSET)
        action: PlanWorkloadAction | Unset
        if isinstance(_action, Unset):
            action = UNSET
        else:
            action = check_plan_workload_action(_action)

        existing_app_id = d.pop("existing_app_id", UNSET)

        _detected_by = d.pop("detected_by", UNSET)
        detected_by: PlanDetectedBy | Unset
        if isinstance(_detected_by, Unset):
            detected_by = UNSET
        else:
            detected_by = PlanDetectedBy.from_dict(_detected_by)

        plan_workload = cls(
            name=name,
            root_dir=root_dir,
            command=command,
            ports=ports,
            public_url=public_url,
            public_auth_mode=public_auth_mode,
            app_slug=app_slug,
            platform_tenant_required=platform_tenant_required,
            visibility=visibility,
            access=access,
            dockerfile=dockerfile,
            image=image,
            image_source=image_source,
            image_healthcheck=image_healthcheck,
            image_process=image_process,
            build_target=build_target,
            build_args=build_args,
            go_command=go_command,
            secret_files=secret_files,
            config_files_sha256=config_files_sha256,
            hostname=hostname,
            extra_hosts=extra_hosts,
            ulimits=ulimits,
            container_options=container_options,
            resources=resources,
            depends_on=depends_on,
            depends_on_conditions=depends_on_conditions,
            uses=uses,
            release_command=release_command,
            release_command_source=release_command_source,
            service_binding_policy=service_binding_policy,
            service_reliability=service_reliability,
            service_binding_transport=service_binding_transport,
            preview_service_calls_policy=preview_service_calls_policy,
            app_protocol=app_protocol,
            streaming=streaming,
            wake_ahead=wake_ahead,
            allowed_service_callers=allowed_service_callers,
            allowed_service_call_scopes=allowed_service_call_scopes,
            class_=class_,
            schedule=schedule,
            env_keys=env_keys,
            required_env_keys=required_env_keys,
            unset_env_keys=unset_env_keys,
            unset_env_key_reasons=unset_env_key_reasons,
            source_hosts=source_hosts,
            imported_env_keys=imported_env_keys,
            source=source,
            tier=tier,
            action=action,
            existing_app_id=existing_app_id,
            detected_by=detected_by,
        )

        plan_workload.additional_properties = d
        return plan_workload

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
