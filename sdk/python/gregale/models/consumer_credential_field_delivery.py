from typing import Literal

ConsumerCredentialFieldDelivery = Literal["fetch", "header"]

CONSUMER_CREDENTIAL_FIELD_DELIVERY_VALUES: set[ConsumerCredentialFieldDelivery] = {
    "fetch",
    "header",
}


def check_consumer_credential_field_delivery(value: str) -> ConsumerCredentialFieldDelivery:
    if value in CONSUMER_CREDENTIAL_FIELD_DELIVERY_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {CONSUMER_CREDENTIAL_FIELD_DELIVERY_VALUES!r}")
