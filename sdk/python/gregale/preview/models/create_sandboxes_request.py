from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar, cast

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.create_sandboxes_request_labels import CreateSandboxesRequestLabels
    from ..models.expose_sandbox_port_request import ExposeSandboxPortRequest
    from ..models.image_run_registry_auth import ImageRunRegistryAuth
    from ..models.sandbox_browser_profile_ref import SandboxBrowserProfileRef
    from ..models.sandbox_browser_request_rule import SandboxBrowserRequestRule
    from ..models.sandbox_credential import SandboxCredential
    from ..models.sandbox_geolocation import SandboxGeolocation
    from ..models.sandbox_network import SandboxNetwork
    from ..models.sandbox_registry_credentials import SandboxRegistryCredentials
    from ..models.sandbox_viewport import SandboxViewport


T = TypeVar("T", bound="CreateSandboxesRequest")


@_attrs_define
class CreateSandboxesRequest:
    """The settings of several identical sandbox sessions, and how many to start."""

    count: int
    preset: str | Unset = UNSET
    name: str | Unset = UNSET
    get_or_create: bool | Unset = UNSET
    kind: str | Unset = UNSET
    ram_mb: int | Unset = UNSET
    tenant: str | Unset = UNSET
    cli_app: str | Unset = UNSET
    identity: str | Unset = UNSET
    network: SandboxNetwork | Unset = UNSET
    """What a sandbox session can reach on the internet."""
    idle_timeout_s: int | Unset = UNSET
    lifetime_s: int | Unset = UNSET
    paused_retention_s: int | Unset = UNSET
    labels: CreateSandboxesRequestLabels | Unset = UNSET
    snapshot_id: str | Unset = UNSET
    ports: list[ExposeSandboxPortRequest] | Unset = UNSET
    image: str | Unset = UNSET
    template: str | Unset = UNSET
    browser: bool | Unset = UNSET
    resolution: str | Unset = UNSET
    browser_profile: SandboxBrowserProfileRef | Unset = UNSET
    """A saved profile and whether the session can change it."""
    desktop_profile: SandboxBrowserProfileRef | Unset = UNSET
    """A saved profile and whether the session can change it."""
    record: bool | Unset = UNSET
    max_actions: int | Unset = UNSET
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
    pull: str | Unset = UNSET
    registry_auth: ImageRunRegistryAuth | Unset = UNSET
    """Credential for a private image's registry. The API stores it sealed on the image's runner job for that
    registry host, exactly as PUT /v1/jobs/{name}/registry-credentials does, and never returns it. Every run that
    supplies it refreshes it."""
    vcpu: int | Unset = UNSET
    volume_gb: int | Unset = UNSET
    credentials: list[SandboxCredential] | Unset = UNSET
    docker: bool | Unset = UNSET
    registry_credentials: SandboxRegistryCredentials | Unset = UNSET
    """A project's stored registry credentials for Docker in the session."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        count = self.count

        preset = self.preset

        name = self.name

        get_or_create = self.get_or_create

        kind = self.kind

        ram_mb = self.ram_mb

        tenant = self.tenant

        cli_app = self.cli_app

        identity = self.identity

        network: dict[str, Any] | Unset = UNSET
        if not isinstance(self.network, Unset):
            network = self.network.to_dict()

        idle_timeout_s = self.idle_timeout_s

        lifetime_s = self.lifetime_s

        paused_retention_s = self.paused_retention_s

        labels: dict[str, Any] | Unset = UNSET
        if not isinstance(self.labels, Unset):
            labels = self.labels.to_dict()

        snapshot_id = self.snapshot_id

        ports: list[dict[str, Any]] | Unset = UNSET
        if not isinstance(self.ports, Unset):
            ports = []
            for ports_item_data in self.ports:
                ports_item = ports_item_data.to_dict()
                ports.append(ports_item)

        image = self.image

        template = self.template

        browser = self.browser

        resolution = self.resolution

        browser_profile: dict[str, Any] | Unset = UNSET
        if not isinstance(self.browser_profile, Unset):
            browser_profile = self.browser_profile.to_dict()

        desktop_profile: dict[str, Any] | Unset = UNSET
        if not isinstance(self.desktop_profile, Unset):
            desktop_profile = self.desktop_profile.to_dict()

        record = self.record

        max_actions = self.max_actions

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

        pull = self.pull

        registry_auth: dict[str, Any] | Unset = UNSET
        if not isinstance(self.registry_auth, Unset):
            registry_auth = self.registry_auth.to_dict()

        vcpu = self.vcpu

        volume_gb = self.volume_gb

        credentials: list[dict[str, Any]] | Unset = UNSET
        if not isinstance(self.credentials, Unset):
            credentials = []
            for credentials_item_data in self.credentials:
                credentials_item = credentials_item_data.to_dict()
                credentials.append(credentials_item)

        docker = self.docker

        registry_credentials: dict[str, Any] | Unset = UNSET
        if not isinstance(self.registry_credentials, Unset):
            registry_credentials = self.registry_credentials.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "count": count,
            }
        )
        if preset is not UNSET:
            field_dict["preset"] = preset
        if name is not UNSET:
            field_dict["name"] = name
        if get_or_create is not UNSET:
            field_dict["get_or_create"] = get_or_create
        if kind is not UNSET:
            field_dict["kind"] = kind
        if ram_mb is not UNSET:
            field_dict["ram_mb"] = ram_mb
        if tenant is not UNSET:
            field_dict["tenant"] = tenant
        if cli_app is not UNSET:
            field_dict["cli_app"] = cli_app
        if identity is not UNSET:
            field_dict["identity"] = identity
        if network is not UNSET:
            field_dict["network"] = network
        if idle_timeout_s is not UNSET:
            field_dict["idle_timeout_s"] = idle_timeout_s
        if lifetime_s is not UNSET:
            field_dict["lifetime_s"] = lifetime_s
        if paused_retention_s is not UNSET:
            field_dict["paused_retention_s"] = paused_retention_s
        if labels is not UNSET:
            field_dict["labels"] = labels
        if snapshot_id is not UNSET:
            field_dict["snapshot_id"] = snapshot_id
        if ports is not UNSET:
            field_dict["ports"] = ports
        if image is not UNSET:
            field_dict["image"] = image
        if template is not UNSET:
            field_dict["template"] = template
        if browser is not UNSET:
            field_dict["browser"] = browser
        if resolution is not UNSET:
            field_dict["resolution"] = resolution
        if browser_profile is not UNSET:
            field_dict["browser_profile"] = browser_profile
        if desktop_profile is not UNSET:
            field_dict["desktop_profile"] = desktop_profile
        if record is not UNSET:
            field_dict["record"] = record
        if max_actions is not UNSET:
            field_dict["max_actions"] = max_actions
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
        if pull is not UNSET:
            field_dict["pull"] = pull
        if registry_auth is not UNSET:
            field_dict["registry_auth"] = registry_auth
        if vcpu is not UNSET:
            field_dict["vcpu"] = vcpu
        if volume_gb is not UNSET:
            field_dict["volume_gb"] = volume_gb
        if credentials is not UNSET:
            field_dict["credentials"] = credentials
        if docker is not UNSET:
            field_dict["docker"] = docker
        if registry_credentials is not UNSET:
            field_dict["registry_credentials"] = registry_credentials

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.create_sandboxes_request_labels import CreateSandboxesRequestLabels
        from ..models.expose_sandbox_port_request import ExposeSandboxPortRequest
        from ..models.image_run_registry_auth import ImageRunRegistryAuth
        from ..models.sandbox_browser_profile_ref import SandboxBrowserProfileRef
        from ..models.sandbox_browser_request_rule import SandboxBrowserRequestRule
        from ..models.sandbox_credential import SandboxCredential
        from ..models.sandbox_geolocation import SandboxGeolocation
        from ..models.sandbox_network import SandboxNetwork
        from ..models.sandbox_registry_credentials import SandboxRegistryCredentials
        from ..models.sandbox_viewport import SandboxViewport

        d = dict(src_dict)
        count = d.pop("count")

        preset = d.pop("preset", UNSET)

        name = d.pop("name", UNSET)

        get_or_create = d.pop("get_or_create", UNSET)

        kind = d.pop("kind", UNSET)

        ram_mb = d.pop("ram_mb", UNSET)

        tenant = d.pop("tenant", UNSET)

        cli_app = d.pop("cli_app", UNSET)

        identity = d.pop("identity", UNSET)

        _network = d.pop("network", UNSET)
        network: SandboxNetwork | Unset
        if isinstance(_network, Unset):
            network = UNSET
        else:
            network = SandboxNetwork.from_dict(_network)

        idle_timeout_s = d.pop("idle_timeout_s", UNSET)

        lifetime_s = d.pop("lifetime_s", UNSET)

        paused_retention_s = d.pop("paused_retention_s", UNSET)

        _labels = d.pop("labels", UNSET)
        labels: CreateSandboxesRequestLabels | Unset
        if isinstance(_labels, Unset):
            labels = UNSET
        else:
            labels = CreateSandboxesRequestLabels.from_dict(_labels)

        snapshot_id = d.pop("snapshot_id", UNSET)

        _ports = d.pop("ports", UNSET)
        ports: list[ExposeSandboxPortRequest] | Unset = UNSET
        if _ports is not UNSET:
            ports = []
            for ports_item_data in _ports:
                ports_item = ExposeSandboxPortRequest.from_dict(ports_item_data)

                ports.append(ports_item)

        image = d.pop("image", UNSET)

        template = d.pop("template", UNSET)

        browser = d.pop("browser", UNSET)

        resolution = d.pop("resolution", UNSET)

        _browser_profile = d.pop("browser_profile", UNSET)
        browser_profile: SandboxBrowserProfileRef | Unset
        if isinstance(_browser_profile, Unset):
            browser_profile = UNSET
        else:
            browser_profile = SandboxBrowserProfileRef.from_dict(_browser_profile)

        _desktop_profile = d.pop("desktop_profile", UNSET)
        desktop_profile: SandboxBrowserProfileRef | Unset
        if isinstance(_desktop_profile, Unset):
            desktop_profile = UNSET
        else:
            desktop_profile = SandboxBrowserProfileRef.from_dict(_desktop_profile)

        record = d.pop("record", UNSET)

        max_actions = d.pop("max_actions", UNSET)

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

        pull = d.pop("pull", UNSET)

        _registry_auth = d.pop("registry_auth", UNSET)
        registry_auth: ImageRunRegistryAuth | Unset
        if isinstance(_registry_auth, Unset):
            registry_auth = UNSET
        else:
            registry_auth = ImageRunRegistryAuth.from_dict(_registry_auth)

        vcpu = d.pop("vcpu", UNSET)

        volume_gb = d.pop("volume_gb", UNSET)

        _credentials = d.pop("credentials", UNSET)
        credentials: list[SandboxCredential] | Unset = UNSET
        if _credentials is not UNSET:
            credentials = []
            for credentials_item_data in _credentials:
                credentials_item = SandboxCredential.from_dict(credentials_item_data)

                credentials.append(credentials_item)

        docker = d.pop("docker", UNSET)

        _registry_credentials = d.pop("registry_credentials", UNSET)
        registry_credentials: SandboxRegistryCredentials | Unset
        if isinstance(_registry_credentials, Unset):
            registry_credentials = UNSET
        else:
            registry_credentials = SandboxRegistryCredentials.from_dict(_registry_credentials)

        create_sandboxes_request = cls(
            count=count,
            preset=preset,
            name=name,
            get_or_create=get_or_create,
            kind=kind,
            ram_mb=ram_mb,
            tenant=tenant,
            cli_app=cli_app,
            identity=identity,
            network=network,
            idle_timeout_s=idle_timeout_s,
            lifetime_s=lifetime_s,
            paused_retention_s=paused_retention_s,
            labels=labels,
            snapshot_id=snapshot_id,
            ports=ports,
            image=image,
            template=template,
            browser=browser,
            resolution=resolution,
            browser_profile=browser_profile,
            desktop_profile=desktop_profile,
            record=record,
            max_actions=max_actions,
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
            pull=pull,
            registry_auth=registry_auth,
            vcpu=vcpu,
            volume_gb=volume_gb,
            credentials=credentials,
            docker=docker,
            registry_credentials=registry_credentials,
        )

        create_sandboxes_request.additional_properties = d
        return create_sandboxes_request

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
