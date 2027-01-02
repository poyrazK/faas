from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar, cast

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.sandbox_state import SandboxState, check_sandbox_state
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.sandbox_browser_request_rule import SandboxBrowserRequestRule
    from ..models.sandbox_credential_view import SandboxCredentialView
    from ..models.sandbox_geolocation import SandboxGeolocation
    from ..models.sandbox_labels import SandboxLabels
    from ..models.sandbox_network import SandboxNetwork
    from ..models.sandbox_outcome import SandboxOutcome
    from ..models.sandbox_viewport import SandboxViewport


T = TypeVar("T", bound="Sandbox")


@_attrs_define
class Sandbox:
    """A sandbox session. Create requests and single reads of a live session include a short-lived session token."""

    id: str
    state: SandboxState
    kind: str
    preset: str
    ram_mb: int
    network: SandboxNetwork
    """What a sandbox session can reach on the internet."""
    idle_timeout_s: int
    expires_at: datetime.datetime
    labels: SandboxLabels
    created_at: datetime.datetime
    updated_at: datetime.datetime
    name: str | Unset = UNSET
    reused: bool | Unset = UNSET
    tenant: str | Unset = UNSET
    paused_retention_s: int | Unset = UNSET
    outcome: SandboxOutcome | Unset = UNSET
    """Why a sandbox session ended, or why its last resume failed."""
    ended_in_error: bool | Unset = UNSET
    close_requested_at: datetime.datetime | Unset = UNSET
    closed_at: datetime.datetime | Unset = UNSET
    token: str | Unset = UNSET
    token_expires_at: datetime.datetime | Unset = UNSET
    identity: str | Unset = UNSET
    snapshot_id: str | Unset = UNSET
    image: str | Unset = UNSET
    template: str | Unset = UNSET
    browser: bool | Unset = UNSET
    resolution: str | Unset = UNSET
    vcpu: int | Unset = UNSET
    volume_gb: int | Unset = UNSET
    pause_requested_at: datetime.datetime | Unset = UNSET
    resume_requested_at: datetime.datetime | Unset = UNSET
    paused_at: datetime.datetime | Unset = UNSET
    durability: str | Unset = UNSET
    pause_mode: str | Unset = UNSET
    resumed_cold: bool | Unset = UNSET
    forked_from: str | Unset = UNSET
    created_by_key_id: str | Unset = UNSET
    stored_bytes: int | Unset = UNSET
    locale: str | Unset = UNSET
    timezone: str | Unset = UNSET
    geolocation: SandboxGeolocation | Unset = UNSET
    """The location web pages see. Accuracy is in metres."""
    device: str | Unset = UNSET
    viewport: SandboxViewport | Unset = UNSET
    """The page size in CSS pixels, its scale and whether the device is mobile."""
    user_agent: str | Unset = UNSET
    capture_bodies: bool | Unset = UNSET
    allow_payment_frames: bool | Unset = UNSET
    signed_requests: bool | Unset = UNSET
    dialogs: str | Unset = UNSET
    request_rules: list[SandboxBrowserRequestRule] | Unset = UNSET
    block_resource_types: list[str] | Unset = UNSET
    credentials: list[SandboxCredentialView] | Unset = UNSET
    docker: bool | Unset = UNSET
    record: bool | Unset = UNSET
    max_actions: int | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        id = self.id

        state: str = self.state

        kind = self.kind

        preset = self.preset

        ram_mb = self.ram_mb

        network = self.network.to_dict()

        idle_timeout_s = self.idle_timeout_s

        expires_at = self.expires_at.isoformat()

        labels = self.labels.to_dict()

        created_at = self.created_at.isoformat()

        updated_at = self.updated_at.isoformat()

        name = self.name

        reused = self.reused

        tenant = self.tenant

        paused_retention_s = self.paused_retention_s

        outcome: dict[str, Any] | Unset = UNSET
        if not isinstance(self.outcome, Unset):
            outcome = self.outcome.to_dict()

        ended_in_error = self.ended_in_error

        close_requested_at: str | Unset = UNSET
        if not isinstance(self.close_requested_at, Unset):
            close_requested_at = self.close_requested_at.isoformat()

        closed_at: str | Unset = UNSET
        if not isinstance(self.closed_at, Unset):
            closed_at = self.closed_at.isoformat()

        token = self.token

        token_expires_at: str | Unset = UNSET
        if not isinstance(self.token_expires_at, Unset):
            token_expires_at = self.token_expires_at.isoformat()

        identity = self.identity

        snapshot_id = self.snapshot_id

        image = self.image

        template = self.template

        browser = self.browser

        resolution = self.resolution

        vcpu = self.vcpu

        volume_gb = self.volume_gb

        pause_requested_at: str | Unset = UNSET
        if not isinstance(self.pause_requested_at, Unset):
            pause_requested_at = self.pause_requested_at.isoformat()

        resume_requested_at: str | Unset = UNSET
        if not isinstance(self.resume_requested_at, Unset):
            resume_requested_at = self.resume_requested_at.isoformat()

        paused_at: str | Unset = UNSET
        if not isinstance(self.paused_at, Unset):
            paused_at = self.paused_at.isoformat()

        durability = self.durability

        pause_mode = self.pause_mode

        resumed_cold = self.resumed_cold

        forked_from = self.forked_from

        created_by_key_id = self.created_by_key_id

        stored_bytes = self.stored_bytes

        locale = self.locale

        timezone = self.timezone

        geolocation: dict[str, Any] | Unset = UNSET
        if not isinstance(self.geolocation, Unset):
            geolocation = self.geolocation.to_dict()

        device = self.device

        viewport: dict[str, Any] | Unset = UNSET
        if not isinstance(self.viewport, Unset):
            viewport = self.viewport.to_dict()

        user_agent = self.user_agent

        capture_bodies = self.capture_bodies

        allow_payment_frames = self.allow_payment_frames

        signed_requests = self.signed_requests

        dialogs = self.dialogs

        request_rules: list[dict[str, Any]] | Unset = UNSET
        if not isinstance(self.request_rules, Unset):
            request_rules = []
            for request_rules_item_data in self.request_rules:
                request_rules_item = request_rules_item_data.to_dict()
                request_rules.append(request_rules_item)

        block_resource_types: list[str] | Unset = UNSET
        if not isinstance(self.block_resource_types, Unset):
            block_resource_types = self.block_resource_types

        credentials: list[dict[str, Any]] | Unset = UNSET
        if not isinstance(self.credentials, Unset):
            credentials = []
            for credentials_item_data in self.credentials:
                credentials_item = credentials_item_data.to_dict()
                credentials.append(credentials_item)

        docker = self.docker

        record = self.record

        max_actions = self.max_actions

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "id": id,
                "state": state,
                "kind": kind,
                "preset": preset,
                "ram_mb": ram_mb,
                "network": network,
                "idle_timeout_s": idle_timeout_s,
                "expires_at": expires_at,
                "labels": labels,
                "created_at": created_at,
                "updated_at": updated_at,
            }
        )
        if name is not UNSET:
            field_dict["name"] = name
        if reused is not UNSET:
            field_dict["reused"] = reused
        if tenant is not UNSET:
            field_dict["tenant"] = tenant
        if paused_retention_s is not UNSET:
            field_dict["paused_retention_s"] = paused_retention_s
        if outcome is not UNSET:
            field_dict["outcome"] = outcome
        if ended_in_error is not UNSET:
            field_dict["ended_in_error"] = ended_in_error
        if close_requested_at is not UNSET:
            field_dict["close_requested_at"] = close_requested_at
        if closed_at is not UNSET:
            field_dict["closed_at"] = closed_at
        if token is not UNSET:
            field_dict["token"] = token
        if token_expires_at is not UNSET:
            field_dict["token_expires_at"] = token_expires_at
        if identity is not UNSET:
            field_dict["identity"] = identity
        if snapshot_id is not UNSET:
            field_dict["snapshot_id"] = snapshot_id
        if image is not UNSET:
            field_dict["image"] = image
        if template is not UNSET:
            field_dict["template"] = template
        if browser is not UNSET:
            field_dict["browser"] = browser
        if resolution is not UNSET:
            field_dict["resolution"] = resolution
        if vcpu is not UNSET:
            field_dict["vcpu"] = vcpu
        if volume_gb is not UNSET:
            field_dict["volume_gb"] = volume_gb
        if pause_requested_at is not UNSET:
            field_dict["pause_requested_at"] = pause_requested_at
        if resume_requested_at is not UNSET:
            field_dict["resume_requested_at"] = resume_requested_at
        if paused_at is not UNSET:
            field_dict["paused_at"] = paused_at
        if durability is not UNSET:
            field_dict["durability"] = durability
        if pause_mode is not UNSET:
            field_dict["pause_mode"] = pause_mode
        if resumed_cold is not UNSET:
            field_dict["resumed_cold"] = resumed_cold
        if forked_from is not UNSET:
            field_dict["forked_from"] = forked_from
        if created_by_key_id is not UNSET:
            field_dict["created_by_key_id"] = created_by_key_id
        if stored_bytes is not UNSET:
            field_dict["stored_bytes"] = stored_bytes
        if locale is not UNSET:
            field_dict["locale"] = locale
        if timezone is not UNSET:
            field_dict["timezone"] = timezone
        if geolocation is not UNSET:
            field_dict["geolocation"] = geolocation
        if device is not UNSET:
            field_dict["device"] = device
        if viewport is not UNSET:
            field_dict["viewport"] = viewport
        if user_agent is not UNSET:
            field_dict["user_agent"] = user_agent
        if capture_bodies is not UNSET:
            field_dict["capture_bodies"] = capture_bodies
        if allow_payment_frames is not UNSET:
            field_dict["allow_payment_frames"] = allow_payment_frames
        if signed_requests is not UNSET:
            field_dict["signed_requests"] = signed_requests
        if dialogs is not UNSET:
            field_dict["dialogs"] = dialogs
        if request_rules is not UNSET:
            field_dict["request_rules"] = request_rules
        if block_resource_types is not UNSET:
            field_dict["block_resource_types"] = block_resource_types
        if credentials is not UNSET:
            field_dict["credentials"] = credentials
        if docker is not UNSET:
            field_dict["docker"] = docker
        if record is not UNSET:
            field_dict["record"] = record
        if max_actions is not UNSET:
            field_dict["max_actions"] = max_actions

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.sandbox_browser_request_rule import SandboxBrowserRequestRule
        from ..models.sandbox_credential_view import SandboxCredentialView
        from ..models.sandbox_geolocation import SandboxGeolocation
        from ..models.sandbox_labels import SandboxLabels
        from ..models.sandbox_network import SandboxNetwork
        from ..models.sandbox_outcome import SandboxOutcome
        from ..models.sandbox_viewport import SandboxViewport

        d = dict(src_dict)
        id = d.pop("id")

        state = check_sandbox_state(d.pop("state"))

        kind = d.pop("kind")

        preset = d.pop("preset")

        ram_mb = d.pop("ram_mb")

        network = SandboxNetwork.from_dict(d.pop("network"))

        idle_timeout_s = d.pop("idle_timeout_s")

        expires_at = datetime.datetime.fromisoformat(d.pop("expires_at"))

        labels = SandboxLabels.from_dict(d.pop("labels"))

        created_at = datetime.datetime.fromisoformat(d.pop("created_at"))

        updated_at = datetime.datetime.fromisoformat(d.pop("updated_at"))

        name = d.pop("name", UNSET)

        reused = d.pop("reused", UNSET)

        tenant = d.pop("tenant", UNSET)

        paused_retention_s = d.pop("paused_retention_s", UNSET)

        _outcome = d.pop("outcome", UNSET)
        outcome: SandboxOutcome | Unset
        if isinstance(_outcome, Unset):
            outcome = UNSET
        else:
            outcome = SandboxOutcome.from_dict(_outcome)

        ended_in_error = d.pop("ended_in_error", UNSET)

        _close_requested_at = d.pop("close_requested_at", UNSET)
        close_requested_at: datetime.datetime | Unset
        if isinstance(_close_requested_at, Unset):
            close_requested_at = UNSET
        else:
            close_requested_at = datetime.datetime.fromisoformat(_close_requested_at)

        _closed_at = d.pop("closed_at", UNSET)
        closed_at: datetime.datetime | Unset
        if isinstance(_closed_at, Unset):
            closed_at = UNSET
        else:
            closed_at = datetime.datetime.fromisoformat(_closed_at)

        token = d.pop("token", UNSET)

        _token_expires_at = d.pop("token_expires_at", UNSET)
        token_expires_at: datetime.datetime | Unset
        if isinstance(_token_expires_at, Unset):
            token_expires_at = UNSET
        else:
            token_expires_at = datetime.datetime.fromisoformat(_token_expires_at)

        identity = d.pop("identity", UNSET)

        snapshot_id = d.pop("snapshot_id", UNSET)

        image = d.pop("image", UNSET)

        template = d.pop("template", UNSET)

        browser = d.pop("browser", UNSET)

        resolution = d.pop("resolution", UNSET)

        vcpu = d.pop("vcpu", UNSET)

        volume_gb = d.pop("volume_gb", UNSET)

        _pause_requested_at = d.pop("pause_requested_at", UNSET)
        pause_requested_at: datetime.datetime | Unset
        if isinstance(_pause_requested_at, Unset):
            pause_requested_at = UNSET
        else:
            pause_requested_at = datetime.datetime.fromisoformat(_pause_requested_at)

        _resume_requested_at = d.pop("resume_requested_at", UNSET)
        resume_requested_at: datetime.datetime | Unset
        if isinstance(_resume_requested_at, Unset):
            resume_requested_at = UNSET
        else:
            resume_requested_at = datetime.datetime.fromisoformat(_resume_requested_at)

        _paused_at = d.pop("paused_at", UNSET)
        paused_at: datetime.datetime | Unset
        if isinstance(_paused_at, Unset):
            paused_at = UNSET
        else:
            paused_at = datetime.datetime.fromisoformat(_paused_at)

        durability = d.pop("durability", UNSET)

        pause_mode = d.pop("pause_mode", UNSET)

        resumed_cold = d.pop("resumed_cold", UNSET)

        forked_from = d.pop("forked_from", UNSET)

        created_by_key_id = d.pop("created_by_key_id", UNSET)

        stored_bytes = d.pop("stored_bytes", UNSET)

        locale = d.pop("locale", UNSET)

        timezone = d.pop("timezone", UNSET)

        _geolocation = d.pop("geolocation", UNSET)
        geolocation: SandboxGeolocation | Unset
        if isinstance(_geolocation, Unset):
            geolocation = UNSET
        else:
            geolocation = SandboxGeolocation.from_dict(_geolocation)

        device = d.pop("device", UNSET)

        _viewport = d.pop("viewport", UNSET)
        viewport: SandboxViewport | Unset
        if isinstance(_viewport, Unset):
            viewport = UNSET
        else:
            viewport = SandboxViewport.from_dict(_viewport)

        user_agent = d.pop("user_agent", UNSET)

        capture_bodies = d.pop("capture_bodies", UNSET)

        allow_payment_frames = d.pop("allow_payment_frames", UNSET)

        signed_requests = d.pop("signed_requests", UNSET)

        dialogs = d.pop("dialogs", UNSET)

        _request_rules = d.pop("request_rules", UNSET)
        request_rules: list[SandboxBrowserRequestRule] | Unset = UNSET
        if _request_rules is not UNSET:
            request_rules = []
            for request_rules_item_data in _request_rules:
                request_rules_item = SandboxBrowserRequestRule.from_dict(request_rules_item_data)

                request_rules.append(request_rules_item)

        block_resource_types = cast(list[str], d.pop("block_resource_types", UNSET))

        _credentials = d.pop("credentials", UNSET)
        credentials: list[SandboxCredentialView] | Unset = UNSET
        if _credentials is not UNSET:
            credentials = []
            for credentials_item_data in _credentials:
                credentials_item = SandboxCredentialView.from_dict(credentials_item_data)

                credentials.append(credentials_item)

        docker = d.pop("docker", UNSET)

        record = d.pop("record", UNSET)

        max_actions = d.pop("max_actions", UNSET)

        sandbox = cls(
            id=id,
            state=state,
            kind=kind,
            preset=preset,
            ram_mb=ram_mb,
            network=network,
            idle_timeout_s=idle_timeout_s,
            expires_at=expires_at,
            labels=labels,
            created_at=created_at,
            updated_at=updated_at,
            name=name,
            reused=reused,
            tenant=tenant,
            paused_retention_s=paused_retention_s,
            outcome=outcome,
            ended_in_error=ended_in_error,
            close_requested_at=close_requested_at,
            closed_at=closed_at,
            token=token,
            token_expires_at=token_expires_at,
            identity=identity,
            snapshot_id=snapshot_id,
            image=image,
            template=template,
            browser=browser,
            resolution=resolution,
            vcpu=vcpu,
            volume_gb=volume_gb,
            pause_requested_at=pause_requested_at,
            resume_requested_at=resume_requested_at,
            paused_at=paused_at,
            durability=durability,
            pause_mode=pause_mode,
            resumed_cold=resumed_cold,
            forked_from=forked_from,
            created_by_key_id=created_by_key_id,
            stored_bytes=stored_bytes,
            locale=locale,
            timezone=timezone,
            geolocation=geolocation,
            device=device,
            viewport=viewport,
            user_agent=user_agent,
            capture_bodies=capture_bodies,
            allow_payment_frames=allow_payment_frames,
            signed_requests=signed_requests,
            dialogs=dialogs,
            request_rules=request_rules,
            block_resource_types=block_resource_types,
            credentials=credentials,
            docker=docker,
            record=record,
            max_actions=max_actions,
        )

        sandbox.additional_properties = d
        return sandbox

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
