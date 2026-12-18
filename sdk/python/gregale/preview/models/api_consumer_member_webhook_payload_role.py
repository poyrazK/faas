from typing import Literal

APIConsumerMemberWebhookPayloadRole = Literal["admin", "member", "owner"]

API_CONSUMER_MEMBER_WEBHOOK_PAYLOAD_ROLE_VALUES: set[APIConsumerMemberWebhookPayloadRole] = {
    "admin",
    "member",
    "owner",
}


def check_api_consumer_member_webhook_payload_role(value: str) -> APIConsumerMemberWebhookPayloadRole:
    if value in API_CONSUMER_MEMBER_WEBHOOK_PAYLOAD_ROLE_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {API_CONSUMER_MEMBER_WEBHOOK_PAYLOAD_ROLE_VALUES!r}")
