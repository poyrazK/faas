from typing import Literal

ReceiveSecretSyncWebhookResponse202Status = Literal["due"]

RECEIVE_SECRET_SYNC_WEBHOOK_RESPONSE_202_STATUS_VALUES: set[ReceiveSecretSyncWebhookResponse202Status] = {
    "due",
}


def check_receive_secret_sync_webhook_response_202_status(value: str) -> ReceiveSecretSyncWebhookResponse202Status:
    if value in RECEIVE_SECRET_SYNC_WEBHOOK_RESPONSE_202_STATUS_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {RECEIVE_SECRET_SYNC_WEBHOOK_RESPONSE_202_STATUS_VALUES!r}"
    )
