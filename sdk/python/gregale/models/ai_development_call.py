from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import Any, TypeVar, cast
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

T = TypeVar("T", bound="AIDevelopmentCall")


@_attrs_define
class AIDevelopmentCall:
    """One metered call made with a development credential."""

    id: UUID
    token_id: UUID
    model: str
    environment: str
    cost_millicents: int
    status: int | None
    """Null while reserved."""
    cached: bool
    created_at: datetime.datetime
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        id = str(self.id)

        token_id = str(self.token_id)

        model = self.model

        environment = self.environment

        cost_millicents = self.cost_millicents

        status: int | None
        status = self.status

        cached = self.cached

        created_at = self.created_at.isoformat()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "id": id,
                "token_id": token_id,
                "model": model,
                "environment": environment,
                "cost_millicents": cost_millicents,
                "status": status,
                "cached": cached,
                "created_at": created_at,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        id = UUID(d.pop("id"))

        token_id = UUID(d.pop("token_id"))

        model = d.pop("model")

        environment = d.pop("environment")

        cost_millicents = d.pop("cost_millicents")

        def _parse_status(data: object) -> int | None:
            if data is None:
                return data
            return cast(int | None, data)

        status = _parse_status(d.pop("status"))

        cached = d.pop("cached")

        created_at = datetime.datetime.fromisoformat(d.pop("created_at"))

        ai_development_call = cls(
            id=id,
            token_id=token_id,
            model=model,
            environment=environment,
            cost_millicents=cost_millicents,
            status=status,
            cached=cached,
            created_at=created_at,
        )

        ai_development_call.additional_properties = d
        return ai_development_call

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
