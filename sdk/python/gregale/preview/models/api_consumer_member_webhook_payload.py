from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.api_consumer_member_webhook_payload_role import (
    APIConsumerMemberWebhookPayloadRole,
    check_api_consumer_member_webhook_payload_role,
)

T = TypeVar("T", bound="APIConsumerMemberWebhookPayload")


@_attrs_define
class APIConsumerMemberWebhookPayload:
    """Data delivered with consumer.member_joined when an invited person joins a consumer's team, and with
    consumer.member_removed when a joined member is removed. Withdrawn invites send nothing.

    """

    app_id: UUID
    consumer_id: UUID
    external_ref: str
    member_id: UUID
    email: str
    role: APIConsumerMemberWebhookPayloadRole
    occurred_at: datetime.datetime
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        app_id = str(self.app_id)

        consumer_id = str(self.consumer_id)

        external_ref = self.external_ref

        member_id = str(self.member_id)

        email = self.email

        role: str = self.role

        occurred_at = self.occurred_at.isoformat()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "app_id": app_id,
                "consumer_id": consumer_id,
                "external_ref": external_ref,
                "member_id": member_id,
                "email": email,
                "role": role,
                "occurred_at": occurred_at,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        app_id = UUID(d.pop("app_id"))

        consumer_id = UUID(d.pop("consumer_id"))

        external_ref = d.pop("external_ref")

        member_id = UUID(d.pop("member_id"))

        email = d.pop("email")

        role = check_api_consumer_member_webhook_payload_role(d.pop("role"))

        occurred_at = datetime.datetime.fromisoformat(d.pop("occurred_at"))

        api_consumer_member_webhook_payload = cls(
            app_id=app_id,
            consumer_id=consumer_id,
            external_ref=external_ref,
            member_id=member_id,
            email=email,
            role=role,
            occurred_at=occurred_at,
        )

        api_consumer_member_webhook_payload.additional_properties = d
        return api_consumer_member_webhook_payload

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
