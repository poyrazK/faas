from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.secret_sync import SecretSync
    from ..models.secret_sync_plan import SecretSyncPlan
    from ..models.secret_sync_webhook import SecretSyncWebhook


T = TypeVar("T", bound="SecretSyncResponse")


@_attrs_define
class SecretSyncResponse:
    """One sync, and the plan of the run a create, dry run or run made."""

    sync: SecretSync | Unset = UNSET
    """An ongoing secret sync. Never carries the token or a value."""
    plan: SecretSyncPlan | Unset = UNSET
    """A run's plan, key names only."""
    dry_run: bool | Unset = UNSET
    webhook: SecretSyncWebhook | Unset = UNSET
    """Where Doppler calls when the config changes, and the secret it signs the call with. Returned only by a
    create of a Doppler sync and by a webhook rotate."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        sync: dict[str, Any] | Unset = UNSET
        if not isinstance(self.sync, Unset):
            sync = self.sync.to_dict()

        plan: dict[str, Any] | Unset = UNSET
        if not isinstance(self.plan, Unset):
            plan = self.plan.to_dict()

        dry_run = self.dry_run

        webhook: dict[str, Any] | Unset = UNSET
        if not isinstance(self.webhook, Unset):
            webhook = self.webhook.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update({})
        if sync is not UNSET:
            field_dict["sync"] = sync
        if plan is not UNSET:
            field_dict["plan"] = plan
        if dry_run is not UNSET:
            field_dict["dry_run"] = dry_run
        if webhook is not UNSET:
            field_dict["webhook"] = webhook

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.secret_sync import SecretSync
        from ..models.secret_sync_plan import SecretSyncPlan
        from ..models.secret_sync_webhook import SecretSyncWebhook

        d = dict(src_dict)
        _sync = d.pop("sync", UNSET)
        sync: SecretSync | Unset
        if isinstance(_sync, Unset):
            sync = UNSET
        else:
            sync = SecretSync.from_dict(_sync)

        _plan = d.pop("plan", UNSET)
        plan: SecretSyncPlan | Unset
        if isinstance(_plan, Unset):
            plan = UNSET
        else:
            plan = SecretSyncPlan.from_dict(_plan)

        dry_run = d.pop("dry_run", UNSET)

        _webhook = d.pop("webhook", UNSET)
        webhook: SecretSyncWebhook | Unset
        if isinstance(_webhook, Unset):
            webhook = UNSET
        else:
            webhook = SecretSyncWebhook.from_dict(_webhook)

        secret_sync_response = cls(
            sync=sync,
            plan=plan,
            dry_run=dry_run,
            webhook=webhook,
        )

        secret_sync_response.additional_properties = d
        return secret_sync_response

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
