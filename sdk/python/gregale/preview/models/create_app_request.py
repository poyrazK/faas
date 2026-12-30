from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar, cast
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.create_app_request_app_protocol import CreateAppRequestAppProtocol, check_create_app_request_app_protocol
from ..models.create_app_request_cpu_millicores import (
    CreateAppRequestCpuMillicores,
    check_create_app_request_cpu_millicores,
)
from ..models.create_app_request_crawler_policy import (
    CreateAppRequestCrawlerPolicy,
    check_create_app_request_crawler_policy,
)
from ..models.create_app_request_eviction_priority import (
    CreateAppRequestEvictionPriority,
    check_create_app_request_eviction_priority,
)
from ..models.create_app_request_execution_mode import (
    CreateAppRequestExecutionMode,
    check_create_app_request_execution_mode,
)
from ..models.create_app_request_issue_capture import (
    CreateAppRequestIssueCapture,
    check_create_app_request_issue_capture,
)
from ..models.create_app_request_managed_kind import CreateAppRequestManagedKind, check_create_app_request_managed_kind
from ..models.create_app_request_pause import CreateAppRequestPause, check_create_app_request_pause
from ..models.create_app_request_release_policy import (
    CreateAppRequestReleasePolicy,
    check_create_app_request_release_policy,
)
from ..models.create_app_request_restart_policy import (
    CreateAppRequestRestartPolicy,
    check_create_app_request_restart_policy,
)
from ..models.create_app_request_runtime import CreateAppRequestRuntime, check_create_app_request_runtime
from ..models.create_app_request_service_binding_policy import (
    CreateAppRequestServiceBindingPolicy,
    check_create_app_request_service_binding_policy,
)
from ..models.create_app_request_type import CreateAppRequestType, check_create_app_request_type
from ..models.create_app_request_visibility import CreateAppRequestVisibility, check_create_app_request_visibility
from ..models.resource_profile import ResourceProfile, check_resource_profile
from ..models.service_binding_transport import ServiceBindingTransport, check_service_binding_transport
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.after_restore_hook import AfterRestoreHook
    from ..models.before_checkpoint_hook import BeforeCheckpointHook
    from ..models.pre_auth_rate_limit_config import PreAuthRateLimitConfig
    from ..models.profiling_config import ProfilingConfig
    from ..models.retry_policy_dto import RetryPolicyDTO
    from ..models.service_caller_scopes import ServiceCallerScopes
    from ..models.service_reliability_policies import ServiceReliabilityPolicies
    from ..models.service_replicas import ServiceReplicas
    from ..models.tracing_config import TracingConfig
    from ..models.warmup_hook import WarmupHook
    from ..models.worker_scaling import WorkerScaling
    from ..models.workload_port import WorkloadPort


T = TypeVar("T", bound="CreateAppRequest")


@_attrs_define
class CreateAppRequest:
    """App creation payload: slug, type (app|function), runtime (required for function; must be omitted for app), RAM MB,
    max concurrency, idle timeout, and optional manifest.

    """

    slug: str
    """The tag- prefix is reserved for stable deployment-alias hostnames."""
    project_id: UUID | Unset = UNSET
    """Existing project in the selected workspace. Projects managed by a repository or an active release set
    require their project release workflow."""
    profiling: ProfilingConfig | Unset = UNSET
    """Opt-in sampled CPU profiling baked into each deployment."""
    tracing: TracingConfig | Unset = UNSET
    """Opt-in zero-config request tracing baked into each deployment. Managed runtimes export database, cache and
    HTTP client spans to the debugger without an API key or code changes; apps that configure their own OTel
    exporter are left untouched."""
    type_: CreateAppRequestType | Unset = UNSET
    managed_kind: CreateAppRequestManagedKind | Unset = UNSET
    """auth creates the app for Gregale Auth (gregale auth create). One such app per account runs outside the
    plan's deployed apps and deploys only with a ready auth database binding; a further one is created as a plain
    app. Requires Gregale Auth on the account."""
    visibility: CreateAppRequestVisibility | Unset = "public"
    """Ingress exposure for the new app. Choose internal to make it service-only; available on every plan."""
    allowed_service_callers: list[str] | Unset = UNSET
    """Standalone target-side service allowlist. Omit for same-account access; [] denies all. Names are normalized
    to lowercase, sorted, and deduplicated."""
    sandbox_caller_environments: list[str] | Unset = UNSET
    """Environments whose deployments accept private calls from sandbox sessions that name this app, such as
    production or staging. Omit or [] to accept none."""
    agent_caller_environments: list[str] | Unset = UNSET
    """Environments whose deployments accept private calls from the account's hosted agents that name this app.
    Omit or [] to accept none."""
    tenant_sandbox_caller_environments: list[str] | Unset = UNSET
    """Environments whose deployments accept private calls from platform tenants' sandbox sessions that name this
    app. Omit or [] to accept none."""
    sandbox_target_environments: list[str] | Unset = UNSET
    """Environments whose code may connect to sandbox sessions that let this app in with private.callers. Omit or
    [] to allow none."""
    allowed_service_call_scopes: ServiceCallerScopes | Unset = UNSET
    """Target-owned service authorization map from logical caller app name to allowed HTTP methods and path
    prefixes. When present, callers missing from the map are denied."""
    service_binding_targets: list[str] | Unset = UNSET
    """Standalone outbound target app slugs. Names are normalized, sorted, and deduplicated; the platform derives
    read-only binding keys and internal URLs, including the HTTPS canary companion and optional HTTPS-first
    canonical URL. Targets may be declared before they exist. Omit or [] for no bindings."""
    service_reliability: ServiceReliabilityPolicies | Unset = UNSET
    """Map of declared target service names to caller-owned reliability policies. Only names in this app's service
    bindings may appear."""
    service_binding_policy: CreateAppRequestServiceBindingPolicy | Unset = UNSET
    """Standalone caller authorization. Omit for legacy same-account reachability; declared permits only
    service_binding_targets."""
    service_binding_transport: ServiceBindingTransport | Unset = UNSET
    """Scheme used by the canonical GREGALE_SERVICE_<NAME>_URL environment variable. `https` selects the private
    `.internal` alias; `http` preserves the legacy `.svc.gregale` endpoint."""
    runtime: CreateAppRequestRuntime | Unset = UNSET
    ram_mb: int | Unset = UNSET
    vcpu: int | Unset = UNSET
    """Optional guest vCPU assertion. When supplied with ram_mb, the pair must match the plan shape: Free (128
    MB/2), Hobby (256 MB/2), Pro (512 MB/2), or Scale (1024 MB/4). Omit to use the plan default."""
    cpu_millicores: CreateAppRequestCpuMillicores | Unset = 1000
    """Sustained CPU allowance per instance. Omit for 1000 millicores."""
    resource_profile: ResourceProfile | Unset = UNSET
    """Named resource profile resolved to a stable memory and sustained CPU shape. Profiles use the existing cgroup
    and placement controls."""
    max_concurrency: int | Unset = UNSET
    idle_timeout_s: int | Unset = UNSET
    request_timeout_s: int | Unset = UNSET
    """Per-app request wall-clock timeout in seconds. 0 inherits the plan/type default; the current platform
    ceiling is 30 seconds."""
    function_concurrency: int | Unset = UNSET
    """Requests one Node or Python function worker may serve at once. Omitted, 0 or 1 keeps one request per worker;
    the plan's concurrency_per_vm bound caps it. Python runs sync handlers on threads."""
    execution_mode: CreateAppRequestExecutionMode | Unset = UNSET
    """Lifecycle contract for the app. Default is request; service/worker/job are plan-gated."""
    restart_policy: CreateAppRequestRestartPolicy | Unset = UNSET
    """Restart behavior for the workload. Omitted uses the execution-mode default."""
    after_restore: AfterRestoreHook | Unset = UNSET
    """Optional loopback callback that must succeed after snapshot restore, or after a frozen instance resumes,
    before the instance becomes ready."""
    before_checkpoint: BeforeCheckpointHook | Unset = UNSET
    """Optional loopback callback for new terminal init snapshots. A failure aborts capture. Enabling it disables
    warm snapshots; snapshot reuse skips the callback."""
    warmup: WarmupHook | Unset = UNSET
    """Path that primes a deployment's first init snapshot. Before that capture Gregale sends up to 20 GET requests
    (5 s at most) to it on the app's HTTP port; without it, the HTTP health check path is used. Priming never fails
    a deploy."""
    pause: CreateAppRequestPause | Unset = UNSET
    """When the platform may pause the app's VM: between_requests pauses it between requests and freezes it at the
    idle timeout, when_idle freezes it at the idle timeout, never parks it as before. Omitted uses the default:
    between_requests for functions, when_idle for request-mode apps. Worker, service and job execution modes accept
    only never."""
    issue_capture: CreateAppRequestIssueCapture | Unset = UNSET
    """Automatic issue capture: auto loads a small hook into Node and Python apps so that unhandled framework
    errors, and exceptions deliberately raised with a 5xx status, open Gregale Issues without code. Events carry the
    route pattern, status, request and trace IDs and the hosts the request called, never URLs, headers, bodies or
    user data. Needs a plan with Issues. Omitted, the platform decides; an app that never chose reports off."""
    startup_deadline_s: int | Unset = UNSET
    """Upper bound on time-to-ready in seconds. 0 uses the plan default."""
    stop_grace_period_s: int | Unset = UNSET
    """Upper bound on worker or service shutdown draining time in seconds before SIGKILL. 0 uses the mode/plan
    default."""
    stop_signal: str | Unset = UNSET
    """Signal sent to initiate graceful stop (e.g. SIGTERM, SIGINT, SIGQUIT, SIGHUP, SIGUSR1, SIGUSR2). Omitted
    defaults to SIGTERM."""
    max_retries: int | Unset = UNSET
    """Maximum consecutive restart attempts. 0 uses the plan default."""
    retry_policy: RetryPolicyDTO | Unset = UNSET
    """Wire shape for dispatch.RetryPolicy. max_attempts
    is a requested total-attempt count; zero inherits the applicable
    account plan and never means unlimited. Durable invocation
    producers materialize the effective plan-capped value, and the
    scheduler re-clamps it at dispatch time to account for later plan
    downgrades.
    """
    service_replicas: ServiceReplicas | Unset = UNSET
    """Per-deployment replica scaffold for execution_mode='service'. Replica count is bounded by ServiceReplicasMax
    per plan (Hobby 3, Pro 5, Scale 20), and desired must also fit the app's max_concurrency ceiling. min ≤ desired
    ≤ max must hold. Foundation here; rolling-deploy / rollback / image-digest pinning semantics land."""
    worker_replicas: WorkerScaling | Unset = UNSET
    """Queue-driven or custom-metric autoscaling policy for execution_mode='worker'. Supports scale-to-zero when
    min=0."""
    ports: list[WorkloadPort] | Unset = UNSET
    """App-owned listener declarations. Named TCP listeners are publicly routable at
    `<slug>--port-<name>.<domain>`; UDP listeners remain guest-only."""
    favicon: None | str | Unset = UNSET
    """Create-time base64-encoded favicon for the gateway edge answer; the decoded payload is capped at 32 KiB."""
    robots_txt: None | str | Unset = UNSET
    """Create-time per-app robots.txt body; empty uses the platform allow-all default."""
    head_wakes: bool | Unset = False
    """Create-time opt-in to waking a parked app for HEAD / instead of receiving the cached edge answer."""
    crawler_policy: CreateAppRequestCrawlerPolicy | Unset = "wake"
    """Policy for known monitor/crawler requests: wake the app, serve only a fresh edge cache hit, or suppress the
    wake."""
    pre_auth_rate_limit: PreAuthRateLimitConfig | Unset = UNSET
    """Optional per-source gateway limit evaluated before consumer-key lookup, JWT verification, and VM wake. App-
    wide and failed-response budgets are replica-local; exact routes can opt into shared request budgets. Observe
    mode records threshold crossings without rejecting requests."""
    health_path: str | Unset = "/healthz"
    """Monitor-facing health path. Empty/omitted uses /healthz."""
    health_path_wakes: bool | Unset = False
    """Allow health probes to wake the app. Pro/Scale only; omitted uses the non-waking edge answer."""
    session_affinity: bool | Unset = False
    """Enable best-effort cookie-based routing to the same running instance. Omitted uses false."""
    version_affinity_cookie: str | Unset = UNSET
    """Use a stable, non-secret browser cookie for rollout affinity. Omit to disable."""
    version_affinity_managed_cookie: bool | Unset = False
    """Issue an opaque, host-only browser cookie for rollout affinity. Mutually exclusive with
    version_affinity_cookie; omitted uses false."""
    revision_pin_ttl_seconds: int | Unset = 0
    """Maximum lifetime of a superseded deployment for revision-pinned requests; zero disables pinning."""
    release_policy: CreateAppRequestReleasePolicy | Unset = UNSET
    """Default rollout for production releases that name no rollout policy. Omit for safe."""
    release_probe_paths: list[str] | Unset = UNSET
    """Up to 3 concrete GET paths the default rollout probe checks instead of /."""
    streaming_enabled: bool | Unset = UNSET
    """Per-app streaming flag. Omitted at create-time → the API applies the plan default."""
    websocket_enabled: bool | Unset = UNSET
    """Per-app raw-bytes Upgrade bridge flag. Omitted → the API applies the plan default; PATCH-true on Free is
    rejected by the API with 403 plan_websocket_not_allowed."""
    route_metrics_enabled: bool | Unset = UNSET
    """Per-app per-route observability flag. Omitted → the API applies the plan default (Free = false;
    Hobby/Pro/Scale = true). PATCH-true on Free is rejected by the API with 403 plan_route_metrics_not_allowed."""
    maintenance_mode: bool | Unset = UNSET
    """Coarse per-app maintenance toggle. Omitted → the API applies the default (false). Free-tier allowed; no plan
    gate. Flipping this on at create time pins the app for maintenance from the first request."""
    app_protocol: CreateAppRequestAppProtocol | Unset = UNSET
    """Per-app wire-protocol selector. Closed set {http1, http2, grpc}. Omit to use the per-plan default ('http1');
    set explicitly to opt in to http2 or grpc. Free customers POSTing 'grpc' are rejected with 403
    plan_app_protocol_grpc_not_allowed."""
    warm_snapshot_enabled: bool | Unset = UNSET
    """Per-app two-tier snapshot flag. Omitted at create-time → the API applies the plan default. Free/Hobby PATCH-
    true is rejected."""
    warm_snapshot_min_requests: int | Unset = UNSET
    """Optional create-time override for the warm-tier request-count threshold. Range [1, 100]. Omitted → the API
    applies the plan default."""
    warm_snapshot_min_ms: int | Unset = UNSET
    """Optional create-time override for the warm-tier time-since-first-ready threshold, milliseconds. Range [100,
    60000]. Omitted → the API applies the plan default."""
    warm_pool_size: int | Unset = UNSET
    """Desired paused warm-pool size. Omit for the default of zero; non-zero values require Hobby+ and may not
    exceed max_concurrency."""
    eviction_priority: CreateAppRequestEvictionPriority | Unset = UNSET
    """Per-app eviction tier. 'best_effort' (default) keeps the pre-#475 LRU-by-last_request_at reaper behaviour;
    'reserved' protects the app from cross-account RAM-pressure eviction. Omitted at create-time → the API applies
    the schema default 'best_effort'."""
    overflow_node: str | Unset = UNSET
    """Per-app preferred spill target for cross-node pressure rebalance. Wire form is compute_nodes.name (resolved
    server-side). Omitted → no preference; empty string at create-time is rejected with 422 invalid_overflow_node
    because the column starts NULL and there is no 'clear' path at create-time."""
    require_authn: bool | Unset = UNSET
    """Per-deployment token-gate flag. Omitted at create-time → the API applies the plan default (false). Pro/Scale
    only."""
    platform_tenant_required: bool | Unset = UNSET
    """Require verified platform tenant identity on app traffic from creation. Omitted or false leaves the policy
    disabled. Available on Hobby and above."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        slug = self.slug

        project_id: str | Unset = UNSET
        if not isinstance(self.project_id, Unset):
            project_id = str(self.project_id)

        profiling: dict[str, Any] | Unset = UNSET
        if not isinstance(self.profiling, Unset):
            profiling = self.profiling.to_dict()

        tracing: dict[str, Any] | Unset = UNSET
        if not isinstance(self.tracing, Unset):
            tracing = self.tracing.to_dict()

        type_: str | Unset = UNSET
        if not isinstance(self.type_, Unset):
            type_ = self.type_

        managed_kind: str | Unset = UNSET
        if not isinstance(self.managed_kind, Unset):
            managed_kind = self.managed_kind

        visibility: str | Unset = UNSET
        if not isinstance(self.visibility, Unset):
            visibility = self.visibility

        allowed_service_callers: list[str] | Unset = UNSET
        if not isinstance(self.allowed_service_callers, Unset):
            allowed_service_callers = self.allowed_service_callers

        sandbox_caller_environments: list[str] | Unset = UNSET
        if not isinstance(self.sandbox_caller_environments, Unset):
            sandbox_caller_environments = self.sandbox_caller_environments

        agent_caller_environments: list[str] | Unset = UNSET
        if not isinstance(self.agent_caller_environments, Unset):
            agent_caller_environments = self.agent_caller_environments

        tenant_sandbox_caller_environments: list[str] | Unset = UNSET
        if not isinstance(self.tenant_sandbox_caller_environments, Unset):
            tenant_sandbox_caller_environments = self.tenant_sandbox_caller_environments

        sandbox_target_environments: list[str] | Unset = UNSET
        if not isinstance(self.sandbox_target_environments, Unset):
            sandbox_target_environments = self.sandbox_target_environments

        allowed_service_call_scopes: dict[str, Any] | Unset = UNSET
        if not isinstance(self.allowed_service_call_scopes, Unset):
            allowed_service_call_scopes = self.allowed_service_call_scopes.to_dict()

        service_binding_targets: list[str] | Unset = UNSET
        if not isinstance(self.service_binding_targets, Unset):
            service_binding_targets = self.service_binding_targets

        service_reliability: dict[str, Any] | Unset = UNSET
        if not isinstance(self.service_reliability, Unset):
            service_reliability = self.service_reliability.to_dict()

        service_binding_policy: str | Unset = UNSET
        if not isinstance(self.service_binding_policy, Unset):
            service_binding_policy = self.service_binding_policy

        service_binding_transport: str | Unset = UNSET
        if not isinstance(self.service_binding_transport, Unset):
            service_binding_transport = self.service_binding_transport

        runtime: str | Unset = UNSET
        if not isinstance(self.runtime, Unset):
            runtime = self.runtime

        ram_mb = self.ram_mb

        vcpu = self.vcpu

        cpu_millicores: int | Unset = UNSET
        if not isinstance(self.cpu_millicores, Unset):
            cpu_millicores = self.cpu_millicores

        resource_profile: str | Unset = UNSET
        if not isinstance(self.resource_profile, Unset):
            resource_profile = self.resource_profile

        max_concurrency = self.max_concurrency

        idle_timeout_s = self.idle_timeout_s

        request_timeout_s = self.request_timeout_s

        function_concurrency = self.function_concurrency

        execution_mode: str | Unset = UNSET
        if not isinstance(self.execution_mode, Unset):
            execution_mode = self.execution_mode

        restart_policy: str | Unset = UNSET
        if not isinstance(self.restart_policy, Unset):
            restart_policy = self.restart_policy

        after_restore: dict[str, Any] | Unset = UNSET
        if not isinstance(self.after_restore, Unset):
            after_restore = self.after_restore.to_dict()

        before_checkpoint: dict[str, Any] | Unset = UNSET
        if not isinstance(self.before_checkpoint, Unset):
            before_checkpoint = self.before_checkpoint.to_dict()

        warmup: dict[str, Any] | Unset = UNSET
        if not isinstance(self.warmup, Unset):
            warmup = self.warmup.to_dict()

        pause: str | Unset = UNSET
        if not isinstance(self.pause, Unset):
            pause = self.pause

        issue_capture: str | Unset = UNSET
        if not isinstance(self.issue_capture, Unset):
            issue_capture = self.issue_capture

        startup_deadline_s = self.startup_deadline_s

        stop_grace_period_s = self.stop_grace_period_s

        stop_signal = self.stop_signal

        max_retries = self.max_retries

        retry_policy: dict[str, Any] | Unset = UNSET
        if not isinstance(self.retry_policy, Unset):
            retry_policy = self.retry_policy.to_dict()

        service_replicas: dict[str, Any] | Unset = UNSET
        if not isinstance(self.service_replicas, Unset):
            service_replicas = self.service_replicas.to_dict()

        worker_replicas: dict[str, Any] | Unset = UNSET
        if not isinstance(self.worker_replicas, Unset):
            worker_replicas = self.worker_replicas.to_dict()

        ports: list[dict[str, Any]] | Unset = UNSET
        if not isinstance(self.ports, Unset):
            ports = []
            for ports_item_data in self.ports:
                ports_item = ports_item_data.to_dict()
                ports.append(ports_item)

        favicon: None | str | Unset
        if isinstance(self.favicon, Unset):
            favicon = UNSET
        else:
            favicon = self.favicon

        robots_txt: None | str | Unset
        if isinstance(self.robots_txt, Unset):
            robots_txt = UNSET
        else:
            robots_txt = self.robots_txt

        head_wakes = self.head_wakes

        crawler_policy: str | Unset = UNSET
        if not isinstance(self.crawler_policy, Unset):
            crawler_policy = self.crawler_policy

        pre_auth_rate_limit: dict[str, Any] | Unset = UNSET
        if not isinstance(self.pre_auth_rate_limit, Unset):
            pre_auth_rate_limit = self.pre_auth_rate_limit.to_dict()

        health_path = self.health_path

        health_path_wakes = self.health_path_wakes

        session_affinity = self.session_affinity

        version_affinity_cookie = self.version_affinity_cookie

        version_affinity_managed_cookie = self.version_affinity_managed_cookie

        revision_pin_ttl_seconds = self.revision_pin_ttl_seconds

        release_policy: str | Unset = UNSET
        if not isinstance(self.release_policy, Unset):
            release_policy = self.release_policy

        release_probe_paths: list[str] | Unset = UNSET
        if not isinstance(self.release_probe_paths, Unset):
            release_probe_paths = self.release_probe_paths

        streaming_enabled = self.streaming_enabled

        websocket_enabled = self.websocket_enabled

        route_metrics_enabled = self.route_metrics_enabled

        maintenance_mode = self.maintenance_mode

        app_protocol: str | Unset = UNSET
        if not isinstance(self.app_protocol, Unset):
            app_protocol = self.app_protocol

        warm_snapshot_enabled = self.warm_snapshot_enabled

        warm_snapshot_min_requests = self.warm_snapshot_min_requests

        warm_snapshot_min_ms = self.warm_snapshot_min_ms

        warm_pool_size = self.warm_pool_size

        eviction_priority: str | Unset = UNSET
        if not isinstance(self.eviction_priority, Unset):
            eviction_priority = self.eviction_priority

        overflow_node = self.overflow_node

        require_authn = self.require_authn

        platform_tenant_required = self.platform_tenant_required

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "slug": slug,
            }
        )
        if project_id is not UNSET:
            field_dict["project_id"] = project_id
        if profiling is not UNSET:
            field_dict["profiling"] = profiling
        if tracing is not UNSET:
            field_dict["tracing"] = tracing
        if type_ is not UNSET:
            field_dict["type"] = type_
        if managed_kind is not UNSET:
            field_dict["managed_kind"] = managed_kind
        if visibility is not UNSET:
            field_dict["visibility"] = visibility
        if allowed_service_callers is not UNSET:
            field_dict["allowed_service_callers"] = allowed_service_callers
        if sandbox_caller_environments is not UNSET:
            field_dict["sandbox_caller_environments"] = sandbox_caller_environments
        if agent_caller_environments is not UNSET:
            field_dict["agent_caller_environments"] = agent_caller_environments
        if tenant_sandbox_caller_environments is not UNSET:
            field_dict["tenant_sandbox_caller_environments"] = tenant_sandbox_caller_environments
        if sandbox_target_environments is not UNSET:
            field_dict["sandbox_target_environments"] = sandbox_target_environments
        if allowed_service_call_scopes is not UNSET:
            field_dict["allowed_service_call_scopes"] = allowed_service_call_scopes
        if service_binding_targets is not UNSET:
            field_dict["service_binding_targets"] = service_binding_targets
        if service_reliability is not UNSET:
            field_dict["service_reliability"] = service_reliability
        if service_binding_policy is not UNSET:
            field_dict["service_binding_policy"] = service_binding_policy
        if service_binding_transport is not UNSET:
            field_dict["service_binding_transport"] = service_binding_transport
        if runtime is not UNSET:
            field_dict["runtime"] = runtime
        if ram_mb is not UNSET:
            field_dict["ram_mb"] = ram_mb
        if vcpu is not UNSET:
            field_dict["vcpu"] = vcpu
        if cpu_millicores is not UNSET:
            field_dict["cpu_millicores"] = cpu_millicores
        if resource_profile is not UNSET:
            field_dict["resource_profile"] = resource_profile
        if max_concurrency is not UNSET:
            field_dict["max_concurrency"] = max_concurrency
        if idle_timeout_s is not UNSET:
            field_dict["idle_timeout_s"] = idle_timeout_s
        if request_timeout_s is not UNSET:
            field_dict["request_timeout_s"] = request_timeout_s
        if function_concurrency is not UNSET:
            field_dict["function_concurrency"] = function_concurrency
        if execution_mode is not UNSET:
            field_dict["execution_mode"] = execution_mode
        if restart_policy is not UNSET:
            field_dict["restart_policy"] = restart_policy
        if after_restore is not UNSET:
            field_dict["after_restore"] = after_restore
        if before_checkpoint is not UNSET:
            field_dict["before_checkpoint"] = before_checkpoint
        if warmup is not UNSET:
            field_dict["warmup"] = warmup
        if pause is not UNSET:
            field_dict["pause"] = pause
        if issue_capture is not UNSET:
            field_dict["issue_capture"] = issue_capture
        if startup_deadline_s is not UNSET:
            field_dict["startup_deadline_s"] = startup_deadline_s
        if stop_grace_period_s is not UNSET:
            field_dict["stop_grace_period_s"] = stop_grace_period_s
        if stop_signal is not UNSET:
            field_dict["stop_signal"] = stop_signal
        if max_retries is not UNSET:
            field_dict["max_retries"] = max_retries
        if retry_policy is not UNSET:
            field_dict["retry_policy"] = retry_policy
        if service_replicas is not UNSET:
            field_dict["service_replicas"] = service_replicas
        if worker_replicas is not UNSET:
            field_dict["worker_replicas"] = worker_replicas
        if ports is not UNSET:
            field_dict["ports"] = ports
        if favicon is not UNSET:
            field_dict["favicon"] = favicon
        if robots_txt is not UNSET:
            field_dict["robots_txt"] = robots_txt
        if head_wakes is not UNSET:
            field_dict["head_wakes"] = head_wakes
        if crawler_policy is not UNSET:
            field_dict["crawler_policy"] = crawler_policy
        if pre_auth_rate_limit is not UNSET:
            field_dict["pre_auth_rate_limit"] = pre_auth_rate_limit
        if health_path is not UNSET:
            field_dict["health_path"] = health_path
        if health_path_wakes is not UNSET:
            field_dict["health_path_wakes"] = health_path_wakes
        if session_affinity is not UNSET:
            field_dict["session_affinity"] = session_affinity
        if version_affinity_cookie is not UNSET:
            field_dict["version_affinity_cookie"] = version_affinity_cookie
        if version_affinity_managed_cookie is not UNSET:
            field_dict["version_affinity_managed_cookie"] = version_affinity_managed_cookie
        if revision_pin_ttl_seconds is not UNSET:
            field_dict["revision_pin_ttl_seconds"] = revision_pin_ttl_seconds
        if release_policy is not UNSET:
            field_dict["release_policy"] = release_policy
        if release_probe_paths is not UNSET:
            field_dict["release_probe_paths"] = release_probe_paths
        if streaming_enabled is not UNSET:
            field_dict["streaming_enabled"] = streaming_enabled
        if websocket_enabled is not UNSET:
            field_dict["websocket_enabled"] = websocket_enabled
        if route_metrics_enabled is not UNSET:
            field_dict["route_metrics_enabled"] = route_metrics_enabled
        if maintenance_mode is not UNSET:
            field_dict["maintenance_mode"] = maintenance_mode
        if app_protocol is not UNSET:
            field_dict["app_protocol"] = app_protocol
        if warm_snapshot_enabled is not UNSET:
            field_dict["warm_snapshot_enabled"] = warm_snapshot_enabled
        if warm_snapshot_min_requests is not UNSET:
            field_dict["warm_snapshot_min_requests"] = warm_snapshot_min_requests
        if warm_snapshot_min_ms is not UNSET:
            field_dict["warm_snapshot_min_ms"] = warm_snapshot_min_ms
        if warm_pool_size is not UNSET:
            field_dict["warm_pool_size"] = warm_pool_size
        if eviction_priority is not UNSET:
            field_dict["eviction_priority"] = eviction_priority
        if overflow_node is not UNSET:
            field_dict["overflow_node"] = overflow_node
        if require_authn is not UNSET:
            field_dict["require_authn"] = require_authn
        if platform_tenant_required is not UNSET:
            field_dict["platform_tenant_required"] = platform_tenant_required

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.after_restore_hook import AfterRestoreHook
        from ..models.before_checkpoint_hook import BeforeCheckpointHook
        from ..models.pre_auth_rate_limit_config import PreAuthRateLimitConfig
        from ..models.profiling_config import ProfilingConfig
        from ..models.retry_policy_dto import RetryPolicyDTO
        from ..models.service_caller_scopes import ServiceCallerScopes
        from ..models.service_reliability_policies import ServiceReliabilityPolicies
        from ..models.service_replicas import ServiceReplicas
        from ..models.tracing_config import TracingConfig
        from ..models.warmup_hook import WarmupHook
        from ..models.worker_scaling import WorkerScaling
        from ..models.workload_port import WorkloadPort

        d = dict(src_dict)
        slug = d.pop("slug")

        _project_id = d.pop("project_id", UNSET)
        project_id: UUID | Unset
        if isinstance(_project_id, Unset):
            project_id = UNSET
        else:
            project_id = UUID(_project_id)

        _profiling = d.pop("profiling", UNSET)
        profiling: ProfilingConfig | Unset
        if isinstance(_profiling, Unset):
            profiling = UNSET
        else:
            profiling = ProfilingConfig.from_dict(_profiling)

        _tracing = d.pop("tracing", UNSET)
        tracing: TracingConfig | Unset
        if isinstance(_tracing, Unset):
            tracing = UNSET
        else:
            tracing = TracingConfig.from_dict(_tracing)

        _type_ = d.pop("type", UNSET)
        type_: CreateAppRequestType | Unset
        if isinstance(_type_, Unset):
            type_ = UNSET
        else:
            type_ = check_create_app_request_type(_type_)

        _managed_kind = d.pop("managed_kind", UNSET)
        managed_kind: CreateAppRequestManagedKind | Unset
        if isinstance(_managed_kind, Unset):
            managed_kind = UNSET
        else:
            managed_kind = check_create_app_request_managed_kind(_managed_kind)

        _visibility = d.pop("visibility", UNSET)
        visibility: CreateAppRequestVisibility | Unset
        if isinstance(_visibility, Unset):
            visibility = UNSET
        else:
            visibility = check_create_app_request_visibility(_visibility)

        allowed_service_callers = cast(list[str], d.pop("allowed_service_callers", UNSET))

        sandbox_caller_environments = cast(list[str], d.pop("sandbox_caller_environments", UNSET))

        agent_caller_environments = cast(list[str], d.pop("agent_caller_environments", UNSET))

        tenant_sandbox_caller_environments = cast(list[str], d.pop("tenant_sandbox_caller_environments", UNSET))

        sandbox_target_environments = cast(list[str], d.pop("sandbox_target_environments", UNSET))

        _allowed_service_call_scopes = d.pop("allowed_service_call_scopes", UNSET)
        allowed_service_call_scopes: ServiceCallerScopes | Unset
        if isinstance(_allowed_service_call_scopes, Unset):
            allowed_service_call_scopes = UNSET
        else:
            allowed_service_call_scopes = ServiceCallerScopes.from_dict(_allowed_service_call_scopes)

        service_binding_targets = cast(list[str], d.pop("service_binding_targets", UNSET))

        _service_reliability = d.pop("service_reliability", UNSET)
        service_reliability: ServiceReliabilityPolicies | Unset
        if isinstance(_service_reliability, Unset):
            service_reliability = UNSET
        else:
            service_reliability = ServiceReliabilityPolicies.from_dict(_service_reliability)

        _service_binding_policy = d.pop("service_binding_policy", UNSET)
        service_binding_policy: CreateAppRequestServiceBindingPolicy | Unset
        if isinstance(_service_binding_policy, Unset):
            service_binding_policy = UNSET
        else:
            service_binding_policy = check_create_app_request_service_binding_policy(_service_binding_policy)

        _service_binding_transport = d.pop("service_binding_transport", UNSET)
        service_binding_transport: ServiceBindingTransport | Unset
        if isinstance(_service_binding_transport, Unset):
            service_binding_transport = UNSET
        else:
            service_binding_transport = check_service_binding_transport(_service_binding_transport)

        _runtime = d.pop("runtime", UNSET)
        runtime: CreateAppRequestRuntime | Unset
        if isinstance(_runtime, Unset):
            runtime = UNSET
        else:
            runtime = check_create_app_request_runtime(_runtime)

        ram_mb = d.pop("ram_mb", UNSET)

        vcpu = d.pop("vcpu", UNSET)

        _cpu_millicores = d.pop("cpu_millicores", UNSET)
        cpu_millicores: CreateAppRequestCpuMillicores | Unset
        if isinstance(_cpu_millicores, Unset):
            cpu_millicores = UNSET
        else:
            cpu_millicores = check_create_app_request_cpu_millicores(_cpu_millicores)

        _resource_profile = d.pop("resource_profile", UNSET)
        resource_profile: ResourceProfile | Unset
        if isinstance(_resource_profile, Unset):
            resource_profile = UNSET
        else:
            resource_profile = check_resource_profile(_resource_profile)

        max_concurrency = d.pop("max_concurrency", UNSET)

        idle_timeout_s = d.pop("idle_timeout_s", UNSET)

        request_timeout_s = d.pop("request_timeout_s", UNSET)

        function_concurrency = d.pop("function_concurrency", UNSET)

        _execution_mode = d.pop("execution_mode", UNSET)
        execution_mode: CreateAppRequestExecutionMode | Unset
        if isinstance(_execution_mode, Unset):
            execution_mode = UNSET
        else:
            execution_mode = check_create_app_request_execution_mode(_execution_mode)

        _restart_policy = d.pop("restart_policy", UNSET)
        restart_policy: CreateAppRequestRestartPolicy | Unset
        if isinstance(_restart_policy, Unset):
            restart_policy = UNSET
        else:
            restart_policy = check_create_app_request_restart_policy(_restart_policy)

        _after_restore = d.pop("after_restore", UNSET)
        after_restore: AfterRestoreHook | Unset
        if isinstance(_after_restore, Unset):
            after_restore = UNSET
        else:
            after_restore = AfterRestoreHook.from_dict(_after_restore)

        _before_checkpoint = d.pop("before_checkpoint", UNSET)
        before_checkpoint: BeforeCheckpointHook | Unset
        if isinstance(_before_checkpoint, Unset):
            before_checkpoint = UNSET
        else:
            before_checkpoint = BeforeCheckpointHook.from_dict(_before_checkpoint)

        _warmup = d.pop("warmup", UNSET)
        warmup: WarmupHook | Unset
        if isinstance(_warmup, Unset):
            warmup = UNSET
        else:
            warmup = WarmupHook.from_dict(_warmup)

        _pause = d.pop("pause", UNSET)
        pause: CreateAppRequestPause | Unset
        if isinstance(_pause, Unset):
            pause = UNSET
        else:
            pause = check_create_app_request_pause(_pause)

        _issue_capture = d.pop("issue_capture", UNSET)
        issue_capture: CreateAppRequestIssueCapture | Unset
        if isinstance(_issue_capture, Unset):
            issue_capture = UNSET
        else:
            issue_capture = check_create_app_request_issue_capture(_issue_capture)

        startup_deadline_s = d.pop("startup_deadline_s", UNSET)

        stop_grace_period_s = d.pop("stop_grace_period_s", UNSET)

        stop_signal = d.pop("stop_signal", UNSET)

        max_retries = d.pop("max_retries", UNSET)

        _retry_policy = d.pop("retry_policy", UNSET)
        retry_policy: RetryPolicyDTO | Unset
        if isinstance(_retry_policy, Unset):
            retry_policy = UNSET
        else:
            retry_policy = RetryPolicyDTO.from_dict(_retry_policy)

        _service_replicas = d.pop("service_replicas", UNSET)
        service_replicas: ServiceReplicas | Unset
        if isinstance(_service_replicas, Unset):
            service_replicas = UNSET
        else:
            service_replicas = ServiceReplicas.from_dict(_service_replicas)

        _worker_replicas = d.pop("worker_replicas", UNSET)
        worker_replicas: WorkerScaling | Unset
        if isinstance(_worker_replicas, Unset):
            worker_replicas = UNSET
        else:
            worker_replicas = WorkerScaling.from_dict(_worker_replicas)

        _ports = d.pop("ports", UNSET)
        ports: list[WorkloadPort] | Unset = UNSET
        if _ports is not UNSET:
            ports = []
            for ports_item_data in _ports:
                ports_item = WorkloadPort.from_dict(ports_item_data)

                ports.append(ports_item)

        def _parse_favicon(data: object) -> None | str | Unset:
            if data is None:
                return data
            if isinstance(data, Unset):
                return data
            return cast(None | str | Unset, data)

        favicon = _parse_favicon(d.pop("favicon", UNSET))

        def _parse_robots_txt(data: object) -> None | str | Unset:
            if data is None:
                return data
            if isinstance(data, Unset):
                return data
            return cast(None | str | Unset, data)

        robots_txt = _parse_robots_txt(d.pop("robots_txt", UNSET))

        head_wakes = d.pop("head_wakes", UNSET)

        _crawler_policy = d.pop("crawler_policy", UNSET)
        crawler_policy: CreateAppRequestCrawlerPolicy | Unset
        if isinstance(_crawler_policy, Unset):
            crawler_policy = UNSET
        else:
            crawler_policy = check_create_app_request_crawler_policy(_crawler_policy)

        _pre_auth_rate_limit = d.pop("pre_auth_rate_limit", UNSET)
        pre_auth_rate_limit: PreAuthRateLimitConfig | Unset
        if isinstance(_pre_auth_rate_limit, Unset):
            pre_auth_rate_limit = UNSET
        else:
            pre_auth_rate_limit = PreAuthRateLimitConfig.from_dict(_pre_auth_rate_limit)

        health_path = d.pop("health_path", UNSET)

        health_path_wakes = d.pop("health_path_wakes", UNSET)

        session_affinity = d.pop("session_affinity", UNSET)

        version_affinity_cookie = d.pop("version_affinity_cookie", UNSET)

        version_affinity_managed_cookie = d.pop("version_affinity_managed_cookie", UNSET)

        revision_pin_ttl_seconds = d.pop("revision_pin_ttl_seconds", UNSET)

        _release_policy = d.pop("release_policy", UNSET)
        release_policy: CreateAppRequestReleasePolicy | Unset
        if isinstance(_release_policy, Unset):
            release_policy = UNSET
        else:
            release_policy = check_create_app_request_release_policy(_release_policy)

        release_probe_paths = cast(list[str], d.pop("release_probe_paths", UNSET))

        streaming_enabled = d.pop("streaming_enabled", UNSET)

        websocket_enabled = d.pop("websocket_enabled", UNSET)

        route_metrics_enabled = d.pop("route_metrics_enabled", UNSET)

        maintenance_mode = d.pop("maintenance_mode", UNSET)

        _app_protocol = d.pop("app_protocol", UNSET)
        app_protocol: CreateAppRequestAppProtocol | Unset
        if isinstance(_app_protocol, Unset):
            app_protocol = UNSET
        else:
            app_protocol = check_create_app_request_app_protocol(_app_protocol)

        warm_snapshot_enabled = d.pop("warm_snapshot_enabled", UNSET)

        warm_snapshot_min_requests = d.pop("warm_snapshot_min_requests", UNSET)

        warm_snapshot_min_ms = d.pop("warm_snapshot_min_ms", UNSET)

        warm_pool_size = d.pop("warm_pool_size", UNSET)

        _eviction_priority = d.pop("eviction_priority", UNSET)
        eviction_priority: CreateAppRequestEvictionPriority | Unset
        if isinstance(_eviction_priority, Unset):
            eviction_priority = UNSET
        else:
            eviction_priority = check_create_app_request_eviction_priority(_eviction_priority)

        overflow_node = d.pop("overflow_node", UNSET)

        require_authn = d.pop("require_authn", UNSET)

        platform_tenant_required = d.pop("platform_tenant_required", UNSET)

        create_app_request = cls(
            slug=slug,
            project_id=project_id,
            profiling=profiling,
            tracing=tracing,
            type_=type_,
            managed_kind=managed_kind,
            visibility=visibility,
            allowed_service_callers=allowed_service_callers,
            sandbox_caller_environments=sandbox_caller_environments,
            agent_caller_environments=agent_caller_environments,
            tenant_sandbox_caller_environments=tenant_sandbox_caller_environments,
            sandbox_target_environments=sandbox_target_environments,
            allowed_service_call_scopes=allowed_service_call_scopes,
            service_binding_targets=service_binding_targets,
            service_reliability=service_reliability,
            service_binding_policy=service_binding_policy,
            service_binding_transport=service_binding_transport,
            runtime=runtime,
            ram_mb=ram_mb,
            vcpu=vcpu,
            cpu_millicores=cpu_millicores,
            resource_profile=resource_profile,
            max_concurrency=max_concurrency,
            idle_timeout_s=idle_timeout_s,
            request_timeout_s=request_timeout_s,
            function_concurrency=function_concurrency,
            execution_mode=execution_mode,
            restart_policy=restart_policy,
            after_restore=after_restore,
            before_checkpoint=before_checkpoint,
            warmup=warmup,
            pause=pause,
            issue_capture=issue_capture,
            startup_deadline_s=startup_deadline_s,
            stop_grace_period_s=stop_grace_period_s,
            stop_signal=stop_signal,
            max_retries=max_retries,
            retry_policy=retry_policy,
            service_replicas=service_replicas,
            worker_replicas=worker_replicas,
            ports=ports,
            favicon=favicon,
            robots_txt=robots_txt,
            head_wakes=head_wakes,
            crawler_policy=crawler_policy,
            pre_auth_rate_limit=pre_auth_rate_limit,
            health_path=health_path,
            health_path_wakes=health_path_wakes,
            session_affinity=session_affinity,
            version_affinity_cookie=version_affinity_cookie,
            version_affinity_managed_cookie=version_affinity_managed_cookie,
            revision_pin_ttl_seconds=revision_pin_ttl_seconds,
            release_policy=release_policy,
            release_probe_paths=release_probe_paths,
            streaming_enabled=streaming_enabled,
            websocket_enabled=websocket_enabled,
            route_metrics_enabled=route_metrics_enabled,
            maintenance_mode=maintenance_mode,
            app_protocol=app_protocol,
            warm_snapshot_enabled=warm_snapshot_enabled,
            warm_snapshot_min_requests=warm_snapshot_min_requests,
            warm_snapshot_min_ms=warm_snapshot_min_ms,
            warm_pool_size=warm_pool_size,
            eviction_priority=eviction_priority,
            overflow_node=overflow_node,
            require_authn=require_authn,
            platform_tenant_required=platform_tenant_required,
        )

        create_app_request.additional_properties = d
        return create_app_request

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
