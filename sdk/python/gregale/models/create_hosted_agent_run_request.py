from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.hosted_agent_checkout import HostedAgentCheckout
    from ..models.hosted_agent_fanout import HostedAgentFanout
    from ..models.hosted_agent_git_hub_target import HostedAgentGitHubTarget


T = TypeVar("T", bound="CreateHostedAgentRunRequest")


@_attrs_define
class CreateHostedAgentRunRequest:
    """The input of a run. Without a version, the run uses the latest one."""

    tenant: str | Unset = UNSET
    version: int | Unset = UNSET
    prompt: str | Unset = UNSET
    inputs: Any | Unset = UNSET
    dedupe_key: str | Unset = UNSET
    checkout: HostedAgentCheckout | Unset = UNSET
    """A repository commit to place in the run at /input/repo, without history or credentials."""
    context: str | Unset = UNSET
    github: HostedAgentGitHubTarget | Unset = UNSET
    """The issue or pull request that receives a run's GitHub deliveries."""
    input_untrusted: bool | Unset = UNSET
    continue_from: str | Unset = UNSET
    fanout: HostedAgentFanout | Unset = UNSET
    """Runs the task several times and keeps one result."""
    from_step: int | Unset = UNSET
    ai_budget_millicents: int | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        tenant = self.tenant

        version = self.version

        prompt = self.prompt

        inputs = self.inputs

        dedupe_key = self.dedupe_key

        checkout: dict[str, Any] | Unset = UNSET
        if not isinstance(self.checkout, Unset):
            checkout = self.checkout.to_dict()

        context = self.context

        github: dict[str, Any] | Unset = UNSET
        if not isinstance(self.github, Unset):
            github = self.github.to_dict()

        input_untrusted = self.input_untrusted

        continue_from = self.continue_from

        fanout: dict[str, Any] | Unset = UNSET
        if not isinstance(self.fanout, Unset):
            fanout = self.fanout.to_dict()

        from_step = self.from_step

        ai_budget_millicents = self.ai_budget_millicents

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update({})
        if tenant is not UNSET:
            field_dict["tenant"] = tenant
        if version is not UNSET:
            field_dict["version"] = version
        if prompt is not UNSET:
            field_dict["prompt"] = prompt
        if inputs is not UNSET:
            field_dict["inputs"] = inputs
        if dedupe_key is not UNSET:
            field_dict["dedupe_key"] = dedupe_key
        if checkout is not UNSET:
            field_dict["checkout"] = checkout
        if context is not UNSET:
            field_dict["context"] = context
        if github is not UNSET:
            field_dict["github"] = github
        if input_untrusted is not UNSET:
            field_dict["input_untrusted"] = input_untrusted
        if continue_from is not UNSET:
            field_dict["continue_from"] = continue_from
        if fanout is not UNSET:
            field_dict["fanout"] = fanout
        if from_step is not UNSET:
            field_dict["from_step"] = from_step
        if ai_budget_millicents is not UNSET:
            field_dict["ai_budget_millicents"] = ai_budget_millicents

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.hosted_agent_checkout import HostedAgentCheckout
        from ..models.hosted_agent_fanout import HostedAgentFanout
        from ..models.hosted_agent_git_hub_target import HostedAgentGitHubTarget

        d = dict(src_dict)
        tenant = d.pop("tenant", UNSET)

        version = d.pop("version", UNSET)

        prompt = d.pop("prompt", UNSET)

        inputs = d.pop("inputs", UNSET)

        dedupe_key = d.pop("dedupe_key", UNSET)

        _checkout = d.pop("checkout", UNSET)
        checkout: HostedAgentCheckout | Unset
        if isinstance(_checkout, Unset):
            checkout = UNSET
        else:
            checkout = HostedAgentCheckout.from_dict(_checkout)

        context = d.pop("context", UNSET)

        _github = d.pop("github", UNSET)
        github: HostedAgentGitHubTarget | Unset
        if isinstance(_github, Unset):
            github = UNSET
        else:
            github = HostedAgentGitHubTarget.from_dict(_github)

        input_untrusted = d.pop("input_untrusted", UNSET)

        continue_from = d.pop("continue_from", UNSET)

        _fanout = d.pop("fanout", UNSET)
        fanout: HostedAgentFanout | Unset
        if isinstance(_fanout, Unset):
            fanout = UNSET
        else:
            fanout = HostedAgentFanout.from_dict(_fanout)

        from_step = d.pop("from_step", UNSET)

        ai_budget_millicents = d.pop("ai_budget_millicents", UNSET)

        create_hosted_agent_run_request = cls(
            tenant=tenant,
            version=version,
            prompt=prompt,
            inputs=inputs,
            dedupe_key=dedupe_key,
            checkout=checkout,
            context=context,
            github=github,
            input_untrusted=input_untrusted,
            continue_from=continue_from,
            fanout=fanout,
            from_step=from_step,
            ai_budget_millicents=ai_budget_millicents,
        )

        create_hosted_agent_run_request.additional_properties = d
        return create_hosted_agent_run_request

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
