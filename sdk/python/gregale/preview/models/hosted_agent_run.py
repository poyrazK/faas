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
    from ..models.hosted_agent_run_caller import HostedAgentRunCaller
    from ..models.hosted_agent_run_checkout import HostedAgentRunCheckout
    from ..models.hosted_agent_run_checkpoints import HostedAgentRunCheckpoints
    from ..models.hosted_agent_run_fanout import HostedAgentRunFanout
    from ..models.hosted_agent_run_fanout_member import HostedAgentRunFanoutMember
    from ..models.hosted_agent_run_github import HostedAgentRunGithub
    from ..models.hosted_agent_run_outcome_check import HostedAgentRunOutcomeCheck
    from ..models.hosted_agent_run_setup import HostedAgentRunSetup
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
    no_result: bool | Unset = UNSET
    """The run succeeded but wrote no `result.json` and no output file. Absent otherwise, and for a conversation's
    runs, which answer with a reply."""
    usage: HostedAgentRunUsage | Unset = UNSET
    """What a hosted run has used so far. Only reading one run returns it."""
    caller: HostedAgentRunCaller | Unset = UNSET
    """The W3C trace context (`traceparent`) of the request that started the run, when it carried one."""
    continued_from: UUID | Unset = UNSET
    """The finished run this run continues."""
    workspace: HostedAgentRunWorkspace | Unset = UNSET
    """Whether a finished run can be continued. Absent when its agent version does not set `keep_workspace`."""
    outcome_check_status: HostedAgentRunOutcomeCheckStatus | Unset = UNSET
    """What the run's required outcome checks say together. Absent when its agent version declares none, so its
    success says only that the agent finished."""
    outcome_checks: list[HostedAgentRunOutcomeCheck] | Unset = UNSET
    """The run's outcome checks. Only reading one run returns them."""
    fanout: HostedAgentRunFanout | Unset = UNSET
    """The candidates of a run that tries its task several times, and which one won."""
    fanout_member: HostedAgentRunFanoutMember | Unset = UNSET
    """Set on a run that another run started as part of its fan-out."""
    continued_from_step: int | Unset = UNSET
    """The step of `continued_from` this run went back to. Absent when it continues from that run's end."""
    tool_calls_after_step: int | Unset = UNSET
    """Tool calls the earlier run finished after `continued_from_step`, which going back did not undo. Absent when
    that run's timeline cannot tell."""
    checkpoints: HostedAgentRunCheckpoints | Unset = UNSET
    """The steps a run can be taken back to with `from_step`. Only reading one run returns it, and only when its
    agent version sets `checkpoints`."""
    input_untrusted: bool | Unset = UNSET
    """True when the run started with text an outsider may have written. Only reading one run sets it."""
    setup: HostedAgentRunSetup | Unset = UNSET
    """What the `setup` command of the run's agent prepared for it. A queued run whose setup is `preparing` starts
    when it is ready. Only reading one run returns it, and only for an agent with a setup."""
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

        no_result = self.no_result

        usage: dict[str, Any] | Unset = UNSET
        if not isinstance(self.usage, Unset):
            usage = self.usage.to_dict()

        caller: dict[str, Any] | Unset = UNSET
        if not isinstance(self.caller, Unset):
            caller = self.caller.to_dict()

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

        fanout: dict[str, Any] | Unset = UNSET
        if not isinstance(self.fanout, Unset):
            fanout = self.fanout.to_dict()

        fanout_member: dict[str, Any] | Unset = UNSET
        if not isinstance(self.fanout_member, Unset):
            fanout_member = self.fanout_member.to_dict()

        continued_from_step = self.continued_from_step

        tool_calls_after_step = self.tool_calls_after_step

        checkpoints: dict[str, Any] | Unset = UNSET
        if not isinstance(self.checkpoints, Unset):
            checkpoints = self.checkpoints.to_dict()

        input_untrusted = self.input_untrusted

        setup: dict[str, Any] | Unset = UNSET
        if not isinstance(self.setup, Unset):
            setup = self.setup.to_dict()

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
        if no_result is not UNSET:
            field_dict["no_result"] = no_result
        if usage is not UNSET:
            field_dict["usage"] = usage
        if caller is not UNSET:
            field_dict["caller"] = caller
        if continued_from is not UNSET:
            field_dict["continued_from"] = continued_from
        if workspace is not UNSET:
            field_dict["workspace"] = workspace
        if outcome_check_status is not UNSET:
            field_dict["outcome_check_status"] = outcome_check_status
        if outcome_checks is not UNSET:
            field_dict["outcome_checks"] = outcome_checks
        if fanout is not UNSET:
            field_dict["fanout"] = fanout
        if fanout_member is not UNSET:
            field_dict["fanout_member"] = fanout_member
        if continued_from_step is not UNSET:
            field_dict["continued_from_step"] = continued_from_step
        if tool_calls_after_step is not UNSET:
            field_dict["tool_calls_after_step"] = tool_calls_after_step
        if checkpoints is not UNSET:
            field_dict["checkpoints"] = checkpoints
        if input_untrusted is not UNSET:
            field_dict["input_untrusted"] = input_untrusted
        if setup is not UNSET:
            field_dict["setup"] = setup

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.hosted_agent_outcome import HostedAgentOutcome
        from ..models.hosted_agent_run_caller import HostedAgentRunCaller
        from ..models.hosted_agent_run_checkout import HostedAgentRunCheckout
        from ..models.hosted_agent_run_checkpoints import HostedAgentRunCheckpoints
        from ..models.hosted_agent_run_fanout import HostedAgentRunFanout
        from ..models.hosted_agent_run_fanout_member import HostedAgentRunFanoutMember
        from ..models.hosted_agent_run_github import HostedAgentRunGithub
        from ..models.hosted_agent_run_outcome_check import HostedAgentRunOutcomeCheck
        from ..models.hosted_agent_run_setup import HostedAgentRunSetup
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

        no_result = d.pop("no_result", UNSET)

        _usage = d.pop("usage", UNSET)
        usage: HostedAgentRunUsage | Unset
        if isinstance(_usage, Unset):
            usage = UNSET
        else:
            usage = HostedAgentRunUsage.from_dict(_usage)

        _caller = d.pop("caller", UNSET)
        caller: HostedAgentRunCaller | Unset
        if isinstance(_caller, Unset):
            caller = UNSET
        else:
            caller = HostedAgentRunCaller.from_dict(_caller)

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

        _fanout = d.pop("fanout", UNSET)
        fanout: HostedAgentRunFanout | Unset
        if isinstance(_fanout, Unset):
            fanout = UNSET
        else:
            fanout = HostedAgentRunFanout.from_dict(_fanout)

        _fanout_member = d.pop("fanout_member", UNSET)
        fanout_member: HostedAgentRunFanoutMember | Unset
        if isinstance(_fanout_member, Unset):
            fanout_member = UNSET
        else:
            fanout_member = HostedAgentRunFanoutMember.from_dict(_fanout_member)

        continued_from_step = d.pop("continued_from_step", UNSET)

        tool_calls_after_step = d.pop("tool_calls_after_step", UNSET)

        _checkpoints = d.pop("checkpoints", UNSET)
        checkpoints: HostedAgentRunCheckpoints | Unset
        if isinstance(_checkpoints, Unset):
            checkpoints = UNSET
        else:
            checkpoints = HostedAgentRunCheckpoints.from_dict(_checkpoints)

        input_untrusted = d.pop("input_untrusted", UNSET)

        _setup = d.pop("setup", UNSET)
        setup: HostedAgentRunSetup | Unset
        if isinstance(_setup, Unset):
            setup = UNSET
        else:
            setup = HostedAgentRunSetup.from_dict(_setup)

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
            no_result=no_result,
            usage=usage,
            caller=caller,
            continued_from=continued_from,
            workspace=workspace,
            outcome_check_status=outcome_check_status,
            outcome_checks=outcome_checks,
            fanout=fanout,
            fanout_member=fanout_member,
            continued_from_step=continued_from_step,
            tool_calls_after_step=tool_calls_after_step,
            checkpoints=checkpoints,
            input_untrusted=input_untrusted,
            setup=setup,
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
