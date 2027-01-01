from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar, cast

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.source_ref_deploy_request_format import (
    SourceRefDeployRequestFormat,
    check_source_ref_deploy_request_format,
)
from ..models.source_ref_deploy_request_native_rollout import (
    SourceRefDeployRequestNativeRollout,
    check_source_ref_deploy_request_native_rollout,
)
from ..models.source_ref_deploy_request_tag import SourceRefDeployRequestTag, check_source_ref_deploy_request_tag
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.canary_preset_spec import CanaryPresetSpec
    from ..models.deployment_healthcheck import DeploymentHealthcheck
    from ..models.source_review_response import SourceReviewResponse


T = TypeVar("T", bound="SourceRefDeployRequest")


@_attrs_define
class SourceRefDeployRequest:
    """JSON body for POST /v1/apps/{slug}/deployments/source-ref. The headless CI deploy
    path: `repo` resolves to an install-token-bound fetch, `ref` is
    the customer's chosen input (branch / tag / SHA — server
    resolves to a 40-char SHA before stamping the deployment row).

    """

    repo: str
    """GitHub owner/name slug, e.g. `onebox-faas/hello`."""
    ref: str
    """Commit ref — 40-char SHA, branch, or tag. api.github.com
    /repos/<repo>/commits/<ref> resolves branch / tag inputs
    to a pinned SHA before the tarball fetch starts. The wire
    shape pins to the resolved 40-char SHA (server override;
    caller's `ref` is preserved on the `deploy.source_ref`
    audit row for traceability).
    """
    native_rollout: SourceRefDeployRequestNativeRollout | Unset = UNSET
    """Reviewed native service handoff or worker generation activation. Requires expected_source, omitted traffic,
    an unprotected target and matching workload mode."""
    expected_source: SourceReviewResponse | Unset = UNSET
    """Resolved repository identity and immutable commit bound to a release review."""
    healthcheck: DeploymentHealthcheck | Unset = UNSET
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
    source_branch: str | Unset = UNSET
    """Optional branch provenance for a request whose `ref` is a full
    commit SHA. The server verifies this branch still points at the
    fetched commit, then rechecks it immediately before promotion.
    GitHub Actions push deployments use this to keep their immutable
    event SHA from becoming stale during a long build. Omit for an
    explicit pinned deployment or a tag.
    """
    stage_verification_path: str | Unset = UNSET
    """App-relative GET path that must return HTTP 2xx from the exact candidate before it is ready. Requires
    reviewed zero-traffic staging of the bound production branch."""
    stage_github_check: str | Unset = UNSET
    """Exact GitHub Actions workflow path and job display name in .github/workflows/FILE.yml:JOB format. Requires
    stage_verification_path."""
    stage_deployment_check: str | Unset = UNSET
    """GitHub Actions workflow and job in .github/workflows/FILE.yml:JOB format. Binds the job's run and temporary
    access to the staged deployment. Requires stage_verification_path and is mutually exclusive with
    stage_github_check."""
    stage_browser_check_spec: str | Unset = UNSET
    """Repository-relative Playwright spec that must pass on the exact candidate before it takes traffic. Requires
    stage_verification_path."""
    stage_verification_workflow: bool | Unset = UNSET
    """Opt in to a GitHub deployment status after this release passes exact production verification. Requires
    stage_verification_path."""
    format_: SourceRefDeployRequestFormat | Unset = "tarball"
    """Forward-compat field. only supports `tarball`."""
    environment: str | Unset = UNSET
    """Registered project environment to target for this source-ref deployment."""
    no_triggers: bool | Unset = False
    """Skip applying trigger declarations from the fetched gregale.yaml; workflow definitions are still deployed."""
    reason: str | Unset = UNSET
    """Free-form operator note (≤280 chars). Example: 'Emergency rollback after payment provider incident'."""
    tag: SourceRefDeployRequestTag | Unset = UNSET
    """Closed-set annotation tag for grouping/filtering."""
    deployed_by: str | Unset = UNSET
    """Human-readable actor label. CLI auto-captures from `git config user.name`; the GitHub integration stamps
    pusher.name; the GitHub Action defaults to ${{ github.actor }}."""
    pr_number: int | Unset = UNSET
    """Pull-request number when the wire offers it (the GitHub integration pull_request.number; Action ${{
    github.event.pull_request.number }}). NULL for push-to-main with no inferred PR."""
    traffic_percent: int | None | Unset = UNSET
    """Explicit initial traffic weight for this source-ref deployment. Omitted uses the normal stable rollout; zero
    stages a dark live revision."""
    canary: CanaryPresetSpec | None | Unset = UNSET
    """Canary rollout policy for this source-ref deployment. Mutually exclusive with traffic_percent."""
    rollback_on_5xx: bool | None | Unset = UNSET
    """Source-ref deployment opt-in for first-wake 5xx auto-rollback; Pro/Scale only, with omitted or null
    defaulting to false."""
    mcp_task_migration_override: bool | Unset = UNSET
    """Source-ref deployment grant consumed once to permit cutover despite outstanding tasks requiring omitted
    handler versions."""
    accept_migration_risks: bool | Unset = UNSET
    """Preview. Accept the risky SQL migrations of this ref when the app's migration_check is block."""
    accept_api_changes: bool | Unset = UNSET
    """Preview. Accept this ref's API changes that break clients when the app's api_change_check is block."""
    override_freeze: str | Unset = UNSET
    """Release this source ref to production while a deploy freeze is active; the reason is audited."""
    release_at: datetime.datetime | Unset = UNSET
    """Build this source ref now, keep it live without traffic, and start its production rollout at this time;
    deploy freezes are checked at that time."""
    release_notify: list[str] | Unset = UNSET
    """Slack or email notification channels told when this source ref, scheduled with release_at, starts or cannot
    start."""
    disable_startup_cpu_boost: bool | None | Unset = UNSET
    """Opt this source-ref deployment out of temporary startup CPU headroom. Omitted or null preserves the default
    boost."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        from ..models.canary_preset_spec import CanaryPresetSpec

        repo = self.repo

        ref = self.ref

        native_rollout: str | Unset = UNSET
        if not isinstance(self.native_rollout, Unset):
            native_rollout = self.native_rollout

        expected_source: dict[str, Any] | Unset = UNSET
        if not isinstance(self.expected_source, Unset):
            expected_source = self.expected_source.to_dict()

        healthcheck: dict[str, Any] | Unset = UNSET
        if not isinstance(self.healthcheck, Unset):
            healthcheck = self.healthcheck.to_dict()

        source_branch = self.source_branch

        stage_verification_path = self.stage_verification_path

        stage_github_check = self.stage_github_check

        stage_deployment_check = self.stage_deployment_check

        stage_browser_check_spec = self.stage_browser_check_spec

        stage_verification_workflow = self.stage_verification_workflow

        format_: str | Unset = UNSET
        if not isinstance(self.format_, Unset):
            format_ = self.format_

        environment = self.environment

        no_triggers = self.no_triggers

        reason = self.reason

        tag: str | Unset = UNSET
        if not isinstance(self.tag, Unset):
            tag = self.tag

        deployed_by = self.deployed_by

        pr_number = self.pr_number

        traffic_percent: int | None | Unset
        if isinstance(self.traffic_percent, Unset):
            traffic_percent = UNSET
        else:
            traffic_percent = self.traffic_percent

        canary: dict[str, Any] | None | Unset
        if isinstance(self.canary, Unset):
            canary = UNSET
        elif isinstance(self.canary, CanaryPresetSpec):
            canary = self.canary.to_dict()
        else:
            canary = self.canary

        rollback_on_5xx: bool | None | Unset
        if isinstance(self.rollback_on_5xx, Unset):
            rollback_on_5xx = UNSET
        else:
            rollback_on_5xx = self.rollback_on_5xx

        mcp_task_migration_override = self.mcp_task_migration_override

        accept_migration_risks = self.accept_migration_risks

        accept_api_changes = self.accept_api_changes

        override_freeze = self.override_freeze

        release_at: str | Unset = UNSET
        if not isinstance(self.release_at, Unset):
            release_at = self.release_at.isoformat()

        release_notify: list[str] | Unset = UNSET
        if not isinstance(self.release_notify, Unset):
            release_notify = self.release_notify

        disable_startup_cpu_boost: bool | None | Unset
        if isinstance(self.disable_startup_cpu_boost, Unset):
            disable_startup_cpu_boost = UNSET
        else:
            disable_startup_cpu_boost = self.disable_startup_cpu_boost

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "repo": repo,
                "ref": ref,
            }
        )
        if native_rollout is not UNSET:
            field_dict["native_rollout"] = native_rollout
        if expected_source is not UNSET:
            field_dict["expected_source"] = expected_source
        if healthcheck is not UNSET:
            field_dict["healthcheck"] = healthcheck
        if source_branch is not UNSET:
            field_dict["source_branch"] = source_branch
        if stage_verification_path is not UNSET:
            field_dict["stage_verification_path"] = stage_verification_path
        if stage_github_check is not UNSET:
            field_dict["stage_github_check"] = stage_github_check
        if stage_deployment_check is not UNSET:
            field_dict["stage_deployment_check"] = stage_deployment_check
        if stage_browser_check_spec is not UNSET:
            field_dict["stage_browser_check_spec"] = stage_browser_check_spec
        if stage_verification_workflow is not UNSET:
            field_dict["stage_verification_workflow"] = stage_verification_workflow
        if format_ is not UNSET:
            field_dict["format"] = format_
        if environment is not UNSET:
            field_dict["environment"] = environment
        if no_triggers is not UNSET:
            field_dict["no_triggers"] = no_triggers
        if reason is not UNSET:
            field_dict["reason"] = reason
        if tag is not UNSET:
            field_dict["tag"] = tag
        if deployed_by is not UNSET:
            field_dict["deployed_by"] = deployed_by
        if pr_number is not UNSET:
            field_dict["pr_number"] = pr_number
        if traffic_percent is not UNSET:
            field_dict["traffic_percent"] = traffic_percent
        if canary is not UNSET:
            field_dict["canary"] = canary
        if rollback_on_5xx is not UNSET:
            field_dict["rollback_on_5xx"] = rollback_on_5xx
        if mcp_task_migration_override is not UNSET:
            field_dict["mcp_task_migration_override"] = mcp_task_migration_override
        if accept_migration_risks is not UNSET:
            field_dict["accept_migration_risks"] = accept_migration_risks
        if accept_api_changes is not UNSET:
            field_dict["accept_api_changes"] = accept_api_changes
        if override_freeze is not UNSET:
            field_dict["override_freeze"] = override_freeze
        if release_at is not UNSET:
            field_dict["release_at"] = release_at
        if release_notify is not UNSET:
            field_dict["release_notify"] = release_notify
        if disable_startup_cpu_boost is not UNSET:
            field_dict["disable_startup_cpu_boost"] = disable_startup_cpu_boost

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.canary_preset_spec import CanaryPresetSpec
        from ..models.deployment_healthcheck import DeploymentHealthcheck
        from ..models.source_review_response import SourceReviewResponse

        d = dict(src_dict)
        repo = d.pop("repo")

        ref = d.pop("ref")

        _native_rollout = d.pop("native_rollout", UNSET)
        native_rollout: SourceRefDeployRequestNativeRollout | Unset
        if isinstance(_native_rollout, Unset):
            native_rollout = UNSET
        else:
            native_rollout = check_source_ref_deploy_request_native_rollout(_native_rollout)

        _expected_source = d.pop("expected_source", UNSET)
        expected_source: SourceReviewResponse | Unset
        if isinstance(_expected_source, Unset):
            expected_source = UNSET
        else:
            expected_source = SourceReviewResponse.from_dict(_expected_source)

        _healthcheck = d.pop("healthcheck", UNSET)
        healthcheck: DeploymentHealthcheck | Unset
        if isinstance(_healthcheck, Unset):
            healthcheck = UNSET
        else:
            healthcheck = DeploymentHealthcheck.from_dict(_healthcheck)

        source_branch = d.pop("source_branch", UNSET)

        stage_verification_path = d.pop("stage_verification_path", UNSET)

        stage_github_check = d.pop("stage_github_check", UNSET)

        stage_deployment_check = d.pop("stage_deployment_check", UNSET)

        stage_browser_check_spec = d.pop("stage_browser_check_spec", UNSET)

        stage_verification_workflow = d.pop("stage_verification_workflow", UNSET)

        _format_ = d.pop("format", UNSET)
        format_: SourceRefDeployRequestFormat | Unset
        if isinstance(_format_, Unset):
            format_ = UNSET
        else:
            format_ = check_source_ref_deploy_request_format(_format_)

        environment = d.pop("environment", UNSET)

        no_triggers = d.pop("no_triggers", UNSET)

        reason = d.pop("reason", UNSET)

        _tag = d.pop("tag", UNSET)
        tag: SourceRefDeployRequestTag | Unset
        if isinstance(_tag, Unset):
            tag = UNSET
        else:
            tag = check_source_ref_deploy_request_tag(_tag)

        deployed_by = d.pop("deployed_by", UNSET)

        pr_number = d.pop("pr_number", UNSET)

        def _parse_traffic_percent(data: object) -> int | None | Unset:
            if data is None:
                return data
            if isinstance(data, Unset):
                return data
            return cast(int | None | Unset, data)

        traffic_percent = _parse_traffic_percent(d.pop("traffic_percent", UNSET))

        def _parse_canary(data: object) -> CanaryPresetSpec | None | Unset:
            if data is None:
                return data
            if isinstance(data, Unset):
                return data
            try:
                if not isinstance(data, dict):
                    raise TypeError()
                canary_type_0 = CanaryPresetSpec.from_dict(data)

                return canary_type_0
            except (TypeError, ValueError, AttributeError, KeyError):
                pass
            return cast(CanaryPresetSpec | None | Unset, data)

        canary = _parse_canary(d.pop("canary", UNSET))

        def _parse_rollback_on_5xx(data: object) -> bool | None | Unset:
            if data is None:
                return data
            if isinstance(data, Unset):
                return data
            return cast(bool | None | Unset, data)

        rollback_on_5xx = _parse_rollback_on_5xx(d.pop("rollback_on_5xx", UNSET))

        mcp_task_migration_override = d.pop("mcp_task_migration_override", UNSET)

        accept_migration_risks = d.pop("accept_migration_risks", UNSET)

        accept_api_changes = d.pop("accept_api_changes", UNSET)

        override_freeze = d.pop("override_freeze", UNSET)

        _release_at = d.pop("release_at", UNSET)
        release_at: datetime.datetime | Unset
        if isinstance(_release_at, Unset):
            release_at = UNSET
        else:
            release_at = datetime.datetime.fromisoformat(_release_at)

        release_notify = cast(list[str], d.pop("release_notify", UNSET))

        def _parse_disable_startup_cpu_boost(data: object) -> bool | None | Unset:
            if data is None:
                return data
            if isinstance(data, Unset):
                return data
            return cast(bool | None | Unset, data)

        disable_startup_cpu_boost = _parse_disable_startup_cpu_boost(d.pop("disable_startup_cpu_boost", UNSET))

        source_ref_deploy_request = cls(
            repo=repo,
            ref=ref,
            native_rollout=native_rollout,
            expected_source=expected_source,
            healthcheck=healthcheck,
            source_branch=source_branch,
            stage_verification_path=stage_verification_path,
            stage_github_check=stage_github_check,
            stage_deployment_check=stage_deployment_check,
            stage_browser_check_spec=stage_browser_check_spec,
            stage_verification_workflow=stage_verification_workflow,
            format_=format_,
            environment=environment,
            no_triggers=no_triggers,
            reason=reason,
            tag=tag,
            deployed_by=deployed_by,
            pr_number=pr_number,
            traffic_percent=traffic_percent,
            canary=canary,
            rollback_on_5xx=rollback_on_5xx,
            mcp_task_migration_override=mcp_task_migration_override,
            accept_migration_risks=accept_migration_risks,
            accept_api_changes=accept_api_changes,
            override_freeze=override_freeze,
            release_at=release_at,
            release_notify=release_notify,
            disable_startup_cpu_boost=disable_startup_cpu_boost,
        )

        source_ref_deploy_request.additional_properties = d
        return source_ref_deploy_request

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
