from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import Any, TypeVar, cast
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.ai_development_token_environment import (
    AIDevelopmentTokenEnvironment,
    check_ai_development_token_environment,
)
from ..types import UNSET, Unset

T = TypeVar("T", bound="AIDevelopmentToken")


@_attrs_define
class AIDevelopmentToken:
    """Scoped AI development credential and its limits."""

    id: UUID
    app_id: UUID
    name: str
    integration_id: UUID
    environment: AIDevelopmentTokenEnvironment
    models: list[str]
    budget_millicents: int
    pilot: bool
    expires_at: datetime.datetime
    used_millicents: int
    calls: int
    revoked_at: datetime.datetime | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        id = str(self.id)

        app_id = str(self.app_id)

        name = self.name

        integration_id = str(self.integration_id)

        environment: str = self.environment

        models = self.models

        budget_millicents = self.budget_millicents

        pilot = self.pilot

        expires_at = self.expires_at.isoformat()

        used_millicents = self.used_millicents

        calls = self.calls

        revoked_at: str | Unset = UNSET
        if not isinstance(self.revoked_at, Unset):
            revoked_at = self.revoked_at.isoformat()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "id": id,
                "app_id": app_id,
                "name": name,
                "integration_id": integration_id,
                "environment": environment,
                "models": models,
                "budget_millicents": budget_millicents,
                "pilot": pilot,
                "expires_at": expires_at,
                "used_millicents": used_millicents,
                "calls": calls,
            }
        )
        if revoked_at is not UNSET:
            field_dict["revoked_at"] = revoked_at

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        id = UUID(d.pop("id"))

        app_id = UUID(d.pop("app_id"))

        name = d.pop("name")

        integration_id = UUID(d.pop("integration_id"))

        environment = check_ai_development_token_environment(d.pop("environment"))

        models = cast(list[str], d.pop("models"))

        budget_millicents = d.pop("budget_millicents")

        pilot = d.pop("pilot")

        expires_at = datetime.datetime.fromisoformat(d.pop("expires_at"))

        used_millicents = d.pop("used_millicents")

        calls = d.pop("calls")

        _revoked_at = d.pop("revoked_at", UNSET)
        revoked_at: datetime.datetime | Unset
        if isinstance(_revoked_at, Unset):
            revoked_at = UNSET
        else:
            revoked_at = datetime.datetime.fromisoformat(_revoked_at)

        ai_development_token = cls(
            id=id,
            app_id=app_id,
            name=name,
            integration_id=integration_id,
            environment=environment,
            models=models,
            budget_millicents=budget_millicents,
            pilot=pilot,
            expires_at=expires_at,
            used_millicents=used_millicents,
            calls=calls,
            revoked_at=revoked_at,
        )

        ai_development_token.additional_properties = d
        return ai_development_token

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
