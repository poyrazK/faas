from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar, cast

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.source_tarball_deploy_request_tag import (
    SourceTarballDeployRequestTag,
    check_source_tarball_deploy_request_tag,
)
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.canary_preset_spec import CanaryPresetSpec
    from ..models.deployment_healthcheck import DeploymentHealthcheck


T = TypeVar("T", bound="SourceTarballDeployRequest")


@_attrs_define
class SourceTarballDeployRequest:
    """Body for the informational `sidecar` form field on POST /v1/apps/{slug}/deployments/source-tarball. The CLI is the
    trust root for this deploy path; the API does NOT consult `github_installations` and does NOT attempt a server-side
    git fetch. The sidecar fields are recorded on the build row for provenance only — the build pipeline does NOT use
    them to fetch upstream.

    """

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
    repo: None | str | Unset = UNSET
    """`owner/repo` from the customer's git remote, parsed by the CLI. nil when the sidecar is omitted entirely."""
    ref: None | str | Unset = UNSET
    """40-char lowercase SHA from `git rev-parse HEAD`. Informational only; the build pipeline does NOT pin to this
    SHA."""
    no_triggers: bool | Unset = UNSET
    """Skip reconciling trigger declarations from the uploaded gregale manifest; app defaults and event
    subscriptions remain unchanged by this flag."""
    environment: str | Unset = UNSET
    """Registered project environment to target for this local tarball deployment."""
    reason: str | Unset = UNSET
    """Free-form operator note on the tarball deploy request (≤280 chars). Example: 'Emergency rollback after
    payment provider incident'."""
    tag: SourceTarballDeployRequestTag | Unset = UNSET
    """Closed-set annotation tag on the tarball deploy request for grouping/filtering."""
    deployed_by: str | Unset = UNSET
    """Human-readable actor label on the tarball deploy request. CLI auto-captures from `git config user.name`; the
    GitHub integration stamps pusher.name; the GitHub Action defaults to ${{ github.actor }}."""
    pr_number: int | Unset = UNSET
    """Pull-request number that drove this tarball deploy request (the GitHub integration pull_request.number;
    Action ${{ github.event.pull_request.number }}). NULL for push-to-main with no inferred PR."""
    traffic_percent: int | None | Unset = UNSET
    """Explicit initial traffic weight for this source-tarball deployment. Omitted uses the normal stable rollout;
    zero stages a dark live revision."""
    canary: CanaryPresetSpec | None | Unset = UNSET
    """Canary rollout policy for this source-tarball deployment. Mutually exclusive with traffic_percent."""
    rollback_on_5xx: bool | None | Unset = UNSET
    """Source-tarball deployment opt-in for first-wake 5xx auto-rollback; Pro/Scale only, with omitted or null
    defaulting to false."""
    mcp_task_migration_override: bool | Unset = UNSET
    """One-use operator override to allow this deployment to cut over while queued MCP tasks still need handler
    versions it does not provide."""
    accept_migration_risks: bool | Unset = UNSET
    """Preview. Deploy although the app's migration_check is block and the source brings risky SQL migrations."""
    accept_api_changes: bool | Unset = UNSET
    """Preview. Deploy although the app's api_change_check is block and the source brings API changes that break
    clients."""
    override_freeze: str | Unset = UNSET
    """Release this source tarball to production while a deploy freeze is active; the reason is audited."""
    release_at: datetime.datetime | Unset = UNSET
    """Build this source tarball now, keep it live without traffic, and start its production rollout at this time;
    deploy freezes are checked at that time."""
    release_notify: list[str] | Unset = UNSET
    """Slack or email notification channels told when this source tarball, scheduled with release_at, starts or
    cannot start."""
    disable_startup_cpu_boost: bool | None | Unset = UNSET
    """Opt this source-tarball deployment out of temporary startup CPU headroom. Omitted or null preserves the
    default boost."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        from ..models.canary_preset_spec import CanaryPresetSpec

        healthcheck: dict[str, Any] | Unset = UNSET
        if not isinstance(self.healthcheck, Unset):
            healthcheck = self.healthcheck.to_dict()

        repo: None | str | Unset
        if isinstance(self.repo, Unset):
            repo = UNSET
        else:
            repo = self.repo

        ref: None | str | Unset
        if isinstance(self.ref, Unset):
            ref = UNSET
        else:
            ref = self.ref

        no_triggers = self.no_triggers

        environment = self.environment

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
        field_dict.update({})
        if healthcheck is not UNSET:
            field_dict["healthcheck"] = healthcheck
        if repo is not UNSET:
            field_dict["repo"] = repo
        if ref is not UNSET:
            field_dict["ref"] = ref
        if no_triggers is not UNSET:
            field_dict["no_triggers"] = no_triggers
        if environment is not UNSET:
            field_dict["environment"] = environment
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

        d = dict(src_dict)
        _healthcheck = d.pop("healthcheck", UNSET)
        healthcheck: DeploymentHealthcheck | Unset
        if isinstance(_healthcheck, Unset):
            healthcheck = UNSET
        else:
            healthcheck = DeploymentHealthcheck.from_dict(_healthcheck)

        def _parse_repo(data: object) -> None | str | Unset:
            if data is None:
                return data
            if isinstance(data, Unset):
                return data
            return cast(None | str | Unset, data)

        repo = _parse_repo(d.pop("repo", UNSET))

        def _parse_ref(data: object) -> None | str | Unset:
            if data is None:
                return data
            if isinstance(data, Unset):
                return data
            return cast(None | str | Unset, data)

        ref = _parse_ref(d.pop("ref", UNSET))

        no_triggers = d.pop("no_triggers", UNSET)

        environment = d.pop("environment", UNSET)

        reason = d.pop("reason", UNSET)

        _tag = d.pop("tag", UNSET)
        tag: SourceTarballDeployRequestTag | Unset
        if isinstance(_tag, Unset):
            tag = UNSET
        else:
            tag = check_source_tarball_deploy_request_tag(_tag)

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

        source_tarball_deploy_request = cls(
            healthcheck=healthcheck,
            repo=repo,
            ref=ref,
            no_triggers=no_triggers,
            environment=environment,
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

        source_tarball_deploy_request.additional_properties = d
        return source_tarball_deploy_request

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
