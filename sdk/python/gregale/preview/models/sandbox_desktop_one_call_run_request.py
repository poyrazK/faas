from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar, cast

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.sandbox_browser_profile_ref import SandboxBrowserProfileRef
    from ..models.sandbox_credential import SandboxCredential
    from ..models.sandbox_desktop_one_call_run_request_inputs import SandboxDesktopOneCallRunRequestInputs
    from ..models.sandbox_desktop_one_call_run_request_labels import SandboxDesktopOneCallRunRequestLabels
    from ..models.sandbox_network import SandboxNetwork


T = TypeVar("T", bound="SandboxDesktopOneCallRunRequest")


@_attrs_define
class SandboxDesktopOneCallRunRequest:
    """A goal and the desktop session to open for the run."""

    goal: str
    integration_id: str
    model: str
    schema: Any | Unset = UNSET
    max_steps: int | Unset = UNSET
    view: str | Unset = UNSET
    confirm: str | Unset = UNSET
    recipe: str | Unset = UNSET
    inputs: SandboxDesktopOneCallRunRequestInputs | Unset = UNSET
    skip_answer: bool | Unset = UNSET
    resolution: str | Unset = UNSET
    desktop_profile: SandboxBrowserProfileRef | Unset = UNSET
    """A saved profile and whether the session can change it."""
    network: SandboxNetwork | Unset = UNSET
    """What a sandbox session can reach on the internet."""
    locale: str | Unset = UNSET
    timezone: str | Unset = UNSET
    ram_mb: int | Unset = UNSET
    record: bool | Unset = UNSET
    lifetime_s: int | Unset = UNSET
    labels: SandboxDesktopOneCallRunRequestLabels | Unset = UNSET
    snapshot_id: str | Unset = UNSET
    files: list[str] | Unset = UNSET
    credentials: list[SandboxCredential] | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        goal = self.goal

        integration_id = self.integration_id

        model = self.model

        schema = self.schema

        max_steps = self.max_steps

        view = self.view

        confirm = self.confirm

        recipe = self.recipe

        inputs: dict[str, Any] | Unset = UNSET
        if not isinstance(self.inputs, Unset):
            inputs = self.inputs.to_dict()

        skip_answer = self.skip_answer

        resolution = self.resolution

        desktop_profile: dict[str, Any] | Unset = UNSET
        if not isinstance(self.desktop_profile, Unset):
            desktop_profile = self.desktop_profile.to_dict()

        network: dict[str, Any] | Unset = UNSET
        if not isinstance(self.network, Unset):
            network = self.network.to_dict()

        locale = self.locale

        timezone = self.timezone

        ram_mb = self.ram_mb

        record = self.record

        lifetime_s = self.lifetime_s

        labels: dict[str, Any] | Unset = UNSET
        if not isinstance(self.labels, Unset):
            labels = self.labels.to_dict()

        snapshot_id = self.snapshot_id

        files: list[str] | Unset = UNSET
        if not isinstance(self.files, Unset):
            files = self.files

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
                "goal": goal,
                "integration_id": integration_id,
                "model": model,
            }
        )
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
        if resolution is not UNSET:
            field_dict["resolution"] = resolution
        if desktop_profile is not UNSET:
            field_dict["desktop_profile"] = desktop_profile
        if network is not UNSET:
            field_dict["network"] = network
        if locale is not UNSET:
            field_dict["locale"] = locale
        if timezone is not UNSET:
            field_dict["timezone"] = timezone
        if ram_mb is not UNSET:
            field_dict["ram_mb"] = ram_mb
        if record is not UNSET:
            field_dict["record"] = record
        if lifetime_s is not UNSET:
            field_dict["lifetime_s"] = lifetime_s
        if labels is not UNSET:
            field_dict["labels"] = labels
        if snapshot_id is not UNSET:
            field_dict["snapshot_id"] = snapshot_id
        if files is not UNSET:
            field_dict["files"] = files
        if credentials is not UNSET:
            field_dict["credentials"] = credentials

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.sandbox_browser_profile_ref import SandboxBrowserProfileRef
        from ..models.sandbox_credential import SandboxCredential
        from ..models.sandbox_desktop_one_call_run_request_inputs import SandboxDesktopOneCallRunRequestInputs
        from ..models.sandbox_desktop_one_call_run_request_labels import SandboxDesktopOneCallRunRequestLabels
        from ..models.sandbox_network import SandboxNetwork

        d = dict(src_dict)
        goal = d.pop("goal")

        integration_id = d.pop("integration_id")

        model = d.pop("model")

        schema = d.pop("schema", UNSET)

        max_steps = d.pop("max_steps", UNSET)

        view = d.pop("view", UNSET)

        confirm = d.pop("confirm", UNSET)

        recipe = d.pop("recipe", UNSET)

        _inputs = d.pop("inputs", UNSET)
        inputs: SandboxDesktopOneCallRunRequestInputs | Unset
        if isinstance(_inputs, Unset):
            inputs = UNSET
        else:
            inputs = SandboxDesktopOneCallRunRequestInputs.from_dict(_inputs)

        skip_answer = d.pop("skip_answer", UNSET)

        resolution = d.pop("resolution", UNSET)

        _desktop_profile = d.pop("desktop_profile", UNSET)
        desktop_profile: SandboxBrowserProfileRef | Unset
        if isinstance(_desktop_profile, Unset):
            desktop_profile = UNSET
        else:
            desktop_profile = SandboxBrowserProfileRef.from_dict(_desktop_profile)

        _network = d.pop("network", UNSET)
        network: SandboxNetwork | Unset
        if isinstance(_network, Unset):
            network = UNSET
        else:
            network = SandboxNetwork.from_dict(_network)

        locale = d.pop("locale", UNSET)

        timezone = d.pop("timezone", UNSET)

        ram_mb = d.pop("ram_mb", UNSET)

        record = d.pop("record", UNSET)

        lifetime_s = d.pop("lifetime_s", UNSET)

        _labels = d.pop("labels", UNSET)
        labels: SandboxDesktopOneCallRunRequestLabels | Unset
        if isinstance(_labels, Unset):
            labels = UNSET
        else:
            labels = SandboxDesktopOneCallRunRequestLabels.from_dict(_labels)

        snapshot_id = d.pop("snapshot_id", UNSET)

        files = cast(list[str], d.pop("files", UNSET))

        _credentials = d.pop("credentials", UNSET)
        credentials: list[SandboxCredential] | Unset = UNSET
        if _credentials is not UNSET:
            credentials = []
            for credentials_item_data in _credentials:
                credentials_item = SandboxCredential.from_dict(credentials_item_data)

                credentials.append(credentials_item)

        sandbox_desktop_one_call_run_request = cls(
            goal=goal,
            integration_id=integration_id,
            model=model,
            schema=schema,
            max_steps=max_steps,
            view=view,
            confirm=confirm,
            recipe=recipe,
            inputs=inputs,
            skip_answer=skip_answer,
            resolution=resolution,
            desktop_profile=desktop_profile,
            network=network,
            locale=locale,
            timezone=timezone,
            ram_mb=ram_mb,
            record=record,
            lifetime_s=lifetime_s,
            labels=labels,
            snapshot_id=snapshot_id,
            files=files,
            credentials=credentials,
        )

        sandbox_desktop_one_call_run_request.additional_properties = d
        return sandbox_desktop_one_call_run_request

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
