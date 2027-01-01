from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.create_hosted_agent_request_integrations import CreateHostedAgentRequestIntegrations
    from ..models.hosted_agent_capability_policy import HostedAgentCapabilityPolicy
    from ..models.hosted_agent_delivery import HostedAgentDelivery
    from ..models.hosted_agent_fanout import HostedAgentFanout
    from ..models.hosted_agent_harness import HostedAgentHarness
    from ..models.hosted_agent_memory import HostedAgentMemory
    from ..models.hosted_agent_scoring import HostedAgentScoring


T = TypeVar("T", bound="CreateHostedAgentRequest")


@_attrs_define
class CreateHostedAgentRequest:
    """A hosted agent's name and the settings of its first version."""

    name: str
    harness: HostedAgentHarness
    """A Gregale harness preset, or an image and the command it runs."""
    description: str | Unset = UNSET
    prompt_template: str | Unset = UNSET
    ram_mb: int | Unset = UNSET
    timeout_sec: int | Unset = UNSET
    integrations: CreateHostedAgentRequestIntegrations | Unset = UNSET
    ai_budget_millicents: int | Unset = UNSET
    deliveries: list[HostedAgentDelivery] | Unset = UNSET
    pause_during_model_calls: bool | Unset = UNSET
    capability_policy: HostedAgentCapabilityPolicy | Unset = UNSET
    """Which tools a version's runs may call, and when a person must approve a call."""
    record_content: bool | Unset = UNSET
    keep_workspace: bool | Unset = UNSET
    loop_limit: int | Unset = UNSET
    fanout: HostedAgentFanout | Unset = UNSET
    """Runs the task several times and keeps one result."""
    memory: HostedAgentMemory | Unset = UNSET
    """The model that reads finished runs for facts to keep."""
    scoring: HostedAgentScoring | Unset = UNSET
    """The model that grades a version's runs, its criteria and its monthly budget."""
    checkpoints: bool | Unset = UNSET
    result_schema: Any | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        name = self.name

        harness = self.harness.to_dict()

        description = self.description

        prompt_template = self.prompt_template

        ram_mb = self.ram_mb

        timeout_sec = self.timeout_sec

        integrations: dict[str, Any] | Unset = UNSET
        if not isinstance(self.integrations, Unset):
            integrations = self.integrations.to_dict()

        ai_budget_millicents = self.ai_budget_millicents

        deliveries: list[dict[str, Any]] | Unset = UNSET
        if not isinstance(self.deliveries, Unset):
            deliveries = []
            for deliveries_item_data in self.deliveries:
                deliveries_item = deliveries_item_data.to_dict()
                deliveries.append(deliveries_item)

        pause_during_model_calls = self.pause_during_model_calls

        capability_policy: dict[str, Any] | Unset = UNSET
        if not isinstance(self.capability_policy, Unset):
            capability_policy = self.capability_policy.to_dict()

        record_content = self.record_content

        keep_workspace = self.keep_workspace

        loop_limit = self.loop_limit

        fanout: dict[str, Any] | Unset = UNSET
        if not isinstance(self.fanout, Unset):
            fanout = self.fanout.to_dict()

        memory: dict[str, Any] | Unset = UNSET
        if not isinstance(self.memory, Unset):
            memory = self.memory.to_dict()

        scoring: dict[str, Any] | Unset = UNSET
        if not isinstance(self.scoring, Unset):
            scoring = self.scoring.to_dict()

        checkpoints = self.checkpoints

        result_schema = self.result_schema

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "name": name,
                "harness": harness,
            }
        )
        if description is not UNSET:
            field_dict["description"] = description
        if prompt_template is not UNSET:
            field_dict["prompt_template"] = prompt_template
        if ram_mb is not UNSET:
            field_dict["ram_mb"] = ram_mb
        if timeout_sec is not UNSET:
            field_dict["timeout_sec"] = timeout_sec
        if integrations is not UNSET:
            field_dict["integrations"] = integrations
        if ai_budget_millicents is not UNSET:
            field_dict["ai_budget_millicents"] = ai_budget_millicents
        if deliveries is not UNSET:
            field_dict["deliveries"] = deliveries
        if pause_during_model_calls is not UNSET:
            field_dict["pause_during_model_calls"] = pause_during_model_calls
        if capability_policy is not UNSET:
            field_dict["capability_policy"] = capability_policy
        if record_content is not UNSET:
            field_dict["record_content"] = record_content
        if keep_workspace is not UNSET:
            field_dict["keep_workspace"] = keep_workspace
        if loop_limit is not UNSET:
            field_dict["loop_limit"] = loop_limit
        if fanout is not UNSET:
            field_dict["fanout"] = fanout
        if memory is not UNSET:
            field_dict["memory"] = memory
        if scoring is not UNSET:
            field_dict["scoring"] = scoring
        if checkpoints is not UNSET:
            field_dict["checkpoints"] = checkpoints
        if result_schema is not UNSET:
            field_dict["result_schema"] = result_schema

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.create_hosted_agent_request_integrations import CreateHostedAgentRequestIntegrations
        from ..models.hosted_agent_capability_policy import HostedAgentCapabilityPolicy
        from ..models.hosted_agent_delivery import HostedAgentDelivery
        from ..models.hosted_agent_fanout import HostedAgentFanout
        from ..models.hosted_agent_harness import HostedAgentHarness
        from ..models.hosted_agent_memory import HostedAgentMemory
        from ..models.hosted_agent_scoring import HostedAgentScoring

        d = dict(src_dict)
        name = d.pop("name")

        harness = HostedAgentHarness.from_dict(d.pop("harness"))

        description = d.pop("description", UNSET)

        prompt_template = d.pop("prompt_template", UNSET)

        ram_mb = d.pop("ram_mb", UNSET)

        timeout_sec = d.pop("timeout_sec", UNSET)

        _integrations = d.pop("integrations", UNSET)
        integrations: CreateHostedAgentRequestIntegrations | Unset
        if isinstance(_integrations, Unset):
            integrations = UNSET
        else:
            integrations = CreateHostedAgentRequestIntegrations.from_dict(_integrations)

        ai_budget_millicents = d.pop("ai_budget_millicents", UNSET)

        _deliveries = d.pop("deliveries", UNSET)
        deliveries: list[HostedAgentDelivery] | Unset = UNSET
        if _deliveries is not UNSET:
            deliveries = []
            for deliveries_item_data in _deliveries:
                deliveries_item = HostedAgentDelivery.from_dict(deliveries_item_data)

                deliveries.append(deliveries_item)

        pause_during_model_calls = d.pop("pause_during_model_calls", UNSET)

        _capability_policy = d.pop("capability_policy", UNSET)
        capability_policy: HostedAgentCapabilityPolicy | Unset
        if isinstance(_capability_policy, Unset):
            capability_policy = UNSET
        else:
            capability_policy = HostedAgentCapabilityPolicy.from_dict(_capability_policy)

        record_content = d.pop("record_content", UNSET)

        keep_workspace = d.pop("keep_workspace", UNSET)

        loop_limit = d.pop("loop_limit", UNSET)

        _fanout = d.pop("fanout", UNSET)
        fanout: HostedAgentFanout | Unset
        if isinstance(_fanout, Unset):
            fanout = UNSET
        else:
            fanout = HostedAgentFanout.from_dict(_fanout)

        _memory = d.pop("memory", UNSET)
        memory: HostedAgentMemory | Unset
        if isinstance(_memory, Unset):
            memory = UNSET
        else:
            memory = HostedAgentMemory.from_dict(_memory)

        _scoring = d.pop("scoring", UNSET)
        scoring: HostedAgentScoring | Unset
        if isinstance(_scoring, Unset):
            scoring = UNSET
        else:
            scoring = HostedAgentScoring.from_dict(_scoring)

        checkpoints = d.pop("checkpoints", UNSET)

        result_schema = d.pop("result_schema", UNSET)

        create_hosted_agent_request = cls(
            name=name,
            harness=harness,
            description=description,
            prompt_template=prompt_template,
            ram_mb=ram_mb,
            timeout_sec=timeout_sec,
            integrations=integrations,
            ai_budget_millicents=ai_budget_millicents,
            deliveries=deliveries,
            pause_during_model_calls=pause_during_model_calls,
            capability_policy=capability_policy,
            record_content=record_content,
            keep_workspace=keep_workspace,
            loop_limit=loop_limit,
            fanout=fanout,
            memory=memory,
            scoring=scoring,
            checkpoints=checkpoints,
            result_schema=result_schema,
        )

        create_hosted_agent_request.additional_properties = d
        return create_hosted_agent_request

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
