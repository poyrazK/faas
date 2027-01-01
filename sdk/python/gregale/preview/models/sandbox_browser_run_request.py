from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar, cast

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.sandbox_browser_profile_ref import SandboxBrowserProfileRef
    from ..models.sandbox_browser_request_rule import SandboxBrowserRequestRule
    from ..models.sandbox_browser_run_request_inputs import SandboxBrowserRunRequestInputs
    from ..models.sandbox_browser_run_request_labels import SandboxBrowserRunRequestLabels
    from ..models.sandbox_credential import SandboxCredential
    from ..models.sandbox_network import SandboxNetwork


T = TypeVar("T", bound="SandboxBrowserRunRequest")


@_attrs_define
class SandboxBrowserRunRequest:
    """A goal, a start page and the browser session to open for the run."""

    integration_id: str
    model: str
    goal: str | Unset = UNSET
    schema: Any | Unset = UNSET
    max_steps: int | Unset = UNSET
    view: str | Unset = UNSET
    confirm: str | Unset = UNSET
    recipe: str | Unset = UNSET
    inputs: SandboxBrowserRunRequestInputs | Unset = UNSET
    skip_answer: bool | Unset = UNSET
    start_url: str | Unset = UNSET
    browser_profile: SandboxBrowserProfileRef | Unset = UNSET
    """A saved profile and whether the session can change it."""
    network: SandboxNetwork | Unset = UNSET
    """What a sandbox session can reach on the internet."""
    device: str | Unset = UNSET
    locale: str | Unset = UNSET
    timezone: str | Unset = UNSET
    request_rules: list[SandboxBrowserRequestRule] | Unset = UNSET
    block_resource_types: list[str] | Unset = UNSET
    record: bool | Unset = UNSET
    signed_requests: bool | Unset = UNSET
    lifetime_s: int | Unset = UNSET
    labels: SandboxBrowserRunRequestLabels | Unset = UNSET
    credentials: list[SandboxCredential] | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        integration_id = self.integration_id

        model = self.model

        goal = self.goal

        schema = self.schema

        max_steps = self.max_steps

        view = self.view

        confirm = self.confirm

        recipe = self.recipe

        inputs: dict[str, Any] | Unset = UNSET
        if not isinstance(self.inputs, Unset):
            inputs = self.inputs.to_dict()

        skip_answer = self.skip_answer

        start_url = self.start_url

        browser_profile: dict[str, Any] | Unset = UNSET
        if not isinstance(self.browser_profile, Unset):
            browser_profile = self.browser_profile.to_dict()

        network: dict[str, Any] | Unset = UNSET
        if not isinstance(self.network, Unset):
            network = self.network.to_dict()

        device = self.device

        locale = self.locale

        timezone = self.timezone

        request_rules: list[dict[str, Any]] | Unset = UNSET
        if not isinstance(self.request_rules, Unset):
            request_rules = []
            for request_rules_item_data in self.request_rules:
                request_rules_item = request_rules_item_data.to_dict()
                request_rules.append(request_rules_item)

        block_resource_types: list[str] | Unset = UNSET
        if not isinstance(self.block_resource_types, Unset):
            block_resource_types = self.block_resource_types

        record = self.record

        signed_requests = self.signed_requests

        lifetime_s = self.lifetime_s

        labels: dict[str, Any] | Unset = UNSET
        if not isinstance(self.labels, Unset):
            labels = self.labels.to_dict()

        credentials: list[dict[str, Any]] | Unset = UNSET
        if not isinstance(self.credentials, Unset):
            credentials = []
            for credentials_item_data in self.credentials:
                credentials_item = credentials_item_data.to_dict()
                credentials.append(credentials_item)

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "integration_id": integration_id,
                "model": model,
            }
        )
        if goal is not UNSET:
            field_dict["goal"] = goal
        if schema is not UNSET:
            field_dict["schema"] = schema
        if max_steps is not UNSET:
            field_dict["max_steps"] = max_steps
        if view is not UNSET:
            field_dict["view"] = view
        if confirm is not UNSET:
            field_dict["confirm"] = confirm
        if recipe is not UNSET:
            field_dict["recipe"] = recipe
        if inputs is not UNSET:
            field_dict["inputs"] = inputs
        if skip_answer is not UNSET:
            field_dict["skip_answer"] = skip_answer
        if start_url is not UNSET:
            field_dict["start_url"] = start_url
        if browser_profile is not UNSET:
            field_dict["browser_profile"] = browser_profile
        if network is not UNSET:
            field_dict["network"] = network
        if device is not UNSET:
            field_dict["device"] = device
        if locale is not UNSET:
            field_dict["locale"] = locale
        if timezone is not UNSET:
            field_dict["timezone"] = timezone
        if request_rules is not UNSET:
            field_dict["request_rules"] = request_rules
        if block_resource_types is not UNSET:
            field_dict["block_resource_types"] = block_resource_types
        if record is not UNSET:
            field_dict["record"] = record
        if signed_requests is not UNSET:
            field_dict["signed_requests"] = signed_requests
        if lifetime_s is not UNSET:
            field_dict["lifetime_s"] = lifetime_s
        if labels is not UNSET:
            field_dict["labels"] = labels
        if credentials is not UNSET:
            field_dict["credentials"] = credentials

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.sandbox_browser_profile_ref import SandboxBrowserProfileRef
        from ..models.sandbox_browser_request_rule import SandboxBrowserRequestRule
        from ..models.sandbox_browser_run_request_inputs import SandboxBrowserRunRequestInputs
        from ..models.sandbox_browser_run_request_labels import SandboxBrowserRunRequestLabels
        from ..models.sandbox_credential import SandboxCredential
        from ..models.sandbox_network import SandboxNetwork

        d = dict(src_dict)
        integration_id = d.pop("integration_id")

        model = d.pop("model")

        goal = d.pop("goal", UNSET)

        schema = d.pop("schema", UNSET)

        max_steps = d.pop("max_steps", UNSET)

        view = d.pop("view", UNSET)

        confirm = d.pop("confirm", UNSET)

        recipe = d.pop("recipe", UNSET)

        _inputs = d.pop("inputs", UNSET)
        inputs: SandboxBrowserRunRequestInputs | Unset
        if isinstance(_inputs, Unset):
            inputs = UNSET
        else:
            inputs = SandboxBrowserRunRequestInputs.from_dict(_inputs)

        skip_answer = d.pop("skip_answer", UNSET)

        start_url = d.pop("start_url", UNSET)

        _browser_profile = d.pop("browser_profile", UNSET)
        browser_profile: SandboxBrowserProfileRef | Unset
        if isinstance(_browser_profile, Unset):
            browser_profile = UNSET
        else:
            browser_profile = SandboxBrowserProfileRef.from_dict(_browser_profile)

        _network = d.pop("network", UNSET)
        network: SandboxNetwork | Unset
        if isinstance(_network, Unset):
            network = UNSET
        else:
            network = SandboxNetwork.from_dict(_network)

        device = d.pop("device", UNSET)

        locale = d.pop("locale", UNSET)

        timezone = d.pop("timezone", UNSET)

        _request_rules = d.pop("request_rules", UNSET)
        request_rules: list[SandboxBrowserRequestRule] | Unset = UNSET
        if _request_rules is not UNSET:
            request_rules = []
            for request_rules_item_data in _request_rules:
                request_rules_item = SandboxBrowserRequestRule.from_dict(request_rules_item_data)

                request_rules.append(request_rules_item)

        block_resource_types = cast(list[str], d.pop("block_resource_types", UNSET))

        record = d.pop("record", UNSET)

        signed_requests = d.pop("signed_requests", UNSET)

        lifetime_s = d.pop("lifetime_s", UNSET)

        _labels = d.pop("labels", UNSET)
        labels: SandboxBrowserRunRequestLabels | Unset
        if isinstance(_labels, Unset):
            labels = UNSET
        else:
            labels = SandboxBrowserRunRequestLabels.from_dict(_labels)

        _credentials = d.pop("credentials", UNSET)
        credentials: list[SandboxCredential] | Unset = UNSET
        if _credentials is not UNSET:
            credentials = []
            for credentials_item_data in _credentials:
                credentials_item = SandboxCredential.from_dict(credentials_item_data)

                credentials.append(credentials_item)

        sandbox_browser_run_request = cls(
            integration_id=integration_id,
            model=model,
            goal=goal,
            schema=schema,
            max_steps=max_steps,
            view=view,
            confirm=confirm,
            recipe=recipe,
            inputs=inputs,
            skip_answer=skip_answer,
            start_url=start_url,
            browser_profile=browser_profile,
            network=network,
            device=device,
            locale=locale,
            timezone=timezone,
            request_rules=request_rules,
            block_resource_types=block_resource_types,
            record=record,
            signed_requests=signed_requests,
            lifetime_s=lifetime_s,
            labels=labels,
            credentials=credentials,
        )

        sandbox_browser_run_request.additional_properties = d
        return sandbox_browser_run_request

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
