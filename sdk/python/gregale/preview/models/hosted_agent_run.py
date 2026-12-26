from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.hosted_agent_run_outcome_check_status import (
    HostedAgentRunOutcomeCheckStatus,
    check_hosted_agent_run_outcome_check_status,
)
from ..models.hosted_agent_run_state import HostedAgentRunState, check_hosted_agent_run_state
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.hosted_agent_outcome import HostedAgentOutcome
    from ..models.hosted_agent_run_checkout import HostedAgentRunCheckout
    from ..models.hosted_agent_run_github import HostedAgentRunGithub
    from ..models.hosted_agent_run_outcome_check import HostedAgentRunOutcomeCheck
    from ..models.hosted_agent_run_usage import HostedAgentRunUsage
    from ..models.hosted_agent_run_workspace import HostedAgentRunWorkspace


T = TypeVar("T", bound="HostedAgentRun")


@_attrs_define
class HostedAgentRun:
    """A run of a hosted agent."""

    id: UUID
    agent: str
    agent_id: UUID
    agent_version: int
    trigger: str
    state: HostedAgentRunState
    """`verifying`: the agent finished, and Gregale waits for its outcome checks."""
    timeout_sec: int
    attempt: int
    queued_at: datetime.datetime
    tenant: UUID | Unset = UNSET
    dedupe_key: str | Unset = UNSET
    checkout: HostedAgentRunCheckout | Unset = UNSET
    github: HostedAgentRunGithub | Unset = UNSET
    context: str | Unset = UNSET
    """The agent context whose drives the run's VM gets, as name or name@version."""
    ram_mb: int | Unset = UNSET
    started_at: datetime.datetime | Unset = UNSET
    running_at: datetime.datetime | Unset = UNSET
    cancel_requested_at: datetime.datetime | Unset = UNSET
    finished_at: datetime.datetime | Unset = UNSET
    outcome: HostedAgentOutcome | Unset = UNSET
    """How a finished hosted run ended."""
    usage: HostedAgentRunUsage | Unset = UNSET
    """What a hosted run has used so far. Only reading one run returns it."""
    continued_from: UUID | Unset = UNSET
    """The finished run this run continues."""
    workspace: HostedAgentRunWorkspace | Unset = UNSET
    """Whether a finished run can be continued. Absent when its agent version does not set `keep_workspace`."""
    outcome_check_status: HostedAgentRunOutcomeCheckStatus | Unset = UNSET
    """What the run's required outcome checks say together. Absent when its agent version declares none, so its
    success says only that the agent finished."""
    outcome_checks: list[HostedAgentRunOutcomeCheck] | Unset = UNSET
    """The run's outcome checks. Only reading one run returns them."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        id = str(self.id)

        agent = self.agent

        agent_id = str(self.agent_id)

        agent_version = self.agent_version

        trigger = self.trigger

        state: str = self.state

        timeout_sec = self.timeout_sec

        attempt = self.attempt

        queued_at = self.queued_at.isoformat()

        tenant: str | Unset = UNSET
        if not isinstance(self.tenant, Unset):
            tenant = str(self.tenant)

        dedupe_key = self.dedupe_key

        checkout: dict[str, Any] | Unset = UNSET
        if not isinstance(self.checkout, Unset):
            checkout = self.checkout.to_dict()

        github: dict[str, Any] | Unset = UNSET
        if not isinstance(self.github, Unset):
            github = self.github.to_dict()

        context = self.context

        ram_mb = self.ram_mb

        started_at: str | Unset = UNSET
        if not isinstance(self.started_at, Unset):
            started_at = self.started_at.isoformat()

        running_at: str | Unset = UNSET
        if not isinstance(self.running_at, Unset):
            running_at = self.running_at.isoformat()

        cancel_requested_at: str | Unset = UNSET
        if not isinstance(self.cancel_requested_at, Unset):
            cancel_requested_at = self.cancel_requested_at.isoformat()

        finished_at: str | Unset = UNSET
        if not isinstance(self.finished_at, Unset):
            finished_at = self.finished_at.isoformat()

        outcome: dict[str, Any] | Unset = UNSET
        if not isinstance(self.outcome, Unset):
            outcome = self.outcome.to_dict()

        usage: dict[str, Any] | Unset = UNSET
        if not isinstance(self.usage, Unset):
            usage = self.usage.to_dict()

        continued_from: str | Unset = UNSET
        if not isinstance(self.continued_from, Unset):
            continued_from = str(self.continued_from)

        workspace: dict[str, Any] | Unset = UNSET
        if not isinstance(self.workspace, Unset):
            workspace = self.workspace.to_dict()

        outcome_check_status: str | Unset = UNSET
        if not isinstance(self.outcome_check_status, Unset):
            outcome_check_status = self.outcome_check_status

        outcome_checks: list[dict[str, Any]] | Unset = UNSET
        if not isinstance(self.outcome_checks, Unset):
            outcome_checks = []
            for outcome_checks_item_data in self.outcome_checks:
                outcome_checks_item = outcome_checks_item_data.to_dict()
                outcome_checks.append(outcome_checks_item)

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "id": id,
                "agent": agent,
                "agent_id": agent_id,
                "agent_version": agent_version,
                "trigger": trigger,
                "state": state,
                "timeout_sec": timeout_sec,
                "attempt": attempt,
                "queued_at": queued_at,
            }
        )
        if tenant is not UNSET:
            field_dict["tenant"] = tenant
        if dedupe_key is not UNSET:
            field_dict["dedupe_key"] = dedupe_key
        if checkout is not UNSET:
            field_dict["checkout"] = checkout
        if github is not UNSET:
            field_dict["github"] = github
        if context is not UNSET:
            field_dict["context"] = context
        if ram_mb is not UNSET:
            field_dict["ram_mb"] = ram_mb
        if started_at is not UNSET:
            field_dict["started_at"] = started_at
        if running_at is not UNSET:
            field_dict["running_at"] = running_at
        if cancel_requested_at is not UNSET:
            field_dict["cancel_requested_at"] = cancel_requested_at
        if finished_at is not UNSET:
            field_dict["finished_at"] = finished_at
        if outcome is not UNSET:
            field_dict["outcome"] = outcome
        if usage is not UNSET:
            field_dict["usage"] = usage
        if continued_from is not UNSET:
            field_dict["continued_from"] = continued_from
        if workspace is not UNSET:
            field_dict["workspace"] = workspace
        if outcome_check_status is not UNSET:
            field_dict["outcome_check_status"] = outcome_check_status
        if outcome_checks is not UNSET:
            field_dict["outcome_checks"] = outcome_checks

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.hosted_agent_outcome import HostedAgentOutcome
        from ..models.hosted_agent_run_checkout import HostedAgentRunCheckout
        from ..models.hosted_agent_run_github import HostedAgentRunGithub
        from ..models.hosted_agent_run_outcome_check import HostedAgentRunOutcomeCheck
        from ..models.hosted_agent_run_usage import HostedAgentRunUsage
        from ..models.hosted_agent_run_workspace import HostedAgentRunWorkspace

        d = dict(src_dict)
        id = UUID(d.pop("id"))

        agent = d.pop("agent")

        agent_id = UUID(d.pop("agent_id"))

        agent_version = d.pop("agent_version")

        trigger = d.pop("trigger")

        state = check_hosted_agent_run_state(d.pop("state"))

        timeout_sec = d.pop("timeout_sec")

        attempt = d.pop("attempt")

        queued_at = datetime.datetime.fromisoformat(d.pop("queued_at"))

        _tenant = d.pop("tenant", UNSET)
        tenant: UUID | Unset
        if isinstance(_tenant, Unset):
            tenant = UNSET
        else:
            tenant = UUID(_tenant)

        dedupe_key = d.pop("dedupe_key", UNSET)

        _checkout = d.pop("checkout", UNSET)
        checkout: HostedAgentRunCheckout | Unset
        if isinstance(_checkout, Unset):
            checkout = UNSET
        else:
            checkout = HostedAgentRunCheckout.from_dict(_checkout)

        _github = d.pop("github", UNSET)
        github: HostedAgentRunGithub | Unset
        if isinstance(_github, Unset):
            github = UNSET
        else:
            github = HostedAgentRunGithub.from_dict(_github)

        context = d.pop("context", UNSET)

        ram_mb = d.pop("ram_mb", UNSET)

        _started_at = d.pop("started_at", UNSET)
        started_at: datetime.datetime | Unset
        if isinstance(_started_at, Unset):
            started_at = UNSET
        else:
            started_at = datetime.datetime.fromisoformat(_started_at)

        _running_at = d.pop("running_at", UNSET)
        running_at: datetime.datetime | Unset
        if isinstance(_running_at, Unset):
            running_at = UNSET
        else:
            running_at = datetime.datetime.fromisoformat(_running_at)

        _cancel_requested_at = d.pop("cancel_requested_at", UNSET)
        cancel_requested_at: datetime.datetime | Unset
        if isinstance(_cancel_requested_at, Unset):
            cancel_requested_at = UNSET
        else:
            cancel_requested_at = datetime.datetime.fromisoformat(_cancel_requested_at)

        _finished_at = d.pop("finished_at", UNSET)
        finished_at: datetime.datetime | Unset
        if isinstance(_finished_at, Unset):
            finished_at = UNSET
        else:
            finished_at = datetime.datetime.fromisoformat(_finished_at)

        _outcome = d.pop("outcome", UNSET)
        outcome: HostedAgentOutcome | Unset
        if isinstance(_outcome, Unset):
            outcome = UNSET
        else:
            outcome = HostedAgentOutcome.from_dict(_outcome)

        _usage = d.pop("usage", UNSET)
        usage: HostedAgentRunUsage | Unset
        if isinstance(_usage, Unset):
            usage = UNSET
        else:
            usage = HostedAgentRunUsage.from_dict(_usage)

        _continued_from = d.pop("continued_from", UNSET)
        continued_from: UUID | Unset
        if isinstance(_continued_from, Unset):
            continued_from = UNSET
        else:
            continued_from = UUID(_continued_from)

        _workspace = d.pop("workspace", UNSET)
        workspace: HostedAgentRunWorkspace | Unset
        if isinstance(_workspace, Unset):
            workspace = UNSET
        else:
            workspace = HostedAgentRunWorkspace.from_dict(_workspace)

        _outcome_check_status = d.pop("outcome_check_status", UNSET)
        outcome_check_status: HostedAgentRunOutcomeCheckStatus | Unset
        if isinstance(_outcome_check_status, Unset):
            outcome_check_status = UNSET
        else:
            outcome_check_status = check_hosted_agent_run_outcome_check_status(_outcome_check_status)

        _outcome_checks = d.pop("outcome_checks", UNSET)
        outcome_checks: list[HostedAgentRunOutcomeCheck] | Unset = UNSET
        if _outcome_checks is not UNSET:
            outcome_checks = []
            for outcome_checks_item_data in _outcome_checks:
                outcome_checks_item = HostedAgentRunOutcomeCheck.from_dict(outcome_checks_item_data)

                outcome_checks.append(outcome_checks_item)

        hosted_agent_run = cls(
            id=id,
            agent=agent,
            agent_id=agent_id,
            agent_version=agent_version,
            trigger=trigger,
            state=state,
            timeout_sec=timeout_sec,
            attempt=attempt,
            queued_at=queued_at,
            tenant=tenant,
            dedupe_key=dedupe_key,
            checkout=checkout,
            github=github,
            context=context,
            ram_mb=ram_mb,
            started_at=started_at,
            running_at=running_at,
            cancel_requested_at=cancel_requested_at,
            finished_at=finished_at,
            outcome=outcome,
            usage=usage,
            continued_from=continued_from,
            workspace=workspace,
            outcome_check_status=outcome_check_status,
            outcome_checks=outcome_checks,
        )

        hosted_agent_run.additional_properties = d
        return hosted_agent_run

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
