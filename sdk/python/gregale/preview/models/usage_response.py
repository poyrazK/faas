from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.usage_response_kind import UsageResponseKind, check_usage_response_kind
from ..types import UNSET, Unset

T = TypeVar("T", bound="UsageResponse")


@_attrs_define
class UsageResponse:
    """Per-app usage for one month: GB-hours consumed, request count, and an informational CPU-µs field. The CPU dimension
    is observable but not yet billed.

    """

    app_id: str
    mb_seconds: int
    requests: int
    included_gb_hours: int
    app_slug: str | Unset = UNSET
    """The app's slug, kept for an app deleted since; absent when the app row is gone."""
    kind: UsageResponseKind | Unset = UNSET
    """sandbox when the row is a sandbox session's running time and app_id is the session's id (ADR-20261214155209
    amendment 1); absent for apps."""
    cpu_usec: int | Unset = UNSET
    """Cumulative host cgroup CPU-µs (informational; not billed)."""
    tx_bytes: int | Unset = UNSET
    """Per-app monthly HTTP response bytes the gateway forwarded (informational; not billed). Diagnostic subset of
    canonical net_tx_bytes and never added to it."""
    net_tx_bytes: int | Unset = UNSET
    """Per-app monthly byte delta on root-side vethHost.rx_bytes. Canonical optional egress-billing source;
    informational while the provider policy is off. Includes Ethernet framing — the same kernel counter used by
    shaping."""
    net_rx_bytes: int | Unset = UNSET
    """Per-app monthly byte delta on root-side vethHost.tx_bytes (root→guest = ingress; informational; not billed).
    Mirror of `net_tx_bytes` for the inbound direction. Same sysfs source —
    `/sys/class/net/<vethHost>/statistics/tx_bytes`."""
    cold_boots: int | Unset = UNSET
    """Per-app monthly count of WAKE_RESTORE→WAKE_COLD_BOOT transitions observed (informational; not billed).
    Source: The scheduler instancestats.Poller → the metering service Sampler."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        app_id = self.app_id

        mb_seconds = self.mb_seconds

        requests = self.requests

        included_gb_hours = self.included_gb_hours

        app_slug = self.app_slug

        kind: str | Unset = UNSET
        if not isinstance(self.kind, Unset):
            kind = self.kind

        cpu_usec = self.cpu_usec

        tx_bytes = self.tx_bytes

        net_tx_bytes = self.net_tx_bytes

        net_rx_bytes = self.net_rx_bytes

        cold_boots = self.cold_boots

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "app_id": app_id,
                "mb_seconds": mb_seconds,
                "requests": requests,
                "included_gb_hours": included_gb_hours,
            }
        )
        if app_slug is not UNSET:
            field_dict["app_slug"] = app_slug
        if kind is not UNSET:
            field_dict["kind"] = kind
        if cpu_usec is not UNSET:
            field_dict["cpu_usec"] = cpu_usec
        if tx_bytes is not UNSET:
            field_dict["tx_bytes"] = tx_bytes
        if net_tx_bytes is not UNSET:
            field_dict["net_tx_bytes"] = net_tx_bytes
        if net_rx_bytes is not UNSET:
            field_dict["net_rx_bytes"] = net_rx_bytes
        if cold_boots is not UNSET:
            field_dict["cold_boots"] = cold_boots

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        app_id = d.pop("app_id")

        mb_seconds = d.pop("mb_seconds")

        requests = d.pop("requests")

        included_gb_hours = d.pop("included_gb_hours")

        app_slug = d.pop("app_slug", UNSET)

        _kind = d.pop("kind", UNSET)
        kind: UsageResponseKind | Unset
        if isinstance(_kind, Unset):
            kind = UNSET
        else:
            kind = check_usage_response_kind(_kind)

        cpu_usec = d.pop("cpu_usec", UNSET)

        tx_bytes = d.pop("tx_bytes", UNSET)

        net_tx_bytes = d.pop("net_tx_bytes", UNSET)

        net_rx_bytes = d.pop("net_rx_bytes", UNSET)

        cold_boots = d.pop("cold_boots", UNSET)

        usage_response = cls(
            app_id=app_id,
            mb_seconds=mb_seconds,
            requests=requests,
            included_gb_hours=included_gb_hours,
            app_slug=app_slug,
            kind=kind,
            cpu_usec=cpu_usec,
            tx_bytes=tx_bytes,
            net_tx_bytes=net_tx_bytes,
            net_rx_bytes=net_rx_bytes,
            cold_boots=cold_boots,
        )

        usage_response.additional_properties = d
        return usage_response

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
