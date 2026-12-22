from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar, cast

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.secret_sync_target import SecretSyncTarget


T = TypeVar("T", bound="CreateSecretSyncRequest")


@_attrs_define
class CreateSecretSyncRequest:
    """Creates a sync from a provider source into an app scope, a project environment or a secret group."""

    source: str
    """doppler:<project>/<config> or op://<vault>/<item>"""
    target: SecretSyncTarget
    """Where a sync writes. An app scope (app, scope), a project environment (project, environment) or a personal
    secret group (group)."""
    token: str
    """A Doppler service token for that config, or a 1Password service account token that reads only that vault.
    Sealed at once and never returned."""
    only: list[str] | Unset = UNSET
    """Sync only these keys (after the prefix)."""
    prefix: str | Unset = UNSET
    """Prefix added to every key."""
    adopt: bool | Unset = UNSET
    """Take over existing keys of the same name instead of skipping them."""
    restart_on_change: bool | Unset = UNSET
    """Request a scoped fresh restart when a run changes a value (a group restarts its linked apps). Refused for a
    project environment."""
    dry_run: bool | Unset = UNSET
    """Return the plan and save nothing."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        source = self.source

        target = self.target.to_dict()

        token = self.token

        only: list[str] | Unset = UNSET
        if not isinstance(self.only, Unset):
            only = self.only

        prefix = self.prefix

        adopt = self.adopt

        restart_on_change = self.restart_on_change

        dry_run = self.dry_run

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "source": source,
                "target": target,
                "token": token,
            }
        )
        if only is not UNSET:
            field_dict["only"] = only
        if prefix is not UNSET:
            field_dict["prefix"] = prefix
        if adopt is not UNSET:
            field_dict["adopt"] = adopt
        if restart_on_change is not UNSET:
            field_dict["restart_on_change"] = restart_on_change
        if dry_run is not UNSET:
            field_dict["dry_run"] = dry_run

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.secret_sync_target import SecretSyncTarget

        d = dict(src_dict)
        source = d.pop("source")

        target = SecretSyncTarget.from_dict(d.pop("target"))

        token = d.pop("token")

        only = cast(list[str], d.pop("only", UNSET))

        prefix = d.pop("prefix", UNSET)

        adopt = d.pop("adopt", UNSET)

        restart_on_change = d.pop("restart_on_change", UNSET)

        dry_run = d.pop("dry_run", UNSET)

        create_secret_sync_request = cls(
            source=source,
            target=target,
            token=token,
            only=only,
            prefix=prefix,
            adopt=adopt,
            restart_on_change=restart_on_change,
            dry_run=dry_run,
        )

        create_secret_sync_request.additional_properties = d
        return create_secret_sync_request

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
