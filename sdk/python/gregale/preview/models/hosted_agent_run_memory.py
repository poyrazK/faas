from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.hosted_agent_run_memory_state import HostedAgentRunMemoryState, check_hosted_agent_run_memory_state
from ..types import UNSET, Unset

T = TypeVar("T", bound="HostedAgentRunMemory")


@_attrs_define
class HostedAgentRunMemory:
    """One fact a hosted agent keeps between runs."""

    id: str
    text: str
    state: HostedAgentRunMemoryState
    run_id: str
    created_at: datetime.datetime
    confirmed_at: datetime.datetime
    expires_at: datetime.datetime
    tenant_id: str | Unset = UNSET
    replaces: str | Unset = UNSET
    decided_by: str | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        id = self.id

        text = self.text

        state: str = self.state

        run_id = self.run_id

        created_at = self.created_at.isoformat()

        confirmed_at = self.confirmed_at.isoformat()

        expires_at = self.expires_at.isoformat()

        tenant_id = self.tenant_id

        replaces = self.replaces

        decided_by = self.decided_by

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "id": id,
                "text": text,
                "state": state,
                "run_id": run_id,
                "created_at": created_at,
                "confirmed_at": confirmed_at,
                "expires_at": expires_at,
            }
        )
        if tenant_id is not UNSET:
            field_dict["tenant_id"] = tenant_id
        if replaces is not UNSET:
            field_dict["replaces"] = replaces
        if decided_by is not UNSET:
            field_dict["decided_by"] = decided_by

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        id = d.pop("id")

        text = d.pop("text")

        state = check_hosted_agent_run_memory_state(d.pop("state"))

        run_id = d.pop("run_id")

        created_at = datetime.datetime.fromisoformat(d.pop("created_at"))

        confirmed_at = datetime.datetime.fromisoformat(d.pop("confirmed_at"))

        expires_at = datetime.datetime.fromisoformat(d.pop("expires_at"))

        tenant_id = d.pop("tenant_id", UNSET)

        replaces = d.pop("replaces", UNSET)

        decided_by = d.pop("decided_by", UNSET)

        hosted_agent_run_memory = cls(
            id=id,
            text=text,
            state=state,
            run_id=run_id,
            created_at=created_at,
            confirmed_at=confirmed_at,
            expires_at=expires_at,
            tenant_id=tenant_id,
            replaces=replaces,
            decided_by=decided_by,
        )

        hosted_agent_run_memory.additional_properties = d
        return hosted_agent_run_memory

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
