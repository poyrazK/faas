from typing import Literal

DataAPIChangeWebhookTestRequestOp = Literal["delete", "insert", "update"]

DATA_API_CHANGE_WEBHOOK_TEST_REQUEST_OP_VALUES: set[DataAPIChangeWebhookTestRequestOp] = {
    "delete",
    "insert",
    "update",
}


def check_data_api_change_webhook_test_request_op(value: str) -> DataAPIChangeWebhookTestRequestOp:
    if value in DATA_API_CHANGE_WEBHOOK_TEST_REQUEST_OP_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {DATA_API_CHANGE_WEBHOOK_TEST_REQUEST_OP_VALUES!r}")
