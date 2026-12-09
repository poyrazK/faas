from typing import Literal

PutConsumerCredentialFieldRequestDelivery = Literal["fetch", "header"]

PUT_CONSUMER_CREDENTIAL_FIELD_REQUEST_DELIVERY_VALUES: set[PutConsumerCredentialFieldRequestDelivery] = {
    "fetch",
    "header",
}


def check_put_consumer_credential_field_request_delivery(value: str) -> PutConsumerCredentialFieldRequestDelivery:
    if value in PUT_CONSUMER_CREDENTIAL_FIELD_REQUEST_DELIVERY_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {PUT_CONSUMER_CREDENTIAL_FIELD_REQUEST_DELIVERY_VALUES!r}"
    )
