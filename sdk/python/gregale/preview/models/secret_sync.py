from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar, cast
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.secret_sync_last_error_code import SecretSyncLastErrorCode, check_secret_sync_last_error_code
from ..models.secret_sync_provider import SecretSyncProvider, check_secret_sync_provider
from ..models.secret_sync_status import SecretSyncStatus, check_secret_sync_status
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.secret_sync_target import SecretSyncTarget


T = TypeVar("T", bound="SecretSync")


@_attrs_define
class SecretSync:
    """An ongoing secret sync. Never carries the token or a value."""

    id: UUID
    provider: SecretSyncProvider
    source: str
    target: SecretSyncTarget
    """Where a sync writes. An app scope (app, scope), a project environment (project, environment) or a personal
    secret group (group)."""
    only: list[str]
    restart_on_change: bool
    interval_seconds: int
    status: SecretSyncStatus
    last_changed_keys: list[str]
    next_run_at: datetime.datetime
    keys: list[str]
    """The keys this sync manages."""
    created_at: datetime.datetime
    prefix: str | Unset = UNSET
    last_error_code: SecretSyncLastErrorCode | Unset = UNSET
    last_run_at: datetime.datetime | Unset = UNSET
    last_success_at: datetime.datetime | Unset = UNSET
    failing_since: datetime.datetime | Unset = UNSET
    webhook_configured: bool | Unset = UNSET
    """Whether the sync has a Doppler webhook signing secret."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        id = str(self.id)

        provider: str = self.provider

        source = self.source

        target = self.target.to_dict()

        only = self.only

        restart_on_change = self.restart_on_change

        interval_seconds = self.interval_seconds

        status: str = self.status

        last_changed_keys = self.last_changed_keys

        next_run_at = self.next_run_at.isoformat()

        keys = self.keys

        created_at = self.created_at.isoformat()

        prefix = self.prefix

        last_error_code: str | Unset = UNSET
        if not isinstance(self.last_error_code, Unset):
            last_error_code = self.last_error_code

        last_run_at: str | Unset = UNSET
        if not isinstance(self.last_run_at, Unset):
            last_run_at = self.last_run_at.isoformat()

        last_success_at: str | Unset = UNSET
        if not isinstance(self.last_success_at, Unset):
            last_success_at = self.last_success_at.isoformat()

        failing_since: str | Unset = UNSET
        if not isinstance(self.failing_since, Unset):
            failing_since = self.failing_since.isoformat()

        webhook_configured = self.webhook_configured

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "id": id,
                "provider": provider,
                "source": source,
                "target": target,
                "only": only,
                "restart_on_change": restart_on_change,
                "interval_seconds": interval_seconds,
                "status": status,
                "last_changed_keys": last_changed_keys,
                "next_run_at": next_run_at,
                "keys": keys,
                "created_at": created_at,
            }
        )
        if prefix is not UNSET:
            field_dict["prefix"] = prefix
        if last_error_code is not UNSET:
            field_dict["last_error_code"] = last_error_code
        if last_run_at is not UNSET:
            field_dict["last_run_at"] = last_run_at
        if last_success_at is not UNSET:
            field_dict["last_success_at"] = last_success_at
        if failing_since is not UNSET:
            field_dict["failing_since"] = failing_since
        if webhook_configured is not UNSET:
            field_dict["webhook_configured"] = webhook_configured

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.secret_sync_target import SecretSyncTarget

        d = dict(src_dict)
        id = UUID(d.pop("id"))

        provider = check_secret_sync_provider(d.pop("provider"))

        source = d.pop("source")

        target = SecretSyncTarget.from_dict(d.pop("target"))

        only = cast(list[str], d.pop("only"))

        restart_on_change = d.pop("restart_on_change")

        interval_seconds = d.pop("interval_seconds")

        status = check_secret_sync_status(d.pop("status"))

        last_changed_keys = cast(list[str], d.pop("last_changed_keys"))

        next_run_at = datetime.datetime.fromisoformat(d.pop("next_run_at"))

        keys = cast(list[str], d.pop("keys"))

        created_at = datetime.datetime.fromisoformat(d.pop("created_at"))

        prefix = d.pop("prefix", UNSET)

        _last_error_code = d.pop("last_error_code", UNSET)
        last_error_code: SecretSyncLastErrorCode | Unset
        if isinstance(_last_error_code, Unset):
            last_error_code = UNSET
        else:
            last_error_code = check_secret_sync_last_error_code(_last_error_code)

        _last_run_at = d.pop("last_run_at", UNSET)
        last_run_at: datetime.datetime | Unset
        if isinstance(_last_run_at, Unset):
            last_run_at = UNSET
        else:
            last_run_at = datetime.datetime.fromisoformat(_last_run_at)

        _last_success_at = d.pop("last_success_at", UNSET)
        last_success_at: datetime.datetime | Unset
        if isinstance(_last_success_at, Unset):
            last_success_at = UNSET
        else:
            last_success_at = datetime.datetime.fromisoformat(_last_success_at)

        _failing_since = d.pop("failing_since", UNSET)
        failing_since: datetime.datetime | Unset
        if isinstance(_failing_since, Unset):
            failing_since = UNSET
        else:
            failing_since = datetime.datetime.fromisoformat(_failing_since)

        webhook_configured = d.pop("webhook_configured", UNSET)

        secret_sync = cls(
            id=id,
            provider=provider,
            source=source,
            target=target,
            only=only,
            restart_on_change=restart_on_change,
            interval_seconds=interval_seconds,
            status=status,
            last_changed_keys=last_changed_keys,
            next_run_at=next_run_at,
            keys=keys,
            created_at=created_at,
            prefix=prefix,
            last_error_code=last_error_code,
            last_run_at=last_run_at,
            last_success_at=last_success_at,
            failing_since=failing_since,
            webhook_configured=webhook_configured,
        )

        secret_sync.additional_properties = d
        return secret_sync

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
