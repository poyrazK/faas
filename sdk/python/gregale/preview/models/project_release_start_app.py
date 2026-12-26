from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar, cast
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

T = TypeVar("T", bound="ProjectReleaseStartApp")


@_attrs_define
class ProjectReleaseStartApp:
    """One app of a planned first release."""

    app: str
    variables: list[str]
    """Names of the variables copied to production."""
    secrets: list[str]
    """Names of the secrets copied to production."""
    checked: bool
    """True when the copy must answer a request before traffic moves. Workers and internal services are not
    checked."""
    deployment_id: UUID | Unset = UNSET
    """Deployment that serves production now."""
    postgres_bindings: list[str] | Unset = UNSET
    """Environment keys of the managed Postgres bindings that get their own production login on the same database.
    Data is not copied."""
    bucket_bindings: list[str] | Unset = UNSET
    """Variable prefixes of the bucket bindings that get their own production key on the same bucket. Objects are
    not copied."""
    secret_syncs: list[str] | Unset = UNSET
    """Sources of the secret syncs that write the production secrets after the start."""
    replaced_variables: list[str] | Unset = UNSET
    """Names of the unused production variables the start replaces or removes."""
    replaced_secrets: list[str] | Unset = UNSET
    """Names of the unused production secrets the start replaces or removes."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        app = self.app

        variables = self.variables

        secrets = self.secrets

        checked = self.checked

        deployment_id: str | Unset = UNSET
        if not isinstance(self.deployment_id, Unset):
            deployment_id = str(self.deployment_id)

        postgres_bindings: list[str] | Unset = UNSET
        if not isinstance(self.postgres_bindings, Unset):
            postgres_bindings = self.postgres_bindings

        bucket_bindings: list[str] | Unset = UNSET
        if not isinstance(self.bucket_bindings, Unset):
            bucket_bindings = self.bucket_bindings

        secret_syncs: list[str] | Unset = UNSET
        if not isinstance(self.secret_syncs, Unset):
            secret_syncs = self.secret_syncs

        replaced_variables: list[str] | Unset = UNSET
        if not isinstance(self.replaced_variables, Unset):
            replaced_variables = self.replaced_variables

        replaced_secrets: list[str] | Unset = UNSET
        if not isinstance(self.replaced_secrets, Unset):
            replaced_secrets = self.replaced_secrets

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "app": app,
                "variables": variables,
                "secrets": secrets,
                "checked": checked,
            }
        )
        if deployment_id is not UNSET:
            field_dict["deployment_id"] = deployment_id
        if postgres_bindings is not UNSET:
            field_dict["postgres_bindings"] = postgres_bindings
        if bucket_bindings is not UNSET:
            field_dict["bucket_bindings"] = bucket_bindings
        if secret_syncs is not UNSET:
            field_dict["secret_syncs"] = secret_syncs
        if replaced_variables is not UNSET:
            field_dict["replaced_variables"] = replaced_variables
        if replaced_secrets is not UNSET:
            field_dict["replaced_secrets"] = replaced_secrets

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        app = d.pop("app")

        variables = cast(list[str], d.pop("variables"))

        secrets = cast(list[str], d.pop("secrets"))

        checked = d.pop("checked")

        _deployment_id = d.pop("deployment_id", UNSET)
        deployment_id: UUID | Unset
        if isinstance(_deployment_id, Unset):
            deployment_id = UNSET
        else:
            deployment_id = UUID(_deployment_id)

        postgres_bindings = cast(list[str], d.pop("postgres_bindings", UNSET))

        bucket_bindings = cast(list[str], d.pop("bucket_bindings", UNSET))

        secret_syncs = cast(list[str], d.pop("secret_syncs", UNSET))

        replaced_variables = cast(list[str], d.pop("replaced_variables", UNSET))

        replaced_secrets = cast(list[str], d.pop("replaced_secrets", UNSET))

        project_release_start_app = cls(
            app=app,
            variables=variables,
            secrets=secrets,
            checked=checked,
            deployment_id=deployment_id,
            postgres_bindings=postgres_bindings,
            bucket_bindings=bucket_bindings,
            secret_syncs=secret_syncs,
            replaced_variables=replaced_variables,
            replaced_secrets=replaced_secrets,
        )

        project_release_start_app.additional_properties = d
        return project_release_start_app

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
